package tgate

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeTelegram turns down any body with an icon as Telegram would a custom emoji the bot may
// not use, or says the message is not modified when told to.
type fakeTelegram struct {
	mu          sync.Mutex
	bodies      []string
	notModified bool
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.bodies = append(f.bodies, string(b))
	nm := f.notModified
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	switch {
	case nm:
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: message is not modified"})
	case strings.Contains(string(b), "icon_custom_emoji_id"):
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": "Bad Request: DOCUMENT_INVALID"})
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 7, "chat": map[string]any{"id": 1, "type": "private"}}})
	}
}

func TestDressedBodyRefusedGoesPlain(t *testing.T) {
	f := &fakeTelegram{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, "0:t", nil)
	var refused []string
	c.Decorate(func(method string, body []byte) ([]byte, bool) {
		return []byte(strings.Replace(string(body), `"text":"Подписка"`, `"text":"Подписка","icon_custom_emoji_id":"1"`, 1)), true
	}, func(method string, err error) { refused = append(refused, method+": "+err.Error()) })
	kb := &Keyboard{InlineKeyboard: [][]Button{{{Text: "Подписка", CallbackData: "s"}}}}
	m, err := c.Send(context.Background(), 1, "привет", kb, false)
	if err != nil || m.MessageID != 7 {
		t.Fatalf("send: %v %+v", err, m)
	}
	if len(f.bodies) != 2 || !strings.Contains(f.bodies[0], "icon_custom_emoji_id") || strings.Contains(f.bodies[1], "icon_custom_emoji_id") {
		t.Fatalf("bodies %q", f.bodies)
	}
	if len(refused) != 1 || !strings.Contains(refused[0], "DOCUMENT_INVALID") {
		t.Fatalf("refused %q", refused)
	}
	// An edit to the same content is no refusal of the look: it is not sent again plain,
	// which would take the icons off a menu that has them.
	f.mu.Lock()
	f.bodies, f.notModified = nil, true
	f.mu.Unlock()
	if err := c.Edit(context.Background(), 1, 7, "привет", kb); err != nil {
		t.Fatalf("not modified is no error: %v", err)
	}
	if len(f.bodies) != 1 {
		t.Fatalf("an unchanged edit went %d times", len(f.bodies))
	}
}

func TestUndressedClientIsMikans(t *testing.T) {
	f := &fakeTelegram{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(srv.URL, "0:t", nil)
	if _, err := c.Send(context.Background(), 1, "x", nil, false); err != nil {
		t.Fatal(err)
	}
	c.Decorate(func(string, []byte) ([]byte, bool) { return nil, false }, nil)
	if _, err := c.Send(context.Background(), 1, "x", nil, false); err != nil {
		t.Fatal(err)
	}
	if len(f.bodies) != 2 || f.bodies[0] != f.bodies[1] {
		t.Fatalf("bodies %q", f.bodies)
	}
}

func TestMediaErrorIsNotRefusedLook(t *testing.T) {
	mediaErrs := []string{
		"Bad Request: wrong type of the web page content",
		"Bad Request: failed to get HTTP URL content",
		"Bad Request: wrong file identifier/HTTP URL specified",
		"Bad Request: MEDIA_CAPTION_TOO_LONG",
	}
	for _, desc := range mediaErrs {
		err := &APIError{Code: 400, Description: desc}
		if !IsMediaError(err) {
			t.Fatalf("IsMediaError(%q) = false, want true", desc)
		}
		if Refused(err) {
			t.Fatalf("Refused(%q) = true, want false (media error must not trigger look fallback)", desc)
		}
	}
	lookErr := &APIError{Code: 400, Description: "Bad Request: DOCUMENT_INVALID"}
	if IsMediaError(lookErr) {
		t.Fatal("DOCUMENT_INVALID must not be classified as media error")
	}
	if !Refused(lookErr) {
		t.Fatal("DOCUMENT_INVALID should be classified as Refused look")
	}
}

func TestButtonStylePreservedAndFallsBackWithoutLosingIcons(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	denyStyle := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		deny := denyStyle
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if deny && strings.Contains(string(b), `"style"`) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":          false,
				"error_code":  403,
				"description": "bot_method_denied: reply_markup.inline_keyboard[0][0].style: вне закрытого списка полей кнопки 3.0",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 9, "chat": map[string]any{"id": 1, "type": "private"}}})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "0:t", nil)
	kb := &Keyboard{InlineKeyboard: [][]Button{{{Text: "Оплатить", CallbackData: "p", Icon: "5368324170671202286", Style: "success"}}}}

	// 1. Modern Mikan v3.0 proxy accepts both style and icon_custom_emoji_id in one shot.
	m, err := c.Send(context.Background(), 1, "ок", kb, false)
	if err != nil || m.MessageID != 9 {
		t.Fatalf("send with style: err=%v msg=%+v", err, m)
	}
	if len(bodies) != 1 || !strings.Contains(bodies[0], `"style":"success"`) || !strings.Contains(bodies[0], `"icon_custom_emoji_id":"5368324170671202286"`) {
		t.Fatalf("expected style and icon preserved, got %q", bodies)
	}

	// 2. Older rc.1 proxy denies style: retry strips ONLY style while keeping icon_custom_emoji_id.
	mu.Lock()
	bodies = nil
	denyStyle = true
	mu.Unlock()
	m, err = c.Send(context.Background(), 1, "ок", kb, false)
	if err != nil || m.MessageID != 9 {
		t.Fatalf("fallback without style failed: err=%v msg=%+v", err, m)
	}
	if len(bodies) != 2 {
		t.Fatalf("expected 2 attempts (with style -> without style), got %d: %q", len(bodies), bodies)
	}
	if strings.Contains(bodies[1], `"style"`) {
		t.Fatalf("second attempt still contained style: %q", bodies[1])
	}
	if !strings.Contains(bodies[1], `"icon_custom_emoji_id":"5368324170671202286"`) {
		t.Fatalf("second attempt lost icon_custom_emoji_id: %q", bodies[1])
	}
}

func TestIsUserBlockedExcludesMikanProxy403(t *testing.T) {
	if !IsUserBlocked(&APIError{Code: 403, Description: "Forbidden: bot was blocked by the user"}) {
		t.Fatal("real Telegram blocked 403 must return IsUserBlocked=true")
	}
	for _, desc := range []string{
		"link_host_denied: t.me is not allowed",
		"bot_method_denied: field style denied",
		"scope_denied: bot:holder revoked",
		"chat_denied: chat not granted",
	} {
		err := &APIError{Code: 403, Description: desc}
		if IsUserBlocked(err) {
			t.Fatalf("proxy policy 403 (%q) must NOT mark user as blocked", desc)
		}
		if !IsProxyPolicyError(err) {
			t.Fatalf("proxy policy 403 (%q) should match IsProxyPolicyError", desc)
		}
	}
}

func TestShareURLDeniedFallsBackToCallbackPreservingLook(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(b), "https://t.me/share/url?") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok":          false,
				"error_code":  403,
				"description": `link_host_denied: links: "t.me" is not allowed`,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 15, "chat": map[string]any{"id": 1, "type": "private"}}})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "0:t", nil)
	kb := &Keyboard{InlineKeyboard: [][]Button{
		{{Text: "📤 Поделиться с другом", URL: "https://t.me/share/url?url=https%3A%2F%2Ft.me%2Fbot%3Fstart%3Dref_abc", Icon: "5397627306602702019", Style: "primary"}},
		{{Text: "Назад", CallbackData: "m"}},
	}}
	m, err := c.Send(context.Background(), 1, "Рефералка", kb, false)
	if err != nil || m.MessageID != 15 {
		t.Fatalf("expected graceful share fallback, got err=%v msg=%+v", err, m)
	}
	if !c.ShareURLDenied() {
		t.Fatal("expected ShareURLDenied() to become true after link_host_denied")
	}
	if len(bodies) != 2 {
		t.Fatalf("expected 2 requests (share url -> rf:share fallback), got %d", len(bodies))
	}
	if !strings.Contains(bodies[1], `"callback_data":"rf:share"`) {
		t.Fatalf("fallback request missing rf:share callback: %s", bodies[1])
	}
	if !strings.Contains(bodies[1], `"icon_custom_emoji_id":"5397627306602702019"`) || !strings.Contains(bodies[1], `"style":"primary"`) {
		t.Fatalf("fallback request lost button icon/style: %s", bodies[1])
	}
}
