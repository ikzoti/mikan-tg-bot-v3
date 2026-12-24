package tgbot

import (
	"context"
	"strings"

	"mikanbot/internal/plus"
	"mikanbot/internal/qr"
	"mikanbot/internal/tgate"
)

type menuPage struct {
	text  string
	kb    *tgate.Keyboard
	media *plus.Media
	qr    string
}

func textPage(text string, kb *tgate.Keyboard) menuPage { return menuPage{text: text, kb: kb} }
func (p menuPage) send(ctx context.Context, c *tgate.Client, chat int64) (tgate.Message, error) {
	if p.qr != "" {
		// Mikan v3 substitutes {{mikan:sub_qr}} / {{mikan:sub_qr:<id>}} in sendPhoto.photo.
		if strings.HasPrefix(p.qr, "{{mikan:sub_qr") && strings.HasSuffix(p.qr, "}}") {
			return c.SendPhoto(ctx, chat, p.qr, "", p.kb, false)
		}
		data, err := qr.PNG(p.qr)
		if err != nil {
			return tgate.Message{}, err
		}
		return c.UploadPhoto(ctx, chat, data, p.kb)
	}
	if p.media != nil {
		return c.SendMedia(ctx, chat, p.media.Kind, p.media.Source, p.text, p.kb, false)
	}
	return c.Send(ctx, chat, p.text, p.kb, false)
}
