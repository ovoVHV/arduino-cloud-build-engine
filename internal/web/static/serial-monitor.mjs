const endings = { none: '', lf: '\n', cr: '\r', crlf: '\r\n' };
const hexBytes = Array.from({ length: 256 }, (_, b) => b.toString(16).padStart(2, '0').toUpperCase());

export function encodeSerial(input, mode, ending) {
  if (mode === 'text') return new TextEncoder().encode(input + (endings[ending] ?? ''));
  const tokens = input.trim().split(/[\s,]+/);
  if (!tokens.every(t => /^(?:0x)?(?:[\da-f]{2})+$/i.test(t))) {
    throw new Error('HEX 需要完整的字节，例如 AA 01 0D 0A');
  }
  const hex = tokens.map(t => t.replace(/^0x/i, '')).join('');
  return Uint8Array.from(hex.match(/../g), b => parseInt(b, 16));
}

// Store bytes rather than decoded chunks. Both views use the same bounded history,
// including a CRLF or a UTF-8 character split between two USB transfers.
export class SerialLog {
  constructor() { this.clear(); }

  clear() {
    this.rows = [];
    this.dirtyFrom = 0;
    this.rx = this.tx = this.size = 0;
    this.partial = null;
    this.dropped = false;
  }

  add(kind, text = '', binary = false) {
    // A write can finish between two halves of an incoming character.
    if (kind !== 'tx' && this.partial) {
      this.partial.complete = true;
      this.dirtyFrom = Math.min(this.dirtyFrom, this.rows.lastIndexOf(this.partial));
      this.partial = null;
    }
    const row = { kind, text, binary, at: new Date(), data: [], complete: true };
    this.rows.push(row);
    return row;
  }

  trim() {
    let n = 0;
    while (this.rows.length - n > 1000 || this.size > 131072) {
      const row = this.rows[n++];
      if (row === this.partial) this.partial = null;
      this.size -= row.data.length + row.text.length;
    }
    if (n) {
      this.rows.splice(0, n);
      this.dirtyFrom = Math.max(0, this.dirtyFrom - n);
      this.dropped = true;
    }
  }

  note(text, error = false) {
    const row = this.add(error ? 'error' : 'sys', text.trim().slice(0, 512));
    this.size += row.text.length;
    this.trim();
  }

  sent(bytes, binary) {
    this.tx += bytes.length;
    this.add('tx', '', binary).data = bytes.slice();
    this.size += bytes.length;
    this.trim();
  }

  receive(bytes) {
    this.rx += bytes.length;
    if (this.partial) this.dirtyFrom = Math.min(this.dirtyFrom, this.rows.lastIndexOf(this.partial));
    for (const b of bytes) {
      const prev = this.partial;
      if (!prev || (prev.data.at(-1) === 13 && b !== 10) ||
          (prev.data.length >= 1024 && (b & 0xc0) !== 0x80) || prev.data.length >= 1028) {
        this.partial = this.add('rx');
        this.partial.complete = false;
      }
      this.partial.data.push(b);
      this.size++;
      if (b === 10) {
        this.partial.complete = true;
        this.partial = null;
      }
      if (this.rows.length >= 1200) this.trim();
    }
    this.trim();
  }
}

function timestamp(date) {
  return date.toTimeString().slice(0, 8) + '.' + String(date.getMilliseconds()).padStart(3, '0');
}

export function lineText(row, hex) {
  if (row.text || !row.data.length) return row.text;
  if (hex || row.binary) return Array.from(row.data, b => hexBytes[b]).join(' ');
  const text = new TextDecoder().decode(Uint8Array.from(row.data), { stream: !row.complete });
  return text.replace(/[\r\n]+$/, '');
}

function byteCount(n) {
  if (n < 1024) return n + ' B';
  return n < 1048576 ? (n / 1024).toFixed(1) + ' K' : (n / 1048576).toFixed(1) + ' M';
}

export function mountSerialMonitor({ write, notify }) {
  const $ = id => document.getElementById('serial' + id);
  const pane = $('Pane'), log = $('Log'), input = $('Input'), ending = $('Ending');
  const buffer = new SerialLog();
  let hex = false, paused = false, following = true, frame = 0;
  let mode = 'text', draft = '', savedEnding = 'crlf';
  const history = { text: [], hex: [] };
  const drafts = { text: '', hex: '' };
  let cursor = 0;
  const pressed = (el, value) => el.setAttribute('aria-pressed', String(value));
  const label = row => row.kind === 'error' ? 'ERR' : row.kind.toUpperCase();

  function follow(on) {
    following = on;
    pressed($('FollowBtn'), on);
    if (on) log.scrollTop = log.scrollHeight;
  }

  function paint() {
    frame = 0;
    $('Rx').textContent = byteCount(buffer.rx);
    $('Tx').textContent = byteCount(buffer.tx);
    $('Rx').title = buffer.rx + ' B';
    $('Tx').title = buffer.tx + ' B';
    $('ExportBtn').disabled = $('ClearBtn').disabled = !buffer.rows.length;
    if (paused || pane.classList.contains('hidden')) return;

    // Only append new rows and update the incomplete RX line. Avoid replacing
    // history, so scrolling and text selection survive incoming traffic.
    const rows = buffer.rows;
    while (log.firstChild && log.firstChild.row !== rows[0]) log.firstChild.remove();
    const count = log.childElementCount;
    const start = Math.min(buffer.dirtyFrom, count);
    const fragment = document.createDocumentFragment();
    for (let i = start; i < rows.length; i++) {
      const row = rows[i];
      let el = i < count ? log.children[i] : null;
      if (!el) {
        el = document.createElement('div');
        el.className = 'serial-line ' + row.kind;
        el.row = row;
        const time = document.createElement('time');
        time.textContent = timestamp(row.at);
        const kind = document.createElement('b');
        kind.textContent = label(row);
        el.append(time, kind, document.createElement('span'));
        fragment.append(el);
      }
      const text = lineText(row, hex);
      if (el.lastChild.textContent !== text) el.lastChild.textContent = text;
    }
    buffer.dirtyFrom = rows.length;
    log.append(fragment);
    if (following) log.scrollTop = log.scrollHeight;
  }

  function schedule() {
    if (!frame) frame = requestAnimationFrame(paint);
  }

  log.addEventListener('scroll', () => {
    if (!paused && log.clientHeight) {
      const bottom = log.scrollHeight - log.scrollTop - log.clientHeight < 4;
      if (following !== bottom) follow(bottom);
    }
  });
  $('FollowBtn').onclick = () => follow(!following);
  $('TimeBtn').onclick = () => {
    pressed($('TimeBtn'), !pane.classList.toggle('no-time'));
    if (following) follow(true);
  };
  $('PauseBtn').onclick = () => {
    paused = !paused;
    pressed($('PauseBtn'), paused);
    const title = paused ? '继续显示' : '暂停显示';
    $('PauseBtn').title = title;
    $('PauseBtn').setAttribute('aria-label', title);
    pane.querySelectorAll('[data-view]').forEach(btn => { btn.disabled = paused; });
    if (!paused) schedule();
  };
  $('ClearBtn').onclick = () => {
    buffer.clear();
    log.replaceChildren();
    follow(true);
    schedule();
  };
  $('ExportBtn').onclick = () => {
    const showTime = !pane.classList.contains('no-time');
    const lines = buffer.rows.map(row =>
      (showTime ? timestamp(row.at) + ' ' : '') + label(row) + '  ' + lineText(row, hex));
    if (buffer.dropped) lines.unshift('[仅保留最近的串口记录]');
    const a = document.createElement('a');
    a.download = 'CK-Serial-' + new Date().toISOString().replace(/[:.]/g, '-') + '.txt';
    a.href = URL.createObjectURL(new Blob([lines.join('\n') + '\n'], { type: 'text/plain;charset=utf-8' }));
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 1000);
  };
  for (const btn of pane.querySelectorAll('[data-view]')) {
    btn.onclick = () => {
      hex = btn.dataset.view === 'hex';
      for (const b of pane.querySelectorAll('[data-view]')) pressed(b, b === btn);
      log.replaceChildren();
      schedule();
    };
  }
  for (const btn of pane.querySelectorAll('[data-send]')) {
    btn.onclick = () => {
      drafts[mode] = input.value;
      if (mode === 'text') savedEnding = ending.value;
      mode = btn.dataset.send;
      for (const b of pane.querySelectorAll('[data-send]')) pressed(b, b === btn);
      ending.disabled = mode === 'hex';
      ending.value = ending.disabled ? 'none' : savedEnding;
      input.placeholder = ending.disabled ? 'AA 01 0D 0A' : '输入发送内容';
      input.value = drafts[mode];
      input.oninput();
      input.focus();
    };
  }
  input.oninput = () => {
    input.removeAttribute('aria-invalid');
    cursor = history[mode].length;
  };
  async function send() {
    if ($('SendBtn').disabled) return;
    const text = input.value, format = mode;
    let bytes;
    try {
      bytes = encodeSerial(text, format, ending.value);
    } catch (err) {
      input.setAttribute('aria-invalid', 'true');
      input.focus();
      return notify(err.message);
    }
    if (!bytes.length) return notify('请输入要发送的数据');
    if (!await write(bytes)) return;
    buffer.sent(bytes, format === 'hex');
    schedule();
    const list = history[format];
    if (text && list.at(-1) !== text) list.push(text);
    if (list.length > 30) list.shift();
    if (mode === format) {
      if (input.value === text) input.value = '';
      input.oninput();
    }
  }
  $('SendBtn').onclick = send;
  input.onkeydown = e => {
    if (e.isComposing || e.keyCode === 229) return;
    if (e.key === 'Enter') {
      e.preventDefault();
      e.stopPropagation();
      if (!e.repeat) send();
    }
    if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
      e.preventDefault();
      const list = history[mode];
      if (cursor === list.length) draft = input.value;
      cursor = Math.max(0, Math.min(list.length, cursor + (e.key === 'ArrowUp' ? -1 : 1)));
      input.value = list[cursor] ?? draft;
      input.removeAttribute('aria-invalid');
    }
  };
  return {
    refresh: schedule,
    receive(bytes) { buffer.receive(bytes); schedule(); },
    note(text, error) { buffer.note(text, error); schedule(); },
  };
}
