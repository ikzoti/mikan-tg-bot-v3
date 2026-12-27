package v3

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxRespBody          = 8 << 20
	minRefreshCooldown   = 11 * time.Second // POST /api/v1/addon/session limit is 6/min
	defaultSessionExpiry = 900 * time.Second
)

// Config configures a Mikan v3 API client.
type Config struct {
	APIURL        string // MIKAN_API base URL (without trailing slash)
	BootstrapFile string // /run/mikan/bootstrap or MIKAN_BOOTSTRAP_FILE
	BootstrapRaw  string // optional in-memory bootstrap token (for tests)
	Ref           string // manifest ref, e.g. "ikzoti/mikan-tg-bot"
	Version       string // addon semver
	UIBundleHash  string // "sha256:..." matching contributes.ui.bundle
	UIBundleTar   []byte // deterministic tar uploaded when ui_bundle.have == false
	HTTPClient    *http.Client
	Log           *slog.Logger
}

// Client manages Mikan v3 authentication (mab_ -> mat_), session refresh,
// and authenticated requests to /api/v1/* on the addon listener.
type Client struct {
	cfg Config
	hc  *http.Client
	log *slog.Logger

	mu          sync.RWMutex
	token       string
	expiresAt   time.Time
	lastRefresh time.Time
	session     SessionResponse
	chats       []GrantedChat

	refreshMu sync.Mutex
	idemSeq   atomic.Uint64
}

// NewClient constructs a v3 API client. Call Handshake(ctx) before making API requests.
func NewClient(cfg Config) *Client {
	if cfg.Ref == "" {
		cfg.Ref = DefaultRef
	}
	if cfg.Version == "" {
		cfg.Version = "dev"
	}
	if cfg.BootstrapFile == "" && cfg.BootstrapRaw == "" {
		cfg.BootstrapFile = "/run/mikan/bootstrap"
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{
			Timeout: 45 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	cfg.APIURL = strings.TrimRight(cfg.APIURL, "/")
	return &Client{cfg: cfg, hc: hc, log: log}
}

// BaseURL returns the configured MIKAN_API base URL.
func (c *Client) BaseURL() string { return c.cfg.APIURL }

// HTTPClient returns the underlying HTTP client.
func (c *Client) HTTPClient() *http.Client { return c.hc }

// Token returns the current mat_ access token.
func (c *Client) Token() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.token
}

// Session returns a copy of the latest handshake response.
func (c *Client) Session() SessionResponse {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.session
}

// Grant returns the latest approved grant.
func (c *Client) Grant() Grant {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.session.Grant
}

// HasScope reports whether the current grant includes scope.
func (c *Client) HasScope(scope string) bool {
	return c.Grant().HasScope(scope)
}

// GrantedChats returns the cached list of admin-granted chats (bot:chats).
func (c *Client) GrantedChats() []GrantedChat {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]GrantedChat, len(c.chats))
	copy(out, c.chats)
	return out
}

func (c *Client) readBootstrap() (string, error) {
	if c.cfg.BootstrapRaw != "" {
		return strings.TrimSpace(c.cfg.BootstrapRaw), nil
	}
	raw, err := os.ReadFile(c.cfg.BootstrapFile)
	if err != nil {
		return "", fmt.Errorf("read bootstrap %s: %w", c.cfg.BootstrapFile, err)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" {
		return "", fmt.Errorf("bootstrap file %s is empty", c.cfg.BootstrapFile)
	}
	return tok, nil
}

// Handshake exchanges the bootstrap token (mab_) for a short-lived mat_ access token
// via POST /api/v1/addon/session. If the panel reports ui_bundle.have == false and
// a bundle tar is configured, it uploads the bundle automatically.
func (c *Client) Handshake(ctx context.Context) (SessionResponse, error) {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	return c.handshakeLocked(ctx)
}

func (c *Client) handshakeLocked(ctx context.Context) (SessionResponse, error) {
	boot, err := c.readBootstrap()
	if err != nil {
		return SessionResponse{}, err
	}
	reqBody := HandshakeRequest{
		SDK:      "mikan-tg-bot/" + c.cfg.Version,
		AddonAPI: []string{AddonAPI},
		Ref:      c.cfg.Ref,
		Version:  c.cfg.Version,
		UIBundle: c.cfg.UIBundleHash,
		Features: []string{"inbox.batch", "kv.batch", "ui.bundle"},
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return SessionResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.APIURL+"/api/v1/addon/session", bytes.NewReader(payload))
	if err != nil {
		return SessionResponse{}, err
	}
	req.Header.Set("Authorization", "Bootstrap "+boot)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.hc.Do(req)
	if err != nil {
		return SessionResponse{}, fmt.Errorf("addon session: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))
	if err != nil {
		return SessionResponse{}, fmt.Errorf("addon session read: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return SessionResponse{}, parseProblem(resp.StatusCode, body)
	}
	var out SessionResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return SessionResponse{}, fmt.Errorf("addon session decode: %w", err)
	}
	if out.Token == "" {
		return SessionResponse{}, errors.New("addon session returned empty token")
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = defaultSessionExpiry
	}
	now := time.Now()
	c.mu.Lock()
	c.token = out.Token
	c.expiresAt = now.Add(ttl)
	c.lastRefresh = now
	c.session = out
	c.mu.Unlock()

	if !out.UIBundle.Have && len(c.cfg.UIBundleTar) > 0 {
		if err := c.uploadUIBundle(ctx, out.Token); err != nil {
			c.log.Warn("ui bundle upload failed", "err", err)
		} else {
			c.log.Info("ui bundle uploaded", "sha256", c.cfg.UIBundleHash, "bytes", len(c.cfg.UIBundleTar))
		}
	}
	return out, nil
}

func (c *Client) uploadUIBundle(ctx context.Context, tok string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.cfg.APIURL+"/api/v1/addon/ui/bundle", bytes.NewReader(c.cfg.UIBundleTar))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseProblem(resp.StatusCode, body)
	}
	return nil
}

// RefreshIfNeeded refreshes the mat_ token if the caller saw an expired/stale token,
// respecting the 6/min handshake rate limit and coalescing concurrent 401 storms.
func (c *Client) RefreshIfNeeded(ctx context.Context, staleToken string) error {
	c.mu.RLock()
	cur := c.token
	c.mu.RUnlock()
	if cur != "" && cur != staleToken {
		return nil // another goroutine already refreshed it
	}
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()

	c.mu.RLock()
	cur = c.token
	since := time.Since(c.lastRefresh)
	c.mu.RUnlock()
	if cur != "" && cur != staleToken {
		return nil
	}
	if since < minRefreshCooldown {
		wait := minRefreshCooldown - since
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
	_, err := c.handshakeLocked(ctx)
	return err
}

// RunRefresher keeps the mat_ session token fresh by refreshing at 2/3 of expires_in (~10m).
func (c *Client) RunRefresher(ctx context.Context) {
	for ctx.Err() == nil {
		c.mu.RLock()
		exp := c.expiresAt
		ttl := time.Duration(c.session.ExpiresIn) * time.Second
		c.mu.RUnlock()
		if ttl <= 0 {
			ttl = defaultSessionExpiry
		}
		wait := ttl * 2 / 3
		if !exp.IsZero() {
			until := time.Until(exp) - ttl/3
			if until < minRefreshCooldown {
				until = minRefreshCooldown
			}
			wait = until
		}
		if wait < minRefreshCooldown {
			wait = minRefreshCooldown
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		if _, err := c.Handshake(ctx); err != nil && ctx.Err() == nil {
			c.log.Warn("addon session refresh failed", "err", err)
		}
	}
}

// RequestOptions carries optional headers for a /api/v1 call.
type RequestOptions struct {
	Interaction    string // Mikan-Interaction: itx_...
	IdempotencyKey string // Idempotency-Key (auto-generated for mutating methods if AutoIdem is true)
	AutoIdem       bool   // generate an Idempotency-Key automatically if IdempotencyKey is empty
	Timeout        time.Duration
}

// DoJSON sends an authenticated JSON request to path (e.g. "/api/v1/service"),
// decodes a JSON response into out (if non-nil), and retries once on token_expired / epoch_stale.
func (c *Client) DoJSON(ctx context.Context, method, path string, body any, out any, opts RequestOptions) error {
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	idem := opts.IdempotencyKey
	if idem == "" && opts.AutoIdem && isMutating(method) {
		idem = c.NewIdempotencyKey("req")
	}

	for attempt := range 2 {
		tok := c.Token()
		if tok == "" {
			if _, err := c.Handshake(ctx); err != nil {
				return err
			}
			tok = c.Token()
		}
		reqCtx := ctx
		var cancel context.CancelFunc
		if opts.Timeout > 0 {
			reqCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		}
		var rd io.Reader
		if rawBody != nil {
			rd = bytes.NewReader(rawBody)
		}
		req, err := http.NewRequestWithContext(reqCtx, method, c.cfg.APIURL+path, rd)
		if err != nil {
			if cancel != nil {
				cancel()
			}
			return err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if rawBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if opts.Interaction != "" {
			req.Header.Set("Mikan-Interaction", opts.Interaction)
		}
		if idem != "" {
			req.Header.Set("Idempotency-Key", idem)
		}

		resp, err := c.hc.Do(req)
		if err != nil {
			if cancel != nil {
				cancel()
			}
			return err
		}
		respBytes, readErr := io.ReadAll(io.LimitReader(resp.Body, maxRespBody))
		_ = resp.Body.Close()
		if cancel != nil {
			cancel()
		}
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(bytes.TrimSpace(respBytes)) > 0 {
				if err := json.Unmarshal(respBytes, out); err != nil {
					return fmt.Errorf("mikan v3 %s %s decode: %w", method, path, err)
				}
			}
			// Preserve 202 confirmation_pending as a sentinel error so callers can inform the user.
			if resp.StatusCode == http.StatusAccepted {
				return &Problem{Status: http.StatusAccepted, Detail: "confirmation_pending", Title: "Accepted"}
			}
			return nil
		}
		prob := parseProblem(resp.StatusCode, respBytes)
		if attempt == 0 && (prob.Detail == "token_expired" || prob.Detail == "epoch_stale" || resp.StatusCode == http.StatusUnauthorized) {
			if rerr := c.RefreshIfNeeded(ctx, tok); rerr == nil {
				continue
			}
		}
		return prob
	}
	return errors.New("mikan v3 request failed after session refresh")
}

// RefreshChats fetches GET /api/v1/bot/chats when bot:chats is granted and caches the list.
func (c *Client) RefreshChats(ctx context.Context) ([]GrantedChat, error) {
	if !c.HasScope("bot:chats") {
		c.mu.Lock()
		c.chats = nil
		c.mu.Unlock()
		return nil, nil
	}
	var res struct {
		Items []GrantedChat `json:"items"`
	}
	if err := c.DoJSON(ctx, http.MethodGet, "/api/v1/bot/chats", nil, &res, RequestOptions{}); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.chats = res.Items
	c.mu.Unlock()
	return res.Items, nil
}

// SendAlert posts an admin alert via POST /api/v1/addon/alerts (requires alerts:send).
// Text must be plain text (no links or buttons).
func (c *Client) SendAlert(ctx context.Context, level, text, idemKey string) error {
	if level == "" {
		level = "info"
	}
	err := c.DoJSON(ctx, http.MethodPost, "/api/v1/addon/alerts",
		map[string]string{"level": level, "text": text},
		nil,
		RequestOptions{IdempotencyKey: idemKey, AutoIdem: true},
	)
	if IsHTTPStatus(err, http.StatusAccepted) {
		return nil
	}
	return err
}

// ReportStatus reports addon health to POST /api/v1/addon/status.
func (c *Client) ReportStatus(ctx context.Context, status, code string, msg map[string]string) error {
	return c.DoJSON(ctx, http.MethodPost, "/api/v1/addon/status",
		map[string]any{"status": status, "code": code, "message": msg},
		nil,
		RequestOptions{},
	)
}

// NewIdempotencyKey generates a unique Idempotency-Key with prefix.
func (c *Client) NewIdempotencyKey(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	seq := c.idemSeq.Add(1)
	return prefix + ":" + strconv.FormatUint(seq, 36) + ":" + hex.EncodeToString(b[:])
}

func isMutating(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	}
	return false
}

func parseProblem(status int, body []byte) *Problem {
	var p Problem
	if json.Unmarshal(body, &p) == nil && (p.Detail != "" || p.Title != "") {
		if p.Status == 0 {
			p.Status = status
		}
		return &p
	}
	return &Problem{
		Status: status,
		Title:  http.StatusText(status),
		Detail: strings.TrimSpace(string(body)),
	}
}
