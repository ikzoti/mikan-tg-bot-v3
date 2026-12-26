package tgbot

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mikanbot/internal/db"
	"mikanbot/internal/events"
	"mikanbot/internal/plus"
	"mikanbot/internal/plus/plustest"
	"mikanbot/internal/tgate"
	"mikanbot/internal/v3"
)

type alertRecorder struct {
	fakeRefGranter
	alerts []string
}

func (a *alertRecorder) SendAlert(_ context.Context, _, text, _ string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.alerts = append(a.alerts, text)
	return nil
}

func TestHotTrialTrafficPctAndSoftWinbackAndSurvey(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	expFuture := now.Add(24 * time.Hour)
	expTrial48h := now.Add(-49 * time.Hour)
	expPaid7d := now.Add(-7*24*time.Hour - time.Hour)
	lim10G := int64(10 << 30)

	// Users returned by the fake panel:
	// - tg 101: active trial at 85% traffic (should trigger hot trial 80%)
	// - tg 102: active trial at 85% traffic + active paid sub (must SKIP hot trial due to OnlyNoActive)
	// - tg 201: expired paid sub 7d ago, no active subs (should trigger win-back +7d)
	// - tg 202: expired trial 7d ago (must SKIP paid win-back)
	// - tg 203: expired paid sub 7d ago + new active paid sub (must SKIP win-back due to OnlyNoActive)
	// - tg 301: expired trial 49h ago, no paid subs (should trigger 48h post-trial survey)
	// - tg 302: expired trial 49h ago + active paid sub (must SKIP survey)
	panelUsers := []map[string]any{
		{"id": 1001, "name": "TrialHot", "state": "active", "source": "trial", "tariff_id": 1, "tg_id": 101, "traffic_limit": lim10G, "used_down": int64(8500) << 20, "expires_at": expFuture.Format(time.RFC3339)},
		{"id": 1002, "name": "TrialWithPaid", "state": "active", "source": "trial", "tariff_id": 1, "tg_id": 102, "traffic_limit": lim10G, "used_down": int64(9000) << 20, "expires_at": expFuture.Format(time.RFC3339)},
		{"id": 1003, "name": "PaidActive102", "state": "active", "source": "bot", "tariff_id": 2, "tg_id": 102, "expires_at": expFuture.Format(time.RFC3339)},
		{"id": 2001, "name": "PaidOld201", "state": "expired", "source": "bot", "tariff_id": 2, "tg_id": 201, "expires_at": expPaid7d.Format(time.RFC3339)},
		{"id": 2002, "name": "TrialOld202", "state": "expired", "source": "trial", "tariff_id": 1, "tg_id": 202, "expires_at": expPaid7d.Format(time.RFC3339)},
		{"id": 2003, "name": "PaidOld203", "state": "expired", "source": "bot", "tariff_id": 2, "tg_id": 203, "expires_at": expPaid7d.Format(time.RFC3339)},
		{"id": 2004, "name": "PaidNew203", "state": "active", "source": "bot", "tariff_id": 2, "tg_id": 203, "expires_at": expFuture.Format(time.RFC3339)},
		{"id": 3001, "name": "TrialSurvey301", "state": "expired", "source": "trial", "tariff_id": 1, "tg_id": 301, "expires_at": expTrial48h.Format(time.RFC3339)},
		{"id": 3002, "name": "TrialSurvey302", "state": "expired", "source": "trial", "tariff_id": 1, "tg_id": 302, "expires_at": expTrial48h.Format(time.RFC3339)},
		{"id": 3003, "name": "Paid302", "state": "active", "source": "bot", "tariff_id": 2, "tg_id": 302, "expires_at": expFuture.Format(time.RFC3339)},
	}
	byID := map[string]map[string]any{}
	for _, u := range panelUsers {
		byID[strings.TrimSpace(jsonNumberStr(u["id"]))] = u
	}

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "mat_ok", "expires_in": 900, "addon_api": "3.0",
				"ui_bundle": map[string]any{"have": true},
			})
		case r.URL.Path == "/api/v1/tariffs":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "name": "Пробный"}, {"id": 2, "name": "Shine VPN"}})
		case r.URL.Path == "/api/v1/users":
			_ = json.NewEncoder(w).Encode(map[string]any{"items": panelUsers})
		case strings.HasPrefix(r.URL.Path, "/api/v1/users/"):
			idStr := strings.TrimPrefix(r.URL.Path, "/api/v1/users/")
			if u, ok := byID[idStr]; ok {
				_ = json.NewEncoder(w).Encode(u)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	var tgMu sync.Mutex
	sentByChat := map[int64][]string{}
	editedByChat := map[int64][]string{}
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var payload struct {
			ChatID int64  `json:"chat_id"`
			Text   string `json:"text"`
		}
		_ = json.Unmarshal(raw, &payload)
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":1,"is_bot":true,"username":"shinevpnrobot"}}`))
			return
		}
		tgMu.Lock()
		if strings.HasSuffix(r.URL.Path, "/editMessageText") {
			editedByChat[payload.ChatID] = append(editedByChat[payload.ChatID], string(raw))
		} else if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			sentByChat[payload.ChatID] = append(sentByChat[payload.ChatID], string(raw))
		}
		tgMu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":42,"chat":{"id":1,"type":"private"}}}`))
	}))
	defer tgSrv.Close()

	v3c := v3.NewClient(v3.Config{APIURL: apiSrv.URL, BootstrapRaw: "mab_test"})
	if _, err := v3c.Handshake(context.Background()); err != nil {
		t.Fatalf("Handshake: %v", err)
	}
	users := plus.NewUsers(v3c, log)
	if err := users.Refresh(context.Background()); err != nil {
		t.Fatalf("Users.Refresh: %v", err)
	}

	autoDoc := plus.NewAuto(nil, log, func() time.Time { return now })
	autoDoc.Use(plus.Auto{Rules: []plus.Rule{
		{
			ID: "hot80", Name: "Hot trial", On: true, Trigger: "traffic_pct", Threshold: 80,
			Audience: "trial", OnlyNoActive: true, Created: now.Add(-10 * 24 * time.Hour).Unix(),
			Message: plus.Message{Text: "HOT {traffic_pct}% left {left}"},
		},
		{
			ID: "wb7", Name: "Winback +7d", On: true, Trigger: "after_end", Delay: 10080,
			Audience: "paid", OnlyNoActive: true, Created: now.Add(-10 * 24 * time.Hour).Unix(),
			Message: plus.Message{Text: "WINBACK7 {tariff}"},
		},
	}})

	_, kvSrv := plustest.NewKV("tok")
	defer kvSrv.Close()
	kv := plus.NewKV(kvSrv.URL+"/api/v1/addon", "tok", kvSrv.Client())

	chats := plus.NewChats(kv, log, func() time.Time { return now })
	if err := chats.Load(context.Background()); err != nil {
		t.Fatalf("Chats.Load: %v", err)
	}
	for _, tg := range []int64{101, 102, 201, 202, 203, 301, 302} {
		chats.Seen(tg, "User", true)
	}
	surveys := plus.NewSurveys(kv, log, func() time.Time { return now })
	if err := surveys.Load(context.Background()); err != nil {
		t.Fatalf("Surveys.Load: %v", err)
	}

	set := plus.NewStore(nil, log)
	cfg := plus.Default()
	cfg.Survey.Enabled = true
	cfg.Survey.EnabledAt = now.Add(-5 * 24 * time.Hour).Unix()
	cfg.Survey.DelayHours = 48
	cfg.Survey.AlertAdmin = true
	set.Use(cfg)

	be := &alertRecorder{fakeRefGranter: fakeRefGranter{scopes: map[string]bool{"users:grant": true}}}
	tgClient := tgate.NewClient(tgSrv.URL, "1:mbt_test", nil)
	outbox := tgate.NewOutbox(tgClient, tgate.DefaultLimits, func() time.Time { return now }, nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go outbox.Run(ctx)

	b := &Bot{
		d: Deps{Backend: be, Client: tgClient, Outbox: outbox, Log: log, Now: func() time.Time { return now }, Go: func(f func()) { go f() }},
		x: &ext{set: set, log: log, e: Extras{Auto: autoDoc, Chats: chats, Users: users, Surveys: surveys}},
		answerSem: make(chan struct{}, 4),
	}

	b.autoTick(ctx)
	// Run a second tick immediately to verify idempotency (no duplicates).
	b.autoTick(ctx)
	time.Sleep(150 * time.Millisecond)

	tgMu.Lock()
	got101 := append([]string(nil), sentByChat[101]...)
	got102 := append([]string(nil), sentByChat[102]...)
	got201 := append([]string(nil), sentByChat[201]...)
	got202 := append([]string(nil), sentByChat[202]...)
	got203 := append([]string(nil), sentByChat[203]...)
	got301 := append([]string(nil), sentByChat[301]...)
	got302 := append([]string(nil), sentByChat[302]...)
	tgMu.Unlock()

	if len(got101) != 1 || !strings.Contains(got101[0], "HOT 83%") {
		t.Fatalf("expected 1 hot-trial message for tg 101 (~83%%), got %q", got101)
	}
	if len(got102) != 0 {
		t.Fatalf("tg 102 has active paid sub and must be skipped, got %q", got102)
	}
	if len(got201) != 1 || !strings.Contains(got201[0], "WINBACK7 Shine VPN") {
		t.Fatalf("expected 1 win-back message for tg 201, got %q", got201)
	}
	if len(got202) != 0 {
		t.Fatalf("tg 202 is expired trial and must skip paid win-back, got %q", got202)
	}
	if len(got203) != 0 {
		t.Fatalf("tg 203 has new active sub and must skip win-back, got %q", got203)
	}
	if len(got301) != 1 || !strings.Contains(got301[0], `"callback_data":"sv:3001:price"`) {
		t.Fatalf("expected 4-button survey for tg 301, got %q", got301)
	}
	if len(got302) != 0 {
		t.Fatalf("tg 302 has active paid sub and must skip survey, got %q", got302)
	}

	// Simulate tg 301 clicking "setup" option in survey.
	b.onSurveyAnswer(ctx, &tgate.CallbackQuery{
		ID:      "cb_sv_1",
		From:    tgate.User{ID: 301, FirstName: "Алексей"},
		Message: &tgate.Message{MessageID: 42, Chat: tgate.Chat{ID: 301, Type: "private"}},
		Data:    "sv:3001:setup",
	}, "3001:setup")
	time.Sleep(150 * time.Millisecond)

	sum := surveys.Summary(cfg.Survey)
	if sum.Sent != 1 || sum.Answered != 1 || sum.Options[1].Count != 1 {
		t.Fatalf("unexpected survey summary after click: %+v", sum)
	}
	tgMu.Lock()
	ed301 := append([]string(nil), editedByChat[301]...)
	tgMu.Unlock()
	if len(ed301) != 1 || !strings.Contains(ed301[0], `"callback_data":"kn:dg"`) {
		t.Fatalf("expected survey follow-up edit with diagnose CTA, got %q", ed301)
	}
	be.mu.Lock()
	alerts := append([]string(nil), be.alerts...)
	be.mu.Unlock()
	if len(alerts) != 1 || !strings.Contains(alerts[0], "Не получилось настроить") {
		t.Fatalf("expected admin alert on survey answer, got %q", alerts)
	}
}

func TestReferralGoalMilestoneAwardAndProgressBar(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	exp := now.Add(20 * 24 * time.Hour)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_ = json.NewEncoder(w).Encode(map[string]any{"token": "mat_ok", "expires_in": 900, "addon_api": "3.0", "ui_bundle": map[string]any{"have": true}})
		case "/api/v1/tariffs":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "name": "Shine VPN"}})
		case "/api/v1/users":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{{
					"id": 501, "name": "InviterSub", "state": "active", "source": "bot",
					"tariff_id": 1, "tg_id": 100, "account": "acc_100", "expires_at": exp.Format(time.RFC3339),
				}},
			})
		}
	}))
	defer apiSrv.Close()

	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":1}}`))
	}))
	defer tgSrv.Close()

	v3c := v3.NewClient(v3.Config{APIURL: apiSrv.URL, BootstrapRaw: "mab_test"})
	_, _ = v3c.Handshake(context.Background())
	users := plus.NewUsers(v3c, log)
	refs := plus.NewReferrals(nil, log, func() time.Time { return now })
	refs.CodeFor(100, "acc_100")
	refs.Bind(201, 100, now.Unix())
	refs.Bind(202, 100, now.Unix())

	set := plus.NewStore(nil, log)
	cfg := plus.Default()
	cfg.Referral.Enabled = true
	cfg.Referral.BotUsername = "shinevpnrobot"
	cfg.Referral.RewardMode = "days"
	cfg.Referral.RewardDays = 7
	cfg.Referral.GoalEnabled = true
	cfg.Referral.GoalTarget = 2
	cfg.Referral.GoalRewardDays = 30
	cfg.Referral.ShareText = "Попробуй {brand} — получишь {friend_bonus}!"
	cfg.Referral.FriendBonusDays = 3
	set.Use(cfg)

	granter := &fakeRefGranter{scopes: map[string]bool{"users:grant": true}, accounts: map[int64]string{100: "acc_100"}}
	tgClient := tgate.NewClient(tgSrv.URL, "1:mbt_test", nil)
	outbox := tgate.NewOutbox(tgClient, tgate.DefaultLimits, func() time.Time { return now }, nil, nil)
	b := &Bot{
		d: Deps{Backend: granter, Client: tgClient, Outbox: outbox, Log: log, Now: func() time.Time { return now }},
		x: &ext{set: set, log: log, e: Extras{Users: users, Referrals: refs}},
	}

	// Friend 1 pays -> +7d inviter, +3d friend; progress is 1/2 (no goal bonus yet).
	b.processReferralReward(context.Background(), 101, 201, events.Payment{Kind: "new", Amount: 17900, Currency: "RUB"}, db.User{ID: 601}, 30)
	text, kb := b.referralScreen(context.Background(), Config{Lang: "ru"}, &ru, 100, "")
	if !strings.Contains(text, "▰▱ 1/2") {
		t.Fatalf("referralScreen missing goal progress bar 1/2: %s", text)
	}
	if kb == nil || len(kb.InlineKeyboard) == 0 || !strings.Contains(kb.InlineKeyboard[0][0].URL, "Shine+VPN") {
		t.Fatalf("expected ShareText variables rendered into share URL, got %+v", kb)
	}

	// Friend 2 pays -> +7d inviter + 30d goal bonus + 3d friend!
	b.processReferralReward(context.Background(), 102, 202, events.Payment{Kind: "new", Amount: 17900, Currency: "RUB"}, db.User{ID: 602}, 30)
	var invDays int64
	for _, e := range granter.extends {
		if e.userID == 501 {
			invDays += e.days
		}
	}
	if invDays != 44 { // 7 + 7 + 30 goal bonus
		t.Fatalf("expected inviter total 44 days (7+7+30 goal), got %d (%+v)", invDays, granter.extends)
	}
	prof := refs.Profile(100)
	if prof.GoalClaims != 1 || prof.EarnedDays != 44 {
		t.Fatalf("unexpected profile after goal completion: %+v", prof)
	}
}

func jsonNumberStr(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
