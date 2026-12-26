package plus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mikanbot/internal/plus/plustest"
)

func TestUTMCRUDValidationAndSorting(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, kvSrv := plustest.NewKV("tok")
	defer kvSrv.Close()
	kv := NewKV(kvSrv.URL+"/api/v1/addon", "tok", kvSrv.Client())

	utm := NewUTM(kv, log, func() time.Time { return now })
	if err := utm.Load(context.Background()); err != nil {
		t.Fatalf("initial Load: %v", err)
	}
	if !utm.Loaded() {
		t.Fatal("expected Loaded() == true")
	}
	if got := utm.List(); got == nil || len(got) != 0 {
		t.Fatalf("empty List() = %#v, want non-nil empty slice", got)
	}

	// Validation errors must return *FieldError on the right field.
	badCases := []struct {
		name  string
		camp  UTMCampaign
		field string
	}{
		{"empty code", UTMCampaign{Code: ""}, "code"},
		{"only ad_ prefix", UTMCampaign{Code: "ad_"}, "code"},
		{"too short code", UTMCampaign{Code: "a"}, "code"},
		{"leading dash", UTMCampaign{Code: "-bad"}, "code"},
		{"spaces in code", UTMCampaign{Code: "bad code"}, "code"},
		{"non-ascii code", UTMCampaign{Code: "метка"}, "code"},
		{"too long code", UTMCampaign{Code: strings.Repeat("a", 33)}, "code"},
		{"negative budget", UTMCampaign{Code: "ok_code", BudgetRub: -1}, "budget_rub"},
		{"huge budget", UTMCampaign{Code: "ok_code", BudgetRub: 100000001}, "budget_rub"},
		{"long name", UTMCampaign{Code: "ok_code", Name: strings.Repeat("а", 81)}, "name"},
		{"long note", UTMCampaign{Code: "ok_code", Note: strings.Repeat("б", 301)}, "note"},
	}
	for _, tc := range badCases {
		_, err := utm.Upsert(context.Background(), tc.camp)
		var fe *FieldError
		if !errors.As(err, &fe) || fe.Field != tc.field {
			t.Fatalf("%s: got err=%v, want FieldError(%q)", tc.name, err, tc.field)
		}
	}

	// Leading "ad_" is stripped case-insensitively during Upsert, RecordClick, and Delete.
	c1, err := utm.Upsert(context.Background(), UTMCampaign{
		Code:      "  AD_TG_Tech ",
		Name:      "  Канал IT News  ",
		Note:      "  Пост 24/48  ",
		BudgetRub: 800,
		CreatedAt: now.Add(-2 * time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("Upsert tg_tech: %v", err)
	}
	if c1.Code != "tg_tech" || c1.Name != "Канал IT News" || c1.Note != "Пост 24/48" || c1.BudgetRub != 800 {
		t.Fatalf("unexpected c1: %+v", c1)
	}

	_, err = utm.Upsert(context.Background(), UTMCampaign{
		Code:      "b_same",
		Name:      "B",
		CreatedAt: now.Unix(),
	})
	if err != nil {
		t.Fatalf("Upsert b_same: %v", err)
	}
	_, err = utm.Upsert(context.Background(), UTMCampaign{
		Code:      "a_same",
		Name:      "A",
		CreatedAt: now.Unix(),
	})
	if err != nil {
		t.Fatalf("Upsert a_same: %v", err)
	}

	// Record funnel stats on tg_tech using ad_ prefix, then update metadata and ensure counters stay intact.
	if !utm.RecordClick(1001, "ad_tg_tech", now.Unix()) {
		t.Fatal("RecordClick 1001 with ad_ prefix failed")
	}
	utm.RecordTrial(1001)
	utm.RecordPayment("tx:1", 1001, 29900, "RUB", now.Unix())

	// Also attribute a user to b_same to verify Delete cleans up orphaned Users.
	if !utm.RecordClick(2002, "b_same", now.Unix()) {
		t.Fatal("RecordClick 2002 failed")
	}

	updated, err := utm.Upsert(context.Background(), UTMCampaign{
		Code:      "tg_tech",
		Name:      "IT News (обновлено)",
		Note:      "Новая заметка",
		BudgetRub: 1200,
	})
	if err != nil {
		t.Fatalf("Upsert update tg_tech: %v", err)
	}
	if updated.Clicks != 1 || updated.Trials != 1 || updated.Buyers != 1 || updated.Payments != 1 || updated.RevenueMinor != 29900 {
		t.Fatalf("Upsert lost funnel counters: %+v", updated)
	}
	if updated.Name != "IT News (обновлено)" || updated.BudgetRub != 1200 {
		t.Fatalf("Upsert did not update metadata: %+v", updated)
	}

	// List must be sorted by CreatedAt desc, then Code asc.
	list := utm.List()
	if len(list) != 3 || list[0].Code != "a_same" || list[1].Code != "b_same" || list[2].Code != "tg_tech" {
		t.Fatalf("unexpected list order: %+v", list)
	}

	// Delete removes campaign (supporting leading ad_), clears orphaned Users, and persists to KV.
	if err := utm.Delete(context.Background(), "AD_b_same"); err != nil {
		t.Fatalf("Delete b_same: %v", err)
	}
	reloaded := NewUTM(kv, log, func() time.Time { return now })
	if err := reloaded.Load(context.Background()); err != nil {
		t.Fatalf("reload after Delete: %v", err)
	}
	rlist := reloaded.List()
	if len(rlist) != 2 || rlist[0].Code != "a_same" || rlist[1].Code != "tg_tech" {
		t.Fatalf("reloaded list = %+v", rlist)
	}
	if rlist[1].Clicks != 1 || rlist[1].RevenueMinor != 29900 {
		t.Fatalf("reloaded counters mismatch: %+v", rlist[1])
	}
	// User 2002 was cleared with b_same and can now be attributed to a_same.
	if !reloaded.RecordClick(2002, "a_same", now.Unix()) {
		t.Fatal("expected user 2002 to be cleared after b_same deletion")
	}
}

func TestUTMFirstTouchUnknownSlugRejectionAndCurrencies(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	_, kvSrv := plustest.NewKV("tok")
	defer kvSrv.Close()
	kv := NewKV(kvSrv.URL+"/api/v1/addon", "tok", kvSrv.Client())

	utm := NewUTM(kv, log, func() time.Time { return now })
	_, _ = utm.Upsert(context.Background(), UTMCampaign{Code: "post_ny", Name: "Новогодний пост", BudgetRub: 500})
	_, _ = utm.Upsert(context.Background(), UTMCampaign{Code: "second_camp", Name: "Вторая кампания"})

	// Invalid clicks ignored.
	if utm.RecordClick(0, "post_ny", now.Unix()) {
		t.Fatal("tgID=0 must be ignored")
	}
	if utm.RecordClick(10, "bad code!", now.Unix()) {
		t.Fatal("invalid code must be ignored")
	}

	// Unknown campaign slug must be rejected (no unauthenticated campaign-slot DoS).
	if utm.RecordClick(102, "unknown_slug", now.Unix()) {
		t.Fatal("unknown campaign slug must be rejected")
	}
	if len(utm.List()) != 2 {
		t.Fatalf("unknown slug must not auto-create campaign, got %d campaigns", len(utm.List()))
	}

	// First-touch attribution: user 101 clicks post_ny, then tries to click second_camp -> must stay on post_ny.
	if !utm.RecordClick(101, "AD_POST_NY", now.Unix()) {
		t.Fatal("first click should succeed")
	}
	if utm.RecordClick(101, "second_camp", now.Unix()) {
		t.Fatal("second click from already-attributed user must be ignored")
	}

	// Registered second campaign accepts clicks from user 102.
	if !utm.RecordClick(102, "second_camp", now.Unix()) {
		t.Fatal("click on existing second_camp should succeed")
	}

	// Trial is counted once per user; unattributed user 999 ignored.
	utm.RecordTrial(101)
	utm.RecordTrial(101)
	utm.RecordTrial(999)

	// Tiny/test payments ignored (<=100 kopecks RUB, <2 Stars XTR, <=0 foreign).
	utm.RecordPayment("tx:tiny_rub", 101, 100, "RUB", now.Unix())
	utm.RecordPayment("tx:tiny_xtr", 101, 1, "XTR", now.Unix())
	utm.RecordPayment("tx:zero_usd", 102, 0, "USD", now.Unix())
	// Unattributed user payment ignored.
	utm.RecordPayment("tx:unattr", 999, 50000, "RUB", now.Unix())

	// Real payments: user 101 pays twice in RUB (with duplicate txKey) + once in Stars;
	// user 102 pays in USD/USDT (must count Buyers & Payments without polluting RUB RevenueMinor).
	utm.RecordPayment("tx:1", 101, 24900, "RUB", now.Unix())
	utm.RecordPayment("tx:1", 101, 24900, "RUB", now.Unix()) // duplicate txKey must be ignored
	utm.RecordPayment("tx:2", 101, 24900, "", now.Unix())    // empty currency defaults to RUB
	utm.RecordPayment("tx:3", 101, 150, "XTR", now.Unix())   // Stars payment
	utm.RecordPayment("tx:4", 102, 999, "USD", now.Unix())   // foreign currency: no RUB pollution
	utm.RecordPayment("tx:5", 102, 500, "USDT", now.Unix())  // second foreign payment by same buyer

	if err := utm.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	reloaded := NewUTM(kv, log, func() time.Time { return now })
	if err := reloaded.Load(context.Background()); err != nil {
		t.Fatalf("Load: %v", err)
	}

	sum := reloaded.Summary()
	if sum.Campaigns != 2 || sum.Clicks != 2 || sum.Trials != 1 || sum.Buyers != 2 || sum.Payments != 5 || sum.RevenueMinor != 49800 || sum.RevenueStars != 150 || sum.BudgetRub != 500 {
		t.Fatalf("unexpected Summary: %+v", sum)
	}

	byCode := map[string]UTMCampaign{}
	for _, c := range reloaded.List() {
		byCode[c.Code] = c
	}
	pny := byCode["post_ny"]
	if pny.Clicks != 1 || pny.Trials != 1 || pny.Buyers != 1 || pny.Payments != 3 || pny.RevenueMinor != 49800 || pny.RevenueStars != 150 {
		t.Fatalf("unexpected post_ny: %+v", pny)
	}
	sc := byCode["second_camp"]
	if sc.Clicks != 1 || sc.Trials != 0 || sc.Buyers != 1 || sc.Payments != 2 || sc.RevenueMinor != 0 || sc.RevenueStars != 0 {
		t.Fatalf("unexpected second_camp (foreign currency should not pollute RUB RevenueMinor): %+v", sc)
	}
}

func TestUTMUpsertFailureLeavesMemoryUntouchedAndCASConflict(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	var failPut atomic.Bool
	var sawIfAbsent atomic.Bool
	memKV, kvSrv := plustest.NewKV("tok")
	defer kvSrv.Close()

	wrapper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			if r.URL.Query().Get("if_absent") == "1" {
				sawIfAbsent.Store(true)
			}
			if failPut.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("kv boom"))
				return
			}
		}
		memKV.ServeHTTP(w, r)
	}))
	defer wrapper.Close()

	kv := NewKV(wrapper.URL+"/api/v1/addon", "tok", wrapper.Client())
	utm := NewUTM(kv, log, func() time.Time { return now })
	if err := utm.Load(context.Background()); err != nil {
		t.Fatalf("initial Load: %v", err)
	}

	// First Upsert succeeds and MUST use if_absent=1 (not unconditional ver=0).
	if _, err := utm.Upsert(context.Background(), UTMCampaign{Code: "camp1", Name: "Orig", Note: "keep", BudgetRub: 300}); err != nil {
		t.Fatalf("first Upsert: %v", err)
	}
	if !sawIfAbsent.Load() {
		t.Fatal("expected first Put after ErrNotFound to use if_absent=1")
	}

	// Now fail KV Put: Upsert of a new campaign AND edit of camp1 must NOT mutate in-memory state.
	failPut.Store(true)
	if _, err := utm.Upsert(context.Background(), UTMCampaign{Code: "camp2", Name: "Ghost"}); err == nil {
		t.Fatal("expected error when KV Put fails")
	}
	if _, err := utm.Upsert(context.Background(), UTMCampaign{Code: "camp1", Name: "Mutated", BudgetRub: 999}); err == nil {
		t.Fatal("expected error when KV Put fails on update")
	}
	if err := utm.Delete(context.Background(), "camp1"); err == nil {
		t.Fatal("expected error when KV Put fails on Delete")
	}
	list := utm.List()
	if len(list) != 1 || list[0].Code != "camp1" || list[0].Name != "Orig" || list[0].BudgetRub != 300 {
		t.Fatalf("failed Upsert/Delete mutated memory: %+v", list)
	}

	// Re-enable KV Put and simulate external concurrent modification (CAS conflict).
	failPut.Store(false)
	other := NewUTM(kv, log, func() time.Time { return now })
	if _, err := other.Upsert(context.Background(), UTMCampaign{Code: "camp_remote", Name: "Remote"}); err != nil {
		t.Fatalf("remote Upsert: %v", err)
	}
	// utm now holds stale ver; Upsert must reload on ErrConflict and re-apply admin's edit cleanly.
	updated, err := utm.Upsert(context.Background(), UTMCampaign{Code: "camp1", Name: "Updated", Note: "", BudgetRub: 0})
	if err != nil {
		t.Fatalf("Upsert after conflict: %v", err)
	}
	if updated.Name != "Updated" || updated.Note != "" || updated.BudgetRub != 0 {
		t.Fatalf("unexpected updated campaign after conflict: %+v", updated)
	}
	if got := utm.List(); len(got) != 2 {
		t.Fatalf("expected both camp1 and camp_remote after conflict merge, got %+v", got)
	}
}

func TestUTMMaxUsersEvictionAndMergeSemantics(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	utm := NewUTM(nil, log, func() time.Time { return now })
	_, _ = utm.Upsert(context.Background(), UTMCampaign{Code: "camp1", Name: "Camp 1"})

	// Insert maxUTMUsers users: user 1 is oldest and PAID, user 2 is oldest NON-PAID.
	base := now.Unix()
	for i := int64(1); i <= maxUTMUsers; i++ {
		if !utm.RecordClick(i, "camp1", base+i) {
			t.Fatalf("RecordClick(%d) failed", i)
		}
	}
	utm.RecordPayment("tx:u1", 1, 29900, "RUB", base+1000)

	// Next click exceeds maxUTMUsers -> must evict oldest NON-PAID (user 2), keeping paid user 1!
	if !utm.RecordClick(maxUTMUsers+1, "camp1", base+maxUTMUsers+1) {
		t.Fatal("RecordClick beyond cap failed")
	}
	utm.mu.Lock()
	_, hasU1 := utm.st.Users[1]
	_, hasU2 := utm.st.Users[2]
	_, hasNew := utm.st.Users[maxUTMUsers+1]
	userCount := len(utm.st.Users)
	utm.mu.Unlock()
	if userCount != maxUTMUsers {
		t.Fatalf("len(Users) = %d, want %d", userCount, maxUTMUsers)
	}
	if !hasU1 {
		t.Fatal("paid user 1 should not be evicted while non-paid users exist")
	}
	if hasU2 {
		t.Fatal("oldest non-paid user 2 should have been evicted first")
	}
	if !hasNew {
		t.Fatal("newly inserted user missing")
	}

	// Now test when ALL users are paid: oldest overall must be evicted.
	utmPaid := NewUTM(nil, log, func() time.Time { return now })
	_, _ = utmPaid.Upsert(context.Background(), UTMCampaign{Code: "camp1", Name: "Camp 1"})
	for i := int64(1); i <= maxUTMUsers; i++ {
		utmPaid.RecordClick(i, "camp1", base+i)
		utmPaid.RecordPayment(fmt.Sprintf("tx:%d", i), i, 29900, "RUB", base+i)
	}
	utmPaid.RecordClick(maxUTMUsers+1, "camp1", base+maxUTMUsers+1)
	utmPaid.mu.Lock()
	_, hasPaid1 := utmPaid.st.Users[1]
	_, hasPaid2 := utmPaid.st.Users[2]
	utmPaid.mu.Unlock()
	if hasPaid1 || !hasPaid2 {
		t.Fatalf("when all users are paid, oldest user 1 must be evicted (has1=%v, has2=%v)", hasPaid1, hasPaid2)
	}

	// Verify mergeUTM: does not resurrect cleared Note/BudgetRub, and preserves earliest At for Users.
	dst := utmState{
		Campaigns: map[string]*UTMCampaign{
			"c1": {Code: "c1", Name: "Local", Note: "", BudgetRub: 0, Clicks: 5, CreatedAt: 100},
		},
		Users: map[int64]*UTMAttribution{
			10: {Code: "later_camp", At: 200, Trialed: true},
			20: {Code: "early_local", At: 50},
		},
		RecordedTx: map[string]int64{},
	}
	remote := utmState{
		Campaigns: map[string]*UTMCampaign{
			"c1": {Code: "c1", Name: "OldRemote", Note: "resurrected?", BudgetRub: 999, Clicks: 3, CreatedAt: 90},
		},
		Users: map[int64]*UTMAttribution{
			10: {Code: "first_touch", At: 100, Paid: true},
			20: {Code: "later_remote", At: 150, Trialed: true},
		},
		RecordedTx: map[string]int64{},
	}
	mergeUTM(&dst, &remote)
	if dst.Campaigns["c1"].Note != "" || dst.Campaigns["c1"].BudgetRub != 0 {
		t.Fatalf("mergeUTM resurrected cleared Note/BudgetRub: %+v", dst.Campaigns["c1"])
	}
	if dst.Users[10].Code != "first_touch" || dst.Users[10].At != 100 || !dst.Users[10].Trialed || !dst.Users[10].Paid {
		t.Fatalf("mergeUTM did not keep earliest At for user 10: %+v", dst.Users[10])
	}
	if dst.Users[20].Code != "early_local" || dst.Users[20].At != 50 || !dst.Users[20].Trialed {
		t.Fatalf("mergeUTM did not keep earliest At for user 20: %+v", dst.Users[20])
	}
}

func TestUTMFlushPermanent413ClearsDirty(t *testing.T) {
	now := time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	var puts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			puts.Add(1)
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write([]byte("too large"))
		}
	}))
	defer srv.Close()

	kv := NewKV(srv.URL+"/api/v1/addon", "tok", srv.Client())
	utm := NewUTM(kv, log, func() time.Time { return now })
	if err := utm.Load(context.Background()); err != nil {
		t.Fatalf("Load: %v", err)
	}
	// Seed a campaign + click directly so Flush has dirty state to push.
	utm.mu.Lock()
	utm.st.Campaigns["c1"] = &UTMCampaign{Code: "c1", Name: "C1", CreatedAt: now.Unix()}
	utm.st.Users[1] = &UTMAttribution{Code: "c1", At: now.Unix()}
	utm.dirty = true
	utm.mu.Unlock()

	if err := utm.Flush(context.Background()); err == nil {
		t.Fatal("expected permanent 413 error on first Flush")
	}
	before := puts.Load()
	// Second Flush must NOT hammer KV again because dirty was cleared.
	if err := utm.Flush(context.Background()); err != nil {
		t.Fatalf("second Flush after permanent error should be no-op, got %v", err)
	}
	if puts.Load() != before {
		t.Fatalf("expected 0 extra puts after permanent 413, got %d -> %d", before, puts.Load())
	}

	// Verify pruneToFitLocked trims payload under maxUTMBytes when oversized.
	utmBig := NewUTM(nil, log, func() time.Time { return now })
	bigNote := strings.Repeat("а", maxUTMNote) // 600 UTF-8 bytes per campaign
	for i := 0; i < maxUTMCampaigns; i++ {
		code := fmt.Sprintf("camp_%02d", i)
		utmBig.st.Campaigns[code] = &UTMCampaign{
			Code:      code,
			Name:      strings.Repeat("б", maxUTMName),
			Note:      bigNote,
			CreatedAt: now.Unix() + int64(i),
		}
	}
	for i := int64(1); i <= maxUTMUsers; i++ {
		utmBig.st.Users[i] = &UTMAttribution{Code: "camp_00", At: now.Unix() + i}
	}
	for i := 0; i < maxUTMTx; i++ {
		utmBig.st.RecordedTx[fmt.Sprintf("p:%d:renew:29900:%d", i, i)] = now.Unix() + int64(i)
	}
	utmBig.mu.Lock()
	raw, err := utmBig.pruneToFitLocked()
	utmBig.mu.Unlock()
	if err != nil {
		t.Fatalf("pruneToFitLocked: %v", err)
	}
	if len(raw) > maxUTMBytes {
		t.Fatalf("pruneToFitLocked produced %d bytes > %d", len(raw), maxUTMBytes)
	}
	var decoded utmState
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("pruned JSON invalid: %v", err)
	}
}
