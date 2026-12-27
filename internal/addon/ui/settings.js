// Tab 5 (Settings & Diagnostics) + Global App Bootstrapper, Tabs, and Savebar.
"use strict";

(() => {
  const { $, el, clone, rpc, failText, showError, toast, copyText, ago, fmtTime, ask, bindApp } = K;

  let view = null;
  let savedSettings = null;
  let savedSettingsHash = "";
  let draftSettings = null;
  let saving = false;
  let statusEpoch = 0;
  let savebarTimer = null;
  let activeTab = "menu";
  let initialTabPicked = false;
  let exporting = false;
  const MAX_SAFE_CHAT_ID = 2 ** 52;

  function normalizeSettings(raw, deepCopy = true) {
    const s = deepCopy ? clone(raw || {}) : (raw || {});
    const look = s.look || {};
    const guard = s.guard || {};
    const screenMedia = {};
    for (const [k, m] of Object.entries(s.screen_media || {})) {
      if (m && m.kind) screenMedia[k] = { kind: String(m.kind).trim(), source: String(m.source || "").trim() };
    }
    const ref = s.referral || {};
    const refTermDays = {};
    for (const [k, v] of Object.entries(ref.term_days || {})) {
      const n = Math.trunc(Number(v));
      if (/^[0-9]{1,4}$/.test(String(k)) && n > 0) refTermDays[String(k)] = n;
    }
    const sv = s.survey || {};
    const defaultSurveyOpts = [
      { id: "price", label: "💸 Дороговато", reply: "Спасибо за честный ответ 🙏 На 3 и 6 месяцев цена за месяц заметно ниже — загляни в тарифы, когда будешь готов.", action: "buy" },
      { id: "setup", label: "⚙️ Не получилось настроить", reply: "Жаль, что так вышло! Запусти авто-диагностику в 1 клик или напиши в поддержку — поможем подключиться за пару минут 💜", action: "diagnose" },
      { id: "speed", label: "🐢 Скорость или стабильность", reply: "Спасибо, что написал! Обычно помогает переключиться на «Авто-выбор» или раздел для глушилок — напиши в поддержку, проверим твой маршрут.", action: "support" },
      { id: "later", label: "⏳ Пока просто тестировал", reply: "Поняли, без проблем! Если VPN понадобится позже — бот всегда под рукой ✨", action: "menu" },
    ];
    const svOpts = Array.isArray(sv.options) && sv.options.length
      ? sv.options.map((o, idx) => ({
          id: String(o && o.id || ("opt" + (idx + 1))).trim().toLowerCase(),
          label: String(o && o.label || "").trim(),
          reply: String(o && o.reply || ""),
          action: String(o && o.action || "").trim().toLowerCase(),
        }))
      : defaultSurveyOpts;
    return {
      look: {
        on: !!look.on,
        strip_emoji: !!look.strip_emoji,
        emoji: look.emoji || {},
        icons: look.icons || {},
        library: Array.isArray(look.library) ? look.library : [],
      },
      guard: {
        enabled: !!guard.enabled,
        msg_rate: Number(guard.msg_rate) || 1.5,
        msg_burst: Math.trunc(Number(guard.msg_burst)) || 6,
        link_max_attempts: Math.trunc(Number(guard.link_max_attempts)) || 5,
        link_window_min: Math.trunc(Number(guard.link_window_min)) || 10,
        transfer_cooldown_hours: Math.trunc(Number(guard.transfer_cooldown_hours)) || 6,
      },
      texts: s.texts || {},
      screen_media: screenMedia,
      subs_in_sub: !!s.subs_in_sub,
      skip_single_tariff: !!s.skip_single_tariff,
      hide_buy_device_sub: !!s.hide_buy_device_sub,
      hide_buy_device_devs: !!s.hide_buy_device_devs,
      referral: {
        enabled: !!ref.enabled,
        bot_username: String(ref.bot_username || "").trim().replace(/^@+/, ""),
        reward_mode: ref.reward_mode === "balance" ? "balance" : "days",
        reward_days: Math.max(0, Math.trunc(Number(ref.reward_days ?? 7)) || 0),
        term_days: refTermDays,
        friend_bonus_days: Math.max(0, Math.trunc(Number(ref.friend_bonus_days)) || 0),
        balance_kind: ref.balance_kind === "percent" ? "percent" : "fixed",
        balance_rub: Math.max(0, Math.trunc(Number(ref.balance_rub ?? 50)) || 0),
        balance_percent: Math.max(0, Math.min(100, Math.trunc(Number(ref.balance_percent)) || 0)),
        friend_balance_rub: Math.max(0, Math.trunc(Number(ref.friend_balance_rub)) || 0),
        on_renew: !!ref.on_renew,
        min_amount_rub: Math.max(0, Math.trunc(Number(ref.min_amount_rub ?? 50)) || 0),
        min_amount_stars: Math.max(0, Math.trunc(Number(ref.min_amount_stars)) || 0),
        tariffs: Array.isArray(ref.tariffs) ? ref.tariffs.map((x) => String(x).trim()).filter(Boolean) : [],
        max_rewards: Math.max(0, Math.trunc(Number(ref.max_rewards)) || 0),
        revive_expired: ref.revive_expired === undefined ? true : !!ref.revive_expired,
        share_text: String(ref.share_text || ""),
        inviter_notify_text: String(ref.inviter_notify_text || ""),
        friend_notify_text: String(ref.friend_notify_text || ""),
        goal_enabled: !!ref.goal_enabled,
        goal_target: Math.max(0, Math.min(100, Math.trunc(Number(ref.goal_target ?? 3)) || 0)),
        goal_repeatable: !!ref.goal_repeatable,
        goal_reward_days: Math.max(0, Math.min(365, Math.trunc(Number(ref.goal_reward_days ?? 30)) || 0)),
        goal_reward_rub: Math.max(0, Math.min(100000, Math.trunc(Number(ref.goal_reward_rub ?? 200)) || 0)),
        goal_notify_text: String(ref.goal_notify_text || ""),
      },
      survey: {
        enabled: !!sv.enabled,
        enabled_at: Math.max(0, Math.trunc(Number(sv.enabled_at)) || 0),
        delay_hours: Math.max(1, Math.min(720, Math.trunc(Number(sv.delay_hours ?? 48)) || 48)),
        tariffs: Array.isArray(sv.tariffs) ? sv.tariffs.map((x) => String(x).trim()).filter(Boolean) : [],
        question: String(sv.question ?? "Привет, {first_name}! 👋\n\nПробный доступ в **{brand}** закончился пару дней назад. Подскажи в 1 клик, почему решил не продлевать? Это очень поможет сделать сервис лучше 🙏"),
        options: svOpts,
        alert_admin: !!sv.alert_admin,
      },
      test_chat: Math.trunc(Number(s.test_chat)) || 0,
    };
  }

  function settingsComparable(s) {
    return JSON.stringify(normalizeSettings(s, false));
  }

  function setSavedSettings(norm) {
    savedSettings = clone(norm);
    savedSettingsHash = settingsComparable(savedSettings);
  }

  function settingsDirty() {
    return !!(savedSettings && draftSettings && savedSettingsHash !== settingsComparable(draftSettings));
  }

  function updateSavebarNow() {
    clearTimeout(savebarTimer);
    savebarTimer = null;
    const parts = [];
    if (MenuTab.dirty()) parts.push("меню");
    if (NotifyTab.dirty()) parts.push("уведомления");
    if (settingsDirty()) parts.push("оформление и настройки");
    const bar = $("savebar");
    bar.hidden = parts.length === 0;
    if (parts.length) {
      $("savebar-text").textContent = "Несохранённые изменения: " + parts.join(", ");
    }
  }

  function updateSavebar() {
    clearTimeout(savebarTimer);
    savebarTimer = setTimeout(updateSavebarNow, 100);
  }

  function showTab(name) {
    activeTab = name;
    for (const b of document.querySelectorAll('.tabs [role="tab"]')) {
      b.setAttribute("aria-selected", String(b.dataset.tab === name));
    }
    for (const p of document.querySelectorAll(".tab-panel")) {
      p.hidden = p.dataset.panel !== name;
    }
    if (name === "broadcast") {
      BroadcastTab.load();
      BroadcastTab.syncPreview();
    } else if (name === "growth") {
      if (draftSettings) GrowthTab.syncSettings(draftSettings);
      GrowthTab.syncPreview();
    } else if (name === "settings") {
      loadDiagnostics();
      MenuTab.syncPreview();
    } else if (name === "notify") {
      NotifyTab.syncPreview?.();
    } else if (name === "look") {
      LookTab.syncFromDraft();
      MenuTab.syncPreview();
    } else if (name === "menu") {
      MenuTab.syncPreview();
    }
  }

  function renderHeader(v) {
    const pill = $("state-pill");
    if (!v.loaded) {
      pill.className = "pill bad";
      pill.textContent = "Нет связи с KV";
    } else if (!v.holder) {
      pill.className = "pill warn";
      pill.textContent = "Бот у другого аддона";
    } else {
      pill.className = "pill good";
      pill.textContent = "Работает (v3)";
    }

    $("holder-banner").hidden = !!v.holder;

    const ref = $("refused-banner");
    if (v.refused && v.refused.text) {
      ref.hidden = false;
      ref.textContent = `Telegram отклонил кастомное оформление (${ago(v.refused.at)}): ${v.refused.text} — сообщение отправлено в обычном виде.`;
    } else {
      ref.hidden = true;
    }

    const medErr = $("media-error-banner");
    if (medErr) {
      if (v.media_error && v.media_error.text) {
        medErr.hidden = false;
        medErr.textContent = `Telegram отклонил медиа-вложение (${ago(v.media_error.at)}): ${v.media_error.text} — экран открыт без картинки. Укажите прямую ссылку на файл (не веб-страницу) или Telegram file_id.`;
      } else {
        medErr.hidden = true;
      }
    }

    const v3Info = v.v3 || {};
    $("v3-pill").className = "pill " + (v.loaded ? "good" : "warn");
    $("v3-pill").textContent = v.loaded ? ("Addon API " + (v3Info.addon_api || "3.0")) : "Нет связи";
    $("v3-meta").textContent = [
      v3Info.iid ? ("Установка: " + v3Info.iid) : "",
      v.subscribers_ready ? "Список подписчиков загружен" : "Список подписчиков недоступен (нужно право users:read для всех)",
      v3Info.alerts_ready ? "Алерты админу (alerts:send) включены" : "Алерты админу (alerts:send) не выданы",
    ].filter(Boolean).join(" · ");

    const scopesBox = $("v3-scopes");
    scopesBox.replaceChildren();
    const scopes = v3Info.scopes || [];
    if (!scopes.length) {
      scopesBox.append(el("span", { class: "muted small", text: "Список прав загрузится после рукопожатия с панелью." }));
    } else {
      for (const sc of scopes) {
        scopesBox.append(el("span", { class: "badge good", text: sc }));
      }
      for (const denied of v3Info.denied_optional || []) {
        scopesBox.append(el("span", { class: "badge", text: "не выдано: " + denied }));
      }
    }

    const chatsBox = $("v3-chats");
    chatsBox.replaceChildren();
    const gchats = v3Info.granted_chats || [];
    if (!gchats.length) {
      chatsBox.append(el("span", { class: "muted small", text: "Чаты не выданы. Чтобы бот мог писать в рабочий чат/канал, выдайте право bot:chats в карточке аддона в Mikan." }));
    } else {
      for (const ch of gchats) {
        const label = (ch.title || ch.type || "Чат") + " (ID " + ch.id + (ch.thread_id ? ", тема #" + ch.thread_id : "") + ")";
        chatsBox.append(el("div", { class: "small" }, el("code", { text: label })));
      }
    }

    const botEl = $("sidebar-bot");
    if (botEl) {
      const uname = String((v.settings && v.settings.referral && v.settings.referral.bot_username) || v.bot_username || "").trim().replace(/^@+/, "");
      botEl.textContent = uname ? "@" + uname : "";
      botEl.hidden = !uname;
    }

    $("version-info").textContent = "mikan-tg-bot " + (v.version || "3.0.0");
  }

  function syncGuardFieldsDisabled(enabled) {
    const ids = ["guard-rate", "guard-burst", "guard-links", "guard-win", "guard-transfer"];
    for (const id of ids) $(id).disabled = !enabled;
    const box = $("guard-fields");
    if (box) box.style.opacity = enabled ? "" : "0.5";
  }

  function bindSettingsInputs(d) {
    $("test-chat").value = d.test_chat ? String(d.test_chat) : "";
    $("guard-enabled").checked = !!d.guard.enabled;
    $("guard-rate").value = String(d.guard.msg_rate || 1.5);
    $("guard-burst").value = String(d.guard.msg_burst || 6);
    $("guard-links").value = String(d.guard.link_max_attempts || 5);
    $("guard-win").value = String(d.guard.link_window_min || 10);
    $("guard-transfer").value = String(d.guard.transfer_cooldown_hours || 6);
    $("test-chat").disabled = false;
    $("guard-enabled").disabled = false;
    syncGuardFieldsDisabled(!!d.guard.enabled);
  }

  function renderDiagnostics(d) {
    const stats = $("diag-stats");
    const ev = d.events || { delivered: 0, failed: 0, recent: [] };
    const gm = d.guard || {};
    const boxes = [
      ["Владение ботом", d.holder ? "Активен" : "Не передан", d.holder ? "good" : "warn"],
      ["Доставлено событий", String(ev.delivered || 0), "good"],
      ["Ошибок обработки", String(ev.failed || 0), ev.failed > 0 ? "bad" : ""],
      ["Последнее событие", ago(ev.last_at), ""],
      ["Отброшено групп", String(gm.dropped_non_private || 0), ""],
      ["Заблокировано флуда", String(gm.rate_limited || 0), ""],
      ["Остановлено перебора", String(gm.link_throttled || 0), ""],
    ];
    stats.replaceChildren(...boxes.map(([lbl, val, cls]) =>
      el("div", { class: "stat-box" },
        el("div", { class: "muted small", text: lbl }),
        el("div", { class: "stat-val", style: cls ? `color:var(--${cls})` : "", text: val }))));

    const recBox = $("diag-recent");
    const recent = ev.recent || [];
    recBox.replaceChildren();
    if (!recent.length) {
      recBox.append(el("p", { class: "empty small", text: "События и уведомления с момента запуска ещё не поступали." }));
      return;
    }
    const statusMap = { delivered: ["Доставлено", "good"], error: ["Ошибка", "bad"], gap: ["Пропуск", "warn"] };
    const table = el("table", { class: "log-table" },
      el("thead", {}, el("tr", {}, el("th", { text: "Время" }), el("th", { text: "Поток" }), el("th", { text: "Событие" }), el("th", { text: "Статус" }), el("th", { text: "Детали" }))),
      el("tbody", {}, ...recent.slice(0, 30).map((e) => {
        const [stTxt, stCls] = Object.prototype.hasOwnProperty.call(statusMap, e.status) ? statusMap[e.status] : [e.status, ""];
        return el("tr", {},
          el("td", { text: fmtTime(e.at) }),
          el("td", { class: "muted", text: e.kind || "event" }),
          el("td", {}, el("code", { text: e.type })),
          el("td", {}, el("span", { class: "badge " + stCls, text: stTxt })),
          el("td", { class: "muted", text: e.error || "OK" }));
      })));
    recBox.append(table);
  }

  async function loadDiagnostics() {
    const r = await rpc("GET", "/diagnostics", undefined, 15000);
    if (r.status === 200 && r.body && typeof r.body === "object") renderDiagnostics(r.body);
  }

  function applyStatus(v, force = false) {
    if (!v || typeof v !== "object") return;
    view = v;
    renderHeader(v);
    $("goto-sys-screens").disabled = false;
    const incomingSettings = normalizeSettings(v.settings || v.defaults);
    const incomingHash = settingsComparable(incomingSettings);
    const serverChanged = !savedSettings || incomingHash !== savedSettingsHash;
    if (force || !savedSettings || (serverChanged && !settingsDirty())) {
      setSavedSettings(incomingSettings);
      draftSettings = clone(incomingSettings);
      bindSettingsInputs(draftSettings);
      LookTab.bindDraft(v, draftSettings);
      MenuTab.bindSettings(draftSettings);
    } else {
      setSavedSettings(incomingSettings);
      LookTab.updateView(v);
    }
    MenuTab.applyView(v, force);
    GrowthTab.applyView(v, draftSettings);
    NotifyTab.applyView(v, force);
    BroadcastTab.applyView(v);
    if (!initialTabPicked) {
      initialTabPicked = true;
      showTab("menu");
    }
    updateSavebarNow();
    $("app").setAttribute("aria-busy", "false");
  }

  async function loadStatus(first) {
    if (!first && saving) return;
    const epoch = statusEpoch;
    const r = first ? await rpc("GET", "/status", undefined, 2500, 8) : await rpc("GET", "/status", undefined, 20000);
    if (r.status !== 200 || !r.body || typeof r.body !== "object") {
      showError(failText(r));
      return;
    }
    // Discard stale background poll results if a save started or finished while this GET was in flight.
    if (!first && (saving || epoch !== statusEpoch)) return;
    showError("");
    applyStatus(r.body, first);
  }

  async function saveAll() {
    if (saving) return;
    saving = true;
    statusEpoch++;
    $("save-btn").disabled = true;
    showError("");
    try {
      let latest = view;
      if (settingsDirty()) {
        const payload = clone(draftSettings);
        const r = await rpc("PUT", "/settings", payload, 20000, 2);
        if (r.status !== 200 || !r.body || typeof r.body !== "object") { showError(failText(r)); return; }
        latest = r.body;
        view = latest;
        const norm = normalizeSettings(latest.settings || latest.defaults);
        setSavedSettings(norm);
        draftSettings = clone(norm);
        bindSettingsInputs(draftSettings);
        LookTab.bindDraft(latest, draftSettings);
        MenuTab.bindSettings(draftSettings);
        GrowthTab.syncSettings(draftSettings);
        renderHeader(latest);
      }
      if (MenuTab.dirty()) {
        const payload = clone(MenuTab.getDraft());
        const r = await rpc("PUT", "/menu", payload, 20000, 2);
        if (r.status !== 200 || !r.body || typeof r.body !== "object") { showError(failText(r)); return; }
        latest = r.body;
        view = latest;
        MenuTab.applyView(latest, true);
        renderHeader(latest);
      }
      if (NotifyTab.dirty()) {
        const payload = clone(NotifyTab.getDraft());
        const r = await rpc("PUT", "/auto", payload, 20000, 2);
        if (r.status !== 200 || !r.body || typeof r.body !== "object") { showError(failText(r)); return; }
        latest = r.body;
        view = latest;
        NotifyTab.applyView(latest, true);
        renderHeader(latest);
      }
      if (latest) {
        view = latest;
        renderHeader(latest);
        GrowthTab.applyView(latest, draftSettings);
      }
      updateSavebarNow();
      toast("Сохранено");
    } finally {
      statusEpoch++;
      saving = false;
      $("save-btn").disabled = false;
      updateSavebarNow();
    }
  }

  bindApp({
    getView: () => view,
    getMenu: () => MenuTab.getDraft(),
    getSettings: () => draftSettings,
    getLibrary: () => (draftSettings && draftSettings.look && draftSettings.look.library) || [],
    getTestChat: () => (draftSettings && draftSettings.test_chat) || 0,
    onDirty: updateSavebar,
  });

  MenuTab.init(() => {
    updateSavebar();
    if (draftSettings) GrowthTab.syncSettings(draftSettings);
  }, () => {
    showTab("look");
    const lookPanel = document.querySelector('[data-panel="look"]');
    const emojiBtn = lookPanel && lookPanel.querySelector('.subtab[data-subtab="emoji"]');
    if (emojiBtn) emojiBtn.click();
    const det = $("sys-icons-details");
    if (det) {
      det.open = true;
      det.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  });
  GrowthTab.init(() => {
    showTab("menu");
    MenuTab.openSystemScreen("referral");
  }, updateSavebar);
  NotifyTab.init(updateSavebar);
  BroadcastTab.init();
  LookTab.init(() => {
    updateSavebar();
    if (activeTab === "look" || activeTab === "menu") MenuTab.syncPreview();
  });

  for (const b of document.querySelectorAll('.tabs [role="tab"]')) {
    b.onclick = () => showTab(b.dataset.tab);
  }
  const settingsPanel = document.querySelector('[data-panel="settings"]');
  for (const btn of settingsPanel.querySelectorAll(".subtab")) {
    btn.onclick = () => {
      for (const b of settingsPanel.querySelectorAll(".subtab")) b.classList.toggle("active", b === btn);
      for (const p of settingsPanel.querySelectorAll(".subpanel")) p.hidden = p.dataset.subpanel !== btn.dataset.subtab;
      if (btn.dataset.subtab === "guard") loadDiagnostics();
    };
  }
  $("goto-sys-screens").onclick = () => { showTab("menu"); MenuTab.openSystemScreen("sub"); };
  $("save-btn").onclick = saveAll;
  $("revert-btn").onclick = () => {
    if (savedSettings) {
      draftSettings = clone(savedSettings);
      bindSettingsInputs(draftSettings);
      LookTab.bindDraft(view, draftSettings);
      MenuTab.bindSettings(draftSettings);
      GrowthTab.syncSettings(draftSettings);
    }
    MenuTab.revert();
    NotifyTab.revert();
    showError("");
    updateSavebarNow();
  };

  // Guard & Test Chat inputs
  $("test-chat").oninput = () => {
    if (!draftSettings) return;
    const v = $("test-chat").value.trim();
    const num = /^\d+$/.test(v) ? Number(v) : 0;
    const valid = v === "" || (Number.isSafeInteger(num) && num > 0 && num <= MAX_SAFE_CHAT_ID);
    draftSettings.test_chat = valid && num > 0 ? num : 0;
    $("test-chat").classList.toggle("invalid", !valid);
    updateSavebar();
  };
  $("guard-enabled").onchange = () => {
    if (!draftSettings) return;
    draftSettings.guard.enabled = $("guard-enabled").checked;
    syncGuardFieldsDisabled(draftSettings.guard.enabled);
    updateSavebar();
  };
  $("guard-rate").oninput = () => { if (!draftSettings) return; draftSettings.guard.msg_rate = Number($("guard-rate").value) || 1.5; updateSavebar(); };
  $("guard-burst").oninput = () => { if (!draftSettings) return; draftSettings.guard.msg_burst = Math.trunc(Number($("guard-burst").value)) || 6; updateSavebar(); };
  $("guard-links").oninput = () => { if (!draftSettings) return; draftSettings.guard.link_max_attempts = Math.trunc(Number($("guard-links").value)) || 5; updateSavebar(); };
  $("guard-win").oninput = () => { if (!draftSettings) return; draftSettings.guard.link_window_min = Math.trunc(Number($("guard-win").value)) || 10; updateSavebar(); };
  $("guard-transfer").oninput = () => { if (!draftSettings) return; draftSettings.guard.transfer_cooldown_hours = Math.trunc(Number($("guard-transfer").value)) || 6; updateSavebar(); };

  // Diagnostics controls
  $("diag-refresh").onclick = loadDiagnostics;

  // Backup Export / Import
  let lastExport = "";
  let sendingBackup = false;
  $("export-btn").onclick = async () => {
    if (exporting) return;
    exporting = true;
    $("export-btn").disabled = true;
    $("export-state").textContent = "";
    try {
      const r = await rpc("GET", "/export", undefined, 20000);
      if (r.status !== 200 || !r.body || typeof r.body !== "object") { showError(failText(r)); return; }
      lastExport = JSON.stringify(r.body, null, 2);
      $("export-text").value = lastExport;
      $("export-text").hidden = false;
      $("export-copy").hidden = false;
      // Mikan v3 bridge provides native sandbox-safe download; fallback to Blob anchor outside opaque sandbox.
      const canDownload = K.hasBridgeCap("download") || window.origin !== "null";
      $("export-download").hidden = !canDownload;
      if (!canDownload) {
        $("export-state").textContent = "Готово. Песочница панели Mikan не даёт браузеру скачивать файлы напрямую — используйте «Отправить .json в Telegram» или «Скопировать».";
      }
    } finally {
      exporting = false;
      $("export-btn").disabled = false;
    }
  };
  $("export-tg").onclick = async () => {
    if (sendingBackup) return;
    const chat = Number(draftSettings?.test_chat || 0);
    if (!chat) {
      $("export-state").textContent = "Укажите свой Telegram ID в блоке «Тестовые сообщения» (подвкладка «Статус и права»).";
      return;
    }
    sendingBackup = true;
    $("export-tg").disabled = true;
    $("export-state").textContent = "Отправляю файл в Telegram…";
    try {
      const r = await rpc("POST", "/export/telegram", { chat }, 30000);
      if (r.status === 200) {
        const fname = (r.body && r.body.filename) || "mikan-tg-bot-settings.json";
        $("export-state").textContent = `✅ Файл ${fname} отправлен в Telegram.`;
        toast("Бэкап отправлен в Telegram");
      } else {
        $("export-state").textContent = failText(r);
      }
    } finally {
      sendingBackup = false;
      $("export-tg").disabled = false;
    }
  };
  $("export-download").onclick = async () => {
    const filename = "mikan-tg-bot-settings-" + new Date().toISOString().slice(0, 10) + ".json";
    if (K.hasBridgeCap("download")) {
      const ok = await K.bridgeDownload(filename, lastExport, "application/json");
      if (ok) {
        toast("Файл сохранён");
        return;
      }
    }
    const blob = new Blob([lastExport], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const a = el("a", { href: url, download: filename, style: "display:none" });
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 15000);
    if (window.origin === "null") {
      $("export-state").textContent = "Если скачивание не началось, песочница панели Mikan его блокирует — используйте «Отправить .json в Telegram» или «Скопировать».";
    }
  };
  $("export-copy").onclick = () => copyText(lastExport, $("export-text"), "JSON скопирован");
  $("import-file").onchange = async (ev) => {
    const f = ev.target.files?.[0];
    if (!f) return;
    $("import-file-name").textContent = f.name;
    try {
      $("import-text").value = await f.text();
    } catch (e) {
      $("import-state").textContent = "Не удалось прочитать файл: " + (e?.message || e);
    } finally {
      ev.target.value = "";
    }
  };
  $("import-btn").onclick = async () => {
    if ($("import-btn").disabled) return;
    let parsed;
    try { parsed = JSON.parse($("import-text").value); } catch (e) {
      $("import-state").textContent = "Некорректный JSON: " + e.message;
      return;
    }
    $("import-btn").disabled = true;
    $("import-state").textContent = "Загружаю…";
    try {
      const r = await rpc("POST", "/import", parsed, 20000);
      if (r.status === 200 && r.body && typeof r.body === "object") {
        $("import-state").textContent = "✅ Настройки загружены и сохранены.";
        $("import-text").value = "";
        statusEpoch++;
        applyStatus(r.body, true);
      } else {
        $("import-state").textContent = failText(r);
      }
    } finally {
      $("import-btn").disabled = false;
    }
  };

  // Start lifecycle (Mikan iframe requires waiting for load before first postMessage RPC)
  let busy = false;
  const run = async (first) => {
    if (busy) return;
    busy = true;
    try { await loadStatus(first); } finally { busy = false; }
  };
  const go = () => setTimeout(() => run(true), 120);
  if (document.readyState === "complete") go();
  else window.addEventListener("load", go, { once: true });
  setInterval(() => { if (!document.hidden) run(false); }, 15000);
})();
