// pagedemo runs the 5-tab settings UI locally inside a Mikan v3 MessageChannel
// iframe harness on http://127.0.0.1:28480/ with realistic mock data for visual testing.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"slices"
	"sync"
	"time"

	"mikanbot/internal/addon"
	"mikanbot/internal/guard"
	"mikanbot/internal/plus"
	"mikanbot/internal/plus/plustest"
	"mikanbot/internal/tgbot"
	"mikanbot/internal/v3"
)

const harnessHTML = `<!doctype html>
<html lang="ru">
<head>
<meta charset="utf-8">
<title>Mikan v3 Admin — Demo Harness (mikan-tg-bot)</title>
<style>
  :root { color-scheme: light dark; }
  body { margin: 0; font-family: system-ui, sans-serif; background: radial-gradient(circle at 20% 0%, #1d1636 0%, #07060f 65%); color: #f1effa; min-height: 100vh; }
  @media (prefers-color-scheme: light) { body { background: radial-gradient(circle at 20% 0%, #eef2f9 0%, #e4e8f0 70%); color: #161a24; } }
  .bar { padding: 10px 20px; border-bottom: 1px solid rgba(255,255,255,0.08); display: flex; justify-content: space-between; align-items: center; font-size: 13px; color: #9792b6; }
  iframe { width: 100%; height: calc(100vh - 42px); border: 0; display: block; background: transparent; }
</style>
</head>
<body>
<div class="bar">
  <b>Mikan v3 Panel · Демо-стенд аддона mikan-tg-bot</b>
  <span>MessageChannel bridge · sandbox="allow-scripts"</span>
</div>
<iframe id="frame" sandbox="allow-scripts" src="/ui/index.html"></iframe>
<script>
const frame = document.getElementById("frame");
async function handleRpc(msg, reply) {
  let method = msg.method || "";
  let path = msg.path || "";
  let body = msg.body !== undefined ? msg.body : msg.params;
  if (method === "http" && msg.params && typeof msg.params === "object") {
    method = msg.params.method || "";
    path = msg.params.path || "";
    body = msg.params.body;
  } else if (!path && method.includes(" ")) {
    const idx = method.indexOf(" ");
    path = method.slice(idx + 1).trim();
    method = method.slice(0, idx).trim();
  }
  try {
    const res = await fetch("/rpc", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ method, path, body }),
    });
    const out = await res.json().catch(() => null);
    if (res.ok) {
      reply({ type: "rpc.result", id: msg.id, ok: true, result: out });
    } else {
      reply({ type: "rpc.result", id: msg.id, ok: true, result: { __rpc_error: true, status: res.status, ...(out || {}) } });
    }
  } catch (e) {
    reply({ type: "rpc.result", id: msg.id, ok: false, error: { code: "network", retry: true, status: 502 } });
  }
}
frame.addEventListener("load", () => {
  const ch = new MessageChannel();
  ch.port1.onmessage = (ev) => {
    const m = ev.data;
    if (m && m.type === "rpc") handleRpc(m, (r) => ch.port1.postMessage(r));
    if (m && m.type === "download") ch.port1.postMessage({ type: "download.result", id: m.id, ok: true, accepted: true });
    if (m && m.type === "copy") ch.port1.postMessage({ type: "copy.result", id: m.id, ok: true, accepted: true });
  };
  frame.contentWindow.postMessage({ type: "init", bridge: 3, page: "settings", lang: "ru", caps: ["rpc", "resize", "toast", "copy", "download"], theme: { scheme: "dark", tokens: {} } }, "*", [ch.port2]);
});
window.addEventListener("message", (ev) => {
  if (!frame || ev.source !== frame.contentWindow) return;
  const m = ev.data;
  if (m && m.type === "rpc") handleRpc(m, (r) => ev.source.postMessage(r, "*"));
});
</script>
</body>
</html>`

func main() {
	listen := flag.String("listen", "127.0.0.1:28480", "listen address")
	fresh := flag.Bool("fresh", false, "start with empty KV and unconfigured holder")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	kv, kvSrv := plustest.NewKV("mat_demo")
	defer kvSrv.Close()

	mux := http.NewServeMux()
	mux.Handle("/api/v1/addon/kv", kv)
	mux.Handle("/api/v1/addon/kv/", kv)
	mux.HandleFunc("/api/v1/addon/session", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"token": "mat_demo", "expires_in": 900, "addon_api": "3.0",
			"addon": map[string]any{"iid": "i_demo", "ref": v3.DefaultRef, "version": "3.3.0", "epoch": 1},
			"grant": map[string]any{
				"rev": 1, "state": "active",
				"scopes": []map[string]any{
					{"scope": "bot:holder"},
					{"scope": "bot:notices"},
					{"scope": "bot:chats"},
					{"scope": "alerts:send"},
					{"scope": "accounts:read", "objects": "subject"},
					{"scope": "accounts:act", "objects": "subject"},
					{"scope": "users:read", "objects": "all", "fields": []string{"pii"}},
					{"scope": "users:grant"},
					{"scope": "balance:credit"},
					{"scope": "catalog:read"},
					{"scope": "service:read"},
					{"scope": "events.nodes:read"},
					{"scope": "events.payments:read", "objects": "all", "fields": []string{"pii"}},
					{"scope": "events.users:read", "objects": "all", "fields": []string{"pii"}},
				},
			},
			"ui_bundle": map[string]any{"have": true},
		})
	})
	mux.HandleFunc("/api/v1/bot/chats", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{"id": -1001999888777, "type": "supergroup", "title": "Операции VPN", "thread_id": 12},
			},
		})
	})
	mux.HandleFunc("/api/v1/tariffs", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items": []map[string]any{
				{"id": 1, "name": "Пробный"},
				{"id": 2, "name": "Standard"},
				{"id": 3, "name": "Pro"},
				{"id": 4, "name": "Family"},
			},
		})
	})
	mux.HandleFunc("/api/v1/users", func(w http.ResponseWriter, _ *http.Request) {
		var items []map[string]any
		tariffs := []string{"Пробный", "Standard", "Pro", "Family"}
		for i := int64(1); i <= 48; i++ {
			tg := 1000 + i
			state := "active"
			if i%4 == 0 {
				state = "expired"
			}
			exp := time.Now().Add(time.Duration(i) * 24 * time.Hour)
			tid := (i % int64(len(tariffs))) + 1
			items = append(items, map[string]any{
				"id":         i,
				"name":       fmt.Sprintf("sub-%d", i),
				"state":      state,
				"tariff_id":  tid,
				"expires_at": exp,
				"telegram":   map[string]any{"id": tg},
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	})
	panelSrv := httptest.NewServer(mux)
	defer panelSrv.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	v3Client := v3.NewClient(v3.Config{APIURL: panelSrv.URL, BootstrapRaw: "mab_demo", Version: "3.3.0"})
	_, _ = v3Client.Handshake(ctx)
	_, _ = v3Client.RefreshChats(ctx)

	kvc := plus.NewKVWithClient(v3Client)

	set := plus.NewStore(kvc, log)
	set.Check(tgbot.CheckTexts)
	menu := plus.NewMenu(kvc, log)
	auto := plus.NewAuto(kvc, log, time.Now)
	chats := plus.NewChats(kvc, log, time.Now)
	stats := plus.NewStats(kvc, log, time.Now)
	refs := plus.NewReferrals(kvc, log, time.Now)
	utm := plus.NewUTM(kvc, log, time.Now)
	surveys := plus.NewSurveys(kvc, log, time.Now)
	if *fresh {
		_ = set.Load(ctx)
		_ = menu.Load(ctx)
		_ = auto.Load(ctx)
		_ = chats.Load(ctx)
		_ = stats.Load(ctx)
		_ = refs.Load(ctx)
		_ = utm.Load(ctx)
		_ = surveys.Load(ctx)
	} else {
		demoSettings := plus.Default()
		demoSettings.Look.On = true
		demoSettings.Look.Library = []plus.EmojiItem{
			{ID: "5400060968216599913", Name: "Подписка", Char: "💎"},
			{ID: "5397694634510037843", Name: "Подключить", Char: "⚡️"},
			{ID: "5397899349831234266", Name: "Оплата", Char: "💳"},
			{ID: "5399978620808638859", Name: "Устройства", Char: "📱"},
			{ID: "5397874997366667679", Name: "Поддержка", Char: "🎧"},
			{ID: "5247177329528056579", Name: "QR-код", Char: "📷"},
		}
		demoSettings.Referral.Enabled = true
		demoSettings.Referral.BotUsername = "shinevpnrobot"
		demoSettings.Referral.GoalEnabled = true
		demoSettings.Referral.GoalTarget = 3
		demoSettings.Referral.GoalRewardDays = 30
		demoSettings.Survey.Enabled = true
		demoSettings.TestChat = 123456789
		_, _ = set.Save(ctx, demoSettings)
		_, _ = menu.Save(ctx, plus.StarterMenu(), func(m *plus.Menu, t int64) { m.Saved = t })
		_ = auto.Load(ctx)
		_ = chats.Load(ctx)
		for i := int64(1); i <= 75; i++ {
			chats.Seen(1000+i, fmt.Sprintf("Пользователь %d", i), true)
		}
		chats.Blocked(1075)
		_ = stats.Load(ctx)
		for i := int64(1); i <= 25; i++ {
			stats.Sent("m.paid_new")
			if i%3 == 0 {
				stats.Pressed("m.paid_new", 1000+i)
				stats.Pressed("m.paid_new", 1000+i)
			}
		}

		// Seed realistic survey analytics.
		_ = surveys.Load(ctx)
		nowUnix := time.Now().Unix()
		for i := int64(1); i <= 24; i++ {
			surveys.MarkSent(9000+i, 6999+i, nowUnix-3600*i)
		}
		demoAnswers := []struct {
			sub   int64
			name  string
			opt   string
			label string
		}{
			{9001, "Алексей", "price", "💸 Дороговато"},
			{9002, "Марина", "setup", "⚙️ Не получилось настроить"},
			{9003, "Дмитрий", "later", "⏳ Пока просто тестировал"},
			{9004, "Иван", "price", "💸 Дороговато"},
			{9005, "Ольга", "setup", "⚙️ Не получилось настроить"},
			{9006, "Кирилл", "speed", "🐢 Скорость или стабильность"},
			{9007, "Анна", "later", "⏳ Пока просто тестировал"},
			{9008, "Максим", "price", "💸 Дороговато"},
			{9009, "Светлана", "setup", "⚙️ Не получилось настроить"},
		}
		for idx, a := range demoAnswers {
			surveys.RecordAnswer(a.sub, 7000+int64(idx), a.name, a.opt, a.label, nowUnix-int64(idx+1)*5400)
		}
		_ = surveys.Flush(ctx)

		// Seed realistic referral stats.
		_ = refs.Load(ctx)
		for invIdx := int64(1); invIdx <= 4; invIdx++ {
			invTg := 2000 + invIdx
			refs.CodeFor(invTg, fmt.Sprintf("acc_%d", invTg))
			for j := int64(1); j <= 3; j++ {
				friendTg := 3000 + invIdx*10 + j
				if refs.Bind(friendTg, invTg, nowUnix-3600*j) && j <= 2 {
					tx := fmt.Sprintf("demo_ref_%d_%d", invIdx, j)
					if _, _, ok := refs.ClaimReward(tx, friendTg, 0, true); ok {
						refs.CommitReward(tx, friendTg, invTg, 7, 0, nowUnix-1800*j)
					}
				}
			}
		}
		_ = refs.Flush(ctx)

		// Seed 4 realistic UTM advertising campaigns.
		_ = utm.Load(ctx)
		seedCampaigns := []plus.UTMCampaign{
			{Code: "post_ny", Name: "Новогодний пост в ТГК", Note: "Закреп в основном канале @shinevpnnews", BudgetRub: 0, CreatedAt: nowUnix - 1*86400},
			{Code: "tg_tech", Name: "Канал IT News", Note: "Интеграция 24/48 в канале о технологиях", BudgetRub: 800, CreatedAt: nowUnix - 3*86400},
			{Code: "friends", Name: "Сарафанка", Note: "Ссылка для рекомендаций знакомым", BudgetRub: 0, CreatedAt: nowUnix - 6*86400},
			{Code: "vk_test", Name: "Тест VK", Note: "Таргет VK Ads · тестовый запуск", BudgetRub: 1000, CreatedAt: nowUnix - 10*86400},
		}
		for _, c := range seedCampaigns {
			_, _ = utm.Upsert(ctx, c)
		}
		// post_ny: 34 clicks, 18 trials, 9 buyers, 11 payments, 2690 RUB + 150 Stars
		var uid int64 = 50000
		for i := 0; i < 34; i++ {
			uid++
			utm.RecordClick(uid, "post_ny", nowUnix-int64(i)*1200)
			if i < 18 {
				utm.RecordTrial(uid)
			}
			if i < 9 {
				utm.RecordPayment(fmt.Sprintf("ny_p1_%d", i), uid, 24900, "RUB", nowUnix-int64(i)*600)
				if i < 2 {
					utm.RecordPayment(fmt.Sprintf("ny_p2_%d", i), uid, 22450, "RUB", nowUnix-int64(i)*300)
				}
				if i == 8 {
					utm.RecordPayment("ny_stars_1", uid, 150, "XTR", nowUnix-100)
				}
			}
		}
		// tg_tech (budget 800 RUB): 42 clicks, 21 trials, 8 buyers, 9 payments, 2391 RUB (strong positive ROI)
		for i := 0; i < 42; i++ {
			uid++
			utm.RecordClick(uid, "tg_tech", nowUnix-int64(i)*1500)
			if i < 21 {
				utm.RecordTrial(uid)
			}
			if i < 8 {
				utm.RecordPayment(fmt.Sprintf("tech_p1_%d", i), uid, 26900, "RUB", nowUnix-int64(i)*700)
				if i == 0 {
					utm.RecordPayment("tech_p2_0", uid, 23900, "RUB", nowUnix-200)
				}
			}
		}
		// friends: 19 clicks, 12 trials, 6 buyers, 7 payments, 1590 RUB
		for i := 0; i < 19; i++ {
			uid++
			utm.RecordClick(uid, "friends", nowUnix-int64(i)*2000)
			if i < 12 {
				utm.RecordTrial(uid)
			}
			if i < 6 {
				utm.RecordPayment(fmt.Sprintf("fr_p1_%d", i), uid, 22900, "RUB", nowUnix-int64(i)*900)
				if i == 0 {
					utm.RecordPayment("fr_p2_0", uid, 21600, "RUB", nowUnix-400)
				}
			}
		}
		// vk_test (budget 1000 RUB): 28 clicks, 7 trials, 2 buyers, 2 payments, 498 RUB (negative ROI)
		for i := 0; i < 28; i++ {
			uid++
			utm.RecordClick(uid, "vk_test", nowUnix-int64(i)*1800)
			if i < 7 {
				utm.RecordTrial(uid)
			}
			if i < 2 {
				utm.RecordPayment(fmt.Sprintf("vk_p1_%d", i), uid, 24900, "RUB", nowUnix-int64(i)*1000)
			}
		}
		_ = utm.Flush(ctx)
	}

	users := plus.NewUsers(v3Client, log)
	if !*fresh {
		_ = users.Refresh(ctx)
	}
	jobs := plus.NewBroadcasts(kvc)

	evDiag := addon.NewEventDiag()
	evDiag.Record(105, "event", "node.down", errors.New("demo transient error"))
	evDiag.Record(106, "bot.notice", "payment.paid", nil)

	addonHandler := addon.DemoHandler(addon.Deps{
		V3:          v3Client,
		EventDiag:   evDiag,
		Version:     "3.3.0",
		Set:         set,
		Log:         log,
		Texts:       tgbot.TextEntries,
		Menu:        menu,
		Auto:        auto,
		Chats:       chats,
		Users:       users,
		Jobs:        jobs,
		Vars:        tgbot.Vars,
		Stats:       stats,
		Referrals:   refs,
		UTM:         utm,
		Surveys:     surveys,
		BotUsername: func(context.Context) string { return "shinevpnrobot" },
		GuardMetrics: func() guard.Metrics {
			return guard.Metrics{DroppedNonPrivate: 3, RateLimited: 14, LinkThrottled: 2, FreshThrottled: 4}
		},
		BuiltinDefaults: func(context.Context) map[string]string {
			out := map[string]string{}
			for _, m := range plus.Builtins {
				out[m.Key] = "Стандартное сообщение mikan для «" + m.Name + "»."
			}
			return out
		},
		PanelNotify: func(context.Context) map[string]bool {
			return map[string]bool{"expire_3d": true, "expire_1d": true, "expired": false, "traffic_90": true, "traffic_100": true}
		},
		Brand: func(context.Context) string { return "Мой VPN" },
		Bot:   &demoBot{ctx: ctx, jobs: jobs, chats: chats, users: users, log: log, holder: !*fresh},
	})

	outer := http.NewServeMux()
	outer.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, harnessHTML)
			return
		}
		addonHandler.ServeHTTP(w, r)
	})

	srv := &http.Server{
		Addr:              *listen,
		Handler:           outer,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	log.Info("pagedemo ready", "url", "http://"+*listen+"/")
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("pagedemo failed", "err", err)
	}
}

type demoBot struct {
	mu     sync.Mutex
	ctx    context.Context
	jobs   *plus.Broadcasts
	chats  *plus.Chats
	users  *plus.Users
	log    *slog.Logger
	holder bool
}

func (b *demoBot) filter(key string, tariffs []string) []int64 {
	byTg, _, _ := b.users.Snapshot()
	var out []int64
	b.chats.Each(func(tg int64, ch plus.Chat) {
		if ch.Blocked != 0 {
			return
		}
		subs := byTg[tg]
		matchTariff := len(tariffs) == 0
		for _, s := range subs {
			if slices.Contains(tariffs, s.TariffName) {
				matchTariff = true
				break
			}
		}
		switch key {
		case "active":
			if !plus.Has(subs) || !matchTariff {
				return
			}
		case "expired":
			if len(subs) == 0 || plus.Has(subs) || !matchTariff {
				return
			}
		case "none":
			if len(subs) > 0 {
				return
			}
		case "all":
			if !matchTariff {
				return
			}
		}
		out = append(out, tg)
	})
	return out
}

func (b *demoBot) AudienceCounts() (map[string]int, bool) {
	return map[string]int{
		"all":     len(b.filter("all", nil)),
		"active":  len(b.filter("active", nil)),
		"expired": len(b.filter("expired", nil)),
		"none":    len(b.filter("none", nil)),
	}, true
}

func (b *demoBot) AudienceEstimate(key string, tariffs []string) (int, error) {
	return len(b.filter(key, tariffs)), nil
}

func (b *demoBot) StartBroadcast(ctx context.Context, j plus.Broadcast) (*plus.Broadcast, error) {
	if err := j.Valid(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if cur, _ := b.jobs.Job(ctx); cur.Active() {
		return nil, fmt.Errorf("broadcast_busy")
	}
	to := b.filter(j.Audience, j.Tariffs)
	if len(to) == 0 {
		return nil, fmt.Errorf("broadcast_empty")
	}
	j.ID, j.Created, j.Total = plus.NewID(time.Now().Unix()), time.Now().Unix(), len(to)
	j.State, j.Started = plus.BcastRunning, time.Now().Unix()
	if j.At > time.Now().Unix()+30 {
		j.State, j.Started = plus.BcastScheduled, 0
	}
	if err := b.jobs.Save(ctx, &j); err != nil {
		return nil, err
	}
	if j.State == plus.BcastRunning {
		runCtx := b.ctx
		if runCtx == nil {
			runCtx = context.Background()
		}
		go func(j plus.Broadcast) {
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for j.Sent+j.Blocked < j.Total {
				select {
				case <-runCtx.Done():
					return
				case <-ticker.C:
				}
				b.mu.Lock()
				cur, _ := b.jobs.Job(runCtx)
				if cur == nil || cur.ID != j.ID || cur.State != plus.BcastRunning {
					b.mu.Unlock()
					return
				}
				if (j.Sent+j.Blocked)%17 == 16 {
					j.Blocked++
				} else {
					j.Sent++
				}
				_ = b.jobs.Save(runCtx, &j)
				b.mu.Unlock()
			}
			b.mu.Lock()
			defer b.mu.Unlock()
			cur, _ := b.jobs.Job(runCtx)
			if cur == nil || cur.ID != j.ID || cur.State != plus.BcastRunning {
				return
			}
			j.State, j.Finished = plus.BcastDone, time.Now().Unix()
			_ = b.jobs.Done(runCtx, &j)
		}(j)
	}
	return &j, nil
}

func (b *demoBot) CancelBroadcast(ctx context.Context) (*plus.Broadcast, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	j, err := b.jobs.Job(ctx)
	if err != nil || !j.Active() {
		return j, err
	}
	j.State, j.Finished = plus.BcastCancelled, time.Now().Unix()
	return j, b.jobs.Done(ctx, j)
}

func (b *demoBot) TestMessage(_ context.Context, chat int64, m plus.Message) error {
	b.log.Info("demo test message", "chat", chat, "text", m.Text)
	return nil
}

func (b *demoBot) SendBackup(_ context.Context, chat int64, filename string, data []byte, caption string) error {
	b.log.Info("demo send backup", "chat", chat, "filename", filename, "bytes", len(data), "caption", caption)
	return nil
}

func (b *demoBot) Holds(context.Context) bool { return b.holder }
