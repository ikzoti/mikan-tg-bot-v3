package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	addonpage "mikanbot/internal/addon"
	"mikanbot/internal/guard"
	"mikanbot/internal/plus"
	"mikanbot/internal/tgate"
	"mikanbot/internal/tgbot"
	"mikanbot/internal/v3"
)

var (
	version  = "3.3.0"
	addonRef = v3.DefaultRef
)

const addonAPIRange = ">=3.0 <4"

func writeSelfCheck(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(struct {
		Ref      string `json:"ref"`
		Version  string `json:"version"`
		AddonAPI string `json:"addon_api"`
	}{
		Ref:      addonRef,
		Version:  version,
		AddonAPI: addonAPIRange,
	})
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--mikan-self-check" {
		if err := writeSelfCheck(os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ac, err := accessOfEnv()
	if err != nil {
		log.Error("missing Mikan v3 runtime environment", "err", err)
		os.Exit(2)
	}
	log.Info("mikan-tg-bot starting (Mikan Addon Protocol v3)", "version", version, "ref", addonRef, "iid", ac.iid)

	uiTar, uiHash, err := addonpage.BuildUIBundle()
	if err != nil {
		log.Error("failed to build embedded UI bundle", "err", err)
		os.Exit(2)
	}

	tr := newGatewayTransport()
	noRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	apiHTTP := &http.Client{Transport: tr, Timeout: 45 * time.Second, CheckRedirect: noRedirect}

	v3Client := v3.NewClient(v3.Config{
		APIURL:        ac.apiURL,
		BootstrapFile: ac.bootstrapFile,
		Ref:           addonRef,
		Version:       version,
		UIBundleHash:  uiHash,
		UIBundleTar:   uiTar,
		HTTPClient:    apiHTTP,
		Log:           log,
	})

	// Retry initial handshake until Mikan accepts our session or shutdown is requested.
	backoff := time.Second
	for {
		sess, hErr := v3Client.Handshake(ctx)
		if hErr == nil {
			log.Info("v3 session established", "addon_api", sess.AddonAPI, "iid", sess.Addon.IID, "epoch", sess.Addon.Epoch, "scopes", len(sess.Grant.Scopes))
			break
		}
		if ctx.Err() != nil {
			log.Info("mikan-tg-bot stopped during startup")
			return
		}
		log.Warn("v3 handshake failed, retrying", "err", hErr)
		sleep(ctx, backoff)
		backoff = min(2*backoff, 30*time.Second)
	}
	if chats, err := v3Client.RefreshChats(ctx); err != nil {
		log.Warn("initial bot:chats load failed", "err", err)
	} else if len(chats) > 0 {
		log.Info("loaded granted staff chats", "count", len(chats))
	}

	a := newAddon(v3Client, ac, tr, log)
	a.wirePlus(ctx, stop)
	a.Run(ctx)
	log.Info("mikan-tg-bot stopped")
}

type addon struct {
	log     *slog.Logger
	v3      *v3.Client
	kv      *plus.KV
	client  *tgate.Client
	out     *tgate.Outbox
	bot     *tgbot.Bot
	backend *tgbot.V3Backend
	running sync.WaitGroup
	extra   []func(ctx context.Context)
	ready   func(ctx context.Context) error
}

func newGatewayTransport() *http.Transport {
	return &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:        32,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     60 * time.Second,
		DisableCompression:  true,
	}
}

func newAddon(v3Client *v3.Client, ac v3Access, tr http.RoundTripper, log *slog.Logger) *addon {
	a := &addon{log: log, v3: v3Client}
	a.kv = plus.NewKVWithClient(v3Client)
	a.client = tgate.NewClient(ac.botAPIURL, ac.botToken, tr)
	// Mikan v3.0 Bot API proxy allows icon_custom_emoji_id, <tg-emoji>, and button style
	// (primary/success/danger); if an older rc.1 panel rejects style, tgate retries without
	// style while keeping icons intact.
	a.out = tgate.NewOutbox(a.client, tgate.DefaultLimits, time.Now, func(int64) {},
		func(err error) { log.Warn("send", "err", err) })
	a.backend = tgbot.NewV3Backend(v3Client, log)
	a.bot = tgbot.New(tgbot.Deps{
		Backend: a.backend,
		Client:  a.client,
		Outbox:  a.out,
		Go:      a.running.Go,
		Log:     log,
		Now:     time.Now,
		Guard:   guard.New(guard.DefaultConfig(), time.Now),
		KV:      a.kv,
	})
	return a
}

func (a *addon) Run(ctx context.Context) {
	defer a.running.Wait()
	a.running.Go(func() { a.v3.RunRefresher(ctx) })
	for _, f := range a.extra {
		a.running.Go(func() { f(ctx) })
	}
	a.running.Go(func() { a.out.Run(ctx) })
	if a.ready != nil {
		rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := a.ready(rctx)
		cancel()
		if err != nil && ctx.Err() == nil {
			a.log.Warn("proceeding before all KV stores finished initial load", "err", err)
		}
		if ctx.Err() != nil {
			return
		}
	}
	a.running.Go(func() { a.setUp(ctx) })
	a.updates(ctx)
}

func (a *addon) setUp(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := a.bot.Started(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		a.log.Warn("setup chats", "err", err)
		sleep(ctx, backoff)
		backoff = min(2*backoff, time.Minute)
	}
}

func (a *addon) updates(ctx context.Context) {
	pool := newUpdatePool(a.bot.Update).withLog(a.log)
	pool.Start(ctx)
	defer pool.Stop()

	var offset int64
	backoff := time.Second
	refused := false
	for ctx.Err() == nil {
		ups, err := a.client.Updates(ctx, offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if notHolder(err) {
				if !refused {
					a.log.Info("bot is currently held by another addon; waiting for admin handoff")
				}
				refused = true
				sleep(ctx, min(backoff, 10*time.Second))
				backoff = min(2*backoff, time.Minute)
				continue
			}
			a.log.Warn("updates", "err", err)
			sleep(ctx, backoff)
			backoff = min(2*backoff, time.Minute)
			continue
		}
		if refused {
			a.log.Info("bot is now held by this addon")
			refused = false
			_ = a.bot.Started(ctx)
		}
		backoff = time.Second
		a.bot.AnswerAll(ctx, ups)
		for _, up := range ups {
			offset = up.UpdateID + 1
			if dropBeforePool(up, a.bot.Guard()) {
				continue
			}
			pool.Submit(ctx, up)
		}
	}
}

// dropBeforePool rejects non-private chats and bot senders before they can occupy shared shard queues.
func dropBeforePool(up tgate.Update, g *guard.Guard) bool {
	switch {
	case up.CallbackQuery != nil && up.CallbackQuery.Message != nil:
		q := up.CallbackQuery
		if q.From.IsBot {
			return true
		}
		if q.Message.Chat.ID <= 0 || (q.Message.Chat.Type != "" && q.Message.Chat.Type != "private") {
			if g != nil {
				g.RecordNonPrivate()
			}
			return true
		}
	case up.Message != nil && up.Message.From != nil:
		m := up.Message
		if m.From.IsBot {
			return true
		}
		if m.Chat.ID <= 0 || (m.Chat.Type != "" && m.Chat.Type != "private") {
			if g != nil {
				g.RecordNonPrivate()
			}
			return true
		}
	}
	return false
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func notHolder(err error) bool {
	var ae *tgate.APIError
	return errors.As(err, &ae) && ae.Code == 401
}
