// Tab: Growth & UTM Hub (UTM Campaigns Funnel, ROI/CAC Analytics, and Referral Program Summary).
"use strict";

window.GrowthTab = (() => {
  const { $, el, rpc, failText, toast, copyText, ask, attachment, setLivePreview, tariffChips, ago } = K;

  const SURVEY_ACTIONS = [
    ["", "Без кнопки"],
    ["buy", "⚡ Посмотреть тарифы"],
    ["diagnose", "🛠 Не работает VPN?"],
    ["support", "💬 Поддержка"],
    ["promo", "🎁 Ввести промокод"],
    ["menu", "🏠 Главное меню"],
  ];

  const SLUG_RE = /^[a-z0-9][a-z0-9_-]{1,31}$/;
  const EXAMPLE_TAGS = [
    { code: "post_ny", name: "Пост в канале · акция" },
    { code: "chan_it", name: "Реклама в IT-канале" },
    { code: "friends", name: "Рекомендации друзей" },
  ];

  let view = null;
  let settingsRef = null;
  let campaigns = [];
  let summary = null;
  let editingCode = "";
  let selectedCode = "";
  let lastListFingerprint = "";
  let busy = false;
  let previewMode = "utm";
  let onOpenReferral = () => {};
  let onSettingsDirty = () => {};

  function isVisible() {
    const p = document.querySelector('[data-panel="growth"]');
    return !!(p && !p.hidden);
  }

  function botUsername() {
    const raw = (settingsRef && settingsRef.referral && settingsRef.referral.bot_username) || (view && view.bot_username) || "";
    return String(raw).trim().replace(/^@+/, "");
  }

  function listFingerprint() {
    return JSON.stringify({
      campaigns,
      summary,
      selectedCode,
      bot: botUsername(),
    });
  }

  function buildLink(code) {
    const user = botUsername();
    const clean = cleanSlug(code);
    if (!clean) return user ? `https://t.me/${user}?start=ad_...` : "?start=ad_...";
    return user ? `https://t.me/${user}?start=ad_${clean}` : `https://t.me/<bot>?start=ad_${clean}`;
  }

  function cleanSlug(raw) {
    return String(raw || "").trim().replace(/^ad_/i, "").toLowerCase();
  }

  function fmtNum(n) {
    return Math.round(Number(n) || 0).toLocaleString("ru-RU");
  }

  function fmtRubFromMinor(minor) {
    const val = (Number(minor) || 0) / 100;
    if (val > 0 && val < 100 && val % 1 !== 0) {
      return val.toLocaleString("ru-RU", { minimumFractionDigits: 2, maximumFractionDigits: 2 }) + " ₽";
    }
    return Math.round(val).toLocaleString("ru-RU") + " ₽";
  }

  function fmtRub(rub) {
    return Math.round(Number(rub) || 0).toLocaleString("ru-RU") + " ₽";
  }

  function fmtStars(stars) {
    return `${fmtNum(stars)} ★`;
  }

  function fmtRev(minor, stars) {
    const m = Number(minor) || 0;
    const st = Number(stars) || 0;
    if (m === 0 && st > 0) return fmtStars(st);
    return fmtRubFromMinor(m) + (st > 0 ? ` · ${fmtStars(st)}` : "");
  }

  function fmtPct(part, total) {
    const t = Number(total) || 0;
    if (t <= 0) return "0%";
    const p = ((Number(part) || 0) / t) * 100;
    return (p >= 10 || p === 0 ? Math.round(p) : Number(p.toFixed(1))) + "%";
  }

  function fmtDate(unix) {
    if (!unix) return "";
    return new Date(unix * 1000).toLocaleDateString("ru-RU", { day: "2-digit", month: "short", year: "numeric" });
  }

  function roiBadge(minor, stars, budgetRub) {
    const b = Number(budgetRub) || 0;
    if (b <= 0) return null;
    const m = Number(minor) || 0;
    const st = Number(stars) || 0;
    if (m === 0 && st > 0) {
      return el("span", {
        class: "badge",
        title: "Оплаты пришли в Telegram Stars; ROI по рублям не рассчитан",
        text: "Stars · без ₽",
      });
    }
    const rev = m / 100;
    const roi = Math.round(((rev - b) / b) * 100);
    const cls = roi >= 25 ? "good" : roi >= 0 ? "warn" : "bad";
    const sign = roi > 0 ? "+" : "";
    if (m > 0 && st > 0) {
      return el("span", {
        class: "badge " + cls,
        title: `ROI рассчитан только по рублёвой выручке; дополнительно получено ${fmtStars(st)}`,
        text: `ROI (₽) ${sign}${roi}%`,
      });
    }
    return el("span", { class: "badge " + cls, text: `ROI ${sign}${roi}%` });
  }

  function showUtmError(msg, field = "") {
    const box = $("utm-error");
    box.textContent = msg || "";
    box.hidden = !msg;
    for (const [f, id] of [["code", "utm-code"], ["name", "utm-name"], ["budget_rub", "utm-budget"], ["note", "utm-note"]]) {
      const inp = $(id);
      if (inp) inp.classList.toggle("invalid", Boolean(msg && field === f));
    }
  }

  function updateLinkPreview() {
    const code = cleanSlug($("utm-code").value);
    const user = botUsername();
    $("utm-no-bot-warn").hidden = Boolean(user);
    const previewEl = $("utm-link-preview");
    const copyBtn = $("utm-preview-copy");
    if (code) {
      previewEl.textContent = user ? `https://t.me/${user}?start=ad_${code}` : `https://t.me/<bot>?start=ad_${code}`;
      copyBtn.hidden = !user || !SLUG_RE.test(code);
    } else {
      previewEl.textContent = user ? `https://t.me/${user}?start=ad_post_ny` : "https://t.me/<bot>?start=ad_post_ny";
      copyBtn.hidden = true;
    }
  }

  function resetForm() {
    editingCode = "";
    $("utm-form-title").textContent = "Новая UTM-ссылка";
    $("utm-code").value = "";
    $("utm-code").readOnly = false;
    $("utm-name").value = "";
    $("utm-budget").value = "";
    $("utm-note").value = "";
    $("utm-save").textContent = "Создать ссылку";
    $("utm-cancel").hidden = true;
    showUtmError("");
    updateLinkPreview();
  }

  function startEdit(c) {
    editingCode = c.code;
    $("utm-form-title").textContent = "Редактирование метки ad_" + c.code;
    $("utm-code").value = c.code;
    $("utm-code").readOnly = true;
    $("utm-name").value = c.name || "";
    $("utm-budget").value = c.budget_rub ? String(c.budget_rub) : "";
    $("utm-note").value = c.note || "";
    $("utm-save").textContent = "Сохранить изменения";
    $("utm-cancel").hidden = false;
    showUtmError("");
    updateLinkPreview();
    $("utm-name").focus();
    if ($("utm-form-title").scrollIntoView) {
      $("utm-form-title").scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  }

  function computeSummary() {
    if (summary && typeof summary === "object") return summary;
    const acc = { campaigns: campaigns.length, clicks: 0, trials: 0, buyers: 0, payments: 0, revenue_minor: 0, revenue_stars: 0, budget_rub: 0 };
    for (const c of campaigns) {
      acc.clicks += Number(c.clicks) || 0;
      acc.trials += Number(c.trials) || 0;
      acc.buyers += Number(c.buyers) || 0;
      acc.payments += Number(c.payments) || 0;
      acc.revenue_minor += Number(c.revenue_minor) || 0;
      acc.revenue_stars += Number(c.revenue_stars) || 0;
      acc.budget_rub += Number(c.budget_rub) || 0;
    }
    return acc;
  }

  function renderKPIs() {
    const box = $("growth-kpis");
    const s = computeSummary();
    const revStr = fmtRev(s.revenue_minor, s.revenue_stars);
    const netRoi = roiBadge(s.revenue_minor, s.revenue_stars, s.budget_rub);

    const cards = [
      el("div", { class: "kpi-card" },
        el("span", { class: "kpi-label", text: "Переходы по UTM" }),
        el("div", { class: "kpi-val", text: fmtNum(s.clicks) }),
        el("div", { class: "kpi-sub", text: s.campaigns ? `Активных ссылок: ${fmtNum(s.campaigns)}` : "Ссылок пока нет" })),
      el("div", { class: "kpi-card" },
        el("span", { class: "kpi-label", text: "Триалы" }),
        el("div", { class: "kpi-val", text: fmtNum(s.trials) }),
        el("div", { class: "kpi-sub", text: `Конверсия: ${fmtPct(s.trials, s.clicks)} от кликов` })),
      el("div", { class: "kpi-card" },
        el("span", { class: "kpi-label", text: "Оплаты" }),
        el("div", { class: "kpi-val", text: fmtNum(s.buyers) }),
        el("div", { class: "kpi-sub", text: `Платежей: ${fmtNum(s.payments)} · CR ${fmtPct(s.buyers, s.clicks)}` })),
      el("div", { class: "kpi-card" },
        el("span", { class: "kpi-label", text: "Выручка с UTM" }),
        el("div", { class: "kpi-val", text: revStr }),
        el("div", { class: "kpi-sub" },
          s.budget_rub > 0 ? el("span", { text: "Бюджет: " + fmtRub(s.budget_rub) }) : el("span", { text: "Бюджет не указан" }),
          netRoi)),
    ];
    box.replaceChildren(...cards);
  }

  function barPct(val, base) {
    const v = Number(val) || 0;
    const b = Number(base) || 0;
    if (v <= 0 || b <= 0) return 0;
    return Math.max(6, Math.min(100, Math.round((v / b) * 100)));
  }

  function renderList() {
    const box = $("utm-list");
    const countBadge = $("utm-count");
    const searchEl = $("utm-search");
    box.replaceChildren();
    countBadge.textContent = String(campaigns.length);
    if (campaigns.length < 4) {
      searchEl.value = "";
      searchEl.hidden = true;
    } else {
      searchEl.hidden = false;
    }
    lastListFingerprint = listFingerprint();

    if (!campaigns.length) {
      const chips = el("div", { class: "utm-examples" },
        el("span", { class: "muted small", text: "Идеи меток:" }),
        ...EXAMPLE_TAGS.map((ex) => el("button", {
          type: "button",
          class: "chip",
          text: "ad_" + ex.code,
          onclick: () => {
            resetForm();
            $("utm-code").value = ex.code;
            $("utm-name").value = ex.name;
            updateLinkPreview();
            $("utm-name").focus();
          },
        })));
      box.append(el("div", { class: "utm-empty" },
        el("b", { text: "UTM-ссылок пока нет" }),
        el("p", { class: "hint", text: "Создайте первую ссылку выше и разместите её в посте, рекламе или описании канала. Когда новый пользователь без подписки нажмёт «Старт» по ссылке ?start=ad_метка, бот автоматически привяжет переход, триал и все последующие оплаты к этой кампании." }),
        chips));
      return;
    }

    const q = searchEl.hidden ? "" : (searchEl.value || "").trim().toLowerCase();
    const filtered = campaigns.filter((c) => {
      if (!q) return true;
      return ((c.code || "") + " " + (c.name || "") + " " + (c.note || "")).toLowerCase().includes(q);
    });

    if (!filtered.length) {
      box.append(el("p", { class: "empty small", text: "По запросу кампаний не найдено." }));
      return;
    }

    for (const c of filtered) {
      const clicks = Number(c.clicks) || 0;
      const trials = Number(c.trials) || 0;
      const buyers = Number(c.buyers) || 0;
      const payments = Number(c.payments) || 0;
      const budget = Number(c.budget_rub) || 0;
      const revMinor = Number(c.revenue_minor) || 0;
      const revStars = Number(c.revenue_stars) || 0;
      const isSelected = selectedCode === c.code;

      const copyBtn = el("button", {
        type: "button",
        class: "btn tiny primary",
        text: "Копировать ссылку",
        onclick: (ev) => {
          ev.stopPropagation();
          const curUser = botUsername();
          const fullUrl = curUser ? `https://t.me/${curUser}?start=ad_${c.code}` : `?start=ad_${c.code}`;
          copyText(fullUrl, null, curUser ? "Ссылка скопирована" : "Метка скопирована (укажите @username бота)");
        },
      });
      const editBtn = el("button", {
        type: "button",
        class: "btn tiny",
        text: "Изменить",
        onclick: (ev) => {
          ev.stopPropagation();
          startEdit(c);
        },
      });
      const delBtn = el("button", {
        type: "button",
        class: "btn tiny danger",
        text: "Удалить",
        onclick: (ev) => {
          ev.stopPropagation();
          ask(delBtn, `Удалить метку ad_${c.code}?`, async () => {
            if (busy) return;
            busy = true;
            try {
              const r = await rpc("DELETE", "/utm", { code: c.code }, 15000);
              if (r.status === 200 && r.body && typeof r.body === "object") {
                campaigns = Array.isArray(r.body.utm_campaigns) ? r.body.utm_campaigns : campaigns.filter((x) => x.code !== c.code);
                summary = r.body.utm_summary || null;
                if (editingCode === c.code) resetForm();
                if (selectedCode === c.code) selectedCode = "";
                renderKPIs();
                renderList();
                if (isVisible()) syncPreview();
                toast("Метка удалена");
              } else {
                showUtmError(failText(r));
              }
            } finally {
              busy = false;
            }
          }, "Удалить", () => {
            if (lastListFingerprint !== listFingerprint()) renderList();
          });
        },
      });

      const stageClicks = el("div", { class: "utm-stage" },
        el("div", { class: "utm-stage-top" },
          el("span", { class: "muted small", text: "Перешли" }),
          el("span", { class: "utm-stage-val", text: fmtNum(clicks) })),
        el("div", { class: "utm-stage-bar" },
          el("div", { class: "utm-stage-fill", style: `width:${clicks > 0 ? 100 : 0}%` })),
        el("span", { class: "muted small", text: clicks > 0 ? "100% входа" : "Пока нет переходов" }));

      const stageTrials = el("div", { class: "utm-stage" },
        el("div", { class: "utm-stage-top" },
          el("span", { class: "muted small", text: "Триал" }),
          el("span", { class: "utm-stage-val", text: fmtNum(trials) })),
        el("div", { class: "utm-stage-bar" },
          el("div", { class: "utm-stage-fill trial", style: `width:${barPct(trials, clicks)}%` })),
        el("span", { class: "muted small", text: `${fmtPct(trials, clicks)} от кликов` }));

      const stagePaid = el("div", { class: "utm-stage" },
        el("div", { class: "utm-stage-top" },
          el("span", { class: "muted small", text: "Оплатили" }),
          el("span", { class: "utm-stage-val", text: fmtNum(buyers) })),
        el("div", { class: "utm-stage-bar" },
          el("div", { class: "utm-stage-fill paid", style: `width:${barPct(buyers, clicks)}%` })),
        el("span", { class: "muted small", text: `${fmtPct(buyers, clicks)} · платежей: ${fmtNum(payments)}` }));

      const revDisplay = fmtRev(revMinor, revStars);
      const cacText = budget > 0 && buyers > 0 ? fmtRub(budget / buyers) : "—";
      const roi = roiBadge(revMinor, revStars, budget);

      const card = el("div", {
        class: "utm-card" + (isSelected ? " active" : ""),
        tabindex: "0",
        onclick: () => {
          previewMode = "utm";
          selectedCode = c.code;
          renderList();
          syncPreview();
        },
        onkeydown: (ev) => {
          if (ev.target !== ev.currentTarget) return;
          if (ev.key === "Enter" || ev.key === " ") {
            ev.preventDefault();
            previewMode = "utm";
            selectedCode = c.code;
            renderList();
            syncPreview();
          }
        },
      },
        el("div", { class: "row between wrap" },
          el("div", { class: "row wrap", style: "min-width:0" },
            el("b", { text: c.name || c.code }),
            el("code", { text: "ad_" + c.code }),
            c.created_at ? el("span", { class: "muted small", text: fmtDate(c.created_at) }) : null),
          el("div", { class: "row wrap" }, copyBtn, editBtn, delBtn)),
        c.note ? el("p", { class: "muted small", text: c.note }) : null,
        el("div", { class: "utm-funnel" }, stageClicks, stageTrials, stagePaid),
        el("div", { class: "utm-fin" },
          el("span", { class: "utm-fin-item" }, el("span", { class: "muted", text: "Выручка:" }), el("b", { text: revDisplay })),
          el("span", { class: "utm-fin-item" }, el("span", { class: "muted", text: "Бюджет:" }), el("b", { text: budget > 0 ? fmtRub(budget) : "—" })),
          el("span", { class: "utm-fin-item" }, el("span", { class: "muted", text: "CAC:" }), el("b", { text: cacText })),
          roi));
      box.append(card);
    }
  }

  function renderReferralSummary() {
    const ref = (settingsRef && settingsRef.referral) || (view && view.settings && view.settings.referral) || {};
    const sum = (view && view.referral_summary) || {};
    const pill = $("growth-ref-pill");
    const desc = $("growth-ref-desc");
    const stats = $("growth-ref-stats");
    const isBal = ref.reward_mode === "balance";

    if (ref.enabled) {
      pill.className = "pill good";
      pill.textContent = isBal ? "Включена · Баланс" : "Включена · Дни";
      const invReward = isBal
        ? (ref.balance_kind === "percent" ? `${ref.balance_percent ?? 0}% от оплаты` : fmtRub(ref.balance_rub ?? 50))
        : `+${ref.reward_days ?? 7} дн.`;
      const frReward = isBal
        ? (ref.friend_balance_rub > 0 ? ` · другу ${fmtRub(ref.friend_balance_rub)}` : "")
        : (ref.friend_bonus_days > 0 ? ` · другу +${ref.friend_bonus_days} дн.` : "");
      const goalInfo = ref.goal_enabled && ref.goal_target > 0
        ? ` · цель: ${ref.goal_target} др. → ${isBal ? fmtRub(ref.goal_reward_rub || 0) : ("+" + (ref.goal_reward_days || 0) + " дн.")}`
        : "";
      desc.textContent = `Бонус пригласившему: ${invReward}${frReward}${goalInfo}${ref.on_renew ? " · также за продления" : " · за первую оплату"}.`;
    } else {
      pill.className = "pill";
      pill.textContent = "Выключена";
      desc.textContent = "Реферальная программа выключена. Включите её на системном экране «Пригласить друга», чтобы подписчики приводили друзей за бонусные дни или баланс.";
    }

    const earnedParts = [];
    if (sum.earned_days) earnedParts.push(`${fmtNum(sum.earned_days)} дн.`);
    if (sum.earned_minor) earnedParts.push(fmtRubFromMinor(sum.earned_minor));
    const earnedText = earnedParts.length ? earnedParts.join(" · ") : (isBal ? "0 ₽" : "0 дн.");

    const invited = Number(sum.invited) || 0;
    const paid = Number(sum.paid) || 0;
    const paidSub = invited > 0 ? ` (${fmtPct(paid, invited)})` : "";

    const items = [
      ["Приглашают", fmtNum(sum.inviters)],
      ["Перешли", fmtNum(invited)],
      ["Оплатили", fmtNum(paid) + paidSub],
      ["Начислено", earnedText],
    ];
    if (sum.goal_awards > 0) {
      items.push(["Целей", fmtNum(sum.goal_awards)]);
    }
    stats.replaceChildren(...items.map(([lbl, val]) =>
      el("div", { class: "ref-stat" },
        el("div", { class: "muted small", text: lbl }),
        el("div", { class: "ref-stat-val", text: val }))));
  }

  function ensureSurvey() {
    if (!settingsRef) return null;
    if (!settingsRef.survey) {
      settingsRef.survey = {
        enabled: false,
        delay_hours: 48,
        tariffs: [],
        question: "Привет, {first_name}! 👋\n\nПробный доступ в **{brand}** закончился пару дней назад. Подскажи в 1 клик, почему решил не продлевать? Это очень поможет сделать сервис лучше 🙏",
        options: [
          { id: "price", label: "💸 Дороговато", reply: "Спасибо за честный ответ 🙏", action: "buy" },
          { id: "setup", label: "⚙️ Не получилось настроить", reply: "Запусти диагностику или напиши в поддержку 💜", action: "diagnose" },
          { id: "speed", label: "🐢 Скорость или стабильность", reply: "Напиши в поддержку, проверим маршрут!", action: "support" },
          { id: "later", label: "⏳ Пока просто тестировал", reply: "Если VPN понадобится позже — бот всегда под рукой ✨", action: "menu" },
        ],
        alert_admin: false,
      };
    }
    if (!Array.isArray(settingsRef.survey.options)) settingsRef.survey.options = [];
    return settingsRef.survey;
  }

  function syncSurveyPreview() {
    const sv = ensureSurvey();
    if (!sv) return;
    const rows = (sv.options || []).map((o) => [{ label: o.label || o.id || "Вариант", do: "noop" }]);
    setLivePreview({
      subtitle: `Опрос после триала · +${sv.delay_hours || 48} ч`,
      tip: "Так подписчик увидит 4-кнопочный опрос после окончания пробного периода.",
      text: sv.question || "",
      rows,
      media: null,
      sim: { status: "expired", subs: "one", tariff: "Пробный", sample: true },
    });
  }

  function renderSurvey(forceEditor = false) {
    const sv = ensureSurvey();
    if (!sv) return;
    const sum = (view && view.survey_summary) || { sent: 0, answered: 0, options: [], recent: [] };

    const pill = $("survey-pill");
    pill.className = "pill" + (sv.enabled ? " good" : "");
    pill.textContent = sv.enabled ? `Включён · +${sv.delay_hours || 48} ч` : "Выключен";

    $("survey-enabled").checked = !!sv.enabled;
    if (document.activeElement !== $("survey-delay")) {
      $("survey-delay").value = String(sv.delay_hours || 48);
    }
    $("survey-alert").checked = !!sv.alert_admin;
    if (document.activeElement !== $("survey-question")) {
      $("survey-question").value = sv.question || "";
    }

    const delayPresets = $("survey-delay-presets");
    delayPresets.replaceChildren(...[[24, "24 ч"], [48, "48 ч"], [72, "72 ч"]].map(([h, lbl]) =>
      el("button", {
        type: "button",
        class: "btn tiny",
        text: lbl,
        onclick: () => {
          sv.delay_hours = h;
          $("survey-delay").value = String(h);
          onSettingsDirty();
          renderSurvey();
          if (previewMode === "survey" && isVisible()) syncSurveyPreview();
        },
      })));

    const tarBox = $("survey-tariffs");
    tarBox.replaceChildren(tariffChips(sv.tariffs || [], (view && view.tariffs) || [], (sel) => {
      sv.tariffs = sel;
      onSettingsDirty();
    }));

    const sent = Number(sum.sent) || 0;
    const answered = Number(sum.answered) || 0;
    const rate = fmtPct(answered, sent);
    $("survey-stats").replaceChildren(
      ...[["Отправлено", fmtNum(sent)], ["Ответили", fmtNum(answered)], ["Отклик", rate]].map(([lbl, val]) =>
        el("div", { class: "ref-stat" },
          el("div", { class: "muted small", text: lbl }),
          el("div", { class: "ref-stat-val", text: val }))));

    const barsBox = $("survey-bars");
    barsBox.replaceChildren();
    const statOpts = Array.isArray(sum.options) && sum.options.length ? sum.options : (sv.options || []).map((o) => ({ id: o.id, label: o.label, count: 0 }));
    for (const st of statOpts) {
      const cnt = Number(st.count) || 0;
      const pct = answered > 0 ? Math.round((cnt / answered) * 100) : 0;
      barsBox.append(el("div", { class: "survey-bar-row" },
        el("div", { class: "survey-bar-head" },
          el("span", { text: st.label || st.id }),
          el("span", { class: "muted", text: `${fmtNum(cnt)} (${pct}%)` })),
        el("div", { class: "survey-bar-track" },
          el("div", { class: "survey-bar-fill", style: `width:${cnt > 0 ? Math.max(4, pct) : 0}%` }))));
    }

    const recentBox = $("survey-recent");
    recentBox.replaceChildren();
    const recent = Array.isArray(sum.recent) ? sum.recent : [];
    if (recent.length) {
      recentBox.append(el("details", {},
        el("summary", { class: "small muted", text: `Последние ответы (${recent.length})` }),
        el("div", { class: "stack gap-top-sm" }, ...recent.slice(0, 10).map((r) =>
          el("div", { class: "row between wrap small" },
            el("span", {}, el("b", { text: r.name || ("ID " + r.tg_id) }), el("span", { class: "muted", text: " → " }), el("span", { text: r.label || r.option_id })),
            el("span", { class: "muted", text: ago(r.at) }))))));
    }

    const optBox = $("survey-options");
    const opts = sv.options || [];
    $("survey-opt-add").disabled = opts.length >= 6;
    if (!forceEditor && optBox.childElementCount > 0 && optBox.contains(document.activeElement)) {
      return;
    }
    optBox.replaceChildren();
    opts.forEach((o, idx) => {
      const lblIn = el("input", { type: "text", maxlength: "48", value: o.label || "", placeholder: "Текст кнопки (до 48 симв.)" });
      lblIn.oninput = () => {
        o.label = lblIn.value;
        onSettingsDirty();
        if (previewMode === "survey" && isVisible()) syncSurveyPreview();
      };

      const actSel = el("select");
      for (const [val, txt] of SURVEY_ACTIONS) actSel.append(el("option", { value: val, text: txt }));
      actSel.value = o.action || "";
      actSel.onchange = () => { o.action = actSel.value; onSettingsDirty(); };

      const replyIn = el("textarea", { rows: "2", maxlength: "1500", placeholder: "Ответ после нажатия (Markdown)" });
      replyIn.value = o.reply || "";
      replyIn.oninput = () => { o.reply = replyIn.value; onSettingsDirty(); };

      const rmBtn = opts.length > 2 ? el("button", {
        type: "button",
        class: "btn tiny danger",
        text: "Убрать",
        onclick: () => {
          opts.splice(idx, 1);
          onSettingsDirty();
          renderSurvey(true);
          if (previewMode === "survey" && isVisible()) syncSurveyPreview();
        },
      }) : null;

      optBox.append(el("div", { class: "survey-opt-card" },
        el("div", { class: "row between wrap" },
          el("div", { class: "row wrap" }, el("b", { class: "small", text: `Кнопка #${idx + 1}` }), el("code", { class: "small muted", text: o.id })),
          rmBtn),
        el("div", { class: "grid-2" },
          el("div", { class: "field" }, el("label", { class: "small", text: "Подпись кнопки" }), lblIn),
          el("div", { class: "field" }, el("label", { class: "small", text: "Кнопка в ответном сообщении" }), actSel)),
        el("div", { class: "field" }, el("label", { class: "small", text: "Ответ на этот выбор" }), replyIn)));
    });
  }

  function resolveWelcomeScreen() {
    const menu = K.getMenu ? K.getMenu() : (view && view.menu);
    const screens = (menu && menu.screens) || [];
    const pick = (id) => id && screens.find((s) => s.id === id);
    const sc = pick(menu && menu.welcome) || pick(menu && menu.main) || screens[0];
    if (sc && ((sc.text && sc.text.trim()) || (sc.rows && sc.rows.length))) {
      return { text: sc.text || "", rows: sc.rows || [], media: attachment(sc) };
    }
    const starter = view && view.starter_menu && view.starter_menu.screens;
    if (starter && starter.length) {
      const s0 = starter.find((s) => s.id === view.starter_menu.welcome) || starter[0];
      return { text: s0.text || "", rows: s0.rows || [], media: attachment(s0) };
    }
    const brand = (view && view.brand) || "Мой VPN";
    return {
      text: `Привет, {first_name}! 👋\n\nДобро пожаловать в **${brand}** — быстрый и стабильный VPN.\nВыберите действие ниже:`,
      rows: [
        [{ label: "⚡ Подключить VPN", style: "primary", do: "buy" }],
        [{ label: "🎁 Попробовать бесплатно", style: "success", do: "trial" }],
      ],
      media: null,
    };
  }

  function syncPreview() {
    if (previewMode === "survey") {
      syncSurveyPreview();
      return;
    }
    const active = campaigns.find((c) => c.code === selectedCode) || campaigns[0] || null;
    const welcome = resolveWelcomeScreen();
    const codeLabel = active ? `ad_${active.code}` : "ad_post_ny";
    const subTitle = active
      ? `Заход по ссылке · ${active.name || codeLabel}`
      : "Как зайдёт пользователь по UTM";
    const tip = active
      ? `Переход по /start ${codeLabel} откроет первый экран и запишет клик, триал и оплаты в кампанию.`
      : "Нажмите на любую кампанию в списке, чтобы проверить точку входа пользователя.";
    setLivePreview({
      subtitle: subTitle,
      tip,
      text: welcome.text,
      rows: welcome.rows,
      media: welcome.media,
      sim: { status: "none", subs: "", tariff: "", sample: true },
    });
  }

  async function saveCampaign() {
    if (busy) return;
    const code = cleanSlug($("utm-code").value);
    const name = $("utm-name").value.trim();
    const note = $("utm-note").value.trim();
    const budgetRaw = $("utm-budget").value.trim();

    if (!code || !SLUG_RE.test(code)) {
      showUtmError("Метка — от 2 до 32 символов: строчные латинские буквы, цифры, «_» или «-» (начинается с буквы или цифры).", "code");
      $("utm-code").focus();
      return;
    }
    let budgetRub = 0;
    if (budgetRaw !== "") {
      const parsedBudget = Number(budgetRaw);
      if (!Number.isFinite(parsedBudget) || parsedBudget < 0) {
        showUtmError("Бюджет не может быть отрицательным.", "budget_rub");
        $("utm-budget").focus();
        return;
      }
      budgetRub = Math.trunc(parsedBudget);
    }
    showUtmError("");
    busy = true;
    $("utm-save").disabled = true;
    try {
      const r = await rpc("POST", "/utm", {
        code,
        name: name || code,
        note,
        budget_rub: budgetRub,
      }, 15000);
      if (r.status === 200 && r.body && typeof r.body === "object") {
        campaigns = Array.isArray(r.body.utm_campaigns) ? r.body.utm_campaigns : campaigns;
        summary = r.body.utm_summary || null;
        selectedCode = code;
        const wasEdit = Boolean(editingCode);
        resetForm();
        renderKPIs();
        renderList();
        if (isVisible()) syncPreview();
        toast(wasEdit ? "Кампания обновлена" : "UTM-ссылка создана");
      } else {
        showUtmError(failText(r), (r.body && r.body.field) || "");
      }
    } finally {
      busy = false;
      $("utm-save").disabled = false;
    }
  }

  function init(openRefCb, dirtyCb) {
    if (openRefCb) onOpenReferral = openRefCb;
    if (dirtyCb) onSettingsDirty = dirtyCb;

    $("utm-code").oninput = () => {
      previewMode = "utm";
      showUtmError("");
      updateLinkPreview();
    };
    $("utm-code").onkeydown = (ev) => {
      if (ev.key === "Enter") { ev.preventDefault(); saveCampaign(); }
    };
    $("utm-name").onkeydown = (ev) => {
      if (ev.key === "Enter") { ev.preventDefault(); saveCampaign(); }
    };
    $("utm-budget").oninput = () => showUtmError("");
    $("utm-preview-copy").onclick = () => {
      const code = cleanSlug($("utm-code").value);
      if (code) copyText(buildLink(code), null, "Ссылка скопирована");
    };
    $("utm-save").onclick = saveCampaign;
    $("utm-cancel").onclick = resetForm;
    $("utm-search").oninput = renderList;
    $("growth-open-ref").onclick = () => onOpenReferral();
    $("utm-goto-ref-username").onclick = () => onOpenReferral();

    $("survey-enabled").onchange = () => {
      const sv = ensureSurvey();
      if (!sv) return;
      sv.enabled = $("survey-enabled").checked;
      onSettingsDirty();
      renderSurvey();
    };
    $("survey-delay").oninput = () => {
      const sv = ensureSurvey();
      if (!sv) return;
      sv.delay_hours = Math.max(1, Math.min(720, Math.trunc(Number($("survey-delay").value) || 48)));
      onSettingsDirty();
      if (previewMode === "survey" && isVisible()) syncSurveyPreview();
    };
    $("survey-alert").onchange = () => {
      const sv = ensureSurvey();
      if (!sv) return;
      sv.alert_admin = $("survey-alert").checked;
      onSettingsDirty();
    };
    $("survey-question").oninput = () => {
      const sv = ensureSurvey();
      if (!sv) return;
      sv.question = $("survey-question").value;
      previewMode = "survey";
      onSettingsDirty();
      if (isVisible()) syncSurveyPreview();
    };
    $("survey-preview-btn").onclick = () => {
      previewMode = "survey";
      syncSurveyPreview();
    };
    $("survey-opt-add").onclick = () => {
      const sv = ensureSurvey();
      if (!sv || sv.options.length >= 6) return;
      const used = new Set(sv.options.map((o) => o.id));
      let n = sv.options.length + 1;
      while (used.has("opt" + n)) n++;
      sv.options.push({ id: "opt" + n, label: "Другая причина", reply: "Спасибо за обратную связь 🙏", action: "menu" });
      onSettingsDirty();
      renderSurvey();
      if (previewMode === "survey" && isVisible()) syncSurveyPreview();
    };
    $("survey-reset").onclick = () => {
      ask($("survey-reset"), "Сбросить счётчики и список последних ответов опроса?", async () => {
        const r = await rpc("POST", "/survey/reset", {}, 15000);
        if (r.status === 200 && r.body && r.body.survey_summary) {
          if (view) view.survey_summary = r.body.survey_summary;
          renderSurvey();
          toast("Статистика опроса сброшена");
        } else {
          K.showError(failText(r));
        }
      }, "Сбросить");
    };

    updateLinkPreview();
  }

  function applyView(v, s) {
    view = v || view;
    if (s) settingsRef = s;
    else if (v && v.settings) settingsRef = v.settings;
    if (v && Array.isArray(v.utm_campaigns)) campaigns = v.utm_campaigns;
    if (v && v.utm_summary !== undefined) summary = v.utm_summary;
    if (selectedCode && !campaigns.some((c) => c.code === selectedCode)) {
      selectedCode = "";
    }
    if (editingCode && !campaigns.some((c) => c.code === editingCode)) {
      resetForm();
    }
    updateLinkPreview();
    renderKPIs();
    const fp = listFingerprint();
    const askOpen = Boolean($("utm-list")?.querySelector(".ask-box"));
    if (fp !== lastListFingerprint && !askOpen) {
      renderList();
    }
    renderReferralSummary();
    renderSurvey();
    if (isVisible()) syncPreview();
  }

  function syncSettings(s) {
    settingsRef = s;
    updateLinkPreview();
    renderReferralSummary();
    renderSurvey();
  }

  return { init, applyView, syncSettings, syncPreview };
})();
