(function () {
  "use strict";

  const CATEGORY_META = {
    "ops-incident": {
      label: "OPS INCIDENT",
      chip: "Ops Incidents",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="3 12 7 12 10 5 14 19 17 12 21 12"></polyline></svg>'
    },
    "sql-correctness": {
      label: "SQL CORRECTNESS",
      chip: "SQL Correctness",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3l7 3v5c0 4.5-3 8.2-7 10-4-1.8-7-5.5-7-10V6l7-3z"></path></svg>'
    },
    "connection-pooling": {
      label: "CONNECTION POOLING",
      chip: "Connection Pooling",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="4" y="4" width="16" height="4" rx="1"></rect><rect x="4" y="10" width="16" height="4" rx="1"></rect><rect x="4" y="16" width="16" height="4" rx="1"></rect></svg>'
    }
  };

  const CATEGORY_ORDER = ["ops-incident", "sql-correctness", "connection-pooling"];
  // Лимит вкладок общий: вкладка сценария плюс диагностические. Фон — это
  // состояние тех же вкладок, поэтому отдельного лимита у него нет.
  const MAX_TABS = 10;
  const TABS_KEY = "walrus.term.tabs";

  const state = {
    scenarios: [],
    categories: [],
    counts: {},
    allTotal: 0,
    category: "all",
    query: "",
    card: null,
    selectedID: null,
    revealed: 0,
    active: false,
    activeScenario: null,
    hadSession: false,
    runStarting: false,
    cancelling: false,
    autoRunTabFor: null,
    health: { healthy: false, nodes: [] },
  };

  const el = {
    railEyebrow: document.getElementById("rail-eyebrow"),
    railCount: document.getElementById("rail-count"),
    railSummary: document.getElementById("rail-summary"),
    search: document.getElementById("search-input"),
    chips: document.getElementById("chips-row"),
    scenarioList: document.getElementById("scenario-list"),
    nodePills: document.getElementById("node-pills"),
    connStatus: document.getElementById("conn-status"),
    brand: document.getElementById("brand-home"),

    detailIndex: document.getElementById("detail-index"),
    detailCatPill: document.getElementById("detail-cat-pill"),
    detailTitle: document.getElementById("detail-title"),
    detailDesc: document.getElementById("detail-desc"),
    aboutIndex: document.getElementById("about-index"),
    detailSessionChip: document.getElementById("detail-session-chip"),
    runBtn: document.getElementById("run-scenario-btn"),
    runLabel: document.getElementById("run-scenario-label"),
    copyCli: document.getElementById("copy-cli-btn"),
    copyCliLabel: document.getElementById("copy-cli-label"),

    metaBest: document.getElementById("meta-best"),
    metaHints: document.getElementById("meta-hints"),
    metaCategory: document.getElementById("meta-category"),
    metaHealth: document.getElementById("meta-health"),

    hintsCounter: document.getElementById("hints-counter"),
    hintList: document.getElementById("hint-list"),
    pbBest: document.getElementById("pb-best"),
    pbHints: document.getElementById("pb-hints"),
    pbCmd: document.getElementById("pb-cli-cmd"),
    pbCopy: document.getElementById("pb-copy-btn"),

    sessionState: document.getElementById("session-state"),
    sessionText: document.getElementById("session-text"),
    sessionOpen: document.getElementById("session-open"),

    terminalPanel: document.getElementById("terminal-panel"),
    termTabs: document.getElementById("term-tabs"),
    termNew: document.getElementById("term-new"),
    termBody: document.getElementById("terminal-body"),
    termEmpty: document.getElementById("term-empty"),
    termEmptyText: document.getElementById("term-empty-text"),
    termEmptyNew: document.getElementById("term-empty-new"),
    termOnline: document.getElementById("term-online"),
    termEngine: document.getElementById("term-engine"),

    trafficClose: document.getElementById("traffic-close"),
    trafficMinimize: document.getElementById("traffic-minimize"),
    trafficFullscreen: document.getElementById("traffic-fullscreen"),

    bgBar: document.getElementById("bg-bar"),
    bgToggle: document.getElementById("bg-toggle"),
    bgCount: document.getElementById("bg-count"),
    bgLimit: document.getElementById("bg-limit"),
    bgList: document.getElementById("bg-list"),

    btnHint: document.getElementById("term-btn-hint"),
    btnDone: document.getElementById("term-btn-done"),
    btnGiveup: document.getElementById("term-btn-giveup"),

    toast: document.getElementById("toast"),
  };

  // ── helpers ────────────────────────────────────────────────────────────
  function api(path, options) {
    const init = Object.assign({ headers: { Accept: "application/json" } }, options || {});
    return fetch(path, init).then(async (resp) => {
      let body = null;
      try {
        body = await resp.json();
      } catch (_) {
        /* not json */
      }
      if (!resp.ok) {
        const message = body && body.error ? body.error : "HTTP " + resp.status;
        const err = new Error(message);
        err.status = resp.status;
        throw err;
      }
      return body;
    });
  }

  function escapeHtml(value) {
    return String(value == null ? "" : value)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;")
      .replace(/'/g, "&#39;");
  }

  function pad(n) {
    return String(n).padStart(3, "0");
  }

  function plural(n, forms) {
    const abs = Math.abs(n) % 100;
    const last = abs % 10;
    if (abs > 10 && abs < 20) return forms[2];
    if (last > 1 && last < 5) return forms[1];
    if (last === 1) return forms[0];
    return forms[2];
  }

  function formatSeconds(total) {
    const s = Math.max(0, Number(total) || 0);
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const sec = s % 60;
    if (h > 0) {
      return h + ":" + String(m).padStart(2, "0") + ":" + String(sec).padStart(2, "0");
    }
    return String(m).padStart(2, "0") + ":" + String(sec).padStart(2, "0");
  }

  function categoryMeta(cat) {
    if (CATEGORY_META[cat]) return CATEGORY_META[cat];
    const label = (cat || "без категории").toUpperCase();
    return {
      label: label,
      chip: cat || "Без категории",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="8"></circle></svg>',
    };
  }

  function sortedCategories() {
    const known = CATEGORY_ORDER.filter((c) => state.categories.indexOf(c) >= 0);
    const extra = state.categories.filter((c) => CATEGORY_ORDER.indexOf(c) < 0).sort();
    return known.concat(extra);
  }

  let toastTimer = null;
  function toast(message) {
    el.toast.textContent = message;
    el.toast.classList.add("show");
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.toast.classList.remove("show"), 3600);
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(
        () => toast("Скопировано: " + text),
        () => fallbackCopy(text)
      );
      return;
    }
    fallbackCopy(text);
  }

  function fallbackCopy(text) {
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.style.position = "fixed";
    area.style.opacity = "0";
    document.body.appendChild(area);
    area.select();
    try {
      document.execCommand("copy");
      toast("Скопировано: " + text);
    } catch (_) {
      toast("Не удалось скопировать");
    }
    document.body.removeChild(area);
  }

  // ── catalog ────────────────────────────────────────────────────────────
  let catalogTimer = null;
  function scheduleCatalog() {
    clearTimeout(catalogTimer);
    catalogTimer = setTimeout(loadCatalog, 220);
  }

  function loadCatalog() {
    const params = new URLSearchParams();
    if (state.query) params.set("q", state.query);
    if (state.category && state.category !== "all") params.set("category", state.category);
    return api("/api/scenarios?" + params.toString())
      .then((data) => {
        state.scenarios = data.items || [];
        state.categories = data.categories || [];
        state.counts = data.category_counts || {};
        state.allTotal = Object.keys(state.counts).reduce((sum, key) => sum + (state.counts[key] || 0), 0);
        if (!state.allTotal) state.allTotal = data.total || 0;
        renderCategories();
        renderStats();
        renderScenarioList();
      })
      .catch((err) => {
        el.scenarioList.innerHTML =
          '<div class="rail-empty">Не удалось загрузить сценарии: ' + escapeHtml(err.message) + "</div>";
      });
  }

  function renderStats() {
    el.railEyebrow.textContent = "CHAOS ENGINEERING";
    el.railCount.textContent = state.allTotal + " шт.";
    el.railSummary.textContent =
      state.allTotal + " " + plural(state.allTotal, ["сценарий", "сценария", "сценариев"]) +
      " · " + state.categories.length + " " +
      plural(state.categories.length, ["категория", "категории", "категорий"]);
  }

  function renderCategories() {
    const items = [{ value: "all", label: "Все", count: state.allTotal }];
    sortedCategories().forEach((cat) => {
      const meta = categoryMeta(cat);
      items.push({ value: cat, label: meta.chip, count: state.counts[cat] || 0 });
    });
    el.chips.innerHTML = items
      .map((item) => {
        const active = state.category === item.value;
        return (
          '<button type="button" class="chip' +
          (active ? " active" : "") +
          '" data-cat="' +
          escapeHtml(item.value) +
          '" role="tab" aria-selected="' +
          (active ? "true" : "false") +
          '"><span>' +
          escapeHtml(item.label) +
          '</span><span class="chip-count">' +
          item.count +
          "</span></button>"
        );
      })
      .join("");
  }

  function sortedScenarios() {
    return state.scenarios.slice().sort((a, b) => {
      const byTitle = String(a.title || "").localeCompare(String(b.title || ""), "ru", { sensitivity: "base" });
      return byTitle !== 0 ? byTitle : a.id - b.id;
    });
  }

  function renderScenarioList() {
    if (!state.scenarios.length) {
      el.scenarioList.innerHTML =
        '<div class="rail-empty">Ничего не найдено. Измените запрос или категорию.</div>';
      return;
    }
    el.scenarioList.innerHTML = sortedScenarios()
      .map((sc) => {
        const selected = state.selectedID === sc.id ? " selected" : "";
        const best = sc.best_time ? formatSeconds(sc.best_time.seconds) : "—";
        const bestClass = sc.best_time ? "" : " empty";
        return (
          '<button type="button" class="scenario-row' +
          selected +
          '" data-id="' +
          sc.id +
          '" aria-label="Открыть сценарий ' +
          escapeHtml(sc.title) +
          '">' +
          '<span class="row-main">' +
          '<span class="row-title">' + escapeHtml(sc.title) + "</span>" +
          '<span class="row-desc">' + escapeHtml(sc.description) + "</span>" +
          "</span>" +
          '<span class="row-meta">' +
          '<span class="row-id">#' + pad(sc.id) + "</span>" +
          '<span class="row-best' + bestClass + '">' + best + "</span>" +
          "</span>" +
          "</button>"
        );
      })
      .join("");
  }

  // ── scenario card ──────────────────────────────────────────────────────
  let openToken = 0;

  function openScenario(id) {
    const token = ++openToken;
    return api("/api/scenarios/" + encodeURIComponent(id))
      .then((card) => {
        if (token !== openToken) return;
        state.card = card;
        state.selectedID = card.id;
        state.revealed = 0;
        renderScenario();
        renderScenarioList();
        renderHints();
        updateSessionControls();
      })
      .catch((err) => {
        if (token !== openToken) return;
        toast("Не удалось открыть сценарий: " + err.message);
      });
  }

  function renderScenario() {
    const card = state.card;
    if (!card) {
      el.detailIndex.textContent = "#---";
      el.aboutIndex.textContent = "#---";
      el.detailCatPill.textContent = "—";
      el.detailTitle.textContent = "Выберите сценарий";
      el.detailDesc.textContent =
        "Слева — список сценариев. Выберите инцидент, чтобы увидеть описание, подсказки и запустить его в терминале.";
      el.metaBest.textContent = "—";
      el.metaHints.textContent = "0 / 0";
      el.metaCategory.textContent = "—";
      el.pbBest.textContent = "—";
      el.pbHints.textContent = "—";
      el.pbCmd.textContent = "walrus run —";
      el.copyCli.disabled = true;
      el.pbCopy.disabled = true;
      el.runBtn.disabled = true;
      renderHints();
      updateSessionControls();
      return;
    }

    const meta = categoryMeta(card.category);
    el.detailIndex.textContent = "#" + pad(card.id);
    el.aboutIndex.textContent = "#" + pad(card.id);
    el.detailCatPill.innerHTML = meta.icon + "<span>" + escapeHtml(meta.label) + "</span>";
    el.detailTitle.textContent = card.title;
    el.detailDesc.textContent = card.description;
    el.metaCategory.textContent = meta.chip;
    el.metaHealth.textContent = healthText();
    el.metaHealth.className = "meta-item-val " + healthClass();

    const best = card.best_time ? formatSeconds(card.best_time.seconds) : "—";
    el.metaBest.textContent = best;
    el.pbBest.textContent = best;
    el.pbHints.textContent = card.best_time
      ? card.best_time.hints_used + " / " + card.hints.length
      : "— / " + card.hints.length;
    el.pbCmd.textContent = "walrus run " + card.id;
    el.copyCli.disabled = false;
    el.pbCopy.disabled = false;
    renderHintsCounter();
    updateSessionControls();
  }

  function renderHintsCounter() {
    const total = state.card ? state.card.hints.length : 0;
    const revealed = Math.min(state.revealed, total);
    el.hintsCounter.textContent = revealed + " / " + total;
    el.metaHints.textContent = revealed + " / " + total;
  }

  function renderHints() {
    const hints = state.card ? state.card.hints : [];
    const total = hints.length;
    const revealed = Math.min(state.revealed, total);
    renderHintsCounter();

    if (!state.card) {
      el.hintList.innerHTML =
        '<p class="panel-empty">Выберите сценарий, чтобы увидеть подсказки.</p>';
      return;
    }
    if (!total) {
      el.hintList.innerHTML =
        '<p class="panel-empty">У этого сценария нет подсказок.</p>';
      return;
    }

    el.hintList.innerHTML = hints
      .map((text, idx) => {
        const num = String(idx + 1).padStart(2, "0");
        if (idx < revealed) {
          return (
            '<div class="hint-row"><span class="hint-num">' +
            num +
            '</span><div class="hint-text">' +
            escapeHtml(text) +
            "</div></div>"
          );
        }
        const next = idx === revealed;
        return (
          '<div class="hint-row masked"><span class="hint-num">' +
          num +
          '</span><div class="hint-masked-body"><div class="hint-bars" aria-hidden="true"><div class="hint-bar"></div><div class="hint-bar short"></div></div><span class="hint-hidden-label">Скрыто</span><button type="button" class="btn-reveal" data-reveal-idx="' +
          idx +
          '"' +
          (next ? "" : " disabled") +
          '><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6z"></path><circle cx="12" cy="12" r="2.5"></circle></svg><span>Показать</span></button></div></div>'
        );
      })
      .join("");
  }

  // ── health ─────────────────────────────────────────────────────────────
  function nodeIsHealthy(node) {
    const s = String(node.state || "").toLowerCase();
    return s === "running" || s === "streaming";
  }

  function healthText() {
    if (state.health && state.health.healthy) return "healthy";
    const nodes = (state.health && state.health.nodes) || [];
    return nodes.length ? "деградация" : "недоступен";
  }

  function healthClass() {
    if (state.health && state.health.healthy) return "healthy";
    const nodes = (state.health && state.health.nodes) || [];
    return nodes.length ? "warn" : "danger";
  }

  function renderHealth(data) {
    state.health = data || { healthy: false, nodes: [] };
    const nodes = state.health.nodes || [];
    const fallback = [
      { name: "pg1", role: "—", state: "" },
      { name: "pg2", role: "—", state: "" },
      { name: "pg3", role: "—", state: "" },
    ];
    const shown = nodes.length ? nodes : fallback;
    el.nodePills.innerHTML = shown
      .map((node) => {
        const ok = nodeIsHealthy(node);
        const dot = ok ? "dot-healthy" : "dot-warn";
        const title =
          node.name +
          (node.host && node.host !== node.name ? " (" + node.host + ")" : "") +
          ": " +
          (node.role || "—") +
          " / " +
          (node.state || "—") +
          (node.lag_mb != null ? " · lag " + node.lag_mb + " MB" : "");
        return (
          '<div class="node-pill" title="' +
          escapeHtml(title) +
          '"><span class="dot ' +
          dot +
          '" aria-hidden="true"></span><span class="node-name">' +
          escapeHtml(node.name) +
          '</span><span class="node-role">' +
          escapeHtml(node.role || "—") +
          "</span></div>"
        );
      })
      .join("");

    if (el.metaHealth) {
      el.metaHealth.textContent = healthText();
      el.metaHealth.className = "meta-item-val " + healthClass();
    }
  }

  function loadHealth() {
    return fetch("/api/cluster/health", { headers: { Accept: "application/json" } })
      .then((resp) => resp.json().then((body) => ({ ok: resp.ok, body: body })))
      .then((result) => renderHealth(result.body || { healthy: false, nodes: [] }))
      .catch(() => renderHealth({ healthy: false, nodes: [] }));
  }

  // ── terminal sessions ──────────────────────────────────────────────────
  const tabs = [];
  let activeTab = null;
  let shellSeq = 0;
  let bgExpanded = false;
  let dragTabID = null;

  function wsURL(path) {
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    return proto + "//" + location.host + path;
  }

  function b64ToBytes(data) {
    const bin = atob(data);
    const out = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i += 1) out[i] = bin.charCodeAt(i);
    return out;
  }

  function findTab(id) {
    return tabs.find((t) => t.id === id) || null;
  }

  function visibleTabs() {
    return tabs.filter((t) => !t.minimized);
  }

  function backgroundTabs() {
    return tabs.filter((t) => t.minimized);
  }

  // moveTab переставляет вкладку в общем массиве tabs: именно он задаёт
  // порядок кнопок в шапке. Фоновые вкладки сохраняют относительные позиции.
  function moveTab(draggedID, targetID, after) {
    const from = tabs.findIndex((t) => t.id === draggedID);
    if (from < 0) return;
    const [moved] = tabs.splice(from, 1);
    const to = tabs.findIndex((t) => t.id === targetID);
    if (to < 0) {
      tabs.push(moved);
      return;
    }
    tabs.splice(after ? to + 1 : to, 0, moved);
  }

  function runTab() {
    return tabs.find((t) => t.kind === "run") || null;
  }

  function runTabLabel() {
    if (state.activeScenario) {
      return "#" + pad(state.activeScenario.id) + " " + state.activeScenario.title;
    }
    return "сценарий";
  }

  function shellTabLabel(tab) {
    const suffix = tab.status === "exited" ? " · exit" : tab.status === "error" ? " · ошибка" : "";
    return "диагностика " + tab.seq + suffix;
  }

  function writeTab(tab, text) {
    if (tab.term) {
      tab.term.write(text);
      return;
    }
    if (tab.fallbackPre) {
      tab.fallbackPre.textContent += String(text).replace(/\x1b\[[0-9;?]*[A-Za-z]/g, "");
      tab.fallbackPre.scrollTop = tab.fallbackPre.scrollHeight;
    }
  }

  function writeTabBytes(tab, bytes) {
    if (tab.term) {
      tab.term.write(bytes);
    } else if (tab.fallbackPre) {
      let text = "";
      for (let i = 0; i < bytes.length; i += 1) text += String.fromCharCode(bytes[i]);
      tab.fallbackPre.textContent += text;
      tab.fallbackPre.scrollTop = tab.fallbackPre.scrollHeight;
    }
  }

  function makeTab(kind, savedSeq) {
    const seq = kind === "shell" ? (savedSeq > 0 ? savedSeq : ++shellSeq) : 0;
    if (kind === "shell" && seq > shellSeq) shellSeq = seq;
    const id = kind === "run" ? "run" : "shell-" + seq;
    const view = document.createElement("div");
    view.className = "term-view";
    const host = document.createElement("div");
    host.className = "term-host";
    view.appendChild(host);
    el.termBody.appendChild(view);

    const tab = {
      id: id,
      kind: kind,
      seq: seq,
      label: kind === "run" ? "сценарий" : "диагностика " + seq,
      view: view,
      host: host,
      term: null,
      fit: null,
      fallbackPre: null,
      ws: null,
      status: "offline",
      ready: false,
      minimized: false,
      busy: false,
      code: null,
      serverId: null,
      shell: null,
      queue: [],
      pendingInput: "",
      firstMessage: true,
      closedByUser: false,
      reconnect: 0,
      freshRetry: false,
      probe: null,
    };
    initTerminal(tab);
    tabs.push(tab);
    return tab;
  }

  // Состояние вкладок переживает перезагрузку страницы: сервер держит PTY
  // termReapAfter, а вкладка переподключается к нему по serverId. Поэтому
  // reload не плодит новые сессии и не упирается в лимит.
  function saveTabs() {
    try {
      const saved = tabs.map((t) => ({
        kind: t.kind,
        seq: t.seq,
        serverId: t.serverId,
        minimized: t.minimized,
        active: t === activeTab,
      }));
      sessionStorage.setItem(TABS_KEY, JSON.stringify(saved));
    } catch (_) {}
  }

  function restoreTabs() {
    let saved = null;
    try {
      saved = JSON.parse(sessionStorage.getItem(TABS_KEY) || "[]");
    } catch (_) {
      return false;
    }
    if (!Array.isArray(saved) || !saved.length) return false;

    let activeKind = null;
    let activeSeq = 0;
    for (const s of saved) {
      if (!s || typeof s !== "object") continue;
      if (tabs.length >= MAX_TABS) break;
      if (s.kind === "run") {
        createRunTab(false);
      } else if (s.kind === "shell") {
        const tab = makeTab("shell", Number(s.seq) || 0);
        tab.serverId = typeof s.serverId === "string" ? s.serverId : null;
        tab.minimized = !!s.minimized;
        connectShellTab(tab);
      }
      if (s.active) {
        activeKind = s.kind;
        activeSeq = s.seq;
      }
    }
    if (!tabs.length) return false;

    let target = null;
    if (activeKind === "run") {
      target = runTab();
    } else {
      target = tabs.find((t) => t.kind === "shell" && t.seq === activeSeq) || null;
    }
    if (!target) target = visibleTabs()[0] || tabs[0];
    if (target) activateTab(target);
    renderBackground();
    return true;
  }

  function initTerminal(tab) {
    if (window.Terminal) {
      const term = new window.Terminal({
        convertEol: true,
        cursorBlink: true,
        fontFamily: "'SFMono-Regular', Menlo, Consolas, 'Liberation Mono', monospace",
        fontSize: 13,
        lineHeight: 1.35,
        scrollback: 5000,
        theme: {
          background: "#0b0b0b",
          foreground: "#b3b3b3",
          cursor: "#6ea8cc",
          selectionBackground: "rgba(110,168,204,0.35)",
          black: "#1a1a1a",
          red: "#d97b7b",
          green: "#3fbf8f",
          yellow: "#d9a441",
          blue: "#6ea8cc",
          magenta: "#b08fc4",
          cyan: "#7fb8c4",
          white: "#ededed",
        },
      });
      tab.term = term;
      if (window.FitAddon && window.FitAddon.FitAddon) {
        tab.fit = new window.FitAddon.FitAddon();
        term.loadAddon(tab.fit);
      }
      term.open(tab.host);
      if (tab.kind === "run") {
        installRunEditor(tab);
      } else {
        term.onData((data) => sendShellInput(tab, data));
      }
    } else {
      const pre = document.createElement("pre");
      pre.className = "term-fallback";
      tab.fallbackPre = pre;
      tab.host.appendChild(pre);
      if (el.termEngine) el.termEngine.textContent = "fallback";
    }
  }

  // Раннер не использует readline: строку вводит сам терминал. Поэтому для
  // вкладки сценария держим небольшой линейный редактор, а оболочка
  // диагностики получает сырые байты и делает эхо сама.
  function installRunEditor(tab) {
    let buf = "";
    const history = [];
    let hIndex = 0;

    function erase(count) {
      for (let i = 0; i < count; i += 1) writeTab(tab, "\b \b");
    }

    function replace(next) {
      erase(buf.length);
      buf = next;
      writeTab(tab, buf);
    }

    function submit() {
      const line = buf;
      writeTab(tab, "\r\n");
      buf = "";
      if (line.trim()) {
        history.push(line);
        hIndex = history.length;
      }
      sendRun(line);
    }

    tab.term.onData((raw) => {
      let data = String(raw).replace(/\r\n/g, "\r");

      if (data === "\x1b[A") {
        if (!history.length) return;
        hIndex = Math.max(0, hIndex - 1);
        replace(history[hIndex] || "");
        return;
      }
      if (data === "\x1b[B") {
        if (!history.length) return;
        hIndex = Math.min(history.length, hIndex + 1);
        replace(history[hIndex] || "");
        return;
      }
      if (data.startsWith("\x1b")) {
        data = data.replace(/\x1b\[200~|\x1b\[201~/g, "");
        if (data.startsWith("\x1b")) return;
      }

      for (const ch of data) {
        if (ch === "\r" || ch === "\n") {
          submit();
          continue;
        }
        if (ch === "\x7f" || ch === "\b") {
          if (buf.length) {
            buf = buf.slice(0, -1);
            writeTab(tab, "\b \b");
          }
          continue;
        }
        if (ch === "\x03") {
          writeTab(tab, "^C\r\n");
          buf = "";
          continue;
        }
        if (ch === "\x0c") {
          if (tab.term) tab.term.clear();
          buf = "";
          continue;
        }
        if (ch === "\x15") {
          erase(buf.length);
          buf = "";
          continue;
        }
        if (ch === "\x17") {
          const trimmed = buf.replace(/\s*\S*$/, "");
          erase(buf.length - trimmed.length);
          buf = trimmed;
          continue;
        }
        if (ch === "\t") continue;
        const code = ch.codePointAt(0);
        if (code < 32) continue;
        buf += ch;
        writeTab(tab, ch);
      }
    });
  }

  function termPlaceholder(tab) {
    const text =
      "Walrus · терминал сценария\r\n" +
      "Выберите сценарий слева и нажмите «Запустить сценарий».\r\n" +
      "Можно ввести вручную: run <id|title> · hint · done · giveup\r\n";
    writeTab(tab, "\x1b[90m" + text + "\x1b[0m");
  }

  function fitTab(tab) {
    if (!tab || !tab.view.classList.contains("active")) return;
    if (tab.fit) {
      try {
        tab.fit.fit();
      } catch (_) {
        /* скрытый контейнер */
      }
    }
    if (tab.kind === "shell" && tab.ws && tab.ws.readyState === WebSocket.OPEN && tab.term) {
      tab.ws.send(JSON.stringify({ type: "resize", cols: tab.term.cols, rows: tab.term.rows }));
    }
    if (tab.term) {
      try {
        tab.term.scrollToBottom();
      } catch (_) {}
    }
  }

  function renderTabs() {
    const visible = visibleTabs();
    el.termTabs.innerHTML = visible
      .map((tab) => {
        const active = tab === activeTab;
        const label = tab.kind === "run" ? runTabLabel() : shellTabLabel(tab);
        const running = tab.kind === "run" && state.active;
        const icon =
          tab.kind === "run"
            ? '<svg viewBox="0 0 24 24" fill="currentColor" stroke="none"><polygon points="6,4 20,12 6,20"></polygon></svg>'
            : '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><polyline points="5 7 10 12 5 17"></polyline><line x1="12" y1="17" x2="19" y2="17"></line></svg>';
        return (
          '<button type="button" class="term-tab' +
          (active ? " active" : "") +
          '" draggable="true" data-tab="' +
          escapeHtml(tab.id) +
          '" role="tab" aria-selected="' +
          (active ? "true" : "false") +
          '" title="' +
          escapeHtml(label + " · перетащите, чтобы изменить порядок") +
          '">' +
          '<span class="tab-icon">' + icon + "</span>" +
          '<span class="tab-label">' + escapeHtml(label) + "</span>" +
          (running ? '<span class="tab-live" title="сценарий выполняется"></span>' : "") +
          "</button>"
        );
      })
      .join("");
    updateTrafficButtons();
    saveTabs();
  }

  function renderBackground() {
    const bg = backgroundTabs();
    el.bgLimit.textContent = tabs.length + " / " + MAX_TABS;
    el.bgCount.textContent = String(bg.length);
    if (!bg.length) {
      bgExpanded = false;
      el.bgBar.hidden = true;
      el.bgList.hidden = true;
      el.bgList.innerHTML = "";
      el.bgToggle.setAttribute("aria-expanded", "false");
      return;
    }
    el.bgBar.hidden = false;
    el.bgToggle.setAttribute("aria-expanded", bgExpanded ? "true" : "false");
    el.bgList.hidden = !bgExpanded;
    if (!bgExpanded) {
      el.bgList.innerHTML = "";
      return;
    }
    el.bgList.innerHTML = bg
      .map((tab) => {
        const label = tab.kind === "run" ? runTabLabel() : shellTabLabel(tab);
        const kind = tab.kind === "run" ? "run" : "sh";
        return (
          '<button type="button" class="bg-chip" data-bg="' +
          escapeHtml(tab.id) +
          '" title="Вернуть вкладку: ' +
          escapeHtml(label) +
          '">' +
          '<span class="tab-icon">' +
          (tab.kind === "run"
            ? '<svg viewBox="0 0 24 24" fill="currentColor" stroke="none"><polygon points="6,4 20,12 6,20"></polygon></svg>'
            : '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><polyline points="5 7 10 12 5 17"></polyline><line x1="12" y1="17" x2="19" y2="17"></line></svg>') +
          "</span>" +
          '<span class="tab-label">' + escapeHtml(label) + "</span>" +
          '<span class="bg-kind">' + kind + "</span>" +
          "</button>"
        );
      })
      .join("");
  }

  function updateTrafficButtons() {
    const has = !!activeTab;
    el.trafficClose.disabled = !has;
    el.trafficMinimize.disabled = !has;
    el.trafficClose.title = activeTab && activeTab.kind === "run" && state.active
      ? "Закрыть вкладку сценария (процесс будет прерван)"
      : "Закрыть активную вкладку";
    el.trafficMinimize.title = "Убрать вкладку в фон";
    el.trafficFullscreen.title = document.fullscreenElement
      ? "Выйти из полноэкранного режима"
      : "Полноэкранный режим";
  }

  function updateEmpty() {
    if (activeTab) {
      el.termEmpty.hidden = true;
      return;
    }
    el.termEmpty.hidden = false;
    const bg = backgroundTabs().length;
    el.termEmptyText.textContent = bg
      ? "Все вкладки в фоне. Разверните бар «Фоновые вкладки» ниже и выберите нужную."
      : "Создайте диагностическую вкладку кнопкой «+» или восстановите вкладку из фона.";
  }

  function updateTermStatus() {
    let cls = "offline";
    let text = "offline";
    let dot = "dot-danger";
    if (activeTab) {
      if (activeTab.status === "online") {
        cls = "";
        text = activeTab.kind === "run" && state.active ? "running" : "online";
        dot = "dot-healthy";
      } else if (activeTab.status === "connecting") {
        cls = "connecting";
        text = "connecting";
        dot = "dot-warn";
      } else if (activeTab.status === "exited") {
        cls = "connecting";
        text = "exited";
        dot = "dot-warn";
      } else if (activeTab.status === "error") {
        cls = "offline";
        text = "error";
        dot = "dot-danger";
      }
    }
    el.termOnline.className = "term-online " + cls;
    el.termOnline.innerHTML = '<span class="dot ' + dot + '" aria-hidden="true"></span>' + text;
    el.termEngine.textContent = activeTab && activeTab.kind === "shell"
      ? (activeTab.shell ? activeTab.shell.replace(/^.*\//, "") : "shell")
      : "runner";
  }

  function activateTab(tab) {
    if (!tab) {
      deactivateAll();
      return;
    }
    tab.minimized = false;
    activeTab = tab;
    tabs.forEach((t) => t.view.classList.toggle("active", t === tab));
    renderTabs();
    renderBackground();
    updateEmpty();
    updateTermStatus();
    requestAnimationFrame(() => {
      fitTab(tab);
      if (tab.term) {
        try {
          tab.term.focus();
        } catch (_) {}
      }
    });
  }

  function deactivateAll() {
    activeTab = null;
    tabs.forEach((t) => t.view.classList.remove("active"));
    renderTabs();
    renderBackground();
    updateEmpty();
    updateTermStatus();
  }

  // ── run tab websocket ──────────────────────────────────────────────────
  function connectRunTab(tab) {
    if (tab.ws && (tab.ws.readyState === WebSocket.OPEN || tab.ws.readyState === WebSocket.CONNECTING)) {
      return;
    }
    tab.status = "connecting";
    tab.firstMessage = true;
    updateTermStatus();

    const ws = new WebSocket(wsURL("/api/run/ws"));
    tab.ws = ws;

    ws.onopen = () => {
      tab.status = "online";
      setConn(true);
      updateTermStatus();
      renderTabs();
      if (!state.active) termPlaceholder(tab);
      const pending = tab.queue.splice(0);
      pending.forEach((line) => {
        try {
          ws.send(line);
        } catch (_) {}
      });
    };
    ws.onmessage = (event) => {
      if (typeof event.data !== "string") return;
      if (tab.firstMessage) {
        tab.firstMessage = false;
        if (tab.term) tab.term.reset();
      }
      writeTab(tab, event.data);
    };
    ws.onclose = () => {
      tab.status = "offline";
      updateTermStatus();
      renderTabs();
      if (tab.closedByUser || !tabs.includes(tab)) return;
      setTimeout(() => {
        if (!tab.closedByUser && tabs.includes(tab)) connectRunTab(tab);
      }, 1500);
    };
    ws.onerror = () => {
      try {
        ws.close();
      } catch (_) {}
    };
  }

  function queueRun(tab, line) {
    if (tab.ws && tab.ws.readyState === WebSocket.OPEN) {
      tab.ws.send(line);
      return;
    }
    tab.queue.push(line);
    connectRunTab(tab);
  }

  function sendRun(line) {
    const tab = runTab() || createRunTab(false);
    if (!tab) return;
    queueRun(tab, line);
  }

  // ── shell tab websocket ────────────────────────────────────────────────
  function connectShellTab(tab) {
    if (tab.ws && (tab.ws.readyState === WebSocket.OPEN || tab.ws.readyState === WebSocket.CONNECTING)) {
      return;
    }
    tab.status = "connecting";
    updateTermStatus();
    renderTabs();

    // Переподключение идёт к той же PTY по id: вкладка переживает обрыв сети.
    // Сессия уже прокрутит историю, поэтому экран чистим до её получения.
    const hadSession = !!tab.serverId;
    const path = hadSession
      ? "/api/term/ws?id=" + encodeURIComponent(tab.serverId)
      : "/api/term/ws";
    const ws = new WebSocket(wsURL(path));
    tab.ws = ws;

    ws.onopen = () => {
      if (tab.ws !== ws) return;
      tab.status = "online";
      if (hadSession && tab.term) {
        try {
          tab.term.reset();
        } catch (_) {}
      }
      updateTermStatus();
      renderTabs();
      if (tab.term) {
        try {
          ws.send(JSON.stringify({ type: "resize", cols: tab.term.cols, rows: tab.term.rows }));
        } catch (_) {}
      }
      if (tab.pendingInput) {
        const pending = tab.pendingInput;
        tab.pendingInput = "";
        try {
          ws.send(JSON.stringify({ type: "input", data: pending }));
        } catch (_) {
          tab.pendingInput = pending.slice(-8192);
        }
      }
    };
    ws.onmessage = (event) => {
      if (tab.ws !== ws) return;
      let msg = null;
      try {
        msg = JSON.parse(event.data);
      } catch (_) {
        return;
      }
      if (msg.type === "ready") {
        tab.serverId = msg.id || null;
        tab.shell = msg.shell || null;
        tab.ready = true;
        tab.freshRetry = false;
        tab.reconnect = 0;
        tab.status = "online";
        updateTermStatus();
        renderTabs();
        if (tab.term && ws.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ type: "resize", cols: tab.term.cols, rows: tab.term.rows }));
        }
      } else if (msg.type === "output") {
        try {
          writeTabBytes(tab, b64ToBytes(msg.data || ""));
        } catch (_) {}
      } else if (msg.type === "state") {
        tab.busy = !!msg.busy;
        if (tab.probe) {
          const resolve = tab.probe;
          tab.probe = null;
          resolve(tab.busy);
        }
      } else if (msg.type === "exit") {
        tab.status = "exited";
        tab.code = msg.code || 0;
        writeTab(tab, "\r\n\x1b[90m[процесс завершён]\x1b[0m\r\n");
        updateTermStatus();
        renderTabs();
      } else if (msg.type === "error") {
        // Сеть починилась, а PTY уже нет (рестарт сервера, reap): один раз
        // открываем новую сессию вместо мёртвой вкладки.
        if (tab.serverId && !tab.freshRetry) {
          tab.freshRetry = true;
          tab.serverId = null;
          tab.reconnect = 0;
          try {
            ws.close();
          } catch (_) {}
          // onclose вышел бы из переподключения: ready ещё false. Поэтому
          // новую сессию открываем сразу, а события старого сокета
          // игнорируются проверкой tab.ws !== ws.
          connectShellTab(tab);
          return;
        }
        tab.status = "error";
        toast(msg.error || "Диагностическая вкладка не открылась");
        updateTermStatus();
        renderTabs();
      }
    };
    ws.onclose = () => {
      if (tab.ws !== ws) return;
      if (tab.probe) {
        const resolve = tab.probe;
        tab.probe = null;
        resolve(tab.busy);
      }
      if (tab.status !== "exited" && tab.status !== "error") {
        tab.status = "offline";
      }
      updateTermStatus();
      renderTabs();
      if (tab.ready && !tab.closedByUser && tabs.includes(tab) && tab.reconnect < 3) {
        tab.reconnect += 1;
        setTimeout(() => {
          if (!tab.closedByUser && tabs.includes(tab)) connectShellTab(tab);
        }, 900 * tab.reconnect);
      }
    };
    ws.onerror = () => {
      if (tab.ws !== ws) return;
      try {
        ws.close();
      } catch (_) {}
    };
  }

  function sendShellInput(tab, data) {
    if (!data) return;
    if (!tab.ws || tab.ws.readyState !== WebSocket.OPEN) {
      // Первые нажатия могут прийти до открытия WebSocket; не теряем их.
      tab.pendingInput = (tab.pendingInput + data).slice(-8192);
      return;
    }
    try {
      tab.ws.send(JSON.stringify({ type: "input", data: data }));
    } catch (_) {}
  }

  function probeShell(tab) {
    if (tab.kind !== "shell" || !tab.ws || tab.ws.readyState !== WebSocket.OPEN) {
      return Promise.resolve(tab.busy);
    }
    return new Promise((resolve) => {
      const timer = setTimeout(() => {
        tab.probe = null;
        resolve(tab.busy);
      }, 900);
      tab.probe = (busy) => {
        clearTimeout(timer);
        resolve(busy);
      };
      try {
        tab.ws.send(JSON.stringify({ type: "probe" }));
      } catch (_) {
        clearTimeout(timer);
        tab.probe = null;
        resolve(tab.busy);
      }
    });
  }

  // ── connection banner ──────────────────────────────────────────────────
  function setConn(online) {
    if (!el.connStatus) return;
    el.connStatus.classList.toggle("offline", !online);
    el.connStatus.innerHTML =
      '<span class="dot ' +
      (online ? "dot-healthy" : "dot-danger") +
      '" aria-hidden="true"></span><span>' +
      (online ? "connected" : "offline") +
      "</span>";
  }

  // ── session state ──────────────────────────────────────────────────────
  function activeLabel() {
    if (!state.active) return "";
    if (state.activeScenario) {
      return "#" + pad(state.activeScenario.id) + " " + state.activeScenario.title;
    }
    return "активный запуск";
  }

  function updateSessionControls() {
    const active = state.active;
    const busy = active || state.runStarting || state.cancelling;

    el.detailSessionChip.classList.toggle("idle", !active);
    if (active) {
      const dot = '<span class="dot dot-warn" aria-hidden="true"></span>';
      el.detailSessionChip.innerHTML = dot + "<span>" + escapeHtml(activeLabel()) + "</span>";
    } else {
      const dot = '<span class="dot dot-healthy" aria-hidden="true"></span>';
      el.detailSessionChip.innerHTML = dot + '<span id="detail-session-text">нет активной сессии</span>';
    }

    if (state.cancelling) {
      el.sessionState.textContent = "stopping";
      el.sessionText.textContent = "Останавливаю сценарий и восстанавливаю стенд…";
    } else if (active) {
      el.sessionState.textContent = "running";
      el.sessionText.textContent = activeLabel() + " — ввод идёт во вкладку сценария.";
    } else {
      el.sessionState.textContent = "idle";
      el.sessionText.textContent = "Нет активной сессии.";
    }

    el.sessionOpen.hidden = !active || !!runTab();

    el.btnHint.disabled = !active;
    el.btnDone.disabled = !active;
    el.btnGiveup.disabled = !active;
    el.hintsCounter.textContent = state.card
      ? Math.min(state.revealed, state.card.hints.length) + " / " + state.card.hints.length
      : "0 / 0";

    el.runBtn.disabled = !state.card || busy;
    if (state.cancelling) {
      el.runLabel.textContent = "Останавливаю…";
    } else if (state.runStarting) {
      el.runLabel.textContent = "Запускаю…";
    } else if (active) {
      el.runLabel.textContent = "Выполняется…";
    } else {
      el.runLabel.textContent = "Запустить сценарий";
    }
  }

  function refreshCard() {
    if (!state.card) return;
    const id = state.card.id;
    api("/api/scenarios/" + encodeURIComponent(id))
      .then((card) => {
        if (state.card && state.card.id === id) {
          state.card = card;
          renderScenario();
          renderHints();
        }
      })
      .catch(() => {});
  }

  function loadStatus() {
    return api("/api/run/status")
      .then((data) => {
        setConn(true);
        const wasActive = state.active;
        const stillRunning = !!data.active;

        if (state.cancelling && stillRunning) {
          // Cancel уже отправлен: не воскрешаем вкладку и не включаем кнопки,
          // пока Runner восстанавливает стенд по EOF.
          return;
        }
        if (!stillRunning) {
          state.cancelling = false;
        }

        state.active = stillRunning;
        state.activeScenario = data.scenario || null;
        if (state.active) state.hadSession = true;
        if (!state.active) {
          state.runStarting = false;
        } else if (state.runStarting) {
          state.runStarting = false;
        }

        if (state.active && !runTab()) {
          createRunTab(false);
        }
        if (state.active) {
          state.hadSession = true;
        }

        updateSessionControls();
        renderTabs();
        updateTermStatus();

        if (wasActive && !state.active) {
          // Прогон завершился: подтянуть рекорд и обновить каталог.
          loadCatalog();
          refreshCard();
        }
      })
      .catch(() => {
        setConn(false);
      });
  }

  // ── run actions ────────────────────────────────────────────────────────
  function runScenario() {
    if (!state.card || state.active || state.runStarting || state.cancelling) return;
    const tab = runTab() || createRunTab(true);
    if (!tab) return;
    activateTab(tab);
    queueRun(tab, "run " + state.card.id);
    state.runStarting = true;
    state.cancelling = false;
    updateSessionControls();
    toast("Запускаю сценарий #" + pad(state.card.id) + "…");
    setTimeout(() => {
      if (!state.active && state.runStarting) {
        state.runStarting = false;
        updateSessionControls();
      }
    }, 15000);
  }

  function sendCommand(cmd) {
    if (!state.active) {
      toast("Сначала запустите сценарий.");
      return;
    }
    const tab = runTab() || createRunTab(true);
    if (!tab) return;
    activateTab(tab);
    queueRun(tab, cmd);
  }

  // ── tab lifecycle ──────────────────────────────────────────────────────
  function createRunTab(activate) {
    let tab = runTab();
    if (tab) {
      if (activate) activateTab(tab);
      return tab;
    }
    tab = makeTab("run");
    connectRunTab(tab);
    if (activate) activateTab(tab);
    return tab;
  }

  function createShellTab(activate) {
    if (tabs.length >= MAX_TABS) {
      toast("Открыто максимум " + MAX_TABS + " вкладок.");
      return null;
    }
    const tab = makeTab("shell");
    connectShellTab(tab);
    if (activate) activateTab(tab);
    return tab;
  }

  function disposeTerminal(tab) {
    if (tab.term) {
      try {
        tab.term.dispose();
      } catch (_) {}
      tab.term = null;
    }
  }

  function destroyTab(tab) {
    if (!tab) return;
    tab.closedByUser = true;
    const ws = tab.ws;
    tab.ws = null;
    if (ws) {
      if (tab.kind === "shell") {
        try {
          if (ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify({ type: "close" }));
          }
        } catch (_) {}
        // Дать кадру close уйти до закрытия сокета.
        setTimeout(() => {
          try {
            ws.close();
          } catch (_) {}
        }, 60);
      } else {
        try {
          if (ws.readyState === WebSocket.OPEN) ws.close();
        } catch (_) {}
      }
    }
    disposeTerminal(tab);
    if (tab.view && tab.view.parentNode) {
      tab.view.parentNode.removeChild(tab.view);
    }
    const idx = tabs.indexOf(tab);
    if (idx >= 0) tabs.splice(idx, 1);
    if (activeTab === tab) activeTab = null;
    renderTabs();
    renderBackground();
    updateEmpty();
    updateTermStatus();
  }

  function nextTabAfter(tab) {
    const visible = visibleTabs().filter((t) => t !== tab);
    if (visible.length) return visible[0];
    const bg = backgroundTabs().filter((t) => t !== tab);
    return bg.length ? bg[0] : null;
  }

  async function closeActiveTab() {
    const tab = activeTab;
    if (!tab) return;

    let busy = false;
    if (tab.kind === "run") {
      busy = state.active || state.runStarting;
    } else {
      busy = await probeShell(tab);
    }

    if (busy) {
      const message =
        tab.kind === "run"
          ? "Закрытие вкладки прервёт выполняющийся сценарий. Стенд будет восстановлен. Продолжить?"
          : "В этой вкладке выполняется процесс (psql, docker exec и т. п.). Закрытие прервёт его. Продолжить?";
      if (!window.confirm(message)) return;
    }

    const wasRun = tab.kind === "run";
    const next = nextTabAfter(tab);

    if (wasRun && (state.active || state.runStarting)) {
      state.cancelling = true;
      state.active = false;
      state.runStarting = false;
      state.activeScenario = null;
      updateSessionControls();
      api("/api/run/cancel", { method: "POST" })
        .then(() => loadStatus())
        .catch(() => {
          state.cancelling = false;
          updateSessionControls();
        });
    }

    destroyTab(tab);

    if (next) {
      activateTab(next);
    } else if (wasRun) {
      createRunTab(true);
    } else {
      createShellTab(true);
    }
    loadStatus();
  }

  function minimizeActiveTab() {
    const tab = activeTab;
    if (!tab) return;
    tab.minimized = true;
    bgExpanded = true;
    const next = visibleTabs()[0] || null;
    if (next) {
      activateTab(next);
    } else {
      deactivateAll();
    }
    renderBackground();
    updateTrafficButtons();
    saveTabs();
  }

  function restoreTab(tab) {
    if (!tab) return;
    tab.minimized = false;
    bgExpanded = backgroundTabs().length > 0;
    activateTab(tab);
  }

  function toggleFullscreen() {
    if (document.fullscreenElement) {
      document.exitFullscreen().catch(() => {});
      return;
    }
    if (!el.terminalPanel.requestFullscreen) {
      toast("Полноэкранный режим недоступен в этом браузере.");
      return;
    }
    el.terminalPanel.requestFullscreen().catch(() => {
      toast("Не удалось включить полноэкранный режим.");
    });
  }

  // ── events ─────────────────────────────────────────────────────────────
  el.search.addEventListener("input", (event) => {
    state.query = event.target.value.trim();
    scheduleCatalog();
  });

  el.chips.addEventListener("click", (event) => {
    const chip = event.target.closest("[data-cat]");
    if (!chip) return;
    state.category = chip.dataset.cat || "all";
    renderCategories();
    loadCatalog();
  });

  el.scenarioList.addEventListener("click", (event) => {
    const row = event.target.closest("[data-id]");
    if (!row) return;
    openScenario(Number(row.dataset.id));
  });

  el.hintList.addEventListener("click", (event) => {
    const btn = event.target.closest(".btn-reveal");
    if (!btn || btn.disabled) return;
    const total = state.card ? state.card.hints.length : 0;
    if (state.revealed < total) {
      state.revealed += 1;
      renderHints();
      updateSessionControls();
    }
  });

  el.brand.addEventListener("click", (event) => {
    event.preventDefault();
    if (el.search) el.search.focus();
  });

  el.runBtn.addEventListener("click", runScenario);

  el.copyCli.addEventListener("click", () => {
    if (!state.card) return;
    copyText("walrus run " + state.card.id);
    const original = el.copyCliLabel.textContent;
    el.copyCliLabel.textContent = "Скопировано";
    setTimeout(() => {
      el.copyCliLabel.textContent = original;
    }, 1400);
  });
  el.pbCopy.addEventListener("click", () => {
    if (!state.card) return;
    copyText("walrus run " + state.card.id);
  });

  el.btnHint.addEventListener("click", () => sendCommand("hint"));
  el.btnDone.addEventListener("click", () => sendCommand("done"));
  el.btnGiveup.addEventListener("click", () => sendCommand("giveup"));

  el.sessionOpen.addEventListener("click", () => {
    const tab = runTab() || createRunTab(true);
    if (tab) activateTab(tab);
  });

  el.termTabs.addEventListener("click", (event) => {
    const btn = event.target.closest("[data-tab]");
    if (!btn) return;
    const tab = findTab(btn.dataset.tab);
    if (tab) activateTab(tab);
  });

  // Перетаскивание вкладок: порядок в массиве tabs меняется только на drop.
  // Перерисовка во время drag уничтожила бы перетаскиваемый узел, поэтому до
  // drop показываем только линию вставки.
  function clearDropMarks() {
    el.termTabs.querySelectorAll(".drop-before, .drop-after").forEach((node) => {
      node.classList.remove("drop-before", "drop-after");
    });
  }

  function dropAfter(event, btn) {
    const rect = btn.getBoundingClientRect();
    return event.clientX > rect.left + rect.width / 2;
  }

  el.termTabs.addEventListener("dragstart", (event) => {
    const btn = event.target.closest("[data-tab]");
    if (!btn) return;
    dragTabID = btn.dataset.tab;
    btn.classList.add("dragging");
    if (event.dataTransfer) {
      event.dataTransfer.effectAllowed = "move";
      event.dataTransfer.setData("text/plain", dragTabID);
    }
  });

  el.termTabs.addEventListener("dragover", (event) => {
    if (!dragTabID) return;
    event.preventDefault();
    if (event.dataTransfer) event.dataTransfer.dropEffect = "move";
    const btn = event.target.closest("[data-tab]");
    clearDropMarks();
    if (!btn || btn.dataset.tab === dragTabID) return;
    btn.classList.add(dropAfter(event, btn) ? "drop-after" : "drop-before");
  });

  el.termTabs.addEventListener("drop", (event) => {
    if (!dragTabID) return;
    event.preventDefault();
    const btn = event.target.closest("[data-tab]");
    if (btn && btn.dataset.tab !== dragTabID) {
      moveTab(dragTabID, btn.dataset.tab, dropAfter(event, btn));
    }
    dragTabID = null;
    clearDropMarks();
    renderTabs();
  });

  el.termTabs.addEventListener("dragend", () => {
    dragTabID = null;
    clearDropMarks();
    el.termTabs.querySelectorAll(".dragging").forEach((node) => {
      node.classList.remove("dragging");
    });
  });

  el.bgToggle.addEventListener("click", () => {
    bgExpanded = !bgExpanded;
    renderBackground();
  });

  el.bgList.addEventListener("click", (event) => {
    const btn = event.target.closest("[data-bg]");
    if (!btn) return;
    restoreTab(findTab(btn.dataset.bg));
  });

  el.termNew.addEventListener("click", () => createShellTab(true));
  el.termEmptyNew.addEventListener("click", () => createShellTab(true));

  el.trafficClose.addEventListener("click", () => {
    closeActiveTab().catch(() => {});
  });
  el.trafficMinimize.addEventListener("click", minimizeActiveTab);
  el.trafficFullscreen.addEventListener("click", toggleFullscreen);

  el.termBody.addEventListener("click", () => {
    if (activeTab && activeTab.term) {
      try {
        activeTab.term.focus();
      } catch (_) {}
    }
  });

  document.addEventListener("fullscreenchange", () => {
    updateTrafficButtons();
    requestAnimationFrame(() => fitTab(activeTab));
  });

  document.addEventListener("keydown", (event) => {
    const tag = document.activeElement ? document.activeElement.tagName : "";
    const typing = tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT";
    if (event.key === "/" && !typing && !event.metaKey && !event.ctrlKey) {
      event.preventDefault();
      el.search.focus();
      return;
    }
    if (event.key === "Escape" && document.activeElement === el.search) {
      el.search.blur();
    }
  });

  let resizeFrame = 0;
  window.addEventListener("resize", () => {
    cancelAnimationFrame(resizeFrame);
    resizeFrame = requestAnimationFrame(() => fitTab(activeTab));
  });

  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) {
      loadStatus();
      loadHealth();
      requestAnimationFrame(() => fitTab(activeTab));
    }
  });

  // ── init ───────────────────────────────────────────────────────────────
  // Вкладки восстанавливаются из sessionStorage и переподключаются к живым
  // PTY; если сохранённого состояния нет — открываем сценарий и диагностику,
  // чтобы psql/docker были доступны сразу.
  if (!restoreTabs()) {
    createRunTab(true);
    createShellTab(false);
  }
  loadCatalog();
  loadHealth();
  loadStatus();
  setInterval(loadHealth, 15000);
  setInterval(loadStatus, 2000);
})();
