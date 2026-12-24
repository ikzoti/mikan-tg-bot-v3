package tgbot

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
	"unicode"

	"mikanbot/internal/tgate"
	"mikanbot/internal/v3"
)

const (
	balanceHistoryShown = 5
	balanceMinorUnits   = 100
	topupMaxWholeDigits = 9
)

var topupSteps = []int64{100, 300, 500, 1000}

func (b *Bot) balanceBackend() (BalanceBackend, bool) {
	bb, ok := b.d.Backend.(BalanceBackend)
	return bb, ok
}

func (b *Bot) balanceEnabled(ctx context.Context, chat int64) bool {
	bb, ok := b.balanceBackend()
	if !ok {
		return false
	}
	bal, err := bb.Balance(ctx, chat)
	return err == nil && bal.Enabled
}

func (b *Bot) balanceButton(ctx context.Context, w *words, chat int64) (tgate.Button, bool) {
	bb, ok := b.balanceBackend()
	if !ok {
		return tgate.Button{}, false
	}
	bal, err := bb.Balance(ctx, chat)
	if err != nil || !bal.Enabled {
		return tgate.Button{}, false
	}
	label := w.balanceBtn
	if bal.Amount.Currency != "" && bal.Amount.Minor > 0 {
		label = fmt.Sprintf("%s (%s)", w.balanceBtn, formatBalanceMoney(w, bal.Amount))
	}
	return tgate.Button{Text: label, CallbackData: "bl"}, true
}

func formatBalanceMoney(w *words, m v3.Money) string {
	cur := strings.ToUpper(m.Currency)
	if cur == "" {
		cur = "RUB"
	}
	if cur == "XTR" {
		return w.price(m.Minor, "XTR")
	}
	if cur == "RUB" {
		return w.price(moneyToKopecks(m), "RUB")
	}
	return formatMoney(m)
}

func (b *Bot) balanceScreen(ctx context.Context, w *words, chat int64, notice string) (string, *tgate.Keyboard) {
	back := []tgate.Button{{Text: w.back, CallbackData: "m"}}
	bb, ok := b.balanceBackend()
	if !ok {
		return html.EscapeString(w.balanceOff), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{back}}
	}
	bal, err := bb.Balance(ctx, chat)
	if err != nil || !bal.Enabled {
		return html.EscapeString(w.balanceOff), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{back}}
	}
	lines := []string{"<b>" + html.EscapeString(fmt.Sprintf(w.balanceTitle, formatBalanceMoney(w, bal.Amount))) + "</b>", ""}
	if notice != "" {
		lines = append([]string{html.EscapeString(notice), ""}, lines...)
	}
	history, err := bb.BalanceHistory(ctx, chat, balanceHistoryShown)
	if err != nil {
		b.d.Log.Warn("telegram: balance history", "err", err)
	}
	for _, entry := range history {
		lines = append(lines, html.EscapeString(formatBalanceLine(w, entry)))
	}
	if len(history) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, html.EscapeString(w.balanceHint))
	return strings.Join(lines, "\n"), &tgate.Keyboard{InlineKeyboard: [][]tgate.Button{
		{{Text: w.topupButton, CallbackData: "bt"}},
		back,
	}}
}

func formatBalanceLine(w *words, e BalanceEntry) string {
	sign := "+"
	m := e.Amount
	if m.Minor < 0 {
		sign = "−"
		m.Minor = -m.Minor
	}
	kind := w.opAdjust
	switch e.Kind {
	case "topup":
		kind = w.opTopup
	case "spend":
		kind = w.opSpend
	case "refund":
		kind = w.opRefund
	}
	line := sign + formatBalanceMoney(w, m) + " · " + kind
	if e.Note != "" {
		line += " · " + e.Note
	}
	return line
}

func (b *Bot) topupScreen(ctx context.Context, cfg Config, w *words, chat int64, notice string) (string, *tgate.Keyboard) {
	bb, ok := b.balanceBackend()
	if !ok {
		return b.balanceScreen(ctx, w, chat, notice)
	}
	bal, err := bb.Balance(ctx, chat)
	if err != nil || !bal.Enabled {
		return b.balanceScreen(ctx, w, chat, notice)
	}
	draft, err := bb.TopupDraft(ctx, chat)
	if err != nil || draft == nil {
		return b.balanceScreen(ctx, w, chat, notice)
	}
	cancelRow := []tgate.Button{{Text: w.cancel, CallbackData: "bx"}}
	if draft.Amount == nil {
		lines := []string{"<b>" + html.EscapeString(w.topupTitle) + "</b>", "", html.EscapeString(w.topupAmountAsk)}
		if bounds := formatTopupBounds(w, bal); bounds != "" {
			lines = append(lines, html.EscapeString(bounds))
		}
		if notice != "" {
			lines = append([]string{html.EscapeString(notice), ""}, lines...)
		}
		var steps []tgate.Button
		cur := bal.Amount.Currency
		if cur == "" {
			cur = "RUB"
		}
		for _, step := range topupSteps {
			minor := step * balanceMinorUnits
			if (bal.TopupMin != nil && minor < bal.TopupMin.Minor) || (bal.TopupMax != nil && minor > bal.TopupMax.Minor) {
				continue
			}
			m := v3.Money{Minor: minor, Currency: cur, Exp: 2}
			steps = append(steps, tgate.Button{Text: formatBalanceMoney(w, m), CallbackData: "ba:" + strconv.FormatInt(minor, 10)})
		}
		var rows [][]tgate.Button
		if len(steps) > 0 {
			rows = append(rows, steps)
		}
		rows = append(rows, cancelRow)
		return strings.Join(lines, "\n"), &tgate.Keyboard{InlineKeyboard: rows}
	}

	parts := []string{"<b>" + html.EscapeString(fmt.Sprintf(w.topupPay, formatBalanceMoney(w, *draft.Amount))) + "</b>"}
	rows := [][]tgate.Button{cancelRow}
	if strings.TrimSpace(draft.Details) != "" {
		parts = append(parts, render(draft.Details, map[string]string{"brand": b.brand(ctx)}))
	} else if sup := b.menuSupport(ctx, cfg); sup != "" {
		rows = append([][]tgate.Button{{{Text: labelOf(cfg, "support", w.support), URL: sup}}}, rows...)
	}
	parts = append(parts, html.EscapeString(w.topupShot))
	text := strings.Join(parts, "\n\n")
	if notice != "" {
		text = html.EscapeString(notice) + "\n\n" + text
	}
	return text, &tgate.Keyboard{InlineKeyboard: rows}
}

func formatTopupBounds(w *words, bal AccountBalance) string {
	switch {
	case bal.TopupMin != nil && bal.TopupMax != nil:
		return fmt.Sprintf(w.topupFromTo, formatBalanceMoney(w, *bal.TopupMin), formatBalanceMoney(w, *bal.TopupMax))
	case bal.TopupMin != nil:
		return fmt.Sprintf(w.topupFrom, formatBalanceMoney(w, *bal.TopupMin))
	case bal.TopupMax != nil:
		return fmt.Sprintf(w.topupTo, formatBalanceMoney(w, *bal.TopupMax))
	}
	return ""
}

func (b *Bot) actTopupStart(ctx context.Context, w *words, chat int64) (string, string) {
	bb, ok := b.balanceBackend()
	if !ok {
		return "bl", w.balanceOff
	}
	if _, err := bb.StartTopup(ctx, chat, nil); err != nil {
		return topupRefusedNotice(w, "bl", err)
	}
	return "bt", ""
}

func (b *Bot) actTopupAmount(ctx context.Context, w *words, chat int64, arg string) (string, string) {
	bb, ok := b.balanceBackend()
	if !ok {
		return "bl", w.balanceOff
	}
	bal, err := bb.Balance(ctx, chat)
	if err != nil || !bal.Enabled {
		return "bl", ""
	}
	draft, err := bb.TopupDraft(ctx, chat)
	if err != nil {
		return "bl", w.payUnavailable
	}
	back := "bl"
	if draft != nil {
		back = "bt"
	}
	minor, parseErr := strconv.ParseInt(arg, 10, 64)
	if parseErr != nil || minor <= 0 {
		return back, w.topupBad
	}
	cur := bal.Amount.Currency
	exp := bal.Amount.Exp
	if cur == "" {
		cur = "RUB"
		exp = 2
	}
	amt := v3.Money{Minor: minor, Currency: cur, Exp: exp}
	if draft == nil {
		_, err = bb.StartTopup(ctx, chat, &amt)
	} else {
		_, err = bb.SetTopupAmount(ctx, chat, draft.Topup, amt)
	}
	if err != nil {
		return topupRefusedNotice(w, back, err)
	}
	return "bt", ""
}

func (b *Bot) actTopupCancel(ctx context.Context, w *words, chat int64) (string, string) {
	bb, ok := b.balanceBackend()
	if !ok {
		return "bl", ""
	}
	draft, err := bb.TopupDraft(ctx, chat)
	if err != nil {
		return "bl", w.payUnavailable
	}
	if draft != nil {
		if err := bb.CancelTopup(ctx, chat, draft.Topup); err != nil && !v3.IsCode(err, "topup_none") {
			return topupRefusedNotice(w, "bl", err)
		}
	}
	return "bl", w.topupCancelled
}

func hasPicture(m *tgate.Message) bool {
	return m != nil && (len(m.Photo) > 0 || m.Document != nil)
}

// parseTopupAmount reads "500", "500.50" or "500,5" as minor units (kopecks).
func parseTopupAmount(text string) (int64, bool) {
	text = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return -1
		case r == ',':
			return '.'
		}
		return r
	}, text)
	whole, frac, _ := strings.Cut(text, ".")
	if whole == "" || len(whole) > topupMaxWholeDigits || len(frac) > 2 || strings.Trim(whole+frac, "0123456789") != "" {
		return 0, false
	}
	minor, err := strconv.ParseInt(whole+(frac+"00")[:2], 10, 64)
	return minor, err == nil && minor > 0
}

// tryTopupMessage intercepts text amounts and receipt photos while a balance top-up draft is open.
func (b *Bot) tryTopupMessage(ctx context.Context, w *words, m *tgate.Message) (next, notice string, handled bool) {
	picture := hasPicture(m)
	minor, isAmount := parseTopupAmount(m.Text)
	if !picture && !isAmount {
		return "", "", false
	}
	bb, ok := b.balanceBackend()
	if !ok {
		return "", "", false
	}
	chat := m.Chat.ID
	draft, err := bb.TopupDraft(ctx, chat)
	if err != nil {
		return "", "", false
	}
	switch {
	case draft != nil && draft.Amount == nil && !picture:
		bal, err := bb.Balance(ctx, chat)
		if err != nil || !bal.Enabled {
			return "bl", "", true
		}
		cur := bal.Amount.Currency
		exp := bal.Amount.Exp
		if cur == "" {
			cur = "RUB"
			exp = 2
		}
		if _, err := bb.SetTopupAmount(ctx, chat, draft.Topup, v3.Money{Minor: minor, Currency: cur, Exp: exp}); err != nil {
			n, msg := topupRefusedNotice(w, "bt", err)
			return n, msg, true
		}
		return "bt", "", true
	case !picture:
		return "", "", false
	case draft == nil:
		if b.balanceEnabled(ctx, chat) {
			return "bl", w.topupFirst, true
		}
		return "", "", false
	case draft.Amount == nil:
		return "bt", w.topupFirst, true
	}
	if _, err := bb.SubmitTopup(ctx, chat, draft.Topup, m.MessageID); err != nil {
		if v3.IsCode(err, "photo_used") {
			return "bt", w.topupPhotoUsed, true
		}
		n, msg := topupRefusedNotice(w, "bl", err)
		return n, msg, true
	}
	return "bl", fmt.Sprintf(w.topupSent, formatBalanceMoney(w, *draft.Amount)), true
}

func topupRefusedNotice(w *words, next string, err error) (string, string) {
	switch {
	case v3.IsCode(err, "topup_amount"):
		return next, w.topupBad
	case v3.IsCode(err, "topup_many"):
		return next, w.topupMany
	case v3.IsCode(err, "balance_off"):
		return next, w.balanceOff
	case v3.IsCode(err, "topup_none"), v3.IsCode(err, "topup_gone"), v3.IsCode(err, "topup_currency"):
		return next, w.topupNone
	}
	return next, w.payUnavailable
}
