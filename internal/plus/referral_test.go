package plus

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"mikanbot/internal/plus/plustest"
)

func TestReferralConfigNormalizeAndValidate(t *testing.T) {
	rc := DefaultReferralConfig()
	if !rc.ShouldReviveExpired() {
		t.Fatal("default ReviveExpired should be true")
	}
	rc.BotUsername = " @shinevpnrobot "
	rc.RewardDays = 7
	rc.TermDays = map[string]int64{"90": 14, "365": 30, "bad": 5, "30": 0}
	rc.Normalize()
	if rc.BotUsername != "shinevpnrobot" {
		t.Fatalf("BotUsername = %q, want shinevpnrobot", rc.BotUsername)
	}
	if rc.DaysForTerm(30) != 7 || rc.DaysForTerm(90) != 14 || rc.DaysForTerm(365) != 30 {
		t.Fatalf("unexpected DaysForTerm: 30=%d 90=%d 365=%d", rc.DaysForTerm(30), rc.DaysForTerm(90), rc.DaysForTerm(365))
	}
	if err := rc.Valid(); err != nil {
		t.Fatalf("valid referral config rejected: %v", err)
	}

	rc.BalancePercent = 150
	if err := rc.Valid(); err == nil {
		t.Fatal("expected BalancePercent > 100 to fail validation")
	}
}

func TestReferralsLedgerAntifraudAndIdempotency(t *testing.T) {
	now := time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, kvSrv := plustest.NewKV("tok")
	defer kvSrv.Close()
	kv := NewKV(kvSrv.URL+"/api/v1/addon", "tok", kvSrv.Client())

	refs := NewReferrals(kv, log, func() time.Time { return now })
	code := refs.CodeFor(100, "acc_100")
	if len(code) != 8 {
		t.Fatalf("unexpected code %q", code)
	}
	if got, ok := refs.ResolveCode(code); !ok || got != 100 {
		t.Fatalf("ResolveCode(%q) = (%d, %v), want (100, true)", code, got, ok)
	}

	// Self-referral must fail.
	if refs.Bind(100, 100, now.Unix()) {
		t.Fatal("self-referral must be rejected")
	}
	// First bind succeeds; second bind to another inviter must fail.
	if !refs.Bind(200, 100, now.Unix()) {
		t.Fatal("first bind should succeed")
	}
	if refs.Bind(200, 300, now.Unix()) {
		t.Fatal("re-binding an already attributed user must be rejected")
	}

	// Claim & commit first reward.
	inv, first, ok := refs.ClaimReward("n:1", 200, 1, false)
	if !ok || inv != 100 || !first {
		t.Fatalf("ClaimReward #1 = (%d, %v, %v), want (100, true, true)", inv, first, ok)
	}
	// Concurrent duplicate claim must be rejected.
	if _, _, dup := refs.ClaimReward("n:1", 200, 1, false); dup {
		t.Fatal("in-flight duplicate claim must be rejected")
	}
	refs.CommitReward("n:1", 200, 100, 7, 0, now.Unix())

	// Same payment key after commit must be rejected.
	if _, _, dup := refs.ClaimReward("n:1", 200, 0, true); dup {
		t.Fatal("already rewarded payment key must be rejected")
	}
	// Renewal with allowRenew=false must be rejected.
	if _, _, ok := refs.ClaimReward("n:2", 200, 0, false); ok {
		t.Fatal("second payment with allowRenew=false must be rejected")
	}
	// MaxRewards=1 cap must block even with allowRenew=true.
	if _, _, ok := refs.ClaimReward("n:2", 200, 1, true); ok {
		t.Fatal("maxRewards=1 cap should block second reward")
	}
	// With allowRenew=true and no cap, renewal succeeds with isFirst=false.
	inv2, first2, ok2 := refs.ClaimReward("n:2", 200, 0, true)
	if !ok2 || inv2 != 100 || first2 {
		t.Fatalf("ClaimReward renewal = (%d, %v, %v), want (100, false, true)", inv2, first2, ok2)
	}
	refs.CommitReward("n:2", 200, 100, 14, 0, now.Unix())

	// Persist and reload from KV.
	if err := refs.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	reloaded := NewReferrals(kv, log, func() time.Time { return now })
	if err := reloaded.Load(context.Background()); err != nil {
		t.Fatalf("Load: %v", err)
	}
	sum := reloaded.Summary()
	prof := reloaded.Profile(100)
	if sum.Inviters != 1 || sum.Invited != 1 || sum.Paid != 1 || prof.Rewards != 2 || sum.EarnedDays != 21 {
		t.Fatalf("unexpected reloaded summary=%+v prof=%+v", sum, prof)
	}
}
