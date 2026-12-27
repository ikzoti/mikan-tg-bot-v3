// Package v3 implements the Mikan Addon Protocol v3 runtime client:
// bootstrap handshake (mab_ -> mat_), automatic session refresh, RFC 9457 error
// decoding, Mikan-Interaction / Idempotency-Key headers, inbox long-polling
// (interactive, control, events), alerts, granted bot chats, and UI bundle upload.
package v3

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Ref is the canonical addon reference in Mikan v3.
const (
	DefaultRef = "ikzoti/mikan-tg-bot-v3"
	AddonAPI   = "3.0"
)

// Problem is an RFC 9457 error returned by Mikan /api/v1 endpoints.
// Callers should branch on Detail (the machine-readable error code).
type Problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
	Errors []struct {
		Location string `json:"location,omitempty"`
		Message  string `json:"message,omitempty"`
		Value    any    `json:"value,omitempty"`
	} `json:"errors,omitempty"`
}

func (p *Problem) Error() string {
	if p.Detail != "" && p.Hint != "" {
		return fmt.Sprintf("mikan v3 HTTP %d (%s): %s", p.Status, p.Detail, p.Hint)
	}
	if p.Detail != "" {
		return fmt.Sprintf("mikan v3 HTTP %d: %s", p.Status, p.Detail)
	}
	return fmt.Sprintf("mikan v3 HTTP %d: %s", p.Status, p.Title)
}

// RefusalReason returns the machine refusal reason (errors[0].value) for a
// 409 account_refused problem, or "" for any other problem.
func (p *Problem) RefusalReason() string {
	if p == nil || p.Detail != "account_refused" || len(p.Errors) == 0 {
		return ""
	}
	s, _ := p.Errors[0].Value.(string)
	return s
}

// RefusalReason extracts the account_refused reason from err, or "" if err is not one.
func RefusalReason(err error) string {
	var p *Problem
	if !errors.As(err, &p) {
		return ""
	}
	return p.RefusalReason()
}

// IsCode reports whether err is a *Problem with the given machine detail code
// or an account_refused problem whose errors[0].value matches code.
func IsCode(err error, code string) bool {
	var p *Problem
	if !errors.As(err, &p) {
		return false
	}
	if p.Detail == code {
		return true
	}
	return p.Detail == "account_refused" && p.RefusalReason() == code
}

// IsHTTPStatus reports whether err is a *Problem with the given HTTP status.
func IsHTTPStatus(err error, status int) bool {
	var p *Problem
	return errors.As(err, &p) && p.Status == status
}

// HandshakeRequest is sent to POST /api/v1/addon/session.
type HandshakeRequest struct {
	SDK      string   `json:"sdk"`
	AddonAPI []string `json:"addon_api"`
	Ref      string   `json:"ref"`
	Version  string   `json:"version"`
	UIBundle string   `json:"ui_bundle,omitempty"`
	Features []string `json:"features,omitempty"`
}

// ScopeGrant describes one approved permission scope in the installation grant.
type ScopeGrant struct {
	Scope   string         `json:"scope"`
	Objects string         `json:"objects,omitempty"`
	Fields  []string       `json:"fields,omitempty"`
	Limits  map[string]any `json:"limits,omitempty"`
}

// Grant describes the admin-approved permissions for this installation.
type Grant struct {
	Rev            int64        `json:"rev"`
	State          string       `json:"state"`
	Scopes         []ScopeGrant `json:"scopes"`
	DeniedOptional []string     `json:"denied_optional,omitempty"`
	Contacts       *struct {
		WindowDays int `json:"window_days"`
	} `json:"contacts,omitempty"`
	Inactive []struct {
		Point  string `json:"point"`
		Reason string `json:"reason"`
	} `json:"inactive,omitempty"`
}

// HasScope reports whether the grant includes scope.
func (g Grant) HasScope(scope string) bool {
	for _, s := range g.Scopes {
		if s.Scope == scope {
			return true
		}
	}
	return false
}

// Scope returns the ScopeGrant for scope if present.
func (g Grant) Scope(scope string) (ScopeGrant, bool) {
	for _, s := range g.Scopes {
		if s.Scope == scope {
			return s, true
		}
	}
	return ScopeGrant{}, false
}

// SessionResponse is returned by POST /api/v1/addon/session.
type SessionResponse struct {
	Token     string   `json:"token"`
	ExpiresIn int      `json:"expires_in"`
	AddonAPI  string   `json:"addon_api"`
	Features  []string `json:"features,omitempty"`
	Addon     struct {
		IID     string `json:"iid"`
		Ref     string `json:"ref"`
		Version string `json:"version"`
		Epoch   int64  `json:"epoch"`
	} `json:"addon"`
	Grant  Grant `json:"grant"`
	Limits struct {
		RPS       int `json:"rps"`
		Mutations int `json:"mutations"`
	} `json:"limits"`
	Inbox struct {
		Lanes     []string `json:"lanes"`
		MaxWaitMS int      `json:"max_wait_ms"`
	} `json:"inbox"`
	UIBundle struct {
		Have bool `json:"have"`
	} `json:"ui_bundle"`
}

// FlexID unmarshals JSON string or integer IDs seamlessly.
type FlexID string

func (f *FlexID) UnmarshalJSON(data []byte) error {
	s := strings.TrimSpace(string(data))
	if s == "" || s == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var str string
		if err := json.Unmarshal(data, &str); err != nil {
			return err
		}
		*f = FlexID(str)
		return nil
	}
	*f = FlexID(s)
	return nil
}

// Int64 parses the FlexID as a base-10 int64 if possible.
func (f FlexID) Int64() (int64, bool) {
	n, err := strconv.ParseInt(string(f), 10, 64)
	return n, err == nil
}

// InboxItem is a single work item returned by POST /api/v1/addon/inbox/poll.
type InboxItem struct {
	ID         FlexID          `json:"id"`
	Lease      string          `json:"lease"`
	Lane       string          `json:"lane"`
	Kind       string          `json:"kind"`
	DeadlineMS int             `json:"deadline_ms,omitempty"`
	Ctx        json.RawMessage `json:"ctx,omitempty"`
	Body       json.RawMessage `json:"body,omitempty"`
}

// Money is Mikan v3's exact monetary representation ({minor, currency, exp}).
type Money struct {
	Minor    int64  `json:"minor"`
	Currency string `json:"currency"`
	Exp      int    `json:"exp"`
}

// BotNotice is the payload of an events-lane item with kind "bot.notice" (scope bot:notices).
type BotNotice struct {
	Type          string                     `json:"type"`
	TgID          int64                      `json:"tg_id"`
	User          int64                      `json:"user,omitempty"`
	Interaction   string                     `json:"interaction,omitempty"`
	Account       string                     `json:"account,omitempty"`
	TariffID      int64                      `json:"tariff_id,omitempty"`
	ExpiresAt     *time.Time                 `json:"expires_at,omitempty"`
	State         *string                    `json:"state,omitempty"`
	Created       *bool                      `json:"created,omitempty"`
	Disabled      *bool                      `json:"disabled,omitempty"`
	Vars          map[string]json.RawMessage `json:"vars,omitempty"`
	PackageOffers bool                       `json:"package_offers,omitempty"`
	DeviceOffer   bool                       `json:"device_offer,omitempty"`
}

// StateString returns the dereferenced State or "" if nil.
func (n BotNotice) StateString() string {
	if n.State == nil {
		return ""
	}
	return *n.State
}

// VarString extracts a string, number, or boolean template variable from BotNotice.Vars.
func (n BotNotice) VarString(key string) string {
	raw, ok := n.Vars[key]
	if !ok || len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var num json.Number
	if json.Unmarshal(raw, &num) == nil {
		return num.String()
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return strconv.FormatBool(b)
	}
	return ""
}

// VarMoney extracts a Money variable (e.g. "amount", "balance") from BotNotice.Vars.
func (n BotNotice) VarMoney(key string) (Money, bool) {
	raw, ok := n.Vars[key]
	if !ok || len(raw) == 0 {
		return Money{}, false
	}
	var m Money
	if json.Unmarshal(raw, &m) == nil && m.Currency != "" {
		return m, true
	}
	return Money{}, false
}

// EventEnvelope is the v3 event envelope delivered in the inbox "events" lane (kind "event").
type EventEnvelope struct {
	ID      int64           `json:"id"`
	Type    string          `json:"type"`
	V       int             `json:"v"`
	At      time.Time       `json:"at"`
	Subject EventSubject    `json:"subject"`
	Data    json.RawMessage `json:"data"`
}

// EventSubject identifies the subscription/account of an EventEnvelope.
type EventSubject struct {
	User    int64  `json:"user,omitempty"`
	Account string `json:"account,omitempty"`
	TgID    int64  `json:"tg_id,omitempty"`
}

// GrantedChat is a chat/channel granted by the admin via bot:chats (GET /api/v1/bot/chats).
type GrantedChat struct {
	ID        int64     `json:"id"`
	Type      string    `json:"type"`
	Title     string    `json:"title"`
	ThreadID  int64     `json:"thread_id,omitempty"`
	GrantedAt time.Time `json:"granted_at,omitempty"`
}

// UIRPCCtx is the panel-populated context on an interactive "ui.rpc" item.
type UIRPCCtx struct {
	Page   string `json:"page"`
	Slot   string `json:"slot,omitempty"`
	Object string `json:"object,omitempty"`
	Caller struct {
		AdminRef string `json:"admin_ref"`
		Role     string `json:"role"`
		Lang     string `json:"lang"`
	} `json:"caller"`
}

// UIRPCBody is the payload of an interactive "ui.rpc" item.
// Supports both v3 bridge style ({method: "GET /status", params: ...})
// and structured style ({method: "GET", path: "/status", body: ...}).
type UIRPCBody struct {
	Method string          `json:"method"`
	Path   string          `json:"path,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// MigrateBody is the payload of a control-lane "lifecycle.migrate" item.
type MigrateBody struct {
	From string `json:"from"`
}

// CheckProblem describes one issue in a control-lane "configure" or "check" reply.
type CheckProblem struct {
	Field   string            `json:"field,omitempty"`
	Code    string            `json:"code"`
	Message map[string]string `json:"message"`
}
