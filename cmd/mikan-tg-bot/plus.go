package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	addonpage "mikanbot/internal/addon"
	"mikanbot/internal/plus"
	"mikanbot/internal/tgbot"
	"mikanbot/internal/v3"
)

func (a *addon) wirePlus(ctx context.Context, stop context.CancelFunc) {
	kv := a.kv
	set := plus.NewStore(kv, a.log)
	a.bot.Plus(set, a.log)
	ex := tgbot.Extras{
		Menu:       plus.NewMenu(kv, a.log),
		Auto:       plus.NewAuto(kv, a.log, time.Now),
		Chats:      plus.NewChats(kv, a.log, time.Now),
		Users:      plus.NewUsers(a.v3, a.log),
		Broadcasts: plus.NewBroadcasts(kv),
		Stats:      plus.NewStats(kv, a.log, time.Now),
		Referrals:  plus.NewReferrals(kv, a.log, time.Now),
		UTM:        plus.NewUTM(kv, a.log, time.Now),
		Surveys:    plus.NewSurveys(kv, a.log, time.Now),
	}
	ex.Users.SetAccountResolver(ex.Chats.TgOfAccount, ex.Chats.AccountOfTg)
	a.bot.PlusExtras(ex)

	eventDiag := addonpage.NewEventDiag()
	disp := addonpage.NewDispatcher(addonpage.Deps{
		V3:              a.v3,
		EventDiag:       eventDiag,
		Version:         version,
		Set:             set,
		Log:             a.log,
		Refused:         a.bot.LastRefused,
		MediaError:      a.bot.LastMediaError,
		ClearMediaError: a.bot.ClearMediaError,
		Texts:           tgbot.TextEntries,
		Saved:           func(ctx context.Context) { _ = a.bot.Started(ctx) },
		Menu:            ex.Menu,
		Auto:            ex.Auto,
		Chats:           ex.Chats,
		Users:           ex.Users,
		Bot:             a.bot,
		Jobs:            ex.Broadcasts,
		Vars:            tgbot.Vars,
		Stats:           ex.Stats,
		Referrals:       ex.Referrals,
		UTM:             ex.UTM,
		Surveys:         ex.Surveys,
		ShareURLDenied:  a.client.ShareURLDenied,
		BotUsername:     a.bot.BotUsername,
		BuiltinDefaults: a.bot.BuiltinDefaults,
		PanelNotify:     a.bot.PanelNotify,
		Brand:           a.backend.Brand,
		GuardMetrics:    a.bot.Guard().Snapshot,
	})

	waitReady := func(ctx context.Context) error {
		for ctx.Err() == nil && (!set.Loaded() || !ex.Menu.Loaded() || !ex.Auto.Loaded() || !ex.Chats.Loaded() || !ex.UTM.Loaded() || !ex.Referrals.Loaded() || !ex.Surveys.Loaded()) {
			sleep(ctx, 250*time.Millisecond)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	a.ready = waitReady

	inbox := v3.NewInboxRunner(a.v3, v3.InboxHandlers{
		OnUIRPC: disp.HandleUIRPC,
		OnConfigure: func(ctx context.Context, _ json.RawMessage) (bool, []v3.CheckProblem) {
			a.client.ResetShareURLDenied()
			a.backend.InvalidateConfig()
			disp.InvalidateCache()
			_, _ = a.v3.RefreshChats(ctx)
			return true, nil
		},
		OnCheck: func(ctx context.Context) (string, []v3.CheckProblem) {
			if !a.bot.Holds(ctx) {
				return "degraded", []v3.CheckProblem{{
					Code: "not_holder",
					Message: map[string]string{
						"ru": "Бот сейчас передан другому аддону или встроенному боту панели.",
						"en": "The bot is currently held by another addon or the built-in panel bot.",
					},
				}}
			}
			return "ok", nil
		},
		OnMigrate: func(ctx context.Context, from string) error {
			a.log.Info("running v3 lifecycle.migrate", "from", from)
			return migrateV2KV(ctx, kv, a.log)
		},
		OnGrant: func(ctx context.Context) {
			a.client.ResetShareURLDenied()
			a.backend.InvalidateConfig()
			disp.InvalidateCache()
			ex.Users.Wake()
		},
		OnStop: func() {
			a.log.Info("received v3 stop control item, shutting down gracefully")
			if stop != nil {
				stop()
			}
		},
		OnNotice: func(ctx context.Context, id int64, n v3.BotNotice) error {
			if err := waitReady(ctx); err != nil {
				return err
			}
			if !a.bot.Holds(ctx) {
				return nil
			}
			err := a.bot.HandleNotice(ctx, id, n)
			eventDiag.Record(id, "bot.notice", n.Type, err)
			return err
		},
		OnEvent: func(ctx context.Context, ev v3.EventEnvelope) error {
			if err := waitReady(ctx); err != nil {
				return err
			}
			if !a.bot.Holds(ctx) {
				return nil
			}
			err := a.bot.HandleV3Event(ctx, a.v3, ev)
			eventDiag.Record(ev.ID, "event", ev.Type, err)
			return err
		},
		OnGap: func(_ context.Context, after, resume int64) {
			a.log.Warn("v3 events lane gap detected", "after", after, "resume", resume)
			eventDiag.Record(resume, "gap", "events.gap", nil)
		},
	}, a.log)

	// Run v3 inbox pollers (2x interactive, 1x control, 1x events) + KV stores + background workers.
	a.extra = append(a.extra,
		inbox.Run,
		set.Run,
		ex.Menu.Run,
		ex.Auto.Run,
		ex.Chats.Run,
		ex.Stats.Run,
		ex.Referrals.Run,
		ex.UTM.Run,
		ex.Surveys.Run,
		a.bot.AutoRun,
		a.bot.BroadcastRun,
		func(ctx context.Context) {
			ex.Users.Run(ctx, 10*time.Minute, func(byTg map[int64][]plus.Sub) {
				if !ex.Chats.Loaded() {
					return
				}
				tgs := make([]int64, 0, len(byTg))
				for tg := range byTg {
					tgs = append(tgs, tg)
				}
				if n := ex.Chats.Seed(tgs); n > 0 {
					a.log.Info("chats seeded from panel subscribers", "n", n)
				}
			})
		},
	)
	_ = ctx
}

// migrateV2KV removes obsolete v2 credentials and webhook queue/DLQ keys when upgrading
// an installation from v2 to v3, while preserving all bot settings, menus, automations,
// chats, broadcasts, and stats untouched.
func migrateV2KV(ctx context.Context, kv *plus.KV, log interface{ Info(string, ...any); Warn(string, ...any) }) error {
	for _, key := range []string{"integration", "hook.log"} {
		if err := kv.Delete(ctx, key); err != nil && !errors.Is(err, plus.ErrNotFound) {
			log.Warn("migrate: failed to delete legacy key", "key", key, "err", err)
		}
	}
	removed := 0
	for _, prefix := range []string{"hook.q.", "hook.dlq."} {
		keys, err := kv.Keys(ctx, prefix)
		if err != nil {
			log.Warn("migrate: failed to list legacy keys", "prefix", prefix, "err", err)
			continue
		}
		for _, k := range keys {
			if strings.HasPrefix(k, prefix) {
				if err := kv.Delete(ctx, k); err == nil {
					removed++
				}
			}
		}
	}
	log.Info("migrate: v2 -> v3 KV cleanup complete", "removed_hook_keys", removed)
	return nil
}
