package v3

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAuditV3Fixes_InboxBackoffPoisonPillShutdownAckAndVarBool(t *testing.T) {
	// C07: BotNotice.VarString decodes JSON booleans.
	n := BotNotice{
		Vars: map[string]json.RawMessage{
			"created":  json.RawMessage(`true`),
			"disabled": json.RawMessage(`false`),
			"days":     json.RawMessage(`7`),
		},
	}
	if got := n.VarString("created"); got != "true" {
		t.Fatalf("VarString(created) = %q, want true", got)
	}
	if got := n.VarString("disabled"); got != "false" {
		t.Fatalf("VarString(disabled) = %q, want false", got)
	}
	if got := n.VarString("days"); got != "7" {
		t.Fatalf("VarString(days) = %q, want 7", got)
	}

	// errorlint: errorCodeOf unwraps wrapped *RPCError via errors.As.
	wrapped := fmt.Errorf("outer: %w", &RPCError{Status: 400, Code: "custom_code"})
	if got := errorCodeOf(wrapped); got != "custom_code" {
		t.Fatalf("errorCodeOf(wrapped) = %q, want custom_code", got)
	}

	// C01 & C06: Permanent 4xx event is dropped & ACKed; transient failure stops batch;
	// shutdown mid-batch still sends partial ACK despite canceled ctx.
	var ackMu sync.Mutex
	var acks []int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "mat_1", "expires_in": 900, "ui_bundle": map[string]any{"have": true}})
		case "/api/v1/addon/inbox/ack":
			var body struct {
				Upto int64 `json:"upto"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			ackMu.Lock()
			acks = append(acks, body.Upto)
			ackMu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cli := NewClient(Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := cli.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}

	// Permanent 400 error on item 10 must be dropped so item 11 still processes and acks 11.
	runner := NewInboxRunner(cli, InboxHandlers{
		OnEvent: func(_ context.Context, ev EventEnvelope) error {
			if ev.ID == 10 {
				return &Problem{Status: 400, Detail: "bad_alert"}
			}
			return nil
		},
	}, nil)
	failed := runner.handleEventsBatch(context.Background(), []InboxItem{
		{ID: FlexID("10"), Kind: "event", Body: json.RawMessage(`{"id":10,"type":"node.down"}`)},
		{ID: FlexID("11"), Kind: "event", Body: json.RawMessage(`{"id":11,"type":"node.up"}`)},
	})
	if failed {
		t.Fatal("permanent 400 item should be dead-lettered rather than stalling batch")
	}

	// Transient error stops batch and returns hadFailure=true.
	runner2 := NewInboxRunner(cli, InboxHandlers{
		OnEvent: func(_ context.Context, _ EventEnvelope) error {
			return errors.New("temporary 503")
		},
	}, nil)
	if !runner2.handleEventsBatch(context.Background(), []InboxItem{
		{ID: FlexID("20"), Kind: "event", Body: json.RawMessage(`{"id":20,"type":"node.down"}`)},
	}) {
		t.Fatal("transient error must return hadFailure=true for pollLoop backoff")
	}

	// Shutdown mid-batch cancels ctx after item 30; partial ACK 30 must still reach server.
	cctx, cancel := context.WithCancel(context.Background())
	runner3 := NewInboxRunner(cli, InboxHandlers{
		OnEvent: func(_ context.Context, ev EventEnvelope) error {
			if ev.ID == 30 {
				cancel()
			}
			return nil
		},
	}, nil)
	runner3.handleEventsBatch(cctx, []InboxItem{
		{ID: FlexID("30"), Kind: "event", Body: json.RawMessage(`{"id":30,"type":"node.down"}`)},
		{ID: FlexID("31"), Kind: "event", Body: json.RawMessage(`{"id":31,"type":"node.up"}`)},
	})

	ackMu.Lock()
	defer ackMu.Unlock()
	if len(acks) != 2 || acks[0] != 11 || acks[1] != 30 {
		t.Fatalf("unexpected acks = %v, want [11 30]", acks)
	}
}

func TestAuditV3Fixes_RefreshIfNeededCoalescesConcurrent401s(t *testing.T) {
	var handshakes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := handshakes.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token":      fmt.Sprintf("mat_%d", n),
			"expires_in": 900,
			"ui_bundle":  map[string]any{"have": true},
		})
	}))
	defer srv.Close()

	cli := NewClient(Config{APIURL: srv.URL, BootstrapRaw: "mab_1"})
	if _, err := cli.Handshake(context.Background()); err != nil {
		t.Fatalf("initial Handshake: %v", err)
	}
	// Backdate lastRefresh so RefreshIfNeeded does not sleep 11s in test.
	cli.mu.Lock()
	cli.lastRefresh = cli.lastRefresh.Add(-minRefreshCooldown - time.Second)
	stale := cli.token
	cli.mu.Unlock()

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := cli.RefreshIfNeeded(context.Background(), stale); err != nil {
				t.Errorf("RefreshIfNeeded: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := handshakes.Load(); got != 2 {
		t.Fatalf("expected 2 total handshakes (1 initial + 1 coalesced refresh), got %d", got)
	}
}
