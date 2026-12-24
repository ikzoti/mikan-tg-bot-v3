package tgbot

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"mikanbot/internal/billing"
	"mikanbot/internal/db"
	"mikanbot/internal/plus"
	"mikanbot/internal/plus/plustest"
)

func TestLookKeysPerTermFallback(t *testing.T) {
	lc := &lookCtx{w: &ru}
	primary, fallback := lc.keys(map[string]any{"text": "3 мес. · 449 ₽", "callback_data": "t:15.90"})
	if primary != "term:90" || fallback != "term" {
		t.Fatalf("keys(t:15.90) = (%q, %q), want (term:90, term)", primary, fallback)
	}
	p2, f2 := lc.keys(map[string]any{"text": "3 мес. · 449 ₽", "callback_data": "tn:15.90"})
	if p2 != "term:90" || f2 != "term" {
		t.Fatalf("keys(tn:15.90) = (%q, %q), want (term:90, term)", p2, f2)
	}

	set := plus.Default()
	set.Look.On = true
	set.Look.Icons["term"] = plus.Icon{ID: "5397922486820058554"}
	set.Look.Icons["term:90"] = plus.Icon{Style: "success"}

	btn90 := map[string]any{"text": "3 мес. · 449 ₽", "callback_data": "t:15.90"}
	if !dressButton(btn90, primary, fallback, &set) {
		t.Fatal("expected dressButton to modify btn90")
	}
	if btn90["icon_custom_emoji_id"] != "5397922486820058554" || btn90["style"] != "success" {
		t.Fatalf("btn90 = %+v, want inherited icon + success style", btn90)
	}

	btn30 := map[string]any{"text": "1 мес. · 179 ₽", "callback_data": "t:15.30"}
	p30, f30 := lc.keys(btn30)
	if !dressButton(btn30, p30, f30, &set) {
		t.Fatal("expected dressButton to modify btn30")
	}
	if btn30["icon_custom_emoji_id"] != "5397922486820058554" {
		t.Fatalf("btn30 icon = %v, want fallback term icon", btn30["icon_custom_emoji_id"])
	}
	if _, hasStyle := btn30["style"]; hasStyle {
		t.Fatalf("btn30 should not have style, got %v", btn30["style"])
	}
}

func TestShopBackWithSkipSingleTariff(t *testing.T) {
	store := plus.NewStore(nil, nil)
	s := plus.Default()
	s.SkipSingleTariff = true
	store.Use(s)
	b := &Bot{x: &ext{set: store}}

	one := []billing.Offer{{Tariff: db.Tariff{ID: 15, Name: "Shine"}}}
	two := []billing.Offer{{Tariff: db.Tariff{ID: 15}}, {Tariff: db.Tariff{ID: 16}}}

	if got := b.shopBackWithOffers(&ru, "t", "15", "r", one)[0].CallbackData; got != "m" {
		t.Fatalf("single tariff term screen back = %q, want m", got)
	}
	if got := b.shopBackWithOffers(&ru, "t", "15.90", "r", one)[0].CallbackData; got != "t:15" {
		t.Fatalf("single tariff pay screen back = %q, want t:15", got)
	}
	if got := b.shopBackWithOffers(&ru, "t", "15", "r", two)[0].CallbackData; got != "r" {
		t.Fatalf("multi tariff back = %q, want r", got)
	}

	s.SkipSingleTariff = false
	store.Use(s)
	if got := b.shopBackWithOffers(&ru, "t", "15", "r", one)[0].CallbackData; got != "r" {
		t.Fatalf("skip disabled back = %q, want r", got)
	}
}

func TestDeviceShortWarnTemplateAndDefault(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	shortExp := now.Add(3*24*time.Hour + 2*time.Hour)
	longExp := now.Add(20 * 24 * time.Hour)

	remShort := shortExp.Sub(now)
	if remShort >= deviceShortWarnWindow {
		t.Fatalf("expected %v < %v", remShort, deviceShortWarnWindow)
	}
	remLong := longExp.Sub(now)
	if remLong < deviceShortWarnWindow {
		t.Fatalf("expected %v >= %v", remLong, deviceShortWarnWindow)
	}

	// Empty {short_warn} line must be dropped cleanly by fillTemplate.
	base := templateBase(tplDevice)
	outNoWarn := fillTemplate(base, map[string]string{
		"title":      "Доп. устройство",
		"now":        "Сейчас устройств: 2, станет 3.",
		"term":       "Действует до 30 января.",
		"left":       "Можно докупить ещё: 3.",
		"short_warn": "",
		"question":   "Как оплатить?",
	}, nil)
	if strings.Contains(outNoWarn, "⚠️") {
		t.Fatalf("unexpected warning when short_warn is empty: %q", outNoWarn)
	}

	outWarn := fillTemplate(base, map[string]string{
		"title":      "Доп. устройство",
		"now":        "Сейчас устройств: 2, станет 3.",
		"term":       "Действует до 14 января.",
		"left":       "Можно докупить ещё: 3.",
		"short_warn": "⚠️ До конца подписки осталось 4 дня.",
		"question":   "Как оплатить?",
	}, nil)
	if !strings.Contains(outWarn, "⚠️ До конца подписки осталось 4 дня.") {
		t.Fatalf("expected warning in template output, got: %q", outWarn)
	}
}

func TestScheduleNotConnectedDeduplicates(t *testing.T) {
	now := time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, kvSrv := plustest.NewKV("tok")
	t.Cleanup(kvSrv.Close)
	kv := plus.NewKV(kvSrv.URL+"/api/v1/addon", "tok", kvSrv.Client())

	autoStore := plus.NewAuto(kv, log, func() time.Time { return now })
	a := plus.DefaultAuto()
	a.Rules = []plus.Rule{{
		ID:      "nc1",
		Name:    "Помощь",
		On:      true,
		Trigger: "not_connected",
		Delay:   120,
		Created: now.Add(-time.Hour).Unix(),
		Message: plus.Message{Text: "Нужна помощь?"},
	}}
	if _, err := autoStore.Save(context.Background(), a, nil); err != nil {
		t.Fatalf("save auto: %v", err)
	}
	chats := plus.NewChats(kv, log, func() time.Time { return now })

	b := &Bot{
		d: Deps{Now: func() time.Time { return now }},
		x: &ext{e: Extras{Auto: autoStore, Chats: chats}},
	}
	u := db.User{ID: 42, TariffID: sql.NullInt64{}}
	b.scheduleNotConnected(context.Background(), 999, u, now)
	b.scheduleNotConnected(context.Background(), 999, u, now) // duplicate call must be ignored

	due := chats.TakeDue(now.Add(125 * time.Minute))
	if len(due) != 1 || due[0].Rule != "nc1" || due[0].User != 42 || due[0].TgID != 999 {
		t.Fatalf("expected exactly 1 scheduled due item, got %+v", due)
	}
}
