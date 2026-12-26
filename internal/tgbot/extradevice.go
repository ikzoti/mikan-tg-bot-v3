package tgbot

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"mikanbot/internal/billing"
	"mikanbot/internal/db"
	"mikanbot/internal/tgate"
)

// One more device for the shown subscription (official Mikan v0.5.3.1 Shop.DeviceOfferFor /
// Shop.DeviceInvoice). Callback data: e (or e:d when opened from Devices),
// ep:<userID>:<provider> (or ep:<userID>:<provider>:d; legacy ep:<provider> still accepted).

const deviceShortWarnWindow = 7 * 24 * time.Hour

// deviceOffer returns the extra-device offer for subscription userID; ok is false when not offered.
func (b *Bot) deviceOffer(ctx context.Context, userID int64) (billing.DeviceOffer, billing.Available, bool) {
	o, av, ok, err := b.d.Backend.Shop().DeviceOfferFor(ctx, userID)
	if err != nil {
		b.d.Log.Warn("telegram: device offer", "user", userID, "err", err)
		return o, av, false
	}
	return o, av, ok
}

// extraDevice draws the screens of buying one more device for subscription u.
func (b *Bot) extraDevice(ctx context.Context, w *words, chat int64, u db.User, cmd, arg, notice string) (string, *tgate.Keyboard) {
	fromDevices := arg == "d"
	backCode := "s"
	if fromDevices {
		backCode = "d"
	}
	back := []tgate.Button{{Text: w.back, CallbackData: backCode}}
	if cmd == "ep" {
		targetID := u.ID
		provCode := arg
		retCode := "e"
		// Parse ep:<userID>:<provider>[:d] while preserving legacy ep:<provider> format.
		if first, rest, hasColon := strings.Cut(arg, ":"); hasColon {
			if parsedID, err := strconv.ParseInt(first, 10, 64); err == nil && parsedID > 0 {
				if parsedID != u.ID {
					// User switched subscriptions after opening this screen; refuse charging the wrong sub.
					return html.EscapeString(w.deviceGone), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{{{Text: w.back, CallbackData: "s"}}}}
				}
				targetID = parsedID
				provCode = rest
				if p, tail, ok := strings.Cut(rest, ":"); ok {
					provCode = p
					if tail == "d" {
						retCode = "e:d"
					}
				}
			}
		}
		return b.deviceInvoice(ctx, w, chat, targetID, provCode, []tgate.Button{{Text: w.back, CallbackData: retCode}})
	}
	o, av, ok := b.deviceOffer(ctx, u.ID)
	if !ok {
		return html.EscapeString(w.deviceGone), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{back}}
	}
	byDays := o.ByDays
	if !byDays && u.TariffID.Valid {
		if t, err := b.d.Backend.Tariff(ctx, u.TariffID.Int64); err == nil {
			byDays = t.DevicePriceByDays
		}
	}
	termNote := ""
	shortWarn := ""
	switch {
	case o.Keep:
		if byDays && (w.deviceKeep == ru.deviceKeep || w.deviceKeep == en.deviceKeep) {
			if u.ExpiresAt.Valid {
				termNote = w.deviceKeepByDays
			} else {
				termNote = w.deviceKeepByDaysForever
			}
		} else {
			termNote = w.deviceKeep
		}
	case o.Expiry.Valid:
		expTime := time.Unix(o.Expiry.Int64, 0).UTC()
		termNote = fmt.Sprintf(w.deviceUntil, w.date(expTime))
		if byDays && w.deviceByDaysNote != "" {
			termNote += "\n" + w.deviceByDaysNote
		}
		if rem := expTime.Sub(b.d.Now()); rem > 0 && rem < deviceShortWarnWindow && w.deviceShortWarn != "" {
			daysLeft := max(1, int((rem+24*time.Hour-time.Second)/(24*time.Hour)))
			warnTpl := w.deviceShortWarn
			if byDays && (w.deviceShortWarn == ru.deviceShortWarn || w.deviceShortWarn == en.deviceShortWarn) {
				warnTpl = w.deviceShortWarnByDays
			}
			shortWarn = fmt.Sprintf(warnTpl, w.days(daysLeft))
		}
	}
	left := o.Max - o.Extra
	leftNote := ""
	if o.Max > 0 && left > 0 {
		leftNote = fmt.Sprintf(w.deviceLeft, left)
	}
	prefix := "ep:" + strconv.FormatInt(u.ID, 10) + ":"
	payRows := w.payButtons(prefix, o.Stars, o.Rub, av.Restrict(o.Methods), b.addonName(ctx))
	if fromDevices {
		for i := range payRows {
			for j := range payRows[i] {
				if len(payRows[i][j].CallbackData)+2 <= 64 {
					payRows[i][j].CallbackData += ":d"
				}
			}
		}
	}
	kb := &tgate.Keyboard{InlineKeyboard: append(payRows, back)}

	if text, ok := b.deviceScreenText(ctx, w, u, o, termNote, leftNote, shortWarn, left, notice); ok {
		return text, kb
	}
	lines := []string{"<b>" + html.EscapeString(fmt.Sprintf(w.deviceTitle, u.Name)) + "</b>", "",
		html.EscapeString(fmt.Sprintf(w.deviceNow, o.Limit, o.Limit+1))}
	if termNote != "" {
		lines = append(lines, html.EscapeString(termNote))
	}
	if leftNote != "" {
		lines = append(lines, html.EscapeString(leftNote))
	}
	if shortWarn != "" {
		lines = append(lines, "", html.EscapeString(shortWarn))
	}
	if notice != "" {
		lines = append([]string{html.EscapeString(notice), ""}, lines...)
	}
	lines = append(lines, "", html.EscapeString(w.payHow))
	return strings.Join(lines, "\n"), kb
}

func confirmPendingNotice(lang string) string {
	if lang == "en" {
		return "⏳ Please confirm the action using the panel button sent in this chat."
	}
	return "⏳ Подтвердите действие кнопкой панели, отправленной в этот чат."
}

func balancePaidText(w *words, amount int64, currency, done string) string {
	if w == &en {
		return fmt.Sprintf("✅ Balance payment received (%s) — %s.", html.EscapeString(w.price(amount, currency)), html.EscapeString(done))
	}
	return fmt.Sprintf("✅ Оплата с баланса получена (%s) — %s.", html.EscapeString(w.price(amount, currency)), html.EscapeString(done))
}

// deviceInvoice opens the invoice for one more device; runs in the per-chat update worker before Outbox.
func (b *Bot) deviceInvoice(ctx context.Context, w *words, chat, userID int64, code string, back []tgate.Button) (string, *tgate.Keyboard) {
	provider, ok := providerOf(code)
	if !ok {
		return html.EscapeString(w.payUnavailable), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{back}}
	}
	p, err := b.d.Backend.Shop().DeviceInvoice(ctx, billing.DeviceRequest{TgID: chat, UserID: userID, Provider: provider})
	if errors.Is(err, ErrConfirmationPending) {
		return html.EscapeString(confirmPendingNotice(b.lang(ctx))), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{{{Text: w.back, CallbackData: "s"}}}}
	}
	if err != nil {
		msg := w.payError(err)
		if msg == w.notForSale {
			msg = w.deviceGone
		}
		return html.EscapeString(msg), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{back}}
	}
	if p.PayUrl == "" && p.Provider == billing.Balance {
		return balancePaidText(w, p.Amount, p.Currency, w.payDevice),
			&tgate.Keyboard{InlineKeyboard: [][]tgate.Button{{{Text: w.back, CallbackData: "s"}}}}
	}
	if !tgate.SafeURL(p.PayUrl) {
		return html.EscapeString(w.payUnavailable), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{back}}
	}
	text := fmt.Sprintf(html.EscapeString(w.invoice), html.EscapeString(p.TariffName), html.EscapeString(w.price(p.Amount, p.Currency)), html.EscapeString(w.payDevice))
	return text, &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{{{Text: fmt.Sprintf(w.payButton, w.price(p.Amount, p.Currency)), URL: p.PayUrl}}, back}}
}

func (b *Bot) deviceScreenText(ctx context.Context, w *words, u db.User, o billing.DeviceOffer, termNote, leftNote, shortWarn string, left int64, notice string) (string, bool) {
	tpl := b.tpl(tplDevice)
	if tpl == "" {
		return "", false
	}
	price := w.cheapest(billing.Offer{Stars: o.Stars, Rub: o.Rub})
	leftNum := ""
	if o.Max > 0 && left > 0 {
		leftNum = strconv.FormatInt(left, 10)
	}
	text := fillTemplate(tpl, map[string]string{
		"title":      fmt.Sprintf(w.deviceTitle, u.Name),
		"name":       u.Name,
		"brand":      b.brand(ctx),
		"now":        fmt.Sprintf(w.deviceNow, o.Limit, o.Limit+1),
		"limit":      strconv.FormatInt(o.Limit, 10),
		"next":       strconv.FormatInt(o.Limit+1, 10),
		"term":       termNote,
		"left":       leftNote,
		"left_num":   leftNum,
		"short_warn": shortWarn,
		"price":      price,
		"question":   w.payHow,
	}, nil)
	return withNoticeHTML(notice, text), true
}
