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
  const DEFAULT_ICON =
    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="8"></circle></svg>';

  // Уровень сценария. Пока размечены только несколько сценариев, отсутствие
  // grade — нормальное состояние: бейдж просто не показываем.
  const GRADES = {
    junior: { label: "Junior" },
    middle: { label: "Middle" },
    senior: { label: "Senior" },
  };

  const ref = decodeURIComponent((location.pathname.split("/").filter(Boolean).pop() || "").trim());
  if (!ref || ref === "scenario") {
    location.replace("/catalog");
    return;
  }

  const state = {
    card: null,
    active: null,
    health: { healthy: false, nodes: [] },
    revealed: new Set(),
    solutionOpen: false,
  };

  const el = {
    nodePills: document.getElementById("node-pills"),
    connStatus: document.getElementById("conn-status"),
    sessionChip: document.getElementById("session-chip"),
    sessionChipDot: document.getElementById("session-chip-dot"),
    sessionChipText: document.getElementById("session-chip-text"),
    banner: document.getElementById("session-banner"),
    bannerID: document.getElementById("session-banner-id"),
    header: document.getElementById("scenario-header"),
    grid: document.getElementById("scenario-grid"),
    index: document.getElementById("detail-index"),
    cat: document.getElementById("detail-cat"),
    grade: document.getElementById("grade-badge"),
    gradeLabel: document.getElementById("grade-label"),
    title: document.getElementById("scenario-title"),
    desc: document.getElementById("detail-desc"),
    runLink: document.getElementById("run-link"),
    runLabel: document.getElementById("run-label"),
    copyCli: document.getElementById("copy-cli"),
    copyCliLabel: document.getElementById("copy-cli-label"),
    hintsCounter: document.getElementById("hints-counter"),
    hintList: document.getElementById("hint-list"),
    hintsNote: document.getElementById("hints-note"),
    pbBest: document.getElementById("pb-best"),
    pbHints: document.getElementById("pb-hints"),
    pbCmd: document.getElementById("pb-cmd"),
    pbCopy: document.getElementById("pb-copy"),
    solutionPanel: document.getElementById("solution-panel"),
    solutionCounter: document.getElementById("solution-counter"),
    solutionBody: document.getElementById("solution-body"),
    solutionToggle: document.getElementById("solution-toggle"),
    solutionNote: document.getElementById("solution-note"),
    error: document.getElementById("scenario-error"),
    errorText: document.getElementById("scenario-error-text"),
  };

  function escapeHtml(value) {
    return String(value == null ? "" : value)
      .replace(/&/g, "&amp;")
      .replace(/</g, "&lt;")
      .replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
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

  function renderGrade(grade) {
    const key = String(grade || "").toLowerCase();
    const meta = GRADES[key];
    if (!meta) {
      el.grade.hidden = true;
      return;
    }
    el.grade.hidden = false;
    el.grade.className = "grade-badge " + key;
    el.grade.title = "Уровень сценария: " + meta.label;
    el.grade.setAttribute("aria-label", "Уровень сценария: " + meta.label);
    el.gradeLabel.textContent = meta.label;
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

  // ── карточка ───────────────────────────────────────────────────────────

  function renderCard(card) {
    state.card = card;
    state.revealed = new Set();
    state.solutionOpen = false;
    const meta = categoryMeta(card.category);
    const hints = card.hints || [];
    const best = card.best_time ? formatSeconds(card.best_time.seconds) : "—";

    document.title = card.title + " — Walrus";
    el.index.textContent = "#" + pad(card.id);
    el.cat.innerHTML = meta.icon + "<span>" + escapeHtml(meta.label) + "</span>";
    renderGrade(card.grade);
    el.title.textContent = card.title;
    el.desc.textContent = card.description || "";
    el.pbBest.textContent = best;
    el.pbHints.textContent = card.best_time
      ? card.best_time.hints_used + " / " + hints.length
      : "—";
    el.pbCmd.textContent = "walrus run " + card.id;
    el.copyCli.disabled = false;
    el.pbCopy.disabled = false;

    renderHints();
    renderSolution();
    renderRun();
    el.runLink.hidden = false;
  }

  // Разбор — спойлер: показываем только после явного действия, чтобы
  // подробное решение не мешало самостоятельной диагностике.
  function renderSolution() {
    const solution = state.card && state.card.solution ? String(state.card.solution).trim() : "";
    if (!solution) {
      el.solutionPanel.hidden = true;
      return;
    }
    // Во время активной сессии разбор закрыт: иначе его можно подсмотреть
    // бесплатно, пока идёт попытка.
    const locked = !!state.active;
    if (locked) state.solutionOpen = false;
    el.solutionPanel.hidden = false;
    el.solutionBody.innerHTML = solution
      .split(/\n\s*\n/)
      .map((part) => "<p>" + escapeHtml(part).replace(/\n/g, "<br>") + "</p>")
      .join("");
    el.solutionBody.hidden = locked || !state.solutionOpen;
    el.solutionToggle.disabled = locked;
    el.solutionToggle.setAttribute("aria-expanded", !locked && state.solutionOpen ? "true" : "false");
    el.solutionToggle.textContent = locked
      ? "Недоступно во время сессии"
      : state.solutionOpen
      ? "Скрыть разбор"
      : "Показать разбор";
    el.solutionCounter.textContent = locked ? "заблокирован" : state.solutionOpen ? "открыт" : "скрыт";
    if (el.solutionNote) {
      el.solutionNote.textContent = locked
        ? "На время активной сессии разбор недоступен — дождитесь её завершения."
        : "Подробное объяснение причины, исправления и профилактики. Здесь спойлеры — открывайте после самостоятельной попытки.";
    }
  }

  function renderHints() {
    const card = state.card;
    const hints = card && card.hints ? card.hints : [];
    const locked = !!state.active;
    const revealed = locked ? new Set() : state.revealed;
    el.hintsCounter.textContent = revealed.size + " / " + hints.length;
    if (el.hintsNote) {
      el.hintsNote.innerHTML = locked
        ? "На время активной сессии подсказки недоступны — дождитесь её завершения."
        : 'Подсказки в карточке не расходуют попытку. Команда <code>hint</code> в терминале — расходует.';
    }
    if (!hints.length) {
      el.hintList.innerHTML = '<p class="panel-empty">У этого сценария нет подсказок.</p>';
      return;
    }
    el.hintList.innerHTML = hints
      .map((text, idx) => {
        const num = String(idx + 1).padStart(2, "0");
        if (revealed.has(idx)) {
          return (
            '<div class="hint-row"><span class="hint-num">' +
            num +
            '</span><div class="hint-text">' +
            escapeHtml(text) +
            "</div></div>"
          );
        }
        return (
          '<div class="hint-row masked"><span class="hint-num">' +
          num +
          '</span><div class="hint-masked-body"><div class="hint-bars" aria-hidden="true"><div class="hint-bar"></div><div class="hint-bar short"></div></div><span class="hint-hidden-label">Скрыто</span><button type="button" class="btn-reveal" data-hint="' +
          idx +
          '" aria-label="Показать подсказку ' +
          num +
          '"' +
          (locked ? ' disabled title="Недоступно во время активной сессии"' : "") +
          '><svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M2 12s3.5-6 10-6 10 6 10 6-3.5 6-10 6-10-6-10-6z"></path><circle cx="12" cy="12" r="2.5"></circle></svg><span>Показать</span></button></div></div>'
        );
      })
      .join("");
  }

  // ── запуск и активная сессия ───────────────────────────────────────────

  function renderRun() {
    const card = state.card;
    if (!card) return;
    const active = state.active;

    if (!active) {
      el.banner.hidden = true;
      el.sessionChip.classList.add("idle");
      el.sessionChipDot.className = "dot dot-healthy";
      el.sessionChipText.textContent = "нет активной сессии";
      el.runLink.setAttribute("href", "/?scenario=" + card.id + "&run=1");
      el.runLink.classList.remove("is-disabled");
      el.runLink.removeAttribute("aria-disabled");
      el.runLabel.textContent = "Запустить в терминале";
      return;
    }

    el.banner.hidden = false;
    el.bannerID.textContent = "#" + pad(active.id) + " " + String(active.title || "");
    el.sessionChip.classList.remove("idle");
    el.sessionChipDot.className = "dot dot-warn";

    if (active.id === card.id) {
      el.sessionChipText.textContent = "сценарий выполняется";
      el.runLink.setAttribute("href", "/");
      el.runLink.classList.remove("is-disabled");
      el.runLink.removeAttribute("aria-disabled");
      el.runLabel.textContent = "Сценарий выполняется — в терминал";
      return;
    }

    el.sessionChipText.textContent = "сессия активна";
    el.runLink.removeAttribute("href");
    el.runLink.setAttribute("aria-disabled", "true");
    el.runLink.classList.add("is-disabled");
    el.runLabel.textContent = "Сейчас выполняется другой сценарий";
  }

  function loadStatus() {
    return api("/api/run/status")
      .then((data) => {
        setConn(true);
        const wasActive = !!state.active;
        state.active = data.active && data.scenario ? data.scenario : null;
        const isActive = !!state.active;
        if (isActive) {
          state.revealed.clear();
          state.solutionOpen = false;
        }
        renderRun();
        if (wasActive !== isActive) {
          renderHints();
          renderSolution();
        }
      })
      .catch(() => setConn(false));
  }

  // ── здоровье узлов ─────────────────────────────────────────────────────

  function nodeIsHealthy(node) {
    const s = String(node.state || "").toLowerCase();
    return s === "running" || s === "streaming";
  }

  function renderHealth() {
    const fallback = [
      { name: "pg1", role: "—", state: "" },
      { name: "pg2", role: "—", state: "" },
      { name: "pg3", role: "—", state: "" },
    ];
    const nodes = state.health.nodes && state.health.nodes.length ? state.health.nodes : fallback;
    el.nodePills.innerHTML = nodes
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

    renderEtcd(state.health.etcd);
    renderPatroni(state.health.nodes || []);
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

  function loadHealth() {
    return fetch("/api/cluster/health", { headers: { Accept: "application/json" } })
      .then((resp) => resp.json())
      .then((data) => {
        state.health = data || { healthy: false, nodes: [] };
        renderHealth();
      })
      .catch(() => {
        state.health = { healthy: false, nodes: [] };
        renderHealth();
      });
  }

  // ── загрузка карточки ──────────────────────────────────────────────────

  function showError(message) {
    el.header.hidden = true;
    el.grid.hidden = true;
    if (el.solutionPanel) el.solutionPanel.hidden = true;
    el.runLink.hidden = true;
    el.error.hidden = false;
    el.errorText.textContent = message;
    document.title = "Сценарий не найден — Walrus";
  }

  function loadCard() {
    return api("/api/scenarios/" + encodeURIComponent(ref))
      .then((card) => renderCard(card))
      .catch((err) => {
        setConn(false);
        showError(err.message || "Не удалось загрузить сценарий.");
      });
  }

  // ── копирование ────────────────────────────────────────────────────────

  function flashLabel(node, text) {
    if (!node) return;
    const previous = node.textContent;
    node.textContent = text;
    setTimeout(() => {
      node.textContent = previous;
    }, 1400);
  }

  function fallbackCopy(text, done) {
    const area = document.createElement("textarea");
    area.value = text;
    area.setAttribute("readonly", "");
    area.style.position = "fixed";
    area.style.opacity = "0";
    document.body.appendChild(area);
    area.select();
    try {
      document.execCommand("copy");
      done();
    } catch (_) {
      done();
    }
    document.body.removeChild(area);
  }

  function copyText(text, done) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done, () => fallbackCopy(text, done));
      return;
    }
    fallbackCopy(text, done);
  }

  function copyCommand() {
    if (!state.card) return;
    copyText("walrus run " + state.card.id, () => flashLabel(el.copyCliLabel, "Скопировано"));
  }

  // ── события ────────────────────────────────────────────────────────────

  el.hintList.addEventListener("click", (event) => {
    const btn = event.target.closest("[data-hint]");
    if (!btn || btn.disabled || state.active) return;
    const idx = Number(btn.dataset.hint);
    if (!Number.isInteger(idx) || state.revealed.has(idx)) return;
    state.revealed.add(idx);
    renderHints();
  });

  el.copyCli.addEventListener("click", copyCommand);

  el.solutionToggle.addEventListener("click", () => {
    if (state.active) return;
    state.solutionOpen = !state.solutionOpen;
    renderSolution();
  });

  el.pbCopy.addEventListener("click", () => {
    if (!state.card) return;
    copyText("walrus run " + state.card.id, () => {
      el.pbCopy.title = "Скопировано";
      el.pbCopy.setAttribute("aria-label", "Скопировано");
      setTimeout(() => {
        el.pbCopy.title = "Скопировать команду";
        el.pbCopy.setAttribute("aria-label", "Скопировать команду");
      }, 1400);
    });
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
    if (event.key === "Escape") {
      const tag = document.activeElement ? document.activeElement.tagName : "";
      if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return;
      location.href = "/catalog";
    }
  });

  // ── старт ──────────────────────────────────────────────────────────────

  loadCard();
  loadStatus();
  loadHealth();
  setInterval(loadStatus, 4000);
  setInterval(loadHealth, 15000);
})();
