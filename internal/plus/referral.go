package plus

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const referralsKey = "referrals"

var (
	botUsernameRe = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)
	refCodeRe     = regexp.MustCompile(`^[a-z0-9]{4,24}$`)
)

// ReferralConfig controls the flexible referral program stored inside Settings.
type ReferralConfig struct {
	Enabled           bool             `json:"enabled"`
	BotUsername       string           `json:"bot_username,omitempty"`
	RewardMode        string           `json:"reward_mode,omitempty"`         // "days" (default) | "balance"
	RewardDays        int64            `json:"reward_days,omitempty"`         // default 7
	TermDays          map[string]int64 `json:"term_days,omitempty"`           // e.g. {"30":7,"90":14,"180":21,"365":30}
	FriendBonusDays   int64            `json:"friend_bonus_days,omitempty"`   // optional bonus days to friend on first payment
	BalanceKind       string           `json:"balance_kind,omitempty"`        // "fixed" (default) | "percent"
	BalanceRub        int64            `json:"balance_rub,omitempty"`         // whole RUB (fixed reward or fallback for Stars)
	BalancePercent    int64            `json:"balance_percent,omitempty"`     // 1..100 (% of friend's RUB payment)
	FriendBalanceRub  int64            `json:"friend_balance_rub,omitempty"`  // optional fixed RUB bonus to friend on first payment
	OnRenew           bool             `json:"on_renew,omitempty"`            // false = first paid sub only; true = also renewals
	MinAmountRub      int64            `json:"min_amount_rub,omitempty"`      // minimum payment in RUB (0 = any > 1 RUB)
	MinAmountStars    int64            `json:"min_amount_stars,omitempty"`    // minimum payment in Stars
	Tariffs           []string         `json:"tariffs,omitempty"`             // empty = any paid tariff
	MaxRewards        int64            `json:"max_rewards,omitempty"`         // max rewarded referrals per inviter (0 = unlimited)
	ReviveExpired     *bool            `json:"revive_expired,omitempty"`      // nil/true = extend latest expired sub when none active
	ShareText         string           `json:"share_text,omitempty"`          // prefilled text for Telegram share button
	InviterNotifyText string           `json:"inviter_notify_text,omitempty"` // custom notification sent to inviter
	FriendNotifyText  string           `json:"friend_notify_text,omitempty"`  // custom notification sent to friend on friend bonus
	GoalEnabled       bool             `json:"goal_enabled,omitempty"`        // enable milestone bonus goal for N paid friends
	GoalTarget        int64            `json:"goal_target,omitempty"`         // number of paid friends per milestone (1..100, default 3)
	GoalRepeatable    bool             `json:"goal_repeatable,omitempty"`     // true = every N friends; false = one-time milestone
	GoalRewardDays    int64            `json:"goal_reward_days,omitempty"`    // extra bonus days on milestone ("days" mode)
	GoalRewardRub     int64            `json:"goal_reward_rub,omitempty"`     // extra bonus RUB on milestone ("balance" mode)
	GoalNotifyText    string           `json:"goal_notify_text,omitempty"`    // custom congratulation sent on milestone completion
}

func DefaultReferralConfig() ReferralConfig {
	revive := true
	return ReferralConfig{
		Enabled:        false,
		RewardMode:     "days",
		RewardDays:     7,
		BalanceKind:    "fixed",
		BalanceRub:     50,
		MinAmountRub:   50,
		ReviveExpired:  &revive,
		GoalTarget:     3,
		GoalRewardDays: 30,
		GoalRewardRub:  200,
	}
}

// ShouldReviveExpired returns true by default so referrals can reactivate expired inviters.
func (c ReferralConfig) ShouldReviveExpired() bool {
	return c.ReviveExpired == nil || *c.ReviveExpired
}

// EffectiveMode returns "balance" or "days".
func (c ReferralConfig) EffectiveMode() string {
	if c.RewardMode == "balance" {
		return "balance"
	}
	return "days"
}

// DaysForTerm returns the inviter reward in days for a friend's paid term (0 if disabled).
func (c ReferralConfig) DaysForTerm(termDays int64) int64 {
	if termDays > 0 && len(c.TermDays) > 0 {
		if d, ok := c.TermDays[strconv.FormatInt(termDays, 10)]; ok && d > 0 {
			return d
		}
	}
	return max(int64(0), c.RewardDays)
}

func (c *ReferralConfig) Normalize() {
	c.BotUsername = strings.TrimPrefix(strings.TrimSpace(c.BotUsername), "@")
	c.RewardMode = strings.TrimSpace(c.RewardMode)
	if c.RewardMode != "balance" {
		c.RewardMode = "days"
	}
	c.BalanceKind = strings.TrimSpace(c.BalanceKind)
	if c.BalanceKind != "percent" {
		c.BalanceKind = "fixed"
	}
	if len(c.TermDays) > 0 {
		clean := make(map[string]int64, len(c.TermDays))
		for k, v := range c.TermDays {
			k = strings.TrimSpace(k)
			if d, err := strconv.ParseInt(k, 10, 64); err == nil && d > 0 && d <= 3650 && v > 0 {
				clean[strconv.FormatInt(d, 10)] = v
			}
		}
		if len(clean) == 0 {
			c.TermDays = nil
		} else {
			c.TermDays = clean
		}
	}
	var tariffs []string
	for _, t := range c.Tariffs {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(tariffs, t) {
			tariffs = append(tariffs, t)
		}
	}
	c.Tariffs = tariffs
	c.ShareText = strings.TrimSpace(strings.ReplaceAll(c.ShareText, "\r\n", "\n"))
	c.InviterNotifyText = strings.TrimSpace(strings.ReplaceAll(c.InviterNotifyText, "\r\n", "\n"))
	c.FriendNotifyText = strings.TrimSpace(strings.ReplaceAll(c.FriendNotifyText, "\r\n", "\n"))
	c.GoalNotifyText = strings.TrimSpace(strings.ReplaceAll(c.GoalNotifyText, "\r\n", "\n"))
	if c.GoalTarget < 0 {
		c.GoalTarget = 0
	}
}

func (c *ReferralConfig) Valid() error {
	if c.BotUsername != "" && !botUsernameRe.MatchString(c.BotUsername) {
		return &FieldError{"referral.bot_username", "укажите @username бота (латиница, цифры и _, 3–32 символа)"}
	}
	if c.RewardDays < 0 || c.RewardDays > 365 {
		return &FieldError{"referral.reward_days", "награда в днях — от 0 до 365"}
	}
	for k, v := range c.TermDays {
		if d, err := strconv.ParseInt(k, 10, 64); err != nil || d <= 0 || d > 3650 || v < 0 || v > 365 {
			return &FieldError{"referral.term_days", "срок должен быть от 1 до 3650 дней, награда — от 0 до 365"}
		}
	}
	if c.FriendBonusDays < 0 || c.FriendBonusDays > 365 {
		return &FieldError{"referral.friend_bonus_days", "бонус другу в днях — от 0 до 365"}
	}
	if c.BalanceRub < 0 || c.BalanceRub > 100000 {
		return &FieldError{"referral.balance_rub", "награда на баланс — от 0 до 100 000 ₽"}
	}
	if c.BalancePercent < 0 || c.BalancePercent > 100 {
		return &FieldError{"referral.balance_percent", "процент на баланс — от 0 до 100%"}
	}
	if c.FriendBalanceRub < 0 || c.FriendBalanceRub > 100000 {
		return &FieldError{"referral.friend_balance_rub", "бонус другу на баланс — от 0 до 100 000 ₽"}
	}
	if c.MinAmountRub < 0 || c.MinAmountRub > 100000 {
		return &FieldError{"referral.min_amount_rub", "минимальная сумма в рублях — от 0 до 100 000 ₽"}
	}
	if c.MinAmountStars < 0 || c.MinAmountStars > 100000 {
		return &FieldError{"referral.min_amount_stars", "минимальная сумма в Stars — от 0 до 100 000"}
	}
	if c.MaxRewards < 0 || c.MaxRewards > 100000 {
		return &FieldError{"referral.max_rewards", "лимит наград — от 0 до 100 000"}
	}
	if len(c.Tariffs) > 20 {
		return &FieldError{"referral.tariffs", "не больше 20 тарифов в фильтре"}
	}
	if utf8.RuneCountInString(c.ShareText) > 500 {
		return &FieldError{"referral.share_text", "текст для «Поделиться» — до 500 символов"}
	}
	if utf8.RuneCountInString(c.InviterNotifyText) > 2000 {
		return &FieldError{"referral.inviter_notify_text", "уведомление пригласившему — до 2000 символов"}
	}
	if utf8.RuneCountInString(c.FriendNotifyText) > 2000 {
		return &FieldError{"referral.friend_notify_text", "уведомление другу — до 2000 символов"}
	}
	if c.GoalTarget < 0 || c.GoalTarget > 100 {
		return &FieldError{"referral.goal_target", "цель по друзьям — от 1 до 100"}
	}
	if c.GoalRewardDays < 0 || c.GoalRewardDays > 365 {
		return &FieldError{"referral.goal_reward_days", "бонус за цель в днях — от 0 до 365"}
	}
	if c.GoalRewardRub < 0 || c.GoalRewardRub > 100000 {
		return &FieldError{"referral.goal_reward_rub", "бонус за цель на баланс — от 0 до 100 000 ₽"}
	}
	if utf8.RuneCountInString(c.GoalNotifyText) > 2000 {
		return &FieldError{"referral.goal_notify_text", "уведомление за цель — до 2000 символов"}
	}
	if c.GoalEnabled {
		if c.GoalTarget < 1 {
			return &FieldError{"referral.goal_target", "укажите цель от 1 до 100 друзей"}
		}
		if c.EffectiveMode() == "balance" && c.GoalRewardRub <= 0 {
			return &FieldError{"referral.goal_reward_rub", "укажите бонус на баланс за достижение цели"}
		}
		if c.EffectiveMode() == "days" && c.GoalRewardDays <= 0 {
			return &FieldError{"referral.goal_reward_days", "укажите бонус в днях за достижение цели"}
		}
	}
	return nil
}

// GoalProgress computes the referrer's current progress toward the configured milestone goal.
func GoalProgress(rc ReferralConfig, prof RefProfile) (current, target, left int64, completed bool) {
	if !rc.GoalEnabled || rc.GoalTarget <= 0 {
		return 0, 0, 0, false
	}
	target = rc.GoalTarget
	if rc.GoalRepeatable {
		current = prof.Paid % target
		left = target - current
		return current, target, left, false
	}
	if prof.Paid >= target {
		return target, target, 0, true
	}
	return prof.Paid, target, target - prof.Paid, false
}

// NextGoalStep returns the next unclaimed milestone index (1-based) if the referrer has crossed a goal threshold.
func NextGoalStep(rc ReferralConfig, prof RefProfile) (step int64, due bool) {
	if !rc.GoalEnabled || rc.GoalTarget <= 0 {
		return 0, false
	}
	reached := prof.Paid / rc.GoalTarget
	if !rc.GoalRepeatable && reached > 1 {
		reached = 1
	}
	if reached <= prof.GoalClaims {
		return 0, false
	}
	return prof.GoalClaims + 1, true
}

// RefProfile holds one referrer's opaque link code and lifetime counters.
type RefProfile struct {
	Code        string `json:"code"`
	Account     string `json:"account,omitempty"`
	Invited     int64  `json:"invited,omitempty"`
	Paid        int64  `json:"paid,omitempty"`
	EarnedDays  int64  `json:"earned_days,omitempty"`
	EarnedMinor int64  `json:"earned_minor,omitempty"`
	GoalClaims  int64  `json:"goal_claims,omitempty"`
}

// RefAttribution links an invited Telegram user to the inviter who brought them.
type RefAttribution struct {
	InviterTgID int64 `json:"inviter"`
	At          int64 `json:"at"`
	Rewarded    int64 `json:"rewarded,omitempty"`
}

// RefSummary aggregates referral program statistics for the admin UI.
type RefSummary struct {
	Inviters    int   `json:"inviters"`
	Invited     int64 `json:"invited"`
	Paid        int64 `json:"paid"`
	EarnedDays  int64 `json:"earned_days"`
	EarnedMinor int64 `json:"earned_minor"`
	GoalAwards  int64 `json:"goal_awards"`
}

type referralState struct {
	Profiles   map[int64]*RefProfile     `json:"profiles"`
	InvitedBy  map[int64]*RefAttribution `json:"invited_by"`
	RewardedTx map[string]int64          `json:"rewarded_tx,omitempty"`
}

// Referrals stores referral codes, attributions, and idempotent reward ledger in panel KV.
type Referrals struct {
	kv     *KV
	log    *slog.Logger
	now    func() time.Time
	loaded atomic.Bool

	mu       sync.Mutex
	st       referralState
	byCode   map[string]int64
	inFlight map[string]bool
	ver      int64
	dirty    bool
}

func NewReferrals(kv *KV, log *slog.Logger, now func() time.Time) *Referrals {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if now == nil {
		now = time.Now
	}
	return &Referrals{
		kv:       kv,
		log:      log,
		now:      now,
		st:       emptyReferralState(),
		byCode:   map[string]int64{},
		inFlight: map[string]bool{},
	}
}

func emptyReferralState() referralState {
	return referralState{
		Profiles:   map[int64]*RefProfile{},
		InvitedBy:  map[int64]*RefAttribution{},
		RewardedTx: map[string]int64{},
	}
}

func (r *Referrals) Loaded() bool { return r.loaded.Load() }

func (r *Referrals) Load(ctx context.Context) error {
	if r.kv == nil {
		r.loaded.Store(true)
		return nil
	}
	raw, ver, err := r.kv.Get(ctx, referralsKey)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	st := emptyReferralState()
	if err == nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, &st); err != nil {
			return fmt.Errorf("referrals: decode: %w", err)
		}
		if st.Profiles == nil {
			st.Profiles = map[int64]*RefProfile{}
		}
		if st.InvitedBy == nil {
			st.InvitedBy = map[int64]*RefAttribution{}
		}
		if st.RewardedTx == nil {
			st.RewardedTx = map[string]int64{}
		}
	}
	r.mu.Lock()
	mergeReferrals(&r.st, &st)
	r.rebuildCodesLocked()
	r.ver = ver
	r.mu.Unlock()
	r.loaded.Store(true)
	return nil
}

func mergeReferrals(dst, remote *referralState) {
	for tg, rp := range remote.Profiles {
		if rp == nil {
			continue
		}
		cur := dst.Profiles[tg]
		if cur == nil {
			cp := *rp
			dst.Profiles[tg] = &cp
			continue
		}
		if cur.Code == "" {
			cur.Code = rp.Code
		}
		if cur.Account == "" {
			cur.Account = rp.Account
		}
		cur.Invited = max(cur.Invited, rp.Invited)
		cur.Paid = max(cur.Paid, rp.Paid)
		cur.EarnedDays = max(cur.EarnedDays, rp.EarnedDays)
		cur.EarnedMinor = max(cur.EarnedMinor, rp.EarnedMinor)
		cur.GoalClaims = max(cur.GoalClaims, rp.GoalClaims)
	}
	for tg, ra := range remote.InvitedBy {
		if ra == nil {
			continue
		}
		cur := dst.InvitedBy[tg]
		if cur == nil {
			cp := *ra
			dst.InvitedBy[tg] = &cp
			continue
		}
		cur.Rewarded = max(cur.Rewarded, ra.Rewarded)
	}
	for k, ts := range remote.RewardedTx {
		if ts > dst.RewardedTx[k] {
			dst.RewardedTx[k] = ts
		}
	}
}

func (r *Referrals) rebuildCodesLocked() {
	r.byCode = make(map[string]int64, len(r.st.Profiles))
	for tg, p := range r.st.Profiles {
		if p != nil && p.Code != "" {
			r.byCode[p.Code] = tg
		}
	}
}

func (r *Referrals) Run(ctx context.Context) {
	delay := time.Second
	for !r.loaded.Load() {
		if err := r.Load(ctx); err != nil {
			r.log.Warn("referrals: initial load failed", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
				delay = min(delay*2, 30*time.Second)
			}
			continue
		}
		break
	}
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = r.Flush(fctx)
			cancel()
			return
		case <-t.C:
			if err := r.Flush(ctx); err != nil {
				r.log.Warn("referrals: flush failed", "err", err)
			}
		}
	}
}

func (r *Referrals) Flush(ctx context.Context) error {
	if r.kv == nil {
		return nil
	}
	for range 3 {
		r.mu.Lock()
		if !r.dirty {
			r.mu.Unlock()
			return nil
		}
		// Prune idempotency keys older than 180 days to keep KV compact.
		cutoff := r.now().Add(-180 * 24 * time.Hour).Unix()
		for k, ts := range r.st.RewardedTx {
			if ts > 0 && ts < cutoff {
				delete(r.st.RewardedTx, k)
			}
		}
		body, err := json.Marshal(r.st)
		ver := r.ver
		r.mu.Unlock()
		if err != nil {
			return err
		}
		newVer, err := r.kv.Put(ctx, referralsKey, body, ver, 0)
		if errors.Is(err, ErrConflict) {
			if loadErr := r.Load(ctx); loadErr != nil {
				return loadErr
			}
			continue
		}
		if err != nil {
			return err
		}
		r.mu.Lock()
		r.ver = newVer
		r.dirty = false
		r.mu.Unlock()
		return nil
	}
	return ErrConflict
}

const codeAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

func randomRefCode(n int) string {
	b := make([]byte, n)
	maxIdx := big.NewInt(int64(len(codeAlphabet)))
	for i := range b {
		v, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			b[i] = codeAlphabet[i%len(codeAlphabet)]
			continue
		}
		b[i] = codeAlphabet[v.Int64()]
	}
	return string(b)
}

// CodeFor returns (creating if needed) the referrer's opaque code and updates their account handle.
func (r *Referrals) CodeFor(tgID int64, account string) string {
	if tgID <= 0 {
		return ""
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.st.Profiles[tgID]
	if p == nil {
		p = &RefProfile{}
		r.st.Profiles[tgID] = p
	}
	if p.Code == "" {
		for range 32 {
			cand := randomRefCode(8)
			if _, used := r.byCode[cand]; !used {
				p.Code = cand
				r.byCode[cand] = tgID
				r.dirty = true
				break
			}
		}
	}
	if account != "" && p.Account != account {
		p.Account = account
		r.dirty = true
	}
	return p.Code
}

// RecordAccount caches the latest Mikan v3 acc_... handle for tgID if a profile exists.
func (r *Referrals) RecordAccount(tgID int64, account string) {
	if tgID <= 0 || account == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.st.Profiles[tgID]
	if p == nil {
		return
	}
	if p.Account != account {
		p.Account = account
		r.dirty = true
	}
}

// ResolveCode returns the inviter Telegram ID owning code.
func (r *Referrals) ResolveCode(code string) (int64, bool) {
	code = strings.ToLower(strings.TrimSpace(code))
	if !refCodeRe.MatchString(code) {
		return 0, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	tg, ok := r.byCode[code]
	return tg, ok && tg > 0
}

// Bind records inviterTgID for invitedTgID once; returns false on self-referral or already-bound user.
func (r *Referrals) Bind(invitedTgID, inviterTgID, now int64) bool {
	if invitedTgID <= 0 || inviterTgID <= 0 || invitedTgID == inviterTgID {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.st.InvitedBy[invitedTgID]; exists {
		return false
	}
	r.st.InvitedBy[invitedTgID] = &RefAttribution{
		InviterTgID: inviterTgID,
		At:          now,
	}
	p := r.st.Profiles[inviterTgID]
	if p == nil {
		p = &RefProfile{}
		r.st.Profiles[inviterTgID] = p
	}
	p.Invited++
	r.dirty = true
	return true
}

// Attribution returns a copy of invitedTgID's inviter record.
func (r *Referrals) Attribution(invitedTgID int64) (RefAttribution, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.st.InvitedBy[invitedTgID]
	if a == nil || a.InviterTgID <= 0 {
		return RefAttribution{}, false
	}
	return *a, true
}

// Profile returns a copy of tgID's referrer profile.
func (r *Referrals) Profile(tgID int64) RefProfile {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.st.Profiles[tgID]
	if p == nil {
		return RefProfile{}
	}
	return *p
}

// ClaimReward atomically reserves paymentKey so concurrent events cannot double-grant.
// Returns (inviterTgID, isFirstReward, ok). Caller MUST call CommitReward or ReleaseClaim.
func (r *Referrals) ClaimReward(paymentKey string, invitedTgID, maxRewards int64, allowRenew bool) (int64, bool, bool) {
	if paymentKey == "" || invitedTgID <= 0 {
		return 0, false, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inFlight[paymentKey] || r.st.RewardedTx[paymentKey] != 0 {
		return 0, false, false
	}
	attr := r.st.InvitedBy[invitedTgID]
	if attr == nil || attr.InviterTgID <= 0 || attr.InviterTgID == invitedTgID {
		return 0, false, false
	}
	if !allowRenew && attr.Rewarded > 0 {
		return 0, false, false
	}
	if maxRewards > 0 {
		if p := r.st.Profiles[attr.InviterTgID]; p != nil && p.Paid >= maxRewards {
			return 0, false, false
		}
	}
	r.inFlight[paymentKey] = true
	return attr.InviterTgID, attr.Rewarded == 0, true
}

// ReleaseClaim frees an in-flight claim after a transient grant error so a retry may succeed.
func (r *Referrals) ReleaseClaim(paymentKey string) {
	r.mu.Lock()
	delete(r.inFlight, paymentKey)
	r.mu.Unlock()
}

// CommitReward marks paymentKey as permanently rewarded and updates counters.
func (r *Referrals) CommitReward(paymentKey string, invitedTgID, inviterTgID, days, minor, now int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.inFlight, paymentKey)
	r.st.RewardedTx[paymentKey] = now
	if attr := r.st.InvitedBy[invitedTgID]; attr != nil {
		attr.Rewarded++
	}
	p := r.st.Profiles[inviterTgID]
	if p == nil {
		p = &RefProfile{}
		r.st.Profiles[inviterTgID] = p
	}
	p.Paid++
	p.EarnedDays += max(int64(0), days)
	p.EarnedMinor += max(int64(0), minor)
	r.dirty = true
}

// ClaimGoal atomically reserves goalKey so concurrent events cannot double-grant a milestone bonus.
func (r *Referrals) ClaimGoal(goalKey string, inviterTgID int64) bool {
	if goalKey == "" || inviterTgID <= 0 {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.inFlight[goalKey] || r.st.RewardedTx[goalKey] != 0 {
		return false
	}
	r.inFlight[goalKey] = true
	return true
}

// ReleaseGoal frees an in-flight goal claim after a transient grant error.
func (r *Referrals) ReleaseGoal(goalKey string) {
	r.mu.Lock()
	delete(r.inFlight, goalKey)
	r.mu.Unlock()
}

// CommitGoal records a milestone bonus permanently and increments the inviter's counters.
func (r *Referrals) CommitGoal(goalKey string, inviterTgID, step, days, minor, now int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.inFlight, goalKey)
	r.st.RewardedTx[goalKey] = now
	p := r.st.Profiles[inviterTgID]
	if p == nil {
		p = &RefProfile{}
		r.st.Profiles[inviterTgID] = p
	}
	if step > p.GoalClaims {
		p.GoalClaims = step
	} else {
		p.GoalClaims++
	}
	p.EarnedDays += max(int64(0), days)
	p.EarnedMinor += max(int64(0), minor)
	r.dirty = true
}

// Summary aggregates overall referral performance for the admin UI.
func (r *Referrals) Summary() RefSummary {
	r.mu.Lock()
	defer r.mu.Unlock()
	var s RefSummary
	for _, p := range r.st.Profiles {
		if p == nil {
			continue
		}
		if p.Invited > 0 || p.Paid > 0 {
			s.Inviters++
		}
		s.Invited += p.Invited
		s.Paid += p.Paid
		s.EarnedDays += p.EarnedDays
		s.EarnedMinor += p.EarnedMinor
		s.GoalAwards += p.GoalClaims
	}
	return s
}
