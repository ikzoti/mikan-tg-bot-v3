package plus

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"mikanbot/internal/plus/plustest"
)

func TestSubTrafficPercentAndSourceHelpers(t *testing.T) {
	lim10G := int64(10 << 30)
	trial := Sub{ID: 1, State: "active", Source: "trial", TrafficLimit: &lim10G, UsedBytes: 8 << 30}
	if !trial.IsTrial() || trial.IsPaid() {
		t.Fatalf("trial helper mismatch: IsTrial=%v IsPaid=%v", trial.IsTrial(), trial.IsPaid())
	}
	pct, ok := trial.TrafficPercent()
	if !ok || pct != 80 {
		t.Fatalf("trial TrafficPercent = (%d, %v), want (80, true)", pct, ok)
	}

	// Extra packages increase effective limit.
	trial.TrafficExtra = 10 << 30
	pct, ok = trial.TrafficPercent()
	if !ok || pct != 40 {
		t.Fatalf("with extra package TrafficPercent = (%d, %v), want (40, true)", pct, ok)
	}

	// Unlimited subscription reports ok=false.
	unlim := Sub{ID: 2, State: "active", Source: "bot", UsedBytes: 50 << 30}
	if unlim.IsTrial() || !unlim.IsPaid() {
		t.Fatalf("paid helper mismatch: IsTrial=%v IsPaid=%v", unlim.IsTrial(), unlim.IsPaid())
	}
	if _, ok := unlim.TrafficPercent(); ok {
		t.Fatal("unlimited subscription should return TrafficPercent ok=false")
	}

	free := Sub{ID: 3, State: "active", Source: "free"}
	if free.IsTrial() || free.IsPaid() {
		t.Fatalf("free sub should be neither trial nor paid: %+v", free)
	}
}

func TestAutoTrafficPctAndWinbackValidation(t *testing.T) {
	a := Auto{Rules: []Rule{{
		ID:           "hot1",
		Name:         "Hot trial",
		On:           true,
		Trigger:      "traffic_pct",
		Threshold:    85,
		Audience:     "trial",
		OnlyNoActive: true,
		Message:      Message{Text: "85% used"},
	}, {
		ID:           "wb7",
		Name:         "Win-back +7d",
		On:           true,
		Trigger:      "after_end",
		Delay:        10080,
		Audience:     "paid",
		OnlyNoActive: true,
		Message:      Message{Text: "Come back"},
	}}}
	a.Normalize()
	if err := a.Valid(); err != nil {
		t.Fatalf("valid v3.3 rules rejected: %v", err)
	}

	// Threshold out of bounds fails validation.
	bad := Auto{Rules: []Rule{{
		ID: "hot2", Name: "Bad", On: true, Trigger: "traffic_pct", Threshold: 120,
		Message: Message{Text: "hi"},
	}}}
	if err := bad.Valid(); err == nil {
		t.Fatal("expected threshold=120 to fail validation")
	}
}

func TestReferralGoalProgressAndValidation(t *testing.T) {
	rc := DefaultReferralConfig()
	rc.Enabled = true
	rc.GoalEnabled = true
	rc.GoalTarget = 3
	rc.GoalRewardDays = 30
	rc.Normalize()
	if err := rc.Valid(); err != nil {
		t.Fatalf("valid goal config rejected: %v", err)
	}

	// Non-repeatable goal: 0->1->2->3 (completed), step 1 due once.
	cur, tgt, left, done := GoalProgress(rc, RefProfile{Paid: 2})
	if cur != 2 || tgt != 3 || left != 1 || done {
		t.Fatalf("GoalProgress(2/3) = (%d,%d,%d,%v)", cur, tgt, left, done)
	}
	if step, due := NextGoalStep(rc, RefProfile{Paid: 2}); due || step != 0 {
		t.Fatalf("NextGoalStep(2/3) should not be due, got (%d,%v)", step, due)
	}
	if step, due := NextGoalStep(rc, RefProfile{Paid: 3, GoalClaims: 0}); !due || step != 1 {
		t.Fatalf("NextGoalStep(3/3) = (%d,%v), want (1,true)", step, due)
	}
	if step, due := NextGoalStep(rc, RefProfile{Paid: 6, GoalClaims: 1}); due || step != 0 {
		t.Fatalf("non-repeatable goal must not trigger step 2, got (%d,%v)", step, due)
	}

	// Repeatable goal triggers at 3, 6, 9...
	rc.GoalRepeatable = true
	cur, tgt, left, done = GoalProgress(rc, RefProfile{Paid: 4})
	if cur != 1 || tgt != 3 || left != 2 || done {
		t.Fatalf("repeatable GoalProgress(4) = (%d,%d,%d,%v), want (1,3,2,false)", cur, tgt, left, done)
	}
	if step, due := NextGoalStep(rc, RefProfile{Paid: 6, GoalClaims: 1}); !due || step != 2 {
		t.Fatalf("repeatable NextGoalStep(6) = (%d,%v), want (2,true)", step, due)
	}

	// Enabled goal with 0 reward fails validation.
	rc.GoalRewardDays = 0
	if err := rc.Valid(); err == nil {
		t.Fatal("expected enabled days goal with 0 reward_days to fail validation")
	}
}

func TestSurveysConfigStoreAndSummary(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, kvSrv := plustest.NewKV("tok")
	defer kvSrv.Close()
	kv := NewKV(kvSrv.URL+"/api/v1/addon", "tok", kvSrv.Client())

	cfg := DefaultSurveyConfig()
	cfg.Enabled = true
	cfg.Normalize()
	if err := cfg.Valid(); err != nil {
		t.Fatalf("default survey config invalid: %v", err)
	}
	if len(cfg.Options) != 4 || cfg.DelayHours != 48 {
		t.Fatalf("unexpected default survey config: delay=%d opts=%d", cfg.DelayHours, len(cfg.Options))
	}

	sv := NewSurveys(kv, log, func() time.Time { return now })
	if !sv.MarkSent(101, 5001, now.Unix()) {
		t.Fatal("first MarkSent should succeed")
	}
	if sv.MarkSent(101, 5001, now.Unix()) {
		t.Fatal("duplicate MarkSent should return false")
	}
	if !sv.WasSent(101) {
		t.Fatal("WasSent(101) = false, want true")
	}
	if !sv.RecordAnswer(101, 5001, "Иван", "price", "💸 Дороговато", now.Unix()) {
		t.Fatal("first RecordAnswer should succeed")
	}
	if sv.RecordAnswer(101, 5001, "Иван", "setup", "⚙️ Не получилось настроить", now.Unix()) {
		t.Fatal("duplicate RecordAnswer for same subID must be rejected")
	}

	if err := sv.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	reloaded := NewSurveys(kv, log, func() time.Time { return now })
	if err := reloaded.Load(context.Background()); err != nil {
		t.Fatalf("Load: %v", err)
	}
	sum := reloaded.Summary(cfg)
	if sum.Sent != 1 || sum.Answered != 1 || len(sum.Recent) != 1 || sum.Options[0].Count != 1 {
		t.Fatalf("unexpected reloaded survey summary: %+v", sum)
	}

	// Reset clears counts & recent but preserves Sent dedup map.
	if err := reloaded.Reset(context.Background()); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	sum2 := reloaded.Summary(cfg)
	if sum2.Sent != 0 || sum2.Answered != 0 || len(sum2.Recent) != 0 {
		t.Fatalf("expected cleared counts after Reset, got %+v", sum2)
	}
	if !reloaded.WasSent(101) {
		t.Fatal("Reset must preserve Sent dedup keys so users are not re-surveyed")
	}
}
