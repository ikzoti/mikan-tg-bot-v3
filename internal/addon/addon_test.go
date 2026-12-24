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
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/ui/index.html", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("/ui/index.html = %d", rr.Code)
	}
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "font-src 'self';") || strings.Contains(csp, "font-src 'self' data:") {
		t.Fatalf("unexpected CSP: %q", csp)
	}
	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/ui/../../go.mod", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("path traversal = %d, want 404", rr.Code)
	}
}
