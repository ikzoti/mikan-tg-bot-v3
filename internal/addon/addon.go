// Package addon implements the Mikan Addon Protocol v3 UI RPC dispatcher,
// embedded static UI bundle builder, and diagnostics views.
package addon

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"mikanbot/internal/guard"
	"mikanbot/internal/plus"
	"mikanbot/internal/v3"
)

//go:embed ui
var uiFiles embed.FS

const (
	maxRPCBody = 1 << 20 // 1 MiB for large configs and chat imports
	maxImport  = 10000
	bundleKind = "mikan-tg-bot-settings"
)

type Broadcaster interface {
	StartBroadcast(ctx context.Context, j plus.Broadcast) (*plus.Broadcast, error)
	CancelBroadcast(ctx context.Context) (*plus.Broadcast, error)
	AudienceCounts() (map[string]int, bool)
	AudienceEstimate(key string, tariffs []string) (int, error)
	TestMessage(ctx context.Context, chat int64, m plus.Message) error
	Holds(ctx context.Context) bool
}

type DocumentSender interface {
	SendBackup(ctx context.Context, chat int64, filename string, data []byte, caption string) error
}

type Deps struct {
	V3              *v3.Client
	EventDiag       *EventDiag
	Version         string
	Set             *plus.Store
	Log             *slog.Logger
	Refused         func() (string, time.Time)
	MediaError      func() (string, time.Time)
	ClearMediaError func()
	Texts           func() []plus.TextEntry
	Saved           func(ctx context.Context)
	Menu            *plus.Doc[plus.Menu]
	Auto            *plus.Doc[plus.Auto]
	Chats           *plus.Chats
	Users           *plus.Users
	Bot             Broadcaster
	Jobs            *plus.Broadcasts
	Vars            any
	Stats           *plus.Stats
	Referrals       *plus.Referrals
	UTM             *plus.UTM
	Surveys         *plus.Surveys
	ShareURLDenied  func() bool
	BotUsername     func(ctx context.Context) string
	BuiltinDefaults func(ctx context.Context) map[string]string
	PanelNotify     func(ctx context.Context) map[string]bool
	Brand           func(ctx context.Context) string
	GuardMetrics    func() guard.Metrics
}

// Dispatcher handles v3 inbox ui.rpc calls (and powers the local pagedemo tool).
type Dispatcher struct {
	d  Deps
	sc *statusCache
}

func NewDispatcher(d Deps) *Dispatcher {
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Dispatcher{d: d, sc: &statusCache{}}
}

// InvalidateCache clears cached panel metadata (call on grant.changed / configure).
func (dp *Dispatcher) InvalidateCache() {
	dp.sc.invalidate()
}

// HandleUIRPC adapts v3 inbox "ui.rpc" items into Dispatcher.Dispatch calls.
// Supports the real Mikan v3 bridge format ({method: "http", params: {method, path, body}})
// as well as legacy formats ({method: "GET /status", params: ...} and {method: "GET", path: "/status", body: ...}).
// Domain/validation 4xx/5xx responses are wrapped in {"__rpc_error": true, ...} with ok:true so
// user-facing Russian validation messages survive Mikan's strict answerError schema.
func (dp *Dispatcher) HandleUIRPC(ctx context.Context, _ v3.UIRPCCtx, body v3.UIRPCBody) (any, error) {
	method := strings.TrimSpace(body.Method)
	rpcPath := strings.TrimSpace(body.Path)
	payload := body.Body
	if method == "http" && len(body.Params) > 0 {
		var p struct {
			Method string          `json:"method"`
			Path   string          `json:"path"`
			Body   json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(body.Params, &p); err != nil {
			return map[string]any{
				"__rpc_error": true,
				"status":      http.StatusBadRequest,
				"code":        "bad_request",
				"message":     "некорректный RPC-запрос",
			}, nil
		}
		method = strings.TrimSpace(p.Method)
		rpcPath = strings.TrimSpace(p.Path)
		payload = p.Body
	} else {
		if rpcPath == "" {
			if m, p, ok := strings.Cut(method, " "); ok {
				method = strings.TrimSpace(m)
				rpcPath = strings.TrimSpace(p)
			}
		}
		if len(payload) == 0 {
			payload = body.Params
		}
	}
	if len(payload) > maxRPCBody {
		return map[string]any{
			"__rpc_error": true,
			"status":      http.StatusRequestEntityTooLarge,
			"code":        "too_large",
			"message":     "размер запроса превысил 1 МБ",
		}, nil
	}
	statusCode, res := dp.Dispatch(ctx, method, rpcPath, payload)
	if statusCode >= 400 {
		if ae, ok := res.(apiError); ok {
			return map[string]any{
				"__rpc_error": true,
				"status":      statusCode,
				"code":        ae.Code,
				"message":     ae.Message,
				"field":       ae.Field,
			}, nil
		}
		return map[string]any{
			"__rpc_error": true,
			"status":      statusCode,
			"code":        "error",
			"message":     http.StatusText(statusCode),
		}, nil
	}
	return res, nil
}

// DemoHandler serves the static UI and a local /rpc endpoint ONLY for tools/pagedemo and tests.
// Production containers do NOT listen on any HTTP port.
func DemoHandler(d Deps) http.Handler {
	dp := NewDispatcher(d)
	files, _ := fs.Sub(uiFiles, "ui")
	etags := map[string]string{}
	_ = fs.WalkDir(files, ".", func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			b, _ := fs.ReadFile(files, p)
			sum := sha256.Sum256(b)
			etags[p] = `"` + hex.EncodeToString(sum[:8]) + `"`
		}
		return nil
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ui/{file...}", func(w http.ResponseWriter, r *http.Request) {
		file := r.PathValue("file")
		if file == "" {
			file = "index.html"
		}
		file = strings.TrimPrefix(path.Clean("/"+file), "/")
		b, err := fs.ReadFile(files, file)
		if err != nil {
			writeJSON(w, http.StatusNotFound, apiError{Code: "not_found"})
			return
		}
		tag := etags[file]
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Strict Mikan v3 CSP: font-src 'self' (no data:).
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' https: data:; font-src 'self'; connect-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'")
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		var ct string
		switch strings.ToLower(path.Ext(file)) {
		case ".woff2":
			ct = "font/woff2"
		case ".svg":
			ct = "image/svg+xml"
		default:
			ct = mime.TypeByExtension(path.Ext(file))
		}
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		_, _ = w.Write(b)
	})
	mux.HandleFunc("POST /rpc", func(w http.ResponseWriter, r *http.Request) {
		var c struct {
			Method string          `json:"method"`
			Path   string          `json:"path"`
			Body   json.RawMessage `json:"body"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRPCBody)).Decode(&c); err != nil {
			writeJSON(w, http.StatusBadRequest, apiError{Code: "bad_request", Message: "ожидался корректный JSON (до 1 МБ)"})
			return
		}
		code, res := dp.Dispatch(r.Context(), c.Method, c.Path, c.Body)
		writeJSON(w, code, res)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "..") || strings.Contains(r.URL.RawPath, "..") {
			writeJSON(w, http.StatusNotFound, apiError{Code: "not_found"})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type refusedView struct {
	Text string `json:"text"`
	At   int64  `json:"at"`
}

type chatsView struct {
	Loaded  bool `json:"loaded"`
	Total   int  `json:"total"`
	Blocked int  `json:"blocked"`
}

type v3RuntimeView struct {
	Protocol            int              `json:"protocol"`
	AddonAPI            string           `json:"addon_api"`
	IID                 string           `json:"iid,omitempty"`
	Scopes              []string         `json:"scopes"`
	DeniedOptional      []string         `json:"denied_optional"`
	GrantedChats        []v3.GrantedChat `json:"granted_chats"`
	AlertsReady         bool             `json:"alerts_ready"`
	UsersAllReady       bool             `json:"users_all_ready"`
	UsersGrantReady     bool             `json:"users_grant_ready"`
	BalanceCreditReady  bool             `json:"balance_credit_ready"`
	EventsReady         bool             `json:"events_ready"`
	ButtonLookSupported bool             `json:"button_look_supported"`
}

type statusView struct {
	V3               v3RuntimeView         `json:"v3"`
	SubscribersReady bool                  `json:"subscribers_ready"`
	HookTypes        []string              `json:"hook_types"`
	Version          string                `json:"version"`
	Brand            string                `json:"brand,omitempty"`
	BotUsername      string                `json:"bot_username,omitempty"`
	Loaded           bool                  `json:"loaded"`
	Settings         *plus.Settings        `json:"settings"`
	Defaults         plus.Settings         `json:"defaults"`
	StarterMenu      plus.Menu             `json:"starter_menu"`
	Buttons          []plus.Button         `json:"buttons"`
	Styles           []string              `json:"styles"`
	Refused          *refusedView          `json:"refused,omitempty"`
	MediaError       *refusedView          `json:"media_error,omitempty"`
	Texts            []plus.TextEntry      `json:"texts"`
	Menu             *plus.Menu            `json:"menu"`
	Auto             *plus.Auto            `json:"auto"`
	Doings           []plus.Doing          `json:"doings"`
	Triggers         []plus.Trigger        `json:"triggers"`
	Audiences        []plus.Audience       `json:"audiences"`
	Vars             any                   `json:"vars"`
	Chats            chatsView             `json:"chats"`
	Holder           bool                  `json:"holder"`
	Builtins         []plus.BuiltinMsg     `json:"builtins"`
	BuiltinDefaults  map[string]string     `json:"builtin_defaults"`
	PanelNotify      map[string]bool       `json:"panel_notify"`
	Stats            map[string]plus.Count `json:"stats"`
	ReferralSummary  plus.RefSummary       `json:"referral_summary"`
	SurveySummary    plus.SurveySummary    `json:"survey_summary"`
	ShareURLDenied   bool                  `json:"share_url_denied,omitempty"`
	UTMCampaigns     []plus.UTMCampaign    `json:"utm_campaigns"`
	UTMSummary       plus.UTMSummary       `json:"utm_summary"`
	Tariffs          []string              `json:"tariffs"`
	GuardMetrics     guard.Metrics         `json:"guard_metrics"`
}

type diagnosticsResponse struct {
	V3       v3RuntimeView `json:"v3"`
	Holder   bool          `json:"holder"`
	Chats    chatsView     `json:"chats"`
	Guard    guard.Metrics `json:"guard"`
	Refused  *refusedView  `json:"refused,omitempty"`
	MediaErr *refusedView  `json:"media_error,omitempty"`
	Events   EventDiagView `json:"events"`
}

type statusCache struct {
	mu              sync.Mutex
	at              time.Time
	brand           string
	botUsername     string
	builtinDefaults map[string]string
	panelNotify     map[string]bool
	tariffs         []string
}

const statusCacheTTL = 20 * time.Second

func (sc *statusCache) invalidate() {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	sc.at = time.Time{}
	sc.mu.Unlock()
}

func v3RuntimeInfo(c *v3.Client) v3RuntimeView {
	v := v3RuntimeView{
		Protocol:            3,
		AddonAPI:            v3.AddonAPI,
		Scopes:              []string{},
		DeniedOptional:      []string{},
		GrantedChats:        []v3.GrantedChat{},
		ButtonLookSupported: true,
	}
	if c == nil {
		return v
	}
	sess := c.Session()
	if sess.AddonAPI != "" {
		v.AddonAPI = sess.AddonAPI
	}
	v.IID = sess.Addon.IID
	for _, sg := range sess.Grant.Scopes {
		v.Scopes = append(v.Scopes, sg.Scope)
		if sg.Scope == "alerts:send" {
			v.AlertsReady = true
		}
		if sg.Scope == "users:read" && sg.Objects == "all" {
			v.UsersAllReady = true
		}
		if sg.Scope == "users:grant" {
			v.UsersGrantReady = true
		}
		if sg.Scope == "balance:credit" {
			v.BalanceCreditReady = true
		}
		if strings.HasPrefix(sg.Scope, "events.") {
			v.EventsReady = true
		}
	}
	slices.Sort(v.Scopes)
	if len(sess.Grant.DeniedOptional) > 0 {
		v.DeniedOptional = slices.Clone(sess.Grant.DeniedOptional)
	}
	if chats := c.GrantedChats(); len(chats) > 0 {
		v.GrantedChats = chats
	}
	return v
}

func storesLoaded(d Deps) bool {
	if d.Set != nil && !d.Set.Loaded() {
		return false
	}
	if d.Menu != nil && !d.Menu.Loaded() {
		return false
	}
	if d.Auto != nil && !d.Auto.Loaded() {
		return false
	}
	return true
}

func status(ctx context.Context, d Deps, sc *statusCache) statusView {
	v := statusView{
		V3:          v3RuntimeInfo(d.V3),
		Version:     d.Version,
		Loaded:      storesLoaded(d),
		Settings:    d.Set.Get(),
		Defaults:    plus.Default(),
		StarterMenu: plus.StarterMenu(),
		Buttons:     append([]plus.Button(nil), plus.Buttons...),
		Styles:      plus.Styles,
		HookTypes:   plus.HookTypes,
		Texts:       []plus.TextEntry{},
		Doings:      plus.Doings,
		Triggers:    plus.Triggers,
		Audiences:   plus.Audiences,
		Vars:        d.Vars,
		Builtins:     plus.Builtins,
		Stats:        d.Stats.All(),
		UTMCampaigns: []plus.UTMCampaign{},
		Tariffs:      []string{},
		Holder:       true,
	}
	if d.Texts != nil {
		v.Texts = d.Texts()
	}
	if d.Refused != nil {
		if text, at := d.Refused(); text != "" {
			v.Refused = &refusedView{Text: text, At: at.Unix()}
		}
	}
	if d.MediaError != nil {
		if text, at := d.MediaError(); text != "" {
			v.MediaError = &refusedView{Text: text, At: at.Unix()}
		}
	}
	if d.Users != nil {
		if _, at, err := d.Users.Snapshot(); err == nil {
			v.SubscribersReady = !at.IsZero()
		}
	}
	if d.Referrals != nil {
		v.ReferralSummary = d.Referrals.Summary()
	}
	if d.Surveys != nil {
		v.SurveySummary = d.Surveys.Summary(d.Set.Get().Survey)
	}
	if d.ShareURLDenied != nil {
		v.ShareURLDenied = d.ShareURLDenied()
	}
	if d.UTM != nil {
		if list := d.UTM.List(); list != nil {
			v.UTMCampaigns = list
		}
		v.UTMSummary = d.UTM.Summary()
	}
	cacheHit := false
	if sc != nil {
		sc.mu.Lock()
		if !sc.at.IsZero() && time.Since(sc.at) < statusCacheTTL {
			v.Brand = sc.brand
			v.BotUsername = sc.botUsername
			v.BuiltinDefaults = sc.builtinDefaults
			v.PanelNotify = sc.panelNotify
			if len(sc.tariffs) > 0 {
				v.Tariffs = slices.Clone(sc.tariffs)
			}
			cacheHit = true
		}
		sc.mu.Unlock()
	}
	if !cacheHit {
		allOK := true
		if d.Brand != nil {
			bctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			v.Brand = strings.TrimSpace(d.Brand(bctx))
			if bctx.Err() != nil {
				allOK = false
			}
			cancel()
		}
		if d.BotUsername != nil {
			uctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			v.BotUsername = strings.TrimPrefix(strings.TrimSpace(d.BotUsername(uctx)), "@")
			if uctx.Err() != nil {
				allOK = false
			}
			cancel()
		}
		if v.BotUsername == "" && d.Set != nil {
			v.BotUsername = strings.TrimPrefix(strings.TrimSpace(d.Set.Get().Referral.BotUsername), "@")
		}
		if d.BuiltinDefaults != nil {
			bctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			v.BuiltinDefaults = d.BuiltinDefaults(bctx)
			if d.PanelNotify != nil {
				v.PanelNotify = d.PanelNotify(bctx)
			}
			if bctx.Err() != nil {
				allOK = false
			}
			cancel()
		} else if d.PanelNotify != nil {
			bctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			v.PanelNotify = d.PanelNotify(bctx)
			if bctx.Err() != nil {
				allOK = false
			}
			cancel()
		}
		var tariffs []string
		if d.Users != nil {
			tctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if names, err := d.Users.TariffNames(tctx); err == nil {
				clean := make([]string, 0, len(names))
				for _, n := range names {
					if n = strings.TrimSpace(n); n != "" {
						clean = append(clean, n)
					}
				}
				slices.Sort(clean)
				tariffs = slices.Compact(clean)
				v.Tariffs = slices.Clone(tariffs)
			} else {
				allOK = false
			}
			cancel()
		}
		if len(v.Tariffs) == 0 && d.Users != nil {
			if byTg, _, err := d.Users.Snapshot(); err == nil {
				seen := map[string]bool{}
				for _, subs := range byTg {
					for _, s := range subs {
						if s.TariffName != "" && !seen[s.TariffName] {
							seen[s.TariffName] = true
							v.Tariffs = append(v.Tariffs, s.TariffName)
						}
					}
				}
				slices.Sort(v.Tariffs)
			}
		}
		if sc != nil && allOK {
			sc.mu.Lock()
			sc.at = time.Now()
			sc.brand = v.Brand
			sc.botUsername = v.BotUsername
			sc.builtinDefaults = v.BuiltinDefaults
			sc.panelNotify = v.PanelNotify
			sc.tariffs = tariffs
			sc.mu.Unlock()
		}
	}
	if v.BotUsername == "" && d.Set != nil {
		v.BotUsername = strings.TrimPrefix(strings.TrimSpace(d.Set.Get().Referral.BotUsername), "@")
	}
	if d.Bot != nil {
		hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		v.Holder = d.Bot.Holds(hctx)
		cancel()
	}
	if d.Menu != nil {
		v.Menu = d.Menu.Get()
	}
	if d.Auto != nil {
		v.Auto = d.Auto.Get()
	}
	if d.Chats != nil {
		v.Chats.Loaded = d.Chats.Loaded()
		v.Chats.Total, v.Chats.Blocked = d.Chats.Counts()
	}
	if d.GuardMetrics != nil {
		v.GuardMetrics = d.GuardMetrics()
	}
	return v
}

func diagnostics(ctx context.Context, d Deps) diagnosticsResponse {
	res := diagnosticsResponse{
		V3:     v3RuntimeInfo(d.V3),
		Holder: true,
		Events: d.EventDiag.Snapshot(),
	}
	if d.Bot != nil {
		hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		res.Holder = d.Bot.Holds(hctx)
		cancel()
	}
	if d.Chats != nil {
		res.Chats.Loaded = d.Chats.Loaded()
		res.Chats.Total, res.Chats.Blocked = d.Chats.Counts()
	}
	if d.GuardMetrics != nil {
		res.Guard = d.GuardMetrics()
	}
	if d.Refused != nil {
		if text, at := d.Refused(); text != "" {
			res.Refused = &refusedView{Text: text, At: at.Unix()}
		}
	}
	if d.MediaError != nil {
		if text, at := d.MediaError(); text != "" {
			res.MediaErr = &refusedView{Text: text, At: at.Unix()}
		}
	}
	return res
}

type broadcastView struct {
	Job     *plus.Broadcast  `json:"job"`
	History []plus.Broadcast `json:"history"`
	Counts  map[string]int   `json:"counts"`
	UsersOK bool             `json:"users_ok"`
}

func broadcastStatus(ctx context.Context, d Deps) (broadcastView, error) {
	v := broadcastView{History: []plus.Broadcast{}, Counts: map[string]int{}}
	if d.Jobs == nil || d.Bot == nil {
		return v, nil
	}
	j, err := d.Jobs.Job(ctx)
	if err != nil {
		return v, err
	}
	v.Job = j
	if h, err := d.Jobs.History(ctx); err == nil {
		v.History = h
	}
	v.Counts, v.UsersOK = d.Bot.AudienceCounts()
	return v, nil
}

// Dispatch executes one UI RPC route and returns (httpStatus, jsonPayload).
func (dp *Dispatcher) Dispatch(ctx context.Context, method, rpcPath string, body json.RawMessage) (int, any) {
	d := dp.d
	sc := dp.sc

	switch method + " " + rpcPath {
	case "GET /status":
		return http.StatusOK, status(ctx, d, sc)

	case "GET /diagnostics":
		return http.StatusOK, diagnostics(ctx, d)

	case "PUT /settings":
		if d.Set != nil && !d.Set.Loaded() {
			if err := d.Set.Load(ctx); err != nil || !d.Set.Loaded() {
				return http.StatusServiceUnavailable, apiError{Code: "loading", Message: "настройки ещё загружаются из панели"}
			}
		}
		var next plus.Settings
		if err := unmarshalBody(body, &next); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		if _, err := d.Set.Save(ctx, next); err != nil {
			return saveError(d, "settings", err)
		}
		sc.invalidate()
		d.Log.Info("settings saved")
		if d.Saved != nil {
			go func() {
				sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				d.Saved(sctx)
			}()
		}
		return http.StatusOK, status(ctx, d, sc)

	case "PUT /menu":
		if d.Menu == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "конструктор меню недоступен"}
		}
		if !d.Menu.Loaded() {
			if err := d.Menu.Load(ctx); err != nil || !d.Menu.Loaded() {
				return http.StatusServiceUnavailable, apiError{Code: "loading", Message: "меню ещё загружается из панели"}
			}
		}
		var next plus.Menu
		if err := unmarshalBody(body, &next); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		if _, err := d.Menu.Save(ctx, next, func(m *plus.Menu, t int64) { m.Saved = t }); err != nil {
			return saveError(d, "menu", err)
		}
		if d.ClearMediaError != nil {
			d.ClearMediaError()
		}
		d.Log.Info("menu saved")
		return http.StatusOK, status(ctx, d, sc)

	case "PUT /auto":
		if d.Auto == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "автоматизации недоступны"}
		}
		if !d.Auto.Loaded() {
			if err := d.Auto.Load(ctx); err != nil || !d.Auto.Loaded() {
				return http.StatusServiceUnavailable, apiError{Code: "loading", Message: "автоматизации ещё загружаются из панели"}
			}
		}
		var next plus.Auto
		if err := unmarshalBody(body, &next); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		if _, err := d.Auto.Save(ctx, next, func(a *plus.Auto, t int64) { a.Saved = t }); err != nil {
			return saveError(d, "auto", err)
		}
		d.Log.Info("automations saved")
		return http.StatusOK, status(ctx, d, sc)

	case "GET /broadcast":
		v, err := broadcastStatus(ctx, d)
		if err != nil {
			return http.StatusBadGateway, apiError{Code: "panel", Message: "панель не ответила: " + err.Error()}
		}
		return http.StatusOK, v

	case "POST /broadcast/estimate":
		if d.Bot == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "рассылки недоступны"}
		}
		var in struct {
			Audience string   `json:"audience"`
			Tariffs  []string `json:"tariffs"`
		}
		if err := unmarshalBody(body, &in); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		n, err := d.Bot.AudienceEstimate(in.Audience, in.Tariffs)
		if err != nil {
			return broadcastError(d, err)
		}
		return http.StatusOK, map[string]int{"count": n}

	case "POST /broadcast":
		if d.Bot == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "рассылки недоступны"}
		}
		var j plus.Broadcast
		if err := unmarshalBody(body, &j); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		if _, err := d.Bot.StartBroadcast(ctx, j); err != nil {
			return broadcastError(d, err)
		}
		v, _ := broadcastStatus(ctx, d)
		return http.StatusOK, v

	case "POST /broadcast/cancel":
		if d.Bot == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "рассылки недоступны"}
		}
		if _, err := d.Bot.CancelBroadcast(ctx); err != nil {
			return broadcastError(d, err)
		}
		v, _ := broadcastStatus(ctx, d)
		return http.StatusOK, v

	case "POST /chats/import":
		if d.Chats == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "хранилище чатов недоступно"}
		}
		var in struct {
			IDs []int64 `json:"ids"`
		}
		if err := unmarshalBody(body, &in); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		if len(in.IDs) > maxImport {
			return http.StatusUnprocessableEntity, apiError{Code: "invalid", Message: "за один раз — не больше 10 000 ID"}
		}
		if !d.Chats.Loaded() {
			return http.StatusServiceUnavailable, apiError{Code: "loading", Message: "список чатов ещё загружается"}
		}
		added := d.Chats.Seed(in.IDs)
		go func() {
			fctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			d.Chats.Flush(fctx)
		}()
		total, blocked := d.Chats.Counts()
		d.Log.Info("chats imported", "sent", len(in.IDs), "added", added, "total", total)
		return http.StatusOK, map[string]int{"added": added, "total": total, "blocked": blocked}

	case "GET /export":
		if !storesLoaded(d) {
			return http.StatusServiceUnavailable, apiError{Code: "loading", Message: "настройки ещё загружаются из панели"}
		}
		return http.StatusOK, exportOf(d)

	case "POST /export/telegram":
		if !storesLoaded(d) {
			return http.StatusServiceUnavailable, apiError{Code: "loading", Message: "настройки ещё загружаются из панели"}
		}
		sender, ok := d.Bot.(DocumentSender)
		if !ok || sender == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "отправка файла в Telegram недоступна"}
		}
		var in struct {
			Chat int64 `json:"chat"`
		}
		if len(body) > 0 {
			if err := unmarshalBody(body, &in); err != nil {
				return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
			}
		}
		chat := in.Chat
		if chat <= 0 && d.Set != nil {
			chat = d.Set.Get().TestChat
		}
		if chat <= 0 {
			return http.StatusUnprocessableEntity, apiError{Code: "invalid", Message: "Укажите свой Telegram ID в блоке «Тестовые сообщения» (вкладка «Подключение»)" }
		}
		raw, err := json.MarshalIndent(exportOf(d), "", "  ")
		if err != nil {
			return http.StatusInternalServerError, apiError{Code: "internal", Message: "не удалось собрать JSON"}
		}
		filename := "mikan-tg-bot-settings-" + time.Now().UTC().Format("2006-01-02") + ".json"
		caption := "Бэкап настроек mikan-tg-bot"
		if d.Version != "" {
			caption += " (" + d.Version + ")"
		}
		if err := sender.SendBackup(ctx, chat, filename, raw, caption); err != nil {
			return broadcastError(d, err)
		}
		d.Log.Info("settings backup sent to telegram", "chat", chat, "bytes", len(raw))
		return http.StatusOK, map[string]any{"ok": true, "filename": filename}

	case "POST /import":
		var in bundle
		if err := unmarshalBody(body, &in); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		if err := importBundle(ctx, d, in); err != nil {
			return saveError(d, "import", err)
		}
		sc.invalidate()
		if d.ClearMediaError != nil {
			d.ClearMediaError()
		}
		d.Log.Info("settings bundle imported")
		if in.Settings != nil && d.Saved != nil {
			go func() {
				sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				d.Saved(sctx)
			}()
		}
		return http.StatusOK, status(ctx, d, sc)

	case "POST /test":
		if d.Bot == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "бот недоступен"}
		}
		var in struct {
			Chat    int64        `json:"chat"`
			Message plus.Message `json:"message"`
		}
		if err := unmarshalBody(body, &in); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		in.Message.Normalize()
		if err := in.Message.Valid("message", "сообщение"); err != nil {
			return saveError(d, "test", err)
		}
		if in.Chat <= 0 {
			return http.StatusUnprocessableEntity, apiError{Code: "invalid", Field: "test_chat", Message: "укажите свой Telegram ID"}
		}
		tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := d.Bot.TestMessage(tctx, in.Chat, in.Message); err != nil {
			if err.Error() == "not_holder" {
				return http.StatusConflict, apiError{Code: "not_holder", Message: notHolderText}
			}
			return http.StatusBadGateway, apiError{Code: "telegram", Message: telegramText(err)}
		}
		return http.StatusOK, map[string]bool{"ok": true}

	case "POST /utm":
		if d.UTM == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "рекламные метки недоступны"}
		}
		var in struct {
			Code      string `json:"code"`
			Name      string `json:"name"`
			Note      string `json:"note"`
			BudgetRub int64  `json:"budget_rub"`
		}
		if err := unmarshalBody(body, &in); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		if _, err := d.UTM.Upsert(ctx, plus.UTMCampaign{
			Code:      plus.NormalizeUTMCode(in.Code),
			Name:      in.Name,
			Note:      in.Note,
			BudgetRub: in.BudgetRub,
		}); err != nil {
			return utmError(d, "upsert", err)
		}
		return http.StatusOK, map[string]any{
			"utm_campaigns": d.UTM.List(),
			"utm_summary":   d.UTM.Summary(),
		}

	case "DELETE /utm":
		if d.UTM == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "рекламные метки недоступны"}
		}
		var in struct {
			Code string `json:"code"`
		}
		if err := unmarshalBody(body, &in); err != nil {
			return http.StatusBadRequest, apiError{Code: "bad_request", Message: err.Error()}
		}
		if err := d.UTM.Delete(ctx, plus.NormalizeUTMCode(in.Code)); err != nil {
			return utmError(d, "delete", err)
		}
		return http.StatusOK, map[string]any{
			"utm_campaigns": d.UTM.List(),
			"utm_summary":   d.UTM.Summary(),
		}

	case "POST /survey/reset":
		if d.Surveys == nil {
			return http.StatusServiceUnavailable, apiError{Code: "unavailable", Message: "опрос недоступен"}
		}
		if !d.Surveys.Loaded() {
			if err := d.Surveys.Load(ctx); err != nil || !d.Surveys.Loaded() {
				return http.StatusServiceUnavailable, apiError{Code: "loading", Message: "статистика опроса ещё загружается из панели"}
			}
		}
		if err := d.Surveys.Reset(ctx); err != nil {
			return saveError(d, "survey_reset", err)
		}
		return http.StatusOK, map[string]any{
			"survey_summary": d.Surveys.Summary(d.Set.Get().Survey),
		}

	default:
		return http.StatusNotFound, apiError{Code: "not_found", Message: method + " " + rpcPath}
	}
}

type bundle struct {
	Kind     string         `json:"kind"`
	Settings *plus.Settings `json:"settings"`
	Menu     *plus.Menu     `json:"menu"`
	Auto     *plus.Auto     `json:"auto"`
}

func exportOf(d Deps) bundle {
	b := bundle{Kind: bundleKind, Settings: d.Set.Get()}
	if d.Menu != nil {
		b.Menu = d.Menu.Get()
	}
	if d.Auto != nil {
		b.Auto = d.Auto.Get()
	}
	return b
}

func importBundle(ctx context.Context, d Deps, in bundle) error {
	if in.Kind != bundleKind {
		return &plus.FieldError{Field: "import", Message: "неподдерживаемый формат: нужен файл из «Выгрузить настройки» этого бота"}
	}
	if in.Settings != nil {
		if err := d.Set.Validate(*in.Settings); err != nil {
			return err
		}
	}
	if in.Menu != nil && d.Menu != nil {
		if err := d.Menu.Validate(*in.Menu); err != nil {
			return err
		}
	}
	if in.Auto != nil && d.Auto != nil {
		a := *in.Auto
		for i := range a.Rules {
			a.Rules[i].Created = 0
		}
		if err := d.Auto.Validate(a); err != nil {
			return err
		}
	}
	if in.Settings != nil {
		if _, err := d.Set.Save(ctx, *in.Settings); err != nil {
			return err
		}
	}
	if in.Menu != nil && d.Menu != nil {
		if _, err := d.Menu.Save(ctx, *in.Menu, func(m *plus.Menu, t int64) { m.Saved = t }); err != nil {
			return err
		}
	}
	if in.Auto != nil && d.Auto != nil {
		a := *in.Auto
		for i := range a.Rules {
			a.Rules[i].Created = 0
		}
		if _, err := d.Auto.Save(ctx, a, func(x *plus.Auto, t int64) { x.Saved = t }); err != nil {
			return err
		}
	}
	return nil
}

func unmarshalBody(body json.RawMessage, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		return errors.New("ошибка чтения JSON: " + err.Error())
	}
	return nil
}

func saveError(d Deps, what string, err error) (int, apiError) {
	var fe *plus.FieldError
	if errors.As(err, &fe) {
		return http.StatusUnprocessableEntity, apiError{Code: "invalid", Message: fe.Message, Field: fe.Field}
	}
	d.Log.Warn("save failed", "what", what, "err", err)
	return http.StatusInternalServerError, apiError{Code: "save_failed", Message: "не удалось сохранить данные в панель"}
}

func utmError(d Deps, what string, err error) (int, apiError) {
	var fe *plus.FieldError
	if errors.As(err, &fe) {
		return http.StatusBadRequest, apiError{Code: "invalid", Message: fe.Message, Field: fe.Field}
	}
	d.Log.Warn("utm failed", "what", what, "err", err)
	return http.StatusInternalServerError, apiError{Code: "save_failed", Message: "не удалось сохранить данные в панель"}
}

func broadcastError(d Deps, err error) (int, apiError) {
	var fe *plus.FieldError
	switch {
	case errors.As(err, &fe):
		return http.StatusUnprocessableEntity, apiError{Code: "invalid", Message: fe.Message, Field: fe.Field}
	case err.Error() == "broadcast_busy":
		return http.StatusConflict, apiError{Code: "busy", Message: "уже идёт рассылка: дождитесь завершения или остановите её"}
	case err.Error() == "broadcast_users":
		return http.StatusUnprocessableEntity, apiError{Code: "users", Message: "для фильтра по подпискам и тарифам требуется право users:read (все подписки) и завершённая загрузка списка"}
	case err.Error() == "not_holder":
		return http.StatusConflict, apiError{Code: "not_holder", Message: notHolderText}
	case err.Error() == "broadcast_empty":
		return http.StatusUnprocessableEntity, apiError{Code: "empty", Message: "в выбранном сегменте нет получателей"}
	default:
		d.Log.Warn("broadcast failed", "err", err)
		return http.StatusInternalServerError, apiError{Code: "failed", Message: "не получилось: " + err.Error()}
	}
}

const notHolderText = "бот сейчас у другого аддона: в «Аддоны» передайте бота этой установке, чтобы он мог писать в Telegram"

func telegramText(err error) string {
	s := err.Error()
	switch {
	case strings.Contains(s, "403"):
		return "Telegram не доставил: этот аккаунт не запускал бота или заблокировал его"
	case strings.Contains(s, "chat not found"):
		return "Telegram не знает такой чат: проверьте ID и что вы запускали бота"
	case strings.Contains(s, "wrong file") || strings.Contains(s, "failed to get HTTP URL content") || strings.Contains(s, "wrong type of the web page"):
		return "Telegram не смог загрузить вложение по этому адресу"
	}
	return "Telegram ответил: " + s
}
