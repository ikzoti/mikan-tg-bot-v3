package tgbot

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mikanbot/internal/db"
	"mikanbot/internal/plus"
	"mikanbot/internal/tgate"
	"mikanbot/internal/v3"
)

func TestUTMStartTrialAndPaymentFunnel(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	var sentMu sync.Mutex
	var sentTexts []string
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/bot1:mbt_test/getMe" {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":1,"is_bot":true,"username":"shinevpnrobot"}}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if txt, ok := body["text"].(string); ok {
			sentMu.Lock()
			sentTexts = append(sentTexts, txt)
			sentMu.Unlock()
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer tgSrv.Close()

	be := &diagBackend{}
	tgClient := tgate.NewClient(tgSrv.URL, "1:mbt_test", nil)
	outbox := tgate.NewOutbox(tgClient, tgate.DefaultLimits, func() time.Time { return now }, nil, nil)
	set := plus.NewStore(nil, log)
	set.Use(plus.Default())
	utm := plus.NewUTM(nil, log, func() time.Time { return now })
	// Pre-register campaigns before /start ad_... clicks.
	_, _ = utm.Upsert(context.Background(), plus.UTMCampaign{Code: "post_ny", Name: "Новогодний пост", BudgetRub: 500})
	_, _ = utm.Upsert(context.Background(), plus.UTMCampaign{Code: "other", Name: "Другая кампания"})

	b := New(Deps{
		Backend: be,
		Client:  tgClient,
		Outbox:  outbox,
		Log:     log,
		Now:     func() time.Time { return now },
	})
	b.Plus(set, log)
	t.Cleanup(func() { setWordsHook(nil) })
	b.PlusExtras(Extras{UTM: utm})

	// 0. BotUsername resolves via Telegram getMe when Referral.BotUsername is unset.
	if got := b.BotUsername(context.Background()); got != "shinevpnrobot" {
		t.Fatalf("BotUsername() = %q, want shinevpnrobot", got)
	}

	// 1. User 777 arrives via case-insensitive /start AD_Post_NY even when panel reports mikan.Link.Result == "invalid".
	b.Update(context.Background(), tgate.Update{
		Message: &tgate.Message{
			MessageID: 1,
			Chat:      tgate.Chat{ID: 777, Type: "private"},
			From:      &tgate.User{ID: 777, FirstName: "Alex"},
			Text:      "/start AD_Post_NY",
		},
		Mikan: &tgate.MikanMeta{
			Account: "acc_777",
			Link:    &tgate.MikanLinkResult{Result: "invalid"},
		},
	})
	// Second /start ad_other must not override first-touch attribution.
	b.Update(context.Background(), tgate.Update{
		Message: &tgate.Message{
			MessageID: 2,
			Chat:      tgate.Chat{ID: 777, Type: "private"},
			From:      &tgate.User{ID: 777, FirstName: "Alex"},
			Text:      "/start ad_other",
		},
		Mikan: &tgate.MikanMeta{Account: "acc_777"},
	})
	// Unknown slug /start ad_unregistered must NOT create a campaign.
	b.Update(context.Background(), tgate.Update{
		Message: &tgate.Message{
			MessageID: 3,
			Chat:      tgate.Chat{ID: 778, Type: "private"},
			From:      &tgate.User{ID: 778, FirstName: "Spammer"},
			Text:      "/start ad_unregistered",
		},
		Mikan: &tgate.MikanMeta{Account: "acc_778"},
	})

	// 2. Trial started v3 event increments Trials once.
	if err := b.HandleV3Event(context.Background(), nil, v3.EventEnvelope{
		ID:      10,
		Type:    "trial.started",
		Subject: v3.EventSubject{TgID: 777, User: 50},
	}); err != nil {
		t.Fatalf("HandleV3Event trial.started: %v", err)
	}
	_ = b.HandleV3Event(context.Background(), nil, v3.EventEnvelope{
		ID:      11,
		Type:    "trial.started",
		Subject: v3.EventSubject{TgID: 777, User: 50},
	})

	// 3. Existing subscriber clicking /start ad_post_ny must NOT be misattributed!
	be.acc = Account{Links: []db.User{{ID: 50, Name: "AlexSub", Status: "active"}}}
	b.Update(context.Background(), tgate.Update{
		Message: &tgate.Message{
			MessageID: 4,
			Chat:      tgate.Chat{ID: 888, Type: "private"},
			From:      &tgate.User{ID: 888, FirstName: "Existing"},
			Text:      "/start ad_post_ny",
		},
		Mikan: &tgate.MikanMeta{Account: "acc_888"},
	})

	// 4. Real payment notice (299 RUB) + renewal (299 RUB) + Stars (120 XTR) + tiny test payment (1 RUB ignored).
	makeNotice := func(minor int64, currency, kind string) v3.BotNotice {
		exp := 2
		if currency == "XTR" {
			exp = 0
		}
		amt, _ := json.Marshal(v3.Money{Minor: minor, Exp: exp, Currency: currency})
		kRaw, _ := json.Marshal(kind)
		nameRaw, _ := json.Marshal("AlexSub")
		return v3.BotNotice{
			Type: "payment.paid",
			TgID: 777,
			User: 50,
			Vars: map[string]json.RawMessage{
				"amount": amt,
				"kind":   kRaw,
				"name":   nameRaw,
			},
		}
	}

	if err := b.HandleNotice(context.Background(), 100, makeNotice(100, "RUB", "new")); err != nil {
		t.Fatalf("HandleNotice tiny: %v", err)
	}
	if err := b.HandleNotice(context.Background(), 101, makeNotice(29900, "RUB", "new")); err != nil {
		t.Fatalf("HandleNotice first RUB: %v", err)
	}
	// Duplicate notice ID must be ignored.
	if err := b.HandleNotice(context.Background(), 101, makeNotice(29900, "RUB", "new")); err != nil {
		t.Fatalf("HandleNotice duplicate: %v", err)
	}
	if err := b.HandleNotice(context.Background(), 102, makeNotice(29900, "RUB", "renew")); err != nil {
		t.Fatalf("HandleNotice renew RUB: %v", err)
	}
	if err := b.HandleNotice(context.Background(), 103, makeNotice(120, "XTR", "renew")); err != nil {
		t.Fatalf("HandleNotice Stars: %v", err)
	}

	byCode := map[string]plus.UTMCampaign{}
	for _, c := range utm.List() {
		byCode[c.Code] = c
	}
	if len(byCode) != 2 {
		t.Fatalf("expected only 2 pre-registered campaigns, got %+v", byCode)
	}
	c := byCode["post_ny"]
	if c.Code != "post_ny" || c.Clicks != 1 || c.Trials != 1 || c.Buyers != 1 || c.Payments != 3 || c.RevenueMinor != 59800 || c.RevenueStars != 120 {
		t.Fatalf("unexpected funnel metrics for post_ny: %+v", c)
	}
	if other := byCode["other"]; other.Clicks != 0 {
		t.Fatalf("expected 0 clicks on other campaign, got %+v", other)
	}

	// Verify /start AD_Post_NY with mikan.Link.Result == "invalid" did not emit linkInvalid.
	sentMu.Lock()
	for _, txt := range sentTexts {
		if strings.Contains(txt, ru.linkInvalid) {
			sentMu.Unlock()
			t.Fatalf("unexpected linkInvalid sent for /start AD_Post_NY: %q", txt)
		}
	}
	sentMu.Unlock()
}

func TestStartRefCaseInsensitiveAndUsersSnapshotSkip(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer tgSrv.Close()

	// Panel server serving a cached user snapshot showing tg 999 already owns a subscription.
	panelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/tariffs":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{{"id": 1, "name": "Shine"}}})
		case "/api/v1/users":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"id": 900, "name": "OldSub", "state": "active",
					"tariff_id": 1, "telegram": map[string]any{"id": 999},
				}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer panelSrv.Close()

	v3c := v3.NewClient(v3.Config{APIURL: panelSrv.URL, BootstrapRaw: "mab_test"})
	if _, err := v3c.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	users := plus.NewUsers(v3c, log)
	if err := users.Refresh(context.Background()); err != nil {
		t.Fatalf("Users.Refresh: %v", err)
	}

	be := &diagBackend{} // Context returns empty Links so only Users.Snapshot knows about tg 999.
	tgClient := tgate.NewClient(tgSrv.URL, "1:mbt_test", nil)
	outbox := tgate.NewOutbox(tgClient, tgate.DefaultLimits, func() time.Time { return now }, nil, nil)
	set := plus.NewStore(nil, log)
	s := plus.Default()
	s.Referral.Enabled = true
	set.Use(s)

	refs := plus.NewReferrals(nil, log, func() time.Time { return now })
	code := refs.CodeFor(100, "acc_100")
	utm := plus.NewUTM(nil, log, func() time.Time { return now })
	_, _ = utm.Upsert(context.Background(), plus.UTMCampaign{Code: "camp_a", Name: "Camp A"})

	b := New(Deps{
		Backend: be,
		Client:  tgClient,
		Outbox:  outbox,
		Log:     log,
		Now:     func() time.Time { return now },
	})
	b.Plus(set, log)
	t.Cleanup(func() { setWordsHook(nil) })
	b.PlusExtras(Extras{Referrals: refs, UTM: utm, Users: users})

	// 1. Case-insensitive /START REF_<CODE> with mikan.Link.Result == "invalid" must bind referral cleanly.
	b.Update(context.Background(), tgate.Update{
		Message: &tgate.Message{
			MessageID: 1,
			Chat:      tgate.Chat{ID: 555, Type: "private"},
			From:      &tgate.User{ID: 555, FirstName: "NewFriend"},
			Text:      "/START REF_" + strings.ToUpper(code),
		},
		Mikan: &tgate.MikanMeta{
			Account: "acc_555",
			Link:    &tgate.MikanLinkResult{Result: "invalid"},
		},
	})
	if attr, ok := refs.Attribution(555); !ok || attr.InviterTgID != 100 {
		t.Fatalf("expected case-insensitive /START REF_ to bind inviter 100, got (%+v, %v)", attr, ok)
	}

	// 2. Existing subscriber present in Users.Snapshot (tg 999) must NOT be attributed via /start ad_camp_a.
	b.Update(context.Background(), tgate.Update{
		Message: &tgate.Message{
			MessageID: 2,
			Chat:      tgate.Chat{ID: 999, Type: "private"},
			From:      &tgate.User{ID: 999, FirstName: "SnapshotSub"},
			Text:      "/start ad_camp_a",
		},
		Mikan: &tgate.MikanMeta{Account: "acc_999"},
	})
	if got := utm.List(); len(got) != 1 || got[0].Clicks != 0 {
		t.Fatalf("existing subscriber in Users.Snapshot must not be attributed, got %+v", got)
	}
}
