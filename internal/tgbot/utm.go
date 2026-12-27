package tgbot

import (
	"context"
	"fmt"
	"strings"

	"mikanbot/internal/events"
	"mikanbot/internal/plus"
)

// handleUTMStart attributes a new Telegram user arriving via /start ad_<code> on first touch.
// Existing subscribers are skipped so channel-post clicks don't inflate new-acquisition ROI/CR.
func (b *Bot) handleUTMStart(ctx context.Context, chat int64, rawCode string) {
	if b.x == nil || b.x.e.UTM == nil || chat <= 0 {
		return
	}
	code := strings.TrimSpace(rawCode)
	if f := strings.Fields(code); len(f) > 0 {
		code = f[0]
	}
	code = plus.NormalizeUTMCode(code)
	if code == "" {
		return
	}
	if b.d.Backend != nil {
		acc, err := b.d.Backend.Context(ctx, chat)
		if err != nil && !gone(err) {
			return
		}
		if err == nil && len(acc.Links) > 0 {
			return
		}
	}
	if b.x.e.Users != nil {
		if byTg, at, err := b.x.e.Users.Snapshot(); err == nil && !at.IsZero() && len(byTg[chat]) > 0 {
			return
		}
	}
	b.x.e.UTM.RecordClick(chat, code, b.nowTime().Unix())
}

// recordUTMTrial records a trial start for an attributed UTM user.
func (b *Bot) recordUTMTrial(tgID int64) {
	if b.x == nil || b.x.e.UTM == nil || tgID <= 0 {
		return
	}
	b.x.e.UTM.RecordTrial(tgID)
}

// recordUTMPayment records a real payment idempotently for an attributed UTM user.
func (b *Bot) recordUTMPayment(noticeID, tgID int64, p events.Payment) {
	if b.x == nil || b.x.e.UTM == nil || tgID <= 0 {
		return
	}
	now := b.nowTime().Unix()
	txKey := fmt.Sprintf("p:%d:%s:%d:%d", tgID, p.Kind, p.Amount, now/60)
	if noticeID > 0 {
		txKey = fmt.Sprintf("n:%d", noticeID)
	}
	b.x.e.UTM.RecordPayment(txKey, tgID, p.Amount, p.Currency, now)
}
