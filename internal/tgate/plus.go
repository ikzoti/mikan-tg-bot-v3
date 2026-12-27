package tgate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

// The bot's additions to the client (not in mikan): the look of what the bot sends.

// SetSuppressButtonStyle controls whether inline button "style" (color) is stripped
// before sending. Mikan v3.0 Bot API proxy allows icon_custom_emoji_id and <tg-emoji>,
// while "style" is currently outside the closed 3.0 button field list.
func (c *Client) SetSuppressButtonStyle(on bool) {
	c.suppressButtonStyle = on
}

// Decorate sets what dresses the body of every call before it goes: dress gets the method
// and the JSON body and gives the body to send instead, ok false to send it as it is.
// refused hears of a dressed body Telegram turned down; the plain one went in its place.
// Set it before the client is used.
func (c *Client) Decorate(dress func(method string, body []byte) ([]byte, bool), refused func(method string, err error)) {
	c.decorate, c.refused = dress, refused
}

// IsMediaError reports whether Telegram returned a 400 error caused by an invalid, unreachable,
// or incompatible media attachment or caption (as opposed to custom emoji / button look).
func IsMediaError(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	d := strings.ToLower(ae.Description)
	if ae.Code == 403 && strings.Contains(d, "bot_method_denied") {
		return true
	}
	if ae.Code != 400 {
		return false
	}
	for _, s := range []string{
		"wrong type of the web page content",
		"failed to get http url content",
		"wrong file identifier",
		"wrong remote file identifier",
		"wrong http url",
		"invalid file http url",
		"webpage_curl_failed",
		"webpage_media_empty",
		"media_caption_too_long",
		"photo_invalid_dimensions",
		"photo_ext_invalid",
		"wrong file",
		"file is too big",
	} {
		if strings.Contains(d, s) {
			return true
		}
	}
	return false
}

// IsProxyPolicyError reports whether a 403 error came from Mikan's Bot API proxy policy
// (e.g. link_host_denied, bot_method_denied, scope_denied) rather than Telegram blocking the bot.
func IsProxyPolicyError(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != 403 {
		return false
	}
	d := strings.ToLower(ae.Description)
	for _, code := range []string{
		"link_host_denied",
		"bot_method_denied",
		"scope_denied",
		"grant_suspended",
		"chat_denied",
		"placeholder_denied",
		"interaction_required",
		"interaction_expired",
	} {
		if strings.Contains(d, code) {
			return true
		}
	}
	return false
}

// IsLinkHostDenied reports whether Mikan's Bot API proxy rejected a link in the message (403 link_host_denied).
func IsLinkHostDenied(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Code == 403 && strings.Contains(strings.ToLower(ae.Description), "link_host_denied")
}

// IsUserBlocked reports whether Telegram returned a 403 indicating the subscriber blocked the bot
// or deactivated their account (explicitly excluding Mikan v3 Bot API proxy policy 403s).
func IsUserBlocked(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) || ae.Code != 403 {
		return false
	}
	return !IsProxyPolicyError(err)
}

// Refused: Telegram turned the request down as bad (400), for a reason the look may have
// caused. An edit to the same content, a message that is gone, or a bad media attachment is
// not one: resending without look would either break the chat or fail with the same error.
func Refused(err error) bool {
	var ae *APIError
	if !errors.As(err, &ae) {
		return false
	}
	d := strings.ToLower(ae.Description)
	if ae.Code == 403 && strings.Contains(d, "bot_method_denied") {
		return true
	}
	if IsMediaError(err) {
		return false
	}
	if ae.Code != 400 {
		return false
	}
	for _, s := range []string{"message is not modified", "message to edit not found", "message can't be edited",
		"message to delete not found", "chat not found", "query is too old"} {
		if strings.Contains(d, s) {
			return false
		}
	}
	return true
}

type priorityKey struct{}

// WithPriority marks the calls made with ctx for the lane of the panel's outbox they belong
// in: "notice" or "bulk" (a broadcast). The Bot API proxy sends replies before them.
func WithPriority(ctx context.Context, p string) context.Context {
	return context.WithValue(ctx, priorityKey{}, p)
}

func priorityOf(ctx context.Context) string {
	p, _ := ctx.Value(priorityKey{}).(string)
	return p
}

// ShareURLDenied reports whether the Bot API proxy previously rejected https://t.me/share/url
// with 403 link_host_denied so referral screens can use the forwardable card fallback directly.
func (c *Client) ShareURLDenied() bool {
	return c != nil && c.shareURLDenied.Load()
}

// ResetShareURLDenied clears the sticky share-URL denial flag (called on configure/grant updates
// so whitelisting t.me in link_hosts takes effect without restarting the container).
func (c *Client) ResetShareURLDenied() {
	if c != nil {
		c.shareURLDenied.Store(false)
	}
}

func isReferralShareURL(raw string) bool {
	if !strings.HasPrefix(raw, "https://t.me/share/url?") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.Contains(u.Query().Get("url"), "start=ref_")
}

// rewriteShareURLToCallback replaces referral https://t.me/share/url?... inline buttons with
// callback_data "rf:share" while preserving label, icon_custom_emoji_id, and style.
func rewriteShareURLToCallback(body []byte) ([]byte, bool) {
	if !bytes.Contains(body, []byte("https://t.me/share/url?")) {
		return nil, false
	}
	var in map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&in) != nil {
		return nil, false
	}
	changed := false
	if rm, ok := in["reply_markup"].(map[string]any); ok {
		rows, _ := rm["inline_keyboard"].([]any)
		for _, r := range rows {
			row, _ := r.([]any)
			for _, x := range row {
				btn, ok := x.(map[string]any)
				if !ok {
					continue
				}
				if u, _ := btn["url"].(string); isReferralShareURL(u) {
					delete(btn, "url")
					btn["callback_data"] = "rf:share"
					changed = true
				}
			}
		}
	}
	if !changed {
		return nil, false
	}
	out, err := json.Marshal(in)
	return out, err == nil
}

// stripButtonStyle removes only "style" from inline buttons, preserving
// icon_custom_emoji_id and <tg-emoji> tags in message text/caption.
func stripButtonStyle(body []byte) ([]byte, bool) {
	if !bytes.Contains(body, []byte(`"style"`)) {
		return nil, false
	}
	var in map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&in) != nil {
		return nil, false
	}
	changed := false
	if rm, ok := in["reply_markup"].(map[string]any); ok {
		rows, _ := rm["inline_keyboard"].([]any)
		for _, r := range rows {
			row, _ := r.([]any)
			for _, x := range row {
				if btn, ok := x.(map[string]any); ok {
					if _, has := btn["style"]; has {
						delete(btn, "style")
						changed = true
					}
				}
			}
		}
	}
	if !changed {
		return nil, false
	}
	out, err := json.Marshal(in)
	return out, err == nil
}

// stripLook is a JSON body without the buttons' icons and colours and the text's custom
// emoji; ok is false when it had none.
func stripLook(body []byte) ([]byte, bool) {
	if !bytes.Contains(body, []byte(`"icon_custom_emoji_id"`)) && !bytes.Contains(body, []byte(`"style"`)) &&
		!bytes.Contains(body, []byte(`tg-emoji`)) {
		return nil, false
	}
	var in map[string]any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if dec.Decode(&in) != nil {
		return nil, false
	}
	changed := false
	if rm, ok := in["reply_markup"].(map[string]any); ok {
		rows, _ := rm["inline_keyboard"].([]any)
		for _, r := range rows {
			row, _ := r.([]any)
			for _, x := range row {
				if btn, ok := x.(map[string]any); ok {
					for _, k := range []string{"icon_custom_emoji_id", "style"} {
						if _, has := btn[k]; has {
							delete(btn, k)
							changed = true
						}
					}
				}
			}
		}
	}
	for _, f := range []string{"text", "caption"} {
		if t, ok := in[f].(string); ok && strings.Contains(t, "<tg-emoji") {
			in[f] = tgEmoji.ReplaceAllString(t, "$1")
			changed = true
		}
	}
	if !changed {
		return nil, false
	}
	out, err := json.Marshal(in)
	return out, err == nil
}

var tgEmoji = regexp.MustCompile(`<tg-emoji[^>]*>(.*?)</tg-emoji>`)

// SendPhoto posts a picture by its address or file_id with an HTML caption and buttons;
// a caption Telegram cannot parse goes as plain text.
func (c *Client) SendPhoto(ctx context.Context, chat int64, photo, caption string, kb *Keyboard, silent bool) (Message, error) {
	return c.SendMedia(ctx, chat, "photo", photo, caption, kb, silent)
}

// OnGone sets who hears of a chat that blocked the bot (a 403 to a send). Set it before
// the outbox runs.
func (o *Outbox) OnGone(f func(chat int64)) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.gone = f
}

// PurgeBulk drops all queued bulk jobs immediately (for instant broadcast cancellation),
// bumps bulkGen so in-flight bulk jobs do not re-enqueue on retry, and invokes their done
// callbacks with context.Canceled outside the lock.
func (o *Outbox) PurgeBulk() int {
	o.mu.Lock()
	o.bulkGen++
	var dropped []*job
	for e := o.queues[prioBulk].Front(); e != nil; e = e.Next() {
		j := e.Value.(*job)
		if j.key != "" && o.byKey[j.key] == e {
			delete(o.byKey, j.key)
		}
		dropped = append(dropped, j)
	}
	o.queues[prioBulk].Init()
	o.mu.Unlock()
	for _, j := range dropped {
		if j.done != nil {
			j.done(context.Canceled)
		}
	}
	return len(dropped)
}
