package tgbot

import (
	"context"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"

	"mikanbot/internal/plus"
	"mikanbot/internal/tgate"
)

// AlertSender is an optional backend capability for posting plain-text admin alerts (alerts:send).
type AlertSender interface {
	SendAlert(ctx context.Context, level, text, idempotencyKey string) error
}

func (b *Bot) surveyTick(ctx context.Context, now time.Time) {
	if b.x == nil || b.x.e.Surveys == nil || !b.x.e.Surveys.Loaded() || b.x.e.Users == nil || b.x.e.Chats == nil {
		return
	}
	cfg := b.x.set.Get().Survey
	if !cfg.Enabled || len(cfg.Options) == 0 || strings.TrimSpace(cfg.Question) == "" {
		return
	}
	byTg, at, err := b.x.e.Users.Snapshot()
	if err != nil || at.IsZero() {
		b.x.auto.warn(b.d.Log, "survey: post-trial survey needs panel subscriber list")
		return
	}
	t := now.Unix()
	delaySec := int64(max(1, cfg.DelayHours)) * 3600
	brand := b.brand(ctx)
	w := wordsFor(b.config(ctx).Lang)
	quiet := b.config(ctx).QuietNight

	for tg, subs := range byTg {
		if ch, ok := b.x.e.Chats.Get(tg); ok && ch.Blocked != 0 {
			continue
		}
		if hasAnyWorkingSub(subs) || hasAnyPaidSub(subs) {
			continue
		}
		for _, s := range subs {
			if !surveyEligibleSub(cfg, s, delaySec, t) || b.x.auto.subBackoffActive(s.ID, now) {
				continue
			}
			if b.x.e.Surveys.WasSent(s.ID) {
				continue
			}
			// Verify live state against panel before sending so newly paying customers are never surveyed.
			freshSubs, ferr := b.x.e.Users.FreshOfTg(ctx, tg)
			if ferr != nil {
				b.x.auto.markSubFailed(s.ID, now)
				break
			}
			if hasAnyWorkingSub(freshSubs) || hasAnyPaidSub(freshSubs) {
				break
			}
			idx := slices.IndexFunc(freshSubs, func(x plus.Sub) bool { return x.ID == s.ID })
			if idx < 0 || !surveyEligibleSub(cfg, freshSubs[idx], delaySec, t) {
				continue
			}
			fresh := freshSubs[idx]
			if !b.x.e.Surveys.MarkSent(fresh.ID, t) {
				continue
			}
			vars := b.msgVars(w, brand, tg, &fresh)
			vars["tg_id"] = strconv.FormatInt(tg, 10)
			text := render(cfg.Question, vars)
			if strings.TrimSpace(text) == "" {
				continue
			}
			rows := make([][]tgate.Button, 0, len(cfg.Options))
			prefix := "sv:" + strconv.FormatInt(fresh.ID, 10) + ":"
			for _, o := range cfg.Options {
				cb := prefix + o.ID
				if len(cb) > 64 {
					continue
				}
				rows = append(rows, []tgate.Button{{Text: o.Label, CallbackData: cb}})
			}
			if len(rows) == 0 {
				continue
			}
			kb := &tgate.Keyboard{InlineKeyboard: rows}
			silent := quiet && night(now)
			b.d.Outbox.Notice(tg, func(ctx context.Context, c *tgate.Client) error {
				_, err := c.Send(tgate.WithPriority(ctx, "notice"), tg, text, kb, silent)
				return err
			}, nil)
			break
		}
	}
}

func surveyEligibleSub(cfg plus.SurveyConfig, s plus.Sub, delaySec, now int64) bool {
	if s.ExpiresAt == nil || s.Works() || s.State == "disabled" {
		return false
	}
	if len(cfg.Tariffs) > 0 {
		if !slices.Contains(cfg.Tariffs, s.TariffName) {
			return false
		}
	} else if !s.IsTrial() {
		return false
	}
	exp := s.ExpiresAt.Unix()
	due := exp + delaySec
	if now < due || now-due > int64(staleDue/time.Second) {
		return false
	}
	if cfg.EnabledAt > 0 && due < cfg.EnabledAt {
		return false
	}
	return true
}

func hasAnyPaidSub(subs []plus.Sub) bool {
	for _, s := range subs {
		if s.IsPaid() {
			return true
		}
	}
	return false
}

func (b *Bot) onSurveyAnswer(ctx context.Context, q *tgate.CallbackQuery, rest string) {
	chat, msg := q.Message.Chat.ID, q.Message.MessageID
	b.answer(ctx, q.ID)
	if b.x == nil || b.x.e.Surveys == nil {
		return
	}
	subStr, optID, ok := strings.Cut(rest, ":")
	if !ok {
		optID = rest
		subStr = "0"
	}
	subID, _ := strconv.ParseInt(subStr, 10, 64)
	optID = strings.TrimSpace(optID)
	cfg := b.x.set.Get().Survey
	botCfg := b.config(ctx)
	w := wordsFor(botCfg.Lang)

	var chosen *plus.SurveyOption
	for i := range cfg.Options {
		if cfg.Options[i].ID == optID {
			chosen = &cfg.Options[i]
			break
		}
	}
	if chosen == nil {
		return
	}

	name := b.firstName(chat)
	if name == "" && q.From.FirstName != "" {
		name = q.From.FirstName
	}
	recorded := b.x.e.Surveys.RecordAnswer(subID, chat, name, chosen.ID, chosen.Label, b.d.Now().Unix())

	brand := b.brand(ctx)
	vars := map[string]string{
		"brand":      brand,
		"first_name": name,
		"tg_id":      strconv.FormatInt(chat, 10),
	}
	replyText := ""
	if strings.TrimSpace(chosen.Reply) != "" {
		replyText = render(chosen.Reply, vars)
	} else if w == &en {
		replyText = "Thanks for your feedback! 🙏"
	} else {
		replyText = "Спасибо за ответ! Это поможет сделать сервис лучше 🙏"
	}

	var kb *tgate.Keyboard
	if btn, ok := b.surveyActionButton(ctx, botCfg, w, chosen.Action); ok {
		kb = &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{{btn}}}
	}
	b.d.Outbox.Press(chat, "edit:"+strconv.FormatInt(chat, 10)+":"+strconv.FormatInt(msg, 10), func(ctx context.Context, c *tgate.Client) error {
		return c.Edit(ctx, chat, msg, replyText, kb)
	})

	if recorded && cfg.AlertAdmin {
		if alerter, ok := b.d.Backend.(AlertSender); ok {
			whoLabel := name
			if whoLabel == "" {
				whoLabel = fmt.Sprintf("tg:%d", chat)
			} else {
				whoLabel = fmt.Sprintf("%s (tg:%d)", whoLabel, chat)
			}
			alertText := fmt.Sprintf("Опрос после триала · %s выбрал: %s", whoLabel, chosen.Label)
			_ = alerter.SendAlert(ctx, "info", alertText, fmt.Sprintf("sv:%d:%d:%s", chat, subID, chosen.ID))
		}
	}
}

func (b *Bot) surveyActionButton(ctx context.Context, cfg Config, w *words, action string) (tgate.Button, bool) {
	switch action {
	case "buy":
		if !b.canBuyNew(ctx) {
			return tgate.Button{}, false
		}
		lbl := "⚡ Посмотреть тарифы"
		if w == &en {
			lbl = "⚡ View plans"
		}
		return tgate.Button{Text: lbl, CallbackData: freshCode + ":b"}, true
	case "diagnose":
		lbl := "🛠 Не работает VPN?"
		if w == &en {
			lbl = "🛠 VPN not working?"
		}
		return tgate.Button{Text: lbl, CallbackData: freshCode + ":dg"}, true
	case "support":
		sup := b.menuSupport(ctx, cfg)
		if sup == "" {
			return tgate.Button{}, false
		}
		return tgate.Button{Text: labelOf(cfg, "support", w.support), URL: sup}, true
	case "promo":
		u := b.miniAppURL(ctx, cfg)
		if u == "" {
			return tgate.Button{}, false
		}
		lbl := "🎁 Ввести промокод"
		if w == &en {
			lbl = "🎁 Promo code"
		}
		return tgate.Button{Text: lbl, WebApp: &tgate.WebApp{URL: u + "#promocodes"}}, true
	case "menu":
		lbl := "🏠 Главное меню"
		if w == &en {
			lbl = "🏠 Main menu"
		}
		return tgate.Button{Text: lbl, CallbackData: freshCode + ":m"}, true
	}
	return tgate.Button{}, false
}

// formatSurveyPreview renders an HTML preview string (used in tests).
func formatSurveyPreview(question string, vars map[string]string) string {
	s := render(question, vars)
	if strings.TrimSpace(s) == "" {
		return html.EscapeString("—")
	}
	return s
}
