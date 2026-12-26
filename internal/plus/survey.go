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
	Answered      map[string]int64 `json:"answered,omitempty"`
	Recent        []SurveyRecent   `json:"recent,omitempty"`
}

func emptySurveyState() surveyState {
	return surveyState{
		Counts:   map[string]int64{},
		Sent:     map[string]int64{},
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

	mu    sync.Mutex
	st    surveyState
	ver   int64
	dirty bool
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
	}
}

func (s *Surveys) Loaded() bool { return s.loaded.Load() }

func (s *Surveys) Load(ctx context.Context) error {
	if s.kv == nil {
		s.loaded.Store(true)
		return nil
	}
	raw, ver, err := s.kv.Get(ctx, surveysKey)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	st := emptySurveyState()
	if err == nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, &st); err != nil {
			return fmt.Errorf("surveys: decode: %w", err)
		}
		if st.Counts == nil {
			st.Counts = map[string]int64{}
		}
		if st.Sent == nil {
			st.Sent = map[string]int64{}
		}
		if st.Answered == nil {
			st.Answered = map[string]int64{}
		}
	}
	s.mu.Lock()
	mergeSurveys(&s.st, &st)
	s.ver = ver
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

func (s *Surveys) Flush(ctx context.Context) error {
	if s.kv == nil {
		return nil
	}
	for range 3 {
		s.mu.Lock()
		if !s.dirty {
			s.mu.Unlock()
			return nil
		}
		cutoff := s.now().Add(-180 * 24 * time.Hour).Unix()
		for k, ts := range s.st.Sent {
			if ts > 0 && ts < cutoff {
				delete(s.st.Sent, k)
			}
		}
		for k, ts := range s.st.Answered {
			if ts > 0 && ts < cutoff {
				delete(s.st.Answered, k)
			}
		}
		body, err := json.Marshal(s.st)
		ver := s.ver
		s.mu.Unlock()
		if err != nil {
			return err
		}
		newVer, err := s.kv.Put(ctx, surveysKey, body, ver, 0)
		if errors.Is(err, ErrConflict) {
			if loadErr := s.Load(ctx); loadErr != nil {
				return loadErr
			}
			continue
		}
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.ver = newVer
		s.dirty = false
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

// MarkSent records that a survey prompt was sent for subID (idempotent).
func (s *Surveys) MarkSent(subID, now int64) bool {
	if subID <= 0 {
		return false
	}
	k := surveySubKey(subID)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Sent[k] != 0 {
		return false
	}
	s.st.Sent[k] = now
	s.st.SentTotal++
	s.dirty = true
	return true
}

// RecordAnswer records a subscriber's survey response once per trial subscription.
// Returns false if this trial was already answered.
func (s *Surveys) RecordAnswer(subID, tgID int64, name, optID, label string, now int64) bool {
	if tgID <= 0 || optID == "" {
		return false
	}
	key := "tg:" + strconv.FormatInt(tgID, 10)
	if subID > 0 {
		key = surveySubKey(subID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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

// Reset clears aggregated survey counters and recent responses while keeping Sent dedup keys intact.
func (s *Surveys) Reset(ctx context.Context) error {
	s.mu.Lock()
	s.st.SentTotal = 0
	s.st.AnsweredTotal = 0
	s.st.Counts = map[string]int64{}
	s.st.Recent = []SurveyRecent{}
	s.dirty = true
	s.mu.Unlock()
	return s.Flush(ctx)
}
