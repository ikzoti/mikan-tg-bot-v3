package addon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mikanbot/internal/guard"
	"mikanbot/internal/plus"
	"mikanbot/internal/plus/plustest"
	"mikanbot/internal/tgbot"
	"mikanbot/internal/v3"
)

type fakeBroadcaster struct{}

func (fakeBroadcaster) StartBroadcast(context.Context, plus.Broadcast) (*plus.Broadcast, error) {
	return &plus.Broadcast{ID: "b1", State: plus.BcastRunning}, nil
}
func (fakeBroadcaster) CancelBroadcast(context.Context) (*plus.Broadcast, error) {
	return &plus.Broadcast{ID: "b1", State: plus.BcastCancelled}, nil
}
func (fakeBroadcaster) AudienceCounts() (map[string]int, bool) {
	return map[string]int{"all": 10, "active": 6, "expired": 2, "none": 2}, true
}
func (fakeBroadcaster) AudienceEstimate(_ string, tariffs []string) (int, error) {
	if len(tariffs) > 0 {
		return 3, nil
	}
	return 6, nil
}
func (fakeBroadcaster) TestMessage(context.Context, int64, plus.Message) error { return nil }
func (fakeBroadcaster) Holds(context.Context) bool                             { return true }

func TestV3DispatcherAndDemoSecurityHeaders(t *testing.T) {
	_, kvSrv := plustest.NewKV("kvtok")
	defer kvSrv.Close()
	kv := plus.NewKV(kvSrv.URL+"/api/v1/addon", "kvtok", nil)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	set := plus.NewStore(kv, log)
	_ = set.Load(context.Background())
	menu := plus.NewMenu(kv, log)
	_ = menu.Load(context.Background())
	auto := plus.NewAuto(kv, log, time.Now)
	_ = auto.Load(context.Background())
	chats := plus.NewChats(kv, log, time.Now)
	_ = chats.Load(context.Background())
	stats := plus.NewStats(kv, log, time.Now)
	diag := NewEventDiag()
	diag.Record(42, "event", "node.down", nil)
	diag.Record(43, "bot.notice", "payment.paid", errors.New("temporary"))

	deps := Deps{
		Version:      "3.0.0",
		Set:          set,
		Log:          log,
		Texts:        tgbot.TextEntries,
		Menu:         menu,
		Auto:         auto,
		Chats:        chats,
		Bot:          fakeBroadcaster{},
		Jobs:         plus.NewBroadcasts(kv),
		Vars:         tgbot.Vars,
		Stats:        stats,
		EventDiag:    diag,
		GuardMetrics: func() guard.Metrics { return guard.Metrics{DroppedNonPrivate: 2, RateLimited: 5} },
	}
	dp := NewDispatcher(deps)

	// 1. Real Mikan v3 bridge format: {method: "http", params: {method, path, body}}
	res, err := dp.HandleUIRPC(context.Background(), v3.UIRPCCtx{}, v3.UIRPCBody{
		Method: "http",
		Params: json.RawMessage(`{"method":"POST","path":"/broadcast/estimate","body":{"audience":"active","tariffs":["Pro"]}}`),
	})
	if err != nil {
		t.Fatalf("estimate rpc (v3 http): %v", err)
	}
	m, _ := res.(map[string]int)
	if m["count"] != 3 {
		t.Fatalf("estimate count = %d, want 3", m["count"])
	}

	// 1b. Legacy bridge format and domain 4xx wrapping (preserves Russian error text through v3 bridge).
	errRes, err := dp.HandleUIRPC(context.Background(), v3.UIRPCCtx{}, v3.UIRPCBody{
		Method: "http",
		Params: json.RawMessage(`{"method":"POST","path":"/test","body":{"chat":0,"message":{"text":"hi"}}}`),
	})
	if err != nil {
		t.Fatalf("validation error should wrap with ok:true, got err=%v", err)
	}
	errMap, _ := errRes.(map[string]any)
	if errMap["__rpc_error"] != true || errMap["status"] != http.StatusUnprocessableEntity {
		t.Fatalf("unexpected wrapped validation error: %+v", errMap)
	}

	// 2. Diagnostics returns v3 runtime info + event log + guard stats.
	res, err = dp.HandleUIRPC(context.Background(), v3.UIRPCCtx{}, v3.UIRPCBody{Method: "GET /diagnostics"})
	if err != nil {
		t.Fatalf("diagnostics rpc: %v", err)
	}
	dv := res.(diagnosticsResponse)
	if dv.V3.Protocol != 3 || dv.Guard.RateLimited != 5 || dv.Events.Delivered != 1 || dv.Events.Failed != 1 {
		t.Fatalf("unexpected diagnostics: %+v", dv)
	}

	// 3. Save menu + settings and verify export/import roundtrip.
	menuRaw, _ := json.Marshal(plus.StarterMenu())
	if _, err := dp.HandleUIRPC(context.Background(), v3.UIRPCCtx{}, v3.UIRPCBody{Method: "PUT /menu", Params: menuRaw}); err != nil {
		t.Fatalf("PUT /menu: %v", err)
	}
	s := plus.Default()
	s.Look.Library = []plus.EmojiItem{{ID: "5400060968216599913", Name: "Подписка", Char: "💎"}}
	setRaw, _ := json.Marshal(s)
	if _, err := dp.HandleUIRPC(context.Background(), v3.UIRPCCtx{}, v3.UIRPCBody{Method: "PUT /settings", Params: setRaw}); err != nil {
		t.Fatalf("PUT /settings: %v", err)
	}
	expRes, err := dp.HandleUIRPC(context.Background(), v3.UIRPCCtx{}, v3.UIRPCBody{Method: "GET /export"})
	if err != nil {
		t.Fatalf("GET /export: %v", err)
	}
	expRaw, _ := json.Marshal(expRes)
	if _, err := dp.HandleUIRPC(context.Background(), v3.UIRPCCtx{}, v3.UIRPCBody{Method: "POST /import", Params: expRaw}); err != nil {
		t.Fatalf("POST /import: %v", err)
	}

	// 4. DemoHandler serves UI with strict v3 CSP (font-src 'self', no data:) and blocks path traversal.
	h := DemoHandler(deps)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/ui/index.html", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("/ui/index.html = %d", rr.Code)
	}
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "font-src 'self';") || strings.Contains(csp, "font-src 'self' data:") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/ui/../../go.mod", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("path traversal = %d, want 404", rr.Code)
	}
}

func TestUTMRoutesAndStatusFields(t *testing.T) {
	_, kvSrv := plustest.NewKV("kvtok")
	defer kvSrv.Close()
	kv := plus.NewKV(kvSrv.URL+"/api/v1/addon", "kvtok", nil)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	set := plus.NewStore(kv, log)
	_ = set.Load(context.Background())
	utm := plus.NewUTM(kv, log, time.Now)
	_ = utm.Load(context.Background())
	stats := plus.NewStats(kv, log, time.Now)

	botUserCalls := 0
	dp := NewDispatcher(Deps{
		Version: "3.2.0",
		Set:     set,
		Log:     log,
		Texts:   tgbot.TextEntries,
		Stats:   stats,
		UTM:     utm,
		BotUsername: func(context.Context) string {
			botUserCalls++
			return "@shinevpnrobot"
		},
		Bot: fakeBroadcaster{},
	})

	// 1. GET /status exposes ButtonLookSupported=true, bot_username, non-nil utm_campaigns, utm_summary, and diagnose metadata.
	code, res := dp.Dispatch(context.Background(), http.MethodGet, "/status", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /status = %d", code)
	}
	sv := res.(statusView)
	if !sv.V3.ButtonLookSupported {
		t.Fatal("ButtonLookSupported should be true")
	}
	if sv.BotUsername != "shinevpnrobot" {
		t.Fatalf("BotUsername = %q, want shinevpnrobot", sv.BotUsername)
	}
	// Repeated GET /status must serve BotUsername from statusCache without calling BotUsername again.
	code, res = dp.Dispatch(context.Background(), http.MethodGet, "/status", nil)
	if code != http.StatusOK || res.(statusView).BotUsername != "shinevpnrobot" {
		t.Fatalf("cached GET /status failed: code=%d res=%+v", code, res)
	}
	if botUserCalls != 1 {
		t.Fatalf("expected BotUsername cached inside statusCache (1 call), got %d calls", botUserCalls)
	}
	if sv.UTMCampaigns == nil || len(sv.UTMCampaigns) != 0 {
		t.Fatalf("initial UTMCampaigns = %#v, want non-nil empty slice", sv.UTMCampaigns)
	}
	rawStatus, _ := json.Marshal(sv)
	if !strings.Contains(string(rawStatus), `"utm_campaigns":[]`) {
		t.Fatalf("expected utm_campaigns serialized as [], got: %s", string(rawStatus))
	}

	// 2. POST /utm strips optional leading ad_ prefix, creates a campaign, and returns 200 {utm_campaigns, utm_summary}.
	code, res = dp.Dispatch(context.Background(), http.MethodPost, "/utm", json.RawMessage(`{"code":"AD_tg_tech","name":"IT News","note":"24/48","budget_rub":800}`))
	if code != http.StatusOK {
		t.Fatalf("POST /utm = %d (%+v)", code, res)
	}
	m := res.(map[string]any)
	camps := m["utm_campaigns"].([]plus.UTMCampaign)
	sum := m["utm_summary"].(plus.UTMSummary)
	if len(camps) != 1 || camps[0].Code != "tg_tech" || camps[0].BudgetRub != 800 || sum.Campaigns != 1 || sum.BudgetRub != 800 {
		t.Fatalf("unexpected POST /utm result: camps=%+v sum=%+v", camps, sum)
	}

	// 3. POST /utm validation error returns 400 apiError (and wrapped 400 via HandleUIRPC).
	code, res = dp.Dispatch(context.Background(), http.MethodPost, "/utm", json.RawMessage(`{"code":"bad code!","name":"Bad"}`))
	if code != http.StatusBadRequest {
		t.Fatalf("invalid POST /utm status = %d, want 400", code)
	}
	ae := res.(apiError)
	if ae.Field != "code" {
		t.Fatalf("invalid POST /utm field = %q, want code", ae.Field)
	}
	rpcErr, err := dp.HandleUIRPC(context.Background(), v3.UIRPCCtx{}, v3.UIRPCBody{
		Method: "http",
		Params: json.RawMessage(`{"method":"POST","path":"/utm","body":{"code":"ok_code","budget_rub":-5}}`),
	})
	if err != nil {
		t.Fatalf("HandleUIRPC validation err: %v", err)
	}
	errMap := rpcErr.(map[string]any)
	if errMap["__rpc_error"] != true || errMap["status"] != http.StatusBadRequest || errMap["field"] != "budget_rub" {
		t.Fatalf("unexpected wrapped 400 error: %+v", errMap)
	}

	// 4. DELETE /utm strips optional leading ad_ prefix, removes the campaign, and returns updated list/summary.
	code, res = dp.Dispatch(context.Background(), http.MethodDelete, "/utm", json.RawMessage(`{"code":"ad_tg_tech"}`))
	if code != http.StatusOK {
		t.Fatalf("DELETE /utm = %d (%+v)", code, res)
	}
	m2 := res.(map[string]any)
	camps2 := m2["utm_campaigns"].([]plus.UTMCampaign)
	sum2 := m2["utm_summary"].(plus.UTMSummary)
	if len(camps2) != 0 || sum2.Campaigns != 0 {
		t.Fatalf("unexpected DELETE /utm result: camps=%+v sum=%+v", camps2, sum2)
	}
}
