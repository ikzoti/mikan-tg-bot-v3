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
	"mikanbot/internal/plus"
	"mikanbot/internal/plus/plustest"
	"mikanbot/internal/tgate"
	"mikanbot/internal/v3"
)

func TestV3BackendPlaceholdersInteractionsAnd202(t *testing.T) {
	var mu sync.Mutex
	var gotCampaign, gotInteraction, gotIdem string
	var gotInvoiceBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"grant":     map[string]any{"scopes": []map[string]any{{"scope": "alerts:send"}}},
				"ui_bundle": map[string]any{"have": true},
			})
		case r.URL.Path == "/api/v1/service":
			// Real Mikan v0.5.4.0-rc.1 schema: device_binding is bool, subscriptions_max is int.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"brand": "Shine VPN", "support_url": "https://t.me/shine", "device_binding": true, "subscriptions_max": 7,
			})
		case r.URL.Path == "/api/v1/bot/config":
			// Real Mikan v0.5.4.0-rc.1 AddonBotConfig schema.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"lang": "ru", "mini_app": true, "clean_chat": true, "promo_button": true,
				"quiet_night": map[string]any{"from": 22, "to": 9, "tz": "Europe/Moscow"},
				"channel":     map[string]any{"id": -100123456, "required": true, "url": "https://t.me/shine"},
				"menu": []map[string]any{
					{"id": "sub", "action": "sub", "text": "Подписка", "on": true, "row": false, "icon": "5400060968216599913"},
					{"id": "renew", "action": "renew", "text": "Продлить", "on": true, "row": true},
				},
			})
		case r.URL.Path == "/api/v1/accounts/acc_1":
			mu.Lock()
			gotInteraction = r.Header.Get("Mikan-Interaction")
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": "acc_1", "current": 42, "menu_message_id": 901,
				"subscriptions": []map[string]any{
					{
						"user": 42, "name": "Phone", "tariff_id": 1, "state": "active",
						"traffic": map[string]any{"used": 1073741824, "limit": 10737418240, "left": 9663676416, "packages": 0},
					},
					{
						"user": 43, "name": "Old", "tariff_id": 1, "state": "off",
						"traffic": map[string]any{"used": 0, "limit": nil},
					},
				},
			})
		case r.URL.Path == "/api/v1/accounts/acc_1/promocodes":
			_ = json.NewEncoder(w).Encode(map[string]any{"accepts": false})
		case r.URL.Path == "/api/v1/accounts/acc_1/membership":
			_ = json.NewEncoder(w).Encode(map[string]any{"required": true, "member": true, "url": "https://t.me/shine"})
		case r.URL.Path == "/api/v1/shop":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"selling": true, "new_subscriptions": true,
				"methods": []map[string]any{
					{"method": "stars", "title": "Telegram Stars"},
					{"method": "yookassa", "title": "Карта / СБП"},
				},
				"trial":     map[string]any{"paid": true, "tariff_id": 9},
				"free_plan": map[string]any{"needs_channel": true, "tariff_id": 10},
			})
		case r.URL.Path == "/api/v1/accounts/acc_1/offers":
			kind := r.URL.Query().Get("kind")
			switch kind {
			case "device":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []map[string]any{{
						"id": "dev:42", "kind": "device", "title": "+1 устройство", "user": 42,
						"device": map[string]any{"limit": 3, "bought": 1, "max": 5, "kept": true},
						"prices": []map[string]any{
							{"method": "yookassa", "title": "Карта / СБП", "amount": map[string]any{"minor": 9900, "currency": "RUB", "exp": 2}},
						},
					}},
				})
			case "package":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []map[string]any{{
						"id": "pkg:7", "kind": "package", "title": "50 ГБ", "summary": "50 ГБ · Белые списки", "user": 42,
						"prices": []map[string]any{
							{"method": "stars", "title": "Stars", "amount": map[string]any{"minor": 100, "currency": "XTR", "exp": 0}},
						},
					}},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []map[string]any{{
						"id": "offer_renew_1_30", "kind": "renew", "title": "Lumen", "tariff_id": 1, "term_days": 30, "first_term": true,
						"prices": []map[string]any{
							{"method": "stars", "title": "Stars", "amount": map[string]any{"minor": 150, "currency": "XTR", "exp": 0}},
							{"method": "yookassa", "title": "Карта / СБП", "amount": map[string]any{"minor": 19900, "currency": "RUB", "exp": 2}},
						},
					}},
				})
			}
		case r.URL.Path == "/api/v1/users/42/grants-left":
			_ = json.NewEncoder(w).Encode(map[string]any{"main": 5368709120, "pools": []map[string]any{{"name": "WL", "left": 1073741824}}})
		case r.URL.Path == "/api/v1/users/42/pools":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"pool_id": 1, "name": "WL", "mode": "own", "traffic_limit": 5368709120, "used_up": 100, "used_down": 200, "extra": 50, "exhausted": false},
				{"pool_id": 2, "name": "Unlimited", "mode": "unlimited", "traffic_limit": nil, "used_up": 10, "used_down": 20},
			})
		case r.URL.Path == "/api/v1/users/42/bound-devices":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 11, "hwid": "hw1", "os": "iOS", "model": "iPhone", "name": "My Phone", "traffic_up": 1000, "traffic_down": 2000, "last_seen": time.Now().UTC().Format(time.RFC3339)},
			})
		case r.URL.Path == "/api/v1/users/42/unbind-state":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": true, "days": 30, "limit": 3, "left": 2, "returns": "by_admin"})
		case r.URL.Path == "/api/v1/users/42/reissue-state":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": false, "days": 7, "limit": 1, "left": 1})
		case r.URL.Path == "/api/v1/accounts/acc_1/campaign":
			var b struct {
				Campaign string `json:"campaign"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			gotCampaign = b.Campaign
			gotIdem = r.Header.Get("Idempotency-Key")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/v1/users/42/unlink":
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "confirmation_pending"})
		case r.URL.Path == "/api/v1/accounts/acc_1/invoices":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			gotInvoiceBody = body
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "confirmation_pending"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := cli.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	be := NewV3Backend(cli, slog.New(slog.NewTextHandler(io.Discard, nil)))
	be.RememberInteraction(777, "acc_1", "itx_99", time.Minute)

	ctx := WithTgID(context.Background(), 777)
	if be.Brand(ctx) != "Shine VPN" || !be.DeviceBinding(ctx) || be.SubscriptionsMax(ctx) != 7 {
		t.Fatalf("service info mismatch: brand=%q binding=%v max=%d", be.Brand(ctx), be.DeviceBinding(ctx), be.SubscriptionsMax(ctx))
	}
	cfg := be.Config(ctx)
	if !cfg.QuietNight || len(cfg.Buttons) != 2 || cfg.Buttons[0].Icon != "5400060968216599913" || !cfg.Channel.Required {
		t.Fatalf("bot config mismatch: %+v", cfg)
	}
	if be.PromoCodes(ctx, 777) {
		t.Fatal("PromoCodes should be false")
	}
	if in, err := be.Member(ctx, "", 777, false); err != nil || !in {
		t.Fatalf("Member = %v err=%v", in, err)
	}
	if got := be.SubURL(ctx, db.User{ID: 42}); got != "{{mikan:sub_link:42}}" {
		t.Fatalf("SubURL = %q", got)
	}
	if got := be.MiniAppURL(ctx); got != "{{mikan:mini_app}}" {
		t.Fatalf("MiniAppURL = %q", got)
	}
	if !canCopy("{{mikan:sub_link:42}}") || !canQR("{{mikan:sub_link:42}}") {
		t.Fatal("placeholders must pass canCopy and canQR")
	}
	if got := plus.ActionURL("{link}", "{{mikan:sub_link:42}}", 777); got != "{{mikan:sub_link:42}}" {
		t.Fatalf("ActionURL({link}) = %q", got)
	}
	if got := plus.ActionURL("{{mikan:import:happ}}", "", 777); got != "{{mikan:import:happ}}" {
		t.Fatalf("ActionURL(import) = %q", got)
	}

	acc, err := be.Context(ctx, 777)
	if err != nil || len(acc.Links) != 2 || acc.Links[0].ID != 42 || acc.Links[0].UsedDown != 1073741824 || !acc.Links[0].TrafficLimit.Valid || acc.Links[1].Status != "disabled" || acc.Chat.MenuMsgID != 901 {
		t.Fatalf("Context = %+v err=%v", acc, err)
	}
	if gl, err := be.GrantsLeft(ctx, 42, time.Now()); err != nil || gl.Main(42) != 5368709120 {
		t.Fatalf("GrantsLeft = %+v err=%v", gl, err)
	}
	if pools, err := be.Pools(ctx, 42, time.Now()); err != nil || len(pools) != 1 || pools[0].Used != 300 || pools[0].Limit != 5368709120 {
		t.Fatalf("Pools = %+v err=%v", pools, err)
	}
	if devs, err := be.Devices(ctx, 42); err != nil || len(devs) != 1 || devs[0].Name != "My Phone" {
		t.Fatalf("Devices = %+v err=%v", devs, err)
	}
	if dt, err := be.DeviceTraffic(ctx, 42); err != nil || dt[11] != 3000 {
		t.Fatalf("DeviceTraffic = %+v err=%v", dt, err)
	}
	if us, err := be.UnbindState(ctx, 42); err != nil || us.Rules.Off || us.Rules.ReturnHours != -1 || us.Used != 1 {
		t.Fatalf("UnbindState = %+v err=%v", us, err)
	}
	if rs, err := be.ReissueState(ctx, 42); err != nil || !rs.Rules.Off {
		t.Fatalf("ReissueState = %+v err=%v", rs, err)
	}
	shopCfg := be.Shop().Config(ctx)
	if !shopCfg.Enabled || !shopCfg.AllowNew || !shopCfg.TrialPaid() || shopCfg.TrialTariffID != 9 || shopCfg.FreeCondition != billing.FreeChannel {
		t.Fatalf("Shop.Config = %+v", shopCfg)
	}
	offers, av, err := be.Shop().Offers(ctx)
	if err != nil || len(offers) != 1 || offers[0].Stars != 150 || offers[0].Rub != 19900 || !av.Stars || len(av.Addons) != 1 {
		t.Fatalf("Shop.Offers = %+v av=%+v err=%v", offers, av, err)
	}
	pkgs, _, err := be.Shop().PackageOffers(ctx, 42)
	if err != nil || len(pkgs) != 1 || pkgs[0].Stars != 100 || pkgs[0].Summary != "50 ГБ · Белые списки" {
		t.Fatalf("PackageOffers = %+v err=%v", pkgs, err)
	}
	devOff, _, ok, err := be.Shop().DeviceOfferFor(ctx, 42)
	if err != nil || !ok || devOff.Limit != 3 || devOff.Extra != 1 || devOff.Max != 5 || !devOff.Keep || devOff.Rub != 9900 {
		t.Fatalf("DeviceOfferFor = %+v ok=%v err=%v", devOff, ok, err)
	}
	if err := be.TagCampaign(ctx, 777, "c_spring"); err != nil {
		t.Fatalf("TagCampaign: %v", err)
	}
	if err := be.Unlink(ctx, 42); !errors.Is(err, ErrConfirmationPending) {
		t.Fatalf("Unlink err = %v, want ErrConfirmationPending", err)
	}
	if _, err := be.Shop().Invoice(ctx, billing.InvoiceRequest{TgID: 777, UserID: 42, TariffID: 1, Provider: billing.Balance}); !errors.Is(err, ErrConfirmationPending) {
		t.Fatalf("Invoice 202 err = %v, want ErrConfirmationPending", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotInteraction != "itx_99" || gotCampaign != "c_spring" || gotIdem == "" {
		t.Fatalf("headers/body: itx=%q campaign=%q idem=%q", gotInteraction, gotCampaign, gotIdem)
	}
	if gotInvoiceBody["offer"] != "offer_renew_1_30" || gotInvoiceBody["method"] != "balance" {
		t.Fatalf("invoice body = %+v", gotInvoiceBody)
	}
	if _, hasOld := gotInvoiceBody["tariff_id"]; hasOld {
		t.Fatalf("invoice body must not include legacy tariff_id: %+v", gotInvoiceBody)
	}
}

func TestMarkdownCustomEmojiBothForms(t *testing.T) {
	got := markdownHTML("![🔥](tg://emoji?id=5397694634510037843) и [📱](tg://emoji?id=5399978620808638859)", func(s string) string { return s })
	want := `<tg-emoji emoji-id="5397694634510037843">🔥</tg-emoji> и <tg-emoji emoji-id="5399978620808638859">📱</tg-emoji>`
	if got != want {
		t.Fatalf("markdownHTML = %q, want %q", got, want)
	}
}

func TestOfUnlinkNotice(t *testing.T) {
	active := "active"
	if !ofUnlinkNotice(v3.BotNotice{Type: "account.transfer.confirmed", State: nil}) {
		t.Fatal("confirmed with nil state must be unlink")
	}
	if ofUnlinkNotice(v3.BotNotice{Type: "account.transfer.confirmed", State: &active}) {
		t.Fatal("confirmed with non-nil state is a transfer, not unlink")
	}
	if !ofUnlinkNotice(v3.BotNotice{Type: "account.transfer.declined", State: &active}) {
		t.Fatal("declined with non-nil state must be unlink")
	}
	if ofUnlinkNotice(v3.BotNotice{Type: "account.transfer.declined", State: nil}) {
		t.Fatal("declined with nil state is a transfer, not unlink")
	}
}

func TestV3BalanceAndTopupFlow(t *testing.T) {
	var draftAmount *v3.Money
	var submittedMsg int64
	var cancelled bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case r.URL.Path == "/api/v1/accounts/acc_1/balance":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"enabled":   true,
				"amount":    map[string]any{"minor": 25000, "currency": "RUB", "exp": 2},
				"topup_min": map[string]any{"minor": 10000, "currency": "RUB", "exp": 2},
				"topup_max": map[string]any{"minor": 500000, "currency": "RUB", "exp": 2},
			})
		case r.URL.Path == "/api/v1/accounts/acc_1/balance/history":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"id": 1, "kind": "topup", "amount": map[string]any{"minor": 25000, "currency": "RUB", "exp": 2}, "note": "Перевод", "at": time.Now().UTC()},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/accounts/acc_1/topups/draft":
			if cancelled {
				_ = json.NewEncoder(w).Encode(map[string]any{"draft": nil})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"draft": map[string]any{"topup": 99, "status": "draft", "amount": draftAmount, "details": "Карта 2200 0000"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/accounts/acc_1/topups":
			_ = json.NewEncoder(w).Encode(map[string]any{"topup": 99, "status": "draft", "details": "Карта 2200 0000"})
		case r.Method == http.MethodPatch && r.URL.Path == "/api/v1/accounts/acc_1/topups/99":
			var body struct {
				Amount v3.Money `json:"amount"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			draftAmount = &body.Amount
			_ = json.NewEncoder(w).Encode(map[string]any{"topup": 99, "status": "draft", "amount": draftAmount, "details": "Карта 2200 0000"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/accounts/acc_1/topups/99/submit":
			var body struct {
				MessageID int64 `json:"message_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			submittedMsg = body.MessageID
			_ = json.NewEncoder(w).Encode(map[string]any{"topup": 99, "status": "pending", "amount": draftAmount})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/accounts/acc_1/topups/99":
			cancelled = true
			w.WriteHeader(http.StatusNoContent)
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
	be.RememberInteraction(777, "acc_1", "itx_bal", time.Minute)
	bot := New(Deps{Backend: be, Log: slog.New(slog.DiscardHandler)})
	ctx := WithTgID(context.Background(), 777)

	text, kb := bot.balanceScreen(ctx, &ru, 777, "")
	if !containsAll(text, "250 ₽", "+250 ₽", "пополнение") || kb == nil || len(kb.InlineKeyboard) != 2 {
		t.Fatalf("balanceScreen = %q kb=%+v", text, kb)
	}

	// Start topup -> ask amount -> enter text "500,5" -> submit photo -> cancel.
	if next, notice := bot.actTopupStart(ctx, &ru, 777); next != "bt" || notice != "" {
		t.Fatalf("actTopupStart = (%q, %q)", next, notice)
	}
	if minor, ok := parseTopupAmount("500,5"); !ok || minor != 50050 {
		t.Fatalf("parseTopupAmount = (%d, %v)", minor, ok)
	}
	next, notice, handled := bot.tryTopupMessage(ctx, &ru, &tgate.Message{MessageID: 10, Chat: tgate.Chat{ID: 777}, Text: "500,5"})
	if !handled || next != "bt" || notice != "" || draftAmount == nil || draftAmount.Minor != 50050 {
		t.Fatalf("tryTopupMessage(amount) = (%q, %q, %v) amt=%+v", next, notice, handled, draftAmount)
	}
	next, notice, handled = bot.tryTopupMessage(ctx, &ru, &tgate.Message{MessageID: 11, Chat: tgate.Chat{ID: 777}, Photo: []tgate.FileRef{{FileID: "ph1"}}})
	if !handled || next != "bl" || submittedMsg != 11 || notice == "" {
		t.Fatalf("tryTopupMessage(photo) = (%q, %q, %v) msg=%d", next, notice, handled, submittedMsg)
	}
	if next, notice := bot.actTopupCancel(ctx, &ru, 777); next != "bl" || !cancelled || notice != ru.topupCancelled {
		t.Fatalf("actTopupCancel = (%q, %q) cancelled=%v", next, notice, cancelled)
	}

	// Verify payButtons renders balance button with callback code "b".
	rows := ru.payButtons("py:1:", 150, 19900, billing.Available{Stars: true, Balance: true, Addons: []string{"yookassa"}}, func(s string) string { return s })
	foundBal := false
	for _, r := range rows {
		for _, btn := range r {
			if btn.CallbackData == "py:1:b" {
				foundBal = true
			}
		}
	}
	if !foundBal {
		t.Fatalf("expected balance pay button py:1:b in %+v", rows)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !strings.Contains(s, sub) {
			return false
		}
	}
	return true
}

func TestHandleV3EventRoutesAlert(t *testing.T) {
	var gotAlert string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"grant":     map[string]any{"scopes": []map[string]any{{"scope": "alerts:send"}}},
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/addon/alerts":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotAlert = body["level"] + ":" + body["text"]
			w.WriteHeader(http.StatusOK)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}
	}))
	defer srv.Close()

	cli := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := cli.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	_, kvSrv := plustest.NewKV("mat_ok")
	defer kvSrv.Close()
	kv := plus.NewKV(kvSrv.URL+"/api/v1/addon", "mat_ok", kvSrv.Client())
	autoDoc := plus.NewAuto(kv, slog.New(slog.DiscardHandler), time.Now)
	be := NewV3Backend(cli, slog.New(slog.DiscardHandler))
	tgClient := tgate.NewClient(srv.URL, "1:mbt_test", nil)
	outbox := tgate.NewOutbox(tgClient, tgate.DefaultLimits, time.Now, nil, nil)
	bot := New(Deps{Backend: be, Client: tgClient, Outbox: outbox, Log: slog.New(slog.DiscardHandler)})
	bot.Plus(plus.NewStore(kv, slog.New(slog.DiscardHandler)), slog.New(slog.DiscardHandler))
	bot.PlusExtras(Extras{Auto: autoDoc})

	// Seed a hook targeting alerts:send through v3 KV.
	a := plus.DefaultAuto()
	a.Hooks = map[string]plus.Hook{
		"node.down": {
			On:      true,
			Target:  "alert",
			Message: plus.Message{Text: "**Узел упал:** {data_name}"},
		},
	}
	if _, err := autoDoc.Save(context.Background(), a, nil); err != nil {
		t.Fatalf("autoDoc.Save: %v", err)
	}

	err := bot.HandleV3Event(context.Background(), cli, v3.EventEnvelope{
		ID:   55,
		Type: "node.down",
		Data: json.RawMessage(`{"name":"DE-1"}`),
	})
	if err != nil {
		t.Fatalf("HandleV3Event: %v", err)
	}
	if gotAlert != "warn:Узел упал: DE-1" {
		t.Fatalf("gotAlert = %q, want %q", gotAlert, "warn:Узел упал: DE-1")
	}
}
