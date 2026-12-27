package plus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	surveysKey       = "surveys"
	maxSurveyOptions = 6
	maxSurveyRecent  = 30
	maxSurveyBytes   = 60 << 10
	surveySentTTL    = 14 * 24 * time.Hour // surveyEligibleSub ignores trials >24h past due
	surveyAnswerTTL  = 90 * 24 * time.Hour
)

var surveyOptIDRe = regexp.MustCompile(`^[a-z0-9_]{1,16}$`)

var validSurveyActions = []string{"", "buy", "diagnose", "support", "promo", "menu"}

// SurveyOption defines one inline button of the post-trial feedback survey.
type SurveyOption struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Reply  string `json:"reply,omitempty"`
	Action string `json:"action,omitempty"` // "" | "buy" | "diagnose" | "support" | "promo" | "menu"
}

// SurveyConfig controls the 4-button post-trial "Why didn't you buy?" survey stored in Settings.
type SurveyConfig struct {
	Enabled    bool           `json:"enabled"`
	EnabledAt  int64          `json:"enabled_at,omitempty"`
	DelayHours int            `json:"delay_hours,omitempty"` // 1..720 (default 48h after trial expiry)
	Tariffs    []string       `json:"tariffs,omitempty"`     // optional tariff names; empty = auto-match sub.IsTrial()
	Question   string         `json:"question,omitempty"`
	Options    []SurveyOption `json:"options,omitempty"`
	AlertAdmin bool           `json:"alert_admin,omitempty"`
}

func DefaultSurveyOptions() []SurveyOption {
	return []SurveyOption{
		{
			ID:     "price",
			Label:  "💸 Дороговато",
			Reply:  "Спасибо за честный ответ 🙏 На 3 и 6 месяцев цена за месяц заметно ниже — загляни в тарифы, когда будешь готов.",
			Action: "buy",
		},
		{
			ID:     "setup",
			Label:  "⚙️ Не получилось настроить",
			Reply:  "Жаль, что так вышло! Запусти авто-диагностику в 1 клик или напиши в поддержку — поможем подключиться за пару минут 💜",
			Action: "diagnose",
		},
		{
			ID:     "speed",
			Label:  "🐢 Скорость или стабильность",
			Reply:  "Спасибо, что написал! Обычно помогает переключиться на «Авто-выбор» или раздел для глушилок — напиши в поддержку, проверим твой маршрут.",
			Action: "support",
		},
		{
			ID:     "later",
			Label:  "⏳ Пока просто тестировал",
			Reply:  "Поняли, без проблем! Если VPN понадобится позже — бот всегда под рукой ✨",
			Action: "menu",
		},
	}
}

func DefaultSurveyConfig() SurveyConfig {
	return SurveyConfig{
		Enabled:    false,
		DelayHours: 48,
		Question:   "Привет, {first_name}! 👋\n\nПробный доступ в **{brand}** закончился пару дней назад. Подскажи в 1 клик, почему решил не продлевать? Это очень поможет сделать сервис лучше 🙏",
		Options:    DefaultSurveyOptions(),
	}
}

func (c *SurveyConfig) Normalize() {
	if c.DelayHours <= 0 {
		c.DelayHours = 48
	}
	c.Question = strings.TrimSpace(strings.ReplaceAll(c.Question, "\r\n", "\n"))
	var tariffs []string
	for _, t := range c.Tariffs {
		if t = strings.TrimSpace(t); t != "" && !slices.Contains(tariffs, t) {
			tariffs = append(tariffs, t)
		}
	}
	c.Tariffs = tariffs
	if len(c.Options) == 0 {
		c.Options = DefaultSurveyOptions()
	} else {
		clean := make([]SurveyOption, 0, len(c.Options))
		seen := map[string]bool{}
		for i, o := range c.Options {
			o.ID = strings.ToLower(strings.TrimSpace(o.ID))
			if o.ID == "" {
				o.ID = fmt.Sprintf("opt%d", i+1)
			}
			if seen[o.ID] {
				continue
			}
			o.Label = strings.TrimSpace(o.Label)
			o.Reply = strings.TrimSpace(strings.ReplaceAll(o.Reply, "\r\n", "\n"))
			o.Action = strings.ToLower(strings.TrimSpace(o.Action))
			if !slices.Contains(validSurveyActions, o.Action) {
				o.Action = ""
			}
			seen[o.ID] = true
			clean = append(clean, o)
		}
		c.Options = clean
	}
}

func (c *SurveyConfig) Valid() error {
	if c.DelayHours < 1 || c.DelayHours > 720 {
		return &FieldError{"survey.delay_hours", "задержка опроса — от 1 до 720 часов (30 дней)"}
	}
	if len(c.Tariffs) > 20 {
		return &FieldError{"survey.tariffs", "не больше 20 тарифов в фильтре опроса"}
	}
	if utf8.RuneCountInString(c.Question) > 2000 {
		return &FieldError{"survey.question", "текст опроса — до 2000 символов"}
	}
	if c.Enabled && strings.TrimSpace(c.Question) == "" {
		return &FieldError{"survey.question", "укажите текст вопроса для опроса"}
	}
	if len(c.Options) < 2 || len(c.Options) > maxSurveyOptions {
		return &FieldError{"survey.options", fmt.Sprintf("в опросе должно быть от 2 до %d вариантов", maxSurveyOptions)}
	}
	seen := map[string]bool{}
	for i, o := range c.Options {
		f := fmt.Sprintf("survey.options.%d", i)
		if !surveyOptIDRe.MatchString(o.ID) || seen[o.ID] {
			return &FieldError{f + ".id", "уникальный ID варианта — 1–16 латинских букв/цифр"}
		}
		seen[o.ID] = true
		if o.Label == "" || utf8.RuneCountInString(o.Label) > 48 {
			return &FieldError{f + ".label", "подпись кнопки опроса — от 1 до 48 символов"}
		}
		if utf8.RuneCountInString(o.Reply) > 1500 {
			return &FieldError{f + ".reply", "ответ на выбор варианта — до 1500 символов"}
		}
		if !slices.Contains(validSurveyActions, o.Action) {
			return &FieldError{f + ".action", "недопустимое действие кнопки ответа"}
		}
	}
	return nil
}

// SurveyOptionStat holds aggregated votes for one option.
type SurveyOptionStat struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Count int64  `json:"count"`
}

// SurveyRecent records one recent subscriber vote for admin review.
type SurveyRecent struct {
	TgID     int64  `json:"tg_id"`
	Name     string `json:"name,omitempty"`
	OptionID string `json:"option_id"`
	Label    string `json:"label"`
	At       int64  `json:"at"`
}

// SurveySummary aggregates survey metrics for the admin UI.
type SurveySummary struct {
	Sent     int64              `json:"sent"`
	Answered int64              `json:"answered"`
	Options  []SurveyOptionStat `json:"options"`
	Recent   []SurveyRecent     `json:"recent"`
}

type surveyState struct {
	SentTotal     int64            `json:"sent_total,omitempty"`
	AnsweredTotal int64            `json:"answered_total,omitempty"`
	Counts        map[string]int64 `json:"counts,omitempty"`
	Sent          map[string]int64 `json:"sent,omitempty"`
	SentBy        map[string]int64 `json:"sent_by,omitempty"` // subID -> recipient tgID (prevents cross-user vote hijacking)
	Answered      map[string]int64 `json:"answered,omitempty"`
	Recent        []SurveyRecent   `json:"recent,omitempty"`
}

func emptySurveyState() surveyState {
	return surveyState{
		Counts:   map[string]int64{},
		Sent:     map[string]int64{},
		SentBy:   map[string]int64{},
		Answered: map[string]int64{},
		Recent:   []SurveyRecent{},
	}
}

// Surveys stores sent/answered survey state and option counts in Panel KV.
type Surveys struct {
	kv     *KV
	log    *slog.Logger
	now    func() time.Time
	loaded atomic.Bool

	writeMu sync.Mutex
	mu      sync.Mutex
	st      surveyState
	ver     int64
	gen     uint64
	dirty   bool
}

func NewSurveys(kv *KV, log *slog.Logger, now func() time.Time) *Surveys {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if now == nil {
		now = time.Now
	}
	return &Surveys{
		kv:  kv,
		log: log,
		now: now,
		st:  emptySurveyState(),
		ver: -1,
	}
}

func (s *Surveys) Loaded() bool { return s.loaded.Load() }

func (s *Surveys) Load(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.loadLocked(ctx)
}

func (s *Surveys) loadLocked(ctx context.Context) error {
	if s.kv == nil {
		s.loaded.Store(true)
		return nil
	}
	raw, ver, err := s.kv.Get(ctx, surveysKey)
	notFound := errors.Is(err, ErrNotFound)
	if err != nil && !notFound {
		return err
	}
	st := emptySurveyState()
	if !notFound && len(raw) > 0 {
		if jErr := json.Unmarshal(raw, &st); jErr != nil {
			s.log.Error("surveys: corrupt KV json, continuing in degraded mode", "err", jErr)
			s.mu.Lock()
			if ver > 0 && ver > s.ver {
				s.ver = ver
			}
			s.mu.Unlock()
			s.loaded.Store(true)
			return nil
		}
		if st.Counts == nil {
			st.Counts = map[string]int64{}
		}
		if st.Sent == nil {
			st.Sent = map[string]int64{}
		}
		if st.SentBy == nil {
			st.SentBy = map[string]int64{}
		}
		if st.Answered == nil {
			st.Answered = map[string]int64{}
		}
	}
	s.mu.Lock()
	mergeSurveys(&s.st, &st)
	if notFound {
		s.ver = -1
	} else if ver > 0 && ver > s.ver {
		s.ver = ver
	}
	s.mu.Unlock()
	s.loaded.Store(true)
	return nil
}

func mergeSurveys(dst, remote *surveyState) {
	dst.SentTotal = max(dst.SentTotal, remote.SentTotal)
	dst.AnsweredTotal = max(dst.AnsweredTotal, remote.AnsweredTotal)
	for k, v := range remote.Counts {
		dst.Counts[k] = max(dst.Counts[k], v)
	}
	for k, v := range remote.Sent {
		dst.Sent[k] = max(dst.Sent[k], v)
	}
	for k, tg := range remote.SentBy {
		if dst.SentBy[k] == 0 && tg > 0 {
			dst.SentBy[k] = tg
		}
	}
	for k, v := range remote.Answered {
		dst.Answered[k] = max(dst.Answered[k], v)
	}
	if len(dst.Recent) == 0 && len(remote.Recent) > 0 {
		dst.Recent = slices.Clone(remote.Recent)
	}
}

func (s *Surveys) Run(ctx context.Context) {
	delay := time.Second
	for !s.loaded.Load() {
		if err := s.Load(ctx); err != nil {
			s.log.Warn("surveys: initial load failed", "err", err)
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
			_ = s.Flush(fctx)
			cancel()
			return
		case <-t.C:
			if err := s.Flush(ctx); err != nil {
				s.log.Warn("surveys: flush failed", "err", err)
			}
		}
	}
}

func pruneSurveyStateToFit(st *surveyState, now time.Time, limit int) ([]byte, error) {
	sentCutoff := now.Add(-surveySentTTL).Unix()
	ansCutoff := now.Add(-surveyAnswerTTL).Unix()
	for k, ts := range st.Sent {
		if ts > 0 && ts < sentCutoff {
			delete(st.Sent, k)
			delete(st.SentBy, k)
		}
	}
	for k := range st.SentBy {
		if st.Sent[k] == 0 {
			delete(st.SentBy, k)
		}
	}
	for k, ts := range st.Answered {
		if ts > 0 && ts < ansCutoff {
			delete(st.Answered, k)
		}
	}
	raw, err := json.Marshal(st)
	if err != nil || len(raw) <= limit {
		return raw, err
	}
	evictOldest := func(m map[string]int64, companion map[string]int64) error {
		type entry struct {
			k  string
			ts int64
		}
		list := make([]entry, 0, len(m))
		for k, ts := range m {
			list = append(list, entry{k: k, ts: ts})
		}
		slices.SortFunc(list, func(a, b entry) int {
			if a.ts != b.ts {
				if a.ts < b.ts {
					return -1
				}
				return 1
			}
			return strings.Compare(a.k, b.k)
		})
		for idx := 0; len(raw) > limit && idx < len(list); {
			excess := len(raw) - limit
			saved := 0
			for idx < len(list) && (saved == 0 || saved < excess) {
				delete(m, list[idx].k)
				if companion != nil {
					delete(companion, list[idx].k)
				}
				saved += 24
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
	if err := evictOldest(st.Answered, nil); err != nil {
		return nil, err
	}
	if len(raw) > limit {
		if err := evictOldest(st.Sent, st.SentBy); err != nil {
			return nil, err
		}
	}
	return raw, nil
}

func (s *Surveys) Flush(ctx context.Context) error {
	if s.kv == nil {
		return nil
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if !s.loaded.Load() {
		if err := s.loadLocked(ctx); err != nil {
			return err
		}
	}
	prunedRetry := false
	for range 3 {
		s.mu.Lock()
		if !s.dirty {
			s.mu.Unlock()
			return nil
		}
		body, err := pruneSurveyStateToFit(&s.st, s.now(), maxSurveyBytes)
		ver := s.ver
		gen := s.gen
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if ver == 0 {
			ver = -1
		}
		newVer, err := s.kv.Put(ctx, surveysKey, body, ver, 0)
		if errors.Is(err, ErrConflict) {
			if loadErr := s.loadLocked(ctx); loadErr != nil {
				return loadErr
			}
			continue
		}
		if isPermanentKVError(err) {
			if !prunedRetry && strings.Contains(err.Error(), "HTTP 413") && len(body) > 4<<10 {
				prunedRetry = true
				s.mu.Lock()
				body2, pErr := pruneSurveyStateToFit(&s.st, s.now(), len(body)/2)
				ver2 := s.ver
				gen2 := s.gen
				s.mu.Unlock()
				if pErr == nil && len(body2) < len(body) {
					if ver2 == 0 {
						ver2 = -1
					}
					newVer2, err2 := s.kv.Put(ctx, surveysKey, body2, ver2, 0)
					if err2 == nil {
						s.mu.Lock()
						if newVer2 > s.ver {
							s.ver = newVer2
						}
						if s.gen == gen2 {
							s.dirty = false
						}
						s.mu.Unlock()
						return nil
					}
					if errors.Is(err2, ErrConflict) {
						if loadErr := s.loadLocked(ctx); loadErr != nil {
							return loadErr
						}
						continue
					}
					err = err2
				}
			}
			if isPermanentKVError(err) {
				s.mu.Lock()
				s.dirty = false
				s.mu.Unlock()
				s.log.Error("surveys: permanent KV write error, pausing flush until next change", "bytes", len(body), "err", err)
			}
			return err
		}
		if err != nil {
			return err
		}
		s.mu.Lock()
		if newVer > s.ver {
			s.ver = newVer
		}
		if s.gen == gen {
			s.dirty = false
		}
		s.mu.Unlock()
		return nil
	}
	return ErrConflict
}

func surveySubKey(subID int64) string { return strconv.FormatInt(subID, 10) }

// WasSent reports whether a survey prompt has already been queued for subID.
func (s *Surveys) WasSent(subID int64) bool {
	if subID <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Sent[surveySubKey(subID)] != 0
}

// MarkSent records that a survey prompt was sent for subID to recipient tgID (idempotent).
func (s *Surveys) MarkSent(subID, tgID, now int64) bool {
	if subID <= 0 || tgID <= 0 {
		return false
	}
	k := surveySubKey(subID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Sent[k] != 0 {
		return false
	}
	s.st.Sent[k] = now
	s.st.SentBy[k] = tgID
	s.st.SentTotal++
	s.dirty = true
	s.gen++
	return true
}

// RecordAnswer records a subscriber's survey response once per trial subscription.
// Verifies that subID was actually sent to tgID (preventing cross-user vote hijacking).
func (s *Surveys) RecordAnswer(subID, tgID int64, name, optID, label string, now int64) bool {
	if subID <= 0 || tgID <= 0 || optID == "" {
		return false
	}
	key := surveySubKey(subID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Sent[key] == 0 {
		return false
	}
	if owner := s.st.SentBy[key]; owner > 0 && owner != tgID {
		return false
	}
	if s.st.Answered[key] != 0 {
		return false
	}
	s.st.Answered[key] = now
	s.st.AnsweredTotal++
	s.st.Counts[optID]++
	rec := SurveyRecent{
		TgID:     tgID,
		Name:     cut(name, maxChatName),
		OptionID: optID,
		Label:    label,
		At:       now,
	}
	s.st.Recent = append([]SurveyRecent{rec}, s.st.Recent...)
	if len(s.st.Recent) > maxSurveyRecent {
		s.st.Recent = s.st.Recent[:maxSurveyRecent]
	}
	s.dirty = true
	s.gen++
	return true
}

// Summary returns aggregated counts aligned with cfg.Options plus any historical option IDs.
func (s *Surveys) Summary(cfg SurveyConfig) SurveySummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := SurveySummary{
		Sent:     s.st.SentTotal,
		Answered: s.st.AnsweredTotal,
		Options:  make([]SurveyOptionStat, 0, len(cfg.Options)),
		Recent:   slices.Clone(s.st.Recent),
	}
	seen := map[string]bool{}
	for _, o := range cfg.Options {
		out.Options = append(out.Options, SurveyOptionStat{
			ID:    o.ID,
			Label: o.Label,
			Count: s.st.Counts[o.ID],
		})
		seen[o.ID] = true
	}
	var extra []string
	for id, cnt := range s.st.Counts {
		if !seen[id] && cnt > 0 {
			extra = append(extra, id)
		}
	}
	slices.Sort(extra)
	for _, id := range extra {
		out.Options = append(out.Options, SurveyOptionStat{
			ID:    id,
			Label: id,
			Count: s.st.Counts[id],
		})
	}
	if out.Recent == nil {
		out.Recent = []SurveyRecent{}
	}
	return out
}

// Reset clears aggregated survey counters and recent responses while keeping Sent/Answered dedup keys intact.
// Serialized via writeMu with CAS retries so concurrent Flush cannot resurrect cleared stats via mergeSurveys.
func (s *Surveys) Reset(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.kv == nil {
		s.mu.Lock()
		s.st.SentTotal = 0
		s.st.AnsweredTotal = 0
		s.st.Counts = map[string]int64{}
		s.st.Recent = []SurveyRecent{}
		s.dirty = false
		s.gen++
		s.mu.Unlock()
		return nil
	}
	if !s.loaded.Load() {
		if err := s.loadLocked(ctx); err != nil {
			return err
		}
	}
	for range 3 {
		s.mu.Lock()
		next := surveyState{
			Counts:   map[string]int64{},
			Sent:     make(map[string]int64, len(s.st.Sent)),
			SentBy:   make(map[string]int64, len(s.st.SentBy)),
			Answered: make(map[string]int64, len(s.st.Answered)),
			Recent:   []SurveyRecent{},
		}
		for k, v := range s.st.Sent {
			next.Sent[k] = v
		}
		for k, v := range s.st.SentBy {
			next.SentBy[k] = v
		}
		for k, v := range s.st.Answered {
			next.Answered[k] = v
		}
		body, err := pruneSurveyStateToFit(&next, s.now(), maxSurveyBytes)
		ver := s.ver
		gen := s.gen
		s.mu.Unlock()
		if err != nil {
			return err
		}
		if ver == 0 {
			ver = -1
		}
		newVer, err := s.kv.Put(ctx, surveysKey, body, ver, 0)
		if errors.Is(err, ErrConflict) {
			if loadErr := s.loadLocked(ctx); loadErr != nil {
				return loadErr
			}
			continue
		}
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.st.SentTotal = 0
		s.st.AnsweredTotal = 0
		s.st.Counts = map[string]int64{}
		s.st.Recent = []SurveyRecent{}
		if newVer > s.ver {
			s.ver = newVer
		}
		if s.gen == gen {
			s.dirty = false
		}
		s.gen++
		s.mu.Unlock()
		return nil
	}
	return ErrConflict
}
