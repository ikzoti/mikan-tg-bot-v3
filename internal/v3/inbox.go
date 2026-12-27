package v3

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

const maxEventItemRetries = 5

// InboxHandlers wires callbacks for the three v3 inbox lanes:
// interactive (ui.rpc), control (configure, check, lifecycle.migrate, grant.changed, stop),
// and events (bot.notice, event, gap).
type InboxHandlers struct {
	OnUIRPC     func(ctx context.Context, rctx UIRPCCtx, body UIRPCBody) (any, error)
	OnConfigure func(ctx context.Context, raw json.RawMessage) (bool, []CheckProblem)
	OnCheck     func(ctx context.Context) (string, []CheckProblem)
	OnMigrate   func(ctx context.Context, from string) error
	OnGrant     func(ctx context.Context)
	OnStop      func()
	OnNotice    func(ctx context.Context, id int64, n BotNotice) error
	OnEvent     func(ctx context.Context, e EventEnvelope) error
	OnGap       func(ctx context.Context, after, resume int64)
}

// InboxRunner runs the v3 inbox polling loops (2 concurrent interactive pollers,
// 1 control poller, and 1 events poller).
type InboxRunner struct {
	c   *Client
	h   InboxHandlers
	log *slog.Logger

	evLastFailID int64
	evFailCount  int
}

// NewInboxRunner creates an InboxRunner attached to client c.
func NewInboxRunner(c *Client, h InboxHandlers, log *slog.Logger) *InboxRunner {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &InboxRunner{c: c, h: h, log: log}
}

// Run starts all lane pollers and blocks until ctx is canceled.
func (r *InboxRunner) Run(ctx context.Context) {
	var wg sync.WaitGroup
	// Spec: keep at least 2 concurrent pollers on the interactive lane so UI RPCs never hit 503.
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.pollLoop(ctx, []string{"interactive"}, 8)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.pollLoop(ctx, []string{"control"}, 1)
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		r.pollLoop(ctx, []string{"events"}, 100)
	}()
	wg.Wait()
}

func (r *InboxRunner) pollLoop(ctx context.Context, lanes []string, maxItems int) {
	backoff := time.Second
	for ctx.Err() == nil {
		waitMS := r.c.Session().Inbox.MaxWaitMS
		if waitMS <= 0 || waitMS > 25000 {
			waitMS = 25000
		}
		var res struct {
			Items []InboxItem `json:"items"`
		}
		err := r.c.DoJSON(ctx, http.MethodPost, "/api/v1/addon/inbox/poll",
			map[string]any{"lanes": lanes, "max": maxItems, "wait_ms": waitMS},
			&res,
			RequestOptions{Timeout: time.Duration(waitMS)*time.Millisecond + 15*time.Second},
		)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			r.log.Warn("inbox poll failed", "lanes", lanes, "err", err)
			sleep(ctx, backoff)
			backoff = min(2*backoff, 30*time.Second)
			continue
		}
		if len(res.Items) == 0 {
			backoff = time.Second
			continue
		}
		if len(lanes) == 1 && lanes[0] == "events" {
			if failed := r.handleEventsBatch(ctx, res.Items); failed {
				if ctx.Err() != nil {
					return
				}
				sleep(ctx, backoff)
				backoff = min(2*backoff, 30*time.Second)
			} else {
				backoff = time.Second
			}
			continue
		}
		backoff = time.Second
		for _, item := range res.Items {
			r.handleItem(ctx, item)
		}
	}
}

func (r *InboxRunner) handleItem(ctx context.Context, item InboxItem) {
	itemCtx := ctx
	var cancel context.CancelFunc
	if item.DeadlineMS > 0 {
		itemCtx, cancel = context.WithTimeout(ctx, time.Duration(item.DeadlineMS)*time.Millisecond)
		defer cancel()
	}
	switch item.Kind {
	case "ui.rpc":
		var rc UIRPCCtx
		_ = json.Unmarshal(item.Ctx, &rc)
		var body UIRPCBody
		if err := json.Unmarshal(item.Body, &body); err != nil {
			r.replyError(ctx, item.Lease, "bad_request", err.Error(), false)
			return
		}
		if r.h.OnUIRPC == nil {
			r.replyError(ctx, item.Lease, "unavailable", "ui rpc handler not configured", false)
			return
		}
		res, err := r.h.OnUIRPC(itemCtx, rc, body)
		if err != nil {
			r.replyError(ctx, item.Lease, errorCodeOf(err), err.Error(), false)
			return
		}
		r.replyOK(ctx, item.Lease, res)

	case "configure":
		if r.h.OnConfigure == nil {
			r.replyOK(ctx, item.Lease, map[string]any{"ok": true})
			return
		}
		ok, problems := r.h.OnConfigure(itemCtx, item.Body)
		if ok {
			r.replyOK(ctx, item.Lease, map[string]any{"ok": true})
		} else {
			r.replyOK(ctx, item.Lease, map[string]any{"ok": false, "problems": problems})
		}

	case "check":
		if r.h.OnCheck == nil {
			r.replyOK(ctx, item.Lease, map[string]any{"status": "ok"})
			return
		}
		status, problems := r.h.OnCheck(itemCtx)
		r.replyOK(ctx, item.Lease, map[string]any{"status": status, "problems": problems})

	case "lifecycle.migrate":
		var mb MigrateBody
		_ = json.Unmarshal(item.Body, &mb)
		if r.h.OnMigrate != nil {
			if err := r.h.OnMigrate(itemCtx, mb.From); err != nil {
				r.log.Warn("lifecycle.migrate failed", "from", mb.From, "err", err)
				r.replyError(ctx, item.Lease, "migrate_failed", err.Error(), false)
				return
			}
		}
		r.replyOK(ctx, item.Lease, map[string]any{"ok": true})

	case "grant.changed":
		if _, err := r.c.Handshake(itemCtx); err != nil {
			r.log.Warn("grant.changed handshake failed", "err", err)
		}
		if _, err := r.c.RefreshChats(itemCtx); err != nil {
			r.log.Warn("grant.changed refresh chats failed", "err", err)
		}
		if r.h.OnGrant != nil {
			r.h.OnGrant(itemCtx)
		}
		r.replyOK(ctx, item.Lease, map[string]any{"ok": true})

	case "stop":
		r.replyOK(ctx, item.Lease, map[string]any{"ok": true})
		if r.h.OnStop != nil {
			r.h.OnStop()
		}

	default:
		r.replyOK(ctx, item.Lease, map[string]any{"ok": true})
	}
}

func isPermanentEventError(err error) bool {
	var p *Problem
	if errors.As(err, &p) {
		return p.Status >= 400 && p.Status < 500 &&
			p.Status != http.StatusTooManyRequests &&
			p.Status != http.StatusRequestTimeout &&
			p.Status != http.StatusUnauthorized
	}
	return false
}

func (r *InboxRunner) handleEventsBatch(ctx context.Context, items []InboxItem) bool {
	var ackUpto int64
	hadFailure := false
	for _, item := range items {
		if ctx.Err() != nil {
			break
		}
		id, hasID := item.ID.Int64()
		var err error
		switch item.Kind {
		case "bot.notice":
			var n BotNotice
			if jErr := json.Unmarshal(item.Body, &n); jErr != nil {
				r.log.Warn("inbox: bad bot.notice json", "id", item.ID, "err", jErr)
			} else if r.h.OnNotice != nil {
				err = r.h.OnNotice(ctx, id, n)
			}
		case "event":
			var ev EventEnvelope
			if jErr := json.Unmarshal(item.Body, &ev); jErr != nil {
				r.log.Warn("inbox: bad event json", "id", item.ID, "err", jErr)
			} else {
				if ev.ID == 0 && hasID {
					ev.ID = id
				}
				if r.h.OnEvent != nil {
					err = r.h.OnEvent(ctx, ev)
				}
			}
		case "gap":
			var g struct {
				After  int64 `json:"after"`
				Resume int64 `json:"resume"`
			}
			_ = json.Unmarshal(item.Body, &g)
			if r.h.OnGap != nil {
				r.h.OnGap(ctx, g.After, g.Resume)
			}
		}
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			perm := isPermanentEventError(err)
			if hasID && r.evLastFailID == id {
				r.evFailCount++
			} else {
				r.evLastFailID = id
				r.evFailCount = 1
			}
			if perm || r.evFailCount >= maxEventItemRetries {
				r.log.Error("inbox: dropping poison-pill event item", "id", item.ID, "kind", item.Kind, "permanent", perm, "attempts", r.evFailCount, "err", err)
				r.evLastFailID = 0
				r.evFailCount = 0
				if hasID && id > ackUpto {
					ackUpto = id
				}
				continue
			}
			r.log.Warn("inbox: event processing failed, stopping batch before ack", "id", item.ID, "kind", item.Kind, "err", err)
			hadFailure = true
			break
		}
		if hasID && r.evLastFailID == id {
			r.evLastFailID = 0
			r.evFailCount = 0
		}
		if hasID && id > ackUpto {
			ackUpto = id
		}
	}
	if ackUpto > 0 {
		ackCtx := ctx
		var cancel context.CancelFunc
		if ctx.Err() != nil {
			ackCtx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		}
		err := r.c.DoJSON(ackCtx, http.MethodPost, "/api/v1/addon/inbox/ack",
			map[string]any{"lane": "events", "upto": ackUpto},
			nil,
			RequestOptions{},
		)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			r.log.Warn("inbox: events ack failed", "upto", ackUpto, "err", err)
		}
	}
	return hadFailure
}

func (r *InboxRunner) replyOK(ctx context.Context, lease string, result any) {
	if lease == "" {
		return
	}
	if result == nil {
		result = map[string]any{}
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := r.c.DoJSON(rctx, http.MethodPost, "/api/v1/addon/inbox/"+lease,
		map[string]any{"ok": true, "result": result}, nil, RequestOptions{}); err != nil && ctx.Err() == nil {
		r.log.Warn("inbox reply ok failed", "lease", lease, "err", err)
	}
}

var inboxErrCodeRe = regexp.MustCompile(`^[a-z0-9_.]{1,64}$`)

func sanitizeInboxErrCode(code string) string {
	code = strings.ToLower(strings.TrimSpace(code))
	if inboxErrCodeRe.MatchString(code) {
		return code
	}
	return "internal"
}

func (r *InboxRunner) replyError(ctx context.Context, lease, code, _ string, retry bool) {
	if lease == "" {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := r.c.DoJSON(rctx, http.MethodPost, "/api/v1/addon/inbox/"+lease,
		map[string]any{"ok": false, "error": map[string]any{"code": sanitizeInboxErrCode(code), "retry": retry}},
		nil, RequestOptions{}); err != nil && ctx.Err() == nil {
		r.log.Warn("inbox reply error failed", "lease", lease, "err", err)
	}
}

// RPCError carries an HTTP-like status/code for UI RPC failures.
type RPCError struct {
	Status  int
	Code    string
	Message string
	Field   string
}

func (e *RPCError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("%s (%d)", e.Code, e.Status)
}

func errorCodeOf(err error) string {
	var re *RPCError
	if errors.As(err, &re) && re.Code != "" {
		return re.Code
	}
	return "internal"
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
