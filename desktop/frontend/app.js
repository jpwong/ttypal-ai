const $ = (id) => document.getElementById(id);

const els = {
  dot: $("dot"),
  core: $("core"),
  poll: $("poll"),
  refresh: $("refresh"),
  banner: $("banner"),
  form: $("start-form"),
  port: $("port"),
  baud: $("baud"),
  session: $("session"),
  write: $("write"),
  openAfter: $("open-after"),
  start: $("start"),
  formMsg: $("form-msg"),
  rows: $("rows"),
  empty: $("empty"),
  count: $("count"),
};

let api = null;
let ready = false;
let refreshing = false;
let pending = new Set();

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

function setBanner(text, kind) {
  if (!text) {
    els.banner.hidden = true;
    return;
  }
  els.banner.hidden = false;
  els.banner.className = "banner " + (kind || "error");
  els.banner.textContent = text;
}

function setFormMessage(text, kind) {
  if (!text) {
    els.formMsg.hidden = true;
    return;
  }
  els.formMsg.hidden = false;
  els.formMsg.className = "form-msg " + (kind || "");
  els.formMsg.textContent = text;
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

function button(label, action, name, opts) {
  const b = document.createElement("button");
  b.type = "button";
  b.className = "tool" + (opts && opts.primary ? " primary" : "");
  b.textContent = label;
  b.dataset.action = action;
  b.dataset.name = name;
  if (opts && opts.disabled) b.disabled = true;
  if (opts && opts.title) b.title = opts.title;
  return b;
}

function render(sessions) {
  els.rows.textContent = "";
  els.count.textContent = `${sessions.length} live`;
  els.empty.hidden = sessions.length !== 0;

  for (const s of sessions) {
    const tr = document.createElement("tr");

    const name = document.createElement("td");
    name.className = "name";
    name.textContent = s.session;
    if (s.owned) {
      const mark = document.createElement("span");
      mark.className = "owned";
      mark.textContent = "this window";
      mark.title = "Started by ttypal desktop";
      name.append(mark);
    }
    if (s.log) name.title = s.log;

    const port = document.createElement("td");
    port.textContent = s.port || "—";

    const baud = document.createElement("td");
    baud.textContent = s.baud ? String(s.baud) : "—";

    const rx = document.createElement("td");
    rx.textContent = fmtNumber(s.rx_seq);

    const consoleCell = document.createElement("td");
    if (s.web) {
      const badge = document.createElement("span");
      badge.className = "badge live";
      badge.textContent = "console";
      consoleCell.append(badge);
    } else {
      const badge = document.createElement("span");
      badge.className = "badge none";
      badge.textContent = "none";
      badge.title = "Start the session with --web";
      consoleCell.append(badge);
    }

    const started = document.createElement("td");
    started.className = "dim";
    started.textContent = fmtStarted(s.started);

    const actions = document.createElement("td");
    actions.className = "right";
    actions.append(button("open", "open", s.session, {
      disabled: !s.web,
      title: s.web ? "Open the browser console in a window" : "Session has no console",
    }));
    actions.append(button("stop", "stop", s.session, { title: "Stop this session" }));

    tr.append(name, port, baud, rx, consoleCell, started, actions);
    els.rows.append(tr);
  }
}

async function loadStatus() {
  try {
    const st = await call("main.SessionService.Status");
    ready = !!st.ready;
    els.dot.className = "dot" + (st.ready ? " live" : " dead");
    if (st.ready) {
      els.core.textContent = `core ${st.version} · protocol ${st.protocol}`;
      els.core.title = st.core;
      const canWrite = Array.isArray(st.capabilities) && st.capabilities.includes("web-write");
      els.write.disabled = !canWrite;
      if (!canWrite) els.write.checked = false;
      els.write.parentElement.title = canWrite
        ? "Without this the console is read-only"
        : "This ttypal core does not support --web-write";
      setBanner("");
    } else {
      els.core.textContent = "core unavailable";
      setBanner(st.error || "No usable ttypal binary was found.", "error");
    }
    els.start.disabled = !ready;
  } catch (err) {
    ready = false;
    els.dot.className = "dot dead";
    els.core.textContent = "core unavailable";
    setBanner(message(err), "error");
  }
}

async function refresh() {
  if (!ready || refreshing) return;
  refreshing = true;
  els.poll.textContent = "refreshing…";
  try {
    const rows = await call("main.SessionService.List");
    render(rows || []);
    setBanner("");
  } catch (err) {
    setBanner(message(err), "error");
  } finally {
    refreshing = false;
    els.poll.textContent = "auto-refresh 2s";
  }
}

async function withPending(key, fn) {
  if (pending.has(key)) return;
  pending.add(key);
  try {
    await fn();
  } finally {
    pending.delete(key);
  }
}

els.rows.addEventListener("click", (event) => {
  const target = event.target.closest("button");
  if (!target) return;
  const name = target.dataset.name;
  if (target.dataset.action === "open") {
    withPending("open:" + name, async () => {
      try {
        await call("main.SessionService.Open", name);
      } catch (err) {
        setBanner(message(err), "error");
      }
    });
  }
  if (target.dataset.action === "stop") {
    if (!window.confirm(`Stop session ${name}?`)) return;
    withPending("stop:" + name, async () => {
      target.disabled = true;
      try {
        await call("main.SessionService.Stop", name);
        await refresh();
      } catch (err) {
        target.disabled = false;
        setBanner(message(err), "error");
      }
    });
  }
});

els.form.addEventListener("submit", async (event) => {
  event.preventDefault();
  if (!ready) return;
  const req = {
    port: els.port.value.trim(),
    baud: Number(els.baud.value),
    session: els.session.value.trim(),
    write: els.write.checked,
  };
  els.start.disabled = true;
  setFormMessage("starting…", "");
  try {
    const res = await call("main.SessionService.Start", req);
    setFormMessage(`started ${res.session} on ${res.port}`, "ok");
    els.session.value = "";
    await refresh();
    if (els.openAfter.checked) {
      try {
        await call("main.SessionService.Open", res.session);
      } catch (err) {
        setBanner(message(err), "error");
      }
    }
  } catch (err) {
    setFormMessage(message(err), "error");
  } finally {
    els.start.disabled = !ready;
  }
});

els.refresh.addEventListener("click", () => {
  refresh();
});

document.addEventListener("visibilitychange", () => {
  if (!document.hidden) refresh();
});

async function boot() {
  await loadStatus();
  await refresh();
  setInterval(() => {
    if (!document.hidden) refresh();
  }, 2000);
}

boot().catch((err) => setBanner(message(err), "error"));
