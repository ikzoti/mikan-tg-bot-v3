package plus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	utmKey          = "utm"
	maxUTMCampaigns = 60
	maxUTMUsers     = 450
	maxUTMTx        = 500
	maxUTMBytes     = 60 << 10
	maxUTMName      = 80
	maxUTMNote      = 300
	maxUTMBudgetRub = 100000000
)

var utmCodeRe = regexp.MustCompile("^[a-z0-9][a-z0-9_-]{1,31}$")

// NormalizeUTMCode trims, lowercases, and strips an optional leading "ad_" prefix.
func NormalizeUTMCode(raw string) string {
	code := strings.ToLower(strings.TrimSpace(raw))
	code = strings.TrimPrefix(code, "ad_")
	return strings.TrimSpace(code)
}

// UTMCampaign represents one advertising link (?start=ad_<code>) and its conversion funnel.
type UTMCampaign struct {
	Code         string `json:"code"`
	Name         string `json:"name"`
	Note         string `json:"note,omitempty"`
	BudgetRub    int64  `json:"budget_rub,omitempty"`
	CreatedAt    int64  `json:"created_at"`
	Clicks       int64  `json:"clicks,omitempty"`
	Trials       int64  `json:"trials,omitempty"`
	Buyers       int64  `json:"buyers,omitempty"`
	Payments     int64  `json:"payments,omitempty"`
	RevenueMinor int64  `json:"revenue_minor,omitempty"`
	RevenueStars int64  `json:"revenue_stars,omitempty"`
}

// UTMAttribution stores a Telegram user's immutable first-touch UTM source and milestones.
type UTMAttribution struct {
	Code    string `json:"code"`
	At      int64  `json:"at"`
	Trialed bool   `json:"trialed,omitempty"`
	Paid    bool   `json:"paid,omitempty"`
}

// UTMSummary aggregates performance across all UTM campaigns for the admin UI.
type UTMSummary struct {
	Campaigns    int   `json:"campaigns"`
	Clicks       int64 `json:"clicks"`
	Trials       int64 `json:"trials"`
	Buyers       int64 `json:"buyers"`
	Payments     int64 `json:"payments"`
	RevenueMinor int64 `json:"revenue_minor"`
	RevenueStars int64 `json:"revenue_stars"`
	BudgetRub    int64 `json:"budget_rub"`
}

type utmState struct {
	Campaigns  map[string]*UTMCampaign   `json:"campaigns"`
	Users      map[int64]*UTMAttribution `json:"users"`
	RecordedTx map[string]int64          `json:"recorded_tx,omitempty"`
}

// UTM tracks advertising deep-link clicks, trials, buyers, and revenue in panel KV.
type UTM struct {
	kv     *KV
	log    *slog.Logger
	now    func() time.Time
	loaded atomic.Bool

	writeMu sync.Mutex // serializes Load, Flush, Upsert, Delete (outer lock; never held inside mu)
	mu      sync.Mutex
	st      utmState
	ver     int64
	dirty   bool
	gen     uint64
}

func NewUTM(kv *KV, log *slog.Logger, now func() time.Time) *UTM {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if now == nil {
		now = time.Now
	}
	return &UTM{
		kv:  kv,
		log: log,
		now: now,
		st:  emptyUTMState(),
		ver: -1,
	}
}

func emptyUTMState() utmState {
	return utmState{
		Campaigns:  map[string]*UTMCampaign{},
		Users:      map[int64]*UTMAttribution{},
		RecordedTx: map[string]int64{},
	}
}

func cloneUTMState(src *utmState) utmState {
	dst := utmState{
		Campaigns:  make(map[string]*UTMCampaign, len(src.Campaigns)),
		Users:      make(map[int64]*UTMAttribution, len(src.Users)),
		RecordedTx: make(map[string]int64, len(src.RecordedTx)),
	}
	for k, c := range src.Campaigns {
		if c != nil {
			cp := *c
			dst.Campaigns[k] = &cp
		}
	}
	for tg, a := range src.Users {
		if a != nil {
			cp := *a
			dst.Users[tg] = &cp
		}
	}
	for k, ts := range src.RecordedTx {
		dst.RecordedTx[k] = ts
	}
	return dst
}

func (u *UTM) Loaded() bool { return u.loaded.Load() }

func (u *UTM) Load(ctx context.Context) error {
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	return u.loadLocked(ctx)
}

func (u *UTM) loadLocked(ctx context.Context) error {
	if u.kv == nil {
		u.loaded.Store(true)
		return nil
	}
	raw, ver, err := u.kv.Get(ctx, utmKey)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	notFound := errors.Is(err, ErrNotFound)
	st := emptyUTMState()
	if !notFound && len(raw) > 0 {
		if jErr := json.Unmarshal(raw, &st); jErr != nil {
			u.log.Error("utm: corrupt KV json, continuing in degraded mode", "err", jErr)
			u.mu.Lock()
			if ver > 0 && ver > u.ver {
				u.ver = ver
			}
			u.mu.Unlock()
			u.loaded.Store(true)
			return nil
		}
		if st.Campaigns == nil {
			st.Campaigns = map[string]*UTMCampaign{}
		}
		if st.Users == nil {
			st.Users = map[int64]*UTMAttribution{}
		}
		if st.RecordedTx == nil {
			st.RecordedTx = map[string]int64{}
		}
	}
	u.mu.Lock()
	if !u.dirty {
		u.st = st
	} else {
		mergeUTM(&u.st, &st)
	}
	if notFound {
		u.ver = -1
	} else if ver > 0 && ver > u.ver {
		u.ver = ver
	}
	u.mu.Unlock()
	u.loaded.Store(true)
	return nil
}

func mergeUTM(dst, remote *utmState) {
	for code, rc := range remote.Campaigns {
		if rc == nil {
			continue
		}
		cur := dst.Campaigns[code]
		if cur == nil {
			cp := *rc
			dst.Campaigns[code] = &cp
			continue
		}
		if cur.Name == "" {
			cur.Name = rc.Name
		}
		// Do not resurrect cleared Note or BudgetRub on local campaigns; local metadata wins.
		if cur.CreatedAt == 0 || (rc.CreatedAt > 0 && rc.CreatedAt < cur.CreatedAt) {
			cur.CreatedAt = rc.CreatedAt
		}
		cur.Clicks = max(cur.Clicks, rc.Clicks)
		cur.Trials = max(cur.Trials, rc.Trials)
		cur.Buyers = max(cur.Buyers, rc.Buyers)
		cur.Payments = max(cur.Payments, rc.Payments)
		cur.RevenueMinor = max(cur.RevenueMinor, rc.RevenueMinor)
		cur.RevenueStars = max(cur.RevenueStars, rc.RevenueStars)
	}
	for tg, ra := range remote.Users {
		if ra == nil {
			continue
		}
		cur := dst.Users[tg]
		if cur == nil {
			cp := *ra
			dst.Users[tg] = &cp
			continue
		}
		// Preserve the entry with the earliest At for true first-touch immutability.
		if ra.At > 0 && (cur.At == 0 || ra.At < cur.At) {
			cur.Code = ra.Code
			cur.At = ra.At
		}
		cur.Trialed = cur.Trialed || ra.Trialed
		cur.Paid = cur.Paid || ra.Paid
	}
	for k, ts := range remote.RecordedTx {
		if ts > dst.RecordedTx[k] {
			dst.RecordedTx[k] = ts
		}
	}
}

func (u *UTM) Run(ctx context.Context) {
	delay := time.Second
	for !u.loaded.Load() {
		if err := u.Load(ctx); err != nil {
			u.log.Warn("utm: initial load failed", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
				delay = min(delay*2, 30*time.Second)
			}
			continue
		}
		break
	}
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = u.Flush(fctx)
			cancel()
			return
		case <-t.C:
			if err := u.Flush(ctx); err != nil {
				u.log.Warn("utm: flush failed", "err", err)
			}
		}
	}
}

func evictOldestUTMTx(st *utmState) bool {
	if len(st.RecordedTx) == 0 {
		return false
	}
	oldestKey := ""
	var oldestTS int64
	for k, ts := range st.RecordedTx {
		if oldestKey == "" || ts < oldestTS || (ts == oldestTS && k < oldestKey) {
			oldestKey, oldestTS = k, ts
		}
	}
	if oldestKey == "" {
		return false
	}
	delete(st.RecordedTx, oldestKey)
	return true
}

func pruneUTMTx(st *utmState, now time.Time) {
	if len(st.RecordedTx) == 0 {
		return
	}
	cutoff := now.Add(-180 * 24 * time.Hour).Unix()
	for k, ts := range st.RecordedTx {
		if ts > 0 && ts < cutoff {
			delete(st.RecordedTx, k)
		}
	}
	for len(st.RecordedTx) > maxUTMTx {
		if !evictOldestUTMTx(st) {
			break
		}
	}
}

// evictOneUTMUser removes the oldest non-paid user attribution first,
// or the oldest attribution overall when allowPaid is true and all remaining entries are paid.
func evictOneUTMUser(st *utmState, allowPaid bool) bool {
	if len(st.Users) == 0 {
		return false
	}
	var victim int64
	var victimAt int64
	found := false
	for tg, attr := range st.Users {
		if attr == nil {
			delete(st.Users, tg)
			return true
		}
		if attr.Paid {
			continue
		}
		if !found || attr.At < victimAt || (attr.At == victimAt && tg < victim) {
			victim, victimAt, found = tg, attr.At, true
		}
	}
	if !found && allowPaid {
		for tg, attr := range st.Users {
			if attr == nil {
				delete(st.Users, tg)
				return true
			}
			if !found || attr.At < victimAt || (attr.At == victimAt && tg < victim) {
				victim, victimAt, found = tg, attr.At, true
			}
		}
	}
	if !found {
		return false
	}
	delete(st.Users, victim)
	return true
}

func pruneUTMUsersCap(st *utmState) {
	for len(st.Users) > maxUTMUsers {
		if !evictOneUTMUser(st, true) {
			break
		}
	}
}

func pruneUTMStateToFit(st *utmState, now time.Time, limit int) ([]byte, error) {
	pruneUTMTx(st, now)
	pruneUTMUsersCap(st)
	raw, err := json.Marshal(st)
	if err != nil || len(raw) <= limit {
		return raw, err
	}

	// Stage 1: evict oldest RecordedTx entries until payload fits under limit.
	if len(st.RecordedTx) > 0 {
		type txEntry struct {
			key string
			ts  int64
		}
		txs := make([]txEntry, 0, len(st.RecordedTx))
		for k, ts := range st.RecordedTx {
			txs = append(txs, txEntry{key: k, ts: ts})
		}
		slices.SortFunc(txs, func(a, b txEntry) int {
			if a.ts != b.ts {
				if a.ts < b.ts {
					return -1
				}
				return 1
			}
			return strings.Compare(a.key, b.key)
		})
		idx := 0
		for len(raw) > limit && idx < len(txs) {
			excess := len(raw) - limit
			saved := 0
			for idx < len(txs) && (saved == 0 || saved < excess) {
				k := txs[idx].key
				delete(st.RecordedTx, k)
				saved += len(k) + 14
				idx++
			}
			raw, err = json.Marshal(st)
			if err != nil {
				return nil, err
			}
		}
	}

	// Stage 2: evict oldest non-paid Users entries until payload fits under limit.
	if len(raw) > limit && len(st.Users) > 0 {
		type userEntry struct {
			tg   int64
			at   int64
			paid bool
		}
		var nonPaid, paid []userEntry
		for tg, attr := range st.Users {
			if attr == nil {
				delete(st.Users, tg)
				continue
			}
			e := userEntry{tg: tg, at: attr.At, paid: attr.Paid}
			if attr.Paid {
				paid = append(paid, e)
			} else {
				nonPaid = append(nonPaid, e)
			}
		}
		sortUsers := func(list []userEntry) {
			slices.SortFunc(list, func(a, b userEntry) int {
				if a.at != b.at {
					if a.at < b.at {
						return -1
					}
					return 1
				}
				if a.tg < b.tg {
					return -1
				}
				if a.tg > b.tg {
					return 1
				}
				return 0
			})
		}
		evictUsers := func(list []userEntry) error {
			sortUsers(list)
			idx := 0
			for len(raw) > limit && idx < len(list) {
				excess := len(raw) - limit
				saved := 0
				for idx < len(list) && (saved == 0 || saved < excess) {
					delete(st.Users, list[idx].tg)
					saved += 32
					idx++
				}
				var mErr error
				raw, mErr = json.Marshal(st)
				if mErr != nil {
					return mErr
				}
			}
			return nil
		}
		if err := evictUsers(nonPaid); err != nil {
			return nil, err
		}
		// Stage 3: last resort if still over limit after all RecordedTx and non-paid Users are gone.
		if len(raw) > limit && len(paid) > 0 {
			if err := evictUsers(paid); err != nil {
				return nil, err
			}
		}
	}
	return raw, nil
}

// pruneToFitLocked trims u.st (oldest RecordedTx, then oldest non-paid Users) to stay <= maxUTMBytes.
// Caller must hold u.mu.
func (u *UTM) pruneToFitLocked() ([]byte, error) {
	return pruneUTMStateToFit(&u.st, u.now(), maxUTMBytes)
}

func (u *UTM) pruneToFitTargetLocked(limit int) ([]byte, error) {
	return pruneUTMStateToFit(&u.st, u.now(), limit)
}

func isPermanentKVError(err error) bool {
	if err == nil {
		return false
	}
	s := err.Error()
	return strings.Contains(s, "HTTP 413") || strings.Contains(s, "HTTP 400")
}

func (u *UTM) Flush(ctx context.Context) error {
	if u.kv == nil {
		return nil
	}
	u.writeMu.Lock()
	defer u.writeMu.Unlock()
	prunedRetry := false
	for range 3 {
		u.mu.Lock()
		if !u.dirty {
			u.mu.Unlock()
			return nil
		}
		body, err := u.pruneToFitLocked()
		ver := u.ver
		gen := u.gen
		u.mu.Unlock()
		if err != nil {
			return err
		}
		if ver == 0 {
			ver = -1
		}
		newVer, err := u.kv.Put(ctx, utmKey, body, ver, 0)
		if errors.Is(err, ErrConflict) {
			if loadErr := u.loadLocked(ctx); loadErr != nil {
				return loadErr
			}
			continue
		}
		if isPermanentKVError(err) {
			if !prunedRetry {
				prunedRetry = true
				u.mu.Lock()
				target := maxUTMBytes
				if strings.Contains(err.Error(), "HTTP 413") && len(body) > 4<<10 {
					target = len(body) / 2
				}
				body2, pErr := u.pruneToFitTargetLocked(target)
				ver2 := u.ver
				gen2 := u.gen
				u.mu.Unlock()
				if pErr == nil && len(body2) < len(body) {
					if ver2 == 0 {
						ver2 = -1
					}
					newVer2, err2 := u.kv.Put(ctx, utmKey, body2, ver2, 0)
					if err2 == nil {
						u.mu.Lock()
						if newVer2 > u.ver {
							u.ver = newVer2
						}
						if u.gen == gen2 {
							u.dirty = false
						}
						u.mu.Unlock()
						return nil
					}
					if errors.Is(err2, ErrConflict) {
						if loadErr := u.loadLocked(ctx); loadErr != nil {
							return loadErr
						}
						continue
					}
					err = err2
				}
			}
			if isPermanentKVError(err) {
				u.mu.Lock()
				u.dirty = false
				u.mu.Unlock()
				u.log.Error("utm: permanent KV write error, pausing flush until next change", "bytes", len(body), "err", err)
			}
			return err
		}
		if err != nil {
			return err
		}
		u.mu.Lock()
		if newVer > u.ver {
			u.ver = newVer
		}
		if u.gen == gen {
			u.dirty = false
		}
		u.mu.Unlock()
		return nil
	}
	return ErrConflict
}

// List returns all campaigns sorted by CreatedAt desc, then Code asc. Always returns a non-nil slice.
func (u *UTM) List() []UTMCampaign {
	u.mu.Lock()
	defer u.mu.Unlock()
	out := make([]UTMCampaign, 0, len(u.st.Campaigns))
	for _, c := range u.st.Campaigns {
		if c != nil {
			out = append(out, *c)
		}
	}
	slices.SortFunc(out, func(a, b UTMCampaign) int {
		if a.CreatedAt != b.CreatedAt {
			if a.CreatedAt > b.CreatedAt {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Code, b.Code)
	})
	return out
}

// Summary aggregates metrics across all registered UTM campaigns.
func (u *UTM) Summary() UTMSummary {
	u.mu.Lock()
	defer u.mu.Unlock()
	var s UTMSummary
	for _, c := range u.st.Campaigns {
		if c == nil {
			continue
		}
		s.Campaigns++
		s.Clicks += c.Clicks
		s.Trials += c.Trials
		s.Buyers += c.Buyers
		s.Payments += c.Payments
		s.RevenueMinor += c.RevenueMinor
		s.RevenueStars += c.RevenueStars
		s.BudgetRub += c.BudgetRub
	}
	return s
}

func applyUpsertToState(st *utmState, code, name, note string, budgetRub, created int64) (UTMCampaign, error) {
	cur, exists := st.Campaigns[code]
	if !exists && len(st.Campaigns) >= maxUTMCampaigns {
		return UTMCampaign{}, &FieldError{"code", fmt.Sprintf("не больше %d рекламных меток", maxUTMCampaigns)}
	}
	if !exists {
		cur = &UTMCampaign{
			Code:      code,
			Name:      name,
			Note:      note,
			BudgetRub: budgetRub,
			CreatedAt: created,
		}
		st.Campaigns[code] = cur
	} else {
		cur.Name = name
		cur.Note = note
		cur.BudgetRub = budgetRub
	}
	return *cur, nil
}

func deleteCampaignFromState(st *utmState, code string) {
	delete(st.Campaigns, code)
	for tg, attr := range st.Users {
		if attr == nil || attr.Code == code {
			delete(st.Users, tg)
		}
	}
}

// Upsert creates or updates a campaign's metadata (preserving existing funnel counters) and persists immediately via CAS.
func (u *UTM) Upsert(ctx context.Context, in UTMCampaign) (UTMCampaign, error) {
	code := NormalizeUTMCode(in.Code)
	if !utmCodeRe.MatchString(code) {
		return UTMCampaign{}, &FieldError{"code", "код метки — от 2 до 32 символов: строчные латинские буквы, цифры, _ и - (начинается с буквы или цифры)"}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = code
	}
	if utf8.RuneCountInString(name) > maxUTMName {
		return UTMCampaign{}, &FieldError{"name", fmt.Sprintf("название кампании — до %d символов", maxUTMName)}
	}
	note := strings.TrimSpace(strings.ReplaceAll(in.Note, "\r\n", "\n"))
	if utf8.RuneCountInString(note) > maxUTMNote {
		return UTMCampaign{}, &FieldError{"note", fmt.Sprintf("заметка — до %d символов", maxUTMNote)}
	}
	if in.BudgetRub < 0 || in.BudgetRub > maxUTMBudgetRub {
		return UTMCampaign{}, &FieldError{"budget_rub", fmt.Sprintf("бюджет — от 0 до %d ₽", maxUTMBudgetRub)}
	}

	u.writeMu.Lock()
	defer u.writeMu.Unlock()

	if u.kv != nil && !u.loaded.Load() {
		if err := u.loadLocked(ctx); err != nil {
			return UTMCampaign{}, err
		}
	}

	created := in.CreatedAt
	if created <= 0 {
		created = u.now().Unix()
	}

	for range 3 {
		u.mu.Lock()
		next := cloneUTMState(&u.st)
		ver := u.ver
		gen := u.gen
		u.mu.Unlock()

		res, err := applyUpsertToState(&next, code, name, note, in.BudgetRub, created)
		if err != nil {
			return UTMCampaign{}, err
		}
		body, err := pruneUTMStateToFit(&next, u.now(), maxUTMBytes)
		if err != nil {
			return UTMCampaign{}, err
		}
		if len(body) > maxUTMBytes {
			return UTMCampaign{}, &FieldError{"note", "превышен лимит хранилища рекламных меток (60 КБ) — сократите заметки или удалите неиспользуемые метки"}
		}

		if u.kv == nil {
			u.mu.Lock()
			if u.gen == gen {
				u.st = next
				u.dirty = false
			} else {
				res, _ = applyUpsertToState(&u.st, code, name, note, in.BudgetRub, res.CreatedAt)
			}
			u.gen++
			u.loaded.Store(true)
			u.mu.Unlock()
			return res, nil
		}

		putVer := ver
		if putVer == 0 {
			putVer = -1
		}
		newVer, err := u.kv.Put(ctx, utmKey, body, putVer, 0)
		if errors.Is(err, ErrConflict) {
			if loadErr := u.loadLocked(ctx); loadErr != nil {
				return UTMCampaign{}, loadErr
			}
			continue
		}
		if err != nil {
			return UTMCampaign{}, err
		}

		u.mu.Lock()
		if newVer > u.ver {
			u.ver = newVer
		}
		if u.gen == gen {
			u.st = next
			u.dirty = false
		} else {
			res, _ = applyUpsertToState(&u.st, code, name, note, in.BudgetRub, res.CreatedAt)
			u.dirty = true
		}
		u.gen++
		u.loaded.Store(true)
		u.mu.Unlock()
		return res, nil
	}
	return UTMCampaign{}, ErrConflict
}

// Delete removes a campaign and its user attributions by code, persisting immediately to KV via CAS.
func (u *UTM) Delete(ctx context.Context, code string) error {
	code = NormalizeUTMCode(code)
	if !utmCodeRe.MatchString(code) {
		return &FieldError{"code", "некорректный код метки"}
	}

	u.writeMu.Lock()
	defer u.writeMu.Unlock()

	if u.kv != nil && !u.loaded.Load() {
		if err := u.loadLocked(ctx); err != nil {
			return err
		}
	}

	for range 3 {
		u.mu.Lock()
		next := cloneUTMState(&u.st)
		ver := u.ver
		gen := u.gen
		u.mu.Unlock()

		deleteCampaignFromState(&next, code)
		body, err := pruneUTMStateToFit(&next, u.now(), maxUTMBytes)
		if err != nil {
			return err
		}
		if len(body) > maxUTMBytes {
			return &FieldError{"code", "превышен лимит хранилища рекламных меток (60 КБ)"}
		}

		if u.kv == nil {
			u.mu.Lock()
			if u.gen == gen {
				u.st = next
				u.dirty = false
			} else {
				deleteCampaignFromState(&u.st, code)
			}
			u.gen++
			u.loaded.Store(true)
			u.mu.Unlock()
			return nil
		}

		putVer := ver
		if putVer == 0 {
			putVer = -1
		}
		newVer, err := u.kv.Put(ctx, utmKey, body, putVer, 0)
		if errors.Is(err, ErrConflict) {
			if loadErr := u.loadLocked(ctx); loadErr != nil {
				return loadErr
			}
			continue
		}
		if err != nil {
			return err
		}

		u.mu.Lock()
		if newVer > u.ver {
			u.ver = newVer
		}
		if u.gen == gen {
			u.st = next
			u.dirty = false
		} else {
			deleteCampaignFromState(&u.st, code)
			u.dirty = true
		}
		u.gen++
		u.loaded.Store(true)
		u.mu.Unlock()
		return nil
	}
	return ErrConflict
}

// RecordClick attributes tgID to an existing campaign on first touch only.
// Unknown campaign slugs are ignored so unauthenticated /start payloads cannot exhaust campaign slots.
func (u *UTM) RecordClick(tgID int64, code string, at int64) bool {
	if tgID <= 0 {
		return false
	}
	code = NormalizeUTMCode(code)
	if !utmCodeRe.MatchString(code) {
		return false
	}
	if at <= 0 {
		at = u.now().Unix()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, exists := u.st.Users[tgID]; exists {
		return false
	}
	camp := u.st.Campaigns[code]
	if camp == nil {
		return false
	}
	for len(u.st.Users) >= maxUTMUsers {
		if !evictOneUTMUser(&u.st, true) {
			break
		}
	}
	u.st.Users[tgID] = &UTMAttribution{
		Code: code,
		At:   at,
	}
	camp.Clicks++
	u.dirty = true
	u.gen++
	return true
}

// RecordTrial increments a campaign's trial count once per attributed Telegram user.
func (u *UTM) RecordTrial(tgID int64) {
	if tgID <= 0 {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	attr := u.st.Users[tgID]
	if attr == nil || attr.Trialed {
		return
	}
	camp := u.st.Campaigns[attr.Code]
	if camp == nil {
		return
	}
	attr.Trialed = true
	camp.Trials++
	u.dirty = true
	u.gen++
}

// RecordPayment records a real payment idempotently by txKey, updating buyers, payments, and revenue.
func (u *UTM) RecordPayment(txKey string, tgID int64, amountMinor int64, currency string, at int64) {
	if txKey == "" || tgID <= 0 {
		return
	}
	cur := strings.ToUpper(strings.TrimSpace(currency))
	switch cur {
	case "XTR":
		if amountMinor < 2 {
			return
		}
	case "", "RUB":
		if amountMinor <= 100 {
			return
		}
	default:
		if amountMinor <= 0 {
			return
		}
	}
	if at <= 0 {
		at = u.now().Unix()
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.st.RecordedTx[txKey] != 0 {
		return
	}
	attr := u.st.Users[tgID]
	if attr == nil {
		return
	}
	camp := u.st.Campaigns[attr.Code]
	if camp == nil {
		return
	}
	if len(u.st.RecordedTx) >= maxUTMTx {
		pruneUTMTx(&u.st, u.now())
		for len(u.st.RecordedTx) >= maxUTMTx {
			if !evictOldestUTMTx(&u.st) {
				break
			}
		}
	}
	u.st.RecordedTx[txKey] = at
	camp.Payments++
	if !attr.Paid {
		attr.Paid = true
		camp.Buyers++
	}
	switch cur {
	case "XTR":
		camp.RevenueStars += amountMinor
	case "", "RUB":
		camp.RevenueMinor += amountMinor
	}
	u.dirty = true
	u.gen++
}
