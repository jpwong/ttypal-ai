const $ = (selector, root = document) => root.querySelector(selector);
const $$ = (selector, root = document) => Array.from(root.querySelectorAll(selector));

const els = {
  dot: $("#dot"),
  tabs: $("#tabs"),
  newtab: $("#newtab"),
  coreLabel: $("#core-label"),
  panes: $("#panes"),
  toasts: $("#toasts"),
  launcherTemplate: $("#launcher-template"),
  sessionTemplate: $("#session-template"),
};

const state = {
  tabs: [],
  active: null,
  sessions: [],
  status: null,
  ready: false,
  settings: {},
  seq: 0,
  refreshing: false,
};

const CUSTOM_VALUE = "__custom__";

// pendingSetup holds a one-shot install warning until the first launcher page
// renders it. New tabs created later start clean.
let pendingSetup = "";

// The launcher form is persisted per user, not per tab: a new tab and the next
// launch start from the last state the user edited.
let settingsTimer = null;
const SETTINGS_TEXT_FIELDS = [
  "session", "vid", "pid", "serial_number", "log_dir", "log_rotate_mb",
  "log_keep", "log_time_format", "last_n", "duration",
  "attach_session", "bridge_session", "bridge_endpoint",
];
const SETTINGS_CHECK_FIELDS = ["log_timestamps", "no_api", "write", "attach_write", "bridge_write"];

let api = null;

// The Wails runtime module defines the global; wait for it so app.js can run
// as a module without depending on script order internals.
async function runtime() {
  if (api) return api;
  for (let i = 0; i < 200; i++) {
    if (window.wails && window.wails.Call) {
      api = window.wails;
      return api;
    }
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  throw new Error("Wails runtime is not available");
}

const call = async (name, ...args) => (await runtime()).Call.ByName(name, ...args);

const message = (err) => (err && err.message ? err.message : String(err));

function toast(text, kind = "error", ms = 6000) {
  const el = document.createElement("div");
  el.className = "toast" + (kind === "ok" ? " ok" : "");
  el.textContent = text;
  els.toasts.append(el);
  setTimeout(() => el.remove(), ms);
}

function fmtNumber(n) {
  return Number(n || 0).toLocaleString();
}

function fmtStarted(s) {
  if (!s) return "—";
  const d = new Date(s);
  if (Number.isNaN(d.getTime())) return s;
  return d.toLocaleString();
}

function activeTab() {
  return state.tabs.find((tab) => tab.id === state.active) || null;
}

/* ---- tab strip ---- */

function renderTabs() {
  els.tabs.textContent = "";
  for (const tab of state.tabs) {
    const el = document.createElement("div");
    el.className = "tab" + (tab.id === state.active ? " active" : "");
    el.dataset.tabId = String(tab.id);
    el.setAttribute("role", "tab");
    el.tabIndex = tab.id === state.active ? 0 : -1;
    el.title = tab.title;

    const icon = document.createElement("span");
    if (tab.kind === "session") {
      icon.className = "tab-dot " + (tab.status || "connecting");
    } else {
      icon.className = "tab-glyph";
      icon.textContent = "▤";
    }

    const label = document.createElement("span");
    label.className = "tab-label";
    label.textContent = tab.title;

    const close = document.createElement("button");
    close.type = "button";
    close.className = "tab-close";
    close.dataset.close = String(tab.id);
    close.title = "Close tab";
    close.setAttribute("aria-label", "Close " + tab.title);
    close.textContent = "×";

    el.append(icon, label, close);
    els.tabs.append(el);
  }
}

function updateTabDot(tab) {
  const el = els.tabs.querySelector(`[data-tab-id="${tab.id}"]`);
  const dot = el && el.querySelector(".tab-dot");
  if (dot) dot.className = "tab-dot " + (tab.status || "connecting");
}

function addTab(tab, activate) {
  state.tabs.push(tab);
  els.panes.append(tab.pane);
  tab.pane.hidden = true;
  renderTabs();
  if (activate) activateTab(tab.id);
}

function activateTab(id) {
  const tab = state.tabs.find((item) => item.id === id);
  if (!tab) return;
  state.active = id;
  for (const item of state.tabs) {
    if (item.pane) item.pane.hidden = item.id !== id;
  }
  renderTabs();
  const el = els.tabs.querySelector(`[data-tab-id="${id}"]`);
  if (el) el.scrollIntoView({ block: "nearest", inline: "nearest" });
  syncWindowTitle();
}

function closeTab(id) {
  const index = state.tabs.findIndex((tab) => tab.id === id);
  if (index < 0) return;
  const [tab] = state.tabs.splice(index, 1);
  if (tab.pane) tab.pane.remove();
  if (state.tabs.length === 0) {
    state.active = null;
    newLauncherTab();
    return;
  }
  if (state.active === id) {
    const next = state.tabs[Math.min(index, state.tabs.length - 1)];
    activateTab(next.id);
  } else {
    renderTabs();
  }
}

function cycleTab(direction) {
  const index = state.tabs.findIndex((tab) => tab.id === state.active);
  if (index < 0) return;
  const next = (index + direction + state.tabs.length) % state.tabs.length;
  activateTab(state.tabs[next].id);
}

function syncWindowTitle() {
  const tab = activeTab();
  const title = tab ? `${tab.title} — ttypal desktop` : "ttypal desktop";
  document.title = title;
  call("main.SessionService.SetTitle", title).catch(() => {});
}

/* ---- launcher tab ---- */

function newLauncherTab({ activate = true } = {}) {
  const pane = els.launcherTemplate.content.firstElementChild.cloneNode(true);
  const tab = {
    id: ++state.seq,
    kind: "launcher",
    title: "New session",
    pane,
    page: "local",
  };
  initLauncher(tab);
  addTab(tab, activate);
  return tab;
}

function initLauncher(tab) {
  const pane = tab.pane;
  for (const button of $$(".nav-item", pane)) {
    button.addEventListener("click", () => showPage(tab, button.dataset.page));
  }
  for (const form of $$("form", pane)) {
    form.addEventListener("submit", (event) => {
      event.preventDefault();
      if (form.dataset.mode === "pair") pairInvite(tab, form);
      else startSession(tab, form);
    });
  }
  pane.addEventListener("click", (event) => {
    const link = event.target.closest("[data-page-link]");
    if (link) {
      showPage(tab, link.dataset.pageLink);
      return;
    }
    const action = event.target.closest("[data-act]");
    if (!action) return;
    if (action.dataset.act === "open") openSession(action.dataset.name);
    if (action.dataset.act === "stop") stopSession(action.dataset.name);
    if (action.dataset.act === "ports") loadPorts(tab);
    if (action.dataset.act === "connections") loadConnections(tab);
    if (action.dataset.act === "endpoints") {
      loadEndpoints(tab, tab.page === "bridge" ? "bridge" : "attach", true);
    }
  });

  const portSelect = $('[data-field="port-select"]', pane);
  if (portSelect) {
    portSelect.addEventListener("change", () => {
      const manual = $('[data-field="port"]', pane);
      const custom = portSelect.value === CUSTOM_VALUE;
      manual.hidden = !custom;
      if (custom) {
        if (manual.value === "auto") manual.value = "";
        manual.focus();
      }
      syncSerialSummary(tab);
    });
  }

  const baudSelect = $('[data-field="baud-select"]', pane);
  if (baudSelect) {
    baudSelect.addEventListener("change", () => {
      const custom = $("[data-baud-custom]", pane);
      custom.hidden = baudSelect.value !== CUSTOM_VALUE;
      if (!custom.hidden) $('[data-field="baud"]', pane).focus();
      syncSerialSummary(tab);
    });
  }

  const manualPort = $('[data-field="port"]', pane);
  if (manualPort) manualPort.addEventListener("input", () => syncSerialSummary(tab));
  const customBaud = $('[data-field="baud"]', pane);
  if (customBaud) customBaud.addEventListener("input", () => syncSerialSummary(tab));

  for (const name of ["vid", "pid", "serial_number"]) {
    const el = field(pane, name);
    if (el) {
      el.addEventListener("input", () => {
        if (tab.ports) renderPorts(tab, tab.ports, true);
      });
    }
  }

  const attachMode = field(pane, "attach_mode");
  if (attachMode) attachMode.addEventListener("change", () => syncWriteInputs(pane));

  // Typing is on by default; a manual uncheck survives a ro/rw toggle instead
  // of silently coming back.
  for (const el of $$('input[data-field$="write"]', pane)) {
    el.addEventListener("change", () => {
      el.dataset.userSet = "1";
    });
  }

  const attachConnection = field(pane, "attach_connection");
  if (attachConnection) attachConnection.addEventListener("change", () => loadEndpoints(tab, "attach", true));

  const attachPlatform = field(pane, "attach_platform");
  if (attachPlatform) attachPlatform.addEventListener("change", () => renderAttachEndpoints(tab));

  const bridgeConnection = field(pane, "bridge_connection");
  if (bridgeConnection) bridgeConnection.addEventListener("change", () => loadEndpoints(tab, "bridge", true));

  const bridgePlatform = field(pane, "bridge_platform");
  if (bridgePlatform) bridgePlatform.addEventListener("change", () => updateBridgeEndpointHint(tab));

  pane.addEventListener("input", () => scheduleSettingsSave(pane));
  pane.addEventListener("change", () => scheduleSettingsSave(pane));
  applySettings(tab);

  applyStatus(tab);
  showPage(tab, tab.page);
  renderSessions(tab);
  renderConnections(tab);
  loadPorts(tab);
  loadConnections(tab);
  loadDefaults(tab);
}

function showPage(tab, page) {
  tab.page = page;
  for (const button of $$(".nav-item", tab.pane)) {
    button.classList.toggle("active", button.dataset.page === page);
  }
  for (const panel of $$("[data-page-panel]", tab.pane)) {
    panel.hidden = panel.dataset.pagePanel !== page;
  }
  if (page === "sessions") renderSessions(tab);
  if (page === "local" || page === "bridge") syncSerialSummary(tab);
  if (page === "remote") loadEndpoints(tab, "attach");
  if (page === "bridge") loadEndpoints(tab, "bridge");
}

function applyStatus(tab) {
  const pane = tab.pane;
  const core = $("[data-core]", pane);
  const caps = $("[data-caps]", pane);
  const notice = $("[data-notice]", pane);
  const st = state.status;
  if (!st) {
    core.textContent = "core…";
    return;
  }
  if (st.ready) {
    core.textContent = `core ${st.version}`;
    core.title = st.core;
    const capabilities = Array.isArray(st.capabilities) ? st.capabilities : [];
    caps.textContent = `protocol ${st.protocol} · ${capabilities.includes("web-write") ? "typable console" : "read-only console"}`;
    caps.title = "Remote-serial wire protocol version (not the app version)";
    // Install warnings are one-shot: show them on the first launcher page of
    // this launch, not again on every new tab.
    if (pendingSetup) {
      notice.hidden = false;
      notice.textContent = pendingSetup;
      pendingSetup = "";
    } else {
      notice.hidden = true;
    }
  } else {
    core.textContent = "core unavailable";
    core.title = st.error || "";
    caps.textContent = "";
    notice.hidden = false;
    notice.textContent = st.error || "No usable ttypal binary was found.";
  }
  for (const button of $$("[data-start]", pane)) button.disabled = !st.ready;
  syncWriteInputs(pane);
}

function syncWriteInputs(pane) {
  const canWrite = coreCapability("web-write");
  const attachMode = field(pane, "attach_mode");
  for (const el of $$('input[data-field$="write"]', pane)) {
    let enabled = canWrite;
    if (el.dataset.field === "attach_write" && attachMode && attachMode.value === "ro") {
      enabled = false;
    }
    el.disabled = !enabled;
    if (!enabled) {
      el.checked = false;
    } else if (el.dataset.userSet !== "1") {
      el.checked = true;
    }
    const label = el.closest(".check");
    if (label) {
      label.title = enabled
        ? "Typing in the browser console maps to --web-write"
        : canWrite
          ? "Only rw attach sessions can allow browser typing"
          : "This ttypal core does not support --web-write";
    }
  }
}

function field(pane, name) {
  return $(`[data-field="${name}"]`, pane);
}

function textValue(pane, name) {
  const el = field(pane, name);
  return el ? el.value.trim() : "";
}

function checkedValue(pane, name) {
  const el = field(pane, name);
  return !!(el && el.checked);
}

function numberOrNull(pane, name) {
  const raw = textValue(pane, name);
  if (raw === "") return null;
  const n = Number(raw);
  return Number.isFinite(n) ? n : null;
}

// One start request is collected from the whole launcher pane: the Local page
// supplies port/baud for client and bridge, the Relay pages supply the target,
// and the Advanced page adds optional flags.
function collectRequest(pane, mode = "client") {
  const attach = mode === "attach";
  const bridge = mode === "bridge";
  return {
    mode,
    port: selectedPort(pane),
    baud: selectedBaud(pane),
    session: attach
      ? textValue(pane, "attach_session")
      : bridge
        ? textValue(pane, "bridge_session")
        : textValue(pane, "session"),
    write: attach
      ? checkedValue(pane, "attach_write")
      : bridge
        ? checkedValue(pane, "bridge_write")
        : checkedValue(pane, "write"),
    connection: attach
      ? textValue(pane, "attach_connection")
      : bridge
        ? textValue(pane, "bridge_connection")
        : "",
    platform: attach
      ? textValue(pane, "attach_platform")
      : bridge
        ? textValue(pane, "bridge_platform")
        : "",
    endpoint: attach
      ? textValue(pane, "attach_endpoint")
      : bridge
        ? textValue(pane, "bridge_endpoint")
        : "",
    remote_mode: attach ? textValue(pane, "attach_mode") : "",
    share: bridge ? textValue(pane, "share") : "",
    vid: textValue(pane, "vid"),
    pid: textValue(pane, "pid"),
    serial_number: textValue(pane, "serial_number"),
    log_dir: textValue(pane, "log_dir"),
    log_rotate_mb: numberOrNull(pane, "log_rotate_mb"),
    log_keep: numberOrNull(pane, "log_keep"),
    log_timestamps: checkedValue(pane, "log_timestamps"),
    log_time_format: textValue(pane, "log_time_format"),
    last_n: numberOrNull(pane, "last_n"),
    no_api: checkedValue(pane, "no_api"),
    duration: textValue(pane, "duration"),
  };
}

function coreCapability(name) {
  const caps = state.status && state.status.capabilities;
  return !!(state.status && state.status.ready && Array.isArray(caps) && caps.includes(name));
}

function addOption(select, value, label) {
  const option = document.createElement("option");
  option.value = value;
  option.textContent = label;
  select.append(option);
}

function portLabel(row) {
  const details = [];
  if (row.vid && row.pid) details.push(`${row.vid}:${row.pid}`);
  if (row.product) details.push(row.product);
  else if (row.serial_number) details.push(`sn ${row.serial_number}`);
  return details.length ? `${row.port} — ${details.join(" · ")}` : row.port;
}

function selectedPort(pane) {
  const select = field(pane, "port-select");
  if (!select || select.hidden) return textValue(pane, "port") || "auto";
  if (select.value === CUSTOM_VALUE) return textValue(pane, "port");
  return select.value || "auto";
}

function selectedBaud(pane) {
  const select = field(pane, "baud-select");
  if (!select) return Number(textValue(pane, "baud")) || 0;
  if (select.value === CUSTOM_VALUE) return Number(textValue(pane, "baud")) || 0;
  return Number(select.value) || 0;
}

async function loadPorts(tab) {
  if (tab.kind !== "launcher" || !tab.pane) return;
  if (!coreCapability("ports-json")) {
    tab.ports = [];
    renderPorts(tab, [], false);
    return;
  }
  const button = $('[data-act="ports"]', tab.pane);
  if (button) button.disabled = true;
  try {
    const rows = await call("main.SessionService.Ports");
    tab.ports = Array.isArray(rows) ? rows : [];
    renderPorts(tab, tab.ports, true);
  } catch (err) {
    tab.ports = [];
    renderPorts(tab, [], true, message(err));
  } finally {
    if (button) button.disabled = false;
  }
}

async function loadDefaults(tab) {
  if (tab.kind !== "launcher" || !tab.pane) return;
  if (!coreCapability("defaults-json")) return;
  try {
    const res = await call("main.SessionService.Defaults");
    const dir = res && res.log_dir ? res.log_dir : "";
    if (!dir) return;
    const input = field(tab.pane, "log_dir");
    if (input) {
      if (!input.value) input.value = dir;
      input.placeholder = dir;
      input.title = "This is the core's default log directory; copy it into a file browser.";
    }
  } catch (err) {
    // Leave the field empty; the core falls back to its own default.
  }
}

function autoPortInfo(pane, rows) {
  const vid = textValue(pane, "vid").toLowerCase();
  const pid = textValue(pane, "pid").toLowerCase();
  const serial = textValue(pane, "serial_number");
  const matches = rows.filter((row) => row.usb
    && (!vid || (row.vid || "").toLowerCase() === vid)
    && (!pid || (row.pid || "").toLowerCase() === pid)
    && (!serial || (row.serial_number || "") === serial));
  return { matches, port: matches.length === 1 ? matches[0].port : "" };
}

function renderPorts(tab, rows, supported, error = "") {
  const pane = tab.pane;
  if (!pane) return;
  const select = $('[data-field="port-select"]', pane);
  const manual = $('[data-field="port"]', pane);
  const hint = $("[data-port-hint]", pane);
  const refresh = $('[data-act="ports"]', pane);
  if (!select || !manual) return;

  if (!supported) {
    select.hidden = true;
    manual.hidden = false;
    if (!manual.value) manual.value = select.dataset.want || "auto";
    if (refresh) refresh.hidden = true;
    if (hint) {
      hint.className = "field-hint";
      hint.textContent = state.ready
        ? "This core does not support port discovery; type a device path."
        : "Core unavailable; type a device path.";
    }
    return;
  }

  if (refresh) refresh.hidden = false;
  select.hidden = false;

  const previous = select.value || select.dataset.want || "";
  const auto = autoPortInfo(pane, rows);
  const autoLabel = auto.port
    ? `auto → ${auto.port}`
    : auto.matches.length > 1
      ? `auto — ${auto.matches.length} USB matches (ambiguous)`
      : "auto — no USB match";
  select.textContent = "";
  addOption(select, "auto", autoLabel);
  for (const row of rows) addOption(select, row.port, portLabel(row));
  addOption(select, CUSTOM_VALUE, "custom…");

  let value;
  if (previous === "auto" || previous === CUSTOM_VALUE) value = previous;
  else if (previous && rows.some((row) => row.port === previous)) value = previous;
  else if (previous) value = CUSTOM_VALUE;
  else if (auto.port) value = auto.port;
  else if (rows.length) value = (rows.find((row) => row.usb) || rows[0]).port;
  else value = CUSTOM_VALUE;
  select.value = value;

  const custom = value === CUSTOM_VALUE;
  manual.hidden = !custom;
  if (custom && (!manual.value || manual.value === "auto")) {
    manual.value = previous === CUSTOM_VALUE ? "" : previous;
  }

  if (hint) {
    hint.className = "field-hint" + (error ? " error" : "");
    if (error) {
      hint.textContent = `port discovery failed: ${error}`;
    } else if (rows.length === 0) {
      hint.textContent = "No serial ports detected; refresh or choose custom.";
    } else {
      const parts = [`${rows.length} port${rows.length === 1 ? "" : "s"} detected`];
      if (auto.port) parts.push(`auto → ${auto.port}`);
      else if (auto.matches.length > 1) parts.push(`auto ambiguous (${auto.matches.length} USB ports)`);
      else parts.push("no USB port for auto");
      hint.textContent = parts.join(" · ");
    }
  }
}

/* ---- persisted launcher form ---- */

function hasOption(select, value) {
  return Array.from(select.options).some((option) => option.value === value);
}

// applySettings prefills a fresh pane. Dynamic selects (ports, profiles,
// endpoints) are only populated after an async call, so their desired value is
// parked in data-want and the matching render function picks it up once the
// options exist.
function applySettings(tab) {
  const pane = tab.pane;
  const saved = state.settings || {};
  for (const name of SETTINGS_TEXT_FIELDS) {
    const el = field(pane, name);
    if (el && typeof saved[name] === "string" && saved[name] !== "") el.value = saved[name];
  }
  for (const name of SETTINGS_CHECK_FIELDS) {
    const el = field(pane, name);
    if (el && typeof saved[name] === "boolean") {
      el.checked = saved[name];
      // A restored value is an explicit choice: syncWriteInputs must not flip
      // it when an attach session toggles between rw and ro.
      el.dataset.userSet = "1";
    }
  }
  for (const name of ["share", "attach_mode"]) {
    const el = field(pane, name);
    if (el && typeof saved[name] === "string" && hasOption(el, saved[name])) el.value = saved[name];
  }

  const baudSelect = field(pane, "baud-select");
  if (baudSelect && typeof saved.baud === "number" && saved.baud > 0) {
    const value = String(saved.baud);
    if (hasOption(baudSelect, value)) {
      baudSelect.value = value;
    } else {
      baudSelect.value = CUSTOM_VALUE;
      const input = field(pane, "baud");
      if (input) input.value = value;
      const custom = $("[data-baud-custom]", pane);
      if (custom) custom.hidden = false;
    }
  }

  const wants = {
    "port-select": saved.port,
    attach_connection: saved.attach_connection,
    attach_platform: saved.attach_platform,
    attach_endpoint: saved.attach_endpoint,
    bridge_connection: saved.bridge_connection,
    bridge_platform: saved.bridge_platform,
  };
  for (const [name, value] of Object.entries(wants)) {
    const el = field(pane, name);
    if (el && typeof value === "string" && value) el.dataset.want = value;
  }
  syncWriteInputs(pane);
}

// collectSettings reads the whole form back as plain values. A select that has
// not been populated yet keeps the previous saved value instead of overwriting
// it with an empty selection.
function collectSettings(pane) {
  const saved = state.settings || {};
  const live = (name) => {
    const el = field(pane, name);
    if (!el) return "";
    if (el.tagName === "SELECT" && el.options.length === 0) return "";
    return el.value;
  };
  const keep = (name) => live(name) || saved[name] || "";
  const portSelect = field(pane, "port-select");
  const port = portSelect && !portSelect.hidden && portSelect.options.length
    ? selectedPort(pane)
    : textValue(pane, "port") || saved.port || "auto";

  const fields = {
    port,
    baud: selectedBaud(pane),
    attach_connection: keep("attach_connection"),
    attach_platform: keep("attach_platform"),
    attach_endpoint: keep("attach_endpoint"),
    bridge_connection: keep("bridge_connection"),
    bridge_platform: keep("bridge_platform"),
    share: live("share"),
    attach_mode: live("attach_mode"),
  };
  for (const name of SETTINGS_TEXT_FIELDS) fields[name] = textValue(pane, name);
  for (const name of SETTINGS_CHECK_FIELDS) fields[name] = checkedValue(pane, name);
  return fields;
}

async function saveSettings(pane) {
  const fields = collectSettings(pane);
  state.settings = fields;
  try {
    await call("main.SettingsService.Save", fields);
  } catch (err) {
    // Losing the form state is not worth interrupting a session start.
  }
}

function scheduleSettingsSave(pane) {
  clearTimeout(settingsTimer);
  settingsTimer = setTimeout(() => saveSettings(pane), 400);
}

async function loadSettings() {
  try {
    const res = await call("main.SettingsService.Load");
    state.settings = res && typeof res === "object" ? res : {};
  } catch (err) {
    state.settings = {};
  }
}

/* ---- relay pages: profiles, catalogs and pairing ---- */

function setCatalogMessage(tab, kind, text, kindClass = "") {
  const el = $(kind === "attach" ? "[data-msg-attach]" : "[data-msg-bridge]", tab.pane);
  if (!el) return;
  el.className = "hint-line" + (kindClass ? " " + kindClass : "");
  el.textContent = text;
}

function setRelayHint(tab, text, kindClass = "") {
  for (const el of $$("[data-relay-hint]", tab.pane)) {
    el.className = "hint-line" + (kindClass ? " " + kindClass : "");
    el.textContent = text;
  }
}

function currentConnection(tab, kind) {
  const select = field(tab.pane, kind === "attach" ? "attach_connection" : "bridge_connection");
  return select ? select.value : "";
}

async function loadConnections(tab) {
  if (tab.kind !== "launcher" || !tab.pane) return;
  if (!coreCapability("connections-json")) {
    tab.connections = { supported: false, connections: [] };
    renderConnections(tab);
    return;
  }
  try {
    const res = await call("main.SessionService.Connections");
    tab.connections = {
      supported: true,
      default: res.default || "",
      path: res.path || "",
      connections: Array.isArray(res.connections) ? res.connections : [],
    };
  } catch (err) {
    tab.connections = { supported: true, error: message(err), connections: [] };
  }
  renderConnections(tab);
}

function renderConnections(tab) {
  const pane = tab.pane;
  if (!pane) return;
  const info = tab.connections || { supported: false, connections: [] };
  const list = Array.isArray(info.connections) ? info.connections : [];
  const hasProfiles = list.length > 0;

  for (const name of ["attach_connection", "bridge_connection"]) {
    const select = field(pane, name);
    if (!select) continue;
    const previous = select.value || select.dataset.want || "";
    select.textContent = "";
    if (!info.supported) {
      addOption(select, "", "core does not support profiles");
      select.disabled = true;
    } else if (!hasProfiles) {
      addOption(select, "", "pair a relay first");
      select.disabled = true;
    } else {
      select.disabled = false;
      for (const profile of list) {
        addOption(select, profile.name, profile.relay_url ? `${profile.name} — ${profile.relay_url}` : profile.name);
      }
      const wanted = list.some((profile) => profile.name === previous)
        ? previous
        : list.some((profile) => profile.name === info.default)
          ? info.default
          : list[0].name;
      select.value = wanted;
    }
  }

  if (!info.supported) {
    setRelayHint(tab, "This core does not support relay profiles (connections --json); update ttypal.", "error");
  } else if (info.error) {
    setRelayHint(tab, `profiles: ${info.error}`, "error");
  } else if (!hasProfiles) {
    setRelayHint(tab, "No relay profiles yet; import an invite on the Pair page.", "");
  } else {
    setRelayHint(tab, "");
  }

  const pairButton = $("[data-pair]", pane);
  if (pairButton) {
    const supported = coreCapability("pair-json");
    pairButton.disabled = !supported;
    if (!supported) {
      setFormMessage(pairButton.closest("form"), "This core does not support pair --json; update ttypal.", "error");
    }
  }

  if (tab.page === "remote") loadEndpoints(tab, "attach");
  if (tab.page === "bridge") loadEndpoints(tab, "bridge");
}

function clearAttachCatalog(tab) {
  const platform = field(tab.pane, "attach_platform");
  const endpoint = field(tab.pane, "attach_endpoint");
  for (const select of [platform, endpoint]) {
    if (!select) continue;
    select.textContent = "";
    addOption(select, "", "—");
    select.disabled = true;
  }
}

function clearBridgeCatalog(tab) {
  const select = field(tab.pane, "bridge_platform");
  if (!select) return;
  select.textContent = "";
  addOption(select, "", "—");
  select.disabled = true;
  updateBridgeEndpointHint(tab);
}

async function loadEndpoints(tab, kind, force = false) {
  const pane = tab.pane;
  if (!pane) return;
  const name = currentConnection(tab, kind);
  const cache = kind === "attach" ? tab.attachCatalog : tab.bridgeCatalog;
  if (!force && cache && cache.connection === name) {
    if (kind === "attach") renderAttachCatalog(tab);
    else renderBridgeCatalog(tab);
    return;
  }
  if (!name) {
    if (kind === "attach") {
      tab.attachCatalog = null;
      clearAttachCatalog(tab);
      setCatalogMessage(tab, "attach", "Pair a relay and select a connection.", "");
    } else {
      tab.bridgeCatalog = null;
      clearBridgeCatalog(tab);
      setCatalogMessage(tab, "bridge", "Pair a relay and select a connection.", "");
    }
    return;
  }
  if (!coreCapability("endpoints-json")) {
    setCatalogMessage(tab, kind, "This core does not support endpoints --json; update ttypal.", "error");
    return;
  }
  setCatalogMessage(tab, kind, "reading relay catalog…", "");
  try {
    const res = await call("main.SessionService.Endpoints", name);
    if (currentConnection(tab, kind) !== name) return;
    if (kind === "attach") {
      tab.attachCatalog = { connection: name, data: res || {} };
      renderAttachCatalog(tab);
    } else {
      tab.bridgeCatalog = { connection: name, data: res || {} };
      renderBridgeCatalog(tab);
    }
  } catch (err) {
    if (currentConnection(tab, kind) !== name) return;
    if (kind === "attach") {
      tab.attachCatalog = { connection: name, error: message(err) };
      renderAttachCatalog(tab);
    } else {
      tab.bridgeCatalog = { connection: name, error: message(err) };
      renderBridgeCatalog(tab);
    }
  }
}

function attachEndpointMap(data) {
  const map = new Map();
  for (const platform of (data && data.platforms) || []) {
    const ids = (platform.endpoints || [])
      .filter((endpoint) => endpoint.online && !endpoint.busy)
      .map((endpoint) => endpoint.endpoint_id)
      .filter(Boolean)
      .sort();
    if (ids.length) map.set(platform.platform_id, ids);
  }
  return map;
}

function renderAttachCatalog(tab) {
  const cache = tab.attachCatalog;
  const platformSelect = field(tab.pane, "attach_platform");
  const endpointSelect = field(tab.pane, "attach_endpoint");
  if (!platformSelect || !endpointSelect) return;
  if (!cache || cache.error) {
    clearAttachCatalog(tab);
    setCatalogMessage(tab, "attach", cache && cache.error ? cache.error : "Select a connection profile.",
      cache && cache.error ? "error" : "");
    return;
  }

  const map = attachEndpointMap(cache.data);
  const platforms = [...map.keys()].sort();
  const previous = platformSelect.value || platformSelect.dataset.want || "";
  platformSelect.textContent = "";
  if (!platforms.length) {
    addOption(platformSelect, "", "no online endpoints");
    platformSelect.disabled = true;
    endpointSelect.textContent = "";
    addOption(endpointSelect, "", "—");
    endpointSelect.disabled = true;
    setCatalogMessage(tab, "attach", "The relay reports no online, idle endpoints for this profile.", "");
    return;
  }
  platformSelect.disabled = false;
  for (const platform of platforms) addOption(platformSelect, platform, platform);
  platformSelect.value = platforms.includes(previous) ? previous : platforms[0];
  renderAttachEndpoints(tab);

  let total = 0;
  for (const ids of map.values()) total += ids.length;
  setCatalogMessage(tab, "attach",
    `${total} online endpoint${total === 1 ? "" : "s"} across ${platforms.length} platform${platforms.length === 1 ? "" : "s"}.`, "");
}

function renderAttachEndpoints(tab) {
  const cache = tab.attachCatalog;
  const platformSelect = field(tab.pane, "attach_platform");
  const endpointSelect = field(tab.pane, "attach_endpoint");
  if (!cache || cache.error || !platformSelect || !endpointSelect) return;
  const ids = attachEndpointMap(cache.data).get(platformSelect.value) || [];
  const previous = endpointSelect.value || endpointSelect.dataset.want || "";
  endpointSelect.textContent = "";
  if (!ids.length) {
    addOption(endpointSelect, "", "—");
    endpointSelect.disabled = true;
    return;
  }
  endpointSelect.disabled = false;
  for (const id of ids) addOption(endpointSelect, id, id);
  endpointSelect.value = ids.includes(previous) ? previous : ids[0];
}

function bridgePlatforms(data) {
  const platforms = new Set();
  for (const scope of (data && data.publish) || []) {
    if (scope.platform) platforms.add(scope.platform);
  }
  return [...platforms].sort();
}

function bridgePatterns(data, platform) {
  const patterns = [];
  for (const scope of (data && data.publish) || []) {
    if (scope.platform !== platform) continue;
    for (const pattern of scope.endpoints || []) {
      if (pattern) patterns.push(pattern);
    }
  }
  return patterns;
}

function renderBridgeCatalog(tab) {
  const cache = tab.bridgeCatalog;
  const select = field(tab.pane, "bridge_platform");
  if (!select) return;
  if (!cache || cache.error) {
    clearBridgeCatalog(tab);
    setCatalogMessage(tab, "bridge", cache && cache.error ? cache.error : "Select a connection profile.",
      cache && cache.error ? "error" : "");
    return;
  }

  const platforms = bridgePlatforms(cache.data);
  const previous = select.value || select.dataset.want || "";
  select.textContent = "";
  if (!platforms.length) {
    addOption(select, "", "no publish permission");
    select.disabled = true;
    updateBridgeEndpointHint(tab);
    setCatalogMessage(tab, "bridge", "This profile has no publish scope; pair a tester invite.", "");
    return;
  }
  select.disabled = false;
  for (const platform of platforms) addOption(select, platform, platform);
  select.value = platforms.includes(previous) ? previous : platforms[0];
  updateBridgeEndpointHint(tab);
  setCatalogMessage(tab, "bridge",
    `publish platform${platforms.length === 1 ? "" : "s"}: ${platforms.join(", ")}`, "");
}

function updateBridgeEndpointHint(tab) {
  const cache = tab.bridgeCatalog;
  const platform = field(tab.pane, "bridge_platform");
  const input = field(tab.pane, "bridge_endpoint");
  if (!input) return;
  if (!cache || cache.error || !platform) {
    input.placeholder = "endpoint name";
    return;
  }
  const patterns = bridgePatterns(cache.data, platform.value);
  input.placeholder = patterns.length ? `allowed: ${patterns.join(", ")}` : "endpoint name";
  if (!input.value && patterns.length === 1 && !/[?*[]/.test(patterns[0])) {
    input.value = patterns[0];
  }
}

function syncSerialSummary(tab) {
  const pane = tab.pane;
  if (!pane) return;
  const port = $("[data-serial-port]", pane);
  const baud = $("[data-serial-baud]", pane);
  if (port) port.textContent = selectedPort(pane) || "auto";
  if (baud) baud.textContent = `${selectedBaud(pane) || 0} baud`;
}

function setFormMessage(form, text, kind = "") {
  const el = $("[data-msg]", form);
  if (!el) return;
  el.className = "form-msg" + (kind ? " " + kind : "");
  el.textContent = text;
}

async function startSession(tab, form) {
  if (!state.ready) {
    setFormMessage(form, "ttypal core is unavailable", "error");
    return;
  }
  const mode = form.dataset.mode || "client";
  const req = collectRequest(tab.pane, mode);
  const fail = (text) => setFormMessage(form, text, "error");

  if (mode === "attach") {
    if (!req.connection) return fail("pair a relay and select a connection");
    if (!req.platform) return fail("select a platform");
    if (!req.endpoint) return fail("select an endpoint");
    if (req.remote_mode === "ro" && req.write) {
      return fail("read-only attach cannot allow browser typing");
    }
  } else {
    if (!req.port) return fail("choose a port or type a custom device path");
    if (!Number.isFinite(req.baud) || req.baud <= 0) return fail("baud must be positive");
    if (mode === "bridge") {
      if (!req.connection) return fail("pair a relay and select a connection");
      if (!req.platform) return fail("select a platform");
      if (!req.endpoint) return fail("enter an endpoint name");
    }
  }

  // The form may have been shaped programmatically (auto-filled endpoint,
  // chosen platform); persist it now instead of waiting for the debounce.
  saveSettings(tab.pane);

  const start = $("[data-start]", form);
  start.disabled = true;
  setFormMessage(form, mode === "attach" ? "attaching…" : "starting…");
  try {
    const res = await call("main.SessionService.Start", req);
    await refreshSessions(true);
    convertToSession(tab, res.session);
    toast(mode === "attach" ? `attached ${res.session}` : `session ${res.session} started`, "ok");
  } catch (err) {
    setFormMessage(form, message(err), "error");
    start.disabled = !state.ready;
  }
}

async function pairInvite(tab, form) {
  if (!coreCapability("pair-json")) {
    setFormMessage(form, "This core does not support pair --json; update ttypal.", "error");
    return;
  }
  const invite = textValue(tab.pane, "invite");
  if (!invite) {
    setFormMessage(form, "paste a ttypal://pair/... invite", "error");
    return;
  }
  const button = $("[data-pair]", form);
  if (button) button.disabled = true;
  setFormMessage(form, "importing…");
  try {
    const res = await call("main.SessionService.Pair", {
      invite,
      force: checkedValue(tab.pane, "pair_force"),
      name: textValue(tab.pane, "pair_name"),
    });
    setFormMessage(form, `paired ${res.profile} → ${res.relay}`, "ok");
    const input = field(tab.pane, "invite");
    if (input) input.value = "";
    await loadConnections(tab);
    toast(`paired ${res.profile}`, "ok");
  } catch (err) {
    setFormMessage(form, message(err), "error");
  } finally {
    if (button) button.disabled = false;
  }
}

function convertToSession(tab, name) {
  const old = tab.pane;
  tab.kind = "session";
  tab.name = name;
  tab.title = name;
  tab.status = "connecting";
  tab.consoleError = false;
  buildSessionPane(tab);
  old.replaceWith(tab.pane);
  tab.pane.hidden = state.active !== tab.id;
  for (const other of [...state.tabs]) {
    if (other !== tab && other.kind === "session" && other.name === name) closeTab(other.id);
  }
  renderTabs();
  if (state.active === tab.id) syncWindowTitle();
  loadConsole(tab);
}

/* ---- session tab ---- */

function openSession(name, { activate = true } = {}) {
  const existing = state.tabs.find((tab) => tab.kind === "session" && tab.name === name);
  if (existing) {
    if (activate) activateTab(existing.id);
    if (existing.consoleError || existing.status !== "live") loadConsole(existing);
    return existing;
  }
  const tab = {
    id: ++state.seq,
    kind: "session",
    title: name,
    name,
    status: "connecting",
    consoleError: false,
    url: "",
    pane: null,
  };
  buildSessionPane(tab);
  addTab(tab, activate);
  loadConsole(tab);
  return tab;
}

function buildSessionPane(tab) {
  const pane = els.sessionTemplate.content.firstElementChild.cloneNode(true);
  tab.pane = pane;
  const frame = $("[data-frame]", pane);
  frame.title = tab.name + " console";
  $("[data-name]", pane).textContent = tab.name;

  pane.addEventListener("click", (event) => {
    const action = event.target.closest("[data-act]");
    if (!action) return;
    if (action.dataset.act === "reload" || action.dataset.act === "retry") {
      loadConsole(tab);
    }
    if (action.dataset.act === "stop") stopSession(tab.name);
  });
  setSessionStatus(tab, "connecting");
}

async function loadConsole(tab) {
  const pane = tab.pane;
  if (!pane) return;
  const frame = $("[data-frame]", pane);
  const loading = $("[data-loading]", pane);
  const error = $("[data-error]", pane);
  const loadingText = $("[data-loading-text]", pane);

  loadingText.textContent = "opening console…";
  loading.hidden = false;
  error.hidden = true;
  frame.hidden = false;
  tab.consoleError = false;
  setSessionStatus(tab, "connecting");

  try {
    const url = await call("main.SessionService.Console", tab.name);
    if (!url) throw new Error("the core returned an empty console URL");
    tab.url = url;
    frame.onload = () => {
      loading.hidden = true;
      setSessionStatus(tab, "live");
    };
    const sep = url.includes("?") ? "&" : "?";
    frame.src = url + sep + "_ttypal_tab=" + Date.now();
  } catch (err) {
    frame.hidden = true;
    loading.hidden = true;
    error.hidden = false;
    const live = state.ready && state.sessions.some((session) => session.session === tab.name);
    const ended = state.ready && !live;
    $("[data-error-title]", pane).textContent = ended ? "Session ended" : "Console unavailable";
    $("[data-error-text]", pane).textContent = ended
      ? `${message(err)}\n\nThe session is no longer running. Start it again from a launcher tab; reload cannot revive a stopped session.`
      : message(err);
    tab.consoleError = true;
    setSessionStatus(tab, "dead");
  }
}

function setSessionStatus(tab, status) {
  tab.status = status;
  const pane = tab.pane;
  if (!pane) return;
  const dot = $("[data-dot]", pane);
  if (dot) dot.className = "dot " + (status === "live" ? "live" : status === "dead" ? "dead" : "");
  const label = $("[data-state]", pane);
  if (label) {
    label.textContent = status === "live" ? "" : status === "dead" ? "session ended" : "connecting…";
  }
  updateTabDot(tab);
}

function updateSessionChrome(tab) {
  const pane = tab.pane;
  if (!pane) return;
  const row = state.sessions.find((session) => session.session === tab.name);
  const stop = $('[data-act="stop"]', pane);
  if (stop) stop.disabled = !row;
  if (!row) {
    setSessionStatus(tab, "dead");
  } else if (!tab.consoleError && tab.status === "dead") {
    setSessionStatus(tab, "live");
  }
}

async function stopSession(name) {
  if (!window.confirm(`Stop session ${name}?`)) return;
  try {
    await call("main.SessionService.Stop", name);
    toast(`session ${name} stopped`, "ok");
    await refreshSessions(true);
    for (const tab of state.tabs) {
      if (tab.kind === "session" && tab.name === name) {
        tab.consoleError = false;
        setSessionStatus(tab, "dead");
      }
    }
  } catch (err) {
    toast(message(err));
  }
}

/* ---- sessions list ---- */

function buttonEl(label, action, name, opts = {}) {
  const button = document.createElement("button");
  button.type = "button";
  button.className = "tool" + (opts.primary ? " primary" : "");
  button.textContent = label;
  button.dataset.act = action;
  button.dataset.name = name;
  if (opts.disabled) button.disabled = true;
  if (opts.title) button.title = opts.title;
  return button;
}

function renderSessions(tab) {
  const pane = tab.pane;
  const tbody = $("[data-rows]", pane);
  if (!tbody) return;
  const count = $("[data-count]", pane);
  const empty = $("[data-empty]", pane);
  const sessions = state.sessions;

  if (count) count.textContent = `${sessions.length} live`;
  if (empty) empty.hidden = sessions.length !== 0;
  tbody.textContent = "";

  for (const session of sessions) {
    const tr = document.createElement("tr");

    const name = document.createElement("td");
    name.className = "name";
    name.textContent = session.session;
    if (session.owned) {
      const mark = document.createElement("span");
      mark.className = "owned";
      mark.textContent = "this window";
      mark.title = "Started by ttypal desktop";
      name.append(mark);
    }
    if (session.log) name.title = session.log;

    const port = document.createElement("td");
    port.textContent = session.port || "—";

    const baud = document.createElement("td");
    baud.textContent = session.baud ? String(session.baud) : "—";

    const rx = document.createElement("td");
    rx.textContent = fmtNumber(session.rx_seq);

    const consoleCell = document.createElement("td");
    const badge = document.createElement("span");
    badge.className = "badge " + (session.web ? "live" : "none");
    badge.textContent = session.web ? "console" : "no console";
    badge.title = session.web
      ? "Browser console available"
      : "Started without --web; stop it and restart from the shell to get a console";
    consoleCell.append(badge);

    const started = document.createElement("td");
    started.className = "dim";
    started.textContent = fmtStarted(session.started);

    const actions = document.createElement("td");
    actions.className = "right";
    actions.append(buttonEl("open", "open", session.session, {
      disabled: !session.web,
      title: session.web ? "Open this console in a new tab" : "Session has no console",
    }));
    actions.append(buttonEl("stop", "stop", session.session, { title: "Stop this session" }));

    tr.append(name, port, baud, rx, consoleCell, started, actions);
    tbody.append(tr);
  }
}

async function refreshSessions(showError = false) {
  if (!state.ready || state.refreshing) return;
  state.refreshing = true;
  try {
    const rows = await call("main.SessionService.List");
    state.sessions = Array.isArray(rows) ? rows : [];
    for (const tab of state.tabs) {
      if (tab.kind === "launcher") renderSessions(tab);
      else updateSessionChrome(tab);
    }
  } catch (err) {
    if (showError) toast(message(err));
  } finally {
    state.refreshing = false;
  }
}

/* ---- status and boot ---- */

async function loadStatus() {
  try {
    const st = await call("main.SessionService.Status");
    state.status = st || { ready: false };
    pendingSetup = state.status.setup || "";
    delete state.status.setup;
    state.ready = !!state.status.ready;
    els.dot.className = "dot " + (state.ready ? "live" : "dead");
    els.coreLabel.textContent = state.ready ? `core ${state.status.version}` : "core unavailable";
    els.coreLabel.title = state.ready
      ? `${state.status.core} · protocol ${state.status.protocol}`
      : state.status.error || "";
  } catch (err) {
    state.ready = false;
    state.status = { ready: false, error: message(err) };
    els.dot.className = "dot dead";
    els.coreLabel.textContent = "core unavailable";
    els.coreLabel.title = message(err);
  }
  for (const tab of state.tabs) {
    if (tab.kind === "launcher") applyStatus(tab);
  }
}

els.newtab.addEventListener("click", () => newLauncherTab());

els.tabs.addEventListener("click", (event) => {
  const close = event.target.closest("[data-close]");
  if (close) {
    event.stopPropagation();
    closeTab(Number(close.dataset.close));
    return;
  }
  const el = event.target.closest(".tab");
  if (el) activateTab(Number(el.dataset.tabId));
});

els.tabs.addEventListener("keydown", (event) => {
  if (event.key !== "Enter" && event.key !== " ") return;
  const el = event.target.closest(".tab");
  if (!el) return;
  event.preventDefault();
  activateTab(Number(el.dataset.tabId));
});

els.tabs.addEventListener("dblclick", (event) => {
  if (!event.target.closest(".tab")) newLauncherTab();
});

window.addEventListener("keydown", (event) => {
  const mod = event.ctrlKey || event.metaKey;
  if (!mod) return;
  const key = event.key.toLowerCase();
  if (key === "t") {
    event.preventDefault();
    newLauncherTab();
    return;
  }
  if (key === "w") {
    event.preventDefault();
    if (state.active) closeTab(state.active);
    return;
  }
  if (event.key === "Tab") {
    event.preventDefault();
    cycleTab(event.shiftKey ? -1 : 1);
  }
});

async function boot() {
  await loadStatus();
  await loadSettings();
  newLauncherTab();

  const open = new URLSearchParams(location.search).get("open");
  if (open) openSession(open);

  await refreshSessions(true);
  setInterval(() => {
    if (!document.hidden) refreshSessions();
  }, 2000);
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) refreshSessions();
  });
}

boot().catch((err) => toast(message(err)));
