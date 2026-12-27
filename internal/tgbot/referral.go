package tgbot

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikanbot/internal/db"
	"mikanbot/internal/events"
	"mikanbot/internal/plus"
	"mikanbot/internal/tgate"
)

func (b *Bot) referralConfig() plus.ReferralConfig {
	if b.x == nil {
		return plus.DefaultReferralConfig()
	}
	return b.x.set.Get().Referral
}

func (b *Bot) referralEnabled() bool {
	return b.x != nil && b.x.e.Referrals != nil && b.referralConfig().Enabled
}

// BotUsername returns the bot's Telegram username (without leading @) from settings or Telegram getMe.
func (b *Bot) BotUsername(ctx context.Context) string { return b.botUsername(ctx) }

func (b *Bot) botUsername(ctx context.Context) string {
	if u := strings.TrimPrefix(strings.TrimSpace(b.referralConfig().BotUsername), "@"); u != "" {
		return u
	}
	if b.x == nil {
		return ""
	}
	b.x.mu.Lock()
	cached := b.x.botUser
	tried := b.x.botUserAt
	b.x.mu.Unlock()
	if cached != "" || (!tried.IsZero() && time.Since(tried) < 10*time.Minute) {
		return cached
	}
	var username string
	if b.d.Client != nil {
		mctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		if me, err := b.d.Client.Me(mctx); err == nil {
			username = strings.TrimPrefix(strings.TrimSpace(me.Username), "@")
		}
		cancel()
	}
	b.x.mu.Lock()
	b.x.botUserAt = time.Now()
	if username != "" {
		b.x.botUser = username
	}
	b.x.mu.Unlock()
	return username
}

// handleReferralStart binds a new user arriving via /start ref_<code> to their inviter.
// Existing subscribers and self-referrals are silently ignored to prevent abuse.
func (b *Bot) handleReferralStart(ctx context.Context, w *words, chat int64, code string) string {
	if !b.referralEnabled() || chat <= 0 {
		return ""
	}
	inviterTgID, ok := b.x.e.Referrals.ResolveCode(code)
	if !ok || inviterTgID == chat {
		return ""
	}
	if _, already := b.x.e.Referrals.Attribution(chat); already {
		return ""
	}
	// Only brand-new users without any subscriptions may be attributed (fail closed on backend errors).
	if b.d.Backend != nil {
		acc, err := b.d.Backend.Context(ctx, chat)
		if err != nil && !gone(err) {
			return ""
		}
		if err == nil && len(acc.Links) > 0 {
			return ""
		}
	}
	if b.x.e.Users != nil {
		if byTg, at, err := b.x.e.Users.Snapshot(); err == nil && !at.IsZero() && len(byTg[chat]) > 0 {
			return ""
		}
	}
	if !b.x.e.Referrals.Bind(chat, inviterTgID, b.d.Now().Unix()) {
		return ""
	}
	rc := b.referralConfig()
	switch {
	case rc.EffectiveMode() == "days" && rc.FriendBonusDays > 0:
		if w == &en {
			return fmt.Sprintf("🎁 You joined via a friend's invite — you'll get +%s bonus after your first subscription payment!", w.days(int(rc.FriendBonusDays)))
		}
		return fmt.Sprintf("🎁 Вы перешли по приглашению друга — после первой оплаты подписки получите +%s в подарок!", w.days(int(rc.FriendBonusDays)))
	case rc.EffectiveMode() == "balance" && rc.FriendBalanceRub > 0:
		if w == &en {
			return fmt.Sprintf("🎁 You joined via a friend's invite — you'll get +%d ₽ on your balance after your first subscription payment!", rc.FriendBalanceRub)
		}
		return fmt.Sprintf("🎁 Вы перешли по приглашению друга — после первой оплаты подписки получите +%d ₽ на баланс!", rc.FriendBalanceRub)
	}
	return ""
}

func formatRefReward(w *words, rc plus.ReferralConfig) string {
	if rc.EffectiveMode() == "balance" {
		if rc.BalanceKind == "percent" && rc.BalancePercent > 0 {
			return fmt.Sprintf("%d%%", rc.BalancePercent)
		}
		return fmt.Sprintf("%d ₽", rc.BalanceRub)
	}
	return "+" + w.days(int(rc.RewardDays))
}

func formatFriendBonus(w *words, rc plus.ReferralConfig) string {
	if rc.EffectiveMode() == "balance" {
		if rc.FriendBalanceRub > 0 {
			return fmt.Sprintf("+%d ₽", rc.FriendBalanceRub)
		}
		return ""
	}
	if rc.FriendBonusDays > 0 {
		return "+" + w.days(int(rc.FriendBonusDays))
	}
	return ""
}

func formatRefEarned(w *words, rc plus.ReferralConfig, p plus.RefProfile) string {
	if rc.EffectiveMode() == "balance" {
		return w.price(p.EarnedMinor, "RUB")
	}
	return w.days(int(p.EarnedDays))
}

func formatGoalReward(w *words, rc plus.ReferralConfig) string {
	if !rc.GoalEnabled {
		return ""
	}
	if rc.EffectiveMode() == "balance" {
		if rc.GoalRewardRub > 0 {
			return fmt.Sprintf("+%d ₽", rc.GoalRewardRub)
		}
		return ""
	}
	if rc.GoalRewardDays > 0 {
		return "+" + w.days(int(rc.GoalRewardDays))
	}
	return ""
}

func formatGoalBar(current, target int64) string {
	if target <= 0 {
		return ""
	}
	slots := int(target)
	filled := int(current)
	if slots > 10 {
		slots = 10
		filled = int((current*10 + target/2) / target)
	}
	filled = min(slots, max(0, filled))
	return strings.Repeat("▰", filled) + strings.Repeat("▱", slots-filled)
}

func formatFriendsWord(w *words, n int64) string {
	if w == &en {
		if n == 1 {
			return "1 friend"
		}
		return fmt.Sprintf("%d friends", n)
	}
	rem100 := n % 100
	rem10 := n % 10
	switch {
	case rem100 >= 11 && rem100 <= 14:
		return fmt.Sprintf("%d друзей", n)
	case rem10 == 1:
		return fmt.Sprintf("%d друг", n)
	case rem10 >= 2 && rem10 <= 4:
		return fmt.Sprintf("%d друга", n)
	default:
		return fmt.Sprintf("%d друзей", n)
	}
}

func formatGoalBlock(w *words, rc plus.ReferralConfig, prof plus.RefProfile) (bar, progress, targetStr, leftStr, rewardStr, block string) {
	if !rc.GoalEnabled || rc.GoalTarget <= 0 {
		return "", "", "", "", "", ""
	}
	cur, tgt, left, completed := plus.GoalProgress(rc, prof)
	bar = formatGoalBar(cur, tgt)
	progress = fmt.Sprintf("%d/%d", cur, tgt)
	targetStr = strconv.FormatInt(tgt, 10)
	leftStr = strconv.FormatInt(left, 10)
	rewardStr = formatGoalReward(w, rc)
	if rewardStr == "" {
		return bar, progress, targetStr, leftStr, "", ""
	}
	if completed {
		if w == &en {
			block = fmt.Sprintf("🏆 Goal reached (%s): bonus %s unlocked!", progress, rewardStr)
		} else {
			block = fmt.Sprintf("🏆 Бонусная цель выполнена (%s): бонус %s получен!", progress, rewardStr)
		}
		return bar, progress, targetStr, leftStr, rewardStr, block
	}
	if w == &en {
		block = fmt.Sprintf("🎯 Bonus goal: %s %s — %s left for %s", bar, progress, formatFriendsWord(w, left), rewardStr)
	} else {
		block = fmt.Sprintf("🎯 Бонусная цель: %s %s — ещё %s до %s", bar, progress, formatFriendsWord(w, left), rewardStr)
	}
	return bar, progress, targetStr, leftStr, rewardStr, block
}

func renderShareText(w *words, rc plus.ReferralConfig, brand, rewardStr, friendStr, goalReward string) string {
	shareText := rc.ShareText
	if shareText == "" {
		if w == &en {
			shareText = fmt.Sprintf("Try %s — fast and reliable VPN!", brand)
		} else {
			shareText = fmt.Sprintf("Попробуй %s — быстрый и стабильный VPN!", brand)
		}
		return shareText
	}
	r := strings.NewReplacer(
		"{brand}", brand,
		"{ref_reward}", rewardStr,
		"{friend_bonus}", friendStr,
		"{ref_goal_reward}", goalReward,
		"{ref_goal_target}", strconv.FormatInt(rc.GoalTarget, 10),
	)
	return strings.TrimSpace(r.Replace(shareText))
}

// referralScreen draws the subscriber's personal referral screen (callback "rf").
func (b *Bot) referralScreen(ctx context.Context, cfg Config, w *words, chat int64, notice string) (string, *tgate.Keyboard) {
	back := []tgate.Button{{Text: w.back, CallbackData: "m"}}
	if !b.referralEnabled() {
		msg := "Реферальная программа сейчас выключена."
		if w == &en {
			msg = "The referral program is currently disabled."
		}
		return html.EscapeString(msg), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{back}}
	}
	rc := b.referralConfig()
	acc := ""
	if g, ok := b.d.Backend.(ReferralGranter); ok {
		acc = g.AccountHandle(chat)
	}
	code := b.x.e.Referrals.CodeFor(chat, acc)
	prof := b.x.e.Referrals.Profile(chat)
	username := b.botUsername(ctx)
	refLink := ""
	if username != "" && code != "" {
		refLink = "https://t.me/" + username + "?start=ref_" + code
	}

	brand := b.brand(ctx)
	rewardStr := formatRefReward(w, rc)
	friendStr := formatFriendBonus(w, rc)
	earnedStr := formatRefEarned(w, rc, prof)
	goalBar, goalProgress, goalTarget, goalLeft, goalReward, goalBlock := formatGoalBlock(w, rc, prof)
	vars := map[string]string{
		"brand":             brand,
		"first_name":        b.firstName(chat),
		"ref_link":          refLink,
		"ref_code":          code,
		"ref_invited":       strconv.FormatInt(prof.Invited, 10),
		"ref_paid":          strconv.FormatInt(prof.Paid, 10),
		"ref_earned":        earnedStr,
		"ref_earned_days":   w.days(int(prof.EarnedDays)),
		"ref_earned_rub":    w.price(prof.EarnedMinor, "RUB"),
		"ref_reward":        rewardStr,
		"friend_bonus":      friendStr,
		"ref_goal_bar":      goalBar,
		"ref_goal_progress": goalProgress,
		"ref_goal_target":   goalTarget,
		"ref_goal_left":     goalLeft,
		"ref_goal_reward":   goalReward,
		"ref_goal_block":    goalBlock,
	}

	var text string
	if tpl := b.tpl(tplReferral); tpl != "" {
		text = withNoticeHTML(notice, fillTemplate(tpl, vars, nil))
	} else {
		var lines []string
		if w == &en {
			lines = append(lines, "<b>🎁 Invite a friend</b>", "",
				fmt.Sprintf("Share your personal link — when a friend pays for a subscription, you get <b>%s</b>.", html.EscapeString(rewardStr)))
			if friendStr != "" {
				lines = append(lines, fmt.Sprintf("Your friend also gets <b>%s</b> on their first payment.", html.EscapeString(friendStr)))
			}
			lines = append(lines, "",
				fmt.Sprintf("👥 Invited: <b>%d</b> · Paid: <b>%d</b>", prof.Invited, prof.Paid),
				fmt.Sprintf("✨ Earned: <b>%s</b>", html.EscapeString(earnedStr)))
			if goalBlock != "" {
				lines = append(lines, "", html.EscapeString(goalBlock))
			}
			if refLink != "" {
				lines = append(lines, "", "Your link:\n<code>"+html.EscapeString(refLink)+"</code>")
			} else {
				lines = append(lines, "", "⚠️ Set bot @username in referral settings to generate a share link.")
			}
		} else {
			lines = append(lines, "<b>🎁 Пригласи друга</b>", "",
				fmt.Sprintf("Отправь другу свою ссылку — когда он оплатит подписку, тебе начислится <b>%s</b>.", html.EscapeString(rewardStr)))
			if friendStr != "" {
				lines = append(lines, fmt.Sprintf("Друг тоже получит бонус <b>%s</b> после первой оплаты.", html.EscapeString(friendStr)))
			}
			lines = append(lines, "",
				fmt.Sprintf("├ 👥 Перешли по ссылке: <b>%d</b>", prof.Invited),
				fmt.Sprintf("├ 💳 Оплатили подписку: <b>%d</b>", prof.Paid),
				fmt.Sprintf("└ ✨ Получено бонусов: <b>%s</b>", html.EscapeString(earnedStr)))
			if goalBlock != "" {
				lines = append(lines, "", html.EscapeString(goalBlock))
			}
			if refLink != "" {
				lines = append(lines, "", "Твоя ссылка:\n<code>"+html.EscapeString(refLink)+"</code>")
			} else {
				lines = append(lines, "", "⚠️ Укажите @username бота в настройках реферальной программы, чтобы сформировать ссылку.")
			}
		}
		text = withNoticeHTML(notice, strings.Join(lines, "\n"))
	}

	rows := [][]tgate.Button{}
	if refLink != "" {
		shareText := renderShareText(w, rc, brand, rewardStr, friendStr, goalReward)
		shareLbl := "📤 Поделиться с другом"
		copyLbl := "📋 Скопировать ссылку"
		if w == &en {
			shareLbl = "📤 Share with a friend"
			copyLbl = "📋 Copy link"
		}
		var shareBtn tgate.Button
		if b.d.Client != nil && b.d.Client.ShareURLDenied() {
			shareBtn = tgate.Button{Text: shareLbl, CallbackData: "rf:share"}
		} else {
			shareURL := "https://t.me/share/url?url=" + url.QueryEscape(refLink) + "&text=" + url.QueryEscape(shareText)
			shareBtn = tgate.Button{Text: shareLbl, URL: shareURL}
		}
		rows = append(rows,
			[]tgate.Button{shareBtn},
			[]tgate.Button{{Text: copyLbl, CopyText: &tgate.CopyText{Text: refLink}}},
		)
	}
	rows = append(rows, back)
	return text, &tgate.Keyboard{InlineKeyboard: rows}
}

// sendReferralShareCard sends a clean forwardable invite message containing the subscriber's
// personal bot link (used when Mikan's Bot API proxy blocks t.me/share/url).
func (b *Bot) sendReferralShareCard(ctx context.Context, w *words, chat int64) {
	if !b.referralEnabled() {
		return
	}
	rc := b.referralConfig()
	acc := ""
	if g, ok := b.d.Backend.(ReferralGranter); ok {
		acc = g.AccountHandle(chat)
	}
	code := b.x.e.Referrals.CodeFor(chat, acc)
	username := b.botUsername(ctx)
	if username == "" || code == "" {
		return
	}
	refLink := "https://t.me/" + username + "?start=ref_" + code
	brand := b.brand(ctx)
	shareText := renderShareText(w, rc, brand, formatRefReward(w, rc), formatFriendBonus(w, rc), formatGoalReward(w, rc))
	text := html.EscapeString(shareText) + "\n\n" + html.EscapeString(refLink)
	b.d.Outbox.Reply(chat, "refshare:"+strconv.FormatInt(chat, 10), 1, func(ctx context.Context, c *tgate.Client) error {
		_, err := c.Send(ctx, chat, text, nil, false)
		return err
	})
}

// processReferralReward grants referral bonuses to inviter (and optionally friend) after a real subscription payment.
func (b *Bot) processReferralReward(ctx context.Context, noticeID, tgID int64, p events.Payment, u db.User, termDays int64) {
	if !b.referralEnabled() || tgID <= 0 {
		return
	}
	rc := b.referralConfig()
	if p.Kind == "trial" || p.Kind == "package" || p.Kind == "device" {
		return
	}
	isNew := p.Kind == "new" || (p.Kind == "" && p.Created)
	isRenew := p.Kind == "renew" && !isNew
	if !isNew && (!rc.OnRenew || !isRenew) {
		return
	}
	// Reject test payments and below-minimum amounts.
	if p.Currency == "XTR" {
		minStars := max(int64(2), rc.MinAmountStars)
		if p.Amount < minStars {
			return
		}
	} else {
		minRubKopecks := max(int64(101), rc.MinAmountRub*100)
		if p.Amount < minRubKopecks {
			return
		}
	}
	// Optional tariff allowlist filter.
	if len(rc.Tariffs) > 0 {
		tname := strings.TrimSpace(p.TariffName)
		if tname == "" && u.TariffID.Valid {
			tname = b.tariffName(ctx, u.TariffID.Int64, true)
		}
		if !slices.Contains(rc.Tariffs, tname) {
			return
		}
	}
	granter, ok := b.d.Backend.(ReferralGranter)
	if !ok {
		return
	}
	payKey := fmt.Sprintf("p:%d:%s:%d:%d", tgID, p.Kind, p.Amount, b.d.Now().Unix()/60)
	if noticeID > 0 {
		payKey = fmt.Sprintf("n:%d", noticeID)
	}
	inviterTgID, isFirst, claimed := b.x.e.Referrals.ClaimReward(payKey, tgID, rc.MaxRewards, rc.OnRenew)
	if !claimed {
		return
	}

	w := wordsFor(b.lang(ctx))
	brand := b.brand(ctx)
	now := b.d.Now().Unix()

	if rc.EffectiveMode() == "balance" {
		if !granter.HasScope("balance:credit") {
			b.d.Log.Warn("referral: balance:credit scope not granted, skipping reward", "inviter", inviterTgID)
			b.x.e.Referrals.ReleaseClaim(payKey)
			return
		}
		var minor int64
		if rc.BalanceKind == "percent" && p.Currency != "XTR" && rc.BalancePercent > 0 {
			minor = (p.Amount*rc.BalancePercent + 50) / 100
		} else {
			minor = rc.BalanceRub * 100
		}
		if minor <= 0 {
			b.x.e.Referrals.ReleaseClaim(payKey)
			return
		}
		inviterAcc := b.resolveAccountHandle(ctx, inviterTgID, granter)
		if inviterAcc == "" {
			b.d.Log.Warn("referral: no account handle for inviter balance credit", "inviter", inviterTgID)
			b.x.e.Referrals.ReleaseClaim(payKey)
			return
		}
		reason := fmt.Sprintf("Referral reward (friend tg:%d)", tgID)
		if err := granter.CreditBalance(ctx, inviterAcc, minor, "RUB", reason, "ref:inv:"+payKey); err != nil {
			b.d.Log.Warn("referral: CreditBalance failed", "inviter", inviterTgID, "err", err)
			b.x.e.Referrals.ReleaseClaim(payKey)
			return
		}
		b.x.e.Referrals.CommitReward(payKey, tgID, inviterTgID, 0, minor, now)
		b.notifyReferralInviter(inviterTgID, w, rc, brand, 0, minor)
		b.maybeGrantReferralGoal(ctx, granter, inviterTgID, w, rc, brand, now)
		b.flushReferralsNow(ctx)

		if isFirst && rc.FriendBalanceRub > 0 {
			if friendAcc := b.resolveAccountHandle(ctx, tgID, granter); friendAcc != "" {
				fMinor := rc.FriendBalanceRub * 100
				if err := granter.CreditBalance(ctx, friendAcc, fMinor, "RUB", "Referral welcome bonus", "ref:fr:"+payKey); err != nil {
					b.d.Log.Warn("referral: friend CreditBalance failed", "friend", tgID, "err", err)
				} else {
					b.notifyReferralFriend(tgID, w, rc, brand, 0, fMinor)
				}
			}
		}
		return
	}

	// Default mode: grant bonus days via POST /api/v1/users/{id}/extend (scope users:grant).
	days := rc.DaysForTerm(termDays)
	if days <= 0 {
		b.x.e.Referrals.ReleaseClaim(payKey)
		return
	}
	if !granter.HasScope("users:grant") {
		b.d.Log.Warn("referral: users:grant scope not granted, skipping reward", "inviter", inviterTgID)
		b.x.e.Referrals.ReleaseClaim(payKey)
		return
	}
	targetSub, found := b.pickInviterSub(ctx, inviterTgID, rc.ShouldReviveExpired())
	if !found {
		b.d.Log.Info("referral: no eligible finite subscription to extend for inviter", "inviter", inviterTgID, "revive_expired", rc.ShouldReviveExpired())
		b.x.e.Referrals.ReleaseClaim(payKey)
		return
	}
	if err := granter.ExtendUser(ctx, targetSub.ID, days, "ref:inv:"+payKey); err != nil {
		b.d.Log.Warn("referral: ExtendUser failed", "inviter", inviterTgID, "sub", targetSub.ID, "days", days, "err", err)
		b.x.e.Referrals.ReleaseClaim(payKey)
		return
	}
	b.x.e.Referrals.CommitReward(payKey, tgID, inviterTgID, days, 0, now)
	b.notifyReferralInviter(inviterTgID, w, rc, brand, days, 0)
	b.maybeGrantReferralGoal(ctx, granter, inviterTgID, w, rc, brand, now)
	b.flushReferralsNow(ctx)

	if isFirst && rc.FriendBonusDays > 0 && u.ID > 0 {
		if err := granter.ExtendUser(ctx, u.ID, rc.FriendBonusDays, "ref:fr:"+payKey); err != nil {
			b.d.Log.Warn("referral: friend ExtendUser failed", "friend", tgID, "sub", u.ID, "err", err)
		} else {
			b.notifyReferralFriend(tgID, w, rc, brand, rc.FriendBonusDays, 0)
		}
	}
}

func (b *Bot) resolveAccountHandle(ctx context.Context, tgID int64, granter ReferralGranter) string {
	if acc := granter.AccountHandle(tgID); acc != "" {
		return acc
	}
	if b.x != nil && b.x.e.Referrals != nil {
		if acc := b.x.e.Referrals.Profile(tgID).Account; acc != "" {
			return acc
		}
	}
	if b.x != nil && b.x.e.Users != nil {
		if subs, err := b.x.e.Users.FreshOfTg(ctx, tgID); err == nil {
			for _, s := range subs {
				if s.Account != "" {
					return s.Account
				}
			}
		}
	}
	return ""
}

func (b *Bot) flushReferralsNow(ctx context.Context) {
	if b.x == nil || b.x.e.Referrals == nil {
		return
	}
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := b.x.e.Referrals.Flush(fctx); err != nil {
		b.d.Log.Warn("referral: synchronous flush after reward failed", "err", err)
	}
}

// pickInviterSub chooses which subscription of inviterTgID to extend with referral days.
// Priority 1: active paid subscription with a finite ExpiresAt (latest expiry wins).
// Priority 2 (when reviveExpired is true): most recently expired finite non-disabled paid subscription.
func (b *Bot) pickInviterSub(ctx context.Context, inviterTgID int64, reviveExpired bool) (plus.Sub, bool) {
	if b.x == nil || b.x.e.Users == nil {
		return plus.Sub{}, false
	}
	subs, err := b.x.e.Users.FreshOfTg(ctx, inviterTgID)
	if err != nil || len(subs) == 0 {
		return plus.Sub{}, false
	}
	return selectReferralTargetSub(subs, reviveExpired)
}

func selectReferralTargetSub(subs []plus.Sub, reviveExpired bool) (plus.Sub, bool) {
	var bestActive *plus.Sub
	var bestExpired *plus.Sub
	for i := range subs {
		s := &subs[i]
		if s.ExpiresAt == nil || s.State == "disabled" || s.IsTrial() {
			continue
		}
		if s.Works() {
			if bestActive == nil || s.ExpiresAt.After(*bestActive.ExpiresAt) {
				bestActive = s
			}
			continue
		}
		if reviveExpired {
			if bestExpired == nil || s.ExpiresAt.After(*bestExpired.ExpiresAt) {
				bestExpired = s
			}
		}
	}
	if bestActive != nil {
		return *bestActive, true
	}
	if bestExpired != nil {
		return *bestExpired, true
	}
	return plus.Sub{}, false
}

func (b *Bot) notifyReferralInviter(inviterTgID int64, w *words, rc plus.ReferralConfig, brand string, days, minor int64) {
	rewardText := ""
	if minor > 0 {
		rewardText = w.price(minor, "RUB")
	} else {
		rewardText = "+" + w.days(int(days))
	}
	var text string
	if rc.InviterNotifyText != "" {
		text = render(rc.InviterNotifyText, map[string]string{
			"brand":      brand,
			"first_name": b.firstName(inviterTgID),
			"reward":     rewardText,
			"days":       w.days(int(days)),
			"amount":     w.price(minor, "RUB"),
		})
	} else if w == &en {
		if minor > 0 {
			text = fmt.Sprintf("🎉 Your invited friend paid for a subscription — <b>%s</b> has been credited to your balance!", html.EscapeString(rewardText))
		} else {
			text = fmt.Sprintf("🎉 Your invited friend paid for a subscription — <b>%s</b> added to your subscription!", html.EscapeString(rewardText))
		}
	} else {
		if minor > 0 {
			text = fmt.Sprintf("🎉 Твой друг оплатил подписку — на твой баланс начислено <b>%s</b>!", html.EscapeString(rewardText))
		} else {
			text = fmt.Sprintf("🎉 Твой друг оплатил подписку — к твоей подписке добавлено <b>%s</b>!", html.EscapeString(rewardText))
		}
	}
	b.d.Outbox.Notice(inviterTgID, func(ctx context.Context, c *tgate.Client) error {
		_, err := c.Send(ctx, inviterTgID, text, nil, false)
		return err
	}, nil)
}

func (b *Bot) notifyReferralFriend(friendTgID int64, w *words, rc plus.ReferralConfig, brand string, days, minor int64) {
	rewardText := ""
	if minor > 0 {
		rewardText = w.price(minor, "RUB")
	} else {
		rewardText = "+" + w.days(int(days))
	}
	var text string
	if rc.FriendNotifyText != "" {
		text = render(rc.FriendNotifyText, map[string]string{
			"brand":      brand,
			"first_name": b.firstName(friendTgID),
			"reward":     rewardText,
			"days":       w.days(int(days)),
			"amount":     w.price(minor, "RUB"),
		})
	} else if w == &en {
		if minor > 0 {
			text = fmt.Sprintf("🎁 Referral welcome bonus: <b>%s</b> credited to your balance!", html.EscapeString(rewardText))
		} else {
			text = fmt.Sprintf("🎁 Referral welcome bonus: <b>%s</b> added to your subscription!", html.EscapeString(rewardText))
		}
	} else {
		if minor > 0 {
			text = fmt.Sprintf("🎁 Бонус по приглашению друга: на твой баланс начислено <b>%s</b>!", html.EscapeString(rewardText))
		} else {
			text = fmt.Sprintf("🎁 Бонус по приглашению друга: к твоей подписке добавлено <b>%s</b>!", html.EscapeString(rewardText))
		}
	}
	b.d.Outbox.Notice(friendTgID, func(ctx context.Context, c *tgate.Client) error {
		_, err := c.Send(ctx, friendTgID, text, nil, false)
		return err
	}, nil)
}

func (b *Bot) maybeGrantReferralGoal(ctx context.Context, granter ReferralGranter, inviterTgID int64, w *words, rc plus.ReferralConfig, brand string, now int64) {
	if !rc.GoalEnabled || rc.GoalTarget <= 0 || b.x == nil || b.x.e.Referrals == nil {
		return
	}
	prof := b.x.e.Referrals.Profile(inviterTgID)
	step, due := plus.NextGoalStep(rc, prof)
	if !due {
		return
	}
	goalKey := fmt.Sprintf("goal:%d:%d", inviterTgID, step)
	if !b.x.e.Referrals.ClaimGoal(goalKey, inviterTgID) {
		return
	}
	if rc.EffectiveMode() == "balance" {
		minor := rc.GoalRewardRub * 100
		if minor <= 0 || !granter.HasScope("balance:credit") {
			b.x.e.Referrals.ReleaseGoal(goalKey)
			return
		}
		inviterAcc := b.resolveAccountHandle(ctx, inviterTgID, granter)
		if inviterAcc == "" {
			b.x.e.Referrals.ReleaseGoal(goalKey)
			return
		}
		reason := fmt.Sprintf("Referral goal bonus (%d friends, #%d)", rc.GoalTarget, step)
		if err := granter.CreditBalance(ctx, inviterAcc, minor, "RUB", reason, "ref:"+goalKey); err != nil {
			b.d.Log.Warn("referral: goal CreditBalance failed", "inviter", inviterTgID, "step", step, "err", err)
			b.x.e.Referrals.ReleaseGoal(goalKey)
			return
		}
		b.x.e.Referrals.CommitGoal(goalKey, inviterTgID, step, 0, minor, now)
		b.notifyReferralGoal(inviterTgID, w, rc, brand, 0, minor)
		return
	}
	days := rc.GoalRewardDays
	if days <= 0 || !granter.HasScope("users:grant") {
		b.x.e.Referrals.ReleaseGoal(goalKey)
		return
	}
	targetSub, found := b.pickInviterSub(ctx, inviterTgID, rc.ShouldReviveExpired())
	if !found {
		b.x.e.Referrals.ReleaseGoal(goalKey)
		return
	}
	if err := granter.ExtendUser(ctx, targetSub.ID, days, "ref:"+goalKey); err != nil {
		b.d.Log.Warn("referral: goal ExtendUser failed", "inviter", inviterTgID, "sub", targetSub.ID, "step", step, "err", err)
		b.x.e.Referrals.ReleaseGoal(goalKey)
		return
	}
	b.x.e.Referrals.CommitGoal(goalKey, inviterTgID, step, days, 0, now)
	b.notifyReferralGoal(inviterTgID, w, rc, brand, days, 0)
}

func (b *Bot) notifyReferralGoal(inviterTgID int64, w *words, rc plus.ReferralConfig, brand string, days, minor int64) {
	rewardText := ""
	if minor > 0 {
		rewardText = w.price(minor, "RUB")
	} else {
		rewardText = "+" + w.days(int(days))
	}
	var text string
	if rc.GoalNotifyText != "" {
		text = render(rc.GoalNotifyText, map[string]string{
			"brand":           brand,
			"first_name":      b.firstName(inviterTgID),
			"reward":          rewardText,
			"days":            w.days(int(days)),
			"amount":          w.price(minor, "RUB"),
			"ref_goal_target": strconv.FormatInt(rc.GoalTarget, 10),
		})
	} else if w == &en {
		if minor > 0 {
			text = fmt.Sprintf("🏆 Goal reached (%d friends)! Extra bonus <b>%s</b> has been credited to your balance!", rc.GoalTarget, html.EscapeString(rewardText))
		} else {
			text = fmt.Sprintf("🏆 Goal reached (%d friends)! Extra bonus <b>%s</b> added to your subscription!", rc.GoalTarget, html.EscapeString(rewardText))
		}
	} else {
		if minor > 0 {
			text = fmt.Sprintf("🏆 Бонусная цель достигнута (%s)! На твой баланс дополнительно начислено <b>%s</b>!", html.EscapeString(formatFriendsWord(w, rc.GoalTarget)), html.EscapeString(rewardText))
		} else {
			text = fmt.Sprintf("🏆 Бонусная цель достигнута (%s)! К твоей подписке дополнительно добавлено <b>%s</b>!", html.EscapeString(formatFriendsWord(w, rc.GoalTarget)), html.EscapeString(rewardText))
		}
	}
	b.d.Outbox.Notice(inviterTgID, func(ctx context.Context, c *tgate.Client) error {
		_, err := c.Send(ctx, inviterTgID, text, nil, false)
		return err
	}, nil)
}
