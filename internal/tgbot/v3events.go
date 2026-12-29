package tgbot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"time"

	"mikanbot/internal/db"
	"mikanbot/internal/events"
	"mikanbot/internal/tgate"
	"mikanbot/internal/v3"
)

// HandleNotice processes a Mikan v3 inbox "bot.notice" item (scope bot:notices).
// Panel sends these for payment confirmations, refunds, reminders, balance topups,
// and transfer outcomes so the bot holder can deliver styled/custom messages.
func (b *Bot) HandleNotice(ctx context.Context, id int64, n v3.BotNotice) error {
	if id != 0 && b.noticeAlreadyTold(id) {
		return nil
	}
	if n.TgID != 0 {
		ctx = WithTgID(ctx, n.TgID)
		if n.Account != "" && n.Interaction != "" {
			if rec, ok := b.d.Backend.(InteractionRecorder); ok {
				rec.RememberInteraction(n.TgID, n.Account, n.Interaction, 10*time.Minute)
			}
		}
		if n.Account != "" && b.x != nil {
			if b.x.e.Referrals != nil {
				b.x.e.Referrals.RecordAccount(n.TgID, n.Account)
			}
			if b.x.e.Chats != nil {
				b.x.e.Chats.BindAccount(n.TgID, n.Account)
			}
		}
	}
	// Handle panel-confirmed unlink responses without duplicating the panel's confirmation text
	// (matches official Mikan v0.5.4.0 telegrambot.ofUnlink).
	if ofUnlinkNotice(n) {
		b.markNoticeTold(id)
		if n.Type == "account.transfer.confirmed" && n.TgID != 0 {
			b.freshMenu(n.TgID, "")
		}
		return nil
	}
	cfg := b.config(ctx)
	w := wordsFor(cfg.Lang)

	switch n.Type {
	case "payment.paid", "payment.refunded":
		if n.TgID == 0 {
			return nil
		}
		b.invalidateUser(ctx, n.User)
		p := noticeToPayment(n)
		var u db.User
		if n.User != 0 {
			var err error
			if u, err = b.d.Backend.User(ctx, n.User); err != nil {
				if !gone(err) {
					return err
				}
				u = noticeFallbackUser(n)
			}
		}
		if n.Type == "payment.paid" {
			if u.ID == 0 {
				u = noticeFallbackUser(n)
			}
			if u.ID == 0 {
				return nil
			}
			b.paid(ctx, n.TgID, p, u)
			rawData, _ := json.Marshal(p)
			b.autoEvent(ctx, events.Event{
				ID: id, Type: events.PaymentPaid, At: b.d.Now(),
				UserID: u.ID, TgID: n.TgID, Data: rawData,
			}, u)
			if p.Kind == "new" || p.Created {
				b.scheduleNotConnected(ctx, n.TgID, u, b.d.Now())
			}
			termDays, _ := strconv.ParseInt(n.VarString("term_days"), 10, 64)
			if termDays <= 0 {
				termDays, _ = strconv.ParseInt(n.VarString("days"), 10, 64)
			}
			b.processReferralReward(ctx, id, n.TgID, p, u, termDays)
			b.recordUTMPayment(id, n.TgID, p)
		} else {
			b.refunded(ctx, n.TgID, p, u)
		}
		b.markNoticeTold(id)
		return nil

	case "trial.not_given":
		if n.TgID == 0 {
			return nil
		}
		ng := events.NotGiven{Refund: events.RefundedManually}
		if m, ok := n.VarMoney("amount"); ok {
			ng.Currency = strings.ToUpper(m.Currency)
			if ng.Currency == "XTR" {
				ng.Amount = m.Minor
			} else {
				ng.Amount = moneyToKopecks(m)
			}
		}
		if r := n.VarString("refund"); r != "" {
			ng.Refund = r
		}
		if ng.Refund == events.RefundedManually {
			b.trialNotGiven(ctx, n.TgID, ng)
		}
		b.markNoticeTold(id)
		return nil

	case "user.expiring", "user.expired", "traffic.90", "traffic.100":
		if n.TgID == 0 {
			b.markNoticeTold(id)
			return nil
		}
		ctx = WithTgID(ctx, n.TgID)
		b.invalidateUser(ctx, n.User)
		days, _ := strconv.Atoi(n.VarString("days"))
		noticePayload := events.Notice{Days: days}
		data, _ := json.Marshal(noticePayload)
		ev := events.Event{
			ID:     id,
			Type:   n.Type,
			At:     b.d.Now(),
			UserID: n.User,
			TgID:   n.TgID,
			Data:   data,
		}
		var u db.User
		if n.User != 0 {
			var err error
			if u, err = b.d.Backend.User(ctx, n.User); err != nil {
				if !gone(err) {
					return err
				}
				u = db.User{}
			}
		}
		if u.ID == 0 && n.User != 0 {
			if acc, err := b.d.Backend.Context(ctx, n.TgID); err == nil {
				for _, s := range acc.Links {
					if s.ID == n.User {
						u = s
						break
					}
				}
			}
		}
		if u.ID == 0 {
			u = noticeFallbackUser(n)
		}
		// Mikan panel already authenticated n.TgID on bot.notice; populate owner if pii was omitted.
		if u.SDKOwner == 0 {
			u.SDKOwner = n.TgID
		}
		if u.ID == 0 || (u.SDKLink != nil && u.SDKOwner != n.TgID) {
			b.markNoticeTold(id)
			return nil
		}
		b.deliverReminderNotice(ctx, ev, noticePayload, u)
		b.markNoticeTold(id)
		return nil

	case "balance.topup":
		if n.TgID == 0 {
			return nil
		}
		amt := ""
		if m, ok := n.VarMoney("amount"); ok {
			amt = formatMoney(m)
		}
		var text string
		if cfg.Lang == "en" {
			text = "✅ Balance topped up"
			if amt != "" {
				text += ": <b>" + html.EscapeString(amt) + "</b>"
			}
		} else {
			text = "✅ Баланс пополнен"
			if amt != "" {
				text += ": <b>" + html.EscapeString(amt) + "</b>"
			}
		}
		b.d.Outbox.Notice(n.TgID, func(ctx context.Context, c *tgate.Client) error {
			_, err := c.Send(ctx, n.TgID, text, nil, false)
			return err
		}, nil)
		b.markNoticeTold(id)
		return nil

	case "account.transfer.confirmed":
		if n.TgID == 0 {
			return nil
		}
		name := n.VarString("name")
		if name == "" {
			name = "VPN"
		}
		b.freshMenu(n.TgID, fmt.Sprintf(w.transferNotice, name))
		b.markNoticeTold(id)
		return nil

	case "account.transfer.declined":
		if n.TgID == 0 {
			return nil
		}
		b.d.Outbox.Notice(n.TgID, func(ctx context.Context, c *tgate.Client) error {
			_, err := c.Send(ctx, n.TgID, html.EscapeString(w.transferDeniedNew), nil, false)
			return err
		}, nil)
		b.markNoticeTold(id)
		return nil
	}
	return nil
}

// ofUnlinkNotice reports whether n is the panel's answer to an unlinking confirmation
// (as opposed to a transfer between accounts): on unlink, confirmed has State == nil
// and declined has State != nil.
func ofUnlinkNotice(n v3.BotNotice) bool {
	return (n.Type == "account.transfer.confirmed" && n.State == nil) ||
		(n.Type == "account.transfer.declined" && n.State != nil)
}

func (b *Bot) noticeAlreadyTold(id int64) bool {
	if id == 0 {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, seen := range b.toldNotices {
		if seen == id {
			return true
		}
	}
	return false
}

func (b *Bot) markNoticeTold(id int64) {
	if id == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, seen := range b.toldNotices {
		if seen == id {
			return
		}
	}
	if len(b.toldNotices) >= 256 {
		b.toldNotices = b.toldNotices[1:]
	}
	b.toldNotices = append(b.toldNotices, id)
}

// HandleV3Event delivers the admin's custom reaction (plus.Auto.Hooks) for an inbox "event".
// Supports three delivery destinations:
//  1. Mikan alerts:send (rule.Target == "alert", or node.* events with rule.Chat == 0)
//  2. Granted staff chat / forum topic (rule.Chat != 0, optional rule.ThreadID)
//  3. Subscriber private chat (ev.Subject.TgID)
func (b *Bot) HandleV3Event(ctx context.Context, v3Client *v3.Client, ev v3.EventEnvelope) error {
	if ev.Type == "node.down" || ev.Type == "node.up" {
		if name := extractNodeName(ev.Data); name != "" {
			b.RecordNodeStatus(name, ev.Type == "node.down", ev.At)
		}
	}
	if ev.Type == "trial.started" && ev.Subject.TgID != 0 {
		b.recordUTMTrial(ev.Subject.TgID)
	}
	if b.x == nil || b.x.e.Auto == nil {
		return nil
	}
	if (ev.Type == "trial.started" || ev.Type == "user.created") && ev.Subject.TgID != 0 && ev.Subject.User != 0 {
		evCtx := WithTgID(ctx, ev.Subject.TgID)
		u := db.User{ID: ev.Subject.User}
		if fetched, err := b.d.Backend.User(evCtx, ev.Subject.User); err == nil && fetched.ID != 0 {
			u = fetched
		} else if b.x.e.Users != nil {
			if sub, err := b.x.e.Users.One(ctx, ev.Subject.User); err == nil && sub.ID != 0 {
				u.Name = sub.Name
				if sub.TariffID != nil {
					u.TariffID = sql.NullInt64{Int64: *sub.TariffID, Valid: true}
				}
				u.UsedDown = sub.UsedBytes
			}
		}
		at := ev.At
		if at.IsZero() {
			at = b.d.Now()
		}
		b.scheduleNotConnected(evCtx, ev.Subject.TgID, u, at)
	}
	rule, ok := b.x.e.Auto.Get().Hooks[ev.Type]
	if !ok || !rule.On {
		return nil
	}
	pm := b.prepareMsg(ctx, rule.Message, "h."+ev.Type)
	vars := map[string]string{
		"brand":    pm.brand,
		"event":    ev.Type,
		"event_id": strconv.FormatInt(ev.ID, 10),
		"user_id":  strconv.FormatInt(ev.Subject.User, 10),
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(ev.Data, &fields)
	for key, raw := range fields {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			vars["data_"+key] = s
			continue
		}
		if string(raw) == "true" || string(raw) == "false" {
			vars["data_"+key] = string(raw)
			continue
		}
		var n json.Number
		if json.Unmarshal(raw, &n) == nil {
			vars["data_"+key] = n.String()
			continue
		}
		var m v3.Money
		if json.Unmarshal(raw, &m) == nil && m.Currency != "" {
			vars["data_"+key] = formatMoney(m)
			vars["data_"+key+"_currency"] = strings.ToUpper(m.Currency)
		}
	}

	// Route 1: Admin alert via POST /api/v1/addon/alerts (plain text, no links/buttons).
	if rule.Target == "alert" || (strings.HasPrefix(ev.Type, "node.") && rule.Chat == 0) {
		if v3Client == nil || !v3Client.HasScope("alerts:send") {
			return nil
		}
		level := "info"
		if ev.Type == "node.down" {
			level = "warn"
		}
		rendered := tgate.PlainText(render(rule.Message.Text, vars))
		if strings.TrimSpace(rendered) == "" {
			rendered = ev.Type
		}
		return v3Client.SendAlert(ctx, level, rendered, fmt.Sprintf("ev:%d:%s", ev.ID, ev.Type))
	}

	chat := rule.Chat
	if chat == 0 {
		chat = ev.Subject.TgID
	}
	if chat == 0 {
		return nil
	}
	vars["first_name"] = b.firstName(chat)
	vars["tg_id"] = strconv.FormatInt(chat, 10)

	// Route 2: Granted staff chat / forum topic (negative chat ID or explicit thread_id).
	if rule.ThreadID > 0 || chat < 0 {
		text := render(pm.m.Text, vars)
		if strings.TrimSpace(text) == "" {
			text = "—"
		}
		silent := pm.quiet && night(b.d.Now())
		done := make(chan error, 1)
		b.d.Outbox.Notice(chat, func(ctx context.Context, c *tgate.Client) error {
			_, err := c.SendToGranted(tgate.WithPriority(ctx, "notice"), chat, rule.ThreadID, text, nil, silent)
			return err
		}, func(err error) { done <- err })
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			var ae *tgate.APIError
			if errors.As(err, &ae) && (ae.Code == 400 || ae.Code == 403) {
				b.d.Log.Warn("v3 event message refused", "event", ev.ID, "type", ev.Type, "telegram_code", ae.Code)
				return nil
			}
			return err
		}
	}

	// Route 3: Private subscriber chat.
	if ev.Subject.TgID == chat {
		pm.subject = ev.Subject.User
	}
	done := make(chan error, 1)
	b.queueAdmin(chat, pm, vars, ev.Subject.User != 0 && chat == ev.Subject.TgID, "notice", func(err error) { done <- err })
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		var ae *tgate.APIError
		if errors.As(err, &ae) && (ae.Code == 400 || ae.Code == 403) {
			b.d.Log.Warn("v3 event message refused", "event", ev.ID, "type", ev.Type, "telegram_code", ae.Code)
			return nil
		}
		return err
	}
}

func noticeToPayment(n v3.BotNotice) events.Payment {
	p := events.Payment{
		Kind:       n.VarString("kind"),
		TariffName: n.VarString("title"),
	}
	if p.TariffName == "" {
		p.TariffName = n.VarString("tariff")
	}
	if p.TariffName == "" {
		p.TariffName = n.VarString("tariff_name")
	}
	if m, ok := n.VarMoney("amount"); ok {
		p.Currency = strings.ToUpper(m.Currency)
		if p.Currency == "XTR" {
			p.Amount = m.Minor
		} else {
			p.Amount = moneyToKopecks(m)
		}
	}
	if (n.Created != nil && *n.Created) || strings.EqualFold(n.VarString("created"), "true") || p.Kind == "new" {
		p.Created = true
	}
	st := n.StateString()
	if (n.Disabled != nil && *n.Disabled) || strings.EqualFold(n.VarString("disabled"), "true") || st == "disabled" || st == "off" {
		p.Disabled = true
	}
	return p
}

func noticeFallbackUser(n v3.BotNotice) db.User {
	if n.User == 0 {
		return db.User{}
	}
	placeholder := "{{mikan:sub_link:" + strconv.FormatInt(n.User, 10) + "}}"
	st := n.StateString()
	if st == "off" {
		st = "disabled"
	}
	u := db.User{
		SDKLink:  &placeholder,
		SDKOwner: n.TgID,
		ID:       n.User,
		Name:     n.VarString("name"),
		Status:   st,
	}
	if n.TariffID > 0 {
		u.TariffID = sql.NullInt64{Int64: n.TariffID, Valid: true}
	}
	if n.ExpiresAt != nil {
		u.ExpiresAt = sql.NullInt64{Int64: n.ExpiresAt.Unix(), Valid: true}
	}
	return u
}
