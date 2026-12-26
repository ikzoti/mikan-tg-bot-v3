package tgbot

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"

	"mikanbot/internal/billing"
	"mikanbot/internal/db"
	"mikanbot/internal/domain"
	"mikanbot/internal/tgate"
)

const (
	nodeOutageTTL = 12 * time.Hour
	maxDownNodes  = 256
)

func (b *Bot) nowTime() time.Time {
	if b.d.Now != nil {
		return b.d.Now()
	}
	return time.Now()
}

// RecordNodeStatus tracks live node outages from v3 node.down / node.up events.
// Entries older than 12 hours auto-expire so stale or replayed outages never stick.
func (b *Bot) RecordNodeStatus(name string, down bool, at time.Time) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	now := b.nowTime()
	ts := now
	if !at.IsZero() {
		ts = at
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.downNodes == nil {
		b.downNodes = map[string]time.Time{}
	}
	for k, seen := range b.downNodes {
		if now.Sub(seen) > nodeOutageTTL {
			delete(b.downNodes, k)
		}
	}
	if !down {
		if existing, ok := b.downNodes[name]; ok && !at.IsZero() && at.Before(existing) {
			return
		}
		delete(b.downNodes, name)
		return
	}
	if now.Sub(ts) > nodeOutageTTL {
		return
	}
	if _, exists := b.downNodes[name]; !exists && len(b.downNodes) >= maxDownNodes {
		var oldestKey string
		var oldestAt time.Time
		for k, seen := range b.downNodes {
			if oldestKey == "" || seen.Before(oldestAt) {
				oldestKey, oldestAt = k, seen
			}
		}
		if oldestKey != "" {
			delete(b.downNodes, oldestKey)
		}
	}
	b.downNodes[name] = ts
}

// downNodeNames returns sorted names of nodes currently marked down within nodeOutageTTL.
func (b *Bot) downNodeNames() []string {
	now := b.nowTime()
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.downNodes) == 0 {
		return nil
	}
	var names []string
	for k, at := range b.downNodes {
		if now.Sub(at) > nodeOutageTTL {
			delete(b.downNodes, k)
			continue
		}
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

func extractNodeName(data json.RawMessage) string {
	if len(data) == 0 {
		return ""
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		return ""
	}
	if s, ok := m["name"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	switch v := m["node"].(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	case map[string]any:
		if s, ok := v["name"].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	if s, ok := m["node_name"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	return ""
}

func (b *Bot) trialDiagnoseButton(ctx context.Context, w *words, chat int64) (tgate.Button, bool) {
	if b.d.Backend == nil || b.d.Backend.Shop() == nil {
		return tgate.Button{}, false
	}
	shop := b.d.Backend.Shop()
	if o, _, ok := shop.TrialOffer(ctx, chat); ok {
		return tgate.Button{
			Text:         fmt.Sprintf(w.trialPaid, w.cheapest(billing.Offer{Stars: o.Stars, Rub: o.Rub})),
			CallbackData: "tr",
		}, true
	}
	if shop.TrialOpen(ctx, chat) {
		return tgate.Button{Text: w.trial, CallbackData: "tr"}, true
	}
	return tgate.Button{}, false
}

func (b *Bot) deviceModeBound(ctx context.Context, u db.User) bool {
	if b.d.Backend == nil {
		return false
	}
	return b.d.Backend.DeviceBinding(ctx) && domain.BindsDevices(u.DeviceMode)
}

func (b *Bot) diagnoseCanBuyNew(ctx context.Context) bool {
	if b.d.Backend == nil || b.d.Backend.Shop() == nil {
		return false
	}
	return b.canBuyNew(ctx)
}

func (b *Bot) diagnoseHasPackages(ctx context.Context, userID int64) bool {
	if b.d.Backend == nil || b.d.Backend.Shop() == nil {
		return false
	}
	return len(b.packageOffers(ctx, userID)) > 0
}

func (b *Bot) diagnoseHasDeviceOffer(ctx context.Context, userID int64) bool {
	if b.d.Backend == nil || b.d.Backend.Shop() == nil {
		return false
	}
	_, _, ok := b.deviceOffer(ctx, userID)
	return ok
}

func (b *Bot) diagnoseDeviceCount(ctx context.Context, userID int64) int {
	if b.d.Backend == nil {
		return 0
	}
	if devs, err := b.d.Backend.Devices(ctx, userID); err == nil {
		return len(devs)
	}
	if n, err := b.d.Backend.DeviceCount(ctx, userID); err == nil {
		return int(n)
	}
	return 0
}

func (b *Bot) diagnoseSubSummary(ctx context.Context, w *words, u db.User, pools []Pool, now time.Time) string {
	var v map[string]string
	if b.d.Backend != nil {
		v = b.vars(ctx, w, u, now)
	} else {
		v = map[string]string{
			"term":    w.forever,
			"traffic": fmt.Sprintf(w.trafficNoLimit, w.bytes(u.UsedUp+u.UsedDown)),
			"devices": "0",
		}
	}
	isEN := w == &en
	var lines []string
	if isEN {
		lines = append(lines,
			fmt.Sprintf("Subscription “%s” is active:", u.Name),
			"├ 📅 Term: "+v["term"],
			"├ 📦 Traffic: "+v["traffic"],
		)
	} else {
		lines = append(lines,
			fmt.Sprintf("Подписка «%s» активна:", u.Name),
			"├ 📅 Срок: "+v["term"],
			"├ 📦 Трафик: "+v["traffic"],
		)
	}
	for _, p := range pools {
		lines = append(lines, "├ 📦 "+formatPoolLine(w, p))
	}
	if isEN {
		lines = append(lines, "└ 📱 Devices: "+v["devices"])
	} else {
		lines = append(lines, "└ 📱 Устройства: "+v["devices"])
	}
	return strings.Join(lines, "\n")
}

// diagnoseScreen runs live 1-click auto-diagnostics for a subscriber (or user without a sub)
// in strict priority order and returns HTML text plus contextual quick-fix buttons.
func (b *Bot) diagnoseScreen(ctx context.Context, cfg Config, w *words, chat int64, notice string, _ []db.User, u db.User, hasSub bool) (string, *tgate.Keyboard) {
	isEN := w == &en
	now := b.nowTime()
	brand := "VPN"
	var sup string
	if b.d.Backend != nil {
		brand = b.brand(ctx)
		sup = b.menuSupport(ctx, cfg)
	} else {
		for _, btn := range cfg.Buttons {
			if btn.Action == "support" && tgate.SafeURL(btn.URL) {
				sup = btn.URL
				break
			}
		}
	}
	back := []tgate.Button{{Text: w.back, CallbackData: "m"}}

	buyTrafficLbl := strings.TrimSpace(w.buyTraffic)
	if buyTrafficLbl == "" {
		if isEN {
			buyTrafficLbl = "📦 Buy more traffic"
		} else {
			buyTrafficLbl = "📦 Докупить трафик"
		}
	}
	buyDeviceLbl := strings.TrimSpace(w.buyDevice)
	if buyDeviceLbl == "" {
		if isEN {
			buyDeviceLbl = "➕ Buy extra device"
		} else {
			buyDeviceLbl = "➕ Докупить устройство"
		}
	}

	var (
		statusIcon    string
		verdict       string
		details       string
		downNodesText string
		checklist     string
		rows          [][]tgate.Button
	)
	addSupport := func() {
		if sup != "" {
			rows = append(rows, []tgate.Button{{Text: labelOf(cfg, "support", w.support), URL: sup}})
		}
	}

	switch {
	// 1. No subscription linked.
	case !hasSub:
		statusIcon = "ℹ️"
		if isEN {
			verdict = "No active subscription linked"
			details = "There is no subscription linked to this Telegram account yet. If you already have one, send its subscription link here — or start a new subscription."
		} else {
			verdict = "Подписка ещё не подключена"
			details = "К этому аккаунту Telegram пока не привязана подписка. Если у вас уже есть ссылка — отправьте её в этот чат, либо оформите новую подписку."
		}
		if btn, ok := b.trialDiagnoseButton(ctx, w, chat); ok {
			rows = append(rows, []tgate.Button{btn})
		}
		if b.diagnoseCanBuyNew(ctx) {
			rows = append(rows, []tgate.Button{{Text: w.buy, CallbackData: "b"}})
		}
		addSupport()

	// 2. Disabled by admin.
	case u.Status == "disabled":
		statusIcon = "⛔️"
		if isEN {
			verdict = "Subscription disabled by administrator"
			details = fmt.Sprintf("Subscription “%s” is currently suspended and cannot accept connections. Contact support to clarify the reason and restore access.", u.Name)
		} else {
			verdict = "Подписка отключена администратором"
			details = fmt.Sprintf("Подписка «%s» сейчас отключена и не принимает подключения. Напишите в поддержку, чтобы уточнить причину и восстановить доступ.", u.Name)
		}
		addSupport()

	// 3. Expired subscription.
	case u.Status == "expired" || (u.ExpiresAt.Valid && u.ExpiresAt.Int64 <= now.Unix()):
		statusIcon = "⛔️"
		if isEN {
			verdict = "Subscription has expired"
			if u.ExpiresAt.Valid {
				exp := w.date(time.Unix(u.ExpiresAt.Int64, 0).UTC())
				details = fmt.Sprintf("Subscription “%s” ended on %s. Renew it and access will restore automatically.", u.Name, exp)
			} else {
				details = fmt.Sprintf("Subscription “%s” has ended. Renew it to restore access.", u.Name)
			}
			rows = append(rows, []tgate.Button{{Text: "💳 Renew subscription", CallbackData: "r"}})
		} else {
			verdict = "Срок подписки истёк"
			if u.ExpiresAt.Valid {
				exp := w.date(time.Unix(u.ExpiresAt.Int64, 0).UTC())
				details = fmt.Sprintf("Подписка «%s» закончилась %s. После продления доступ восстановится автоматически.", u.Name, exp)
			} else {
				details = fmt.Sprintf("Срок действия подписки «%s» закончился. Продлите её, чтобы восстановить доступ.", u.Name)
			}
			rows = append(rows, []tgate.Button{{Text: "💳 Продлить подписку", CallbackData: "r"}})
		}
		addSupport()

	default:
		// Fetch live traffic grants and pools for priority checks 4..9.
		var grants domain.GrantsLeft
		if b.d.Backend != nil {
			grants, _ = b.d.Backend.GrantsLeft(ctx, u.ID, now)
		}
		mainExtra := grants.Main(u.ID)
		used := u.UsedUp + u.UsedDown
		mainExhausted := u.TrafficLimit.Valid && u.TrafficLimit.Int64 > 0 && domain.TrafficLeft(u.TrafficLimit, used, mainExtra) == 0

		var exhaustedPool *Pool
		var pools []Pool
		if !mainExhausted && b.d.Backend != nil {
			pools = b.poolsOf(ctx, u.ID)
			for i := range pools {
				p := &pools[i]
				if p.Exhausted || (p.Limit > 0 && p.Used >= p.Limit+p.Extra) {
					exhaustedPool = p
					break
				}
			}
		}

		// 4. Main traffic exhausted.
		if mainExhausted {
			statusIcon = "📦"
			traf := fmt.Sprintf(w.trafficOf, w.bytes(used), w.withPackages(u.TrafficLimit.Int64, mainExtra))
			if isEN {
				verdict = "Main traffic limit reached"
				if reset, ok := domain.NextReset(u, now); ok {
					details = fmt.Sprintf("Subscription “%s”: used %s. Traffic resets on %s.", u.Name, traf, w.shortDate(reset))
				} else {
					details = fmt.Sprintf("Subscription “%s”: used %s.", u.Name, traf)
				}
				if b.diagnoseHasPackages(ctx, u.ID) {
					rows = append(rows, []tgate.Button{{Text: buyTrafficLbl, CallbackData: "x"}})
				}
				rows = append(rows, []tgate.Button{{Text: "💳 Renew", CallbackData: "r"}})
			} else {
				verdict = "Закончился основной трафик"
				if reset, ok := domain.NextReset(u, now); ok {
					details = fmt.Sprintf("Подписка «%s»: израсходовано %s. Сброс трафика: %s.", u.Name, traf, w.shortDate(reset))
				} else {
					details = fmt.Sprintf("Подписка «%s»: израсходовано %s.", u.Name, traf)
				}
				if b.diagnoseHasPackages(ctx, u.ID) {
					rows = append(rows, []tgate.Button{{Text: buyTrafficLbl, CallbackData: "x"}})
				}
				rows = append(rows, []tgate.Button{{Text: "💳 Продлить", CallbackData: "r"}})
			}
			break
		}

		// 5. Pool traffic exhausted.
		if exhaustedPool != nil {
			statusIcon = "⚠️"
			poolTraf := fmt.Sprintf(w.trafficOf, w.bytes(exhaustedPool.Used), w.withPackages(exhaustedPool.Limit, exhaustedPool.Extra))
			if isEN {
				verdict = fmt.Sprintf("Traffic limit reached: %s", exhaustedPool.Name)
				details = fmt.Sprintf("Pool “%s”: %s. Servers in this pool are unavailable until reset — buy a traffic package or switch to another server.", exhaustedPool.Name, poolTraf)
				if b.diagnoseHasPackages(ctx, u.ID) {
					rows = append(rows, []tgate.Button{{Text: buyTrafficLbl, CallbackData: "x"}})
				}
				rows = append(rows, []tgate.Button{{Text: "🔌 Connect a device", CallbackData: "c"}})
			} else {
				verdict = fmt.Sprintf("Закончился трафик: %s", exhaustedPool.Name)
				details = fmt.Sprintf("Пул «%s»: %s. Серверы этого пула временно недоступны до сброса — докупите пакет трафика или переключитесь на другой сервер.", exhaustedPool.Name, poolTraf)
				if b.diagnoseHasPackages(ctx, u.ID) {
					rows = append(rows, []tgate.Button{{Text: buyTrafficLbl, CallbackData: "x"}})
				}
				rows = append(rows, []tgate.Button{{Text: "🔌 Подключить устройство", CallbackData: "c"}})
			}
			break
		}

		// Fetch bound device count lazily once so checks 6 and 7 share a single RPC.
		bound := b.deviceModeBound(ctx, u)
		devCount := 0
		devCountLoaded := false
		getDevCount := func() int {
			if !devCountLoaded {
				devCount = b.diagnoseDeviceCount(ctx, u.ID)
				devCountLoaded = true
			}
			return devCount
		}

		// 6. Device limit reached.
		if bound && u.DeviceLimit.Valid && u.DeviceLimit.Int64 > 0 {
			dc := getDevCount()
			if int64(dc) >= u.DeviceLimit.Int64 {
				statusIcon = "📱"
				if isEN {
					verdict = "Device limit reached"
					details = fmt.Sprintf("Subscription “%s”: %d of %d devices bound. A new device cannot connect until you unbind an existing one or buy an extra slot.", u.Name, dc, u.DeviceLimit.Int64)
					rows = append(rows, []tgate.Button{{Text: "📱 My devices", CallbackData: "d"}})
					if b.diagnoseHasDeviceOffer(ctx, u.ID) {
						rows = append(rows, []tgate.Button{{Text: buyDeviceLbl, CallbackData: "e"}})
					}
				} else {
					verdict = "Достигнут лимит устройств"
					details = fmt.Sprintf("Подписка «%s»: занято %d из %d устройств. Новое устройство не сможет подключиться, пока вы не отвяжете лишнее или не докупите слот.", u.Name, dc, u.DeviceLimit.Int64)
					rows = append(rows, []tgate.Button{{Text: "📱 Мои устройства", CallbackData: "d"}})
					if b.diagnoseHasDeviceOffer(ctx, u.ID) {
						rows = append(rows, []tgate.Button{{Text: buyDeviceLbl, CallbackData: "e"}})
					}
				}
				break
			}
		}

		// 7. Never connected (also verify no pool traffic and no bound devices on Mikan v3).
		poolUsed := false
		for _, p := range pools {
			if p.Used > 0 {
				poolUsed = true
				break
			}
		}
		neverConnected := used == 0 && u.TotalUp+u.TotalDown == 0 && (!u.OnlineAt.Valid || u.OnlineAt.Int64 <= 0) && !poolUsed
		if neverConnected && bound && getDevCount() > 0 {
			neverConnected = false
		}
		if neverConnected {
			statusIcon = "🔌"
			if isEN {
				verdict = "Subscription is active, but VPN has never connected"
				details = fmt.Sprintf("Subscription “%s” is ready to use, but no traffic has passed through the servers yet.", u.Name)
				checklist = "3 steps to connect:\n1. Tap “🔌 Connect a device” and copy your subscription link.\n2. Install an app (Happ, Mikan, Koala Clash, or ClashFest) and import the link.\n3. Pick a location and turn the VPN switch on."
				rows = append(rows, []tgate.Button{{Text: "🔌 Connect a device", CallbackData: "c"}})
			} else {
				verdict = "Подписка активна, но VPN ещё не подключался"
				details = fmt.Sprintf("Подписка «%s» активна и готова к работе, но трафик через серверы ещё не проходил.", u.Name)
				checklist = "Как подключиться за 3 шага:\n1. Нажмите «🔌 Подключить устройство» и скопируйте ссылку подписки.\n2. Установите приложение (Happ, Mikan, Koala Clash или ClashFest) и добавьте ссылку.\n3. Выберите локацию и включите тумблер VPN."
				rows = append(rows, []tgate.Button{{Text: "🔌 Подключить устройство", CallbackData: "c"}})
			}
			addSupport()
			break
		}

		// 8. Healthy subscription, but one or more servers are down.
		if down := b.downNodeNames(); len(down) > 0 {
			statusIcon = "🔧"
			details = b.diagnoseSubSummary(ctx, w, u, pools, now)
			if isEN {
				verdict = "Your subscription is fine, but a server is having issues"
				downNodesText = fmt.Sprintf("⚠️ Affected servers: %s. Switch to another location in your app — other servers are operating normally.", strings.Join(down, ", "))
				checklist = "Refresh your subscription in the app and pick another server. If that doesn't help, message support."
				rows = append(rows, []tgate.Button{{Text: "🔌 Connect / refresh", CallbackData: "c"}})
			} else {
				verdict = "С подпиской всё в порядке, но на сервере сбой"
				downNodesText = fmt.Sprintf("⚠️ Сейчас недоступны серверы: %s. Переключитесь в приложении на другую локацию — остальные серверы работают в штатном режиме.", strings.Join(down, ", "))
				checklist = "Обновите подписку в приложении и выберите другую страну. Если не помогло — напишите в поддержку."
				rows = append(rows, []tgate.Button{{Text: "🔌 Подключить / обновить", CallbackData: "c"}})
			}
			addSupport()
			break
		}

		// 9. Everything is healthy.
		statusIcon = "✅"
		details = b.diagnoseSubSummary(ctx, w, u, pools, now)
		if isEN {
			verdict = "Your subscription is healthy"
			checklist = "Quick 3-step self-check:\n1. Switch to another server in your app and refresh your subscription.\n2. On Windows, close zapret, GoodbyeDPI, and other VPN apps that may conflict.\n3. Toggle the VPN switch off and on (on mobile data, toggle airplane mode for 5 seconds)."
			rows = append(rows, []tgate.Button{{Text: "🔌 Reconnect", CallbackData: "c"}})
		} else {
			verdict = "С подпиской всё в порядке"
			checklist = "Что проверить за 3 шага:\n1. Переключите сервер в приложении и обновите подписку.\n2. На Windows отключите zapret, GoodbyeDPI и другие VPN — они часто конфликтуют.\n3. Переподключите тумблер VPN (на мобильной сети — включите авиарежим на 5 секунд)."
			rows = append(rows, []tgate.Button{{Text: "🔌 Подключить заново", CallbackData: "c"}})
		}
		addSupport()
	}

	rows = append(rows, back)

	vars := map[string]string{
		"brand":       brand,
		"first_name":  b.firstName(chat),
		"name":        u.Name,
		"status_icon": statusIcon,
		"verdict":     verdict,
		"details":     details,
		"checklist":   checklist,
		"down_nodes":  downNodesText,
	}

	var text string
	if tpl := b.tpl(tplDiagnose); tpl != "" {
		text = withNoticeHTML(notice, fillTemplate(tpl, vars, nil))
	} else {
		title := fmt.Sprintf("%s Диагностика · %s", statusIcon, brand)
		if isEN {
			title = fmt.Sprintf("%s Diagnostics · %s", statusIcon, brand)
		}
		parts := []string{
			"<b>" + html.EscapeString(title) + "</b>",
			"<b>" + html.EscapeString(verdict) + "</b>",
		}
		if details != "" {
			parts[1] += "\n" + html.EscapeString(details)
		}
		if downNodesText != "" {
			parts = append(parts, html.EscapeString(downNodesText))
		}
		if checklist != "" {
			parts = append(parts, html.EscapeString(checklist))
		}
		text = withNoticeHTML(notice, strings.Join(parts, "\n\n"))
	}

	return text, &tgate.Keyboard{InlineKeyboard: rows}
}
