package v3

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestHandshakeAndBundleUpload(t *testing.T) {
	var uploaded atomic.Int32
	var gotBoot, gotTar string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/addon/session":
			gotBoot = r.Header.Get("Authorization")
			var req HandshakeRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode handshake: %v", err)
			}
			if req.Ref != DefaultRef || len(req.AddonAPI) == 0 || req.AddonAPI[0] != "3.0" {
				t.Fatalf("unexpected handshake req: %+v", req)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "mat_first",
				"expires_in": 900,
				"addon_api":  "3.0",
				"addon":      map[string]any{"iid": "inst-1", "ref": req.Ref, "version": req.Version, "epoch": 1},
				"grant": map[string]any{
					"rev":   1,
					"state": "active",
					"scopes": []map[string]any{
						{"scope": "bot:holder"},
						{"scope": "bot:chats"},
						{"scope": "alerts:send"},
					},
				},
				"inbox":     map[string]any{"lanes": []string{"interactive", "control", "events"}, "max_wait_ms": 25000},
				"ui_bundle": map[string]any{"have": false},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/addon/ui/bundle":
			if r.Header.Get("Authorization") != "Bearer mat_first" {
				t.Fatalf("bundle upload bad auth: %q", r.Header.Get("Authorization"))
			}
			if r.Header.Get("Content-Type") != "application/octet-stream" {
				t.Fatalf("bundle upload bad ct: %q", r.Header.Get("Content-Type"))
			}
			b, _ := io.ReadAll(r.Body)
			gotTar = string(b)
			uploaded.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(Config{
		APIURL:       srv.URL,
		BootstrapRaw: "mab_secret",
		Version:      "3.0.0",
		UIBundleHash: "sha256:abc",
		UIBundleTar:  []byte("tar-bytes"),
	})
	sess, err := c.Handshake(context.Background())
	if err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	if gotBoot != "Bootstrap mab_secret" {
		t.Fatalf("auth = %q", gotBoot)
	}
	if sess.Token != "mat_first" || c.Token() != "mat_first" {
		t.Fatalf("token = %q", c.Token())
	}
	if uploaded.Load() != 1 || gotTar != "tar-bytes" {
		t.Fatalf("bundle upload count=%d body=%q", uploaded.Load(), gotTar)
	}
	if !c.HasScope("bot:chats") || c.HasScope("users:read") {
		t.Fatalf("unexpected scopes: %+v", c.Grant().Scopes)
	}
}

func TestDoJSONRetryHeadersAnd202(t *testing.T) {
	var sessions atomic.Int32
	var calls atomic.Int32
	var gotInteraction, gotIdem string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			n := sessions.Add(1)
			tok := "mat_1"
			if n > 1 {
				tok = "mat_2"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      tok,
				"expires_in": 900,
				"addon_api":  "3.0",
				"ui_bundle":  map[string]any{"have": true},
			})
		case "/api/v1/accounts/acc_1/invoices":
			n := calls.Add(1)
			gotInteraction = r.Header.Get("Mikan-Interaction")
			gotIdem = r.Header.Get("Idempotency-Key")
			if n == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status": 401,
					"detail": "token_expired",
					"title":  "Unauthorized",
				})
				return
			}
			if r.Header.Get("Authorization") != "Bearer mat_2" {
				t.Fatalf("expected refreshed token mat_2, got %q", r.Header.Get("Authorization"))
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "confirmation_pending"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(Config{APIURL: srv.URL, BootstrapRaw: "mab_x"})
	if _, err := c.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	// Backdate lastRefresh so retry doesn't sleep 11s in unit test.
	c.mu.Lock()
	c.lastRefresh = time.Now().Add(-time.Minute)
	c.mu.Unlock()

	var resp map[string]any
	err := c.DoJSON(context.Background(), http.MethodPost, "/api/v1/accounts/acc_1/invoices",
		map[string]any{"tariff_id": 1}, &resp,
		RequestOptions{Interaction: "itx_42", AutoIdem: true},
	)
	if !IsCode(err, "confirmation_pending") || !IsHTTPStatus(err, http.StatusAccepted) {
		t.Fatalf("expected 202 confirmation_pending, got %v", err)
	}
	if gotInteraction != "itx_42" || gotIdem == "" {
		t.Fatalf("headers: interaction=%q idem=%q", gotInteraction, gotIdem)
	}
	if sessions.Load() != 2 || calls.Load() != 2 {
		t.Fatalf("sessions=%d calls=%d", sessions.Load(), calls.Load())
	}
}

func TestRefreshChatsAndSendAlert(t *testing.T) {
	var gotAlert map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "mat_ok",
				"expires_in": 900,
				"addon_api":  "3.0",
				"grant": map[string]any{
					"scopes": []map[string]any{{"scope": "bot:chats"}, {"scope": "alerts:send"}},
				},
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/bot/chats":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"id": -100123, "type": "supergroup", "title": "Ops", "thread_id": 7},
				},
			})
		case "/api/v1/addon/alerts":
			_ = json.NewDecoder(r.Body).Decode(&gotAlert)
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := c.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	chats, err := c.RefreshChats(context.Background())
	if err != nil || len(chats) != 1 || chats[0].ID != -100123 || chats[0].ThreadID != 7 {
		t.Fatalf("chats=%+v err=%v", chats, err)
	}
	err = c.SendAlert(context.Background(), "warn", "node DE down", "ev:1")
	if err != nil && !IsHTTPStatus(err, http.StatusAccepted) {
		t.Fatalf("SendAlert: %v", err)
	}
	if gotAlert["level"] != "warn" || gotAlert["text"] != "node DE down" {
		t.Fatalf("alert payload: %+v", gotAlert)
	}
}

func TestInboxRunnerDispatchAndAck(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var repliedOK, acked atomic.Int64
	var gotNotice BotNotice
	var gotEvent EventEnvelope
	var gotRPC string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      "mat_ok",
				"expires_in": 900,
				"addon_api":  "3.0",
				"inbox":      map[string]any{"lanes": []string{"interactive", "control", "events"}, "max_wait_ms": 50},
				"ui_bundle":  map[string]any{"have": true},
			})
		case "/api/v1/addon/inbox/l_rpc":
			repliedOK.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/api/v1/addon/inbox/ack":
			var b struct {
				Lane string `json:"lane"`
				Upto int64  `json:"upto"`
			}
			_ = json.NewDecoder(r.Body).Decode(&b)
			acked.Store(b.Upto)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := c.Handshake(ctx); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	runner := NewInboxRunner(c, InboxHandlers{
		OnUIRPC: func(ctx context.Context, rctx UIRPCCtx, body UIRPCBody) (any, error) {
			gotRPC = body.Method
			return map[string]any{"ok": true}, nil
		},
		OnNotice: func(ctx context.Context, id int64, n BotNotice) error {
			gotNotice = n
			return nil
		},
		OnEvent: func(ctx context.Context, e EventEnvelope) error {
			gotEvent = e
			return nil
		},
	}, nil)

	runner.handleItem(ctx, InboxItem{
		ID:    "1",
		Lease: "l_rpc",
		Lane:  "interactive",
		Kind:  "ui.rpc",
		Body:  json.RawMessage(`{"method":"GET /status"}`),
	})
	if gotRPC != "GET /status" || repliedOK.Load() != 1 {
		t.Fatalf("ui.rpc: method=%q replies=%d", gotRPC, repliedOK.Load())
	}

	runner.handleEventsBatch(ctx, []InboxItem{
		{
			ID:   "10",
			Lane: "events",
			Kind: "bot.notice",
			Body: json.RawMessage(`{"type":"payment.paid","tg_id":123,"user":7,"vars":{"amount":{"minor":29900,"currency":"RUB","exp":2}}}`),
		},
		{
			ID:   "11",
			Lane: "events",
			Kind: "event",
			Body: json.RawMessage(`{"id":11,"type":"node.down","v":1,"data":{"name":"DE-1"}}`),
		},
	})
	if gotNotice.Type != "payment.paid" || gotNotice.TgID != 123 {
		t.Fatalf("notice = %+v", gotNotice)
	}
	if m, ok := gotNotice.VarMoney("amount"); !ok || m.Minor != 29900 || m.Currency != "RUB" {
		t.Fatalf("notice amount = %+v ok=%v", m, ok)
	}
	if gotEvent.Type != "node.down" || gotEvent.ID != 11 {
		t.Fatalf("event = %+v", gotEvent)
	}
	if acked.Load() != 11 {
		t.Fatalf("acked = %d, want 11", acked.Load())
	}

	// Failure mid-batch must stop before acking the failing item.
	acked.Store(0)
	runner.h.OnEvent = func(ctx context.Context, e EventEnvelope) error {
		return errors.New("boom")
	}
	runner.handleEventsBatch(ctx, []InboxItem{
		{ID: "20", Lane: "events", Kind: "bot.notice", Body: json.RawMessage(`{"type":"user.expired","tg_id":5}`)},
		{ID: "21", Lane: "events", Kind: "event", Body: json.RawMessage(`{"id":21,"type":"node.up"}`)},
	})
	if acked.Load() != 20 {
		t.Fatalf("partial ack = %d, want 20", acked.Load())
	}
}

func TestInboxReplyErrorStrictSchema(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case "/api/v1/addon/inbox/l_err":
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := c.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	r := NewInboxRunner(c, InboxHandlers{}, nil)
	r.replyError(context.Background(), "l_err", "BAD CODE!", "must not be sent", false)

	errMap, _ := gotBody["error"].(map[string]any)
	if gotBody["ok"] != false || errMap["code"] != "internal" || errMap["retry"] != false {
		t.Fatalf("unexpected error reply: %+v", gotBody)
	}
	if _, hasMsg := errMap["message"]; hasMsg {
		t.Fatalf("inbox replyError must not send unknown field message: %+v", gotBody)
	}
}
