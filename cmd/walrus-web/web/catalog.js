(function () {
  "use strict";

  const CATEGORY_META = {
    "ops-incident": {
      label: "OPS",
      chip: "Ops",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="3 12 7 12 10 5 14 19 17 12 21 12"></polyline></svg>',
    },
    "sql-correctness": {
      label: "SQL",
      chip: "SQL",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3l7 3v5c0 4.5-3 8.2-7 10-4-1.8-7-5.5-7-10V6l7-3z"></path></svg>',
    },
    "connection-pooling": {
      label: "PGBOUNCER",
      chip: "PgBouncer",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="4" y="4" width="16" height="4" rx="1"></rect><rect x="4" y="10" width="16" height="4" rx="1"></rect><rect x="4" y="16" width="16" height="4" rx="1"></rect></svg>',
    },
    "haproxy": {
      label: "HAPROXY",
      chip: "HAProxy",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 7h6"></path><path d="M10 7l3-3"></path><path d="M10 7l3 3"></path><path d="M20 17h-6"></path><path d="M14 17l-3-3"></path><path d="M14 17l-3 3"></path></svg>',
    },
    "dcs": {
      label: "DCS",
      chip: "DCS",
      icon: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="5" cy="12" r="2"></circle><circle cx="19" cy="6" r="2"></circle><circle cx="19" cy="18" r="2"></circle><path d="M7 11l10-4"></path><path d="M7 13l10 4"></path></svg>',
    },
  };

  const CATEGORY_ORDER = ["sql-correctness", "ops-incident", "connection-pooling", "haproxy", "dcs"];

  // Уровень сценария: пока поле grade есть только у части сценариев.
  const GRADES = {
    junior: { label: "Junior" },
    middle: { label: "Middle" },
    senior: { label: "Senior" },
  };
  const DEFAULT_ICON =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="8"></circle></svg>';

  const state = {
    query: "",
    category: "all",
    items: [],
    categories: [],
    counts: {},
    allTotal: 0,
    health: { healthy: false, nodes: [] },
  };

  const el = {
    nodePills: document.getElementById("node-pills"),
    connStatus: document.getElementById("conn-status"),
    eyebrow: document.getElementById("catalog-eyebrow"),
    statTotal: document.getElementById("stat-total"),
    statCategories: document.getElementById("stat-categories"),
    statHealth: document.getElementById("stat-health"),
    banner: document.getElementById("session-banner"),
    bannerID: document.getElementById("session-banner-id"),
    search: document.getElementById("search-input"),
    chips: document.getElementById("chips-row"),
    grid: document.getElementById("card-grid"),
  };

  function escapeHtml(value) {
    return String(value == null ? "" : value)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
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

  function pad(n) {
    return String(n).padStart(3, "0");
  }

  function categoryMeta(cat) {
    if (CATEGORY_META[cat]) return CATEGORY_META[cat];
    return {
      label: (cat || "без категории").toUpperCase(),
      chip: cat || "Без категории",
      icon: DEFAULT_ICON,
    };
  }

  // Порядок групп: известные категории из CATEGORY_ORDER, затем неизвестные
  // по алфавиту, в конце — сценарии без категории.
  function categoryRank(cat) {
    const idx = CATEGORY_ORDER.indexOf(cat);
    if (idx >= 0) return idx;
    return cat ? CATEGORY_ORDER.length : CATEGORY_ORDER.length + 1;
  }

  function compareScenarios(a, b) {
    const rank = categoryRank(a.category) - categoryRank(b.category);
    if (rank !== 0) return rank;
    const ca = a.category || "";
    const cb = b.category || "";
    if (ca !== cb) return ca < cb ? -1 : 1;
    return a.id - b.id;
  }

  function setConn(online) {
    el.connStatus.classList.toggle("offline", !online);
    el.connStatus.innerHTML =
      '<span class="dot ' +
      (online ? "dot-healthy" : "dot-danger") +
      '" aria-hidden="true"></span><span>' +
      (online ? "connected" : "offline") +
      "</span>";
  }

  function api(path) {
    return fetch(path, { headers: { Accept: "application/json" } }).then((resp) =>
      resp.json().then((body) => {
        if (!resp.ok) {
          throw new Error((body && body.error) || "HTTP " + resp.status);
        }
        return body;
      })
    );
  }

  // ── каталог ────────────────────────────────────────────────────────────

  let searchTimer = null;
  function scheduleCatalog() {
    clearTimeout(searchTimer);
    searchTimer = setTimeout(loadCatalog, 220);
  }

  function loadCatalog() {
    const params = new URLSearchParams();
    if (state.query) params.set("q", state.query);
    if (state.category && state.category !== "all") params.set("category", state.category);
    const query = params.toString();
    return api("/api/scenarios" + (query ? "?" + query : ""))
      .then((data) => {
        state.items = data.items || [];
        state.categories = data.categories || [];
        state.counts = data.category_counts || {};
        state.allTotal = Object.keys(state.counts).reduce((sum, key) => sum + (state.counts[key] || 0), 0);
        if (!state.allTotal) state.allTotal = data.total || 0;
        setConn(true);
        renderStats();
        renderCategories();
        renderCards();
      })
      .catch((err) => {
        setConn(false);
        el.grid.setAttribute("aria-busy", "false");
        el.grid.innerHTML =
          '<div class="empty-state">Не удалось загрузить сценарии: ' + escapeHtml(err.message) + "</div>";
      });
  }

  function sortedCategories() {
    const known = CATEGORY_ORDER.filter((c) => state.categories.indexOf(c) >= 0);
    const extra = state.categories.filter((c) => CATEGORY_ORDER.indexOf(c) < 0).sort();
    return known.concat(extra);
  }

  function renderStats() {
    el.eyebrow.textContent =
      "CHAOS ENGINEERING / " + state.allTotal + " " + (state.allTotal === 1 ? "SCENARIO" : "SCENARIOS");
    el.statTotal.textContent =
      state.allTotal + " " + plural(state.allTotal, ["сценарий", "сценария", "сценариев"]);
    el.statCategories.textContent =
      state.categories.length + " " + plural(state.categories.length, ["категория", "категории", "категорий"]);
    renderHealthStat();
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

  function gradeHTML(grade) {
    const key = String(grade || "").toLowerCase();
    const meta = GRADES[key];
    if (!meta) return "";
    return (
      '<span class="grade-badge ' +
      key +
      '" role="img" aria-label="Уровень сценария: ' +
      meta.label +
      '" title="Уровень сценария: ' +
      meta.label +
      '"><span class="grade-bars" aria-hidden="true"><i></i><i></i><i></i></span><span class="grade-label">' +
      meta.label +
      "</span></span>"
    );
  }

  function renderCards() {
    el.grid.setAttribute("aria-busy", "false");
    if (!state.items.length) {
      el.grid.innerHTML = '<div class="empty-state">Ничего не найдено. Измените запрос или категорию.</div>';
      return;
    }
    const items = state.items.slice().sort(compareScenarios);
    el.grid.innerHTML = items
      .map((sc) => {
        const meta = categoryMeta(sc.category);
        const best = sc.best_time ? "лучшее " + formatSeconds(sc.best_time.seconds) : "рекорда нет";
        return (
          '<button type="button" class="scenario-card" data-id="' +
          sc.id +
          '" title="Открыть сценарий #' +
          pad(sc.id) +
          ' в консоли">' +
          '<div class="card-top"><span class="card-top-left">' +
          '<span class="card-index">#' +
          pad(sc.id) +
          "</span>" +
          gradeHTML(sc.grade) +
          '</span><span class="cat-pill">' +
          meta.icon +
          "<span>" +
          escapeHtml(meta.label) +
          "</span></span>" +
          "</div>" +
          '<span class="card-title">' +
          escapeHtml(sc.title) +
          "</span>" +
          '<span class="card-desc">' +
          escapeHtml(sc.description) +
          "</span>" +
          '<span class="card-footer"><span>' +
          best +
          '</span><svg class="card-arrow" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="7" y1="17" x2="17" y2="7"></line><polyline points="8 7 17 7 17 16"></polyline></svg></span>' +
          "</button>"
        );
      })
      .join("");
  }

  // ── здоровье узлов и сессия ────────────────────────────────────────────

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

  function renderHealthStat() {
    const cls = healthClass();
    const dot = cls === "healthy" ? "dot-healthy" : cls === "warn" ? "dot-warn" : "dot-danger";
    el.statHealth.className = "stat-value " + cls;
    el.statHealth.innerHTML =
      '<span class="dot ' + dot + '" aria-hidden="true"></span>' + healthText();
  }

  function renderPills(nodes) {
    const fallback = [
      { name: "pg1", role: "—", state: "" },
      { name: "pg2", role: "—", state: "" },
      { name: "pg3", role: "—", state: "" },
    ];
    const shown = nodes.length ? nodes : fallback;
    el.nodePills.innerHTML = shown
      .map((node) => {
        const dot = nodeIsHealthy(node) ? "dot-healthy" : "dot-warn";
        const lag = Number(node.lag_mb);
        const lagText = node.lag_mb != null && lag > 0 ? " · lag " + lag + " MB" : "";
        const title =
          node.name +
          ": " +
          (node.role || "—") +
          " / " +
          (node.state || "—") +
          lagText +
          " · открыть psql к узлу";
        return (
          '<button type="button" class="node-pill" data-node="' +
          escapeHtml(node.name) +
          '" title="' +
          escapeHtml(title) +
          '" aria-label="Открыть psql к ' +
          escapeHtml(node.name) +
          '"><span class="dot ' +
          dot +
          '" aria-hidden="true"></span><span class="node-name">' +
          escapeHtml(node.name) +
          '</span><span class="node-role">' +
          escapeHtml(node.role || "—") +
          "</span>" +
          (lagText ? '<span class="node-lag">' + lag + " MB</span>" : "") +
          "</button>"
        );
      })
      .join("");
  }

  // Статическая пилюля etcd: подпись и точка показывают, сколько членов
  // ответило health-проверке.
  function renderEtcd(etcd) {
    const pill = document.getElementById("etcd-pill");
    if (!pill) return;
    const total = Number(etcd && etcd.total) || 3;
    const healthy = Number(etcd && etcd.healthy) || 0;
    const dot = pill.querySelector(".dot");
    const role = pill.querySelector(".node-role");
    if (dot) {
      dot.className =
        "dot " +
        (healthy === total && total > 0
          ? "dot-healthy"
          : healthy > 0
          ? "dot-warn"
          : "dot-danger");
    }
    if (role) role.textContent = healthy + "/" + total;
    const leader = etcd && etcd.leader ? " · leader " + etcd.leader : "";
    const err = etcd && etcd.error ? " · " + etcd.error : "";
    pill.title = "etcd: " + healthy + "/" + total + " healthy" + leader + err;
  }

  // Пилюля patroni - зеркало pg1-pg3 по patronictl list. Это взгляд Patroni:
  // в maintenance mode он может показывать Leader при остановленном PostgreSQL.
  function renderPatroni(nodes) {
    const pill = document.getElementById("patroni-pill");
    if (!pill) return;
    const total = 3;
    const healthy = (nodes || []).filter(nodeIsHealthy).length;
    const dot = pill.querySelector(".dot");
    const role = pill.querySelector(".node-role");
    if (dot) {
      dot.className =
        "dot " +
        (healthy === total
          ? "dot-healthy"
          : healthy > 0
          ? "dot-warn"
          : "dot-danger");
    }
    if (role) role.textContent = healthy + "/" + total;
    pill.title =
      "Patroni: " +
      healthy +
      "/" +
      total +
      " healthy по patronictl list. В maintenance mode список может не видеть остановленный PostgreSQL";
  }

  function loadHealth() {
    return fetch("/api/cluster/health", { headers: { Accept: "application/json" } })
      .then((resp) => resp.json())
      .then((data) => {
        state.health = data || { healthy: false, nodes: [] };
        const nodes = state.health.nodes || [];
        renderPills(nodes);
        renderEtcd(state.health.etcd);
        renderPatroni(nodes);
        renderHealthStat();
      })
      .catch(() => {
        state.health = { healthy: false, nodes: [] };
        renderPills([]);
        renderEtcd(null);
        renderPatroni([]);
        renderHealthStat();
      });
  }

  function loadStatus() {
    return api("/api/run/status")
      .then((data) => {
        setConn(true);
        if (!data.active || !data.scenario) {
          el.banner.hidden = true;
          return;
        }
        el.banner.hidden = false;
        el.bannerID.textContent =
          "#" + pad(data.scenario.id) + " " + String(data.scenario.title || "");
      })
      .catch(() => setConn(false));
  }

  // ── события ────────────────────────────────────────────────────────────

  el.search.addEventListener("input", (event) => {
    state.query = event.target.value.trim();
    scheduleCatalog();
  });

  el.chips.addEventListener("click", (event) => {
    const chip = event.target.closest("[data-cat]");
    if (!chip) return;
    state.category = chip.dataset.cat || "all";
    loadCatalog();
  });

  el.grid.addEventListener("click", (event) => {
    const card = event.target.closest("[data-id]");
    if (!card) return;
    location.href = "/scenario/" + encodeURIComponent(card.dataset.id);
  });

  el.nodePills.addEventListener("click", (event) => {
    const pill = event.target.closest("[data-node]");
    if (!pill) return;
    location.href = "/?node=" + encodeURIComponent(pill.dataset.node);
  });

  // Пилюли pgbouncer и etcd статические и лежат вне #node-pills: клик
  // открывает консоль с нужным обзором, а не psql к узлу Patroni.
  document.querySelectorAll("#pool-pill, #etcd-pill, #patroni-pill, #haproxy-pill").forEach((pill) => {
    pill.addEventListener("click", () => {
      location.href = "/?node=" + encodeURIComponent(pill.dataset.node);
    });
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

  // ── старт ──────────────────────────────────────────────────────────────

  loadCatalog();
  loadHealth();
  loadStatus();
  setInterval(loadHealth, 15000);
  setInterval(loadStatus, 5000);
})();
