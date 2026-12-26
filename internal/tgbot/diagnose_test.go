package tgbot

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mikanbot/internal/billing"
	"mikanbot/internal/db"
	"mikanbot/internal/domain"
	"mikanbot/internal/plus"
	"mikanbot/internal/tgate"
	"mikanbot/internal/v3"
)

type diagShop struct {
	stubShop
	allowNew      bool
	offers        []billing.Offer
	packageOffers []billing.PackageOffer
	trialOpen     bool
	hasDevice     bool
}

func (s diagShop) Config(context.Context) billing.Config {
	return billing.Config{AllowNew: s.allowNew}
}
func (s diagShop) Offers(context.Context) ([]billing.Offer, billing.Available, error) {
	return s.offers, billing.Available{}, nil
}
func (s diagShop) PackageOffers(context.Context, int64) ([]billing.PackageOffer, billing.Available, error) {
	return s.packageOffers, billing.Available{}, nil
}
func (s diagShop) DeviceOfferFor(context.Context, int64) (billing.DeviceOffer, billing.Available, bool, error) {
	return billing.DeviceOffer{}, billing.Available{}, s.hasDevice, nil
}
func (s diagShop) TrialOpen(context.Context, int64) bool { return s.trialOpen }

type diagBackend struct {
	stubBackend
	cfg           Config
	support       string
	acc           Account
	grants        domain.GrantsLeft
	pools         []Pool
	deviceBinding bool
	devices       []db.BoundDevice
	shop          diagShop
}

func (d *diagBackend) Config(context.Context) Config {
	if d.cfg.Lang != "" {
		return d.cfg
	}
	return Default("ru")
}
func (d *diagBackend) Brand(context.Context) string              { return "Shine VPN" }
func (d *diagBackend) SupportURL(context.Context) string         { return d.support }
func (d *diagBackend) Context(context.Context, int64) (Account, error) { return d.acc, nil }
func (d *diagBackend) GrantsLeft(context.Context, int64, time.Time) (domain.GrantsLeft, error) {
	return d.grants, nil
}
func (d *diagBackend) Pools(context.Context, int64, time.Time) ([]Pool, error) { return d.pools, nil }
func (d *diagBackend) DeviceBinding(context.Context) bool                      { return d.deviceBinding }
func (d *diagBackend) DeviceCount(context.Context, int64) (int64, error)       { return int64(len(d.devices)), nil }
func (d *diagBackend) Devices(context.Context, int64) ([]db.BoundDevice, error) {
	return d.devices, nil
}
func (d *diagBackend) Shop() Shop { return d.shop }

func hasCallback(kb *tgate.Keyboard, cb string) bool {
	if kb == nil {
		return false
	}
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if btn.CallbackData == cb {
				return true
			}
		}
	}
	return false
}

func hasURL(kb *tgate.Keyboard, u string) bool {
	if kb == nil {
		return false
	}
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if btn.URL == u {
				return true
			}
		}
	}
	return false
}

func TestDiagnoseAllNineBranches(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	futureExp := sql.NullInt64{Int64: now.Add(20 * 24 * time.Hour).Unix(), Valid: true}
	pastExp := sql.NullInt64{Int64: now.Add(-2 * 24 * time.Hour).Unix(), Valid: true}
	onlineAt := sql.NullInt64{Int64: now.Add(-10 * time.Minute).Unix(), Valid: true}

	newBot := func(be *diagBackend) *Bot {
		set := plus.NewStore(nil, log)
		set.Use(plus.Default())
		b := New(Deps{Backend: be, Log: log, Now: func() time.Time { return now }})
		b.x = &ext{set: set, log: log}
		return b
	}

	// 1. No subscription linked (!hasSub) via screen("dg")
	t.Run("1_no_sub", func(t *testing.T) {
		be := &diagBackend{
			support: "https://t.me/shine_support",
			shop: diagShop{
				allowNew:  true,
				trialOpen: true,
				offers:    []billing.Offer{{Tariff: db.Tariff{ID: 1, Name: "Shine"}}},
			},
		}
		b := newBot(be)
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "Подписка ещё не подключена") {
			t.Fatalf("unexpected text: %s", page.text)
		}
		if !hasCallback(page.kb, "tr") || !hasCallback(page.kb, "b") || !hasURL(page.kb, "https://t.me/shine_support") || !hasCallback(page.kb, "m") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}
	})

	// 2. Disabled subscription
	t.Run("2_disabled", func(t *testing.T) {
		u := db.User{ID: 1, Name: "MainSub", Status: "disabled", ExpiresAt: futureExp}
		be := &diagBackend{
			support: "https://t.me/shine_support",
			acc:     Account{Links: []db.User{u}},
		}
		b := newBot(be)
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "Подписка отключена администратором") {
			t.Fatalf("unexpected text: %s", page.text)
		}
		if !hasURL(page.kb, "https://t.me/shine_support") || !hasCallback(page.kb, "m") || hasCallback(page.kb, "r") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}
	})

	// 3. Expired subscription (by ExpiresAt <= now)
	t.Run("3_expired", func(t *testing.T) {
		u := db.User{ID: 1, Name: "MainSub", Status: "active", ExpiresAt: pastExp}
		be := &diagBackend{
			support: "https://t.me/shine_support",
			acc:     Account{Links: []db.User{u}},
		}
		b := newBot(be)
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "Срок подписки истёк") || !strings.Contains(page.text, "18 января 2027") {
			t.Fatalf("unexpected text: %s", page.text)
		}
		if !hasCallback(page.kb, "r") || !hasURL(page.kb, "https://t.me/shine_support") || !hasCallback(page.kb, "m") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}
	})

	// 4. Main traffic exhausted
	t.Run("4_main_traffic_exhausted", func(t *testing.T) {
		u := db.User{
			ID: 1, Name: "MainSub", Status: "active", ExpiresAt: futureExp,
			TrafficLimit: sql.NullInt64{Int64: 10 * domain.GiB, Valid: true},
			UsedUp:       4 * domain.GiB,
			UsedDown:     6 * domain.GiB,
			OnlineAt:     onlineAt,
		}
		be := &diagBackend{
			acc: Account{Links: []db.User{u}},
			shop: diagShop{
				packageOffers: []billing.PackageOffer{{Package: db.TrafficPackage{ID: 7, Name: "+10 ГБ", Bytes: 10 * domain.GiB}}},
			},
		}
		b := newBot(be)
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "Закончился основной трафик") {
			t.Fatalf("unexpected text: %s", page.text)
		}
		if !hasCallback(page.kb, "x") || !hasCallback(page.kb, "r") || !hasCallback(page.kb, "m") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}
	})

	// 5. Pool traffic exhausted
	t.Run("5_pool_exhausted", func(t *testing.T) {
		u := db.User{
			ID: 1, Name: "MainSub", Status: "active", ExpiresAt: futureExp,
			TrafficLimit: sql.NullInt64{Int64: 100 * domain.GiB, Valid: true},
			UsedDown:     2 * domain.GiB,
			OnlineAt:     onlineAt,
		}
		be := &diagBackend{
			acc:   Account{Links: []db.User{u}},
			pools: []Pool{{Name: "БС (Белые списки)", Used: 5 * domain.GiB, Limit: 5 * domain.GiB}},
			shop: diagShop{
				packageOffers: []billing.PackageOffer{{Package: db.TrafficPackage{ID: 8, Name: "+5 ГБ БС", Bytes: 5 * domain.GiB}}},
			},
		}
		b := newBot(be)
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "Закончился трафик: БС (Белые списки)") || !strings.Contains(page.text, "5 ГБ из 5 ГБ") {
			t.Fatalf("unexpected text: %s", page.text)
		}
		if !hasCallback(page.kb, "x") || !hasCallback(page.kb, "c") || !hasCallback(page.kb, "m") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}
	})

	// 6. Device limit reached (bound mode)
	t.Run("6_device_limit", func(t *testing.T) {
		u := db.User{
			ID: 1, Name: "MainSub", Status: "active", ExpiresAt: futureExp,
			DeviceLimit: sql.NullInt64{Int64: 2, Valid: true},
			DeviceMode:  domain.DeviceModeBound,
			UsedDown:    100 * 1024 * 1024,
			OnlineAt:    onlineAt,
		}
		be := &diagBackend{
			acc:           Account{Links: []db.User{u}},
			deviceBinding: true,
			devices:       []db.BoundDevice{{ID: 1, Name: "iPhone"}, {ID: 2, Name: "MacBook"}},
			shop:          diagShop{hasDevice: true},
		}
		b := newBot(be)
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "Достигнут лимит устройств") || !strings.Contains(page.text, "2 из 2") {
			t.Fatalf("unexpected text: %s", page.text)
		}
		if !hasCallback(page.kb, "d") || !hasCallback(page.kb, "e") || !hasCallback(page.kb, "m") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}
	})

	// 7. Never connected
	t.Run("7_never_connected", func(t *testing.T) {
		u := db.User{ID: 1, Name: "MainSub", Status: "active", ExpiresAt: futureExp}
		be := &diagBackend{
			support: "https://t.me/shine_support",
			acc:     Account{Links: []db.User{u}},
		}
		b := newBot(be)
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "Подписка активна, но VPN ещё не подключался") || !strings.Contains(page.text, "3 шага") {
			t.Fatalf("unexpected text: %s", page.text)
		}
		if !hasCallback(page.kb, "c") || !hasURL(page.kb, "https://t.me/shine_support") || !hasCallback(page.kb, "m") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}
	})

	// 8. Healthy sub, but server outage via HandleV3Event node.down / node.up + 12h expiry
	t.Run("8_down_nodes", func(t *testing.T) {
		curNow := now
		u := db.User{
			ID: 1, Name: "MainSub", Status: "active", ExpiresAt: futureExp,
			TrafficLimit: sql.NullInt64{Int64: 100 * domain.GiB, Valid: true},
			UsedDown:     5 * domain.GiB,
			OnlineAt:     onlineAt,
		}
		be := &diagBackend{
			support: "https://t.me/shine_support",
			acc:     Account{Links: []db.User{u}},
		}
		b := New(Deps{Backend: be, Log: log, Now: func() time.Time { return curNow }})
		set := plus.NewStore(nil, log)
		set.Use(plus.Default())
		b.x = &ext{set: set, log: log}

		_ = b.HandleV3Event(context.Background(), nil, v3.EventEnvelope{
			Type: "node.down",
			Data: json.RawMessage(`{"name":"Германия"}`),
		})
		_ = b.HandleV3Event(context.Background(), nil, v3.EventEnvelope{
			Type: "node.down",
			Data: json.RawMessage(`{"node":"Нидерланды"}`),
		})

		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "С подпиской всё в порядке, но на сервере сбой") ||
			!strings.Contains(page.text, "Германия, Нидерланды") {
			t.Fatalf("unexpected text: %s", page.text)
		}
		if !hasCallback(page.kb, "c") || !hasURL(page.kb, "https://t.me/shine_support") || !hasCallback(page.kb, "m") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}

		// node.up clears Германия; Нидерланды expires after >12h.
		_ = b.HandleV3Event(context.Background(), nil, v3.EventEnvelope{
			Type: "node.up",
			Data: json.RawMessage(`{"name":"Германия"}`),
		})
		if got := b.downNodeNames(); len(got) != 1 || got[0] != "Нидерланды" {
			t.Fatalf("downNodeNames after node.up = %v", got)
		}
		curNow = now.Add(13 * time.Hour)
		if got := b.downNodeNames(); len(got) != 0 {
			t.Fatalf("downNodeNames should auto-expire after 12h, got %v", got)
		}
	})

	// 9. Everything healthy (RU + EN)
	t.Run("9_healthy_ru_and_en", func(t *testing.T) {
		u := db.User{
			ID: 1, Name: "MainSub", Status: "active", ExpiresAt: futureExp,
			TrafficLimit: sql.NullInt64{Int64: 100 * domain.GiB, Valid: true},
			DeviceLimit:  sql.NullInt64{Int64: 3, Valid: true},
			UsedDown:     10 * domain.GiB,
			OnlineAt:     onlineAt,
		}
		be := &diagBackend{
			support:       "https://t.me/shine_support",
			acc:           Account{Links: []db.User{u}},
			pools:         []Pool{{Name: "БС", Used: 1 * domain.GiB, Limit: 5 * domain.GiB}},
			deviceBinding: true,
			devices:       []db.BoundDevice{{ID: 1, Name: "iPhone"}},
		}
		b := newBot(be)
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		for _, want := range []string{"С подпиской всё в порядке", "БС:", "1 из 3", "zapret", "GoodbyeDPI"} {
			if !strings.Contains(page.text, want) {
				t.Fatalf("healthy RU missing %q in:\n%s", want, page.text)
			}
		}
		if !hasCallback(page.kb, "c") || !hasURL(page.kb, "https://t.me/shine_support") || !hasCallback(page.kb, "m") {
			t.Fatalf("unexpected buttons: %+v", page.kb)
		}

		// English check
		enCfg := Default("en")
		be.cfg = enCfg
		enPage := b.screen(context.Background(), enCfg, 101, "dg", "")
		if !strings.Contains(enPage.text, "Your subscription is healthy") || !strings.Contains(enPage.text, "GoodbyeDPI") {
			t.Fatalf("unexpected EN output:\n%s", enPage.text)
		}
	})
}

func TestDiagnoseCustomTemplateLookAndActionMapping(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	u := db.User{
		ID: 1, Name: "MainSub", Status: "active",
		ExpiresAt: sql.NullInt64{Int64: now.Add(15 * 24 * time.Hour).Unix(), Valid: true},
		UsedDown:  2 * domain.GiB,
		OnlineAt:  sql.NullInt64{Int64: now.Unix(), Valid: true},
	}
	be := &diagBackend{acc: Account{Links: []db.User{u}}}
	set := plus.NewStore(nil, log)
	s := plus.Default()
	s.Texts[tplDiagnose] = "**CUSTOM {status_icon} {brand}**\n{verdict}\nDOWN:{down_nodes}\n{checklist}"
	s.ScreenMedia["diagnose"] = plus.Media{Kind: "photo", Source: "https://cdn.example/diag.png"}
	s.Look.Icons["diagnose"] = plus.Icon{ID: "5400060968216599913", Style: "primary"}
	s.Normalize()
	if err := s.Valid(); err != nil {
		t.Fatalf("diagnose settings invalid: %v", err)
	}
	if err := CheckTexts(&s); err != nil {
		t.Fatalf("CheckTexts(diagnose.screen): %v", err)
	}
	set.Use(s)

	b := New(Deps{Backend: be, Log: log, Now: func() time.Time { return now }})
	b.x = &ext{set: set, log: log}

	// Empty {down_nodes} line must be dropped by fillTemplate.
	page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
	if !strings.Contains(page.text, "<b>CUSTOM ✅ Shine VPN</b>") || strings.Contains(page.text, "DOWN:") {
		t.Fatalf("unexpected custom template output:\n%s", page.text)
	}
	if page.media == nil || page.media.Source != "https://cdn.example/diag.png" {
		t.Fatalf("expected diagnose screen media attached, got %+v", page.media)
	}

	// With a down node, the DOWN: line renders.
	b.RecordNodeStatus("Финляндия", true, now)
	pageDown := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
	if !strings.Contains(pageDown.text, "DOWN:") || !strings.Contains(pageDown.text, "Финляндия") {
		t.Fatalf("expected DOWN line with node name, got:\n%s", pageDown.text)
	}

	// actionButton maps "diagnose" -> "dg" whether user has a subscription or not.
	btnNoSub, ok1 := b.actionButton(context.Background(), Default("ru"), &ru, 101, plus.Action{Label: "Не работает VPN?", Do: "diagnose"}, "", false, "", subsOf{ok: false})
	btnSub, ok2 := b.actionButton(context.Background(), Default("ru"), &ru, 101, plus.Action{Label: "Не работает VPN?", Do: "diagnose"}, "", false, "", subsOf{ok: true, u: u})
	if !ok1 || btnNoSub.CallbackData != "dg" || !ok2 || btnSub.CallbackData != "dg" {
		t.Fatalf("actionButton(diagnose) = (%+v,%v) / (%+v,%v)", btnNoSub, ok1, btnSub, ok2)
	}

	// lookCtx.keys maps "dg" -> "diagnose".
	lc := &lookCtx{w: &ru}
	if k, _ := lc.keys(map[string]any{"text": "Не работает VPN?", "callback_data": "dg"}); k != "diagnose" {
		t.Fatalf("lookCtx.keys(dg) = %q, want diagnose", k)
	}
}

func buttonTextForCallback(kb *tgate.Keyboard, cb string) string {
	if kb == nil {
		return ""
	}
	for _, row := range kb.InlineKeyboard {
		for _, btn := range row {
			if btn.CallbackData == cb {
				return btn.Text
			}
		}
	}
	return ""
}

type countingDiagBackend struct {
	diagBackend
	deviceCalls int
}

func (c *countingDiagBackend) Devices(ctx context.Context, userID int64) ([]db.BoundDevice, error) {
	c.deviceCalls++
	return c.diagBackend.Devices(ctx, userID)
}

func TestDiagnoseEdgeCasesPoolUsageBoundDeviceReplayedOutageAndCustomButtons(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	futureExp := sql.NullInt64{Int64: now.Add(20 * 24 * time.Hour).Unix(), Valid: true}

	// 1. Pool usage avoids false neverConnected even when main used==0 and OnlineAt is unset.
	t.Run("pool_usage_not_never_connected", func(t *testing.T) {
		u := db.User{ID: 1, Name: "PoolUser", Status: "active", ExpiresAt: futureExp}
		be := &diagBackend{
			acc:   Account{Links: []db.User{u}},
			pools: []Pool{{Name: "БС", Used: 50 * 1024 * 1024, Limit: 5 * domain.GiB}},
		}
		b := New(Deps{Backend: be, Log: log, Now: func() time.Time { return now }})
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "С подпиской всё в порядке") {
			t.Fatalf("pool usage should avoid false neverConnected, got:\n%s", page.text)
		}
	})

	// 2. Bound device avoids false neverConnected and reuses device RPC cleanly (only 1 Devices call).
	t.Run("bound_device_not_never_connected_single_rpc", func(t *testing.T) {
		u := db.User{
			ID: 1, Name: "BoundUser", Status: "active", ExpiresAt: futureExp,
			DeviceLimit: sql.NullInt64{Int64: 3, Valid: true},
			DeviceMode:  domain.DeviceModeBound,
		}
		be := &countingDiagBackend{
			diagBackend: diagBackend{
				acc:           Account{Links: []db.User{u}},
				deviceBinding: true,
				devices:       []db.BoundDevice{{ID: 1, Name: "iPhone"}},
			},
		}
		b := New(Deps{Backend: be, Log: log, Now: func() time.Time { return now }})
		page := b.screen(context.Background(), be.Config(context.Background()), 101, "dg", "")
		if !strings.Contains(page.text, "С подпиской всё в порядке") {
			t.Fatalf("bound device should avoid false neverConnected, got:\n%s", page.text)
		}
		if be.deviceCalls != 1 {
			t.Fatalf("expected exactly 1 Devices RPC (reused between checks 6 and 7), got %d", be.deviceCalls)
		}
	})

	// 3. Replayed >12h old node.down event must be ignored.
	t.Run("replayed_old_node_down_ignored", func(t *testing.T) {
		u := db.User{
			ID: 1, Name: "ActiveUser", Status: "active", ExpiresAt: futureExp,
			UsedDown: 1024,
		}
		be := &diagBackend{acc: Account{Links: []db.User{u}}}
		b := New(Deps{Backend: be, Log: log, Now: func() time.Time { return now }})

		_ = b.HandleV3Event(context.Background(), nil, v3.EventEnvelope{
			Type: "node.down",
			At:   now.Add(-13 * time.Hour),
			Data: json.RawMessage(`{"name":"СтараяНода"}`),
		})
		if got := b.downNodeNames(); len(got) != 0 {
			t.Fatalf("replayed >12h node.down must be ignored, got %v", got)
		}
		// Fresh outage within 12h is tracked using ev.At.
		_ = b.HandleV3Event(context.Background(), nil, v3.EventEnvelope{
			Type: "node.down",
			At:   now.Add(-2 * time.Hour),
			Data: json.RawMessage(`{"name":"СвежаяНода"}`),
		})
		if got := b.downNodeNames(); len(got) != 1 || got[0] != "СвежаяНода" {
			t.Fatalf("expected СвежаяНода tracked, got %v", got)
		}
	})

	// 4. Custom w.buyTraffic and w.buyDevice admin text overrides take effect in diagnose buttons.
	t.Run("custom_buy_traffic_and_device_buttons", func(t *testing.T) {
		set := plus.NewStore(nil, log)
		s := plus.Default()
		s.Texts["buyTraffic"] = "🚀 Добавить ГБ"
		s.Texts["buyDevice"] = "💻 Добавить слот"
		set.Use(s)

		// 4a. Main traffic exhausted -> custom buyTraffic button
		uMain := db.User{
			ID: 1, Name: "MainSub", Status: "active", ExpiresAt: futureExp,
			TrafficLimit: sql.NullInt64{Int64: 10 * domain.GiB, Valid: true},
			UsedDown:     10 * domain.GiB,
		}
		beMain := &diagBackend{
			acc:  Account{Links: []db.User{uMain}},
			shop: diagShop{packageOffers: []billing.PackageOffer{{Package: db.TrafficPackage{ID: 1, Name: "+10 ГБ", Bytes: 10 * domain.GiB}}}},
		}
		b := New(Deps{Backend: beMain, Log: log, Now: func() time.Time { return now }})
		b.x = &ext{set: set, log: log}
		setWordsHook(b.x.words)
		t.Cleanup(func() { setWordsHook(nil) })

		pMain := b.screen(context.Background(), beMain.Config(context.Background()), 101, "dg", "")
		if got := buttonTextForCallback(pMain.kb, "x"); got != "🚀 Добавить ГБ" {
			t.Fatalf("main traffic button = %q, want custom buyTraffic", got)
		}

		// 4b. Pool traffic exhausted -> custom buyTraffic button
		uPool := db.User{
			ID: 1, Name: "PoolSub", Status: "active", ExpiresAt: futureExp,
			TrafficLimit: sql.NullInt64{Int64: 100 * domain.GiB, Valid: true},
			UsedDown:     1 * domain.GiB,
		}
		beMain.acc = Account{Links: []db.User{uPool}}
		beMain.pools = []Pool{{Name: "БС", Used: 5 * domain.GiB, Limit: 5 * domain.GiB}}
		pPool := b.screen(context.Background(), beMain.Config(context.Background()), 101, "dg", "")
		if got := buttonTextForCallback(pPool.kb, "x"); got != "🚀 Добавить ГБ" {
			t.Fatalf("pool traffic button = %q, want custom buyTraffic", got)
		}

		// 4c. Device limit reached -> custom buyDevice button
		uDev := db.User{
			ID: 1, Name: "DevSub", Status: "active", ExpiresAt: futureExp,
			DeviceLimit: sql.NullInt64{Int64: 1, Valid: true},
			DeviceMode:  domain.DeviceModeBound,
			UsedDown:    1 * domain.GiB,
		}
		beMain.acc = Account{Links: []db.User{uDev}}
		beMain.pools = nil
		beMain.deviceBinding = true
		beMain.devices = []db.BoundDevice{{ID: 1, Name: "Phone"}}
		beMain.shop.hasDevice = true
		pDev := b.screen(context.Background(), beMain.Config(context.Background()), 101, "dg", "")
		if got := buttonTextForCallback(pDev.kb, "e"); got != "💻 Добавить слот" {
			t.Fatalf("device limit button = %q, want custom buyDevice", got)
		}
	})

	// 5. Minimal stubs with Backend == nil or Backend.Shop() == nil never panic.
	t.Run("nil_backend_and_nil_shop_safe", func(t *testing.T) {
		bNil := New(Deps{Log: log, Now: func() time.Time { return now }})
		text, kb := bNil.diagnoseScreen(context.Background(), Default("ru"), &ru, 101, "", nil, db.User{}, false)
		if text == "" || kb == nil {
			t.Fatal("nil backend diagnoseScreen returned empty result")
		}
		text2, kb2 := bNil.diagnoseScreen(context.Background(), Default("ru"), &ru, 101, "", nil, db.User{ID: 1, Name: "S", Status: "active", UsedDown: 100}, true)
		if text2 == "" || kb2 == nil {
			t.Fatal("nil backend active sub diagnoseScreen returned empty result")
		}

		// stubBackend has Shop() == nil by default.
		bStub := New(Deps{Backend: &stubBackend{}, Log: log, Now: func() time.Time { return now }})
		text3, kb3 := bStub.diagnoseScreen(context.Background(), Default("ru"), &ru, 101, "", nil, db.User{}, false)
		if text3 == "" || kb3 == nil {
			t.Fatal("nil shop diagnoseScreen returned empty result")
		}
	})
}
