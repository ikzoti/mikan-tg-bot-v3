package tgbot

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"mikanbot/internal/db"
	"mikanbot/internal/events"
	"mikanbot/internal/plus"
	"mikanbot/internal/tgate"
	"mikanbot/internal/v3"
)

func TestSelectReferralTargetSub(t *testing.T) {
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	expOld := now.Add(-10 * 24 * time.Hour)
	expRecent := now.Add(-2 * 24 * time.Hour)
	actSoon := now.Add(5 * 24 * time.Hour)
	actLater := now.Add(30 * 24 * time.Hour)

	// Prefers active finite subscription with latest expiry; ignores forever & disabled.
	sub, ok := selectReferralTargetSub([]plus.Sub{
		{ID: 1, State: "active", ExpiresAt: nil},
		{ID: 2, State: "disabled", ExpiresAt: &actLater},
		{ID: 3, State: "active", ExpiresAt: &actSoon},
		{ID: 4, State: "active", ExpiresAt: &actLater},
	}, true)
	if !ok || sub.ID != 4 {
		t.Fatalf("active pick = (%d, %v), want (4, true)", sub.ID, ok)
	}

	// Only expired subs: revives most recently expired when reviveExpired=true.
	expiredOnly := []plus.Sub{
		{ID: 10, State: "expired", ExpiresAt: &expOld},
		{ID: 11, State: "expired", ExpiresAt: &expRecent},
	}
	sub, ok = selectReferralTargetSub(expiredOnly, true)
	if !ok || sub.ID != 11 {
		t.Fatalf("revive pick = (%d, %v), want (11, true)", sub.ID, ok)
	}
	if _, ok := selectReferralTargetSub(expiredOnly, false); ok {
		t.Fatal("reviveExpired=false should not pick expired subscription")
	}
}

func TestLookKeysReferralShare(t *testing.T) {
	lc := &lookCtx{w: &ru}
	k, _ := lc.keys(map[string]any{"text": "📤 Поделиться с другом", "url": "https://t.me/share/url?url=x&text=y"})
	if k != "ref_share" {
		t.Fatalf("share url key = %q, want ref_share", k)
	}
	k2, _ := lc.keys(map[string]any{"text": "🎁 Пригласить друга", "callback_data": "rf"})
	if k2 != "referral" {
		t.Fatalf("rf callback key = %q, want referral", k2)
	}
}

type fakeRefGranter struct {
	Backend
	mu        sync.Mutex
	scopes    map[string]bool
	accounts  map[int64]string
	extends   []struct{ userID, days int64; idem string }
	credits   []struct{ acc string; minor int64; idem string }
}

func (f *fakeRefGranter) ExtendUser(_ context.Context, userID, days int64, idem string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.extends = append(f.extends, struct{ userID, days int64; idem string }{userID, days, idem})
	return nil
}

func (f *fakeRefGranter) CreditBalance(_ context.Context, account string, minor int64, _, _, idem string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.credits = append(f.credits, struct{ acc string; minor int64; idem string }{account, minor, idem})
	return nil
}

func (f *fakeRefGranter) AccountHandle(tgID int64) string { return f.accounts[tgID] }
func (f *fakeRefGranter) HasScope(s string) bool          { return f.scopes[s] }
func (f *fakeRefGranter) Brand(context.Context) string    { return "Shine VPN" }
func (f *fakeRefGranter) Config(context.Context) Config   { return Config{Lang: "ru"} }

func TestProcessReferralRewardDaysAndBalance(t *testing.T) {
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	exp := now.Add(20 * 24 * time.Hour)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// Fake v3 API server returning inviter's subscription for Users.OfTg.
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/tariffs":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "name": "Shine"}})
		case "/api/v1/users":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"id": 501, "name": "InviterSub", "state": "active",
					"tariff_id": 1, "tg_id": 100, "account": "acc_100",
					"expires_at": exp.Format(time.RFC3339),
				}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	// Fake Telegram API so Outbox notices succeed silently.
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer tgSrv.Close()

	v3c := v3.NewClient(v3.Config{APIURL: apiSrv.URL, BootstrapRaw: "mab_test"})
	if _, err := v3c.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	users := plus.NewUsers(v3c, log)
	refs := plus.NewReferrals(nil, log, func() time.Time { return now })
	refs.CodeFor(100, "acc_100")
	refs.Bind(200, 100, now.Unix())

	set := plus.NewStore(nil, log)
	cfg := plus.Default()
	cfg.Referral.Enabled = true
	cfg.Referral.RewardMode = "days"
	cfg.Referral.RewardDays = 7
	cfg.Referral.TermDays = map[string]int64{"90": 14}
	cfg.Referral.FriendBonusDays = 3
	cfg.Referral.MinAmountRub = 100
	set.Use(cfg)

	granter := &fakeRefGranter{
		scopes:   map[string]bool{"users:grant": true, "balance:credit": true},
		accounts: map[int64]string{100: "acc_100", 200: "acc_200"},
	}
	tgClient := tgate.NewClient(tgSrv.URL, "1:mbt_test", nil)
	outbox := tgate.NewOutbox(tgClient, tgate.DefaultLimits, func() time.Time { return now }, nil, nil)
	b := &Bot{
		d: Deps{Backend: granter, Client: tgClient, Outbox: outbox, Log: log, Now: func() time.Time { return now }},
		x: &ext{set: set, log: log, e: Extras{Users: users, Referrals: refs}},
	}

	// 1. Test payment (1 RUB) must be ignored.
	b.processReferralReward(context.Background(), 10, 200, events.Payment{Kind: "new", Amount: 100, Currency: "RUB"}, db.User{ID: 600}, 1)
	if len(granter.extends) != 0 {
		t.Fatalf("test 1 RUB payment should not grant rewards, got %+v", granter.extends)
	}

	// 2. Real 90-day payment (449 RUB) -> +14 days to inviter (sub 501) + 3 days to friend (sub 600).
	b.processReferralReward(context.Background(), 11, 200, events.Payment{Kind: "new", Amount: 44900, Currency: "RUB"}, db.User{ID: 600}, 90)
	if len(granter.extends) != 2 {
		t.Fatalf("expected 2 extend calls (inviter + friend), got %+v", granter.extends)
	}
	if granter.extends[0].userID != 501 || granter.extends[0].days != 14 {
		t.Fatalf("inviter extend = %+v, want user=501 days=14", granter.extends[0])
	}
	if granter.extends[1].userID != 600 || granter.extends[1].days != 3 {
		t.Fatalf("friend extend = %+v, want user=600 days=3", granter.extends[1])
	}

	// 3. Duplicate notice ID must not double-grant.
	b.processReferralReward(context.Background(), 11, 200, events.Payment{Kind: "new", Amount: 44900, Currency: "RUB"}, db.User{ID: 600}, 90)
	if len(granter.extends) != 2 {
		t.Fatalf("duplicate notice should not grant again, got %d extends", len(granter.extends))
	}

	// 4. Balance percent mode on renewal (with OnRenew=true): 15% of 1000 RUB = 150 RUB (15000 minor).
	cfg.Referral.RewardMode = "balance"
	cfg.Referral.BalanceKind = "percent"
	cfg.Referral.BalancePercent = 15
	cfg.Referral.OnRenew = true
	set.Use(cfg)
	b.processReferralReward(context.Background(), 12, 200, events.Payment{Kind: "renew", Amount: 100000, Currency: "RUB"}, db.User{ID: 600}, 180)
	if len(granter.credits) != 1 || granter.credits[0].acc != "acc_100" || granter.credits[0].minor != 15000 {
		t.Fatalf("balance credit = %+v, want acc=acc_100 minor=15000", granter.credits)
	}
}
