package tgbot

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"mikanbot/internal/billing"
	"mikanbot/internal/db"
	"mikanbot/internal/domain"
	"mikanbot/internal/tgate"
	"mikanbot/internal/v3"
)

const (
	v3ConfigCacheTTL   = 30 * time.Second
	v3ServiceCacheTTL  = 60 * time.Second
	v3TariffsCacheTTL  = 60 * time.Second
	v3ShopCacheTTL     = 30 * time.Second
	v3MaxInteractions  = 5000
	v3MaxChatMenus     = 5000
	v3OfferLookupLimit = 2000
)

type interactionEntry struct {
	account     string
	interaction string
	expiresAt   time.Time
}

type offerRef struct {
	offerID string
	kind    string
}

// V3Backend implements Backend and Shop directly against Mikan Addon Protocol v3 (/api/v1/*).
type V3Backend struct {
	client *v3.Client
	log    *slog.Logger

	mu           sync.Mutex
	interactions map[int64]interactionEntry // tgID -> latest (acc_..., itx_...)
	userOwner    map[int64]int64            // userID -> tgID
	chats        map[int64]db.TgChat        // tgID -> latest menu/current state
	offers       map[string]offerRef        // lookup key -> v3 offer id

	cfgAt   time.Time
	cfgVal  Config
	svcAt   time.Time
	svcVal  v3ServiceInfo
	tarAt   time.Time
	tarByID map[int64]db.Tariff
	shopAt  time.Time
	shopCfg billing.Config
	shopAv  billing.Available
	shopAdd map[string]map[string]string // addon_id -> lang -> title
}

type v3ServiceInfo struct {
	Brand            string   `json:"brand"`
	SupportURL       *string  `json:"support_url"`
	DeviceBinding    any      `json:"device_binding"`
	SubscriptionsMax int      `json:"subscriptions_max"`
	Langs            []string `json:"langs"`
}

// NewV3Backend constructs a v3 Backend/Shop wired to client.
func NewV3Backend(client *v3.Client, log *slog.Logger) *V3Backend {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &V3Backend{
		client:       client,
		log:          log,
		interactions: make(map[int64]interactionEntry, 64),
		userOwner:    make(map[int64]int64, 128),
		chats:        make(map[int64]db.TgChat, 64),
		offers:       make(map[string]offerRef, 64),
		tarByID:      make(map[int64]db.Tariff),
		shopAdd:      make(map[string]map[string]string),
	}
}

// Client returns the underlying v3 API client.
func (b *V3Backend) Client() *v3.Client { return b.client }

// RememberInteraction records the panel's acc_ and itx_ from a private update or bot.notice.
func (b *V3Backend) RememberInteraction(tgID int64, account, interaction string, ttl time.Duration) {
	if tgID <= 0 || account == "" || interaction == "" {
		return
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.interactions) >= v3MaxInteractions {
		for k, v := range b.interactions {
			if now.After(v.expiresAt) {
				delete(b.interactions, k)
			}
		}
		if len(b.interactions) >= v3MaxInteractions {
			for k := range b.interactions {
				delete(b.interactions, k)
				break
			}
		}
	}
	b.interactions[tgID] = interactionEntry{
		account:     account,
		interaction: interaction,
		expiresAt:   now.Add(ttl),
	}
}

func (b *V3Backend) interactionFor(tgID int64) (account, interaction string, ok bool) {
	if tgID <= 0 {
		return "", "", false
	}
	now := time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	e, exists := b.interactions[tgID]
	if !exists || now.After(e.expiresAt) {
		if exists {
			delete(b.interactions, tgID)
		}
		return "", "", false
	}
	return e.account, e.interaction, true
}

func (b *V3Backend) interactionForUser(userID int64) (tgID int64, account, interaction string, ok bool) {
	b.mu.Lock()
	tgID = b.userOwner[userID]
	b.mu.Unlock()
	if tgID == 0 {
		return 0, "", "", false
	}
	acc, itx, ok := b.interactionFor(tgID)
	return tgID, acc, itx, ok
}

func (b *V3Backend) rememberUserOwner(userID, tgID int64) {
	if userID <= 0 || tgID <= 0 {
		return
	}
	b.mu.Lock()
	if len(b.userOwner) >= v3MaxInteractions*2 {
		for k := range b.userOwner {
			delete(b.userOwner, k)
			break
		}
	}
	b.userOwner[userID] = tgID
	b.mu.Unlock()
}

// Invalidate drops cached tariff/shop metadata when a subscription changes.
func (b *V3Backend) Invalidate(_ context.Context, _ int64) {
	b.mu.Lock()
	b.cfgAt = time.Time{}
	b.shopAt = time.Time{}
	b.offers = map[string]offerRef{}
	b.mu.Unlock()
}

// InvalidateConfig clears cached bot/service/tariff/shop metadata (e.g. on configure or grant.changed).
func (b *V3Backend) InvalidateConfig() {
	b.mu.Lock()
	b.cfgAt = time.Time{}
	b.svcAt = time.Time{}
	b.tarAt = time.Time{}
	b.shopAt = time.Time{}
	b.offers = map[string]offerRef{}
	b.mu.Unlock()
}

// Config fetches GET /api/v1/bot/config and normalizes into Config.
func (b *V3Backend) Config(ctx context.Context) Config {
	b.mu.Lock()
	if !b.cfgAt.IsZero() && time.Since(b.cfgAt) < v3ConfigCacheTTL {
		v := b.cfgVal
		b.mu.Unlock()
		return v
	}
	b.mu.Unlock()

	var raw map[string]json.RawMessage
	if err := b.client.DoJSON(ctx, http.MethodGet, "/api/v1/bot/config", nil, &raw, v3.RequestOptions{}); err != nil {
		b.mu.Lock()
		if !b.cfgAt.IsZero() {
			v := b.cfgVal
			b.mu.Unlock()
			return v
		}
		b.mu.Unlock()
		return Default("ru")
	}

	cfg := Default("ru")
	if bRaw, err := json.Marshal(raw); err == nil {
		_ = json.Unmarshal(bRaw, &cfg)
	}
	// Handle v3 quiet_night object form: {"from": 22, "to": 9, "tz": "Europe/Moscow"}, string form, or bool.
	if qn, ok := raw["quiet_night"]; ok && len(qn) > 0 {
		var qBool bool
		if json.Unmarshal(qn, &qBool) == nil {
			cfg.QuietNight = qBool
		} else {
			var qObj struct {
				Enabled *bool `json:"enabled"`
				From    any   `json:"from"`
				To      any   `json:"to"`
				TZ      string `json:"tz"`
			}
			if json.Unmarshal(qn, &qObj) == nil {
				if qObj.Enabled != nil {
					cfg.QuietNight = *qObj.Enabled
				} else {
					switch f := qObj.From.(type) {
					case float64:
						to, _ := qObj.To.(float64)
						cfg.QuietNight = int64(f) != int64(to)
					case string:
						to, _ := qObj.To.(string)
						cfg.QuietNight = f != "" || to != ""
					}
				}
			}
		}
	}
	// Handle v3 channel form: {"id": -100..., "chat": "...", "url": "...", "required": true}.
	if chRaw, ok := raw["channel"]; ok && len(chRaw) > 0 {
		var ch struct {
			Required *bool  `json:"required"`
			ID       *int64 `json:"id"`
			Chat     string `json:"chat"`
			URL      string `json:"url"`
		}
		if json.Unmarshal(chRaw, &ch) == nil {
			if ch.Chat != "" {
				cfg.Channel.Chat = ch.Chat
			} else if ch.ID != nil && *ch.ID != 0 {
				cfg.Channel.Chat = strconv.FormatInt(*ch.ID, 10)
			}
			if ch.URL != "" {
				cfg.Channel.URL = ch.URL
			}
			if ch.Required != nil {
				cfg.Channel.Required = *ch.Required
			} else if cfg.Channel.Chat != "" {
				cfg.Channel.Required = true
			}
		}
	}
	// Handle v3 AddonBotConfig.menu array (authoritative over Default buttons when present).
	if mRaw, ok := raw["menu"]; ok && len(mRaw) > 0 && string(mRaw) != "null" {
		var items []struct {
			ID     string  `json:"id"`
			Text   string  `json:"text"`
			Label  string  `json:"label"`
			Action string  `json:"action"`
			On     *bool   `json:"on"`
			Row    bool    `json:"row"`
			URL    *string `json:"url"`
			Page   *string `json:"page"`
			Icon   *string `json:"icon"`
		}
		if json.Unmarshal(mRaw, &items) == nil && len(items) > 0 {
			btns := make([]MenuButton, 0, len(items))
			for i, it := range items {
				lbl := it.Label
				if lbl == "" {
					lbl = it.Text
				}
				act := it.Action
				urlVal := ""
				if it.URL != nil {
					urlVal = *it.URL
				}
				pageVal := ""
				if it.Page != nil {
					pageVal = *it.Page
				}
				iconVal := ""
				if it.Icon != nil {
					iconVal = strings.TrimSpace(*it.Icon)
				}
				if act == "" && urlVal != "" {
					act = "url"
				}
				if act == "shop" {
					act = "renew"
				}
				id := it.ID
				if id == "" {
					id = fmt.Sprintf("m%d", i+1)
				}
				on := true
				if it.On != nil {
					on = *it.On
				}
				btns = append(btns, MenuButton{
					ID: id, Action: act, Label: lbl, On: on, Row: it.Row, URL: urlVal, Text: pageVal, Icon: iconVal,
				})
			}
			cfg.Buttons = btns
		}
	}
	if cfg.Lang != "en" {
		cfg.Lang = "ru"
	}

	b.mu.Lock()
	b.cfgVal = cfg
	b.cfgAt = time.Now()
	b.mu.Unlock()
	return cfg
}

func (b *V3Backend) serviceInfo(ctx context.Context) v3ServiceInfo {
	b.mu.Lock()
	if !b.svcAt.IsZero() && time.Since(b.svcAt) < v3ServiceCacheTTL {
		v := b.svcVal
		b.mu.Unlock()
		return v
	}
	b.mu.Unlock()

	var svc v3ServiceInfo
	if err := b.client.DoJSON(ctx, http.MethodGet, "/api/v1/service", nil, &svc, v3.RequestOptions{}); err != nil {
		b.mu.Lock()
		if !b.svcAt.IsZero() {
			v := b.svcVal
			b.mu.Unlock()
			return v
		}
		b.mu.Unlock()
		return v3ServiceInfo{}
	}
	b.mu.Lock()
	b.svcVal = svc
	b.svcAt = time.Now()
	b.mu.Unlock()
	return svc
}

func (b *V3Backend) Brand(ctx context.Context) string { return b.serviceInfo(ctx).Brand }
func (b *V3Backend) SupportURL(ctx context.Context) string {
	if s := b.serviceInfo(ctx).SupportURL; s != nil {
		return *s
	}
	return ""
}
func (b *V3Backend) SubscriptionsMax(ctx context.Context) int {
	if n := b.serviceInfo(ctx).SubscriptionsMax; n > 0 {
		return n
	}
	return tgate.MaxLinks
}
func (b *V3Backend) DeviceBinding(ctx context.Context) bool {
	switch v := b.serviceInfo(ctx).DeviceBinding.(type) {
	case bool:
		return v
	case string:
		m := strings.ToLower(strings.TrimSpace(v))
		return m != "" && m != "off" && m != "none" && m != "false"
	case float64:
		return v != 0
	}
	return false
}

// SubURL returns a Mikan v3 placeholder that the Bot API proxy substitutes with the real URL.
func (b *V3Backend) SubURL(_ context.Context, u db.User) string {
	if u.ID > 0 {
		return "{{mikan:sub_link:" + strconv.FormatInt(u.ID, 10) + "}}"
	}
	return "{{mikan:sub_link}}"
}

// MiniAppURL returns the Mikan v3 Mini App placeholder substituted by the Bot API proxy.
func (b *V3Backend) MiniAppURL(_ context.Context) string {
	return "{{mikan:mini_app}}"
}

// Member checks mandatory channel membership via GET /api/v1/accounts/{account}/membership.
func (b *V3Backend) Member(ctx context.Context, _ string, tgID int64, fresh bool) (bool, error) {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return false, ErrNotTalking
	}
	path := "/api/v1/accounts/" + url.PathEscape(acc) + "/membership"
	if fresh {
		path += "?fresh=1"
	}
	var res struct {
		Required bool  `json:"required"`
		Member   *bool `json:"member"`
	}
	if err := b.client.DoJSON(ctx, http.MethodGet, path, nil, &res, v3.RequestOptions{Interaction: itx}); err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) {
			return false, ErrNotTalking
		}
		return false, err
	}
	if !res.Required {
		return true, nil
	}
	return res.Member != nil && *res.Member, nil
}

// PromoCodes checks whether promocodes are currently accepted for the account
// via GET /api/v1/accounts/{account}/promocodes.
func (b *V3Backend) PromoCodes(ctx context.Context, tgID int64) bool {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return true
	}
	var res struct {
		Accepts bool `json:"accepts"`
	}
	err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/promocodes",
		nil, &res, v3.RequestOptions{Interaction: itx},
	)
	if err != nil {
		return true
	}
	return res.Accepts
}

// Balance returns the active subscriber's balance via GET /api/v1/accounts/{account}/balance.
func (b *V3Backend) Balance(ctx context.Context, tgID int64) (AccountBalance, error) {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return AccountBalance{}, ErrNotTalking
	}
	var res struct {
		Enabled  bool      `json:"enabled"`
		Amount   *v3.Money `json:"amount"`
		TopupMin *v3.Money `json:"topup_min"`
		TopupMax *v3.Money `json:"topup_max"`
	}
	if err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/balance",
		nil, &res, v3.RequestOptions{Interaction: itx},
	); err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) {
			return AccountBalance{}, nil
		}
		return AccountBalance{}, err
	}
	out := AccountBalance{
		Enabled:  res.Enabled,
		TopupMin: res.TopupMin,
		TopupMax: res.TopupMax,
	}
	if res.Amount != nil {
		out.Amount = *res.Amount
	}
	return out, nil
}

// BalanceHistory returns recent balance changes via GET /api/v1/accounts/{account}/balance/history.
func (b *V3Backend) BalanceHistory(ctx context.Context, tgID int64, limit int) ([]BalanceEntry, error) {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return nil, ErrNotTalking
	}
	path := "/api/v1/accounts/" + url.PathEscape(acc) + "/balance/history"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var res struct {
		Items []struct {
			ID     int64     `json:"id"`
			Kind   string    `json:"kind"`
			Amount v3.Money  `json:"amount"`
			Note   string    `json:"note"`
			At     time.Time `json:"at"`
		} `json:"items"`
	}
	if err := b.client.DoJSON(ctx, http.MethodGet, path, nil, &res, v3.RequestOptions{Interaction: itx}); err != nil {
		return nil, err
	}
	out := make([]BalanceEntry, 0, len(res.Items))
	for _, it := range res.Items {
		out = append(out, BalanceEntry{
			ID:     it.ID,
			Kind:   it.Kind,
			Amount: it.Amount,
			Note:   it.Note,
			At:     it.At,
		})
	}
	return out, nil
}

func (b *V3Backend) TopupDraft(ctx context.Context, tgID int64) (*TopupDraft, error) {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return nil, ErrNotTalking
	}
	var res struct {
		Draft *struct {
			Topup   int64     `json:"topup"`
			Status  string    `json:"status"`
			Amount  *v3.Money `json:"amount"`
			Details string    `json:"details"`
		} `json:"draft"`
	}
	if err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/topups/draft",
		nil, &res, v3.RequestOptions{Interaction: itx},
	); err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if res.Draft == nil {
		return nil, nil
	}
	return &TopupDraft{
		Topup:   res.Draft.Topup,
		Status:  res.Draft.Status,
		Amount:  res.Draft.Amount,
		Details: res.Draft.Details,
	}, nil
}

func (b *V3Backend) StartTopup(ctx context.Context, tgID int64, amount *v3.Money) (TopupDraft, error) {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return TopupDraft{}, ErrNotTalking
	}
	body := map[string]any{}
	if amount != nil {
		body["amount"] = amount
	}
	var res struct {
		Topup   int64     `json:"topup"`
		Status  string    `json:"status"`
		Amount  *v3.Money `json:"amount"`
		Details string    `json:"details"`
	}
	if err := b.client.DoJSON(ctx, http.MethodPost,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/topups",
		body, &res, v3.RequestOptions{Interaction: itx, AutoIdem: true},
	); err != nil {
		return TopupDraft{}, err
	}
	return TopupDraft{Topup: res.Topup, Status: res.Status, Amount: res.Amount, Details: res.Details}, nil
}

func (b *V3Backend) SetTopupAmount(ctx context.Context, tgID, topupID int64, amount v3.Money) (TopupDraft, error) {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return TopupDraft{}, ErrNotTalking
	}
	var res struct {
		Topup   int64     `json:"topup"`
		Status  string    `json:"status"`
		Amount  *v3.Money `json:"amount"`
		Details string    `json:"details"`
	}
	if err := b.client.DoJSON(ctx, http.MethodPatch,
		fmt.Sprintf("/api/v1/accounts/%s/topups/%d", url.PathEscape(acc), topupID),
		map[string]any{"amount": amount}, &res, v3.RequestOptions{Interaction: itx, AutoIdem: true},
	); err != nil {
		return TopupDraft{}, err
	}
	return TopupDraft{Topup: res.Topup, Status: res.Status, Amount: res.Amount, Details: res.Details}, nil
}

func (b *V3Backend) CancelTopup(ctx context.Context, tgID, topupID int64) error {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return ErrNotTalking
	}
	return b.client.DoJSON(ctx, http.MethodDelete,
		fmt.Sprintf("/api/v1/accounts/%s/topups/%d", url.PathEscape(acc), topupID),
		nil, nil, v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
}

func (b *V3Backend) SubmitTopup(ctx context.Context, tgID, topupID, messageID int64) (TopupDraft, error) {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return TopupDraft{}, ErrNotTalking
	}
	var res struct {
		Topup   int64     `json:"topup"`
		Status  string    `json:"status"`
		Amount  *v3.Money `json:"amount"`
		Details string    `json:"details"`
	}
	if err := b.client.DoJSON(ctx, http.MethodPost,
		fmt.Sprintf("/api/v1/accounts/%s/topups/%d/submit", url.PathEscape(acc), topupID),
		map[string]any{"message_id": messageID}, &res, v3.RequestOptions{Interaction: itx, AutoIdem: true},
	); err != nil {
		return TopupDraft{}, err
	}
	return TopupDraft{Topup: res.Topup, Status: res.Status, Amount: res.Amount, Details: res.Details}, nil
}

// Context loads the subscriber's screen state via GET /api/v1/accounts/{account}?expand=subscriptions.
func (b *V3Backend) Context(ctx context.Context, tgID int64) (Account, error) {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return Account{}, ErrNotTalking
	}
	var res struct {
		Account       string      `json:"account"`
		Lang          string      `json:"lang"`
		Current       *int64      `json:"current"`
		MenuMsgID     *int64      `json:"menu_msg_id"`
		MenuMessageID *int64      `json:"menu_message_id"`
		Subscriptions []v3SubCard `json:"subscriptions"`
		Users         []v3SubCard `json:"users"`
		Links         []v3SubCard `json:"links"`
	}
	err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/accounts/"+url.PathEscape(acc)+"?expand=subscriptions",
		nil, &res, v3.RequestOptions{Interaction: itx},
	)
	if err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) {
			return Account{}, ErrNotTalking
		}
		return Account{}, err
	}
	cards := res.Subscriptions
	if len(cards) == 0 {
		cards = res.Users
	}
	if len(cards) == 0 {
		cards = res.Links
	}
	users := make([]db.User, 0, len(cards))
	for _, c := range cards {
		u := c.toDBUser(tgID)
		b.rememberUserOwner(u.ID, tgID)
		users = append(users, u)
	}
	var menuID int64
	if res.MenuMsgID != nil {
		menuID = *res.MenuMsgID
	}
	if menuID == 0 && res.MenuMessageID != nil {
		menuID = *res.MenuMessageID
	}

	b.mu.Lock()
	ch := b.chats[tgID]
	ch.TgID = tgID
	if menuID != 0 {
		ch.MenuMsgID = menuID
	}
	if res.Current != nil && *res.Current != 0 {
		ch.Current = *res.Current
	}
	b.saveChatLocked(tgID, ch)
	b.mu.Unlock()

	return Account{Chat: ch, HasChat: true, Links: users}, nil
}

func (b *V3Backend) saveChatLocked(tgID int64, ch db.TgChat) {
	if len(b.chats) >= v3MaxChatMenus {
		for k := range b.chats {
			delete(b.chats, k)
			break
		}
	}
	b.chats[tgID] = ch
}

func (b *V3Backend) Chat(_ context.Context, tgID int64) (db.TgChat, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.chats[tgID]; ok {
		return ch, nil
	}
	return db.TgChat{TgID: tgID}, nil
}

func (b *V3Backend) SetMenu(ctx context.Context, tgID, msgID int64) error {
	b.mu.Lock()
	ch := b.chats[tgID]
	ch.TgID = tgID
	ch.MenuMsgID = msgID
	b.saveChatLocked(tgID, ch)
	b.mu.Unlock()

	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return nil
	}
	return b.client.DoJSON(ctx, http.MethodPut,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/menu",
		map[string]any{"message_id": msgID}, nil,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
}

func (b *V3Backend) SetCurrent(ctx context.Context, tgID, userID int64) error {
	b.mu.Lock()
	ch := b.chats[tgID]
	ch.TgID = tgID
	ch.Current = userID
	b.saveChatLocked(tgID, ch)
	b.mu.Unlock()

	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return nil
	}
	return b.client.DoJSON(ctx, http.MethodPut,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/current",
		map[string]any{"user": userID}, nil,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
}

// TagCampaign records a /start c_<campaign> attribution via POST /api/v1/accounts/{account}/campaign.
func (b *V3Backend) TagCampaign(ctx context.Context, tgID int64, campaign string) error {
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return ErrNotTalking
	}
	return b.client.DoJSON(ctx, http.MethodPost,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/campaign",
		map[string]string{"campaign": campaign}, nil,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
}

// AccountHandle returns the last seen Mikan v3 acc_... handle for tgID (empty if unknown).
func (b *V3Backend) AccountHandle(tgID int64) string {
	if tgID <= 0 {
		return ""
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.interactions[tgID].account
}

// HasScope reports whether the current Mikan v3 grant includes scope.
func (b *V3Backend) HasScope(scope string) bool {
	return b.client != nil && b.client.HasScope(scope)
}

// SendAlert posts an admin alert via POST /api/v1/addon/alerts when alerts:send is granted.
func (b *V3Backend) SendAlert(ctx context.Context, level, text, idempotencyKey string) error {
	if b.client == nil || !b.client.HasScope("alerts:send") {
		return nil
	}
	return b.client.SendAlert(ctx, level, text, idempotencyKey)
}

// ExtendUser adds bonus days to a subscription via POST /api/v1/users/{id}/extend (scope users:grant).
func (b *V3Backend) ExtendUser(ctx context.Context, userID, days int64, idempotencyKey string) error {
	if userID <= 0 || days <= 0 {
		return fmt.Errorf("invalid extend arguments")
	}
	return b.client.DoJSON(ctx, http.MethodPost,
		"/api/v1/users/"+strconv.FormatInt(userID, 10)+"/extend",
		map[string]int64{"days": days}, nil,
		v3.RequestOptions{IdempotencyKey: idempotencyKey},
	)
}

// CreditBalance credits an account's internal balance via POST /api/v1/balances/{account}/credits (scope balance:credit).
func (b *V3Backend) CreditBalance(ctx context.Context, account string, minor int64, currency, reason, idempotencyKey string) error {
	if account == "" || minor <= 0 {
		return fmt.Errorf("invalid balance credit arguments")
	}
	if currency == "" {
		currency = "RUB"
	}
	if reason == "" {
		reason = "Referral bonus"
	}
	if len(reason) > 200 {
		reason = reason[:200]
	}
	body := map[string]any{
		"amount": map[string]any{
			"minor":    minor,
			"currency": currency,
			"exp":      2,
		},
		"reason": reason,
	}
	return b.client.DoJSON(ctx, http.MethodPost,
		"/api/v1/balances/"+url.PathEscape(account)+"/credits",
		body, nil,
		v3.RequestOptions{IdempotencyKey: idempotencyKey},
	)
}

// In Mikan v3, link codes and subscription URL messages are intercepted by the panel itself.
func (b *V3Backend) UserOfCode(context.Context, string) (int64, error)      { return 0, tgate.ErrLinkInvalid }
func (b *V3Backend) UserOfAddress(context.Context, string) (int64, bool)     { return 0, false }
func (b *V3Backend) Link(context.Context, int64, int64) (Linked, error)      { return Linked{}, tgate.ErrLinkInvalid }
func (b *V3Backend) Owner(context.Context, int64) (int64, error)             { return 0, domain.ErrNotFound }
func (b *V3Backend) Transfer(context.Context, int64, int64) error            { return domain.ErrNotFound }

// Unlink requests subscription unlinking via POST /api/v1/users/{id}/unlink.
// In Mikan v3 this returns 202 confirmation_pending while the panel asks the owner.
func (b *V3Backend) Unlink(ctx context.Context, userID int64) error {
	tgID := TgIDFromContext(ctx)
	var itx string
	if tgID > 0 {
		_, itx, _ = b.interactionFor(tgID)
	}
	if itx == "" {
		_, _, itx, _ = b.interactionForUser(userID)
	}
	err := b.client.DoJSON(ctx, http.MethodPost,
		"/api/v1/users/"+strconv.FormatInt(userID, 10)+"/unlink",
		nil, nil,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
	if v3.IsCode(err, "confirmation_pending") || v3.IsHTTPStatus(err, http.StatusAccepted) {
		return ErrConfirmationPending
	}
	return err
}

func (b *V3Backend) optWithInteraction(ctx context.Context, userID int64) v3.RequestOptions {
	_, itx, _ := b.accountForCtxOrUser(ctx, userID)
	return v3.RequestOptions{Interaction: itx}
}

func (b *V3Backend) User(ctx context.Context, id int64) (db.User, error) {
	var card v3SubCard
	err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/users/"+strconv.FormatInt(id, 10),
		nil, &card, b.optWithInteraction(ctx, id),
	)
	if err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) {
			return db.User{}, domain.ErrNotFound
		}
		if v3.IsHTTPStatus(err, http.StatusForbidden) {
			return db.User{}, ErrNotTalking
		}
		return db.User{}, err
	}
	u := card.toDBUser(0)
	if u.SDKOwner > 0 {
		b.rememberUserOwner(u.ID, u.SDKOwner)
	}
	return u, nil
}

func (b *V3Backend) GrantsLeft(ctx context.Context, userID int64, _ time.Time) (domain.GrantsLeft, error) {
	var raw json.RawMessage
	err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/users/"+strconv.FormatInt(userID, 10)+"/grants-left",
		nil, &raw, b.optWithInteraction(ctx, userID),
	)
	if err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) || v3.IsHTTPStatus(err, http.StatusForbidden) {
			return domain.GrantsLeft{}, nil
		}
		return nil, err
	}
	out := domain.GrantsLeft{}
	var res struct {
		Main  int64           `json:"main"`
		Bytes int64           `json:"bytes"`
		Pools json.RawMessage `json:"pools"`
	}
	if json.Unmarshal(raw, &res) == nil {
		mainBytes := res.Main
		if mainBytes == 0 {
			mainBytes = res.Bytes
		}
		if mainBytes > 0 {
			out[[2]int64{userID, 0}] = mainBytes
		}
		if len(res.Pools) > 0 {
			// Real Mikan v3: pools is []PoolLeft{name, left}; also tolerate legacy map[string]int64.
			var poolMap map[string]int64
			if json.Unmarshal(res.Pools, &poolMap) == nil {
				for k, v := range poolMap {
					if pid, err := strconv.ParseInt(k, 10, 64); err == nil && v > 0 {
						out[[2]int64{userID, pid}] = v
					}
				}
			}
		}
	}
	return out, nil
}

func (b *V3Backend) Pools(ctx context.Context, userID int64, _ time.Time) ([]Pool, error) {
	var raw json.RawMessage
	err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/users/"+strconv.FormatInt(userID, 10)+"/pools",
		nil, &raw, b.optWithInteraction(ctx, userID),
	)
	if err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) || v3.IsHTTPStatus(err, http.StatusForbidden) {
			return nil, nil
		}
		return nil, err
	}
	type rawPool struct {
		Name         string `json:"name"`
		Mode         string `json:"mode"`
		TrafficLimit *int64 `json:"traffic_limit"`
		UsedUp       int64  `json:"used_up"`
		UsedDown     int64  `json:"used_down"`
		Used         int64  `json:"used"`
		Limit        int64  `json:"limit"`
		Extra        int64  `json:"extra"`
		Packages     int64  `json:"packages"`
		Exhausted    bool   `json:"exhausted"`
	}
	var list []rawPool
	if json.Unmarshal(raw, &list) != nil {
		var wrapped struct {
			Items []rawPool `json:"items"`
			Pools []rawPool `json:"pools"`
		}
		_ = json.Unmarshal(raw, &wrapped)
		list = wrapped.Items
		if len(list) == 0 {
			list = wrapped.Pools
		}
	}
	out := make([]Pool, 0, len(list))
	for _, p := range list {
		limit := p.Limit
		if p.TrafficLimit != nil {
			limit = *p.TrafficLimit
		} else if p.Mode != "" && limit == 0 {
			// Real Mikan UserPoolView has TrafficLimit == nil for pools without an own limit.
			continue
		}
		used := p.Used
		if used == 0 && (p.UsedUp > 0 || p.UsedDown > 0) {
			used = p.UsedUp + p.UsedDown
		}
		extra := p.Extra
		if extra == 0 {
			extra = p.Packages
		}
		out = append(out, Pool{
			Name: p.Name, Used: used, Limit: limit, Extra: extra, Exhausted: p.Exhausted,
		})
	}
	return out, nil
}

func (b *V3Backend) boundDevices(ctx context.Context, userID int64) ([]db.BoundDevice, map[int64]int64, error) {
	var raw json.RawMessage
	err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/users/"+strconv.FormatInt(userID, 10)+"/bound-devices",
		nil, &raw, b.optWithInteraction(ctx, userID),
	)
	if err != nil {
		if v3.IsHTTPStatus(err, http.StatusNotFound) || v3.IsHTTPStatus(err, http.StatusForbidden) {
			return nil, map[int64]int64{}, nil
		}
		return nil, nil, err
	}
	type rawDev struct {
		ID          int64   `json:"id"`
		UserID      int64   `json:"user_id"`
		Hwid        string  `json:"hwid"`
		Os          string  `json:"os"`
		OsVersion   string  `json:"os_version"`
		Model       string  `json:"model"`
		App         string  `json:"app"`
		Name        *string `json:"name"`
		LastSeen    any     `json:"last_seen"`
		LastSeenAt  any     `json:"last_seen_at"`
		TrafficUp   int64   `json:"traffic_up"`
		TrafficDown int64   `json:"traffic_down"`
		Used        int64   `json:"used"`
		Traffic     int64   `json:"traffic"`
	}
	var list []rawDev
	if json.Unmarshal(raw, &list) != nil {
		var wrapped struct {
			Items   []rawDev `json:"items"`
			Devices []rawDev `json:"devices"`
		}
		_ = json.Unmarshal(raw, &wrapped)
		list = wrapped.Items
		if len(list) == 0 {
			list = wrapped.Devices
		}
	}
	devs := make([]db.BoundDevice, 0, len(list))
	used := make(map[int64]int64, len(list))
	for _, d := range list {
		name := ""
		if d.Name != nil {
			name = *d.Name
		}
		lastSeen := parseUnixTime(d.LastSeen)
		if lastSeen == 0 {
			lastSeen = parseUnixTime(d.LastSeenAt)
		}
		bd := db.BoundDevice{
			ID:        d.ID,
			UserID:    userID,
			Hwid:      d.Hwid,
			Os:        d.Os,
			OsVersion: d.OsVersion,
			Model:     d.Model,
			App:       d.App,
			Name:      name,
			LastSeen:  lastSeen,
		}
		devs = append(devs, bd)
		t := d.TrafficUp + d.TrafficDown
		if t == 0 {
			t = d.Used
		}
		if t == 0 {
			t = d.Traffic
		}
		if t > 0 {
			used[d.ID] = t
		}
	}
	return devs, used, nil
}

func (b *V3Backend) DeviceCount(ctx context.Context, userID int64) (int64, error) {
	devs, _, err := b.boundDevices(ctx, userID)
	return int64(len(devs)), err
}

func (b *V3Backend) Devices(ctx context.Context, userID int64) ([]db.BoundDevice, error) {
	devs, _, err := b.boundDevices(ctx, userID)
	return devs, err
}

func (b *V3Backend) DeviceTraffic(ctx context.Context, userID int64) (map[int64]int64, error) {
	_, used, err := b.boundDevices(ctx, userID)
	return used, err
}

func (b *V3Backend) UnbindState(ctx context.Context, userID int64) (domain.UnbindState, error) {
	var res struct {
		Enabled     *bool               `json:"enabled"`
		Off         bool                `json:"off"`
		Limit       *int                `json:"limit"`
		Days        int                 `json:"days"`
		ReturnHours *int                `json:"return_hours"`
		Returns     string              `json:"returns"`
		Used        int                 `json:"used"`
		Left        *int                `json:"left"`
		NextAt      *time.Time          `json:"next_at"`
		Rules       *domain.UnbindRules `json:"rules"`
	}
	err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/users/"+strconv.FormatInt(userID, 10)+"/unbind-state",
		nil, &res, b.optWithInteraction(ctx, userID),
	)
	if err != nil {
		return domain.UnbindState{}, err
	}
	off := res.Off
	if res.Enabled != nil {
		off = !*res.Enabled
	}
	limit := 0
	if res.Limit != nil {
		limit = *res.Limit
	}
	retHours := 0
	if res.ReturnHours != nil {
		retHours = *res.ReturnHours
	}
	switch res.Returns {
	case "by_admin":
		retHours = domain.ReturnNever
	case "at_once":
		retHours = 0
	}
	st := domain.UnbindState{
		Rules: domain.UnbindRules{
			Off:         off,
			Limit:       limit,
			Days:        res.Days,
			ReturnHours: retHours,
		},
		Used: res.Used,
	}
	if res.Rules != nil {
		st.Rules = *res.Rules
	}
	if res.NextAt != nil {
		st.Next = *res.NextAt
	}
	if res.Left != nil && st.Rules.Limit > 0 && st.Used == 0 {
		st.Used = max(0, st.Rules.Limit-*res.Left)
	}
	return st, nil
}

func (b *V3Backend) Unbind(ctx context.Context, userID, deviceID int64) error {
	acc, itx, ok := b.accountForCtxOrUser(ctx, userID)
	if !ok {
		return ErrNotTalking
	}
	err := b.client.DoJSON(ctx, http.MethodPost,
		fmt.Sprintf("/api/v1/accounts/%s/users/%d/devices/%d/unbind", url.PathEscape(acc), userID, deviceID),
		nil, nil,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
	return mapDomainErr(err)
}

func (b *V3Backend) ReissueState(ctx context.Context, userID int64) (domain.ReissueState, error) {
	var res struct {
		Enabled *bool                `json:"enabled"`
		Off     bool                 `json:"off"`
		Limit   *int                 `json:"limit"`
		Days    int                  `json:"days"`
		Used    int                  `json:"used"`
		Left    *int                 `json:"left"`
		NextAt  *time.Time           `json:"next_at"`
		Rules   *domain.ReissueRules `json:"rules"`
	}
	err := b.client.DoJSON(ctx, http.MethodGet,
		"/api/v1/users/"+strconv.FormatInt(userID, 10)+"/reissue-state",
		nil, &res, b.optWithInteraction(ctx, userID),
	)
	if err != nil {
		return domain.ReissueState{}, err
	}
	off := res.Off
	if res.Enabled != nil {
		off = !*res.Enabled
	}
	limit := 0
	if res.Limit != nil {
		limit = *res.Limit
	}
	st := domain.ReissueState{
		Rules: domain.ReissueRules{Off: off, Limit: limit, Days: res.Days},
		Used:  res.Used,
	}
	if res.Rules != nil {
		st.Rules = *res.Rules
	}
	if res.NextAt != nil {
		st.Next = *res.NextAt
	}
	if res.Left != nil && st.Rules.Limit > 0 && st.Used == 0 {
		st.Used = max(0, st.Rules.Limit-*res.Left)
	}
	return st, nil
}

func (b *V3Backend) Reissue(ctx context.Context, userID int64) error {
	acc, itx, ok := b.accountForCtxOrUser(ctx, userID)
	if !ok {
		return ErrNotTalking
	}
	err := b.client.DoJSON(ctx, http.MethodPost,
		fmt.Sprintf("/api/v1/accounts/%s/users/%d/reissue", url.PathEscape(acc), userID),
		nil, nil,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
	return mapDomainErr(err)
}

func (b *V3Backend) accountForCtxOrUser(ctx context.Context, userID int64) (acc, itx string, ok bool) {
	if tgID := TgIDFromContext(ctx); tgID > 0 {
		if a, i, found := b.interactionFor(tgID); found {
			return a, i, true
		}
	}
	_, a, i, found := b.interactionForUser(userID)
	return a, i, found
}

func (b *V3Backend) loadTariffs(ctx context.Context) map[int64]db.Tariff {
	b.mu.Lock()
	if !b.tarAt.IsZero() && time.Since(b.tarAt) < v3TariffsCacheTTL {
		m := b.tarByID
		b.mu.Unlock()
		return m
	}
	b.mu.Unlock()

	var raw json.RawMessage
	if err := b.client.DoJSON(ctx, http.MethodGet, "/api/v1/tariffs", nil, &raw, v3.RequestOptions{}); err != nil {
		b.mu.Lock()
		m := b.tarByID
		b.mu.Unlock()
		return m
	}
	type rawTariff struct {
		ID            int64  `json:"id"`
		Name          string `json:"name"`
		Description   string `json:"description"`
		DurationDays  int64  `json:"duration_days"`
		TrafficLimit  *int64 `json:"traffic_limit"`
		DeviceLimit   *int64 `json:"device_limit"`
		SpeedLimit    *int64 `json:"speed_limit"`
		BillingDay    *int64 `json:"billing_day"`
		ResetStrategy string `json:"reset_strategy"`
		DeviceMode    string `json:"device_mode"`
		PriceStars    *int64 `json:"price_stars"`
		PriceRub      *int64 `json:"price_rub"`
		OnSale        any    `json:"on_sale"`
		ExtraDevices  *struct {
			PriceStars *int64 `json:"price_stars"`
			PriceRub   *int64 `json:"price_rub"`
			Max        int64  `json:"max"`
			ByDays     *bool  `json:"by_days"`
		} `json:"extra_devices"`
	}
	var list []rawTariff
	if json.Unmarshal(raw, &list) != nil {
		var wrapped struct {
			Items   []rawTariff `json:"items"`
			Tariffs []rawTariff `json:"tariffs"`
		}
		_ = json.Unmarshal(raw, &wrapped)
		list = wrapped.Items
		if len(list) == 0 {
			list = wrapped.Tariffs
		}
	}
	m := make(map[int64]db.Tariff, len(list))
	for _, rt := range list {
		byDays := rt.ExtraDevices != nil && rt.ExtraDevices.ByDays != nil && *rt.ExtraDevices.ByDays
		t := db.Tariff{
			ID:                rt.ID,
			Name:              rt.Name,
			Description:       rt.Description,
			DurationDays:      rt.DurationDays,
			TrafficLimit:      nullInt64(rt.TrafficLimit),
			DeviceLimit:       nullInt64(rt.DeviceLimit),
			SpeedLimit:        nullInt64(rt.SpeedLimit),
			BillingDay:        nullInt64(rt.BillingDay),
			ResetStrategy:     rt.ResetStrategy,
			DeviceMode:        rt.DeviceMode,
			PriceStars:        nullInt64(rt.PriceStars),
			PriceRub:          nullInt64(rt.PriceRub),
			DevicePriceByDays: byDays,
		}
		if boolVal(rt.OnSale) {
			t.OnSale = 1
		}
		m[t.ID] = t
	}
	b.mu.Lock()
	b.tarByID = m
	b.tarAt = time.Now()
	b.mu.Unlock()
	return m
}

func (b *V3Backend) Tariff(ctx context.Context, id int64) (db.Tariff, error) {
	if id <= 0 {
		return db.Tariff{}, domain.ErrNotFound
	}
	m := b.loadTariffs(ctx)
	if t, ok := m[id]; ok {
		return t, nil
	}
	return db.Tariff{}, domain.ErrNotFound
}

func (b *V3Backend) Shop() Shop { return (*v3Shop)(b) }

type v3Shop V3Backend

var _ Shop = (*v3Shop)(nil)

func (s *v3Shop) loadShop(ctx context.Context) (billing.Config, billing.Available) {
	b := (*V3Backend)(s)
	b.mu.Lock()
	if !b.shopAt.IsZero() && time.Since(b.shopAt) < v3ShopCacheTTL {
		cfg, av := b.shopCfg, b.shopAv
		av.Addons = slices.Clone(av.Addons)
		b.mu.Unlock()
		return cfg, av
	}
	b.mu.Unlock()

	var raw struct {
		// Real Mikan v3 api.Shop fields:
		Selling          *bool `json:"selling"`
		NewSubscriptions *bool `json:"new_subscriptions"`
		Trial            *struct {
			Paid     bool  `json:"paid"`
			TariffID int64 `json:"tariff_id"`
		} `json:"trial"`
		FreePlan *struct {
			NeedsChannel bool  `json:"needs_channel"`
			TariffID     int64 `json:"tariff_id"`
		} `json:"free_plan"`
		Methods json.RawMessage `json:"methods"` // real v3: []{method, title}; legacy: []string

		// Legacy fallbacks:
		Enabled       *bool    `json:"enabled"`
		Stars         bool     `json:"stars"`
		AllowNew      *bool    `json:"allow_new"`
		TrialTariffID int64    `json:"trial_tariff_id"`
		TrialStars    int64    `json:"trial_stars"`
		TrialRub      int64    `json:"trial_rub"`
		FreeTariffID  int64    `json:"free_tariff_id"`
		FreeCondition string   `json:"free_condition"`
		Addons        []string `json:"addons"`
		Providers     []struct {
			ID     string            `json:"id"`
			Titles map[string]string `json:"titles"`
			Name   string            `json:"name"`
		} `json:"providers"`
	}
	if err := b.client.DoJSON(ctx, http.MethodGet, "/api/v1/shop", nil, &raw, v3.RequestOptions{}); err != nil {
		b.mu.Lock()
		cfg, av := b.shopCfg, b.shopAv
		b.mu.Unlock()
		return cfg, av
	}
	cfg := billing.Config{
		Enabled:       true,
		Stars:         raw.Stars,
		AllowNew:      true,
		TrialTariffID: raw.TrialTariffID,
		TrialStars:    raw.TrialStars,
		TrialRub:      raw.TrialRub,
		FreeTariffID:  raw.FreeTariffID,
		FreeCondition: raw.FreeCondition,
	}
	if raw.Selling != nil {
		cfg.Enabled = *raw.Selling
	} else if raw.Enabled != nil {
		cfg.Enabled = *raw.Enabled
	}
	if raw.NewSubscriptions != nil {
		cfg.AllowNew = *raw.NewSubscriptions
	} else if raw.AllowNew != nil {
		cfg.AllowNew = *raw.AllowNew
	}
	if raw.Trial != nil {
		cfg.TrialTariffID = raw.Trial.TariffID
		if raw.Trial.Paid && cfg.TrialRub == 0 && cfg.TrialStars == 0 {
			// Signal TrialPaid() == true; exact price comes from GET /accounts/{acc}/offers?kind=trial.
			cfg.TrialRub = 1
		}
	}
	if raw.FreePlan != nil {
		cfg.FreeTariffID = raw.FreePlan.TariffID
		if raw.FreePlan.NeedsChannel {
			cfg.FreeCondition = billing.FreeChannel
		}
	}
	av := billing.Available{Stars: raw.Stars}
	addTitles := map[string]map[string]string{}
	addMethod := func(m, title string) {
		m = strings.TrimSpace(m)
		switch m {
		case "", billing.Balance:
			return
		case billing.Stars:
			av.Stars = true
			cfg.Stars = true
		default:
			id := strings.TrimPrefix(m, billing.AddonPrefix)
			if !slices.Contains(av.Addons, id) {
				av.Addons = append(av.Addons, id)
			}
			if title != "" {
				addTitles[id] = map[string]string{"ru": title, "en": title}
			}
		}
	}
	if len(raw.Methods) > 0 {
		var payMethods []struct {
			Method string `json:"method"`
			Title  string `json:"title"`
		}
		if json.Unmarshal(raw.Methods, &payMethods) == nil {
			for _, pm := range payMethods {
				addMethod(pm.Method, pm.Title)
			}
		} else {
			var strMethods []string
			if json.Unmarshal(raw.Methods, &strMethods) == nil {
				for _, m := range strMethods {
					addMethod(m, "")
				}
			}
		}
	}
	for _, a := range raw.Addons {
		addMethod(a, "")
	}
	for _, p := range raw.Providers {
		addMethod(p.ID, p.Name)
		id := strings.TrimPrefix(p.ID, billing.AddonPrefix)
		if len(p.Titles) > 0 {
			addTitles[id] = p.Titles
		}
	}

	b.mu.Lock()
	b.shopCfg = cfg
	b.shopAv = av
	b.shopAdd = addTitles
	b.shopAt = time.Now()
	b.mu.Unlock()
	outAv := av
	outAv.Addons = slices.Clone(av.Addons)
	return cfg, outAv
}

func (s *v3Shop) Config(ctx context.Context) billing.Config {
	cfg, _ := s.loadShop(ctx)
	return cfg
}

func (s *v3Shop) AddonName(ctx context.Context, id, lang string) string {
	s.loadShop(ctx)
	b := (*V3Backend)(s)
	b.mu.Lock()
	defer b.mu.Unlock()
	if m := b.shopAdd[id]; m != nil {
		if t := m[lang]; t != "" {
			return t
		}
		if t := m["ru"]; t != "" {
			return t
		}
		if t := m["en"]; t != "" {
			return t
		}
	}
	return id
}

type v3OfferPrice struct {
	Method string   `json:"method"`
	Title  string   `json:"title"`
	Amount v3.Money `json:"amount"`
}

type v3OfferDevice struct {
	Limit  int64      `json:"limit"`
	Bought int64      `json:"bought"`
	Max    int64      `json:"max"`
	Kept   bool       `json:"kept"`
	Until  *time.Time `json:"until"`
}

type v3OfferItem struct {
	ID            string         `json:"id"`
	Kind          string         `json:"kind"`
	Title         string         `json:"title"`
	Summary       string         `json:"summary"`
	Description   *string        `json:"description"`
	Contents      []string       `json:"contents"`
	User          *int64         `json:"user"`
	TariffID      *int64         `json:"tariff_id"`
	TermDays      *int64         `json:"term_days"`
	FirstTerm     *bool          `json:"first_term"`
	ChangesTariff *bool          `json:"changes_tariff"`
	Device        *v3OfferDevice `json:"device"`
	Prices        []v3OfferPrice `json:"prices"`

	// Legacy fallback fields:
	PackageID int64     `json:"package_id"`
	Days      int64     `json:"days"`
	Pool      string    `json:"pool"`
	Bytes     int64     `json:"bytes"`
	Lifetime  string    `json:"lifetime"`
	Price     *v3.Money `json:"price"`
	Stars     int64     `json:"stars"`
	Rub       int64     `json:"rub"`
	Limit     int64     `json:"limit"`
	Extra     int64     `json:"extra"`
	Max       int64     `json:"max"`
	Keep      bool      `json:"keep"`
	Expiry    any       `json:"expiry"`
	Channel   string    `json:"channel"`
	Methods   []string  `json:"methods"`
}

func (it v3OfferItem) userID() int64 {
	if it.User != nil {
		return *it.User
	}
	return 0
}

func (it v3OfferItem) tariffID() int64 {
	if it.TariffID != nil {
		return *it.TariffID
	}
	return 0
}

func (it v3OfferItem) termDays() int64 {
	if it.TermDays != nil {
		return *it.TermDays
	}
	return it.Days
}

func (s *v3Shop) fetchOffers(ctx context.Context, tgID int64, kind string, userID int64) ([]v3OfferItem, billing.Available, error) {
	b := (*V3Backend)(s)
	if tgID <= 0 {
		tgID = TgIDFromContext(ctx)
	}
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		_, av := s.loadShop(ctx)
		return nil, av, ErrNotTalking
	}
	path := "/api/v1/accounts/" + url.PathEscape(acc) + "/offers"
	q := url.Values{}
	switch kind {
	case "package", "device", "trial", "free":
		q.Set("kind", kind)
	}
	if userID > 0 {
		q.Set("user", strconv.FormatInt(userID, 10))
	}
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res struct {
		Items []v3OfferItem `json:"items"`
	}
	if err := b.client.DoJSON(ctx, http.MethodGet, path, nil, &res, v3.RequestOptions{Interaction: itx}); err != nil {
		_, av := s.loadShop(ctx)
		return nil, av, err
	}
	_, av := s.loadShop(ctx)
	av.Balance = false
	for _, it := range res.Items {
		for _, p := range it.Prices {
			m := strings.TrimSpace(p.Method)
			switch m {
			case "":
			case billing.Stars:
				av.Stars = true
			case billing.Balance:
				av.Balance = true
			default:
				id := strings.TrimPrefix(m, billing.AddonPrefix)
				if !slices.Contains(av.Addons, id) {
					av.Addons = append(av.Addons, id)
				}
				if p.Title != "" {
					b.mu.Lock()
					if _, exists := b.shopAdd[id]; !exists {
						b.shopAdd[id] = map[string]string{"ru": p.Title, "en": p.Title}
					}
					b.mu.Unlock()
				}
			}
		}
		for _, m := range it.Methods {
			if m == billing.Stars {
				av.Stars = true
			} else if m == billing.Balance {
				av.Balance = true
			} else if m != "" {
				id := strings.TrimPrefix(m, billing.AddonPrefix)
				if !slices.Contains(av.Addons, id) {
					av.Addons = append(av.Addons, id)
				}
			}
		}
	}
	return res.Items, av, nil
}

func (b *V3Backend) rememberOffer(key, offerID, kind string) {
	if offerID == "" {
		return
	}
	b.mu.Lock()
	if len(b.offers) >= v3OfferLookupLimit {
		for k := range b.offers {
			delete(b.offers, k)
			break
		}
	}
	b.offers[key] = offerRef{offerID: offerID, kind: kind}
	b.mu.Unlock()
}

func (b *V3Backend) lookupOffer(key string) (offerRef, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ref, ok := b.offers[key]
	return ref, ok
}

func offerPrices(it v3OfferItem) (stars, rub int64) {
	if len(it.Prices) > 0 {
		for _, p := range it.Prices {
			cur := strings.ToUpper(p.Amount.Currency)
			switch {
			case p.Method == billing.Stars || cur == "XTR":
				if stars == 0 || (p.Amount.Minor > 0 && p.Amount.Minor < stars) {
					stars = p.Amount.Minor
				}
			case cur == "RUB":
				k := moneyToKopecks(p.Amount)
				if rub == 0 || (k > 0 && k < rub) {
					rub = k
				}
			}
		}
		if stars > 0 || rub > 0 {
			return stars, rub
		}
	}
	stars, rub = it.Stars, it.Rub
	if it.Price != nil {
		switch strings.ToUpper(it.Price.Currency) {
		case "XTR":
			if stars == 0 {
				stars = it.Price.Minor
			}
		case "RUB":
			if rub == 0 {
				rub = moneyToKopecks(*it.Price)
			}
		}
	}
	return stars, rub
}

func offerMethods(it v3OfferItem) []string {
	var out []string
	for _, p := range it.Prices {
		m := strings.TrimSpace(p.Method)
		if m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	if len(out) > 0 {
		return out
	}
	for _, m := range it.Methods {
		m = strings.TrimSpace(m)
		if m != "" && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

func (s *v3Shop) Offers(ctx context.Context) ([]billing.Offer, billing.Available, error) {
	return s.OffersFor(ctx, "", 0)
}

func (s *v3Shop) OffersFor(ctx context.Context, kind string, userID int64) ([]billing.Offer, billing.Available, error) {
	b := (*V3Backend)(s)
	items, av, err := s.fetchOffers(ctx, TgIDFromContext(ctx), kind, userID)
	if err != nil {
		return nil, av, err
	}
	tariffs := b.loadTariffs(ctx)
	byTariff := map[int64]*billing.Offer{}
	var order []int64
	for _, it := range items {
		if kind != "" {
			if it.Kind != "" && it.Kind != kind {
				continue
			}
		} else if it.Kind != "" && it.Kind != "new" && it.Kind != "renew" {
			continue
		}
		if userID > 0 {
			if uid := it.userID(); uid != 0 && uid != userID {
				continue
			}
		}
		tid := it.tariffID()
		if tid == 0 {
			tid = parseTrailingID(it.ID)
		}
		if tid <= 0 {
			continue
		}
		t := tariffs[tid]
		if t.ID == 0 {
			t = db.Tariff{ID: tid, Name: it.Title, DurationDays: it.termDays()}
		}
		if t.Description == "" && it.Description != nil {
			t.Description = *it.Description
		}
		days := it.termDays()
		if days == 0 {
			days = t.DurationDays
		}
		stars, rub := offerPrices(it)
		methods := offerMethods(it)
		itemKind := it.Kind
		if itemKind == "" {
			if kind != "" {
				itemKind = kind
			} else {
				itemKind = "new"
			}
		}
		off, exists := byTariff[tid]
		isFirst := !exists || (it.FirstTerm != nil && *it.FirstTerm)
		b.rememberOffer(fmt.Sprintf("tariff:%s:%d:%d", itemKind, tid, days), it.ID, itemKind)
		b.rememberOffer(fmt.Sprintf("tariff:%d:%d", tid, days), it.ID, itemKind)
		if isFirst {
			b.rememberOffer(fmt.Sprintf("tariff:%s:%d", itemKind, tid), it.ID, itemKind)
			b.rememberOffer(fmt.Sprintf("tariff:%d", tid), it.ID, itemKind)
		}

		if !exists {
			off = &billing.Offer{Tariff: t, First: days, Stars: stars, Rub: rub}
			byTariff[tid] = off
			order = append(order, tid)
		}
		if it.FirstTerm != nil && *it.FirstTerm {
			off.First = days
		}
		merged := false
		for i := range off.Terms {
			if off.Terms[i].Days == days {
				// Preserve the first matching price (e.g. avoid later "new" items clobbering
				// earlier "renew" prices when unscoped Offers() is called).
				if off.Terms[i].Stars == 0 && stars > 0 {
					off.Terms[i].Stars = stars
				}
				if off.Terms[i].Rub == 0 && rub > 0 {
					off.Terms[i].Rub = rub
				}
				if len(off.Terms[i].Methods) == 0 && len(methods) > 0 {
					off.Terms[i].Methods = methods
				}
				merged = true
				break
			}
		}
		if !merged {
			off.Terms = append(off.Terms, billing.OfferTerm{Days: days, Stars: stars, Rub: rub, Methods: methods})
		}
		if off.Stars == 0 && stars > 0 {
			off.Stars = stars
		}
		if off.Rub == 0 && rub > 0 {
			off.Rub = rub
		}
	}
	out := make([]billing.Offer, 0, len(order))
	for _, tid := range order {
		out = append(out, *byTariff[tid])
	}
	return out, av, nil
}

func (s *v3Shop) PackageOffers(ctx context.Context, userID int64) ([]billing.PackageOffer, billing.Available, error) {
	b := (*V3Backend)(s)
	tgID := TgIDFromContext(ctx)
	if tgID == 0 {
		tgID, _, _, _ = b.interactionForUser(userID)
	}
	items, av, err := s.fetchOffers(ctx, tgID, "package", userID)
	if err != nil {
		return nil, av, err
	}
	var out []billing.PackageOffer
	for idx, it := range items {
		if uid := it.userID(); uid != 0 && userID != 0 && uid != userID {
			continue
		}
		pid := it.PackageID
		if pid == 0 {
			pid = parseTrailingID(it.ID)
		}
		if pid == 0 {
			pid = int64(idx + 1)
		}
		stars, rub := offerPrices(it)
		b.rememberOffer(fmt.Sprintf("pkg:%d:%d", userID, pid), it.ID, "package")
		b.rememberOffer(fmt.Sprintf("pkg:%d", pid), it.ID, "package")
		out = append(out, billing.PackageOffer{
			Package: db.TrafficPackage{
				ID:       pid,
				Name:     it.Title,
				Bytes:    it.Bytes,
				Lifetime: it.Lifetime,
				Days:     it.Days,
			},
			Pool:    it.Pool,
			Summary: it.Summary,
			Stars:   stars,
			Rub:     rub,
			Methods: offerMethods(it),
		})
	}
	return out, av, nil
}

func (s *v3Shop) DeviceOfferFor(ctx context.Context, userID int64) (billing.DeviceOffer, billing.Available, bool, error) {
	b := (*V3Backend)(s)
	tgID := TgIDFromContext(ctx)
	if tgID == 0 {
		tgID, _, _, _ = b.interactionForUser(userID)
	}
	items, av, err := s.fetchOffers(ctx, tgID, "device", userID)
	if err != nil {
		return billing.DeviceOffer{}, av, false, err
	}
	for _, it := range items {
		if uid := it.userID(); uid != 0 && userID != 0 && uid != userID {
			continue
		}
		stars, rub := offerPrices(it)
		b.rememberOffer(fmt.Sprintf("dev:%d", userID), it.ID, "device")
		limit, extra, maxDev, keep := it.Limit, it.Extra, it.Max, it.Keep
		var exp sql.NullInt64
		if it.Device != nil {
			limit = it.Device.Limit
			extra = it.Device.Bought
			maxDev = it.Device.Max
			keep = it.Device.Kept
			if it.Device.Until != nil {
				exp = sql.NullInt64{Int64: it.Device.Until.Unix(), Valid: true}
			}
		} else if ts := parseUnixTime(it.Expiry); ts > 0 {
			exp = sql.NullInt64{Int64: ts, Valid: true}
		}
		return billing.DeviceOffer{
			Limit:   limit,
			Extra:   extra,
			Max:     maxDev,
			Stars:   stars,
			Rub:     rub,
			Keep:    keep,
			Expiry:  exp,
			Methods: offerMethods(it),
		}, av, true, nil
	}
	return billing.DeviceOffer{}, av, false, nil
}

func (s *v3Shop) TrialTariff(ctx context.Context) (db.Tariff, bool) {
	cfg := s.Config(ctx)
	if cfg.TrialTariffID <= 0 {
		return db.Tariff{}, false
	}
	t, err := (*V3Backend)(s).Tariff(ctx, cfg.TrialTariffID)
	return t, err == nil
}

func (s *v3Shop) TrialOpen(ctx context.Context, tgID int64) bool {
	items, _, err := s.fetchOffers(ctx, tgID, "trial", 0)
	if err != nil || len(items) == 0 {
		return false
	}
	stars, rub := offerPrices(items[0])
	return stars == 0 && rub == 0
}

func (s *v3Shop) TrialAllowed(ctx context.Context, tgID int64) bool {
	items, _, err := s.fetchOffers(ctx, tgID, "trial", 0)
	return err == nil && len(items) > 0
}

func (s *v3Shop) TrialOffer(ctx context.Context, tgID int64) (billing.TrialOffer, billing.Available, bool) {
	b := (*V3Backend)(s)
	items, av, err := s.fetchOffers(ctx, tgID, "trial", 0)
	if err != nil || len(items) == 0 {
		return billing.TrialOffer{}, av, false
	}
	it := items[0]
	stars, rub := offerPrices(it)
	if stars == 0 && rub == 0 {
		return billing.TrialOffer{}, av, false
	}
	b.rememberOffer("trial", it.ID, "trial")
	t, _ := s.TrialTariff(ctx)
	if t.ID == 0 {
		t = db.Tariff{ID: it.tariffID(), Name: it.Title, DurationDays: it.termDays()}
	}
	return billing.TrialOffer{Tariff: t, Stars: stars, Rub: rub, Methods: offerMethods(it)}, av, true
}

func (s *v3Shop) Trial(ctx context.Context, tgID int64) (db.User, error) {
	b := (*V3Backend)(s)
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return db.User{}, ErrNotTalking
	}
	var res struct {
		User int64 `json:"user"`
	}
	err := b.client.DoJSON(ctx, http.MethodPost,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/trial",
		nil, &res,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
	if err != nil {
		return db.User{}, mapBillingErr(err)
	}
	if res.User > 0 {
		if u, uErr := b.User(ctx, res.User); uErr == nil {
			return u, nil
		}
		return db.User{ID: res.User}, nil
	}
	return db.User{}, nil
}

func (s *v3Shop) FreeOffer(ctx context.Context, tgID int64) (billing.FreeOffer, bool) {
	items, _, err := s.fetchOffers(ctx, tgID, "free", 0)
	if err != nil || len(items) == 0 {
		return billing.FreeOffer{}, false
	}
	it := items[0]
	cfg := s.Config(ctx)
	t, _ := (*V3Backend)(s).Tariff(ctx, cfg.FreeTariffID)
	if t.ID == 0 {
		t = db.Tariff{ID: it.tariffID(), Name: it.Title, DurationDays: it.termDays()}
	}
	ch := it.Channel
	if ch == "" && cfg.FreeCondition == billing.FreeChannel {
		ch = (*V3Backend)(s).Config(ctx).Channel.Link()
	}
	return billing.FreeOffer{Tariff: t, Channel: ch}, true
}

func (s *v3Shop) FreePlan(ctx context.Context, tgID int64) (db.User, error) {
	b := (*V3Backend)(s)
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return db.User{}, ErrNotTalking
	}
	var res struct {
		User int64 `json:"user"`
	}
	err := b.client.DoJSON(ctx, http.MethodPost,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/free-plan",
		nil, &res,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
	if err != nil {
		return db.User{}, mapBillingErr(err)
	}
	if res.User > 0 {
		if u, uErr := b.User(ctx, res.User); uErr == nil {
			return u, nil
		}
		return db.User{ID: res.User}, nil
	}
	return db.User{}, nil
}

func (s *v3Shop) createInvoice(ctx context.Context, tgID int64, body map[string]any, provider string) (db.Payment, error) {
	b := (*V3Backend)(s)
	acc, itx, ok := b.interactionFor(tgID)
	if !ok {
		return db.Payment{}, ErrNotTalking
	}
	method := strings.TrimPrefix(provider, billing.AddonPrefix)
	body["method"] = method
	var res struct {
		Payment    *int64    `json:"payment"`
		Status     string    `json:"status"`
		PayURL     *string   `json:"pay_url"`
		Amount     *v3.Money `json:"amount"`
		TariffName string    `json:"tariff_name"`
		Title      string    `json:"title"`
		TermDays   *int64    `json:"term_days"`
	}
	err := b.client.DoJSON(ctx, http.MethodPost,
		"/api/v1/accounts/"+url.PathEscape(acc)+"/invoices",
		body, &res,
		v3.RequestOptions{Interaction: itx, AutoIdem: true},
	)
	if v3.IsCode(err, "confirmation_pending") || v3.IsHTTPStatus(err, http.StatusAccepted) {
		return db.Payment{Provider: provider}, ErrConfirmationPending
	}
	if err != nil {
		return db.Payment{}, mapBillingErr(err)
	}
	if res.Status == "confirmation_pending" {
		return db.Payment{Provider: provider}, ErrConfirmationPending
	}
	var payID int64
	if res.Payment != nil {
		payID = *res.Payment
	}
	payURL := ""
	if res.PayURL != nil {
		payURL = *res.PayURL
	}
	p := db.Payment{
		ID:         payID,
		Provider:   provider,
		TgID:       tgID,
		PayUrl:     payURL,
		TariffName: res.TariffName,
		TermDays:   nullInt64(res.TermDays),
	}
	if p.TariffName == "" {
		p.TariffName = res.Title
	}
	if res.Amount != nil {
		p.Currency = strings.ToUpper(res.Amount.Currency)
		if p.Currency == "XTR" {
			p.Amount = res.Amount.Minor
		} else {
			p.Amount = moneyToKopecks(*res.Amount)
		}
	}
	return p, nil
}

func (s *v3Shop) lookupTariffOffer(b *V3Backend, kind string, tariffID int64, termDays *int64) (offerRef, bool) {
	if termDays != nil {
		// Never fall through from a specific termDays to the tariff's first term or another kind.
		return b.lookupOffer(fmt.Sprintf("tariff:%s:%d:%d", kind, tariffID, *termDays))
	}
	return b.lookupOffer(fmt.Sprintf("tariff:%s:%d", kind, tariffID))
}

func (s *v3Shop) Invoice(ctx context.Context, req billing.InvoiceRequest) (db.Payment, error) {
	b := (*V3Backend)(s)
	kind := "new"
	if req.UserID > 0 {
		kind = "renew"
	}
	ref, ok := s.lookupTariffOffer(b, kind, req.TariffID, req.TermDays)
	if !ok {
		_, _, _ = s.OffersFor(WithTgID(ctx, req.TgID), kind, req.UserID)
		ref, ok = s.lookupTariffOffer(b, kind, req.TariffID, req.TermDays)
	}
	if req.TermDays != nil && (!ok || ref.offerID == "") {
		return db.Payment{}, billing.ErrNotForSale
	}
	body := map[string]any{"kind": kind}
	if req.UserID > 0 {
		body["user"] = req.UserID
	}
	if ok && ref.offerID != "" {
		body["offer"] = ref.offerID
	}
	p, err := s.createInvoice(ctx, req.TgID, body, req.Provider)
	if err == nil && p.TariffName == "" {
		if t, tErr := b.Tariff(ctx, req.TariffID); tErr == nil {
			p.TariffName = t.Name
		}
	}
	return p, err
}

func (s *v3Shop) PackageInvoice(ctx context.Context, req billing.PackageRequest) (db.Payment, error) {
	b := (*V3Backend)(s)
	ref, ok := b.lookupOffer(fmt.Sprintf("pkg:%d:%d", req.UserID, req.PackageID))
	if !ok {
		ref, ok = b.lookupOffer(fmt.Sprintf("pkg:%d", req.PackageID))
	}
	if !ok {
		_, _, _ = s.PackageOffers(WithTgID(ctx, req.TgID), req.UserID)
		ref, ok = b.lookupOffer(fmt.Sprintf("pkg:%d:%d", req.UserID, req.PackageID))
		if !ok {
			ref, ok = b.lookupOffer(fmt.Sprintf("pkg:%d", req.PackageID))
		}
	}
	body := map[string]any{"kind": "package", "user": req.UserID}
	if ok && ref.offerID != "" {
		body["offer"] = ref.offerID
	}
	return s.createInvoice(ctx, req.TgID, body, req.Provider)
}

func (s *v3Shop) DeviceInvoice(ctx context.Context, req billing.DeviceRequest) (db.Payment, error) {
	b := (*V3Backend)(s)
	ref, ok := b.lookupOffer(fmt.Sprintf("dev:%d", req.UserID))
	if !ok {
		_, _, _, _ = s.DeviceOfferFor(WithTgID(ctx, req.TgID), req.UserID)
		ref, ok = b.lookupOffer(fmt.Sprintf("dev:%d", req.UserID))
	}
	body := map[string]any{"kind": "device", "user": req.UserID}
	if ok && ref.offerID != "" {
		body["offer"] = ref.offerID
	}
	return s.createInvoice(ctx, req.TgID, body, req.Provider)
}

func (s *v3Shop) TrialInvoice(ctx context.Context, tgID int64, provider string) (db.Payment, error) {
	b := (*V3Backend)(s)
	ref, ok := b.lookupOffer("trial")
	if !ok {
		_, _, _ = s.TrialOffer(ctx, tgID)
		ref, ok = b.lookupOffer("trial")
	}
	body := map[string]any{"kind": "trial"}
	if ok && ref.offerID != "" {
		body["offer"] = ref.offerID
	}
	p, err := s.createInvoice(ctx, tgID, body, provider)
	if err == nil && p.TariffName == "" {
		if t, ok := s.TrialTariff(ctx); ok {
			p.TariffName = t.Name
		}
	}
	return p, err
}

type v3AccountTraffic struct {
	Used     int64      `json:"used"`
	Limit    *int64     `json:"limit"`
	Left     *int64     `json:"left"`
	Packages int64      `json:"packages"`
	ResetsAt *time.Time `json:"resets_at"`
}

type v3SubCard struct {
	ID            int64             `json:"id"`
	User          int64             `json:"user"`
	Name          *string           `json:"name"`
	Status        string            `json:"status"`
	State         string            `json:"state"`
	TariffID      *int64            `json:"tariff_id"`
	Traffic       *v3AccountTraffic `json:"traffic"`
	TrafficLimit  *int64            `json:"traffic_limit"`
	DeviceLimit   *int64            `json:"device_limit"`
	SpeedLimit    *int64            `json:"speed_limit"`
	UsedUp        int64             `json:"used_up"`
	UsedDown      int64             `json:"used_down"`
	Used          int64             `json:"used"`
	ExpiresAt     any               `json:"expires_at"`
	ResetsAt      any               `json:"resets_at"`
	ResetStrategy string            `json:"reset_strategy"`
	PeriodDays    int64             `json:"period_days"`
	PeriodStart   int64             `json:"period_start"`
	BillingDay    *int64            `json:"billing_day"`
	DeviceMode    string            `json:"device_mode"`
	Telegram      *struct {
		ID *int64 `json:"id"`
	} `json:"telegram"`
	TgID *int64 `json:"tg_id"`
}

func (c v3SubCard) toDBUser(ownerTg int64) db.User {
	id := c.ID
	if id == 0 {
		id = c.User
	}
	name := ""
	if c.Name != nil {
		name = *c.Name
	}
	status := c.Status
	if status == "" {
		status = c.State
	}
	if status == "off" {
		status = "disabled"
	}
	usedUp := c.UsedUp
	usedDown := c.UsedDown
	trafficLimit := nullInt64(c.TrafficLimit)
	resetsAt := parseUnixTime(c.ResetsAt)
	if c.Traffic != nil {
		if usedUp == 0 && usedDown == 0 {
			usedDown = c.Traffic.Used
		}
		if !trafficLimit.Valid && c.Traffic.Limit != nil {
			trafficLimit = sql.NullInt64{Int64: *c.Traffic.Limit, Valid: true}
		}
		if resetsAt == 0 && c.Traffic.ResetsAt != nil {
			resetsAt = c.Traffic.ResetsAt.Unix()
		}
	} else if usedUp == 0 && usedDown == 0 && c.Used > 0 {
		usedDown = c.Used
	}
	var exp sql.NullInt64
	if ts := parseUnixTime(c.ExpiresAt); ts > 0 {
		exp = sql.NullInt64{Int64: ts, Valid: true}
	}
	if ownerTg == 0 {
		if c.Telegram != nil && c.Telegram.ID != nil {
			ownerTg = *c.Telegram.ID
		} else if c.TgID != nil {
			ownerTg = *c.TgID
		}
	}
	placeholder := "{{mikan:sub_link}}"
	if id > 0 {
		placeholder = "{{mikan:sub_link:" + strconv.FormatInt(id, 10) + "}}"
	}
	return db.User{
		SDKLink:       &placeholder,
		SDKOwner:      ownerTg,
		SDKResetsAt:   resetsAt,
		ID:            id,
		Name:          name,
		Status:        status,
		TariffID:      nullInt64(c.TariffID),
		TrafficLimit:  trafficLimit,
		DeviceLimit:   nullInt64(c.DeviceLimit),
		SpeedLimit:    nullInt64(c.SpeedLimit),
		ResetStrategy: c.ResetStrategy,
		PeriodDays:    c.PeriodDays,
		PeriodStart:   c.PeriodStart,
		UsedUp:        usedUp,
		UsedDown:      usedDown,
		ExpiresAt:     exp,
		BillingDay:    nullInt64(c.BillingDay),
		DeviceMode:    c.DeviceMode,
	}
}

func mapDomainErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case v3.IsCode(err, "unbind_cooldown"):
		return domain.ErrUnbindCooldown
	case v3.IsCode(err, "unbind_off"):
		return domain.ErrUnbindOff
	case v3.IsCode(err, "reissue_cooldown"):
		return domain.ErrReissueCooldown
	case v3.IsCode(err, "reissue_off"):
		return domain.ErrReissueOff
	case v3.IsHTTPStatus(err, http.StatusNotFound):
		return domain.ErrNotFound
	}
	return err
}

func mapBillingErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case v3.IsCode(err, "not_for_sale"), v3.IsCode(err, "new_off"),
		v3.IsCode(err, "devices_max"), v3.IsCode(err, "devices_unlimited"):
		return billing.ErrNotForSale
	case v3.IsCode(err, "renewal_devices_added"), v3.IsCode(err, "device_term_extended"), v3.IsCode(err, "price_changed"):
		return billing.ErrPriceChanged
	case v3.IsCode(err, "balance_low"):
		return billing.ErrBalanceLow
	case v3.IsCode(err, "balance_off"):
		return billing.ErrBalanceOff
	case v3.IsCode(err, "too_many_invoices"):
		return billing.ErrTooMany
	case v3.IsCode(err, "too_many_subs"), v3.IsCode(err, "max_links"), v3.IsCode(err, "link_limit"):
		return billing.ErrTooManySubs
	case v3.IsCode(err, "not_yours"):
		return billing.ErrNotYours
	case v3.IsCode(err, "trial_used"):
		return billing.ErrTrialUsed
	case v3.IsCode(err, "trial_off"):
		return billing.ErrTrialOff
	case v3.IsCode(err, "free_off"):
		return billing.ErrFreeOff
	case v3.IsCode(err, "free_active"):
		return billing.ErrFreeActive
	case v3.IsCode(err, "free_channel"):
		return billing.ErrFreeChannel
	}
	return err
}

func moneyToKopecks(m v3.Money) int64 {
	if m.Exp == 2 {
		return m.Minor
	}
	if m.Exp < 2 {
		return m.Minor * int64(math.Pow10(2-m.Exp))
	}
	return m.Minor / int64(math.Pow10(m.Exp-2))
}

func formatMoney(m v3.Money) string {
	cur := strings.ToUpper(m.Currency)
	if cur == "XTR" {
		return "⭐ " + strconv.FormatInt(m.Minor, 10)
	}
	if m.Exp <= 0 {
		return fmt.Sprintf("%d %s", m.Minor, cur)
	}
	div := int64(math.Pow10(m.Exp))
	whole := m.Minor / div
	frac := m.Minor % div
	if frac < 0 {
		frac = -frac
	}
	sym := cur
	if cur == "RUB" {
		sym = "₽"
	}
	if frac == 0 {
		return fmt.Sprintf("%d %s", whole, sym)
	}
	return fmt.Sprintf("%d,%0*d %s", whole, m.Exp, frac, sym)
}

func parseUnixTime(v any) int64 {
	switch x := v.(type) {
	case nil:
		return 0
	case float64:
		return int64(x)
	case int64:
		return x
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		x = strings.TrimSpace(x)
		if x == "" {
			return 0
		}
		if n, err := strconv.ParseInt(x, 10, 64); err == nil {
			return n
		}
		if t, err := time.Parse(time.RFC3339, x); err == nil {
			return t.Unix()
		}
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t.Unix()
		}
	}
	return 0
}

func nullInt64(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

func boolVal(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case int64:
		return x != 0
	}
	return false
}

func parseTrailingID(s string) int64 {
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		return n
	}
	if i := strings.LastIndexAny(s, "_:-"); i >= 0 && i+1 < len(s) {
		if n, err := strconv.ParseInt(s[i+1:], 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 0
}
