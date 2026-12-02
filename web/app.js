// agent-bridge — фронтенд без фреймворков и сборки.
//
// Правило безопасности: данные с сервера вставляются в страницу только через
// textContent (см. el()). innerHTML используется в одном месте — для вывода
// ansi_up, который сам экранирует HTML (escape_html = true).
"use strict";

(() => {
  const TOKEN_KEY = "agent-bridge.token";
  const POLL_MS = 1500;
  const SCREEN_LINES = 200;

  // [имя клавиши в API, подпись на кнопке] — тот же белый список, что на сервере.
  const KEYS = [
    ["Enter", "⏎ Enter"], ["Escape", "Esc"], ["C-c", "Ctrl+C"],
    ["Up", "↑"], ["Down", "↓"], ["Left", "←"], ["Right", "→"],
    ["Tab", "Tab"], ["y", "y"], ["n", "n"], ["1", "1"], ["2", "2"], ["3", "3"],
  ];

  const $ = (id) => document.getElementById(id);

  const state = {
    session: null,      // открытая tmux-сессия
    pollTimer: null,
    polling: false,     // идёт ли сейчас запрос экрана (чтобы не накладывались)
    lastScreen: null,   // последний отрисованный экран (без изменений — без перерисовки)
    forceScroll: false, // прокрутить вниз при следующей отрисовке
    dir: "",            // текущая папка во вкладке «Файлы»
    templates: [],
  };

  // ---------- Токен (localStorage) ----------

  function getToken() {
    const raw = localStorage.getItem(TOKEN_KEY);
    if (!raw) return null;
    try {
      const t = JSON.parse(raw);
      if (Date.parse(t.expires_at) > Date.now()) return t.token;
    } catch { /* битое значение, удаляем ниже */ }
    localStorage.removeItem(TOKEN_KEY);
    return null;
  }

  function saveToken(resp) {
    localStorage.setItem(TOKEN_KEY, JSON.stringify({ token: resp.token, expires_at: resp.expires_at }));
  }

  // ---------- API ----------

  class ApiError extends Error {
    constructor(status, code, message) {
      super(message);
      this.status = status;
      this.code = code;
    }
  }

  async function api(method, path, body) {
    const headers = {};
    const token = getToken();
    if (token) headers.Authorization = "Bearer " + token;
    if (body !== undefined) headers["Content-Type"] = "application/json";

    let res;
    try {
      res = await fetch(path, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        cache: "no-store",
      });
    } catch {
      throw new ApiError(0, "network_error", "Нет связи с сервером");
    }

    if (res.status === 204) return null;
    let data = null;
    try { data = await res.json(); } catch { /* ответ не JSON */ }

    if (!res.ok) {
      if (res.status === 401 && path !== "/api/auth/login") {
        logout("Сессия истекла, войдите снова");
      }
      throw new ApiError(res.status, data?.error ?? "http_error", data?.message ?? `Ошибка ${res.status}`);
    }
    return data;
  }

  // ---------- Утилиты DOM ----------

  // el("li", {class: "item", onclick: fn}, "текст", childElement)
  // Строки-дети добавляются как текстовые узлы, а не как HTML, поэтому XSS невозможен.
  function el(tag, props = {}, ...children) {
    const node = document.createElement(tag);
    for (const [k, v] of Object.entries(props)) {
      if (v === undefined || v === null || v === false) continue;
      if (k === "class") node.className = v;
      else if (k === "text") node.textContent = v;
      else if (k.startsWith("on")) node.addEventListener(k.slice(2), v);
      else node.setAttribute(k, v === true ? "" : v);
    }
    for (const c of children) if (c !== null && c !== undefined && c !== false) node.append(c);
    return node;
  }

  const emptyItem = (text, isError = false) => el("li", { class: isError ? "empty error" : "empty", text });

  let toastTimer = null;
  function toast(message) {
    const t = $("toast");
    t.textContent = message;
    t.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, 4000);
  }

  function fmtDate(iso) {
    const d = new Date(iso);
    return Number.isNaN(d.getTime()) ? "" : d.toLocaleString("ru-RU", { dateStyle: "short", timeStyle: "short" });
  }

  function fmtSize(bytes) {
    if (bytes < 1024) return `${bytes} Б`;
    const units = ["КБ", "МБ", "ГБ"];
    let v = bytes / 1024, i = 0;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return `${v.toFixed(v < 10 ? 1 : 0)} ${units[i]}`;
  }

  const enc = encodeURIComponent;

  // ---------- Экраны: вход / приложение ----------

  function showLogin(message) {
    stopPolling();
    $("app-view").hidden = true;
    $("login-view").hidden = false;
    $("login-error").textContent = message || "";
  }

  function showApp() {
    $("login-view").hidden = true;
    $("app-view").hidden = false;
    switchTab("sessions");
  }

  function logout(message) {
    localStorage.removeItem(TOKEN_KEY);
    state.session = null;
    $("session-pane").hidden = true;
    $("session-list-pane").hidden = false;
    showLogin(message);
  }

  $("login-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const form = ev.currentTarget;
    const button = form.querySelector("button");
    button.disabled = true;
    $("login-error").textContent = "";
    try {
      const resp = await api("POST", "/api/auth/login", {
        username: form.elements.username.value.trim(),
        password: form.elements.password.value,
      });
      saveToken(resp);
      form.reset();
      showApp();
    } catch (e) {
      $("login-error").textContent = e.message;
    } finally {
      button.disabled = false;
    }
  });

  $("logout").addEventListener("click", () => logout());

  // ---------- Вкладки ----------

  function switchTab(name) {
    document.querySelectorAll("[data-tab]").forEach((b) => b.classList.toggle("active", b.dataset.tab === name));
    for (const t of ["sessions", "files", "templates", "audit"]) $("tab-" + t).hidden = t !== name;

    if (name === "sessions") {
      if (state.session) startPolling(); else loadSessions();
    } else {
      stopPolling();
    }
    if (name === "files") loadDir(state.dir);
    if (name === "templates") loadTemplates();
    if (name === "audit") loadAudit();
  }

  document.querySelectorAll("[data-tab]").forEach((b) => b.addEventListener("click", () => switchTab(b.dataset.tab)));

  // ---------- Сессии ----------

  async function loadSessions() {
    const list = $("session-list");
    try {
      const sessions = await api("GET", "/api/sessions");
      if (!sessions.length) {
        list.replaceChildren(emptyItem("Нет активных tmux-сессий"));
        return;
      }
      list.replaceChildren(...sessions.map((s) => el("li", { class: "item clickable", onclick: () => openSession(s.name) },
        el("span", { class: "name", text: s.name }),
        el("span", { class: "meta", text: `окон: ${s.windows}${s.attached ? " · подключена" : ""}` }),
      )));
    } catch (e) {
      list.replaceChildren(emptyItem(e.message, true));
    }
  }

  async function openSession(name) {
    state.session = name;
    state.lastScreen = null;
    state.forceScroll = true;
    $("session-title").textContent = name;
    $("screen").textContent = "Загрузка…";
    $("session-list-pane").hidden = true;
    $("session-pane").hidden = false;
    startPolling();
    if (!state.templates.length) await loadTemplates();
    renderTemplateChips();
  }

  function closeSession() {
    stopPolling();
    state.session = null;
    $("session-pane").hidden = true;
    $("session-list-pane").hidden = false;
    loadSessions();
  }

  $("back-to-sessions").addEventListener("click", closeSession);
  $("refresh-sessions").addEventListener("click", loadSessions);
  $("wrap-toggle").addEventListener("change", (ev) => $("screen").classList.toggle("wrap", ev.target.checked));

  // ---------- Экран: поллинг раз в 1.5 с ----------

  function startPolling() {
    stopPolling();
    pollScreen();
    state.pollTimer = setInterval(pollScreen, POLL_MS);
  }

  function stopPolling() {
    clearInterval(state.pollTimer);
    state.pollTimer = null;
  }

  // Обновить экран вскоре после отправки (не ждать следующего тика).
  const pollSoon = () => setTimeout(pollScreen, 300);

  async function pollScreen() {
    // Не опрашиваем, если вкладка браузера скрыта (экономим батарею и трафик).
    if (!state.session || state.polling || document.hidden) return;
    state.polling = true;
    const name = state.session;
    try {
      const screen = await api("GET", `/api/sessions/${enc(name)}/screen?lines=${SCREEN_LINES}`);
      if (state.session === name) renderScreen(screen.content);
    } catch (e) {
      if (e.status === 404) {
        toast(e.message);
        closeSession();
      } else if (e.status !== 401) {
        toast(e.message);
      }
    } finally {
      state.polling = false;
    }
  }

  document.addEventListener("visibilitychange", () => { if (!document.hidden) pollScreen(); });

  function renderScreen(content) {
    if (content === state.lastScreen) return; // ничего не изменилось
    state.lastScreen = content;

    const pre = $("screen");
    // Прокручиваем вниз, только если пользователь и так был внизу:
    // иначе нельзя было бы спокойно читать историю, пока агент пишет.
    const nearBottom = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 60;
    pre.innerHTML = ansiToHtml(content);
    if (nearBottom || state.forceScroll) {
      pre.scrollTop = pre.scrollHeight;
      state.forceScroll = false;
    }
  }

  // 16 базовых цветов, читаемых на тёмном фоне (палитра терминала VS Code).
  // У ansi_up по умолчанию синий — rgb(0,0,187), и на чёрном он почти не виден.
  const PALETTE = [
    [[0, 0, 0], [205, 49, 49], [13, 188, 121], [229, 229, 16], [36, 114, 200], [188, 63, 188], [17, 168, 205], [229, 229, 229]],
    [[102, 102, 102], [241, 76, 76], [35, 209, 139], [245, 245, 67], [59, 142, 234], [214, 112, 214], [41, 184, 219], [255, 255, 255]],
  ];

  function ansiToHtml(text) {
    if (typeof window.AnsiUp === "function") {
      const au = new window.AnsiUp();
      au.escape_html = true;  // явно: < > & " ' превращаются в сущности
      au.use_classes = false; // цвета через style="color:rgb(...)"
      // Меняем rgb у объектов палитры; 256-цветная палитра ссылается на те же объекты.
      au.ansi_colors?.forEach((row, i) => row.forEach((c, j) => { if (PALETTE[i]?.[j]) c.rgb = PALETTE[i][j]; }));
      return au.ansi_to_html(text);
    }
    // CDN недоступен: показываем текст без цветов.
    const tmp = document.createElement("div");
    tmp.textContent = text.replace(/\x1b\[[0-9;:]*m/g, "");
    return tmp.innerHTML;
  }

  // ---------- Клавиши и отправка промпта ----------

  $("keys").replaceChildren(...KEYS.map(([key, label]) =>
    el("button", { type: "button", class: "key", onclick: () => sendKey(key) }, label)));

  async function sendKey(key) {
    if (!state.session) return;
    try {
      await api("POST", `/api/sessions/${enc(state.session)}/keys`, { key });
      pollSoon();
    } catch (e) {
      toast(e.message);
    }
  }

  $("send-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const ta = $("prompt");
    const text = ta.value;
    if (!text.trim() || !state.session) return;
    const button = $("send-button");
    button.disabled = true;
    try {
      await api("POST", `/api/sessions/${enc(state.session)}/send`, { text });
      ta.value = "";
      state.forceScroll = true;
      pollSoon();
    } catch (e) {
      toast(e.message);
    } finally {
      button.disabled = false;
    }
  });

  // Ctrl+Enter / Cmd+Enter — отправить (удобно с клавиатуры).
  $("prompt").addEventListener("keydown", (ev) => {
    if (ev.key === "Enter" && (ev.ctrlKey || ev.metaKey)) {
      ev.preventDefault();
      $("send-form").requestSubmit();
    }
  });

  function renderTemplateChips() {
    $("template-chips").replaceChildren(...state.templates.map((t) =>
      el("button", {
        type: "button",
        class: "chip",
        title: t.body,
        onclick: () => {
          const ta = $("prompt");
          ta.value = ta.value ? `${ta.value}\n${t.body}` : t.body;
          ta.focus();
        },
      }, t.title)));
  }

  // ---------- Файлы ----------

  function parentDir(dir) {
    const i = dir.lastIndexOf("/");
    return i < 0 ? "" : dir.slice(0, i);
  }

  function renderCrumbs(dir) {
    const crumbs = [el("button", { type: "button", class: "crumb", onclick: () => loadDir("") }, "workspace")];
    let acc = "";
    for (const part of dir ? dir.split("/") : []) {
      acc = acc ? `${acc}/${part}` : part;
      const target = acc;
      crumbs.push("/", el("button", { type: "button", class: "crumb", onclick: () => loadDir(target) }, part));
    }
    $("breadcrumbs").replaceChildren(...crumbs);
  }

  const downloadButton = (path) =>
    el("button", { type: "button", class: "ghost small", title: "Скачать", onclick: () => download(path) }, "⬇");

  async function loadDir(dir) {
    state.dir = dir;
    $("changes-list").hidden = true;
    renderCrumbs(dir);
    const list = $("file-list");
    try {
      const data = await api("GET", `/api/files?dir=${enc(dir)}`);
      const items = data.entries.map((e) => e.is_dir
        ? el("li", { class: "item clickable", onclick: () => loadDir(e.path) },
          el("span", { class: "name", text: `📁 ${e.name}` }),
          el("span", { class: "meta", text: fmtDate(e.mod_time) }))
        : el("li", { class: "item" },
          el("span", { class: "name", text: e.name }),
          el("span", { class: "meta", text: `${fmtSize(e.size)} · ${fmtDate(e.mod_time)}` }),
          downloadButton(e.path)));
      if (dir) {
        items.unshift(el("li", { class: "item clickable", onclick: () => loadDir(parentDir(dir)) },
          el("span", { class: "name", text: "↩ .." })));
      }
      list.replaceChildren(...(items.length ? items : [emptyItem("Папка пуста")]));
    } catch (e) {
      list.replaceChildren(emptyItem(e.message, true));
    }
  }

  $("show-changes").addEventListener("click", async () => {
    const list = $("changes-list");
    list.hidden = false;
    list.replaceChildren(emptyItem("Загрузка…"));
    try {
      const data = await api("GET", `/api/files/changes?dir=${enc(state.dir)}`);
      if (!data.changes.length) {
        list.replaceChildren(emptyItem("Изменений нет"));
        return;
      }
      list.replaceChildren(...data.changes.map((ch) => el("li", { class: "item" },
        el("code", { class: "status", text: ch.status }),
        el("span", { class: "name", text: ch.orig_path ? `${ch.orig_path} → ${ch.path}` : ch.path }),
        ch.status.includes("D") ? null : downloadButton(ch.path))));
    } catch (e) {
      list.replaceChildren(emptyItem(e.message, true));
    }
  });

  // Скачивание: получаем одноразовую ссылку (с Bearer-токеном), затем
  // браузер качает файл сам, нативно и потоком.
  async function download(path) {
    try {
      const link = await api("POST", "/api/files/download-link", { path });
      const a = el("a", { href: link.url, download: true, hidden: true });
      document.body.append(a);
      a.click();
      a.remove();
    } catch (e) {
      toast(e.message);
    }
  }

  // ---------- Шаблоны ----------

  async function loadTemplates() {
    try {
      state.templates = await api("GET", "/api/templates");
    } catch (e) {
      toast(e.message);
      return;
    }
    renderTemplates();
    renderTemplateChips();
  }

  function renderTemplates() {
    const list = $("template-list");
    if (!state.templates.length) {
      list.replaceChildren(emptyItem("Шаблонов пока нет"));
      return;
    }
    list.replaceChildren(...state.templates.map((t) => el("li", { class: "item template" },
      el("div", { class: "grow" },
        el("div", { class: "name", text: t.title }),
        el("div", { class: "body", text: t.body })),
      el("button", { type: "button", class: "ghost small", title: "Изменить", onclick: () => editTemplate(t) }, "✎"),
      el("button", { type: "button", class: "ghost small danger", title: "Удалить", onclick: () => deleteTemplate(t) }, "✕"))));
  }

  function editTemplate(t) {
    // form.elements.X, а не form.X: у <form> есть встроенные свойства id и title,
    // и form.title вернул бы атрибут формы, а не поле ввода.
    const f = $("template-form").elements;
    f.id.value = t.id;
    f.title.value = t.title;
    f.body.value = t.body;
    $("template-submit").textContent = "Сохранить";
    $("template-cancel").hidden = false;
    f.title.focus();
  }

  function resetTemplateForm() {
    const form = $("template-form");
    form.reset();
    form.elements.id.value = "";
    $("template-submit").textContent = "Добавить";
    $("template-cancel").hidden = true;
  }

  async function deleteTemplate(t) {
    if (!confirm(`Удалить шаблон «${t.title}»?`)) return;
    try {
      await api("DELETE", `/api/templates/${t.id}`);
      await loadTemplates();
    } catch (e) {
      toast(e.message);
    }
  }

  $("template-cancel").addEventListener("click", resetTemplateForm);

  $("template-form").addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const f = ev.currentTarget.elements;
    const body = { title: f.title.value, body: f.body.value };
    try {
      if (f.id.value) await api("PUT", `/api/templates/${enc(f.id.value)}`, body);
      else await api("POST", "/api/templates", body);
      resetTemplateForm();
      await loadTemplates();
    } catch (e) {
      toast(e.message);
    }
  });

  // ---------- Аудит ----------

  async function loadAudit() {
    const list = $("audit-list");
    try {
      const items = await api("GET", "/api/audit?limit=50");
      list.replaceChildren(...(items.length ? items.map((a) => el("li", { class: "item audit" },
        el("div", { class: "meta", text: `${fmtDate(a.created_at)} · ${a.action_type} · ${a.session_name}` }),
        el("div", { class: "body", text: a.payload }))) : [emptyItem("Журнал пуст")]));
    } catch (e) {
      list.replaceChildren(emptyItem(e.message, true));
    }
  }

  $("refresh-audit").addEventListener("click", loadAudit);

  // ---------- Старт ----------

  if (getToken()) showApp(); else showLogin();
})();
