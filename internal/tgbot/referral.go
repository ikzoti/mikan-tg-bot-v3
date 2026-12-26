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
	// Only brand-new users without any subscriptions may be attributed.
	if list, _, hasSub := b.subs(ctx, chat); hasSub || len(list) > 0 {
		return ""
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

	rewardStr := formatRefReward(w, rc)
	friendStr := formatFriendBonus(w, rc)
	earnedStr := formatRefEarned(w, rc, prof)
	vars := map[string]string{
		"brand":           b.brand(ctx),
		"first_name":      b.firstName(chat),
		"ref_link":        refLink,
		"ref_code":        code,
		"ref_invited":     strconv.FormatInt(prof.Invited, 10),
		"ref_paid":        strconv.FormatInt(prof.Paid, 10),
		"ref_earned":      earnedStr,
		"ref_earned_days": w.days(int(prof.EarnedDays)),
		"ref_earned_rub":  w.price(prof.EarnedMinor, "RUB"),
		"ref_reward":      rewardStr,
		"friend_bonus":    friendStr,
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
		shareText := rc.ShareText
		if shareText == "" {
			if w == &en {
				shareText = fmt.Sprintf("Try %s — fast and reliable VPN!", b.brand(ctx))
			} else {
				shareText = fmt.Sprintf("Попробуй %s — быстрый и стабильный VPN!", b.brand(ctx))
			}
		}
		shareURL := "https://t.me/share/url?url=" + url.QueryEscape(refLink) + "&text=" + url.QueryEscape(shareText)
		shareLbl := "📤 Поделиться с другом"
		copyLbl := "📋 Скопировать ссылку"
		if w == &en {
			shareLbl = "📤 Share with a friend"
			copyLbl = "📋 Copy link"
		}
		rows = append(rows,
			[]tgate.Button{{Text: shareLbl, URL: shareURL}},
			[]tgate.Button{{Text: copyLbl, CopyText: &tgate.CopyText{Text: refLink}}},
		)
	}
	rows = append(rows, back)
	return text, &tgate.Keyboard{InlineKeyboard: rows}
}

// processReferralReward grants referral bonuses to inviter (and optionally friend) after a real subscription payment.
func (b *Bot) processReferralReward(ctx context.Context, noticeID, tgID int64, p events.Payment, u db.User, termDays int64) {
	if !b.referralEnabled() || tgID <= 0 {
		return
	}
	rc := b.referralConfig()
	isNew := p.Kind == "new" || p.Created
	isRenew := p.Kind == "renew" && !isNew
	if !isNew && !(rc.OnRenew && isRenew) {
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
		if subs, err := b.x.e.Users.OfTg(ctx, tgID); err == nil {
			for _, s := range subs {
				if s.Account != "" {
					return s.Account
				}
			}
		}
	}
	return ""
}

// pickInviterSub chooses which subscription of inviterTgID to extend with referral days.
// Priority 1: active subscription with a finite ExpiresAt (latest expiry wins).
// Priority 2 (when reviveExpired is true): most recently expired finite non-disabled subscription.
func (b *Bot) pickInviterSub(ctx context.Context, inviterTgID int64, reviveExpired bool) (plus.Sub, bool) {
	if b.x == nil || b.x.e.Users == nil {
		return plus.Sub{}, false
	}
	subs, err := b.x.e.Users.OfTg(ctx, inviterTgID)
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
		if s.ExpiresAt == nil || s.State == "disabled" {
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
