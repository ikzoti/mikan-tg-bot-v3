package tgbot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mikanbot/internal/billing"
	"mikanbot/internal/db"
	"mikanbot/internal/domain"
	"mikanbot/internal/v3"
)

func TestV3AccountRefusedParsingAndMapping(t *testing.T) {
	refuse := func(w http.ResponseWriter, reason string) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "about:blank",
			"title":  "Conflict",
			"status": 409,
			"detail": "account_refused",
			"errors": []map[string]any{
				{"location": "reason", "message": "account_refused", "value": reason},
			},
		})
	}

	nextReason := "balance_low"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/accounts/acc_1/invoices",
			"/api/v1/accounts/acc_1/users/42/devices/11/unbind":
			refuse(w, nextReason)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := cli.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	be := NewV3Backend(cli, slog.New(slog.DiscardHandler))
	be.RememberInteraction(777, "acc_1", "itx_1", time.Minute)
	be.rememberOffer("tariff:renew:1:30", "t_1_30", "renew")
	be.rememberOffer("dev:42", "d", "device")
	ctx := WithTgID(context.Background(), 777)

	for _, tc := range []struct {
		reason  string
		wantErr error
		wantMsg string
	}{
		{"balance_low", billing.ErrBalanceLow, ru.balanceLow},
		{"too_many_invoices", billing.ErrTooMany, ru.tooManyInvoices},
		{"devices_max", billing.ErrNotForSale, ru.notForSale},
		{"devices_unlimited", billing.ErrNotForSale, ru.notForSale},
		{"renewal_devices_added", billing.ErrPriceChanged, ru.priceChanged},
	} {
		nextReason = tc.reason
		_, err := be.Shop().Invoice(ctx, billing.InvoiceRequest{TgID: 777, UserID: 42, TariffID: 1, Provider: billing.Balance})
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("reason %q: got err=%v, want %v", tc.reason, err, tc.wantErr)
		}
		if got := ru.payError(err); got != tc.wantMsg {
			t.Fatalf("reason %q: payError=%q, want %q", tc.reason, got, tc.wantMsg)
		}
	}

	nextReason = "unbind_cooldown"
	if err := be.Unbind(ctx, 42, 11); !errors.Is(err, domain.ErrUnbindCooldown) {
		t.Fatalf("unbind_cooldown: got err=%v, want ErrUnbindCooldown", err)
	}

	prob := &v3.Problem{
		Status: 409,
		Detail: "account_refused",
		Errors: []struct {
			Location string `json:"location,omitempty"`
			Message  string `json:"message,omitempty"`
			Value    any    `json:"value,omitempty"`
		}{{Location: "reason", Message: "account_refused", Value: "photo_used"}},
	}
	if !v3.IsCode(prob, "photo_used") || !v3.IsCode(prob, "account_refused") || v3.RefusalReason(prob) != "photo_used" {
		t.Fatalf("v3.IsCode/RefusalReason failed on account_refused: %+v", prob)
	}
}

func TestV3ScopedOffersPreventNewClobberingRenewAndFirstTermLookup(t *testing.T) {
	var gotInvoiceOffer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/tariffs":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id": 1, "name": "Shine", "duration_days": 30, "on_sale": true,
				"extra_devices": map[string]any{"max": 5, "price_rub": 4900, "price_stars": 40, "by_days": true},
			}})
		case "/api/v1/shop":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"selling": true, "new_subscriptions": true,
				"methods": []map[string]any{
					{"method": "stars", "title": "Stars"},
					{"method": "yookassa", "title": "Карта / СБП"},
				},
			})
		case "/api/v1/accounts/acc_1/offers":
			// Mimic Mikan's /offers ordering: renew for user 42 (1 kept device, by_days=true),
			// renew for user 43 (0 extra devices), then new (no extra devices).
			kind := r.URL.Query().Get("kind")
			user := r.URL.Query().Get("user")
			all := []map[string]any{
				{
					"id": "t_1_30", "kind": "renew", "user": 42, "tariff_id": 1, "term_days": 30, "first_term": true, "title": "Shine",
					"prices": []map[string]any{
						{"method": "yookassa", "title": "Карта", "amount": map[string]any{"minor": 24800, "currency": "RUB", "exp": 2}},
					},
				},
				{
					"id": "t_1_90", "kind": "renew", "user": 42, "tariff_id": 1, "term_days": 90, "first_term": false, "title": "Shine",
					"prices": []map[string]any{
						{"method": "yookassa", "title": "Карта", "amount": map[string]any{"minor": 64600, "currency": "RUB", "exp": 2}},
					},
				},
				{
					"id": "t_1_30", "kind": "renew", "user": 43, "tariff_id": 1, "term_days": 30, "first_term": true, "title": "Shine",
					"prices": []map[string]any{
						{"method": "yookassa", "title": "Карта", "amount": map[string]any{"minor": 19900, "currency": "RUB", "exp": 2}},
					},
				},
				{
					"id": "t_1_30", "kind": "new", "tariff_id": 1, "term_days": 30, "first_term": true, "title": "Shine",
					"prices": []map[string]any{
						{"method": "yookassa", "title": "Карта", "amount": map[string]any{"minor": 19900, "currency": "RUB", "exp": 2}},
					},
				},
				{
					"id": "t_1_90", "kind": "new", "tariff_id": 1, "term_days": 90, "first_term": false, "title": "Shine",
					"prices": []map[string]any{
						{"method": "yookassa", "title": "Карта", "amount": map[string]any{"minor": 49900, "currency": "RUB", "exp": 2}},
					},
				},
			}
			var filtered []map[string]any
			for _, it := range all {
				if kind != "" && it["kind"] != kind {
					continue
				}
				if user != "" {
					uid, _ := it["user"].(int)
					if user == "42" && uid != 42 {
						continue
					}
					if user == "43" && uid != 43 {
						continue
					}
				}
				filtered = append(filtered, it)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": filtered})
		case "/api/v1/accounts/acc_1/invoices":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotInvoiceOffer, _ = body["offer"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"payment": 10, "status": "pending", "title": "Shine",
				"pay_url": "https://yookassa.example/pay/10",
				"amount":  map[string]any{"minor": 24800, "currency": "RUB", "exp": 2},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := cli.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	be := NewV3Backend(cli, slog.New(slog.DiscardHandler))
	be.RememberInteraction(777, "acc_1", "itx_2", time.Minute)
	bot := New(Deps{Backend: be, Log: slog.New(slog.DiscardHandler)})
	ctx := WithTgID(context.Background(), 777)

	// Sub 42 renewal must keep kept-device by_days prices (248 RUB / 646 RUB), not 199 / 499.
	renew42, _ := bot.offersRenew(ctx, 42)
	if len(renew42) != 1 || len(renew42[0].Terms) != 2 {
		t.Fatalf("renew42 = %+v", renew42)
	}
	if renew42[0].Terms[0].Rub != 24800 || renew42[0].Terms[1].Rub != 64600 {
		t.Fatalf("renew42 prices = %d, %d; want 24800, 64600", renew42[0].Terms[0].Rub, renew42[0].Terms[1].Rub)
	}

	// New-subscription offers must show base prices (199 RUB / 499 RUB).
	fresh, _ := bot.offersNew(ctx)
	if len(fresh) != 1 || len(fresh[0].Terms) != 2 || fresh[0].Terms[0].Rub != 19900 || fresh[0].Terms[1].Rub != 49900 {
		t.Fatalf("fresh offers = %+v", fresh)
	}

	// Invoice with nil TermDays (first term) must select t_1_30, NOT the last term t_1_90.
	if _, err := be.Shop().Invoice(ctx, billing.InvoiceRequest{TgID: 777, UserID: 42, TariffID: 1, Provider: billing.AddonPrefix + "yookassa"}); err != nil {
		t.Fatalf("Invoice: %v", err)
	}
	if gotInvoiceOffer != "t_1_30" {
		t.Fatalf("Invoice with nil TermDays sent offer=%q, want t_1_30", gotInvoiceOffer)
	}
}

func TestV3ByDaysExtraDeviceScreenAndMethodRestriction(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	shortExp := now.Add(3 * 24 * time.Hour)
	keepMode := false
	byDaysMode := true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/tariffs":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"id": 1, "name": "Shine", "duration_days": 30, "on_sale": true,
				"extra_devices": map[string]any{"max": 5, "price_rub": 4900, "price_stars": 40, "by_days": byDaysMode},
			}})
		case "/api/v1/shop":
			// Tribute is active globally in the shop, but Mikan omits it from by_days device offer.prices.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"selling": true, "new_subscriptions": true,
				"methods": []map[string]any{
					{"method": "stars", "title": "Stars"},
					{"method": "yookassa", "title": "Карта / СБП"},
					{"method": "tribute", "title": "Tribute"},
				},
			})
		case "/api/v1/accounts/acc_1/offers":
			dev := map[string]any{"limit": 3, "bought": 0, "max": 5, "kept": keepMode}
			if !keepMode {
				dev["until"] = shortExp.Format(time.RFC3339)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"id": "d", "kind": "device", "title": "+1 устройство", "user": 42,
					"device": dev,
					"prices": []map[string]any{
						{"method": "stars", "title": "Stars", "amount": map[string]any{"minor": 10, "currency": "XTR", "exp": 0}},
						{"method": "yookassa", "title": "Карта / СБП", "amount": map[string]any{"minor": 1200, "currency": "RUB", "exp": 2}},
					},
				}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := cli.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	be := NewV3Backend(cli, slog.New(slog.DiscardHandler))
	be.RememberInteraction(777, "acc_1", "itx_3", time.Minute)
	bot := New(Deps{Backend: be, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }})
	ctx := WithTgID(context.Background(), 777)
	u := db.User{
		ID:        42,
		Name:      "Phone",
		TariffID:  sql.NullInt64{Int64: 1, Valid: true},
		ExpiresAt: sql.NullInt64{Int64: shortExp.Unix(), Valid: true},
	}

	// Case 1: by_days=true, keep=false, 3 days left -> prorated note + 7-day minimum warning + NO Tribute button.
	text, kb := bot.extraDevice(ctx, &ru, 777, u, "e", "", "")
	if !strings.Contains(text, ru.deviceByDaysNote) || !strings.Contains(text, "минимум за 7 дней") {
		t.Fatalf("expected by_days prorated note & 7-day min warn, got:\n%s", text)
	}
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if strings.Contains(btn.CallbackData, "tribute") || strings.Contains(btn.Text, "Tribute") {
				t.Fatalf("Tribute button must not be shown when omitted from offer.prices: %+v", kb.InlineKeyboard)
			}
		}
	}

	// Case 2: by_days=true, keep=true -> must NOT say "дороже на его цену" (which refers to prorated price).
	keepMode = true
	textKeep, _ := bot.extraDevice(ctx, &ru, 777, u, "e", "", "")
	if !strings.Contains(textKeep, ru.deviceKeepByDays) {
		t.Fatalf("expected deviceKeepByDays text, got:\n%s", textKeep)
	}

	// Case 3: by_days=false, keep=false -> original text preserved.
	keepMode = false
	byDaysMode = false
	be.InvalidateConfig()
	textFixed, _ := bot.extraDevice(ctx, &ru, 777, u, "e", "", "")
	if strings.Contains(textFixed, ru.deviceByDaysNote) || !strings.Contains(textFixed, "доп. устройство действует только до её окончания") {
		t.Fatalf("expected original fixed-price device copy when by_days=false, got:\n%s", textFixed)
	}
}
