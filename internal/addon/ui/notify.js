// Tab 2: Notifications — System Messages, Time-based Automations, and Mikan Webhooks.
"use strict";

window.NotifyTab = (() => {
  const { $, el, clone, newID, ask, attachment, tariffChips, messageEditor, setLivePreview, statsText } = K;

  let view = null;
  let saved = null;
  let savedHash = "";
  let draft = null;
  let onChange = () => {};
  const openBuiltins = new Set();
  const openRules = new Set();
  const openHooks = new Set();
  const MAX_RULES = 30;
  const MAX_SAFE_CHAT_ID = 2 ** 52;

  const HOOK_META = {
    "payment.paid": { name: "Оплата получена", hint: "Подписка оплачена или продлена", vars: ["brand", "first_name", "user_id", "data_tariff_name", "data_kind", "data_term_days", "data_amount", "data_currency", "data_provider", "data_payment_id"] },
    "payment.refunded": { name: "Возврат платежа", hint: "Удобно отправлять в чат администратора", vars: ["brand", "user_id", "data_tariff_name", "data_kind", "data_amount", "data_currency", "data_provider", "data_payment_id"] },
    "trial.started": { name: "Пробный период выдан", hint: "Онбординг сразу после активации триала", vars: ["brand", "first_name", "user_id", "link"] },
    "trial.not_given": { name: "Пробный не выдан", hint: "Оплачен повторно, нужен возврат", vars: ["brand", "first_name", "data_amount", "data_currency"] },
    "user.created": { name: "Подписка создана", hint: "Новая подписка в панели", vars: ["brand", "first_name", "user_id", "link"] },
    "user.granted": { name: "Начислен бонус", hint: "Ручное продление или бонус от админа", vars: ["brand", "first_name", "user_id"] },
    "user.switched": { name: "Смена тарифа", hint: "Подписка переведена на новый тариф", vars: ["brand", "first_name", "user_id"] },
    "user.reissued": { name: "Ссылка перевыпущена", hint: "Подписчик или админ перевыпустил ссылку подписки", vars: ["brand", "first_name", "user_id"] },
    "user.started": { name: "Подписка активирована", hint: "Первый старт подписки", vars: ["brand", "first_name", "user_id"] },
    "user.expiring": { name: "Подписка скоро закончится", hint: "Дополнительная реакция на событие срока", vars: ["brand", "first_name", "user_id", "data_days"] },
    "user.expired": { name: "Подписка истекла", hint: "Дополнительная реакция на окончание", vars: ["brand", "first_name", "user_id"] },
    "user.removed": { name: "Подписка удалена", hint: "Удаление подписки из панели", vars: ["brand", "user_id"] },
    "traffic.90": { name: "Трафик 90%", hint: "Израсходовано 90% лимита", vars: ["brand", "first_name", "user_id"] },
    "traffic.100": { name: "Трафик 100%", hint: "Лимит трафика исчерпан", vars: ["brand", "first_name", "user_id"] },
    "device.bound": { name: "Привязано новое устройство", hint: "Полезно для уведомлений безопасности", vars: ["brand", "first_name", "data_label"] },
    "device.unbound": { name: "Устройство отвязано", hint: "Отвязка устройства от подписки", vars: ["brand", "first_name", "data_label"] },
    "node.down": { name: "Узел недоступен (админу)", hint: "Укажите ваш Telegram ID чата!", vars: ["data_name", "data_code", "data_node_id"] },
    "node.up": { name: "Узел снова онлайн (админу)", hint: "Укажите ваш Telegram ID чата!", vars: ["data_name", "data_node_id"] },
    "balance.topup": { name: "Пополнение баланса", hint: "Событие пополнения баланса", vars: ["brand", "first_name", "data_amount", "data_currency"] },
  };

  function comparable(a) {
    return JSON.stringify({
      builtin: a.builtin || {},
      rules: (a.rules || []).map((r) => ({ ...r, created: 0 })),
      hooks: a.hooks || {},
    });
  }

  function setSaved(a) {
    saved = clone(a);
    savedHash = comparable(saved);
  }

  function dirty() { return !!(saved && draft && savedHash !== comparable(draft)); }
  function getDraft() { return draft; }

  function renderBuiltins() {
    const box = $("builtins-list");
    box.replaceChildren();
    draft.builtin = draft.builtin || {};
    const groups = new Map();
    for (const b of view.builtins || []) {
      if (!groups.has(b.group)) groups.set(b.group, []);
      groups.get(b.group).push(b);
    }
    for (const [grp, items] of groups) {
      box.append(el("h3", { class: "gap-top-sm", text: grp }));
      for (const meta of items) {
        const cur = draft.builtin[meta.key] || { mode: "", message: { text: "", rows: [] } };
        const isOpen = openBuiltins.has(meta.key);
        const modeLabel = cur.mode === "own" ? "Своё сообщение" : cur.mode === "off" ? "Выключено" : "Стандартное";
        const modeBadgeClass = cur.mode === "own" ? "accent" : cur.mode === "off" ? "bad" : "";
        const st = statsText("m." + meta.key);

        const head = el("div", { class: "row between wrap", style: "cursor:pointer", onclick: () => {
          if (openBuiltins.has(meta.key)) {
            openBuiltins.delete(meta.key);
          } else {
            openBuiltins.add(meta.key);
            const pvText = cur.mode === "own" ? (cur.message?.text || "") : ((view.builtin_defaults || {})[meta.key] || "");
            const pvRows = cur.mode === "own" ? (cur.message?.rows || []) : [];
            setLivePreview({
              subtitle: meta.name + " · с примером данных",
              tip: cur.mode === "off" ? "Это уведомление сейчас выключено." : "Так уведомление придёт подписчику в Telegram.",
              text: pvText,
              rows: pvRows,
              media: cur.mode === "own" ? attachment(cur.message || {}) : null,
              sim: { status: "", tariff: "", sample: true },
            });
          }
          renderBuiltins();
        } },
          el("div", {},
            el("div", { class: "row wrap" }, el("b", { text: meta.name }), el("span", { class: "badge " + modeBadgeClass, text: modeLabel })),
            el("div", { class: "muted small", text: meta.hint + (st ? " · " + st : "") })),
          el("button", { type: "button", class: "btn tiny", text: isOpen ? "Свернуть" : "Настроить" }));

        const card = el("div", { class: "subcard" }, head);
        if (isOpen) {
          const sel = el("select");
          for (const [v, t] of [["", "Стандартное сообщение Mikan"], ["own", "Своё сообщение (Markdown + кнопки)"], ["off", "Не отправлять"]]) {
            sel.append(el("option", { value: v, text: t }));
          }
          sel.value = cur.mode || "";
          sel.onchange = () => {
            if (!sel.value) {
              delete draft.builtin[meta.key];
            } else {
              draft.builtin[meta.key] = { mode: sel.value, message: cur.message || { text: "", rows: [] } };
              if (sel.value === "own" && !draft.builtin[meta.key].message.text) {
                draft.builtin[meta.key].message.text = (view.builtin_defaults || {})[meta.key] || "";
              }
            }
            onChange();
            renderBuiltins();
          };

          const body = el("div", { class: "stack gap-top" },
            el("div", { class: "field narrow-input" }, el("label", { text: "Режим отправки" }), sel));

          if (meta.panel && view.panel_notify && view.panel_notify[meta.key] === false) {
            body.append(el("div", { class: "banner warn small", text: "В панели Mikan это напоминание сейчас выключено («Настроить → Напоминания клиентам»)." }));
          }
          if (cur.mode === "own") {
            const varKeys = (meta.vars || "").split(/\s+/).filter(Boolean).map((x) => x.replace(/[{}]/g, ""));
            body.append(messageEditor(draft.builtin[meta.key].message, onChange, varKeys, meta.name));
          } else if (!cur.mode) {
            const defTxt = (view.builtin_defaults || {})[meta.key] || "";
            if (defTxt) body.append(el("div", { class: "field" }, el("label", { text: "Текущий стандартный текст" }), el("pre", { class: "code", style: "white-space:pre-wrap;padding:8px", text: defTxt })));
          }
          card.append(body);
        }
        box.append(card);
      }
    }
  }

  const RULE_PRESETS = [
    {
      label: "🔥 Дожим триала (80% трафика)",
      rule: () => ({
        name: "Дожим горячего триала (80%)",
        on: true,
        trigger: "traffic_pct",
        threshold: 80,
        delay: 0,
        audience: "trial",
        only_no_active: true,
        tariffs: [],
        message: {
          text: "{first_name}, ты уже использовал **{traffic_pct}%** пробного трафика (осталось **{left}**) ⚡️\n\nВидно, что VPN зашёл! Оформи полную подписку сейчас — без лимита по обычному трафику и сразу на все нужные устройства ✨",
          rows: [[{ label: "⚡ Оформить подписку", do: "buy", style: "success" }]],
        },
      }),
    },
    {
      label: "💌 Win-back (+7 дн.)",
      rule: () => ({
        name: "Мягкий win-back (+7 дней)",
        on: true,
        trigger: "after_end",
        delay: 10080,
        audience: "paid",
        only_no_active: true,
        tariffs: [],
        message: {
          text: "{first_name}, привет 👋\n\nНеделю назад закончилась твоя подписка в **{brand}**. Если просто забыл продлить или VPN снова пригодится — всё на месте, ссылка и настройки сохранились ✨",
          rows: [[{ label: "⚡ Продлить подписку", do: "renew", style: "primary" }]],
        },
      }),
    },
    {
      label: "🎁 Win-back (+21 дн.)",
      rule: () => ({
        name: "Мягкий win-back (+21 день)",
        on: true,
        trigger: "after_end",
        delay: 30240,
        audience: "paid",
        only_no_active: true,
        tariffs: [],
        message: {
          text: "{first_name}, давно не виделись 👋\n\nЕсли снова понадобится быстрый VPN для YouTube, работы или обхода глушилок — твоя подписка в **{brand}** готова к продлению в пару кликов 💜",
          rows: [[{ label: "⚡ Вернуться в Shine", do: "renew", style: "success" }]],
        },
      }),
    },
  ];

  function renderPresets() {
    const box = $("rule-presets");
    if (!box) return;
    box.replaceChildren(
      el("span", { class: "muted small", text: "Готовые сценарии:" }),
      ...RULE_PRESETS.map((p) => el("button", {
        type: "button",
        class: "chip",
        text: p.label,
        onclick: () => {
          if (!draft) return;
          draft.rules = draft.rules || [];
          if (draft.rules.length >= MAX_RULES) {
            K.showError(`Достигнут лимит автосообщений (${MAX_RULES}).`);
            return;
          }
          const id = newID();
          draft.rules.push({ id, ...p.rule() });
          openRules.add(id);
          onChange();
          renderRules();
        },
      })),
    );
  }

  function renderRules() {
    renderPresets();
    const box = $("rules-list");
    box.replaceChildren();
    $("rule-add").disabled = false;
    const rules = draft.rules || [];
    if (!rules.length) {
      box.append(el("p", { class: "empty", text: "Автоцепочек пока нет. Нажмите «+ Автосообщение» или выберите готовый сценарий выше." }));
      return;
    }

    rules.forEach((r, idx) => {
      const trigMeta = (view.triggers || []).find((t) => t.key === r.trigger);
      const isOpen = openRules.has(r.id);
      const st = statsText("r." + r.id);

      const toggle = el("input", { type: "checkbox" });
      toggle.checked = !!r.on;
      toggle.onclick = (ev) => ev.stopPropagation();
      toggle.onchange = () => { r.on = toggle.checked; onChange(); renderRules(); };

      const audLabel = r.audience === "trial" ? "Только триал" : r.audience === "paid" ? "Только платные" : "";

      const head = el("div", { class: "row between wrap", style: "cursor:pointer", onclick: () => {
        if (openRules.has(r.id)) {
          openRules.delete(r.id);
        } else {
          openRules.add(r.id);
          setLivePreview({
            subtitle: (r.name || "Автосообщение") + " · с примером данных",
            tip: "Предпросмотр автосообщения.",
            text: r.message?.text || "",
            rows: r.message?.rows || [],
            media: attachment(r.message || {}),
            sim: { status: "", tariff: "", sample: true },
          });
        }
        renderRules();
      } },
        el("div", { class: "row wrap" },
          el("label", { class: "switch", onclick: (e) => e.stopPropagation() }, toggle),
          el("div", {},
            el("div", { class: "row wrap" },
              el("b", { text: r.name || "Без названия" }),
              el("span", { class: "badge " + (r.on ? "good" : ""), text: r.on ? "Вкл" : "Выкл" }),
              trigMeta ? el("span", { class: "badge", text: trigMeta.name }) : null,
              r.trigger === "traffic_pct" ? el("span", { class: "badge accent", text: `≥${r.threshold || 80}%` }) : null,
              r.trigger !== "traffic_pct" && r.delay ? el("span", { class: "badge", text: formatDelay(r.delay) }) : null,
              audLabel ? el("span", { class: "badge accent", text: audLabel }) : null,
              r.only_no_active ? el("span", { class: "badge", text: "без активной" }) : null),
            st ? el("div", { class: "muted small", text: st }) : null)),
        el("button", { type: "button", class: "btn tiny", text: isOpen ? "Свернуть" : "Редактировать" }));

      const card = el("div", { class: "subcard" }, head);
      if (isOpen) {
        const nameIn = el("input", { type: "text", maxlength: "60", value: r.name || "", placeholder: "Название правила" });
        nameIn.oninput = () => { r.name = nameIn.value; onChange(); };

        const trigSel = el("select");
        for (const t of view.triggers || []) trigSel.append(el("option", { value: t.key, text: t.name }));
        trigSel.value = r.trigger || "no_sub";
        trigSel.onchange = () => {
          r.trigger = trigSel.value;
          if (r.trigger === "traffic_pct") {
            r.threshold = r.threshold || 80;
            r.delay = 0;
          } else {
            delete r.threshold;
          }
          onChange();
          renderRules();
        };

        const delBtn = el("button", {
          type: "button", class: "btn small danger", text: "Удалить правило",
          onclick: () => ask(delBtn, "Удалить автосообщение?", () => {
            rules.splice(idx, 1);
            openRules.delete(r.id);
            onChange();
            renderRules();
          }, "Удалить"),
        });

        const body = el("div", { class: "stack gap-top" },
          el("div", { class: "grid-2" },
            el("div", { class: "field" }, el("label", { text: "Название" }), nameIn),
            el("div", { class: "field" }, el("label", { text: "Событие-триггер" }), trigSel)));

        if (r.trigger === "traffic_pct") {
          const thrIn = el("input", { type: "number", min: "1", max: "100", step: "1", value: String(r.threshold || 80) });
          thrIn.oninput = () => {
            r.threshold = Math.min(100, Math.max(1, Math.trunc(Number(thrIn.value) || 80)));
            onChange();
          };
          const quickPct = el("div", { class: "row wrap" }, ...[75, 80, 90, 100].map((p) =>
            el("button", { type: "button", class: "btn tiny", text: p + "%", onclick: () => { r.threshold = p; thrIn.value = String(p); onChange(); } })));
          body.append(el("div", { class: "field" },
            el("label", { text: "Порог расхода трафика (1–100% от лимита)" }),
            el("div", { class: "row wrap" }, el("div", { style: "width:110px" }, thrIn), quickPct)));
        } else {
          const delayIn = el("input", { type: "number", min: "0", max: "86400", step: "1", value: String(r.delay || 0) });
          delayIn.oninput = () => {
            r.delay = Math.min(86400, Math.max(0, Math.trunc(Number(delayIn.value) || 0)));
            onChange();
          };
          const quickDelays = el("div", { class: "row wrap" }, ...[[0, "сразу"], [60, "1 ч"], [180, "3 ч"], [1440, "1 дн"], [4320, "3 дн"], [10080, "7 дн"], [20160, "14 дн"], [30240, "21 дн"]].map(([m, lbl]) =>
            el("button", { type: "button", class: "btn tiny", text: lbl, onclick: () => { r.delay = m; delayIn.value = String(m); onChange(); } })));
          body.append(el("div", { class: "field" },
            el("label", { text: "Сдвиг по времени (в минутах; 0 — сразу)" }),
            el("div", { class: "row wrap" }, el("div", { style: "width:140px" }, delayIn), quickDelays)));
        }

        if (trigMeta && trigMeta.sub) {
          const audSel = el("select");
          for (const [val, txt] of [["", "Любые подписки"], ["trial", "Только пробные (source=trial)"], ["paid", "Только платные (не пробные и не бесплатные)"]]) {
            audSel.append(el("option", { value: val, text: txt }));
          }
          audSel.value = r.audience || "";
          audSel.onchange = () => { r.audience = audSel.value; onChange(); };

          body.append(el("div", { class: "field narrow-input" },
            el("label", { text: "Тип подписки (аудитория)" }),
            audSel));

          if (r.trigger === "after_end" || r.trigger === "traffic_pct") {
            const noActCb = el("input", { type: "checkbox" });
            noActCb.checked = !!r.only_no_active;
            noActCb.onchange = () => { r.only_no_active = noActCb.checked; onChange(); };
            const noActLbl = r.trigger === "traffic_pct"
              ? "Пропускать, если у пользователя уже есть другая активная платная подписка"
              : "Пропускать, если у пользователя уже есть другая активная подписка (важно для win-back)";
            body.append(el("label", { class: "switch" }, noActCb, el("span", { text: noActLbl })));
          }

          body.append(el("div", { class: "field" },
            el("label", { text: "Только для тарифов (пусто — любые)" }),
            tariffChips(r.tariffs || [], view.tariffs || [], (sel) => {
              r.tariffs = sel;
              onChange();
            })));
        }

        if (r.trigger === "expiring") {
          const daysSel = el("select");
          for (const [val, txt] of [["0", "Оба напоминания (за 3 дня и за 1 день)"], ["3", "Только за 3 дня"], ["1", "Только за 1 день"]]) {
            daysSel.append(el("option", { value: val, text: txt }));
          }
          daysSel.value = String(r.days || 0);
          daysSel.onchange = () => { r.days = Number(daysSel.value) || 0; onChange(); };
          body.append(el("div", { class: "field narrow-input" }, el("label", { text: "На какое напоминание срабатывать" }), daysSel));
        }

        if (r.trigger === "paid") {
          const firstCb = el("input", { type: "checkbox" });
          firstCb.checked = !!r.first;
          firstCb.onchange = () => { r.first = firstCb.checked; onChange(); };
          body.append(el("label", { class: "switch" }, firstCb, el("span", { text: "Только при первой покупке новой подписки" })));
        }

        if (trigMeta && trigMeta.notice) {
          const repCb = el("input", { type: "checkbox" });
          repCb.checked = !!r.replace;
          repCb.onchange = () => { r.replace = repCb.checked; onChange(); };
          body.append(el("label", { class: "switch" }, repCb, el("span", { text: "Заменить стандартное напоминание панели этим сообщением" })));
        }

        r.message = r.message || { text: "", rows: [] };
        body.append(messageEditor(r.message, onChange, null, r.name || "Автосообщение"));
        body.append(el("div", { class: "row" }, delBtn));
        card.append(body);
      }
      box.append(card);
    });
  }

  function renderHooks() {
    const v3Info = (view && view.v3) || {};
    $("hooks-warn").hidden = !!v3Info.events_ready;
    const box = $("hooks-list");
    box.replaceChildren();
    draft.hooks = draft.hooks || {};
    const grantedChats = v3Info.granted_chats || [];

    for (const typ of view.hook_types || []) {
      const meta = HOOK_META[typ] || { name: typ, hint: "", vars: ["brand", "first_name", "event", "user_id"] };
      const cur = draft.hooks[typ] || { on: false, target: "", chat: 0, thread_id: 0, message: { text: "", rows: [] } };
      const isOpen = openHooks.has(typ);
      const st = statsText("h." + typ);

      const destBadge = cur.target === "alert"
        ? el("span", { class: "badge accent", text: "алерт админу" })
        : cur.chat
          ? el("span", { class: "badge accent", text: "чат " + cur.chat + (cur.thread_id ? " #" + cur.thread_id : "") })
          : null;

      const head = el("div", { class: "row between wrap", style: "cursor:pointer", onclick: () => {
        if (openHooks.has(typ)) {
          openHooks.delete(typ);
        } else {
          openHooks.add(typ);
          setLivePreview({
            subtitle: meta.name + " · с примером данных",
            tip: "Предпросмотр реакции на событие " + typ + ".",
            text: cur.message?.text || "",
            rows: cur.message?.rows || [],
            media: attachment(cur.message || {}),
            sim: { status: "", tariff: "", sample: true },
          });
        }
        renderHooks();
      } },
        el("div", {},
          el("div", { class: "row wrap" },
            el("code", { text: typ }),
            el("b", { text: meta.name }),
            el("span", { class: "badge " + (cur.on ? "good" : ""), text: cur.on ? "Вкл" : "Выкл" }),
            destBadge),
          el("div", { class: "muted small", text: meta.hint + (st ? " · " + st : "") })),
        el("button", { type: "button", class: "btn tiny", text: isOpen ? "Свернуть" : "Настроить" }));

      const card = el("div", { class: "subcard" }, head);
      if (isOpen) {
        const pruneOrKeepHook = () => {
          const hasMsg = Boolean((cur.message?.text || "").trim() || (cur.message?.rows && cur.message.rows.length) || attachment(cur.message || {}));
          if (!cur.on && !cur.chat && !cur.target && !hasMsg) {
            delete draft.hooks[typ];
          } else {
            draft.hooks[typ] = cur;
          }
        };
        const onCb = el("input", { type: "checkbox" });
        onCb.checked = !!cur.on;
        onCb.onchange = () => {
          cur.on = onCb.checked;
          if (cur.on && typ.startsWith("node.") && !cur.chat && !cur.target) {
            cur.target = "alert";
          }
          pruneOrKeepHook();
          onChange();
          renderHooks();
        };

        const targetSel = el("select");
        if (!typ.startsWith("node.")) {
          targetSel.append(el("option", { value: "subscriber", text: "Подписчику из события" }));
        }
        targetSel.append(el("option", { value: "alert", text: "Алерт админу в Mikan (alerts:send)" }));
        for (const gc of grantedChats) {
          const k = "granted:" + gc.id + ":" + (gc.thread_id || 0);
          const lbl = "Чат: " + (gc.title || gc.id) + (gc.thread_id ? " (тема #" + gc.thread_id + ")" : "");
          targetSel.append(el("option", { value: k, text: lbl }));
        }
        targetSel.append(el("option", { value: "chat", text: "Указать Telegram ID чата вручную" }));

        const matchedGranted = grantedChats.find((gc) => gc.id === cur.chat && (gc.thread_id || 0) === (cur.thread_id || 0));
        if (cur.target === "alert") targetSel.value = "alert";
        else if (matchedGranted) targetSel.value = "granted:" + matchedGranted.id + ":" + (matchedGranted.thread_id || 0);
        else if (cur.chat) targetSel.value = "chat";
        else targetSel.value = typ.startsWith("node.") ? "alert" : "subscriber";

        const chatIn = el("input", {
          type: "text", inputmode: "numeric", spellcheck: "false",
          value: cur.chat ? String(cur.chat) : "",
          placeholder: "Telegram ID чата (например -100…)",
        });
        const threadIn = el("input", {
          type: "text", inputmode: "numeric", spellcheck: "false",
          value: cur.thread_id ? String(cur.thread_id) : "",
          placeholder: "ID темы форума (опционально)",
        });
        const manualWrap = el("div", { class: "grid-2" },
          el("div", { class: "field" }, el("label", { text: "ID чата получателя" }), chatIn),
          el("div", { class: "field" }, el("label", { text: "ID темы (thread_id)" }), threadIn));
        manualWrap.hidden = targetSel.value !== "chat";

        const checkChatValidity = () => {
          const v = chatIn.value.trim();
          const num = /^-?\d+$/.test(v) ? Number(v) : NaN;
          const badFormat = v !== "" && (!Number.isSafeInteger(num) || Math.abs(num) > MAX_SAFE_CHAT_ID);
          const missingNodeChat = targetSel.value === "chat" && typ.startsWith("node.") && cur.on && !cur.chat;
          chatIn.classList.toggle("invalid", badFormat || missingNodeChat);
        };
        checkChatValidity();

        targetSel.onchange = () => {
          const val = targetSel.value;
          manualWrap.hidden = val !== "chat";
          if (val === "alert") {
            cur.target = "alert";
            cur.chat = 0;
            cur.thread_id = 0;
          } else if (val === "subscriber") {
            delete cur.target;
            cur.chat = 0;
            cur.thread_id = 0;
          } else if (val.startsWith("granted:")) {
            const [, cid, tid] = val.split(":");
            delete cur.target;
            cur.chat = Number(cid) || 0;
            cur.thread_id = Number(tid) || 0;
          } else {
            delete cur.target;
          }
          checkChatValidity();
          pruneOrKeepHook();
          onChange();
          renderHooks();
        };

        chatIn.oninput = () => {
          const v = chatIn.value.trim();
          const num = /^-?\d+$/.test(v) ? Number(v) : 0;
          cur.chat = (/^-?\d+$/.test(v) && Number.isSafeInteger(num) && Math.abs(num) <= MAX_SAFE_CHAT_ID) ? num : 0;
          checkChatValidity();
          pruneOrKeepHook();
          onChange();
        };
        threadIn.oninput = () => {
          const v = threadIn.value.trim();
          const num = /^\d+$/.test(v) ? Number(v) : 0;
          cur.thread_id = (/^\d+$/.test(v) && Number.isSafeInteger(num)) ? num : 0;
          pruneOrKeepHook();
          onChange();
        };

        cur.message = cur.message || { text: "", rows: [] };
        card.append(el("div", { class: "stack gap-top" },
          el("label", { class: "switch" }, onCb, el("span", { text: "Отправлять реакцию при событии " + typ })),
          el("div", { class: "field narrow-input" }, el("label", { text: "Куда отправлять" }), targetSel),
          manualWrap,
          messageEditor(cur.message, () => { pruneOrKeepHook(); onChange(); }, meta.vars, meta.name)));
      }
      box.append(card);
    }
  }

  function formatDelay(min) {
    if (!min) return "сразу";
    if (min % 1440 === 0) return (min / 1440) + " дн.";
    if (min % 60 === 0) return (min / 60) + " ч.";
    return min + " мин.";
  }

  function init(cb) {
    onChange = cb;
    const panel = document.querySelector('[data-panel="notify"]');
    for (const btn of panel.querySelectorAll(".subtab")) {
      btn.onclick = () => {
        for (const b of panel.querySelectorAll(".subtab")) b.classList.toggle("active", b === btn);
        for (const p of panel.querySelectorAll(".subpanel")) p.hidden = p.dataset.subpanel !== btn.dataset.subtab;
      };
    }
    $("rule-add").onclick = () => {
      if (!draft) return;
      draft.rules = draft.rules || [];
      if (draft.rules.length >= MAX_RULES) {
        K.showError(`Достигнут лимит автосообщений (${MAX_RULES}).`);
        return;
      }
      const id = newID();
      draft.rules.push({
        id, name: "Новое автосообщение", on: true, trigger: "no_sub", delay: 60,
        tariffs: [], message: { text: "", rows: [] },
      });
      openRules.add(id);
      onChange();
      renderRules();
    };
  }

  function applyView(v, force) {
    view = v;
    $("hooks-warn").hidden = !!(v && v.v3 && v.v3.events_ready);
    const raw = clone(v.auto || {});
    const incoming = {
      rules: Array.isArray(raw.rules) ? raw.rules : [],
      builtin: raw.builtin || {},
      hooks: raw.hooks || {},
    };
    const incomingHash = comparable(incoming);
    const serverChanged = !saved || incomingHash !== savedHash;
    if (force || !saved || (serverChanged && !dirty())) {
      setSaved(incoming);
      draft = clone(incoming);
      renderBuiltins();
      renderRules();
      renderHooks();
    } else {
      setSaved(incoming);
    }
  }

  function syncPreview() {
    if (!view || !draft) return;
    const firstKey = openBuiltins.values().next().value;
    if (firstKey) {
      const meta = (view.builtins || []).find((b) => b.key === firstKey);
      const cur = (draft.builtin || {})[firstKey] || { mode: "", message: { text: "", rows: [] } };
      if (meta) {
        const pvText = cur.mode === "own" ? (cur.message?.text || "") : ((view.builtin_defaults || {})[firstKey] || "");
        const pvRows = cur.mode === "own" ? (cur.message?.rows || []) : [];
        setLivePreview({
          subtitle: meta.name + " · с примером данных",
          tip: cur.mode === "off" ? "Это уведомление сейчас выключено." : "Так уведомление придёт подписчику в Telegram.",
          text: pvText,
          rows: pvRows,
          media: cur.mode === "own" ? attachment(cur.message || {}) : null,
          sim: { status: "", tariff: "", sample: true },
        });
      }
    }
  }

  function revert() {
    if (!saved) return;
    draft = clone(saved);
    renderBuiltins();
    renderRules();
    renderHooks();
  }

  return { init, applyView, dirty, getDraft, revert, syncPreview };
})();
