package plus

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mikanbot/internal/plus/plustest"
	"mikanbot/internal/v3"
)

func TestAuditPlusFixes_ReferralZeroPreservationCyclesAndCorruptKV(t *testing.T) {
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	kvMem, kvSrv := plustest.NewKV("tok")
	defer kvSrv.Close()
	kv := NewKV(kvSrv.URL+"/api/v1/addon", "tok", kvSrv.Client())

	// C16: Saving explicit 0 values in ReferralConfig survives KV save/reload.
	st := NewStore(kv, log)
	if err := st.Load(context.Background()); err != nil {
		t.Fatalf("Store.Load: %v", err)
	}
	cfg := Default()
	cfg.Referral.Enabled = true
	cfg.Referral.RewardDays = 0
	cfg.Referral.BalanceRub = 0
	cfg.Referral.MinAmountRub = 0
	if _, err := st.Save(context.Background(), cfg); err != nil {
		t.Fatalf("Store.Save: %v", err)
	}
	st2 := NewStore(kv, log)
	if err := st2.Load(context.Background()); err != nil {
		t.Fatalf("Store.Load 2: %v", err)
	}
	gotRef := st2.Get().Referral
	if gotRef.RewardDays != 0 || gotRef.BalanceRub != 0 || gotRef.MinAmountRub != 0 {
		t.Fatalf("zero values reverted on reload: %+v", gotRef)
	}

	// C42 backend guard: enabled percent mode with balance_percent=0 fails validation.
	badPct := DefaultReferralConfig()
	badPct.Enabled = true
	badPct.RewardMode = "balance"
	badPct.BalanceKind = "percent"
	badPct.BalancePercent = 0
	if err := badPct.Valid(); err == nil {
		t.Fatal("expected balance_kind=percent with balance_percent=0 to fail validation")
	}

	// C19: Mutual A <-> B and cyclic A -> B -> C -> A referral bindings are blocked.
	refs := NewReferrals(kv, log, func() time.Time { return now })
	if !refs.Bind(200, 100, now.Unix()) {
		t.Fatal("A->B bind should succeed")
	}
	if refs.Bind(100, 200, now.Unix()) {
		t.Fatal("mutual B->A bind must be rejected")
	}
	if !refs.Bind(300, 200, now.Unix()) {
		t.Fatal("B->C bind should succeed")
	}
	if refs.Bind(100, 300, now.Unix()) {
		t.Fatal("cyclic C->A bind must be rejected")
	}

	// C22: Corrupt KV JSON degrades cleanly and sets Loaded=true instead of deadlocking waitReady.
	_, _ = kv.Put(context.Background(), referralsKey, []byte("{corrupt-json"), 0, 0)
	corruptRefs := NewReferrals(kv, log, func() time.Time { return now })
	if err := corruptRefs.Load(context.Background()); err != nil || !corruptRefs.Loaded() {
		t.Fatalf("corrupt referrals KV must degrade gracefully: err=%v loaded=%v", err, corruptRefs.Loaded())
	}
	_ = kvMem
}

func TestAuditPlusFixes_SurveyOwnershipAndResetNoResurrect(t *testing.T) {
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, kvSrv := plustest.NewKV("tok")
	defer kvSrv.Close()
	kv := NewKV(kvSrv.URL+"/api/v1/addon", "tok", kvSrv.Client())

	sv := NewSurveys(kv, log, func() time.Time { return now })
	if err := sv.Load(context.Background()); err != nil {
		t.Fatalf("Load: %v", err)
	}
	// C33: Unsent subID and wrong-owner subID must be rejected.
	if sv.RecordAnswer(999, 5001, "Attacker", "price", "Price", now.Unix()) {
		t.Fatal("unsent subID must be rejected")
	}
	if !sv.MarkSent(101, 5001, now.Unix()) {
		t.Fatal("MarkSent failed")
	}
	if sv.RecordAnswer(101, 9999, "OtherUser", "price", "Price", now.Unix()) {
		t.Fatal("cross-user vote hijacking must be rejected")
	}
	if !sv.RecordAnswer(101, 5001, "Owner", "price", "Price", now.Unix()) {
		t.Fatal("owner vote should succeed")
	}
	if err := sv.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	// C18: Reset clears counts even if KV version bumped concurrently.
	raw, ver, _ := kv.Get(context.Background(), surveysKey)
	_, _ = kv.Put(context.Background(), surveysKey, raw, ver, 0) // bump remote version to force ErrConflict in Reset
	if err := sv.Reset(context.Background()); err != nil {
		t.Fatalf("Reset across CAS conflict: %v", err)
	}
	reloaded := NewSurveys(kv, log, func() time.Time { return now })
	_ = reloaded.Load(context.Background())
	sum := reloaded.Summary(DefaultSurveyConfig())
	if sum.Sent != 0 || sum.Answered != 0 || len(sum.Recent) != 0 {
		t.Fatalf("Reset resurrected old stats: %+v", sum)
	}
	if !reloaded.WasSent(101) {
		t.Fatal("Reset must preserve Sent dedup map")
	}
}

func TestAuditPlusFixes_ChatsSeenPreSeededAndAutoBeforeEndOnlyNoActive(t *testing.T) {
	now := time.Date(2027, 2, 1, 12, 0, 0, 0, time.UTC)
	chats := NewChats(nil, nil, func() time.Time { return now })
	chats.Seed([]int64{42})
	chats.Seen(42, "Alice", true)
	ch, ok := chats.Get(42)
	if !ok || ch.First == 0 || !ch.Start {
		t.Fatalf("C23: pre-seeded chat Seen(start=true) lost Start flag: %+v", ch)
	}

	a := Auto{Rules: []Rule{{
		ID: "r1", On: true, Trigger: "before_end", Delay: 60, OnlyNoActive: true,
		Message: Message{Text: "hi"},
	}}}
	a.Normalize()
	if a.Rules[0].OnlyNoActive {
		t.Fatal("C39: Normalize must clear OnlyNoActive on before_end")
	}
	// Ensure JSON marshal of ReferralConfig never omits zero RewardDays/BalanceRub/MinAmountRub.
	rc := DefaultReferralConfig()
	rc.RewardDays, rc.BalanceRub, rc.MinAmountRub = 0, 0, 0
	b, _ := json.Marshal(rc)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	for _, k := range []string{"reward_days", "balance_rub", "min_amount_rub"} {
		if _, present := m[k]; !present {
			t.Fatalf("C16: zero field %q omitted from JSON: %s", k, string(b))
		}
	}
}

func TestKV_PathEscapesSlashKeys(t *testing.T) {
	var gotRaw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRaw = r.URL.EscapedPath()
		w.Header().Set("ETag", `"1"`)
		_, _ = w.Write([]byte(`{"version":1}`))
	}))
	defer srv.Close()

	kv := NewKV(srv.URL+"/api/v1/addon", "tok", srv.Client())
	if _, err := kv.Put(context.Background(), "chats/33", []byte(`{}`), -1, 0); err != nil {
		t.Fatalf("Put chats/33 failed: %v", err)
	}
	if gotRaw != "/api/v1/addon/kv/chats%2F33" {
		t.Fatalf("expected escaped slash path /api/v1/addon/kv/chats%%2F33, got %q", gotRaw)
	}
}

func TestUsers_ResolvesMikanV3AccountHandleViaChats(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/addon/session":
			_, _ = w.Write([]byte(`{"token":"mat_acc","expires_in":900,"addon_api":"3.0","ui_bundle":{"have":true}}`))
		case "/api/v1/tariffs":
			_, _ = w.Write([]byte(`{"items":[{"id":1,"name":"Пробный"}]}`))
		case "/api/v1/users":
			// Real Mikan v3 omits tg_id on list and returns opaque "account" handle instead.
			_, _ = w.Write([]byte(`{"items":[{"id":42,"name":"Sub","state":"expired","tariff_id":1,"source":"trial","account":"acc_abc123"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cl := v3.NewClient(v3.Config{APIURL: srv.URL, BootstrapRaw: "mab_acc"})
	if _, err := cl.Handshake(context.Background()); err != nil {
		t.Fatal(err)
	}
	chats := NewChats(nil, log, time.Now)
	chats.BindAccount(9065667379, "acc_abc123")

	users := NewUsers(cl, log)
	users.SetAccountResolver(chats.TgOfAccount, chats.AccountOfTg)
	if err := users.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	byTg, _, err := users.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if subs := byTg[9065667379]; len(subs) != 1 || subs[0].ID != 42 || subs[0].TgID == nil || *subs[0].TgID != 9065667379 {
		t.Fatalf("Snapshot did not resolve acc_abc123 -> tg 9065667379: %+v", byTg)
	}
	fresh, err := users.FreshOfTg(context.Background(), 9065667379)
	if err != nil || len(fresh) != 1 || fresh[0].ID != 42 {
		t.Fatalf("FreshOfTg did not resolve acc_abc123: subs=%+v err=%v", fresh, err)
	}
}
