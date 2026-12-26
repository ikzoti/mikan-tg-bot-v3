// Tab: Growth & UTM Hub (UTM Campaigns Funnel, ROI/CAC Analytics, and Referral Program Summary).
"use strict";

window.GrowthTab = (() => {
  const { $, el, rpc, failText, toast, copyText, ask, attachment, setLivePreview } = K;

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
  let onOpenReferral = () => {};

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
          selectedCode = c.code;
          renderList();
          syncPreview();
        },
        onkeydown: (ev) => {
          if (ev.target !== ev.currentTarget) return;
          if (ev.key === "Enter" || ev.key === " ") {
            ev.preventDefault();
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
        ? (ref.balance_kind === "percent" ? `${ref.balance_percent || 15}% от оплаты` : fmtRub(ref.balance_rub ?? 50))
        : `+${ref.reward_days ?? 7} дн.`;
      const frReward = isBal
        ? (ref.friend_balance_rub > 0 ? ` · другу ${fmtRub(ref.friend_balance_rub)}` : "")
        : (ref.friend_bonus_days > 0 ? ` · другу +${ref.friend_bonus_days} дн.` : "");
      desc.textContent = `Бонус пригласившему: ${invReward}${frReward}${ref.on_renew ? " · также за продления" : " · за первую оплату"}.`;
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
    stats.replaceChildren(...items.map(([lbl, val]) =>
      el("div", { class: "ref-stat" },
        el("div", { class: "muted small", text: lbl }),
        el("div", { class: "ref-stat-val", text: val }))));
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

  function init(openRefCb) {
    if (openRefCb) onOpenReferral = openRefCb;

    $("utm-code").oninput = () => {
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
    if (isVisible()) syncPreview();
  }

  function syncSettings(s) {
    settingsRef = s;
    updateLinkPreview();
    renderReferralSummary();
  }

  return { init, applyView, syncSettings, syncPreview };
})();
