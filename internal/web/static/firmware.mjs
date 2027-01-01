const verified = new Map();

// Snapshot the whole project, not just the active tab or its save timestamp.
export function buildInputs(state, coreVersion, standardLink) {
  return {
    fqbn: state.fqbn, coreVersion, standardLink,
    options: JSON.stringify(Object.entries(state.boardOptions).sort()), files: { ...state.files },
  };
}

export function sameBuild(a, b) {
  return a.fqbn === b.fqbn && a.coreVersion === b.coreVersion &&
    a.standardLink === b.standardLink && a.options === b.options &&
    Object.keys(a.files).length === Object.keys(b.files).length &&
    Object.keys(a.files).every(name => a.files[name] === b.files[name]);
}

export function isMega2560(fqbn, options) {
  return fqbn === 'arduino:avr:mega' && (options.cpu === undefined || options.cpu === 'atmega2560');
}

export function isAVR32U4(fqbn) {
  return fqbn === 'arduino:avr:leonardo' || fqbn === 'arduino:avr:micro';
}

// Only generic targets have a tested browser transport and matching block pin maps.
export function isBoardModel(fqbn) {
  return fqbn === 'arduino:avr:pro' || (fqbn?.startsWith('esp32:esp32:') &&
    !/^esp32:esp32:esp32(?:s[23]|c[356])?$/.test(fqbn));
}

export function boardMatches(item, query) {
  const normalize = text => text.toLowerCase().replace(/[\s_:-]+/g, '');
  return normalize([item.label, item.value, item.group, item.chip].join(' ')).includes(normalize(query));
}

export function flashRestriction(fqbn, options, caps) {
  if (fqbn === 'arduino:avr:pro') return 'Pro Mini · 请核对电压和频率，当前支持编译和下载 HEX，暂不支持网页烧录。';
  if (isBoardModel(fqbn)) return '使用该型号的默认配置 · 可下载合并 BIN（0x0），暂不支持网页烧录。';
  if (isAVR32U4(fqbn)) return 'ATmega32U4 · 支持编译和下载 HEX，暂不支持网页烧录。';
  if (fqbn.startsWith('STMicroelectronics:stm32:') && (!caps.hasWebSerial || caps.android || caps.ios || caps.isSecure === false)) {
    return 'STM32 测试中 · 串口烧录需要电脑 Chrome / Edge 的 Web Serial。可下载 BIN，写入地址 0x08000000。';
  }
  if (isMega2560(fqbn, options) && (!caps.hasWebSerial || !caps.supported || caps.android || caps.ios || caps.isSecure === false)) {
    return 'Mega 2560 网页烧录测试中 · 请使用电脑 Chrome / Edge 的 Web Serial，当前可下载 HEX。';
  }
  if (fqbn === 'arduino:avr:mega' && !isMega2560(fqbn, options) && options.cpu !== 'atmega1280') {
    return '无法确认 Mega 处理器，请核对板型。当前可下载 HEX。';
  }
  if (!caps.supported) return caps.ios
    ? 'iPhone / iPad 不支持 USB 直刷，可下载固件或换用电脑 Chrome / Edge。'
    : '当前浏览器不支持 USB 直刷，可下载固件或换用 HTTPS 下的 Chrome / Edge。';
  return '';
}

export function checkEspChip(fqbn, detected) {
  const expected = fqbn.split(':')[2];
  if (!detected || !/^ESP32(?:-[SC][0-9]+)?$/.test(detected)) {
    throw new Error('无法确认 ESP 芯片型号，已停止烧录。请检查串口和开发板。');
  }
  if (detected.replace('-', '').toLowerCase() !== expected) {
    throw new Error('芯片不匹配：检测到 ' + detected + '，目标为 ' + expected + '。请重新选择开发板。');
  }
}

export function firmwareFilename(name, fw) {
  const project = name.replace(/[\\/:*?"<>|]/g, '_');
  if (fw.archPool === 'stm32') return project + '-STM32F103C8T6.bin';
  if (fw.baseFqbn === 'arduino:avr:pro') return project + '-pro-' + (fw.boardOptions?.cpu || '16MHzatmega328') + '.hex';
  const ext = fw.archPool === 'avr' ? '.hex' : (fw.name.endsWith('.merged.bin') ? '.merged.bin' : '.bin');
  return project + '-' + fw.baseFqbn.split(':').pop() + ext;
}

export function snapshotTarget(board, options) {
  return Object.freeze({
    fqbn: board.base_fqbn,
    baseFqbn: board.base_fqbn,
    archPool: board.arch_pool,
    flashOffset: board.flash_offset || '0x0',
    ext: board.firmware_ext,
    displayName: board.display_name || board.base_fqbn,
    boardOptions: Object.freeze({ ...options }),
  });
}

async function fetchVerified(fw) {
  const expected = fw.sha256;
  if (!/^[a-f0-9]{64}$/.test(expected) || !Number.isSafeInteger(fw.size) || fw.size <= 0) {
    throw new Error('任务缺少有效的固件摘要或长度');
  }
  const cached = verified.get(expected);
  if (cached && cached.length === fw.size && fw.archPool !== 'stm32') {
    fw.delivery = { local: true };
    return cached.slice();
  }

  if (!globalThis.crypto?.subtle) throw new Error('无法在浏览器校验 SHA-256，请使用 HTTPS');
  const start = performance.now();
  const resp = await fetch(`/v1/jobs/${fw.jobId}/firmware`);
  if (!resp.ok) throw new Error(`下载固件失败 HTTP ${resp.status}`);
  const header = resp.headers.get('X-Firmware-SHA256');
  if (fw.archPool === 'stm32' && (resp.headers.get('X-Flash-Offset') !== fw.flashOffset ||
      resp.headers.get('X-Firmware-Ext') !== '.bin' || resp.headers.get('X-Core-Version') !== fw.coreVersion)) {
    throw new Error('STM32 固件写入地址、格式或内核版本不匹配。');
  }
  if (header && header !== expected) throw new Error('下载响应与任务的 SHA-256 不一致');
  const bytes = new Uint8Array(await resp.arrayBuffer());
  if (bytes.length !== fw.size) throw new Error('固件长度与任务不一致');
  const received = performance.now();
  const hash = await globalThis.crypto.subtle.digest('SHA-256', bytes);
  const actual = Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, '0')).join('');
  if (actual !== expected) throw new Error('固件 SHA-256 校验不一致');
  fw.delivery = { download: received - start, sha: performance.now() - received };
  verified.set(expected, bytes.slice());
  if (verified.size > 10) verified.delete(verified.keys().next().value);
  return bytes;
}

// Prefetch and a concurrent download share one verification. A failed attempt can be retried.
export function ensureFirmware(fw, render) {
  if (fw.bytes) return Promise.resolve(fw);
  if (fw.pending) return fw.pending;
  render('active');
  fw.pending = fetchVerified(fw).then(bytes => {
    fw.bytes = bytes;
    render('done');
    return fw;
  }, err => {
    render('error');
    throw err;
  }).finally(() => { fw.pending = null; });
  return fw.pending;
}
