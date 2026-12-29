package plus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mikanbot/internal/v3"
)

type Sub struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	State        string     `json:"state"`
	TariffID     *int64     `json:"tariff_id"`
	TariffName   string     `json:"tariff_name"`
	ExpiresAt    *time.Time `json:"expires_at"`
	TgID         *int64     `json:"tg_id"`
	Account      string     `json:"account,omitempty"`
	UsedBytes    int64      `json:"used_bytes,omitempty"`
	TrafficLimit *int64     `json:"traffic_limit,omitempty"`
	TrafficExtra int64      `json:"traffic_extra,omitempty"`
	Source       string     `json:"source,omitempty"`
	OnlineAt     *time.Time `json:"online_at,omitempty"`
}

func (s Sub) Works() bool {
	return s.State == "active" || s.State == "expiring" || s.State == "limited"
}

// IsTrial reports whether the subscription originated as a bot trial.
func (s Sub) IsTrial() bool {
	return s.Source == "trial"
}

// IsPaid reports whether the subscription is a paid/regular subscription (neither trial nor free plan).
func (s Sub) IsPaid() bool {
	return s.Source != "trial" && s.Source != "free"
}

// EffectiveTrafficLimit returns the total traffic allowance in bytes (base limit + extra packages),
// or 0 when traffic is unlimited.
func (s Sub) EffectiveTrafficLimit() int64 {
	if s.TrafficLimit == nil || *s.TrafficLimit <= 0 {
		return 0
	}
	lim := *s.TrafficLimit
	if s.TrafficExtra > 0 {
		if lim > (1<<62)-s.TrafficExtra {
			return 1 << 62
		}
		lim += s.TrafficExtra
	}
	return lim
}

// TrafficPercent returns consumed traffic percentage (0..100) and whether the subscription has a finite limit.
func (s Sub) TrafficPercent() (int, bool) {
	lim := s.EffectiveTrafficLimit()
	if lim <= 0 {
		return 0, false
	}
	if s.UsedBytes <= 0 {
		return 0, true
	}
	if s.UsedBytes >= lim {
		return 100, true
	}
	pct := int(float64(s.UsedBytes) * 100.0 / float64(lim))
	return min(100, max(0, pct)), true
}

var ErrNoUsersAll = errors.New("the addon has no permission users:read (all)")

type Users struct {
	client *v3.Client
	log    *slog.Logger

	mu      sync.Mutex
	all     []Sub
	at      time.Time
	err     error
	reading chan struct{}
	wake    chan struct{}
	tgOfAcc func(string) int64
	accOfTg func(int64) string
}

// NewUsers creates a v3 Users client backed by GET /api/v1/users and GET /api/v1/tariffs.
func NewUsers(client *v3.Client, log *slog.Logger) *Users {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Users{client: client, log: log, wake: make(chan struct{}, 1)}
}

// SetAccountResolver wires Mikan v3 opaque account handle ("acc_...") <-> tgID lookup
// because GET /api/v1/users exposes "account" rather than raw Telegram IDs to addons.
func (u *Users) SetAccountResolver(tgOfAcc func(string) int64, accOfTg func(int64) string) {
	u.mu.Lock()
	u.tgOfAcc = tgOfAcc
	u.accOfTg = accOfTg
	u.mu.Unlock()
}

// Wake triggers an immediate background refresh (e.g. after grant.changed).
func (u *Users) Wake() {
	if u.wake == nil {
		return
	}
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

type rawUser struct {
	ID         int64   `json:"id"`
	Name       *string `json:"name"`
	State      string  `json:"state"`
	Status     string  `json:"status"`
	TariffID   *int64  `json:"tariff_id"`
	TariffName string  `json:"tariff_name"`
	Tariff     string  `json:"tariff"`
	ExpiresAt  *time.Time `json:"expires_at"`
	Telegram   *struct {
		ID       *int64  `json:"id"`
		Name     *string `json:"name"`
		Username *string `json:"username"`
	} `json:"telegram"`
	TgID       *int64 `json:"tg_id"`
	TelegramID *int64 `json:"telegram_id"`
	Account      string `json:"account"`
	Source       string `json:"source"`
	TrafficLimit *int64 `json:"traffic_limit"`
	TrafficExtra int64  `json:"traffic_extra"`
	UsedUp       int64  `json:"used_up"`
	UsedDown     int64  `json:"used_down"`
	TotalUp      int64  `json:"total_up"`
	TotalDown    int64  `json:"total_down"`
	Used         int64  `json:"used"`
	Traffic      *struct {
		Used     int64  `json:"used"`
		Limit    *int64 `json:"limit"`
		Packages int64  `json:"packages"`
	} `json:"traffic"`
	OnlineAt *time.Time `json:"online_at"`
}

func (r rawUser) toSub(tariffByID map[int64]string) Sub {
	state := r.State
	if state == "" {
		state = r.Status
	}
	if state == "off" {
		state = "disabled"
	}
	var tg *int64
	if r.Telegram != nil && r.Telegram.ID != nil {
		tg = r.Telegram.ID
	}
	if tg == nil {
		tg = r.TgID
	}
	if tg == nil {
		tg = r.TelegramID
	}
	name := ""
	if r.Name != nil {
		name = *r.Name
	}
	tname := r.TariffName
	if tname == "" {
		tname = r.Tariff
	}
	if tname == "" && r.TariffID != nil && tariffByID != nil {
		tname = tariffByID[*r.TariffID]
	}
	used := max(r.UsedUp+r.UsedDown, r.TotalUp+r.TotalDown, r.Used)
	limit := r.TrafficLimit
	extra := max(int64(0), r.TrafficExtra)
	if r.Traffic != nil {
		if r.Traffic.Used > used {
			used = r.Traffic.Used
		}
		if limit == nil && r.Traffic.Limit != nil {
			limit = r.Traffic.Limit
		}
		if r.Traffic.Packages > extra {
			extra = r.Traffic.Packages
		}
	}
	return Sub{
		ID:           r.ID,
		Name:         name,
		State:        state,
		TariffID:     r.TariffID,
		TariffName:   tname,
		ExpiresAt:    r.ExpiresAt,
		TgID:         tg,
		Account:      strings.TrimSpace(r.Account),
		UsedBytes:    used,
		TrafficLimit: limit,
		TrafficExtra: extra,
		Source:       strings.ToLower(strings.TrimSpace(r.Source)),
		OnlineAt:     r.OnlineAt,
	}
}

func (u *Users) tariffMap(ctx context.Context) (map[int64]string, []string, error) {
	if u.client == nil {
		return nil, nil, ErrNoUsersAll
	}
	var raw json.RawMessage
	if err := u.client.DoJSON(ctx, http.MethodGet, "/api/v1/tariffs", nil, &raw, v3.RequestOptions{}); err != nil {
		return nil, nil, err
	}
	var items []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		var wrapped struct {
			Items []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"items"`
			Tariffs []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"tariffs"`
		}
		if err2 := json.Unmarshal(raw, &wrapped); err2 != nil {
			return nil, nil, err
		}
		items = wrapped.Items
		if len(items) == 0 {
			items = wrapped.Tariffs
		}
	}
	byID := make(map[int64]string, len(items))
	var names []string
	for _, it := range items {
		name := strings.TrimSpace(it.Name)
		if name == "" {
			continue
		}
		byID[it.ID] = name
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return byID, names, nil
}

func (u *Users) All(ctx context.Context) ([]Sub, error) {
	if u.client == nil {
		return nil, ErrNoUsersAll
	}
	tmap, _, _ := u.tariffMap(ctx)
	var out []Sub
	cursor := ""
	for range 1000 {
		q := url.Values{"limit": {"500"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var raw json.RawMessage
		err := u.client.DoJSON(ctx, http.MethodGet, "/api/v1/users?"+q.Encode(), nil, &raw, v3.RequestOptions{})
		if err != nil {
			if v3.IsHTTPStatus(err, http.StatusForbidden) {
				return nil, ErrNoUsersAll
			}
			return nil, err
		}
		var page struct {
			Items      []rawUser `json:"items"`
			Users      []rawUser `json:"users"`
			NextCursor string    `json:"next_cursor"`
			Next       any       `json:"next"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			// Fallback if panel returns a plain JSON array.
			var arr []rawUser
			if err2 := json.Unmarshal(raw, &arr); err2 != nil {
				return nil, fmt.Errorf("users decode: %w", err)
			}
			for _, ru := range arr {
				out = append(out, ru.toSub(tmap))
			}
			return out, nil
		}
		list := page.Items
		if len(list) == 0 {
			list = page.Users
		}
		for _, ru := range list {
			out = append(out, ru.toSub(tmap))
		}
		next := page.NextCursor
		if next == "" && page.Next != nil {
			switch v := page.Next.(type) {
			case string:
				next = v
			case float64:
				next = strconv.FormatInt(int64(v), 10)
			}
		}
		if next == "" || next == cursor {
			return out, nil
		}
		cursor = next
	}
	return out, errors.New("users: pagination did not terminate")
}

const maxUsersSnapshotAge = 45 * time.Minute

func (u *Users) OfTg(ctx context.Context, tg int64) ([]Sub, error) {
	if tg <= 0 {
		return nil, nil
	}
	byTg, at, err := u.Snapshot()
	if err == nil && !at.IsZero() && time.Since(at) <= 15*time.Minute {
		return slices.Clone(byTg[tg]), nil
	}
	return u.FreshOfTg(ctx, tg)
}

// FreshOfTg queries the panel directly for tg's current subscriptions, bypassing the periodic snapshot cache.
func (u *Users) FreshOfTg(ctx context.Context, tg int64) ([]Sub, error) {
	if tg <= 0 {
		return nil, nil
	}
	if u.client == nil {
		return nil, ErrNoUsersAll
	}
	u.mu.Lock()
	accOfTg := u.accOfTg
	tgOfAcc := u.tgOfAcc
	u.mu.Unlock()
	acc := ""
	if accOfTg != nil {
		acc = accOfTg(tg)
	}
	if acc != "" {
		// Real Mikan v3 exposes opaque "account" ("acc_...") on GET /api/v1/users rather than tg_id,
		// so ?q=<tg> does not match Telegram IDs. Refresh the list and filter by account handle.
		if err := u.Refresh(ctx); err != nil {
			return nil, err
		}
		byTg, _, err := u.Snapshot()
		if err != nil {
			return nil, err
		}
		return slices.Clone(byTg[tg]), nil
	}
	tmap, _, _ := u.tariffMap(ctx)
	var raw json.RawMessage
	q := url.Values{"q": {strconv.FormatInt(tg, 10)}, "limit": {"100"}}
	err := u.client.DoJSON(ctx, http.MethodGet, "/api/v1/users?"+q.Encode(), nil, &raw, v3.RequestOptions{})
	if err != nil {
		if v3.IsHTTPStatus(err, http.StatusForbidden) {
			return nil, ErrNoUsersAll
		}
		return nil, err
	}
	var page struct {
		Items []rawUser `json:"items"`
		Users []rawUser `json:"users"`
	}
	var list []rawUser
	if json.Unmarshal(raw, &page) == nil {
		list = page.Items
		if len(list) == 0 {
			list = page.Users
		}
	} else {
		_ = json.Unmarshal(raw, &list)
	}
	var out []Sub
	for _, ru := range list {
		s := ru.toSub(tmap)
		if s.TgID == nil && s.Account != "" && tgOfAcc != nil {
			if resolved := tgOfAcc(s.Account); resolved > 0 {
				t := resolved
				s.TgID = &t
			}
		}
		if s.TgID != nil && *s.TgID == tg {
			out = append(out, s)
		}
	}
	return out, nil
}

func (u *Users) TariffNames(ctx context.Context) ([]string, error) {
	_, names, err := u.tariffMap(ctx)
	return names, err
}

func (u *Users) One(ctx context.Context, id int64) (Sub, error) {
	if u.client == nil {
		return Sub{}, ErrNoUsersAll
	}
	var ru rawUser
	err := u.client.DoJSON(ctx, http.MethodGet, "/api/v1/users/"+strconv.FormatInt(id, 10), nil, &ru, v3.RequestOptions{})
	if err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) {
			return Sub{}, ErrNotFound
		}
		if v3.IsHTTPStatus(err, http.StatusForbidden) {
			return Sub{}, ErrNoUsersAll
		}
		return Sub{}, err
	}
	tmap, _, _ := u.tariffMap(ctx)
	return ru.toSub(tmap), nil
}

func (u *Users) Refresh(ctx context.Context) error {
	u.mu.Lock()
	if ch := u.reading; ch != nil {
		u.mu.Unlock()
		select {
		case <-ch:
			u.mu.Lock()
			err := u.err
			u.mu.Unlock()
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	ch := make(chan struct{})
	u.reading = ch
	u.mu.Unlock()

	defer func() {
		u.mu.Lock()
		if u.reading == ch {
			u.reading = nil
		}
		u.mu.Unlock()
		close(ch)
	}()

	all, err := u.All(ctx)
	u.mu.Lock()
	defer u.mu.Unlock()
	u.err = err
	if err != nil {
		if errors.Is(err, ErrNoUsersAll) {
			u.all = nil
			u.at = time.Time{}
		}
		return err
	}
	u.all, u.at = all, time.Now()
	return nil
}

func indexSubsByTg(all []Sub, tgOfAcc func(string) int64) map[int64][]Sub {
	byTg := map[int64][]Sub{}
	for _, s := range all {
		var tg int64
		if s.TgID != nil && *s.TgID > 0 {
			tg = *s.TgID
		} else if s.Account != "" && tgOfAcc != nil {
			tg = tgOfAcc(s.Account)
			if tg > 0 {
				t := tg
				s.TgID = &t
			}
		}
		if tg > 0 {
			byTg[tg] = append(byTg[tg], s)
		}
	}
	return byTg
}

// Snapshot returns the last known subscribers map. A transient refresh error does not
// immediately invalidate a recent snapshot, but a revoked scope (ErrNoUsersAll) or
// staleness past maxUsersSnapshotAge surfaces u.err.
func (u *Users) Snapshot() (byTg map[int64][]Sub, at time.Time, err error) {
	u.mu.Lock()
	at, uerr, all, tgOfAcc := u.at, u.err, u.all, u.tgOfAcc
	u.mu.Unlock()
	if at.IsZero() {
		return nil, time.Time{}, uerr
	}
	if uerr != nil && time.Since(at) > maxUsersSnapshotAge {
		return nil, time.Time{}, uerr
	}
	return indexSubsByTg(all, tgOfAcc), at, nil
}

func (u *Users) Run(ctx context.Context, every time.Duration, seed func(map[int64][]Sub)) {
	told := ""
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	for {
		err := u.Refresh(ctx)
		switch {
		case err == nil:
			told = ""
			if seed != nil {
				byTg, _, _ := u.Snapshot()
				seed(byTg)
			}
		case ctx.Err() != nil:
			return
		case err.Error() != told:
			told = err.Error()
			u.log.Warn("subscribers: read", "err", err)
		}
		wait := every
		if err != nil && !errors.Is(err, ErrNoUsersAll) {
			wait = min(every, time.Minute)
		}
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return
		case <-u.wake:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

func Has(subs []Sub) bool {
	for _, s := range subs {
		if s.Works() {
			return true
		}
	}
	return false
}
