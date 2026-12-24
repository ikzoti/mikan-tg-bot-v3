package plus

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mikanbot/internal/v3"
)

func TestMenuNormalizeTrimsExpiredAndStarterIsValid(t *testing.T) {
	m := StarterMenu()
	if err := m.Valid(); err != nil {
		t.Fatalf("StarterMenu should be valid: %v", err)
	}
	m.Expired = "  main  "
	m.Normalize()
	if m.Expired != "main" {
		t.Fatalf("Expired = %q, want %q", m.Expired, "main")
	}
	if err := m.Valid(); err != nil {
		t.Fatalf("StarterMenu with trimmed Expired should be valid: %v", err)
	}
}

func TestStatsUniquePressesAndTagValidation(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := NewStats(nil, log, time.Now)

	// Spoofed/invalid tags AND unsent valid-format tags must be ignored.
	st.Pressed("evil:tag", 1)
	st.Pressed("x.unknown", 1)
	st.Pressed("b.forged999", 1)
	if len(st.All()) != 0 {
		t.Fatalf("invalid or unsent tags should be ignored, got %+v", st.All())
	}

	st.Sent("b.camp1")
	st.Pressed("b.camp1", 101)
	st.Pressed("b.camp1", 101)
	st.Pressed("b.camp1", 101)
	st.Pressed("b.camp1", 202)

	c := st.All()["b.camp1"]
	if c.Sent != 1 || c.Presses != 4 || c.UniquePresses != 2 {
		t.Fatalf("got %+v, want Sent=1 Presses=4 UniquePresses=2", c)
	}
}

func TestBroadcastValidatesTariffs(t *testing.T) {
	b := Broadcast{
		Audience: "active",
		Tariffs:  []string{"  Standard ", "Standard", "Pro"},
		Message:  Message{Text: "Привет!"},
	}
	if err := b.Valid(); err != nil {
		t.Fatal(err)
	}
	if len(b.Tariffs) != 2 || b.Tariffs[0] != "Standard" || b.Tariffs[1] != "Pro" {
		t.Fatalf("normalized tariffs = %v", b.Tariffs)
	}
}

func TestSettingsScreenMediaNormalizeAndValidate(t *testing.T) {
	s := Default()
	s.ScreenMedia = map[string]Media{
		"sub":     {Kind: "photo", Source: "https://cdn.example/sub.png"},
		"connect": {Kind: "animation", Source: "CgACAgIAAxkBAAIB"},
		"unknown": {Kind: "photo", Source: "https://cdn.example/drop.png"},
		"empty":   {},
	}
	s.Normalize()
	if len(s.ScreenMedia) != 2 {
		t.Fatalf("expected 2 valid screen media entries after Normalize, got %+v", s.ScreenMedia)
	}
	if err := s.Valid(); err != nil {
		t.Fatalf("valid screen media rejected: %v", err)
	}

	s.ScreenMedia["sub"] = Media{Kind: "photo", Source: "javascript:alert(1)"}
	if err := s.Valid(); err == nil {
		t.Fatal("expected invalid URL in screen_media to fail validation")
	}
}

func TestSettingsTermIconKeysAndNotConnectedTrigger(t *testing.T) {
	s := Default()
	s.SkipSingleTariff = true
	s.Look.On = true
	s.Look.Icons["term"] = Icon{ID: "5397922486820058554"}
	s.Look.Icons["term:90"] = Icon{Style: "success"}
	s.Look.Icons["term:bad"] = Icon{Style: "danger"}
	s.Normalize()
	if _, exists := s.Look.Icons["term:bad"]; exists {
		t.Fatal("invalid term:bad key should be dropped on Normalize")
	}
	if ic := s.Look.Icons["term:90"]; ic.Style != "success" {
		t.Fatalf("term:90 icon lost: %+v", ic)
	}
	if err := s.Valid(); err != nil {
		t.Fatalf("valid term:90 settings rejected: %v", err)
	}

	a := DefaultAuto()
	a.Rules = []Rule{{
		ID:      "nc1",
		Name:    "Помощь с подключением",
		On:      true,
		Trigger: "not_connected",
		Delay:   120,
		Tariffs: []string{"Пробный"},
		Message: Message{Text: "Нужна помощь с подключением?"},
	}}
	a.Normalize()
	if len(a.Rules[0].Tariffs) != 1 || a.Rules[0].Tariffs[0] != "Пробный" {
		t.Fatalf("not_connected should preserve Tariffs filter, got %v", a.Rules[0].Tariffs)
	}
	if err := a.Valid(); err != nil {
		t.Fatalf("not_connected rule failed validation: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	ru := rawUser{ID: 7, State: "active", UsedUp: 100, UsedDown: 250, OnlineAt: &now}
	sub := ru.toSub(nil)
	if sub.UsedBytes != 350 || sub.OnlineAt == nil || !sub.OnlineAt.Equal(now) {
		t.Fatalf("toSub traffic/online mismatch: %+v", sub)
	}
}

func TestKVv3PreconditionFailedAndCursorPagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/addon/kv/k1":
			if r.URL.Query().Get("if_absent") == "1" {
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"status":412,"detail":"kv_version_mismatch"}`))
				return
			}
			w.Header().Set("ETag", `"2"`)
			_, _ = w.Write([]byte(`{"version":2}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/addon/kv":
			if r.URL.Query().Get("cursor") == "" {
				_, _ = w.Write([]byte(`{"items":[{"key":"p:1"},{"key":"p:2"}],"next_cursor":"p:2"}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"key":"p:3"}],"next_cursor":""}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	kv := NewKV(srv.URL+"/api/v1/addon", "mat_test", srv.Client())
	if _, err := kv.Put(context.Background(), "k1", []byte("v"), -1, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on 412, got %v", err)
	}
	ver, err := kv.Put(context.Background(), "k1", []byte("v"), 0, 0)
	if err != nil || ver != 2 {
		t.Fatalf("put ver=%d err=%v", ver, err)
	}
	keys, err := kv.Keys(context.Background(), "p:")
	if err != nil || len(keys) != 3 || keys[2] != "p:3" {
		t.Fatalf("keys=%v err=%v", keys, err)
	}
}

func TestUsersV3ListAndForbidden(t *testing.T) {
	forbid := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_u", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/tariffs":
			_, _ = w.Write([]byte(`{"items":[{"id":5,"name":"Aurora"}]}`))
		case "/api/v1/users":
			if forbid {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"status":403,"detail":"scope_denied"}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"id":42,"name":"Alice","state":"active","tariff_id":5,"telegram":{"id":1001}},{"id":43,"name":null,"state":"off","tariff_id":5,"telegram":{"id":1002}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_u"})
	if _, err := cli.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	u := NewUsers(cli, slog.New(slog.DiscardHandler))
	all, err := u.All(context.Background())
	if err != nil || len(all) != 2 || all[0].TariffName != "Aurora" || all[0].TgID == nil || *all[0].TgID != 1001 || all[1].State != "disabled" || all[1].TgID == nil || *all[1].TgID != 1002 {
		t.Fatalf("All=%+v err=%v", all, err)
	}
	forbid = true
	if _, err := u.All(context.Background()); !errors.Is(err, ErrNoUsersAll) {
		t.Fatalf("expected ErrNoUsersAll, got %v", err)
	}
}
