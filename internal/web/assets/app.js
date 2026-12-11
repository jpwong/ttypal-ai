// Browser console for one ttypal session.
//
// Binary frames are [8-byte big-endian seq][payload]; the seq is the absolute
// RX position of the first payload byte, so a reconnect can resume with
// ?from_seq=<next> and missing bytes are visible without a separate protocol.

(() => {
  'use strict';

  const $ = (id) => document.getElementById(id);
  const dot = $('dot');
  const stateEl = $('state');
  const followEl = $('follow');

  // The cursor needs its own colour: a block cursor painted in the background
  // colour is invisible on the dark palette. It stays a bright solid block in
  // both modes; blinking alone marks the keyboard lease.
  const THEME = {
    background: '#0b0f14',
    foreground: '#c8d2dc',
    cursor: '#e6edf3',
    cursorAccent: '#0b0f14',
    selectionBackground: '#264f78',
    black: '#1d2733', red: '#f85149', green: '#3fb950', yellow: '#d29922',
    blue: '#58a6ff', magenta: '#bc8cff', cyan: '#39c5cf', white: '#c8d2dc',
    brightBlack: '#5a6b7d', brightRed: '#ff7b72', brightGreen: '#56d364',
    brightYellow: '#e3b341', brightBlue: '#79c0ff', brightMagenta: '#d2a8ff',
    brightCyan: '#56d4dd', brightWhite: '#e6edf3',
  };

  const term = new Terminal({
    convertEol: false,
    cursorBlink: false,          // enabled while this tab holds the lease
    cursorStyle: 'block',
    cursorInactiveStyle: 'block',
    disableStdin: true,          // enabled only while this tab holds the lease
    scrollback: 20000,
    fontSize: 13,
    fontFamily: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
    theme: THEME,
  });
  const fit = new FitAddon.FitAddon();
  term.loadAddon(fit);
  term.open($('term'));
  fit.fit();

  window.addEventListener('resize', () => fit.fit());

  let view = null;          // active WebSocket
  let expected = 0;         // next RX sequence number the page has rendered
  let ended = false;
  let connected = false;
  let retry = 0;
  let timer = null;
  let writeMode = false;    // gateway started with --web-write
  let canWrite = false;     // this tab holds the keyboard lease
  const ro = $('ro');
  const takeoverEl = $('takeover');
  const fitEl = $('fit');

  const setState = (text, cls) => {
    stateEl.textContent = text;
    dot.className = 'dot' + (cls ? ' ' + cls : '');
  };

  const setWrite = (on) => {
    canWrite = on && writeMode && !ended;
    term.options.disableStdin = !canWrite;
    // The cursor stays a bright solid block in both modes: the WRITE /
    // READ-ONLY badge says whether typing works, and blinking alone marks the
    // keyboard lease. A dimmed or outlined cursor was too easy to miss.
    term.options.cursorBlink = canWrite;
    ro.hidden = ended || !connected;
    takeoverEl.hidden = ended || !connected || !(writeMode && !canWrite);
    fitEl.hidden = ended || !connected || !canWrite;
    if (ended || !connected) {
      ro.className = '';
      ro.textContent = '';
      return;
    }
    ro.className = canWrite ? 'write' : '';
    ro.textContent = canWrite ? 'WRITE' : (writeMode ? 'OTHER TAB TYPING' : 'READ-ONLY');
    ro.title = canWrite
      ? 'This tab has the keyboard lease; input goes to the board.'
      : writeMode
        ? 'Another browser tab has the keyboard lease; click "take keyboard" to move it here.'
        : 'This session was started without --web-write; the console is read-only.';
    if (canWrite) term.focus();
  };

  const chip = (id, value) => {
    const el = $(id);
    if (el) el.textContent = value;
  };

  const showStatus = (s) => {
    $('session').textContent = s.session || 'session';
    $('meta').textContent = s.port ? s.port + (s.baud ? ' @ ' + s.baud : '') : '';
    chip('rx', String(s.rx_seq ?? '-'));
    chip('buf', String(s.buffered ?? '-'));
    chip('share', s.share || '-');
    chip('bridge', s.bridge && s.bridge.enabled ? (s.bridge.state || 'on') : 'off');
  };

  const handleControl = (msg) => {
    switch (msg.type) {
      case 'hello':
        expected = Number(msg.from_seq) || 0;
        writeMode = !msg.read_only;
        setWrite(!!msg.write);
        showStatus(msg);
        setState('live', 'live');
        break;
      case 'lease':
        setWrite(msg.holder === 'you');
        break;
      case 'state':
        if (typeof msg.write === 'boolean') setWrite(msg.write);
        showStatus(msg);
        break;
      case 'end':
        ended = true;
        setWrite(false);
        setState('session ended', 'dead');
        break;
    }
  };

  const onFrame = (buf) => {
    if (buf.byteLength < 8) return;
    const seq = Number(new DataView(buf).getBigUint64(0));
    const end = seq + buf.byteLength - 8;
    let payload = new Uint8Array(buf, 8);
    if (seq > expected) {
      term.write('\r\n\x1b[33m[ttypal] gap: lost ' + (seq - expected) + ' bytes\x1b[0m\r\n');
    } else if (seq < expected) {
      // A resume can overlap the bytes this page already rendered.
      const skip = Math.min(expected - seq, payload.length);
      if (skip >= payload.length) return;
      payload = payload.subarray(skip);
    }
    term.write(payload);
    if (end > expected) expected = end;
    if (followEl.checked) term.scrollToBottom();
  };

  const schedule = () => {
    retry = Math.min(retry + 1, 6);
    const delay = Math.min(500 * 2 ** (retry - 1), 5000);
    setState('reconnecting in ' + Math.round(delay / 1000) + 's', 'retry');
    clearTimeout(timer);
    timer = setTimeout(connect, delay);
  };

  // Embedded pages carry the token on their URL because a cross-site iframe
  // does not receive the SameSite=Strict cookie; a directly opened page is
  // redirected to "/" and authenticates the socket with that cookie instead.
  const urlToken = new URLSearchParams(location.search).get('token');

  const connect = () => {
    clearTimeout(timer);
    if (ended) return;
    const proto = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const auth = urlToken ? '&token=' + encodeURIComponent(urlToken) : '';
    const ws = new WebSocket(
      proto + '//' + location.host + '/ws?from_seq=' + expected + auth
    );
    ws.binaryType = 'arraybuffer';
    view = ws;

    ws.onopen = () => {
      connected = true;
      retry = 0;
      setState('live', 'live');
    };
    ws.onmessage = (ev) => {
      if (typeof ev.data === 'string') {
        try { handleControl(JSON.parse(ev.data)); } catch (_) { /* ignore */ }
        return;
      }
      onFrame(ev.data);
    };
    ws.onclose = () => {
      if (view !== ws) return;
      view = null;
      connected = false;
      setWrite(false);
      setState(ended ? 'session ended' : 'disconnected', ended ? 'dead' : 'retry');
      if (!ended) schedule();
    };
    ws.onerror = () => { /* onclose follows */ };
  };

  term.onData((data) => {
    if (!canWrite || !view || view.readyState !== WebSocket.OPEN) return;
    view.send(new TextEncoder().encode(data));
  });

  takeoverEl.addEventListener('click', () => {
    if (!view || view.readyState !== WebSocket.OPEN) return;
    view.send(JSON.stringify({ type: 'takeover' }));
  });

  fitEl.addEventListener('click', () => {
    if (!canWrite || !view || view.readyState !== WebSocket.OPEN) return;
    // The device keeps its own console size; this is the only safe way to
    // change it, and it is an explicit click rather than every window resize.
    view.send(new TextEncoder().encode('stty rows ' + term.rows + ' cols ' + term.cols + '\r'));
  });

  term.onScroll(() => {
    const b = term.buffer.active;
    if (b.viewportY < b.baseY) followEl.checked = false;
  });
  followEl.addEventListener('change', () => {
    if (followEl.checked) term.scrollToBottom();
  });

  connect();
})();
