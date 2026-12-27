package tgate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAuditTgateFixes_SSRFProxyValidation(t *testing.T) {
	badURLs := []string{
		"http://example.com/a.jpg",
		"https://localhost/a.jpg",
		"https://sub.localhost/a.jpg",
		"https://127.0.0.1/a.jpg",
		"https://169.254.169.254/latest",
		"https://1.1.1.1:8443/a.jpg",
		"https://[::1]/a.jpg",
	}
	for _, raw := range badURLs {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}
		if validateSafeMediaURL(u) == nil {
			t.Fatalf("validateSafeMediaURL(%q) must fail", raw)
		}
	}
	okU, _ := url.Parse("https://cdn.example.com/pic.jpg")
	if err := validateSafeMediaURL(okU); err != nil {
		t.Fatalf("validateSafeMediaURL(valid) failed: %v", err)
	}

	// With HTTPS_PROXY set, localhost and non-443 must still be blocked (no ProxyFromEnvironment bypass).
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:9")
	t.Setenv("NO_PROXY", "*")
	hc := newSafeMediaClient()
	for _, raw := range []string{"https://localhost/a.jpg", "https://127.0.0.1/a.jpg", "https://example.com:8443/a.jpg"} {
		if _, _, _, err := downloadURL(context.Background(), hc, raw, maxMediaUploadBytes); err == nil {
			t.Fatalf("proxied safe media client must block %q even with NO_PROXY=*", raw)
		}
	}
}

func TestAuditTgateFixes_ShareURLScopeResetAndStyleRetry(t *testing.T) {
	// C13: Non-referral t.me/share/url buttons must NOT be hijacked to rf:share.
	nonRef := []byte(`{"reply_markup":{"inline_keyboard":[[{"text":"Share","url":"https://t.me/share/url?url=https%3A%2F%2Fexample.com%2Fnews"}]]}}`)
	if _, ok := rewriteShareURLToCallback(nonRef); ok {
		t.Fatal("non-referral share button must not be rewritten to rf:share")
	}

	// C12: When rc.1 proxy rejects button style first and link_host_denied second, sendWithLook still falls back to rf:share.
	var mu sync.Mutex
	var attempts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		s := string(b)
		mu.Lock()
		attempts++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(s, `"style"`) {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 403, "description": "bot_method_denied: style"})
			return
		}
		if strings.Contains(s, "https://t.me/share/url?") {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 403, "description": "link_host_denied: t.me"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 21, "chat": map[string]any{"id": 1, "type": "private"}}})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "0:t", nil)
	kb := &Keyboard{InlineKeyboard: [][]Button{
		{{Text: "Поделиться", URL: "https://t.me/share/url?url=https%3A%2F%2Ft.me%2Fbot%3Fstart%3Dref_xyz", Style: "primary"}},
	}}
	m, err := c.Send(context.Background(), 1, "ref", kb, false)
	if err != nil || m.MessageID != 21 {
		t.Fatalf("expected style-strip + share fallback to succeed, got err=%v msg=%+v", err, m)
	}
	if !c.ShareURLDenied() {
		t.Fatal("expected ShareURLDenied() = true")
	}
	c.ResetShareURLDenied()
	if c.ShareURLDenied() {
		t.Fatal("ResetShareURLDenied() must clear shareURLDenied")
	}
}

func TestAuditTgateFixes_PurgeBulkSuppressesInFlightRetries(t *testing.T) {
	c := NewClient("http://127.0.0.1:1", "0:t", nil)
	now := time.Now()
	o := NewOutbox(c, Limits{Total: 30, Bulk: 20, PerChat: 1, Burst: 3, Workers: 2, MaxTries: 3}, func() time.Time { return now }, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go o.Run(ctx)

	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	var calls atomic.Int32

	o.Bulk(100, func(context.Context, *Client) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return &APIError{Code: 500, Description: "transient"}
	}, func(err error) {
		done <- err
	})

	<-started
	o.PurgeBulk()
	close(release)

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled after PurgeBulk, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for purged in-flight bulk job")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("purged bulk job must not retry after PurgeBulk, calls=%d", got)
	}
}
