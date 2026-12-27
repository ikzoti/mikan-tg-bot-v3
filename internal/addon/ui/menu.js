// Tab 1: Unified Menu & System Screens Constructor with Live Interactive Telegram Preview.
"use strict";

window.MenuTab = (() => {
  const { $, el, clone, newID, ask, attachment, STYLE_NAMES, emojiInput, mediaEditor, markdownToolbar, rowsEditor, tariffChips, setLivePreview } = K;

  // System screens rendered by Mikan (templates live in settings.texts, media in settings.screen_media).
  const SYS_SCREENS = [
    {
      key: "sub",
      name: "Подписка",
      short: "Статус, срок, трафик, новая ссылка",
      tpl: "sub.screen",
      buttonsNote: "Настройте подписи, TG Premium эмодзи и цвета системных кнопок этого экрана прямо здесь.",
      buttons: [
        { iconKey: "traffic", textKey: "buyTraffic", name: "Докупить трафик" },
        { iconKey: "buy_device", textKey: "buyDevice", name: "Докупить устройство" },
        { iconKey: "newlink", name: "Новая ссылка" },
        { iconKey: "remove", textKey: "removeSub", name: "Убрать из бота" },
        { iconKey: "subitem", name: "Подписка в списке (переключатель)" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
    {
      key: "subs",
      name: "Мои подписки",
      short: "Переключение, если подписок несколько",
      tpl: "subs.screen",
      itemTpl: "subs.item",
      itemTitle: "Как выглядит одна подписка в списке",
      buttonsNote: "Настройте иконки и цвета кнопок переключения подписок и «Назад».",
      buttons: [
        { iconKey: "subitem", name: "Подписка в списке" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
    {
      key: "connect",
      name: "Подключить устройство",
      short: "Инструкция, копирование ссылки и QR",
      tpl: "connect.screen",
      buttonsNote: "Настройте TG Premium эмодзи, цвета и надписи кнопок экрана подключения.",
      buttons: [
        { iconKey: "copy", name: "Скопировать ссылку" },
        { iconKey: "qr", name: "QR-код" },
        { iconKey: "app", textKey: "openPage", name: "Открыть страницу подписки" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
    {
      key: "devices",
      name: "Устройства",
      short: "Список привязанных устройств и отвязка",
      tpl: "devices.screen",
      itemTpl: "devices.item",
      itemTitle: "Как выглядит одно устройство в списке",
      buttonsNote: "Настройте кнопки отвязки, «Докупить устройство» и «Назад».",
      buttons: [
        { iconKey: "device", name: "Устройство в списке (отвязка)" },
        { iconKey: "buy_device", textKey: "buyDevice", name: "Докупить устройство" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
    {
      key: "diagnose",
      name: "Диагностика",
      short: "Автопроверка «Не работает VPN?»",
      tpl: "diagnose.screen",
      buttonsNote: "Настройте иконки и цвета кнопок диагностики, быстрого ремонта и перехода в поддержку.",
      buttons: [
        { iconKey: "diagnose", name: "Кнопка «Не работает VPN?» (в меню)" },
        { iconKey: "buy", textKey: "buy", name: "Купить подписку" },
        { iconKey: "renew", name: "Продлить подписку" },
        { iconKey: "traffic", textKey: "buyTraffic", name: "Докупить трафик" },
        { iconKey: "devices", name: "Устройства" },
        { iconKey: "buy_device", textKey: "buyDevice", name: "Докупить устройство" },
        { iconKey: "connect", name: "Подключить устройство" },
        { iconKey: "support", textKey: "support", name: "Поддержка" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
    {
      key: "shop",
      name: "Покупка и продление",
      short: "Список тарифов для покупки и продления",
      tpl: "shop.list",
      itemTpl: "shop.item",
      itemTitle: "Как выглядит один тариф в списке",
      buttonsNote: "Настройте кнопки тарифов, «Поддержка» и «Назад».",
      buttons: [
        { iconKey: "tariff", name: "Тариф в списке" },
        { iconKey: "support", textKey: "support", name: "Поддержка" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
    {
      key: "tariff",
      name: "Выбранный тариф",
      short: "Выбор срока и способа оплаты тарифа",
      tpl: "shop.tariff",
      buttonsNote: "Настройте кнопки сроков и каждого способа оплаты (свой текст, TG Premium иконка и цвет).",
      buttons: [
        { iconKey: "term", name: "Срок тарифа" },
        { iconKey: "pay_card", textKey: "payCard", name: "Оплата картой / СБП (%s — цена)" },
        { iconKey: "pay_stars", textKey: "payStars", name: "Оплата Telegram Stars (%s — цена)" },
        { iconKey: "pay_crypto", textKey: "payCrypto", name: "Оплата криптой (%s — цена)" },
        { iconKey: "pay", name: "Другой способ оплаты (общий стиль)" },
        { iconKey: "payurl", textKey: "payButton", name: "Кнопка «Оплатить» в счёте (%s — сумма)" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
    {
      key: "traffic",
      name: "Пакеты трафика",
      short: "Меню докупки дополнительных ГБ",
      tpl: "traffic.screen",
      itemTpl: "traffic.item",
      itemTitle: "Как выглядит один пакет трафика",
      buttonsNote: "Настройте кнопки пакетов трафика, оплаты и «Назад».",
      buttons: [
        { iconKey: "package", name: "Пакет трафика" },
        { iconKey: "pay_card", textKey: "payCard", name: "Оплата картой / СБП (%s — цена)" },
        { iconKey: "pay_stars", textKey: "payStars", name: "Оплата Telegram Stars (%s — цена)" },
        { iconKey: "pay", name: "Другой способ оплаты (общий стиль)" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
    {
      key: "device",
      name: "Докупка устройства",
      short: "Покупка доп. слота устройства",
      tpl: "device.screen",
      buttonsNote: "Настройте саму кнопку «Докупить устройство» (текст, TG Premium иконка, цвет и где показывать), кнопки оплаты и все фразы этого экрана.",
      buttons: [
        { iconKey: "buy_device", textKey: "buyDevice", name: "Кнопка «Докупить устройство» (на Подписке и Устройствах)" },
        { iconKey: "pay_card", textKey: "payCard", name: "Оплата картой / СБП (%s — цена)" },
        { iconKey: "pay_stars", textKey: "payStars", name: "Оплата Telegram Stars (%s — цена)" },
        { iconKey: "pay_crypto", textKey: "payCrypto", name: "Оплата криптой (%s — цена)" },
        { iconKey: "pay", name: "Другой способ оплаты (общий стиль)" },
        { iconKey: "payurl", textKey: "payButton", name: "Кнопка «Оплатить» в счёте (%s — сумма)" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
      phrases: ["deviceTitle", "deviceNow", "deviceKeep", "deviceUntil", "deviceLeft", "deviceShortWarn", "deviceGone", "payHow", "payDevice", "paidDevice"],
    },
    {
      key: "referral",
      name: "Пригласить друга",
      short: "Реферальная ссылка, бонусы и антифрод",
      tpl: "referral.screen",
      buttonsNote: "Настройте иконки и цвета кнопок «Пригласить друга», «Поделиться», «Скопировать» и «Назад».",
      buttons: [
        { iconKey: "referral", name: "Кнопка «Пригласить друга» (в меню)" },
        { iconKey: "ref_share", name: "Поделиться с другом" },
        { iconKey: "copy", name: "Скопировать ссылку" },
        { iconKey: "back", textKey: "back", name: "Назад" },
      ],
    },
  ];

  const SYS_GROUPS = [
    { title: "Подписка и помощь", keys: ["sub", "subs", "connect", "devices", "diagnose"] },
    { title: "Магазин и оплата", keys: ["shop", "tariff", "traffic", "device"] },
    { title: "Рост", keys: ["referral"] },
  ];

  const ACTION_TO_SYS = {
    sub: "sub",
    subs: "subs",
    connect: "connect",
    devices: "devices",
    diagnose: "diagnose",
    buy: "shop",
    renew: "shop",
    traffic: "traffic",
    buy_device: "device",
    referral: "referral",
  };

  const DIAG_DEFAULT_TPL = "**{status_icon} Диагностика · {brand}**\n\n**{verdict}**\n{details}\n{down_nodes}\n\n{checklist}";
  const DIAG_DEFAULT_VARS = "{brand} {first_name} {name} {status_icon} {verdict} {details} {checklist} {down_nodes}";
  const DIAG_SCENARIOS = [
    {
      key: "ok",
      label: "Всё ок",
      status_icon: "✅",
      verdict: "Подписка активна, серверы работают штатно — со стороны сервиса проблем нет.",
      details: "Подписка «Основная» · до 12 янв 2027 (осталось 30 дней)\nТрафик: 12,4 ГБ (безлимит) · БС: 1,2 ГБ из 5 ГБ\nУстройства: 2 из 5",
      down_nodes: "",
      checklist: "Что проверить на устройстве:\n├ Обновите подписку в приложении (↻)\n├ Переключитесь на другой сервер или каскад\n└ При мобильных глушилках выберите раздел CDN",
      actions: ["connect", "support"],
    },
    {
      key: "expired",
      label: "Истекла",
      status_icon: "⛔️",
      verdict: "Подписка закончилась — доступ к VPN приостановлен.",
      details: "Подписка «Основная» истекла 2 дня назад.\nПосле продления доступ восстановится автоматически за 10–20 секунд.",
      down_nodes: "",
      checklist: "",
      actions: ["renew", "support"],
    },
    {
      key: "bs_empty",
      label: "Кончился БС",
      status_icon: "⚠️",
      verdict: "Закончился лимит трафика «Белые списки 🚀».",
      details: "Израсходовано 5,0 ГБ из 5,0 ГБ (сброс 1 фев).\nОбычные серверы продолжают работать, но обход глушилок ограничен.",
      down_nodes: "",
      checklist: "",
      actions: ["traffic", "connect"],
    },
    {
      key: "devices_limit",
      label: "Лимит устр.",
      status_icon: "📱",
      verdict: "Достигнут лимит привязанных устройств (5 из 5).",
      details: "Новое устройство не может подключиться, пока заняты все слоты подписки «Основная».",
      down_nodes: "",
      checklist: "",
      actions: ["devices", "buy_device"],
    },
    {
      key: "zero_bytes",
      label: "0 байт",
      status_icon: "🔌",
      verdict: "По подписке ещё не было трафика (0 Б) — похоже, профиль не добавлен в приложение.",
      details: "Подписка «Основная» активна до 12 янв 2027, но подключений ещё не было.",
      down_nodes: "",
      checklist: "├ Откройте «Подключить устройство» и добавьте ссылку в приложение\n├ Разрешите создание VPN-профиля в настройках телефона\n└ Если не получается — напишите в поддержку",
      actions: ["connect", "support"],
    },
    {
      key: "node_down",
      label: "Сбой ноды",
      status_icon: "🔧",
      verdict: "С подпиской всё в порядке, но на сервере сбой",
      details: "Подписка «Основная» активна · до 12 янв 2027 (осталось 30 дней)",
      down_nodes: "⚠️ Сейчас недоступны серверы: 🇩🇪 Германия. Переключитесь в приложении на другую локацию.",
      checklist: "Обновите подписку в приложении и выберите другую страну. Если не помогло — напишите в поддержку.",
      actions: ["connect", "support"],
    },
    {
      key: "no_sub",
      label: "Нет подписки",
      status_icon: "ℹ️",
      verdict: "К вашему Telegram-аккаунту пока не привязана подписка.",
      details: "Оформите подписку или привяжите уже существующую, чтобы начать пользоваться VPN.",
      down_nodes: "",
      checklist: "",
      actions: ["buy", "support"],
    },
  ];

  let view = null;
  let saved = null;
  let savedHash = "";
  let draft = null;
  let settingsDraft = null;
  let selectedKind = "custom"; // "custom" | "system"
  let selectedId = "";
  let editVariant = "one"; // "one" | "many" (active sub-count tab in editor)
  let diagScenario = "ok";
  let previewHistory = []; // [{ kind, id }]
  let sim = { status: "", subs: "", tariff: "", sample: true };
  let onChange = () => {};
  let onOpenLook = () => {};
  const MAX_SCREENS = 60;

  function comparable(m) {
    return JSON.stringify({
      on: !!m.on,
      main: m.main || "",
      expired: m.expired || "",
      welcome: m.welcome || "",
      screens: (m.screens || []).map((s) => ({
        id: s.id,
        name: s.name || "",
        text: s.text || "",
        text_many: s.text_many || "",
        media: s.media || null,
        media_many: s.media_many || null,
        back: !!s.back,
        rows: s.rows || [],
      })),
    });
  }

  function setSaved(m) {
    saved = clone(m);
    savedHash = comparable(saved);
  }

  function dirty() {
    return !!(saved && draft && savedHash !== comparable(draft));
  }

  function getDraft() { return draft; }

  function textMeta(key) {
    return ((view && view.texts) || []).find((t) => t.key === key) || null;
  }

  function parseVarKeys(varsStr) {
    const out = [];
    for (const m of String(varsStr || "").matchAll(/\{([a-z0-9_]+)\}/g)) {
      if (!out.includes(m[1])) out.push(m[1]);
    }
    return out;
  }

  function analyzeGraph(m) {
    const ids = new Set((m.screens || []).map((s) => s.id));
    const incoming = new Map();
    const outgoing = new Map();
    const broken = [];
    for (const id of ids) {
      incoming.set(id, 0);
      outgoing.set(id, []);
    }
    for (const s of m.screens || []) {
      for (const row of s.rows || []) {
        for (const b of row) {
          if (b.do === "screen") {
            if (!b.to || !ids.has(b.to)) {
              broken.push({ from: s.name || s.id, label: b.label || "…", to: b.to || "(пусто)" });
            } else {
              incoming.set(b.to, (incoming.get(b.to) || 0) + 1);
              outgoing.get(s.id).push(b.to);
            }
          }
        }
      }
    }
    const roots = new Set([m.main, m.expired, m.welcome].filter((x) => x && ids.has(x)));
    const reachable = new Set();
    const queue = [...roots];
    while (queue.length) {
      const cur = queue.shift();
      if (reachable.has(cur)) continue;
      reachable.add(cur);
      for (const nxt of outgoing.get(cur) || []) {
        if (!reachable.has(nxt)) queue.push(nxt);
      }
    }
    const orphans = [...ids].filter((id) => !reachable.has(id));
    return { incoming, outgoing, broken, orphans, roots };
  }

  function fillRootSelect(selectEl, value, allowEmpty, emptyLabel) {
    selectEl.replaceChildren();
    if (allowEmpty) selectEl.append(el("option", { value: "", text: emptyLabel }));
    for (const s of draft.screens || []) {
      selectEl.append(el("option", { value: s.id, text: (s.name || s.id) + " (" + s.id + ")" }));
    }
    selectEl.value = value || "";
  }

  function renderRoots() {
    $("menu-on").checked = !!draft.on;
    $("menu-on").disabled = false;
    const starterBtn = $("menu-starter");
    if (starterBtn) starterBtn.disabled = false;
    $("screen-add").disabled = false;
    fillRootSelect($("menu-main"), draft.main, true, "— выберите главный экран —");
    fillRootSelect($("menu-expired"), draft.expired, true, "— как главное меню —");
    fillRootSelect($("menu-welcome"), draft.welcome, true, "— стандартное приветствие —");
    $("menu-main").disabled = false;
    $("menu-expired").disabled = false;
    $("menu-welcome").disabled = false;
  }

  function renderSystemList() {
    const box = $("sys-screen-list");
    if (!box) return;
    box.replaceChildren();
    const texts = (settingsDraft && settingsDraft.texts) || {};
    const mediaMap = (settingsDraft && settingsDraft.screen_media) || {};

    const mergedSubs = Boolean(settingsDraft && settingsDraft.subs_in_sub);
    if (mergedSubs && selectedKind === "system" && selectedId === "subs") {
      selectedId = "sub";
    }

    const byKey = new Map(SYS_SCREENS.map((s) => [s.key, s]));
    for (const grp of SYS_GROUPS) {
      const grid = el("div", { class: "sys-group-grid" });
      for (const key of grp.keys) {
        const sys = byKey.get(key);
        if (!sys) continue;
        if (sys.key === "subs" && mergedSubs) continue;
        const hasMany = sys.key === "sub" && Boolean((texts["sub.screen_many"] || "").trim() || (mediaMap.sub_many && mediaMap.sub_many.kind && mediaMap.sub_many.source));
        const hasText = Boolean((texts[sys.tpl] || "").trim() || (sys.itemTpl && (texts[sys.itemTpl] || "").trim()) || (sys.key === "sub" && (texts["sub.screen_many"] || "").trim()));
        const med = mediaMap[sys.key];
        const hasMedia = Boolean((med && med.kind && med.source) || (sys.key === "sub" && mediaMap.sub_many && mediaMap.sub_many.kind && mediaMap.sub_many.source));
        const isCustomized = hasText || hasMedia;
        const isActive = selectedKind === "system" && selectedId === sys.key;

        const badges = [];
        if (hasText) badges.push(el("span", { class: "badge accent", text: "Свой текст" }));
        if (hasMedia) badges.push(el("span", { class: "badge good", text: "Медиа" }));
        if (sys.key === "sub" && mergedSubs) badges.push(el("span", { class: "badge good", text: "+ Подписки" }));
        if (hasMany) badges.push(el("span", { class: "badge accent", text: "1 / 2+" }));
        if (sys.key === "referral" && settingsDraft && settingsDraft.referral && settingsDraft.referral.enabled) {
          badges.push(el("span", { class: "badge good", text: "Вкл" }));
        }

        grid.append(el("button", {
          type: "button",
          class: "screen-item" + (isActive ? " active" : ""),
          onclick: () => {
            selectedKind = "system";
            selectedId = sys.key;
            editVariant = "one";
            previewHistory = [];
            renderSidebar();
            renderEditor();
          },
        },
          el("div", { class: "screen-item-top" },
            el("span", { class: "screen-item-name" },
              isCustomized ? el("span", { class: "custom-dot", title: "Настроен свой текст или медиа" }) : null,
              el("span", { text: sys.name })),
            el("code", { text: sys.key })),
          badges.length ? el("div", { class: "badges" }, badges) : null,
          el("div", { class: "muted small", text: sys.short })));
      }
      if (grid.childElementCount) {
        box.append(el("div", { class: "sys-group" },
          el("div", { class: "sys-group-title", text: grp.title }),
          grid));
      }
    }
  }

  function renderSidebar() {
    const box = $("screen-list");
    const health = $("menu-health");
    box.replaceChildren();
    health.replaceChildren();

    const screens = (draft && draft.screens) || [];
    const hasScreens = screens.length > 0;
    $("menu-populated").hidden = !hasScreens;
    $("menu-empty").hidden = hasScreens;
    $("menu-on-wrap").hidden = !hasScreens;
    const starterBtn = $("menu-starter");
    if (starterBtn) starterBtn.hidden = !hasScreens;

    if (hasScreens) {
      const g = analyzeGraph(draft);
      if (g.broken.length) {
        health.append(el("div", { class: "banner bad small", text: "Битых ссылок на разделы: " + g.broken.length }));
      } else if (g.orphans.length) {
        health.append(el("div", { class: "banner warn small", text: "Недостижимых разделов (нет кнопок входа): " + g.orphans.length }));
      } else {
        health.append(el("div", { class: "pill good", text: "✓ Все разделы связаны корректно" }));
      }

      if (selectedKind === "custom" && !screens.some((s) => s.id === selectedId)) {
        selectedId = draft.main || screens[0].id;
      }

      for (const s of screens) {
        const badges = [];
        if (s.id === draft.main) badges.push(el("span", { class: "badge accent", text: "Главное" }));
        if (s.id === draft.expired) badges.push(el("span", { class: "badge warn", text: "Истёкшая" }));
        if (s.id === draft.welcome) badges.push(el("span", { class: "badge good", text: "Первый экран" }));
        if (attachment(s) || (s.media_many && s.media_many.kind && s.media_many.source)) badges.push(el("span", { class: "badge good", text: "Медиа" }));
        if ((s.text_many && s.text_many.trim()) || (s.media_many && s.media_many.kind && s.media_many.source)) badges.push(el("span", { class: "badge accent", text: "1 / 2+" }));
        if (g.orphans.includes(s.id)) badges.push(el("span", { class: "badge bad", text: "Нет входа" }));

        const btnCount = (s.rows || []).reduce((acc, r) => acc + r.length, 0);
        const outTargets = [...new Set(g.outgoing.get(s.id) || [])];
        const isActive = selectedKind === "custom" && s.id === selectedId;

        box.append(el("button", {
          type: "button",
          class: "screen-item" + (isActive ? " active" : ""),
          onclick: () => {
            selectedKind = "custom";
            selectedId = s.id;
            editVariant = "one";
            previewHistory = [];
            renderSidebar();
            renderEditor();
          },
        },
          el("div", { class: "screen-item-top" },
            el("span", { text: s.name || s.id }),
            el("code", { text: s.id })),
          badges.length ? el("div", { class: "badges" }, badges) : null,
          el("div", { class: "muted small", text: "Кнопок: " + btnCount + (outTargets.length ? " · ведёт в: " + outTargets.join(", ") : "") })));
      }
    }
    renderSystemList();
  }

  function applyLineDrop(tpl, vars) {
    return String(tpl || "")
      .replace(/\r\n/g, "\n")
      .split("\n")
      .filter((line) => {
        for (const m of line.matchAll(/\{([a-z0-9_]+)\}/g)) {
          if (m[1] === "mark") continue;
          if (Object.prototype.hasOwnProperty.call(vars, m[1]) && !String(vars[m[1]] || "").trim()) {
            return false;
          }
        }
        return true;
      })
      .join("\n")
      .replace(/\n{3,}/g, "\n\n")
      .trim();
  }

  function fillPlainVars(tpl, vars) {
    return applyLineDrop(tpl, vars).replace(/\{([a-z0-9_]+)\}/g, (m, k) => (
      Object.prototype.hasOwnProperty.call(vars, k) && vars[k] != null ? vars[k] : m
    ));
  }

  function sysButton(key, label, extra = {}, fallbackKey = "") {
    const lookOn = !!(settingsDraft && settingsDraft.look && settingsDraft.look.on);
    const icons = (lookOn && settingsDraft.look.icons) || {};
    const ic = icons[key] || {};
    const fb = fallbackKey ? (icons[fallbackKey] || {}) : {};
    return { label, icon: ic.id || fb.id || "", style: ic.style || fb.style || "", ...extra };
  }

  function buildSystemPreview(sys) {
    const texts = (settingsDraft && settingsDraft.texts) || {};
    const mediaMap = (settingsDraft && settingsDraft.screen_media) || {};
    const isSubMany = sys.key === "sub" && editVariant === "many";
    const mainMeta = textMeta(isSubMany ? "sub.screen_many" : sys.tpl) || textMeta(sys.tpl);
    const baseSubMeta = sys.key === "sub" ? textMeta("sub.screen") : mainMeta;
    const itemMeta = sys.itemTpl ? textMeta(sys.itemTpl) : null;
    const rawTpl = isSubMany
      ? ((texts["sub.screen_many"] || "").trim() || (texts["sub.screen"] || "").trim() || (baseSubMeta && baseSubMeta.base) || "")
      : ((texts[sys.tpl] || "").trim() || (mainMeta && mainMeta.base) || (sys.key === "diagnose" ? DIAG_DEFAULT_TPL : ""));
    const rawItem = itemMeta ? ((texts[sys.itemTpl] || "").trim() || itemMeta.base || "") : "";
    const brand = (view && view.brand) || "Мой VPN";
    const tariffs = (view && view.tariffs && view.tariffs.length) ? view.tariffs : ["Стандарт", "Про"];

    let extraVars = {
      brand,
      name: "Основная",
      state: "✅ Всё работает",
      term: "до 12 янв 2027 · осталось 30 дней",
      until: "12 янв 2027",
      days: "30 дней",
      traffic: "12,4 ГБ, безлимит",
      used: "12,4 ГБ",
      limit: "безлимит",
      left: "безлимит",
      pools: "Белые списки 🚀: 1,2 ГБ из 5 ГБ",
      pool_name: "Белые списки 🚀",
      pool_traffic: "1,2 ГБ из 5 ГБ",
      pool_used: "1,2 ГБ",
      pool_limit: "5 ГБ",
      pool_left: "3,8 ГБ",
      reset: "1 фев",
      devices: "2 из 5",
      subs_count: isSubMany ? "3" : "1",
      link: "https://sub.example/demo-token",
    };
    let rows = [];
    const backRow = [sysButton("back", texts.back || "Назад", { do: "menu" })];

    if (sys.key === "sub") {
      rows = [];
      if (isSubMany && settingsDraft && settingsDraft.subs_in_sub) {
        rows.push([sysButton("subitem", "Основная ✓"), sysButton("subitem", "Запасная")]);
      }
      rows.push(
        [sysButton("traffic", texts.buyTraffic || "Докупить трафик", { do: "traffic" })],
        ...(settingsDraft && settingsDraft.hide_buy_device_sub ? [] : [[sysButton("buy_device", texts.buyDevice || "📱 Докупить устройство", { do: "buy_device" })]]),
        [sysButton("newlink", "Новая ссылка", { do: "newlink" })],
        [sysButton("remove", texts.removeSub || "Убрать из бота", { do: "remove" })],
        backRow,
      );
    } else if (sys.key === "subs") {
      const sampleSubs = [
        { n: "1", name: "Основная", state: texts.stateActive || "✅ Всё работает", term: "до 12 янв 2027 · осталось 30 дней", until: "12 янв 2027", days: "30 дней", traffic: "12,4 ГБ, безлимит", mark: " ✓" },
        { n: "2", name: "Запасная", state: texts.stateExpired || "⛔️ Подписка закончилась", term: "до 1 дек 2026 · осталось 0 дней", until: "1 дек 2026", days: "0 дней", traffic: "4,1 ГБ, безлимит", mark: "" },
      ];
      const sep = rawItem.includes("\n") ? "\n\n" : "\n";
      extraVars = {
        ...extraVars,
        title: texts.switchTitle || "Какую подписку показать?",
        count: "2",
        current: "Основная",
        first_name: "Анна",
        list: sampleSubs.map((s) => fillPlainVars(rawItem, s)).join(sep),
      };
      rows = [
        [sysButton("subitem", "Основная ✓")],
        [sysButton("subitem", "Запасная")],
        backRow,
      ];
    } else if (sys.key === "connect") {
      rows = [
        [sysButton("copy", "Скопировать ссылку", { do: "copy" })],
        [sysButton("qr", "QR-код", { do: "qr" })],
        [sysButton("app", texts.openPage || "Страница подписки", { do: "app" })],
        backRow,
      ];
    } else if (sys.key === "devices") {
      const sampleDevs = [
        { n: "1", name: "iPhone 16 Pro", info: "iOS 18 · Happ · 8,2 ГБ · 5 мин назад", model: "iPhone 16 Pro", os: "iOS 18", app: "Happ", traffic: "8,2 ГБ", seen: "5 мин назад" },
        { n: "2", name: "MacBook Air", info: "macOS 15 · Kabosu · 4,2 ГБ · 1 ч назад", model: "MacBook Air", os: "macOS 15", app: "Kabosu", traffic: "4,2 ГБ", seen: "1 ч назад" },
      ];
      const sep = rawItem.includes("\n") ? "\n\n" : "\n";
      extraVars = {
        ...extraVars,
        title: texts.devicesTitle || "Устройства",
        wait: "",
        note: texts.devicesNote || "Отвяжи устройство, которым не пользуешься, — место освободится.",
        list: sampleDevs.map((d) => fillPlainVars(rawItem, d)).join(sep),
      };
      rows = [
        [sysButton("device", "❌ iPhone 16 Pro")],
        [sysButton("device", "❌ MacBook Air")],
        ...(settingsDraft && settingsDraft.hide_buy_device_devs ? [] : [[sysButton("buy_device", texts.buyDevice || "📱 Докупить устройство", { do: "buy_device" })]]),
        backRow,
      ];
    } else if (sys.key === "diagnose") {
      const sc = DIAG_SCENARIOS.find((x) => x.key === diagScenario) || DIAG_SCENARIOS[0];
      extraVars = {
        ...extraVars,
        first_name: "Анна",
        name: sc.key === "no_sub" ? "" : "Основная",
        status_icon: sc.status_icon,
        verdict: sc.verdict,
        details: sc.details,
        checklist: sc.checklist,
        down_nodes: sc.down_nodes,
      };
      const actionMap = {
        renew: () => sysButton("renew", "💳 Продлить подписку", { do: "renew" }),
        buy: () => sysButton("buy", texts.buy || "Купить подписку", { do: "buy" }),
        traffic: () => sysButton("traffic", texts.buyTraffic || "📦 Докупить пакет трафика", { do: "traffic" }),
        devices: () => sysButton("devices", "📱 Мои устройства", { do: "devices" }),
        buy_device: () => sysButton("buy_device", texts.buyDevice || "➕ Докупить устройство", { do: "buy_device" }),
        connect: () => sysButton("connect", "🔌 Подключить устройство", { do: "connect" }),
        support: () => sysButton("support", texts.support || "💬 Поддержка", { do: "support" }),
      };
      rows = sc.actions.map((act) => [actionMap[act]()]);
      rows.push(backRow);
    } else if (sys.key === "shop") {
      const sampleTariffs = [
        { tariff: tariffs[0] || "Стандарт", terms: "30 дн. – 365 дн.", limits: "безлимит · устройств: 3", traffic: "без лимита", devices: "3", speed: "", price: "от 199 ₽", description: "Быстрый доступ для телефона и ПК" },
        { tariff: tariffs[1] || "Про", terms: "30 дн. – 365 дн.", limits: "безлимит · устройств: 5", traffic: "без лимита", devices: "5", speed: "", price: "от 349 ₽", description: "Для всей семьи и телевизора" },
      ];
      const sep = rawItem.includes("\n") ? "\n\n" : "\n";
      extraVars = {
        ...extraVars,
        title: (texts.buyTitle || "Выберите тариф"),
        tariffs: sampleTariffs.map((t) => fillPlainVars(rawItem, t)).join(sep),
      };
      rows = [
        [sysButton("tariff", sampleTariffs[0].tariff + " · от 199 ₽", { do: "tariff" })],
        [sysButton("tariff", sampleTariffs[1].tariff + " · от 349 ₽", { do: "tariff" })],
        [sysButton("support", texts.support || "Поддержка", { do: "support" })],
        backRow,
      ];
    } else if (sys.key === "tariff") {
      extraVars = {
        ...extraVars,
        tariff: tariffs[0] || "✨ Shine VPN",
        about: "30 дн. · безлимит · устройств: 2",
        term: "30 дн.",
        limits: "безлимит · устройств: 2",
        traffic: "без лимита",
        devices: "2",
        speed: "",
        price: "179 ₽",
        description: "Быстрый доступ для телефона и ПК",
        question: texts.pickTerm || "На какой срок?",
      };
      rows = [
        [sysButton("term:30", "1 месяц · 179 ₽", {}, "term")],
        [sysButton("term:90", "3 месяца · 449 ₽", {}, "term")],
        [sysButton("term:180", "6 месяцев · 799 ₽", {}, "term")],
        [sysButton("term:365", "12 месяцев · 1 399 ₽", {}, "term")],
        backRow,
      ];
    } else if (sys.key === "traffic") {
      const samplePkgs = [
        { package: "+50 ГБ", about: "50 ГБ на основной трафик", size: "50 ГБ", pool: "основной трафик", price: "99 ₽" },
        { package: "+200 ГБ", about: "200 ГБ на основной трафик", size: "200 ГБ", pool: "основной трафик", price: "249 ₽" },
      ];
      const sep = rawItem.includes("\n") ? "\n\n" : "\n";
      extraVars = {
        ...extraVars,
        title: "Трафик для подписки «Основная»",
        packages: samplePkgs.map((p) => fillPlainVars(rawItem, p)).join(sep),
      };
      rows = [
        [sysButton("package", "+50 ГБ · 99 ₽")],
        [sysButton("package", "+200 ГБ · 249 ₽")],
        backRow,
      ];
    } else if (sys.key === "device") {
      extraVars = {
        ...extraVars,
        title: (texts.deviceTitle || "Ещё одно устройство для подписки «%s»").replace("%s", "Основная"),
        now: (texts.deviceNow || "Сейчас устройств: %d, станет %d.").replace("%d", "3").replace("%d", "4"),
        limit: "3",
        next: "4",
        term: texts.deviceKeep || "Устройство останется и при продлении: продление будет дороже на его цену.",
        left: (texts.deviceLeft || "Можно докупить ещё: %d.").replace("%d", "2"),
        left_num: "2",
        short_warn: (texts.deviceShortWarn || "⚠️ До конца подписки осталось %s — доп. устройство действует только до её окончания. Выгоднее сначала продлить подписку, а потом докупить слот.").replace("%s", "4 дня"),
        price: "89 ₽",
        question: texts.payHow || "Как оплатить?",
      };
      const cardLbl = (texts.payCard || "💳 Картой или СБП — %s").replace("%s", "99 ₽");
      const starsLbl = (texts.payStars || "⭐ Telegram Stars — %s").replace("%s", "60 ★");
      rows = [
        [sysButton("pay_card", cardLbl, {}, "pay")],
        [sysButton("pay_stars", starsLbl, {}, "pay")],
        backRow,
      ];
    } else if (sys.key === "referral") {
      const ref = (settingsDraft && settingsDraft.referral) || {};
      const botUser = String(ref.bot_username || (view && view.bot_username) || "").trim().replace(/^@+/, "") || "yourvpn_bot";
      const isBal = ref.reward_mode === "balance";
      const rewardStr = isBal
        ? (ref.balance_kind === "percent" ? ((ref.balance_percent ?? 0) + "%") : ((ref.balance_rub ?? 50) + " ₽"))
        : ("+" + (ref.reward_days ?? 7) + " дней");
      const friendStr = isBal
        ? (ref.friend_balance_rub > 0 ? ("+" + ref.friend_balance_rub + " ₽") : "")
        : (ref.friend_bonus_days > 0 ? ("+" + ref.friend_bonus_days + " дней") : "");
      const goalOn = !!ref.goal_enabled && (ref.goal_target || 0) > 0;
      const goalTarget = Math.max(1, Number(ref.goal_target ?? 3));
      const goalCur = Math.min(goalTarget - 1, Math.max(1, Math.floor(goalTarget * 0.66)));
      const goalLeft = Math.max(0, goalTarget - goalCur);
      const goalSlots = goalTarget > 10 ? 10 : goalTarget;
      const goalFill = goalTarget > 10 ? Math.round((goalCur / goalTarget) * 10) : goalCur;
      const goalBar = goalOn ? ("▰".repeat(goalFill) + "▱".repeat(Math.max(0, goalSlots - goalFill))) : "";
      const goalReward = goalOn
        ? (isBal ? ("+" + (ref.goal_reward_rub ?? 200) + " ₽") : ("+" + (ref.goal_reward_days ?? 30) + " дней"))
        : "";
      const goalBlock = goalOn
        ? `🎯 Бонусная цель: ${goalBar} ${goalCur}/${goalTarget} — ещё ${goalLeft} до ${goalReward}`
        : "";
      extraVars = {
        ...extraVars,
        ref_link: "https://t.me/" + botUser + "?start=ref_a7k9m2p4",
        ref_code: "a7k9m2p4",
        ref_invited: "5",
        ref_paid: String(goalCur),
        ref_earned: isBal ? "150 ₽" : "21 день",
        ref_earned_days: "21 день",
        ref_earned_rub: "150 ₽",
        ref_reward: rewardStr,
        friend_bonus: friendStr,
        ref_goal_bar: goalBar,
        ref_goal_progress: goalOn ? `${goalCur}/${goalTarget}` : "",
        ref_goal_target: goalOn ? String(goalTarget) : "",
        ref_goal_left: goalOn ? String(goalLeft) : "",
        ref_goal_reward: goalReward,
        ref_goal_block: goalBlock,
      };
      rows = [
        [sysButton("ref_share", "📤 Поделиться с другом")],
        [sysButton("copy", "📋 Скопировать ссылку")],
        backRow,
      ];
    }

    const rendered = applyLineDrop(rawTpl, extraVars);
    const med = (isSubMany && mediaMap.sub_many && mediaMap.sub_many.kind && mediaMap.sub_many.source)
      ? mediaMap.sub_many
      : mediaMap[sys.key];
    return {
      text: rendered,
      extraVars,
      rows,
      media: med && med.kind && med.source ? med : null,
    };
  }

  function popPreviewHistory() {
    const prev = previewHistory.pop();
    if (!prev) return;
    if (prev.kind === "system" && SYS_SCREENS.some((x) => x.key === prev.id)) {
      selectedKind = "system";
      selectedId = prev.id;
      renderSidebar();
      renderEditor();
    } else if (prev.kind === "custom" && (draft.screens || []).some((x) => x.id === prev.id)) {
      selectedKind = "custom";
      selectedId = prev.id;
      renderSidebar();
      renderEditor();
    }
  }

  function syncPreview() {
    if (!draft) return;

    if (selectedKind === "system") {
      const sys = SYS_SCREENS.find((x) => x.key === selectedId) || SYS_SCREENS[0];
      const pv = buildSystemPreview(sys);
      let sysSimControls = null;
      let sysSubtitle = "Системный экран · " + sys.name;
      if (sys.key === "sub") {
        const subModeSel = el("select", { title: "Симулятор количества подписок" },
          el("option", { value: "one", text: "1 подписка" }),
          el("option", { value: "many", text: "2+ подписок" }));
        subModeSel.value = editVariant;
        subModeSel.onchange = () => { editVariant = subModeSel.value; renderEditor(); };
        sysSimControls = [subModeSel];
        sysSubtitle += editVariant === "many" ? " (2+ подписок)" : " (1 подписка)";
      } else if (sys.key === "diagnose") {
        const sc = DIAG_SCENARIOS.find((x) => x.key === diagScenario) || DIAG_SCENARIOS[0];
        const diagSel = el("select", { title: "Сценарий диагностики" });
        for (const item of DIAG_SCENARIOS) diagSel.append(el("option", { value: item.key, text: item.status_icon + " " + item.label }));
        diagSel.value = sc.key;
        diagSel.onchange = () => { diagScenario = diagSel.value; renderEditor(); };
        sysSimControls = [diagSel];
        sysSubtitle += " · " + sc.label;
      }
      setLivePreview({
        subtitle: sysSubtitle,
        tip: sys.key === "diagnose"
          ? "Переключайте сценарии диагностики, чтобы проверить вердикт и кнопки ремонта."
          : "Кнопки на этом экране создаёт панель Mikan. Текст и медиа обновляются в реальном времени.",
        text: pv.text,
        rows: pv.rows,
        media: pv.media,
        sim: { status: "", subs: editVariant, tariff: "", sample: true },
        simControls: sysSimControls,
        extraVars: pv.extraVars,
        onBack: previewHistory.length ? popPreviewHistory : null,
        onSystemAction: (action, dryRun) => {
          if (action === "menu") {
            if (dryRun) return previewHistory.length > 0 || (draft.screens || []).length > 0;
            if (previewHistory.length) {
              popPreviewHistory();
            } else if ((draft.screens || []).length) {
              selectedKind = "custom";
              selectedId = draft.main || draft.screens[0].id;
              renderSidebar();
              renderEditor();
            }
            return true;
          }
          if (action === "tariff") {
            if (dryRun) return true;
            previewHistory.push({ kind: "system", id: sys.key });
            selectedKind = "system";
            selectedId = "tariff";
            renderSidebar();
            renderEditor();
            return true;
          }
          let targetSys = ACTION_TO_SYS[action];
          if (targetSys === "subs" && settingsDraft && settingsDraft.subs_in_sub) targetSys = "sub";
          if (targetSys && targetSys !== sys.key) {
            if (dryRun) return true;
            previewHistory.push({ kind: "system", id: sys.key });
            selectedKind = "system";
            selectedId = targetSys;
            if (targetSys === "sub") editVariant = sim.subs === "many" ? "many" : "one";
            renderSidebar();
            renderEditor();
            return true;
          }
          return false;
        },
      });
      return;
    }

    const screens = draft.screens || [];
    let sc = screens.find((s) => s.id === selectedId) || screens.find((s) => s.id === draft.main) || screens[0];
    const fallbackStarter = !sc && view && view.starter_menu && view.starter_menu.screens ? view.starter_menu.screens[0] : null;
    if (!sc && !fallbackStarter) {
      setLivePreview({ subtitle: "С примером данных", text: "", rows: [], sim });
      return;
    }
    const shown = sc || fallbackStarter;
    const isRoot = shown.id === draft.main || shown.id === draft.expired || shown.id === draft.welcome;

    const statusSel = el("select", { title: "Симулятор статуса подписчика" });
    for (const [v, t] of [["", "Все статусы"], ["none", "Без подписки"], ["active", "Активная"], ["expired", "Истёкшая"]]) {
      statusSel.append(el("option", { value: v, text: t }));
    }
    statusSel.value = sim.status;
    statusSel.onchange = () => { sim.status = statusSel.value; syncPreview(); };

    const subsSel = el("select", { title: "Симулятор количества подписок" });
    for (const [v, t] of [["", "Все подписки"], ["one", "1 подписка"], ["many", "2+ подписок"]]) {
      subsSel.append(el("option", { value: v, text: t }));
    }
    subsSel.value = sim.subs || "";
    subsSel.onchange = () => {
      sim.subs = subsSel.value;
      if (sim.subs === "one" || sim.subs === "many") editVariant = sim.subs;
      renderEditor();
    };

    const tariffSel = el("select", { title: "Симулятор тарифа" }, el("option", { value: "", text: "Любой тариф" }));
    for (const t of (view && view.tariffs) || []) tariffSel.append(el("option", { value: t, text: t }));
    tariffSel.value = sim.tariff;
    tariffSel.onchange = () => { sim.tariff = tariffSel.value; syncPreview(); };

    const sampleCb = el("input", { type: "checkbox" });
    sampleCb.checked = sim.sample;
    sampleCb.onchange = () => { sim.sample = sampleCb.checked; syncPreview(); };

    const extraRows = [];
    if (shown.back && !isRoot) {
      extraRows.push([{ label: "⬅️ Назад", do: "preview_back" }]);
    }

    const previewMany = sim.subs === "many" || (sim.subs === "" && editVariant === "many");
    const shownText = (previewMany && shown.text_many && shown.text_many.trim()) ? shown.text_many : shown.text;
    const shownMedia = (previewMany && shown.media_many && shown.media_many.kind && shown.media_many.source) ? shown.media_many : attachment(shown);
    const modeTag = previewMany ? " · 2+ подписок" : (sim.subs === "one" ? " · 1 подписка" : "");

    setLivePreview({
      subtitle: (sc ? (shown.name || shown.id) : "Стандартное меню Mikan") + modeTag + " · с примером данных",
      tip: sc ? "Нажимайте на кнопки в превью — откроются разделы и системные экраны." : "Нажмите «Загрузить стандартное меню Mikan», чтобы отредактировать этот шаблон.",
      text: shownText,
      rows: shown.rows,
      media: shownMedia,
      sim: { ...sim, subs: previewMany ? "many" : sim.subs },
      simControls: [statusSel, subsSel, tariffSel, el("label", { class: "switch small" }, sampleCb, el("span", { text: "Пример" }))],
      extraRows,
      onBack: previewHistory.length ? popPreviewHistory : null,
      onNavigate: sc ? (targetId) => {
        if (screens.some((x) => x.id === targetId)) {
          previewHistory.push({ kind: "custom", id: sc.id });
          selectedKind = "custom";
          selectedId = targetId;
          renderSidebar();
          renderEditor();
        }
      } : null,
      onSystemAction: sc ? (action, dryRun) => {
        if (action === "preview_back") {
          const canBack = previewHistory.length > 0 || screens.some((x) => x.id === draft.main && x.id !== sc.id);
          if (dryRun) return canBack;
          if (previewHistory.length) {
            popPreviewHistory();
          } else if (draft.main && screens.some((x) => x.id === draft.main)) {
            selectedKind = "custom";
            selectedId = draft.main;
            renderSidebar();
            renderEditor();
          }
          return true;
        }
        let targetSys = ACTION_TO_SYS[action];
        if (targetSys === "subs" && settingsDraft && settingsDraft.subs_in_sub) targetSys = "sub";
        if (!targetSys) return false;
        if (dryRun) return true;
        previewHistory.push({ kind: "custom", id: sc.id });
        selectedKind = "system";
        selectedId = targetSys;
        if (targetSys === "sub") editVariant = (sim.subs === "many" || editVariant === "many") ? "many" : "one";
        renderSidebar();
        renderEditor();
        return true;
      } : null,
    });
  }

  function renderSystemEditor(wrap) {
    const sys = SYS_SCREENS.find((x) => x.key === selectedId);
    if (!sys || !settingsDraft) {
      wrap.hidden = true;
      syncPreview();
      return;
    }
    wrap.hidden = false;
    settingsDraft.texts = settingsDraft.texts || {};
    settingsDraft.screen_media = settingsDraft.screen_media || {};

    const isSub = sys.key === "sub";
    const isMany = isSub && editVariant === "many";
    const activeTplKey = isMany ? "sub.screen_many" : sys.tpl;
    const activeMediaKey = isMany ? "sub_many" : sys.key;

    const mainMeta = textMeta(activeTplKey) || textMeta(sys.tpl) || { vars: "", hint: "", base: "" };
    const itemMeta = sys.itemTpl ? (textMeta(sys.itemTpl) || { vars: "", hint: "", base: "" }) : null;

    const mediaHolder = {};
    if (settingsDraft.screen_media[activeMediaKey]) {
      mediaHolder.media = clone(settingsDraft.screen_media[activeMediaKey]);
    }

    const ta = el("textarea", {
      rows: "7",
      spellcheck: "false",
      placeholder: isMany
        ? "Пусто — используется текст из вкладки «1 подписка»"
        : (mainMeta.base || "Пусто — стандартный экран Mikan"),
    });
    ta.value = settingsDraft.texts[activeTplKey] || "";
    const counter = el("small", { class: "muted" });

    const resetBtn = el("button", { type: "button", class: "btn small", text: "Сбросить экран" });
    const updateResetState = () => {
      const hasCustom = Boolean(
        (settingsDraft.texts[sys.tpl] || "").trim() ||
        (sys.itemTpl && (settingsDraft.texts[sys.itemTpl] || "").trim()) ||
        settingsDraft.screen_media[sys.key] ||
        (isSub && ((settingsDraft.texts["sub.screen_many"] || "").trim() || settingsDraft.screen_media.sub_many)),
      );
      resetBtn.disabled = !hasCustom;
    };

    const drawMeta = () => {
      const hasMed = Boolean(mediaHolder.media && mediaHolder.media.kind);
      const max = hasMed ? 1000 : 3000;
      const len = (ta.value || "").length;
      counter.textContent = len + " / " + max;
      counter.style.color = len > max ? "var(--bad)" : "";
      updateResetState();
      renderSystemList();
      syncPreview();
    };

    const setMainText = (val) => {
      ta.value = val;
      if (val.trim()) settingsDraft.texts[activeTplKey] = val;
      else delete settingsDraft.texts[activeTplKey];
      drawMeta();
      onChange();
    };
    ta.oninput = () => setMainText(ta.value);

    const baseBtn = mainMeta.base ? el("button", {
      type: "button", class: "btn small", text: "Взять шаблон Mikan",
      onclick: () => setMainText(mainMeta.base),
    }) : null;

    resetBtn.onclick = () => {
      delete settingsDraft.texts[sys.tpl];
      if (sys.itemTpl) delete settingsDraft.texts[sys.itemTpl];
      delete settingsDraft.screen_media[sys.key];
      if (isSub) {
        delete settingsDraft.texts["sub.screen_many"];
        delete settingsDraft.screen_media.sub_many;
      }
      renderEditor();
      onChange();
    };

    const syncMedia = () => {
      if (mediaHolder.media && mediaHolder.media.kind) {
        settingsDraft.screen_media[activeMediaKey] = { kind: mediaHolder.media.kind, source: (mediaHolder.media.source || "").trim() };
      } else {
        delete settingsDraft.screen_media[activeMediaKey];
      }
      drawMeta();
      onChange();
    };

    let itemBlock = null;
    if (sys.itemTpl && itemMeta) {
      const itemTa = el("textarea", {
        rows: "3",
        spellcheck: "false",
        placeholder: itemMeta.base || "Пусто — стандартный вид пункта Mikan",
      });
      itemTa.value = settingsDraft.texts[sys.itemTpl] || "";
      const setItemText = (val) => {
        itemTa.value = val;
        if (val.trim()) settingsDraft.texts[sys.itemTpl] = val;
        else delete settingsDraft.texts[sys.itemTpl];
        drawMeta();
        onChange();
      };
      itemTa.oninput = () => setItemText(itemTa.value);

      itemBlock = el("div", { class: "subcard stack" },
        el("div", { class: "row between wrap" },
          el("label", { text: sys.itemTitle || "Вид одного пункта списка" }),
          el("div", { class: "row" },
            itemMeta.base ? el("button", { type: "button", class: "btn tiny", text: "Шаблон Mikan", onclick: () => setItemText(itemMeta.base) }) : null,
            el("button", { type: "button", class: "btn tiny", text: "Сбросить", onclick: () => setItemText("") }))),
        markdownToolbar(itemTa, parseVarKeys(itemMeta.vars), () => setItemText(itemTa.value)),
        itemTa,
        itemMeta.hint ? el("small", { class: "muted", text: itemMeta.hint }) : null);
    }

    let mergeBlock = null;
    let variantBar = null;
    if (isSub) {
      const mergeCb = el("input", { type: "checkbox" });
      mergeCb.checked = !!settingsDraft.subs_in_sub;
      mergeCb.onchange = () => {
        settingsDraft.subs_in_sub = mergeCb.checked;
        renderSystemList();
        syncPreview();
        onChange();
      };
      mergeBlock = el("div", { class: "subcard stack" },
        el("label", { class: "switch" }, mergeCb, el("span", { text: "Объединить с «Мои подписки» (переключение подписок прямо здесь)" })),
        el("small", { class: "muted", text: "Когда у человека 2+ подписок, кнопки переключения появятся прямо здесь, а лишний раздел «Мои подписки» скроется." }));

      const hasManyOverride = Boolean((settingsDraft.texts["sub.screen_many"] || "").trim() || (settingsDraft.screen_media.sub_many && settingsDraft.screen_media.sub_many.kind));
      variantBar = el("div", { class: "row between wrap" },
        el("div", { class: "subtabs" },
          el("button", {
            type: "button",
            class: "subtab" + (editVariant === "one" ? " active" : ""),
            text: "1 подписка",
            onclick: () => { editVariant = "one"; renderEditor(); },
          }),
          el("button", {
            type: "button",
            class: "subtab" + (editVariant === "many" ? " active" : ""),
            text: "2+ подписок" + (hasManyOverride ? " •" : ""),
            onclick: () => { editVariant = "many"; renderEditor(); },
          })),
        el("small", { class: "muted", text: isMany ? "Пустые поля берут текст и медиа из «1 подписка»." : "Основной вид экрана." }));
    }

    let shopSkipBlock = null;
    if (sys.key === "shop") {
      const skipCb = el("input", { type: "checkbox" });
      skipCb.checked = !!settingsDraft.skip_single_tariff;
      skipCb.onchange = () => {
        settingsDraft.skip_single_tariff = skipCb.checked;
        syncPreview();
        onChange();
      };
      shopSkipBlock = el("div", { class: "subcard stack" },
        el("label", { class: "switch" }, skipCb, el("span", { text: "Пропускать список тарифов, если в продаже 1 тариф" })),
        el("small", { class: "muted", text: "Кнопки «Купить подписку» и «Продлить» сразу откроют выбор срока без лишнего клика, а «Назад» вернёт в главное меню." }));
    }

    let termHighlightBlock = null;
    if (sys.key === "tariff") {
      settingsDraft.look = settingsDraft.look || { on: false, strip_emoji: true, emoji: {}, icons: {}, library: [] };
      settingsDraft.look.icons = settingsDraft.look.icons || {};
      const styles = (view && view.styles) || ["", "primary", "success", "danger"];
      const presetDays = [
        ["30", "30 дн. (1 мес.)"],
        ["90", "90 дн. (3 мес.)"],
        ["180", "180 дн. (6 мес.)"],
        ["365", "365 дн. (12 мес.)"],
      ];
      const termRows = el("div", { class: "icons-grid" });
      const known = new Set(presetDays.map(([d]) => d));
      const allDays = [...presetDays];
      for (const k of Object.keys(settingsDraft.look.icons)) {
        if (k.startsWith("term:")) {
          const d = k.slice(5);
          if (/^[0-9]{1,4}$/.test(d) && !known.has(d)) {
            known.add(d);
            allDays.push([d, d + " дн."]);
          }
        }
      }
      const addRow = (days, label) => {
        const iconKey = "term:" + days;
        const curIc = settingsDraft.look.icons[iconKey] || { id: "", style: "" };
        const swatch = el("span", { class: "swatch " + (curIc.style || "") });
        const styleSel = el("select", { title: "Цвет кнопки срока" });
        for (const s of styles) {
          styleSel.append(el("option", { value: s, text: STYLE_NAMES[s] || s }));
        }
        styleSel.value = curIc.style || "";
        const updateIcon = (idVal, styleVal) => {
          swatch.className = "swatch " + (styleVal || "");
          if (idVal || styleVal) {
            settingsDraft.look.icons[iconKey] = { id: idVal, style: styleVal };
            if (!settingsDraft.look.on) settingsDraft.look.on = true;
          } else {
            delete settingsDraft.look.icons[iconKey];
          }
          syncPreview();
          onChange();
        };
        const iconWrap = emojiInput(curIc.id || "", (val) => updateIcon(val, styleSel.value), "Иконка (пусто — как у «Срок тарифа»)");
        styleSel.onchange = () => updateIcon((settingsDraft.look.icons[iconKey]?.id) || "", styleSel.value);
        termRows.append(el("div", { class: "sys-btn-row" },
          el("div", { class: "row between wrap" }, el("b", { class: "small", text: label }), el("code", { class: "small muted", text: iconKey })),
          el("div", { class: "sys-btn-controls" }, iconWrap, el("div", { class: "row" }, swatch, styleSel))));
      };
      for (const [d, lbl] of allDays) addRow(d, lbl);

      const customDaysIn = el("input", { type: "number", min: "0", max: "9999", step: "1", placeholder: "Напр. 60", style: "width:110px" });
      const addCustomBtn = el("button", {
        type: "button",
        class: "btn tiny",
        text: "+ Добавить срок (дней)",
        onclick: () => {
          const val = String(Math.trunc(Number(customDaysIn.value)));
          if (!/^[0-9]{1,4}$/.test(val) || known.has(val)) return;
          known.add(val);
          addRow(val, val + " дн.");
          customDaysIn.value = "";
        },
      });
      termHighlightBlock = el("div", { class: "subcard stack" },
        el("b", { text: "Подсветка конкретного срока (цвет и иконка)" }),
        el("small", { class: "muted", text: "Выделите самый выгодный срок (например, 90 дней зелёным). Если иконка пустая, подставится общая иконка «Срок тарифа»." }),
        termRows,
        el("div", { class: "row wrap" }, customDaysIn, addCustomBtn));
    }

    let referralBlock = null;
    if (sys.key === "referral") {
      settingsDraft.referral = settingsDraft.referral || {
        enabled: false, bot_username: "", reward_mode: "days", reward_days: 7, term_days: {},
        friend_bonus_days: 0, balance_kind: "fixed", balance_rub: 50, balance_percent: 15,
        friend_balance_rub: 0, on_renew: false, min_amount_rub: 50, min_amount_stars: 0,
        tariffs: [], max_rewards: 0, revive_expired: true, share_text: "", inviter_notify_text: "", friend_notify_text: "",
      };
      const ref = settingsDraft.referral;
      const v3Info = (view && view.v3) || {};
      const sum = (view && view.referral_summary) || {};
      const isBal = ref.reward_mode === "balance";

      const enCb = el("input", { type: "checkbox" });
      enCb.checked = !!ref.enabled;
      enCb.onchange = () => { ref.enabled = enCb.checked; syncPreview(); onChange(); renderEditor(); };

      const botUserIn = el("input", { type: "text", maxlength: "33", spellcheck: "false", value: ref.bot_username || "", placeholder: "авто (через Telegram) или shinevpnrobot" });
      botUserIn.oninput = () => { ref.bot_username = botUserIn.value.trim().replace(/^@+/, ""); syncPreview(); onChange(); };

      const modeSel = el("select");
      modeSel.append(
        el("option", { value: "days", text: "Бонусные дни к подписке (users:grant)" }),
        el("option", { value: "balance", text: "Деньги на внутренний баланс Mikan (balance:credit)" }),
      );
      modeSel.value = isBal ? "balance" : "days";
      modeSel.onchange = () => { ref.reward_mode = modeSel.value; syncPreview(); onChange(); renderEditor(); };

      const scopeWarn = (!isBal && !v3Info.users_grant_ready)
        ? el("div", { class: "banner warn small", text: "Для начисления дней выдайте этому аддону в Mikan опциональное право users:grant (и users:read для всех)." })
        : (isBal && !v3Info.balance_credit_ready)
          ? el("div", { class: "banner warn small", text: "Для начисления на баланс выдайте этому аддону в Mikan опциональное право balance:credit." })
          : el("div", { class: "muted small", text: isBal ? "✅ Право balance:credit выдано." : "✅ Право users:grant выдано." });

      const statsLine = el("div", { class: "row wrap small" },
        el("span", { class: "badge", text: "Приглашающих: " + (sum.inviters || 0) }),
        el("span", { class: "badge", text: "Переходов: " + (sum.invited || 0) }),
        el("span", { class: "badge good", text: "Оплат: " + (sum.paid || 0) }),
        sum.earned_days ? el("span", { class: "badge accent", text: "Выдано дней: " + sum.earned_days }) : null,
        sum.earned_minor ? el("span", { class: "badge accent", text: "Начислено: " + Math.round(sum.earned_minor / 100) + " ₽" }) : null,
        sum.goal_awards ? el("span", { class: "badge good", text: "Целей выполнено: " + sum.goal_awards }) : null);

      let modeFields = null;
      if (!isBal) {
        const daysIn = el("input", { type: "number", min: "0", max: "365", step: "1", value: String(ref.reward_days ?? 7) });
        daysIn.oninput = () => { ref.reward_days = Math.max(0, Math.min(365, Math.trunc(Number(daysIn.value) || 0))); syncPreview(); onChange(); };

        const friendDaysIn = el("input", { type: "number", min: "0", max: "365", step: "1", value: String(ref.friend_bonus_days || 0) });
        friendDaysIn.oninput = () => { ref.friend_bonus_days = Math.max(0, Math.min(365, Math.trunc(Number(friendDaysIn.value) || 0))); syncPreview(); onChange(); };

        const reviveCb = el("input", { type: "checkbox" });
        reviveCb.checked = ref.revive_expired !== false;
        reviveCb.onchange = () => { ref.revive_expired = reviveCb.checked; onChange(); };

        ref.term_days = ref.term_days || {};
        const termGrid = el("div", { class: "grid-2 gap-top-sm" });
        for (const [dKey, dLbl] of [["30", "Друг оплатил 30 дн. (1 мес.)"], ["90", "Друг оплатил 90 дн. (3 мес.)"], ["180", "Друг оплатил 180 дн. (6 мес.)"], ["365", "Друг оплатил 365 дн. (12 мес.)"]]) {
          const ti = el("input", { type: "number", min: "0", max: "365", step: "1", placeholder: "как базовая (" + (ref.reward_days || 0) + ")", value: ref.term_days[dKey] ? String(ref.term_days[dKey]) : "" });
          ti.oninput = () => {
            const v = Math.max(0, Math.min(365, Math.trunc(Number(ti.value) || 0)));
            if (v > 0) ref.term_days[dKey] = v; else delete ref.term_days[dKey];
            onChange();
          };
          termGrid.append(el("div", { class: "field" }, el("label", { class: "small", text: dLbl }), ti));
        }

        modeFields = el("div", { class: "stack" },
          el("div", { class: "grid-2" },
            el("div", { class: "field" }, el("label", { text: "Бонус пригласившему (дней)" }), daysIn),
            el("div", { class: "field" }, el("label", { text: "Бонус другу за 1-ю оплату (дней, 0 — выкл)" }), friendDaysIn)),
          el("label", { class: "switch" }, reviveCb, el("span", { text: "Оживлять истёкшую подписку пригласившего (если нет активной)" })),
          el("details", {},
            el("summary", { class: "small muted" }, "Разная награда по сроку оплаты друга (опционально)"),
            termGrid));
      } else {
        const bKindSel = el("select");
        bKindSel.append(
          el("option", { value: "fixed", text: "Фиксированная сумма (₽)" }),
          el("option", { value: "percent", text: "Процент от оплаты друга (%)" }),
        );
        bKindSel.value = ref.balance_kind === "percent" ? "percent" : "fixed";
        bKindSel.onchange = () => {
          ref.balance_kind = bKindSel.value;
          if (ref.balance_kind === "percent" && !ref.balance_percent) {
            ref.balance_percent = 15;
          }
          syncPreview();
          onChange();
          renderEditor();
        };

        const rubIn = el("input", { type: "number", min: "0", max: "100000", step: "1", value: String(ref.balance_rub ?? 50) });
        rubIn.oninput = () => { ref.balance_rub = Math.max(0, Math.min(100000, Math.trunc(Number(rubIn.value) || 0))); syncPreview(); onChange(); };

        const pctIn = el("input", { type: "number", min: "0", max: "100", step: "1", value: String(ref.balance_percent ?? 0) });
        pctIn.oninput = () => { ref.balance_percent = Math.max(0, Math.min(100, Math.trunc(Number(pctIn.value) || 0))); syncPreview(); onChange(); };

        const fRubIn = el("input", { type: "number", min: "0", max: "100000", step: "1", value: String(ref.friend_balance_rub || 0) });
        fRubIn.oninput = () => { ref.friend_balance_rub = Math.max(0, Math.min(100000, Math.trunc(Number(fRubIn.value) || 0))); syncPreview(); onChange(); };

        modeFields = el("div", { class: "stack" },
          el("div", { class: "grid-2" },
            el("div", { class: "field" }, el("label", { text: "Расчёт бонуса" }), bKindSel),
            ref.balance_kind === "percent"
              ? el("div", { class: "field" }, el("label", { text: "Процент пригласившему (%)" }), pctIn)
              : el("div", { class: "field" }, el("label", { text: "Сумма пригласившему (₽)" }), rubIn)),
          el("div", { class: "grid-2" },
            ref.balance_kind === "percent"
              ? el("div", { class: "field" }, el("label", { text: "Фикс при оплате Stars (₽, опц.)" }), rubIn)
              : null,
            el("div", { class: "field" }, el("label", { text: "Бонус другу на баланс (₽, 0 — выкл)" }), fRubIn)));
      }

      const renewCb = el("input", { type: "checkbox" });
      renewCb.checked = !!ref.on_renew;
      renewCb.onchange = () => { ref.on_renew = renewCb.checked; onChange(); };

      const minRubIn = el("input", { type: "number", min: "0", max: "100000", step: "1", value: String(ref.min_amount_rub ?? 50) });
      minRubIn.oninput = () => { ref.min_amount_rub = Math.max(0, Math.min(100000, Math.trunc(Number(minRubIn.value) || 0))); onChange(); };

      const minStarsIn = el("input", { type: "number", min: "0", max: "100000", step: "1", value: String(ref.min_amount_stars || 0) });
      minStarsIn.oninput = () => { ref.min_amount_stars = Math.max(0, Math.min(100000, Math.trunc(Number(minStarsIn.value) || 0))); onChange(); };

      const maxRewIn = el("input", { type: "number", min: "0", max: "100000", step: "1", value: String(ref.max_rewards || 0) });
      maxRewIn.oninput = () => { ref.max_rewards = Math.max(0, Math.min(100000, Math.trunc(Number(maxRewIn.value) || 0))); onChange(); };

      const shareIn = el("input", { type: "text", maxlength: "500", value: ref.share_text || "", placeholder: "Попробуй наш VPN — быстрый и стабильный!" });
      shareIn.oninput = () => { ref.share_text = shareIn.value; onChange(); };

      const invNotifyIn = el("textarea", { rows: "2", maxlength: "2000", placeholder: "Пусто — стандартное «🎉 Твой друг оплатил подписку — добавлено {reward}!»" });
      invNotifyIn.value = ref.inviter_notify_text || "";
      invNotifyIn.oninput = () => { ref.inviter_notify_text = invNotifyIn.value; onChange(); };

      const frNotifyIn = el("textarea", { rows: "2", maxlength: "2000", placeholder: "Пусто — стандартное «🎁 Бонус по приглашению друга: {reward}!»" });
      frNotifyIn.value = ref.friend_notify_text || "";
      frNotifyIn.oninput = () => { ref.friend_notify_text = frNotifyIn.value; onChange(); };

      const goalCb = el("input", { type: "checkbox" });
      goalCb.checked = !!ref.goal_enabled;
      goalCb.onchange = () => {
        ref.goal_enabled = goalCb.checked;
        if (ref.goal_enabled && !ref.goal_target) {
          ref.goal_target = 3;
        }
        syncPreview();
        onChange();
        renderEditor();
      };

      const goalTargetIn = el("input", { type: "number", min: "1", max: "100", step: "1", value: String(ref.goal_target ?? 3) });
      goalTargetIn.oninput = () => { ref.goal_target = Math.max(1, Math.min(100, Math.trunc(Number(goalTargetIn.value) || 3))); syncPreview(); onChange(); };

      const goalRepCb = el("input", { type: "checkbox" });
      goalRepCb.checked = !!ref.goal_repeatable;
      goalRepCb.onchange = () => { ref.goal_repeatable = goalRepCb.checked; syncPreview(); onChange(); };

      const goalRewIn = el("input", {
        type: "number",
        min: "0",
        max: isBal ? "100000" : "365",
        step: "1",
        value: String(isBal ? (ref.goal_reward_rub ?? 200) : (ref.goal_reward_days ?? 30)),
      });
      goalRewIn.oninput = () => {
        if (isBal) ref.goal_reward_rub = Math.max(0, Math.min(100000, Math.trunc(Number(goalRewIn.value) || 0)));
        else ref.goal_reward_days = Math.max(0, Math.min(365, Math.trunc(Number(goalRewIn.value) || 0)));
        syncPreview();
        onChange();
      };

      const goalNotifyIn = el("textarea", { rows: "2", maxlength: "2000", placeholder: "Пусто — стандартное «🏆 Бонусная цель достигнута ({ref_goal_target} друзей)! Начислено {reward}!»" });
      goalNotifyIn.value = ref.goal_notify_text || "";
      goalNotifyIn.oninput = () => { ref.goal_notify_text = goalNotifyIn.value; onChange(); };

      const shareWarn = (view && view.share_url_denied)
        ? el("div", { class: "banner info small", text: "Прокси Mikan сейчас блокирует t.me/share/url — кнопка «Поделиться» автоматически переведена на пересылаемую карточку с разрешённой ссылкой на бота." })
        : null;

      const goalBox = el("div", { class: "subcard stack" },
        el("div", { class: "row between wrap" },
          el("b", { class: "small", text: "🎯 Бонусная цель и прогресс-бар (за N друзей)" }),
          el("label", { class: "switch" }, goalCb, el("span", { text: "Включить цель" }))),
        el("small", { class: "muted", text: "Показывает шкалу ▰▰▱ на реферальном экране ({ref_goal_block}) и автоматически начисляет доп. бонус при достижении цели." }),
        ref.goal_enabled ? el("div", { class: "stack gap-top-sm" },
          el("div", { class: "grid-2" },
            el("div", { class: "field" }, el("label", { class: "small", text: "Сколько друзей должны оплатить (1–100)" }), goalTargetIn),
            el("div", { class: "field" }, el("label", { class: "small", text: isBal ? "Доп. бонус на баланс (₽)" : "Доп. бонус в днях" }), goalRewIn)),
          el("label", { class: "switch" }, goalRepCb, el("span", { text: "Повторять каждые N друзей (иначе — один раз)" })),
          el("div", { class: "field" }, el("label", { class: "small", text: "Уведомление за цель (опционально)" }), goalNotifyIn)) : null);

      referralBlock = el("div", { class: "subcard stack" },
        el("div", { class: "row between wrap" },
          el("b", { text: "Настройки реферальной программы" }),
          el("label", { class: "switch" }, enCb, el("span", { text: "Включена" }))),
        statsLine,
        scopeWarn,
        shareWarn,
        el("div", { class: "grid-2" },
          el("div", { class: "field" }, el("label", { text: "Тип награды" }), modeSel),
          el("div", { class: "field" }, el("label", { text: "@username бота для ссылки" }), botUserIn)),
        modeFields,
        goalBox,
        el("label", { class: "switch" }, renewCb, el("span", { text: "Начислять также за продления друга (иначе — только 1-я покупка)" })),
        el("div", { class: "grid-3" },
          el("div", { class: "field" }, el("label", { class: "small", text: "Мин. оплата (₽)" }), minRubIn),
          el("div", { class: "field" }, el("label", { class: "small", text: "Мин. оплата (Stars)" }), minStarsIn),
          el("div", { class: "field" }, el("label", { class: "small", text: "Лимит наград на чел. (0 — ∞)" }), maxRewIn)),
        el("div", { class: "field" },
          el("label", { class: "small", text: "Только за тарифы (пусто — любые платные)" }),
          tariffChips(ref.tariffs || [], (view && view.tariffs) || [], (sel) => { ref.tariffs = sel; onChange(); })),
        el("details", {},
          el("summary", { class: "small muted" }, "Тексты кнопки «Поделиться» и уведомлений о бонусе"),
          el("div", { class: "stack gap-top-sm" },
            el("div", { class: "field" }, el("label", { class: "small", text: "Текст для кнопки «Поделиться с другом» ({brand} {ref_reward} {friend_bonus})" }), shareIn),
            el("div", { class: "field" }, el("label", { class: "small", text: "Уведомление пригласившему ({reward} {days} {amount} {brand} {first_name})" }), invNotifyIn),
            el("div", { class: "field" }, el("label", { class: "small", text: "Уведомление другу ({reward} {days} {amount} {brand} {first_name})" }), frNotifyIn))));
    }

    let diagnoseSimBlock = null;
    if (sys.key === "diagnose") {
      const chipsWrap = el("div", { class: "diag-sim-chips" });
      const drawChips = () => {
        chipsWrap.replaceChildren(...DIAG_SCENARIOS.map((sc) => el("button", {
          type: "button",
          class: "chip" + (diagScenario === sc.key ? " selected" : ""),
          text: sc.status_icon + " " + sc.label,
          onclick: () => {
            diagScenario = sc.key;
            drawChips();
            syncPreview();
          },
        })));
      };
      drawChips();
      diagnoseSimBlock = el("div", { class: "diag-sim-box" },
        el("div", { class: "row between wrap" },
          el("b", { class: "small", text: "Симулятор сценариев диагностики" }),
          el("span", { class: "muted small", text: "Обновляет превью справа мгновенно" })),
        chipsWrap);
    }

    let deviceVisBlock = null;
    if (sys.key === "device") {
      const subCb = el("input", { type: "checkbox" });
      subCb.checked = !settingsDraft.hide_buy_device_sub;
      subCb.onchange = () => {
        settingsDraft.hide_buy_device_sub = !subCb.checked;
        syncPreview();
        onChange();
      };
      const devsCb = el("input", { type: "checkbox" });
      devsCb.checked = !settingsDraft.hide_buy_device_devs;
      devsCb.onchange = () => {
        settingsDraft.hide_buy_device_devs = !devsCb.checked;
        syncPreview();
        onChange();
      };
      deviceVisBlock = el("div", { class: "subcard stack" },
        el("b", { class: "small", text: "Где автоматически показывать кнопку «Докупить устройство»" }),
        el("label", { class: "switch" }, subCb, el("span", { text: "На системном экране «Подписка»" })),
        el("label", { class: "switch" }, devsCb, el("span", { text: "На системном экране «Устройства»" })),
        el("small", { class: "muted", text: "Кнопку также можно добавить вручную в любой свой раздел меню (действие «Докупить устройство»)." }));
    }

    let buttonsBlock = null;
    if (sys.buttons && sys.buttons.length) {
      settingsDraft.look = settingsDraft.look || { on: false, strip_emoji: true, emoji: {}, icons: {}, library: [] };
      settingsDraft.look.icons = settingsDraft.look.icons || {};
      const rowsBox = el("div", { class: "icons-grid" });
      const styles = (view && view.styles) || ["", "primary", "success", "danger"];

      for (const spec of sys.buttons) {
        const curIc = settingsDraft.look.icons[spec.iconKey] || { id: "", style: "" };
        const swatch = el("span", { class: "swatch " + (curIc.style || "") });
        const styleSel = el("select", { title: "Цвет кнопки" });
        for (const s of styles) {
          styleSel.append(el("option", { value: s, text: STYLE_NAMES[s] || s }));
        }
        styleSel.value = curIc.style || "";

        const updateIcon = (idVal, styleVal) => {
          swatch.className = "swatch " + (styleVal || "");
          if (idVal || styleVal) {
            settingsDraft.look.icons[spec.iconKey] = { id: idVal, style: styleVal };
            if (!settingsDraft.look.on) settingsDraft.look.on = true;
          } else {
            delete settingsDraft.look.icons[spec.iconKey];
          }
          syncPreview();
          onChange();
        };
        const iconWrap = emojiInput(curIc.id || "", (val) => updateIcon(val, styleSel.value), "TG Premium эмодзи (ID)");
        styleSel.onchange = () => updateIcon((settingsDraft.look.icons[spec.iconKey]?.id) || "", styleSel.value);

        let textInput = null;
        if (spec.textKey) {
          const meta = textMeta(spec.textKey);
          textInput = el("input", {
            type: "text",
            spellcheck: "false",
            placeholder: (meta && meta.default) || spec.name,
            value: settingsDraft.texts[spec.textKey] || "",
          });
          textInput.oninput = () => {
            if (textInput.value.trim()) settingsDraft.texts[spec.textKey] = textInput.value;
            else delete settingsDraft.texts[spec.textKey];
            syncPreview();
            onChange();
          };
        }

        rowsBox.append(el("div", { class: "sys-btn-row" },
          el("div", { class: "row between wrap" },
            el("b", { class: "small", text: spec.name }),
            spec.iconKey === "buy_device" ? el("span", { class: "badge accent", text: "кнопка входа" }) : null),
          textInput,
          el("div", { class: "sys-btn-controls" }, iconWrap, el("div", { class: "row" }, swatch, styleSel))));
      }

      buttonsBlock = el("div", { class: "subcard stack" },
        el("div", { class: "row between wrap" },
          el("b", { text: "Кнопки экрана: текст, TG Premium эмодзи и цвет" }),
          el("button", { type: "button", class: "btn tiny", text: "Все системные иконки", onclick: onOpenLook })),
        el("small", { class: "muted", text: sys.buttonsNote }),
        rowsBox);
    }

    let phrasesBlock = null;
    if (sys.phrases && sys.phrases.length) {
      const phraseItems = sys.phrases.map((k) => textMeta(k)).filter(Boolean);
      if (phraseItems.length) {
        const list = el("div", { class: "stack gap-top-sm" });
        for (const t of phraseItems) {
          const inp = el("input", {
            type: "text",
            spellcheck: "false",
            placeholder: t.default || "",
            value: settingsDraft.texts[t.key] || "",
          });
          inp.oninput = () => {
            if (inp.value.trim()) settingsDraft.texts[t.key] = inp.value;
            else delete settingsDraft.texts[t.key];
            syncPreview();
            onChange();
          };
          list.append(el("div", { class: "field" }, el("label", { class: "small", text: t.title }), inp));
        }
        phrasesBlock = el("details", { class: "subcard" },
          el("summary", {}, el("b", { text: "Тексты и фразы экрана (" + phraseItems.length + ")" })),
          list);
      }
    }

    drawMeta();

    const diagBaseFallback = sys.key === "diagnose" ? DIAG_DEFAULT_TPL : "";
    const resolvedVars = parseVarKeys(mainMeta.vars || (sys.key === "diagnose" ? DIAG_DEFAULT_VARS : ""));

    wrap.append(el("div", { class: "card" },
      el("div", { class: "row between wrap" },
        el("div", { class: "row wrap" },
          el("h3", { text: sys.name }),
          el("span", { class: "badge", text: "системный экран" })),
        el("div", { class: "row wrap" },
          baseBtn || (diagBaseFallback ? el("button", { type: "button", class: "btn small", text: "Взять шаблон Mikan", onclick: () => setMainText(diagBaseFallback) }) : null),
          resetBtn)),
      el("div", { class: "stack gap-top" },
        mergeBlock,
        shopSkipBlock,
        referralBlock,
        diagnoseSimBlock,
        deviceVisBlock,
        variantBar,
        el("div", { class: "field" },
          el("div", { class: "row between" }, el("label", { text: isMany ? "Текст экрана для 2+ подписок (опционально)" : "Текст экрана (пусто — стандартный Mikan)" }), counter),
          markdownToolbar(ta, resolvedVars, () => setMainText(ta.value)),
          ta,
          mainMeta.hint ? el("small", { class: "muted", text: mainMeta.hint }) : null),
        itemBlock,
        mediaEditor(mediaHolder, syncMedia),
        buttonsBlock,
        termHighlightBlock,
        phrasesBlock)));
  }

  function renderEditor() {
    const wrap = $("screen-editor");
    wrap.replaceChildren();
    if (selectedKind === "system") {
      renderSystemEditor(wrap);
      return;
    }

    const screens = (draft && draft.screens) || [];
    const idx = screens.findIndex((s) => s.id === selectedId);
    if (idx < 0) {
      wrap.hidden = true;
      syncPreview();
      return;
    }
    wrap.hidden = false;
    const sc = screens[idx];
    sc.rows = sc.rows || [];
    const isRoot = sc.id === draft.main || sc.id === draft.expired || sc.id === draft.welcome;
    const supportsMany = sc.id !== draft.welcome;
    if (!supportsMany && editVariant === "many") editVariant = "one";
    const isMany = supportsMany && editVariant === "many";

    const nameIn = el("input", { type: "text", maxlength: "60", value: sc.name || "", placeholder: "Название раздела (видно только вам)" });
    const backCb = el("input", { type: "checkbox" });
    backCb.checked = !!sc.back;
    backCb.disabled = isRoot;

    const mediaHolder = {};
    if (isMany) {
      if (sc.media_many) mediaHolder.media = clone(sc.media_many);
    } else if (attachment(sc)) {
      mediaHolder.media = clone(attachment(sc));
    }

    const ta = el("textarea", {
      rows: "7",
      spellcheck: "false",
      placeholder: isMany
        ? "Пусто — используется основной текст раздела"
        : "Текст экрана (поддерживается Markdown и переменные)…",
    });
    ta.value = isMany ? (sc.text_many || "") : (sc.text || "");
    const counter = el("small", { class: "muted" });

    const drawPreview = () => {
      const med = isMany ? (sc.media_many || attachment(sc)) : attachment(sc);
      const max = med ? 1000 : 3500;
      const len = (ta.value || "").length;
      counter.textContent = len + " / " + max;
      counter.style.color = len > max ? "var(--bad)" : "";
      syncPreview();
    };

    const titleEl = el("h3", { text: sc.name || sc.id });
    const edited = () => { drawPreview(); renderSidebar(); renderRoots(); onChange(); };
    const setText = (val) => {
      ta.value = val;
      if (isMany) {
        if (val.trim()) sc.text_many = val;
        else delete sc.text_many;
      } else {
        sc.text = val;
      }
      drawPreview();
      onChange();
    };
    const syncCustomMedia = () => {
      if (isMany) {
        if (mediaHolder.media && mediaHolder.media.kind) sc.media_many = { kind: mediaHolder.media.kind, source: (mediaHolder.media.source || "").trim() };
        else delete sc.media_many;
      } else {
        delete sc.photo;
        if (mediaHolder.media && mediaHolder.media.kind) sc.media = { kind: mediaHolder.media.kind, source: (mediaHolder.media.source || "").trim() };
        else delete sc.media;
      }
      edited();
    };

    nameIn.oninput = () => { sc.name = nameIn.value; titleEl.textContent = sc.name || sc.id; renderSidebar(); renderRoots(); syncPreview(); onChange(); };
    backCb.onchange = () => { sc.back = backCb.checked; edited(); };
    ta.oninput = () => setText(ta.value);

    const delBtn = el("button", {
      type: "button", class: "btn small danger", text: "Удалить раздел",
      onclick: () => ask(delBtn, "Удалить раздел «" + (sc.name || sc.id) + "»?", () => {
        screens.splice(idx, 1);
        if (draft.main === sc.id) draft.main = screens[0]?.id || "";
        if (draft.expired === sc.id) draft.expired = "";
        if (draft.welcome === sc.id) draft.welcome = "";
        if (!screens.length) {
          draft.on = false;
          $("menu-on").checked = false;
        }
        selectedId = screens[0]?.id || "";
        editVariant = "one";
        renderRoots();
        renderSidebar();
        renderEditor();
        onChange();
      }, "Удалить"),
    });

    let variantBar = null;
    if (supportsMany) {
      const hasManyOverride = Boolean((sc.text_many && sc.text_many.trim()) || (sc.media_many && sc.media_many.kind));
      variantBar = el("div", { class: "row between wrap" },
        el("div", { class: "subtabs" },
          el("button", {
            type: "button",
            class: "subtab" + (editVariant === "one" ? " active" : ""),
            text: "Основной (1 подписка)",
            onclick: () => { editVariant = "one"; sim.subs = "one"; renderEditor(); },
          }),
          el("button", {
            type: "button",
            class: "subtab" + (editVariant === "many" ? " active" : ""),
            text: "Если 2+ подписок" + (hasManyOverride ? " •" : ""),
            onclick: () => { editVariant = "many"; sim.subs = "many"; renderEditor(); },
          })),
        el("small", { class: "muted", text: isMany ? "Пустые поля берут текст и медиа из основного вида." : "Кнопки настраиваются ниже (можно фильтровать по 1 / 2+ подписок)." }));
    }

    const varKeys = ["first_name", "brand", "name", "state", "term", "until", "days", "traffic", "pools", "pool_name", "pool_traffic", "pool_used", "pool_limit", "pool_left", "devices", "subs_count", "link", "tg_id"];
    drawPreview();

    wrap.append(el("div", { class: "card" },
      el("div", { class: "row between wrap" },
        el("div", { class: "row" }, titleEl, el("code", { text: "id: " + sc.id })),
        delBtn),
      el("div", { class: "stack gap-top" },
        el("div", { class: "row between wrap" },
          el("div", { class: "field", style: "flex:1;min-width:220px" }, el("label", { text: "Название раздела" }), nameIn),
          el("label", { class: "switch", style: "margin-top:16px" }, backCb, el("span", { text: isRoot ? "Корневой экран (без «Назад»)" : "Кнопка «Назад» внизу" }))),
        variantBar,
        el("div", { class: "field" },
          el("div", { class: "row between" }, el("label", { text: isMany ? "Текст раздела для 2+ подписок (опционально)" : "Текст раздела" }), counter),
          markdownToolbar(ta, varKeys, () => setText(ta.value)),
          ta),
        mediaEditor(mediaHolder, syncCustomMedia),
        el("div", { class: "field" }, el("label", { text: "Кнопки раздела" }), rowsEditor(sc.rows, edited)))));
  }

  function openSystemScreen(key = "sub") {
    if (!draft) return;
    selectedKind = "system";
    selectedId = SYS_SCREENS.some((x) => x.key === key) ? key : "sub";
    editVariant = "one";
    previewHistory = [];
    renderSidebar();
    renderEditor();
    const editor = $("screen-editor");
    if (editor && !editor.hidden && editor.scrollIntoView) {
      editor.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  }

  function init(cb, openLookCb) {
    onChange = cb;
    if (openLookCb) onOpenLook = openLookCb;
    $("menu-on").onchange = () => { if (!draft) return; draft.on = $("menu-on").checked; onChange(); };
    $("menu-main").onchange = () => { if (!draft) return; draft.main = $("menu-main").value; renderSidebar(); renderEditor(); onChange(); };
    $("menu-expired").onchange = () => { if (!draft) return; draft.expired = $("menu-expired").value; renderSidebar(); renderEditor(); onChange(); };
    $("menu-welcome").onchange = () => { if (!draft) return; draft.welcome = $("menu-welcome").value; renderSidebar(); renderEditor(); onChange(); };

    const addScreen = () => {
      if (!draft) return;
      draft.screens = draft.screens || [];
      if (draft.screens.length >= MAX_SCREENS) {
        K.showError(`Достигнут лимит разделов (${MAX_SCREENS}).`);
        return;
      }
      const id = newID();
      draft.screens.push({ id, name: "Новый раздел", text: "", rows: [], back: true });
      if (!draft.main) draft.main = id;
      selectedKind = "custom";
      selectedId = id;
      renderRoots();
      renderSidebar();
      renderEditor();
      onChange();
    };
    $("screen-add").onclick = addScreen;
    $("menu-empty-add").onclick = addScreen;

    const loadStarter = () => {
      if (!draft || !view || !view.starter_menu) return;
      const apply = () => {
        draft = clone(view.starter_menu);
        selectedKind = "custom";
        selectedId = draft.main || (draft.screens[0]?.id || "");
        previewHistory = [];
        renderRoots();
        renderSidebar();
        renderEditor();
        onChange();
      };
      if ((draft.screens || []).length) {
        ask($("menu-starter"), "Заменить текущие разделы стандартным меню Mikan?", apply, "Заменить");
      } else {
        apply();
      }
    };
    $("menu-starter").onclick = loadStarter;
    $("menu-empty-starter").onclick = loadStarter;
  }

  function bindSettings(s) {
    settingsDraft = s;
    if (draft) {
      renderSystemList();
      if (selectedKind === "system") renderEditor();
      else syncPreview();
    }
  }

  function applyView(v, force) {
    view = v;
    const raw = clone(v.menu || {});
    const incoming = {
      on: !!raw.on,
      main: raw.main || "",
      expired: raw.expired || "",
      welcome: raw.welcome || "",
      screens: Array.isArray(raw.screens) ? raw.screens : [],
    };
    const incomingHash = comparable(incoming);
    const serverChanged = !saved || incomingHash !== savedHash;
    if (force || !saved || (serverChanged && !dirty())) {
      setSaved(incoming);
      draft = clone(incoming);
      renderRoots();
      renderSidebar();
      renderEditor();
    } else {
      setSaved(incoming);
    }
  }

  function revert() {
    if (!saved) return;
    draft = clone(saved);
    renderRoots();
    renderSidebar();
    renderEditor();
  }

  return { init, applyView, bindSettings, openSystemScreen, dirty, getDraft, revert, syncPreview };
})();
