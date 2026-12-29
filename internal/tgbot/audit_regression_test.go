package tgbot

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mikanbot/internal/billing"
	"mikanbot/internal/db"
	"mikanbot/internal/events"
	"mikanbot/internal/plus"
	"mikanbot/internal/v3"
)

func TestAuditTgbotFixes_RenewNoNullRowAndPlaceholderNeutralization(t *testing.T) {
	// C25: shopListWithOffers with back == nil must never serialize null in inline_keyboard.
	b := &Bot{}
	_, kb := b.shopListWithOffers(context.Background(), "ru", &ru, "Продлить", "t", "", nil, []billing.Offer{
		{Tariff: db.Tariff{ID: 1, Name: "Lumen"}, Rub: 19900},
	})
	raw, err := json.Marshal(kb)
	if err != nil {
		t.Fatalf("marshal kb: %v", err)
	}
	if strings.Contains(string(raw), "null") {
		t.Fatalf("C25: inline_keyboard contains null row: %s", string(raw))
	}

	// C34: fill neutralizes {{mikan:...}} in first_name / data_label while preserving {link}.
	rendered := fill("Hi {first_name} — {link} — {data_label}", map[string]string{
		"first_name": "{{mikan:sub_link}}",
		"link":       "{{mikan:sub_link:42}}",
		"data_label": "{{mikan:sub_link:999}}",
	})
	if strings.Contains(rendered, "Hi {{mikan:sub_link}}") {
		t.Fatalf("C34: first_name placeholder was not neutralized: %q", rendered)
	}
	if strings.Contains(rendered, "{{mikan:sub_link:999}}") {
		t.Fatalf("C34: data_label placeholder was not neutralized: %q", rendered)
	}
	if !strings.Contains(rendered, "{{mikan:sub_link:42}}") {
		t.Fatalf("C34: trusted {link} placeholder must be preserved: %q", rendered)
	}
	if got := deviceName(&ru, db.BoundDevice{Name: "{{mikan:sub_link:99}}"}); strings.Contains(got, "{{") {
		t.Fatalf("C34: deviceName did not neutralize {{: %q", got)
	}
}

func TestAuditTgbotFixes_V3InteractionHeaderAndNoTermFallthrough(t *testing.T) {
	var mu sync.Mutex
	headers := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers[r.URL.Path] = r.Header.Get("Mikan-Interaction")
		mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "mat_ok", "expires_in": 900, "ui_bundle": map[string]any{"have": true}})
		case "/api/v1/users/42/bound-devices":
			_ = json.NewEncoder(w).Encode([]any{})
		case "/api/v1/users/42/pools":
			_ = json.NewEncoder(w).Encode([]any{})
		case "/api/v1/users/42/grants-left":
			_ = json.NewEncoder(w).Encode(map[string]any{})
		case "/api/v1/users/42/unbind-state":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": true})
		case "/api/v1/users/42/reissue-state":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": true})
		case "/api/v1/users/42":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 42, "name": "Sub"})
		case "/api/v1/accounts/acc_1/offers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"id": "offer_30", "kind": "renew", "title": "Lumen", "tariff_id": 1, "term_days": 30, "first_term": true,
					"prices": []map[string]any{{"method": "stars", "title": "Stars", "amount": map[string]any{"minor": 100, "currency": "XTR", "exp": 0}}},
				}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	_, _ = cli.Handshake(context.Background())
	be := NewV3Backend(cli, slog.New(slog.DiscardHandler))
	be.RememberInteraction(777, "acc_1", "itx_hdr", time.Minute)
	ctx := WithTgID(context.Background(), 777)

	_, _ = be.User(ctx, 42)
	_, _ = be.GrantsLeft(ctx, 42, time.Now())
	_, _ = be.Pools(ctx, 42, time.Now())
	_, _ = be.Devices(ctx, 42)
	_, _ = be.UnbindState(ctx, 42)
	_, _ = be.ReissueState(ctx, 42)

	// C26: Every /api/v1/users/{id}* read must carry Mikan-Interaction.
	mu.Lock()
	for _, p := range []string{
		"/api/v1/users/42",
		"/api/v1/users/42/grants-left",
		"/api/v1/users/42/pools",
		"/api/v1/users/42/bound-devices",
		"/api/v1/users/42/unbind-state",
		"/api/v1/users/42/reissue-state",
	} {
		if headers[p] != "itx_hdr" {
			t.Errorf("C26: %s Mikan-Interaction = %q, want itx_hdr", p, headers[p])
		}
	}
	mu.Unlock()

	// C28: Requesting discontinued termDays=365 must return ErrNotForSale instead of billing offer_30.
	_, _, _ = (*v3Shop)(be).OffersFor(ctx, "renew", 42)
	d365 := int64(365)
	_, err := be.Shop().Invoice(ctx, billing.InvoiceRequest{TgID: 777, UserID: 42, TariffID: 1, TermDays: &d365, Provider: billing.Balance})
	if !errors.Is(err, billing.ErrNotForSale) {
		t.Fatalf("C28: discontinued termDays=365 got err=%v, want billing.ErrNotForSale", err)
	}
}

func TestAuditTgbotFixes_PaidTrialExcludedFromReferralAndNoExpiryTrafficMarkSurvivesForget(t *testing.T) {
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// C37: Paid trial (Kind=="trial", Created==true) must NOT trigger referral rewards.
	refs := plus.NewReferrals(nil, log, func() time.Time { return now })
	refs.CodeFor(100, "acc_100")
	refs.Bind(201, 100, now.Unix())
	set := plus.NewStore(nil, log)
	cfg := plus.Default()
	cfg.Referral.Enabled = true
	cfg.Referral.RewardMode = "balance"
	cfg.Referral.BalanceRub = 50
	set.Use(cfg)
	granter := &fakeRefGranter{scopes: map[string]bool{"balance:credit": true}, accounts: map[int64]string{100: "acc_100"}}
	b := &Bot{
		d: Deps{Backend: granter, Log: log, Now: func() time.Time { return now }},
		x: &ext{set: set, log: log, e: Extras{Referrals: refs}},
	}
	b.processReferralReward(context.Background(), 500, 201, events.Payment{Kind: "trial", Created: true, Amount: 10000, Currency: "RUB"}, db.User{ID: 601}, 3)
	if len(granter.credits) != 0 {
		t.Fatalf("C37: paid trial must not trigger referral credit, got %+v", granter.credits)
	}

	// C35: Negative sentinel (-1) for no-expiry traffic_pct survives Chats.Forget.
	chats := plus.NewChats(nil, log, func() time.Time { return now })
	chats.MarkSent(77, "hot80:999", -1)
	chats.Forget(func(rule string) bool { return strings.HasPrefix(rule, "hot80:") }, 90*24*time.Hour)
	if got := chats.Sent(77, "hot80:999"); got != -1 {
		t.Fatalf("C35: Chats.Forget wiped no-expiry traffic_pct mark, got %d", got)
	}
}

func TestV3Shop_OffersForOmitsNewAndRenewKindParam(t *testing.T) {
	var gotKinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_, _ = w.Write([]byte(`{"token":"mat_t","expires_in":900,"addon_api":"3.0","ui_bundle":{"have":true}}`))
		case "/api/v1/shop":
			_, _ = w.Write([]byte(`{"enabled":true,"allow_new":true,"stars":true}`))
		case "/api/v1/tariffs":
			_, _ = w.Write([]byte(`{"items":[{"id":2,"name":"Shine","duration_days":30}]}`))
		case "/api/v1/accounts/acc_1/offers":
			gotKinds = append(gotKinds, r.URL.Query().Get("kind"))
			_, _ = w.Write([]byte(`{"items":[{"id":"off_new","kind":"new","tariff_id":2,"term_days":30,"prices":[{"method":"stars","amount":{"minor":50,"currency":"XTR"}}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_t"})
	if _, err := cl.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	be := NewV3Backend(cl, slog.New(slog.NewTextHandler(io.Discard, nil)))
	be.RememberInteraction(100, "acc_1", "itx_1", time.Minute)

	ctx := WithTgID(context.Background(), 100)
	offers, _, err := (*v3Shop)(be).OffersFor(ctx, "new", 0)
	if err != nil {
		t.Fatalf("OffersFor(new) error: %v", err)
	}
	if len(offers) != 1 || offers[0].Tariff.ID != 2 {
		t.Fatalf("expected 1 new offer for tariff 2, got %+v", offers)
	}
	_, _, _ = (*v3Shop)(be).OffersFor(ctx, "renew", 5)
	_, _, _ = (*v3Shop)(be).OffersFor(ctx, "device", 5)
	want := []string{"", "", "device"}
	if len(gotKinds) != len(want) || gotKinds[0] != want[0] || gotKinds[1] != want[1] || gotKinds[2] != want[2] {
		t.Fatalf("unexpected query kind params: got %v, want %v", gotKinds, want)
	}
}

func TestMiniAppAnchorURL(t *testing.T) {
	if got := miniAppAnchorURL("{{mikan:mini_app}}", "promocodes"); got != "{{mikan:mini_app#promocodes}}" {
		t.Fatalf("got %q, want {{mikan:mini_app#promocodes}}", got)
	}
	if got := miniAppAnchorURL("https://sub.example/app", "promocodes"); got != "https://sub.example/app#promocodes" {
		t.Fatalf("got %q, want https://sub.example/app#promocodes", got)
	}
}
