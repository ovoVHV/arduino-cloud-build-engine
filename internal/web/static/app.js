import { ESPLoader, Transport } from '/static/esptool.bundle.js';
import { flashAvrUno } from '/static/avr-flasher.js';
import { TEMPLATES } from '/static/templates.js';

const STORAGE_KEY = 'acbe_cloud_ide_v1';

const state = {
  boards: [],
  libraries: [],
  fqbn: 'esp32:esp32:esp32s3',
  boardOptions: {},
  files: { 'sketch.ino': TEMPLATES[0].files['sketch.ino'] },
  activeFile: 'sketch.ino',
  busy: false,
  lastFirmware: null, // { bytes: Uint8Array, name, sha256, fqbn, flashOffset, ext }
  serial: {
    port: null,
    reader: null,
    writer: null,
    connected: false,
    baud: 115200,
    keepReading: false,
  },
};

const $ = (id) => document.getElementById(id);

function loadPersisted() {
  try {
    const raw = localStorage.getItem(STORAGE_KEY);
    if (!raw) return;
    const saved = JSON.parse(raw);
    if (saved.fqbn) state.fqbn = saved.fqbn;
    if (saved.boardOptions && typeof saved.boardOptions === 'object') state.boardOptions = saved.boardOptions;
    if (saved.files && saved.files['sketch.ino']) {
      state.files = saved.files;
      state.activeFile = state.files[saved.activeFile] ? saved.activeFile : 'sketch.ino';
    }
  } catch (_) {}
}

function savePersisted() {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify({
      fqbn: state.fqbn,
      boardOptions: state.boardOptions,
      files: state.files,
      activeFile: state.activeFile,
    }));
  } catch (_) {}
}

function currentBoard() {
  return state.boards.find((b) => b.base_fqbn === state.fqbn) || state.boards[0] || null;
}

function appendBuildLog(text, cls = '') {
  const el = $('buildLog');
  const span = document.createElement('div');
  if (cls) span.className = cls;
  span.textContent = text;
  el.appendChild(span);
  el.scrollTop = el.scrollHeight;
}

function clearBuildLog() {
  $('buildLog').innerHTML = '';
}

function setStage(text, pillClass = '') {
  const pill = $('stagePill');
  pill.textContent = text;
  pill.className = 'pill' + (pillClass ? ' ' + pillClass : '');
}

function setProgress(pct, indeterminate = false) {
  const fill = $('progressFill');
  fill.classList.toggle('indeterminate', indeterminate);
  fill.style.width = indeterminate ? '35%' : `${Math.max(0, Math.min(100, pct))}%`;
}

function updateGutter() {
  const code = $('codeEditor').value;
  const lines = code.split('\n').length;
  let s = '';
  for (let i = 1; i <= lines; i++) s += i + (i === lines ? '' : '\n');
  $('lineGutter').textContent = s;
}

function syncEditorFromState() {
  const editor = $('codeEditor');
  editor.value = state.files[state.activeFile] || '';
  $('activeFileLabel').textContent = state.activeFile;
  updateGutter();
  renderFileList();
  updateFqbnPreview();
}

function renderFileList() {
  const list = $('fileList');
  list.innerHTML = '';
  const names = Object.keys(state.files).sort((a, b) => {
    if (a === 'sketch.ino') return -1;
    if (b === 'sketch.ino') return 1;
    return a.localeCompare(b);
  });
  for (const name of names) {
    const row = document.createElement('div');
    row.className = 'file-item' + (name === state.activeFile ? ' active' : '');
    const label = document.createElement('span');
    label.textContent = name;
    row.appendChild(label);
    row.onclick = () => {
      state.files[state.activeFile] = $('codeEditor').value;
      state.activeFile = name;
      syncEditorFromState();
      savePersisted();
    };
    if (name !== 'sketch.ino') {
      const del = document.createElement('button');
      del.className = 'file-del';
      del.textContent = '×';
      del.title = '删除文件';
      del.onclick = (e) => {
        e.stopPropagation();
        if (!confirm(`确定删除 ${name} 吗？`)) return;
        delete state.files[name];
        if (state.activeFile === name) state.activeFile = 'sketch.ino';
        syncEditorFromState();
        savePersisted();
      };
      row.appendChild(del);
    }
    list.appendChild(row);
  }
}

function updateFqbnPreview() {
  const b = currentBoard();
  if (!b) return;
  const entries = Object.entries(state.boardOptions).sort((a, c) => a[0].localeCompare(c[0]));
  const fqbnStr = entries.length
    ? `${b.base_fqbn}:${entries.map(([k, v]) => `${k}=${v}`).join(',')}`
    : b.base_fqbn;
  $('fqbnPreview').textContent = fqbnStr;

  const badge = $('optsCountBadge');
  if (entries.length > 0) {
    badge.textContent = String(entries.length);
    badge.classList.remove('hidden');
  } else {
    badge.classList.add('hidden');
  }

  const isAvr = b.arch_pool === 'avr';
  $('toggleOptsBtn').disabled = isAvr;
  if (isAvr) $('optionsDrawer').classList.remove('open');
  $('espFlashOptsWrap').classList.toggle('hidden', isAvr);
  $('eraseAllWrap').classList.toggle('hidden', isAvr);
}

function renderOptionsDrawer() {
  const b = currentBoard();
  const grid = $('optionsGrid');
  const presetRow = $('presetRow');
  grid.innerHTML = '';
  presetRow.innerHTML = '';
  if (!b || !b.options || b.options.length === 0) return;

  if (b.presets && b.presets.length > 0) {
    const lbl = document.createElement('span');
    lbl.style.color = 'var(--text-dim)';
    lbl.style.fontSize = '11.5px';
    lbl.textContent = '快捷预设：';
    presetRow.appendChild(lbl);
    for (const p of b.presets) {
      const btn = document.createElement('button');
      btn.className = 'preset-btn';
      btn.textContent = p.label;
      btn.onclick = () => {
        state.boardOptions = { ...(p.options || {}) };
        renderOptionsDrawer();
        updateFqbnPreview();
        savePersisted();
      };
      presetRow.appendChild(btn);
    }
  }

  for (const menu of b.options) {
    const wrap = document.createElement('div');
    wrap.className = 'opt-item';
    const curVal = state.boardOptions[menu.key] ?? menu.default;
    const isMod = curVal !== menu.default;

    const label = document.createElement('label');
    const nameSpan = document.createElement('span');
    nameSpan.textContent = menu.label;
    const tag = document.createElement('span');
    tag.className = 'opt-tag ' + (menu.fast_path === 'zero_cold_start' ? 'opt-tag-fast' : 'opt-tag-dyn');
    tag.textContent = menu.fast_path === 'zero_cold_start' ? '1s' : '动态';
    label.appendChild(nameSpan);
    label.appendChild(tag);

    const sel = document.createElement('select');
    if (isMod) sel.className = 'modified';
    for (const ch of menu.choices) {
      const opt = document.createElement('option');
      opt.value = ch.value;
      opt.textContent = ch.label + (ch.value === menu.default ? ' (默认)' : '');
      if (ch.value === curVal) opt.selected = true;
      sel.appendChild(opt);
    }
    sel.onchange = () => {
      if (sel.value === menu.default) {
        delete state.boardOptions[menu.key];
        sel.classList.remove('modified');
      } else {
        state.boardOptions[menu.key] = sel.value;
        sel.classList.add('modified');
      }
      updateFqbnPreview();
      savePersisted();
    };

    wrap.appendChild(label);
    wrap.appendChild(sel);
    grid.appendChild(wrap);
  }
}

function sanitizeOptionsForBoard(b) {
  if (!b || !b.options) {
    state.boardOptions = {};
    return;
  }
  const valid = {};
  for (const m of b.options) {
    const v = state.boardOptions[m.key];
    if (v && v !== m.default && m.choices.some((c) => c.value === v)) {
      valid[m.key] = v;
    }
  }
  state.boardOptions = valid;
}

function renderLibraries(filter = '') {
  const q = filter.trim().toLowerCase();
  const list = $('libList');
  list.innerHTML = '';
  const items = state.libraries.filter((lib) => {
    if (!q) return true;
    return (
      lib.name.toLowerCase().includes(q) ||
      lib.header.toLowerCase().includes(q) ||
      (lib.sentence || '').toLowerCase().includes(q)
    );
  });
  $('libCount').textContent = String(state.libraries.length);
  if (items.length === 0) {
    const empty = document.createElement('div');
    empty.style.cssText = 'padding:10px;color:var(--text-muted);font-size:12px;';
    empty.textContent = state.libraries.length === 0 ? '暂无第三方库' : '未匹配到库';
    list.appendChild(empty);
    return;
  }
  for (const lib of items) {
    const card = document.createElement('div');
    card.className = 'lib-card';
    card.innerHTML = `
      <div class="lib-card-top">
        <span class="lib-name" title="${lib.name}">${lib.name}</span>
        <span class="lib-ver">${lib.version ? 'v' + lib.version : ''}</span>
      </div>
      <div class="lib-desc">${lib.sentence || ''}</div>
      <div class="lib-card-foot">
        <span class="lib-hdr">&lt;${lib.header}&gt;</span>
        <button class="lib-insert-btn">+ #include</button>
      </div>
    `;
    card.querySelector('.lib-insert-btn').onclick = () => {
      const inc = `#include <${lib.header}>`;
      const cur = state.files['sketch.ino'] || '';
      if (cur.includes(inc)) {
        appendBuildLog(`[提示] sketch.ino 已包含 ${inc}`, 'log-line-info');
        return;
      }
      state.files[state.activeFile] = $('codeEditor').value;
      state.files['sketch.ino'] = `${inc}\n${cur}`;
      state.activeFile = 'sketch.ino';
      syncEditorFromState();
      savePersisted();
      appendBuildLog(`[已插入] ${inc}`, 'log-line-ok');
    };
    list.appendChild(card);
  }
}

async function refreshBoards(initial = false) {
  try {
    const resp = await fetch('/v1/boards');
    if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
    const data = await resp.json();
    state.boards = data.boards || [];
    let totalQueued = 0;
    let totalRunning = 0;
    const seenPools = new Set();
    for (const b of state.boards) {
      if (!seenPools.has(b.arch_pool)) {
        seenPools.add(b.arch_pool);
        totalQueued += b.queue?.queued || 0;
        totalRunning += b.queue?.running || 0;
      }
    }
    const qPill = $('queuePill');
    qPill.textContent = `集群在线 · 排队 ${totalQueued} / 编译中 ${totalRunning}`;
    qPill.className = totalQueued > 20 ? 'pill pill-amber' : 'pill pill-green';
    $('serverDot').style.background = 'var(--green)';

    if (initial) {
      const sel = $('boardSelect');
      sel.innerHTML = '';
      for (const b of state.boards) {
        const opt = document.createElement('option');
        opt.value = b.base_fqbn;
        opt.textContent = `${b.display_name || b.base_fqbn} (${b.firmware_ext})`;
        if (b.base_fqbn === state.fqbn) opt.selected = true;
        sel.appendChild(opt);
      }
      if (!state.boards.some((b) => b.base_fqbn === state.fqbn) && state.boards.length > 0) {
        state.fqbn = state.boards[0].base_fqbn;
      }
      sanitizeOptionsForBoard(currentBoard());
      renderOptionsDrawer();
      updateFqbnPreview();
    }
  } catch (err) {
    $('queuePill').textContent = '集群离线';
    $('queuePill').className = 'pill pill-red';
    $('serverDot').style.background = 'var(--red)';
  }
}

async function fetchLibraries() {
  try {
    const resp = await fetch('/v1/libraries');
    if (!resp.ok) return;
    const data = await resp.json();
    state.libraries = data.libraries || [];
    renderLibraries($('libSearch').value);
  } catch (_) {}
}

function populateTemplates() {
  const sel = $('templateSelect');
  for (const t of TEMPLATES) {
    const opt = document.createElement('option');
    opt.value = t.id;
    opt.textContent = t.name;
    sel.appendChild(opt);
  }
  sel.onchange = () => {
    const tpl = TEMPLATES.find((x) => x.id === sel.value);
    if (!tpl) return;
    state.fqbn = tpl.fqbn;
    $('boardSelect').value = tpl.fqbn;
    state.boardOptions = { ...(tpl.options || {}) };
    state.files = { ...tpl.files };
    state.activeFile = 'sketch.ino';
    sanitizeOptionsForBoard(currentBoard());
    renderOptionsDrawer();
    syncEditorFromState();
    savePersisted();
    sel.value = '';
  };
}

async function sha256Hex(uint8) {
  if (!crypto?.subtle) return '';
  const hashBuf = await crypto.subtle.digest('SHA-256', uint8);
  return Array.from(new Uint8Array(hashBuf)).map((b) => b.toString(16).padStart(2, '0')).join('');
}

function formatBytes(n) {
  if (n >= 1024 * 1024) return (n / (1024 * 1024)).toFixed(2) + ' MB';
  if (n >= 1024) return (n / 1024).toFixed(1) + ' KB';
  return n + ' B';
}

async function runCompile() {
  state.files[state.activeFile] = $('codeEditor').value;
  savePersisted();

  const board = currentBoard();
  if (!board) throw new Error('尚未加载板卡列表');

  switchConsoleTab('build');
  clearBuildLog();
  $('downloadBtn').disabled = true;
  state.lastFirmware = null;
  for (const id of ['timePill', 'sizePill', 'memPill', 'shaPill', 'cachePill']) {
    $(id).classList.add('hidden');
  }

  const t0 = performance.now();
  setStage('提交任务中...', 'pill-blue');
  setProgress(10, true);
  appendBuildLog(`[提交] 板型: ${board.display_name} (${$('fqbnPreview').textContent})`, 'log-line-info');

  const payload = {
    fqbn: board.base_fqbn,
    board_options: Object.keys(state.boardOptions).length ? state.boardOptions : undefined,
    files: state.files,
    no_cache: $('noCacheChk').checked,
  };

  const submitResp = await fetch('/v1/jobs', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
  const submitData = await submitResp.json();
  if (!submitResp.ok) {
    throw new Error(submitData.error || `提交失败 HTTP ${submitResp.status}`);
  }

  const jobId = submitData.job_id;
  if (submitData.queue_position > 1) {
    setStage(`排队中 (第 ${submitData.queue_position} 位)`, 'pill-amber');
    appendBuildLog(`[排队] 任务 ${jobId} 已入队，当前排在第 ${submitData.queue_position} 位...`, 'log-line-warn');
  } else {
    setStage('云端编译中...', 'pill-blue');
    appendBuildLog(`[编译] 任务 ${jobId} 正在沙箱中构建...`, 'log-line-info');
  }

  // Stream SSE logs until terminal event
  await new Promise((resolve, reject) => {
    const es = new EventSource(`/v1/jobs/${jobId}/events`);
    let finished = false;
    const finish = (fn, arg) => {
      if (finished) return;
      finished = true;
      es.close();
      fn(arg);
    };

    es.addEventListener('log', (e) => {
      try {
        const obj = JSON.parse(e.data);
        if (obj.line) {
          const isErr = /error:|fatal error:/i.test(obj.line);
          const isWarn = /warning:/i.test(obj.line);
          appendBuildLog(obj.line, isErr ? 'log-line-err' : isWarn ? 'log-line-warn' : '');
        }
      } catch (_) {}
    });

    es.addEventListener('running', () => {
      setStage('云端编译中...', 'pill-blue');
    });

    es.addEventListener('succeeded', () => finish(resolve, 'succeeded'));
    es.addEventListener('failed', () => finish(resolve, 'failed'));
    es.addEventListener('cancelled', () => finish(resolve, 'cancelled'));

    es.onerror = () => {
      // Fallback: check job status if SSE closes right at terminal transition
      setTimeout(async () => {
        if (finished) return;
        try {
          const r = await fetch(`/v1/jobs/${jobId}`);
          const j = await r.json();
          if (['succeeded', 'failed', 'cancelled'].includes(j.status)) {
            finish(resolve, j.status);
          }
        } catch (err) {
          finish(reject, err);
        }
      }, 300);
    };
  });

  // Fetch final job record
  const jobResp = await fetch(`/v1/jobs/${jobId}`);
  const job = await jobResp.json();
  if (job.status !== 'succeeded') {
    if (job.log_tail) appendBuildLog(job.log_tail, 'log-line-err');
    throw new Error(job.error_message || `编译失败 (${job.status})`);
  }

  // Download firmware & verify SHA-256 in browser!
  setStage('下载并校验 SHA-256...', 'pill-blue');
  setProgress(80, false);
  const dlResp = await fetch(`/v1/jobs/${jobId}/firmware`);
  if (!dlResp.ok) {
    throw new Error(`下载固件失败 HTTP ${dlResp.status}`);
  }
  const buf = await dlResp.arrayBuffer();
  const fwBytes = new Uint8Array(buf);
  const expectedSha = dlResp.headers.get('X-Firmware-SHA256') || job.firmware_sha256 || '';
  const gotSha = await sha256Hex(fwBytes);
  if (gotSha && expectedSha && gotSha !== expectedSha) {
    throw new Error(`固件 SHA-256 校验失败！got=${gotSha} want=${expectedSha}`);
  }

  const totalSec = ((performance.now() - t0) / 1000).toFixed(2);
  const compileSec = job.compile_ms != null ? (job.compile_ms / 1000).toFixed(2) : totalSec;

  state.lastFirmware = {
    bytes: fwBytes,
    name: job.firmware_name || `firmware${board.firmware_ext}`,
    sha256: expectedSha || gotSha,
    fqbn: board.base_fqbn,
    archPool: board.arch_pool,
    flashOffset: dlResp.headers.get('X-Flash-Offset') || board.flash_offset || '0x0',
    ext: board.firmware_ext,
  };

  $('downloadBtn').disabled = false;
  setStage('编译成功', 'pill-green');
  setProgress(100, false);

  const timePill = $('timePill');
  timePill.textContent = `编译 ${compileSec}s / 端到端 ${totalSec}s`;
  timePill.className = 'pill pill-green';
  timePill.classList.remove('hidden');

  const sizePill = $('sizePill');
  sizePill.textContent = `${state.lastFirmware.name} (${formatBytes(fwBytes.length)})`;
  sizePill.className = 'pill pill-blue';
  sizePill.classList.remove('hidden');

  if (job.flash_bytes > 0) {
    const mp = $('memPill');
    const flashPct = job.flash_max_bytes > 0 ? ` (${Math.round((job.flash_bytes / job.flash_max_bytes) * 100)}%)` : '';
    const ramStr = job.ram_bytes > 0 ? ` · RAM ${formatBytes(job.ram_bytes)}` : '';
    mp.textContent = `Flash ${formatBytes(job.flash_bytes)}${flashPct}${ramStr}`;
    mp.className = 'pill';
    mp.classList.remove('hidden');
  }

  const shaPill = $('shaPill');
  shaPill.textContent = `SHA-256 ✓ ${(expectedSha || gotSha).slice(0, 12)}`;
  shaPill.className = 'pill pill-green';
  shaPill.classList.remove('hidden');

  if (job.cache_hit) {
    const cp = $('cachePill');
    cp.textContent = '缓存命中';
    cp.className = 'pill pill-amber';
    cp.classList.remove('hidden');
  }

  appendBuildLog(
    `[完成] ${state.lastFirmware.name} (${fwBytes.length} B) SHA-256 端到端核验通过！编译 ${compileSec}s，总耗时 ${totalSec}s`,
    'log-line-ok',
  );
  refreshBoards(false);
  return state.lastFirmware;
}

async function flashFirmwareToHardware(fw) {
  if (!('serial' in navigator)) {
    throw new Error('当前浏览器不支持 WebSerial API，请使用桌面版 Chrome / Edge（且通过 HTTPS 访问）');
  }

  // Remember if Serial Monitor was connected so we can cleanly hand off and reconnect
  let port = state.serial.port;
  const wasConnected = state.serial.connected;
  if (wasConnected) {
    appendBuildLog('[串口] 正在临时暂停串口监视器以释放烧录通道...', 'log-line-info');
    await disconnectSerial(false);
  }

  if (!port) {
    setStage('请在浏览器弹窗中选择串口...', 'pill-amber');
    port = await navigator.serial.requestPort();
    state.serial.port = port;
  }

  setStage('WebSerial 烧录中...', 'pill-amber');
  setProgress(0, false);

  if (fw.archPool === 'avr') {
    await flashAvrUno({
      port,
      hexBytes: fw.bytes,
      onLog: (msg) => appendBuildLog(msg, 'log-line-info'),
      onProgress: (written, total) => {
        const pct = Math.round((written / total) * 100);
        setProgress(pct, false);
        setStage(`AVR 烧录中 ${pct}%`, 'pill-amber');
      },
    });
  } else {
    const baudrate = parseInt($('flashBaudSelect').value, 10) || 460800;
    const eraseAll = $('eraseAllChk').checked;
    const transport = new Transport(port, false);
    const terminal = {
      clean() {},
      writeLine(data) { appendBuildLog(`[esptool] ${data}`); },
      write(data) {
        const clean = String(data).replace(/\r/g, '').trim();
        if (clean) appendBuildLog(`[esptool] ${clean}`);
      },
    };
    const loader = new ESPLoader({
      transport,
      baudrate,
      romBaudrate: 115200,
      terminal,
    });

    try {
      appendBuildLog(`[ESP] 正在连接芯片并加载 Stub (目标波特率 ${baudrate})...`, 'log-line-info');
      const chipName = await loader.main('default_reset');
      appendBuildLog(`[ESP] 已识别芯片: ${chipName}`, 'log-line-ok');

      const offset = parseInt(fw.flashOffset || '0x0', 16) || 0;
      await loader.writeFlash({
        fileArray: [{ data: fw.bytes, address: offset }],
        flashSize: 'keep',
        flashMode: 'keep',
        flashFreq: 'keep',
        eraseAll,
        compress: true,
        reportProgress: (_idx, written, total) => {
          const pct = Math.round((written / total) * 100);
          setProgress(pct, false);
          setStage(`ESP 烧录中 ${pct}% (${formatBytes(written)}/${formatBytes(total)})`, 'pill-amber');
        },
      });
      await loader.after('hard_reset');
      appendBuildLog('[ESP] 烧录并硬复位完成！新固件已启动运行。', 'log-line-ok');
    } finally {
      try {
        await transport.disconnect();
      } catch (_) {}
    }
  }

  setStage('编译并烧录完成', 'pill-green');
  setProgress(100, false);

  if (wasConnected) {
    setTimeout(() => connectSerial(port), 500);
  }
}

async function handleAction(withFlash) {
  if (state.busy) return;
  state.busy = true;
  $('compileBtn').disabled = true;
  $('flashBtn').disabled = true;
  try {
    const fw = await runCompile();
    if (withFlash) {
      await flashFirmwareToHardware(fw);
    }
  } catch (err) {
    setStage('执行失败', 'pill-red');
    setProgress(0, false);
    appendBuildLog(`[错误] ${err?.message || err}`, 'log-line-err');
  } finally {
    state.busy = false;
    $('compileBtn').disabled = false;
    $('flashBtn').disabled = false;
  }
}

function downloadLastFirmware() {
  const fw = state.lastFirmware;
  if (!fw) return;
  const blob = new Blob([fw.bytes], { type: 'application/octet-stream' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = fw.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

// Serial Monitor
function appendSerialText(text) {
  const el = $('serialLog');
  el.textContent += text;
  if (el.textContent.length > 120000) {
    el.textContent = el.textContent.slice(-80000);
  }
  el.scrollTop = el.scrollHeight;
}

function updateSerialUI() {
  const conn = state.serial.connected;
  $('serialConnectBtn').textContent = conn ? '断开串口' : '连接串口';
  $('serialConnectBtn').className = conn ? 'btn btn-sm btn-danger' : 'btn btn-sm btn-primary';
  $('serialResetBtn').disabled = !conn;
  $('serialInput').disabled = !conn;
  $('serialSendBtn').disabled = !conn;
  $('serialStatePill').textContent = conn ? `已连接 (${state.serial.baud} baud)` : '未连接';
  $('serialStatePill').className = conn ? 'pill pill-green' : 'pill';
}

async function connectSerial(existingPort = null) {
  if (!('serial' in navigator)) {
    appendSerialText('[错误] 浏览器不支持 WebSerial API，请使用 Chrome / Edge 桌面版（HTTPS）。\n');
    return;
  }
  try {
    const port = existingPort || await navigator.serial.requestPort();
    const baud = parseInt($('serialBaudSelect').value, 10) || 115200;
    await port.open({ baudRate: baud });
    state.serial.port = port;
    state.serial.baud = baud;
    state.serial.connected = true;
    state.serial.keepReading = true;
    state.serial.writer = port.writable.getWriter();
    updateSerialUI();
    appendSerialText(`\n--- 串口已连接 (${baud} baud) ---\n`);

    const decoder = new TextDecoder();
    const reader = port.readable.getReader();
    state.serial.reader = reader;
    (async () => {
      try {
        while (state.serial.keepReading) {
          const { value, done } = await reader.read();
          if (done) break;
          if (value) appendSerialText(decoder.decode(value, { stream: true }));
        }
      } catch (err) {
        if (state.serial.keepReading) appendSerialText(`\n[串口断开] ${err.message}\n`);
      } finally {
        try { reader.releaseLock(); } catch (_) {}
      }
    })();
  } catch (err) {
    appendSerialText(`[连接失败] ${err.message}\n`);
    state.serial.connected = false;
    updateSerialUI();
  }
}

async function disconnectSerial(forgetPort = false) {
  state.serial.keepReading = false;
  if (state.serial.reader) {
    try { await state.serial.reader.cancel(); } catch (_) {}
    state.serial.reader = null;
  }
  if (state.serial.writer) {
    try { state.serial.writer.releaseLock(); } catch (_) {}
    state.serial.writer = null;
  }
  if (state.serial.port) {
    try { await state.serial.port.close(); } catch (_) {}
    if (forgetPort) state.serial.port = null;
  }
  state.serial.connected = false;
  updateSerialUI();
}

async function sendSerialLine() {
  if (!state.serial.connected || !state.serial.writer) return;
  const input = $('serialInput');
  const txt = input.value;
  input.value = '';
  const bytes = new TextEncoder().encode(txt + '\r\n');
  await state.serial.writer.write(bytes);
}

function switchConsoleTab(tab) {
  const isBuild = tab === 'build';
  $('tabBuildBtn').classList.toggle('active', isBuild);
  $('tabSerialBtn').classList.toggle('active', !isBuild);
  $('buildPane').classList.toggle('hidden', !isBuild);
  $('serialPane').classList.toggle('hidden', isBuild);
}

function wireEvents() {
  const editor = $('codeEditor');
  editor.addEventListener('input', () => {
    state.files[state.activeFile] = editor.value;
    updateGutter();
    savePersisted();
  });
  editor.addEventListener('scroll', () => {
    $('lineGutter').scrollTop = editor.scrollTop;
  });
  editor.addEventListener('keydown', (e) => {
    if (e.key === 'Tab') {
      e.preventDefault();
      const s = editor.selectionStart;
      const end = editor.selectionEnd;
      editor.value = editor.value.substring(0, s) + '  ' + editor.value.substring(end);
      editor.selectionStart = editor.selectionEnd = s + 2;
      state.files[state.activeFile] = editor.value;
      updateGutter();
      savePersisted();
    } else if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
      e.preventDefault();
      handleAction(e.shiftKey);
    }
  });

  $('boardSelect').onchange = () => {
    state.fqbn = $('boardSelect').value;
    sanitizeOptionsForBoard(currentBoard());
    renderOptionsDrawer();
    updateFqbnPreview();
    savePersisted();
  };

  $('toggleOptsBtn').onclick = () => {
    $('optionsDrawer').classList.toggle('open');
  };

  $('resetOptsBtn').onclick = () => {
    state.boardOptions = {};
    renderOptionsDrawer();
    updateFqbnPreview();
    savePersisted();
  };

  $('addFileBtn').onclick = () => {
    const name = prompt('输入新文件名（支持 .h / .hpp / .cpp / .c / .ino）：', 'helper.h');
    if (!name) return;
    const clean = name.trim();
    if (!/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}\.(ino|h|hpp|c|cpp)$/i.test(clean)) {
      alert('文件名不合法，请使用字母/数字并带 .h/.cpp/.c/.ino 后缀');
      return;
    }
    if (state.files[clean]) {
      alert('文件已存在');
      return;
    }
    state.files[state.activeFile] = editor.value;
    state.files[clean] = clean.endsWith('.h') || clean.endsWith('.hpp') ? '#pragma once\n' : '';
    state.activeFile = clean;
    syncEditorFromState();
    savePersisted();
  };

  $('libSearch').oninput = (e) => renderLibraries(e.target.value);
  $('compileBtn').onclick = () => handleAction(false);
  $('flashBtn').onclick = () => handleAction(true);
  $('downloadBtn').onclick = downloadLastFirmware;
  $('clearLogBtn').onclick = clearBuildLog;
  $('tabBuildBtn').onclick = () => switchConsoleTab('build');
  $('tabSerialBtn').onclick = () => switchConsoleTab('serial');

  $('serialConnectBtn').onclick = () => {
    if (state.serial.connected) disconnectSerial(true);
    else connectSerial();
  };
  $('serialResetBtn').onclick = async () => {
    if (!state.serial.port) return;
    try {
      await state.serial.port.setSignals({ dataTerminalReady: false, requestToSend: true });
      await new Promise((r) => setTimeout(r, 120));
      await state.serial.port.setSignals({ dataTerminalReady: false, requestToSend: false });
      appendSerialText('\n--- 已发送硬件复位信号 (RTS) ---\n');
    } catch (err) {
      appendSerialText(`\n[复位失败] ${err.message}\n`);
    }
  };
  $('serialClearBtn').onclick = () => { $('serialLog').textContent = ''; };
  $('serialSendBtn').onclick = sendSerialLine;
  $('serialInput').addEventListener('keydown', (e) => {
    if (e.key === 'Enter') sendSerialLine();
  });
}

async function init() {
  loadPersisted();
  populateTemplates();
  wireEvents();
  syncEditorFromState();
  await Promise.all([refreshBoards(true), fetchLibraries()]);
  setInterval(() => refreshBoards(false), 8000);
}

init();
