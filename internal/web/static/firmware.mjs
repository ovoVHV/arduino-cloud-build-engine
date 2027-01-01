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

// Board-specific pin maps are not shared with the block editor.
export function isBoardModel(fqbn) {
  return fqbn === 'arduino:avr:pro' || (fqbn?.startsWith('esp32:esp32:') &&
    !/^esp32:esp32:esp32(?:s[23]|c[356])?$/.test(fqbn));
}

export const PICO = 'arduino:mbed_rp2040:pico';
export const MINIMA = 'arduino:renesas_uno:minima';
export const R4_WIFI = 'arduino:renesas_uno:unor4wifi';
export const PRO = 'arduino:avr:pro';
const espModels = new Map([
  ...['esp32cam', 'esp32doit-devkit-v1', 'esp32wrover', 'lolin32', 'nodemcu-32s'].map(id => ['esp32:esp32:' + id, 'ESP32']),
  ...['C3', 'C6', 'S3'].map(s => ['esp32:esp32:XIAO_ESP32' + s, 'ESP32-' + s]),
  ...['generic', 'nodemcuv2', 'd1_mini'].map(id => ['esp8266:esp8266:' + id, 'ESP8266']),
]);

export function isExtended(id) {
  return [PICO, MINIMA, R4_WIFI].includes(id) || espModels.get(id) === 'ESP8266';
}

export function proConfig(options) {
  const cpu = options.cpu ?? '16MHzatmega328';
  if (!/^(8|16)MHzatmega(328|168)$/.test(cpu)) throw new Error('请核对 Pro Mini 处理器及频率。');
  const small = cpu.endsWith('168');
  return { cpu: small ? 'atmega168' : 'atmega328', baudRate: small ? 19200 : 57600,
    capacity: small ? 14336 : 30720, verify: true, label: (small ? 'ATmega168' : 'ATmega328P') +
      (cpu.startsWith('8') ? ' · 3.3 V / 8 MHz' : ' · 5 V / 16 MHz') };
}

export function flashHint(id, options) {
  if (isAVR32U4(id)) return '烧录测试中 · Caterina · 首次复位后需选择新出现的启动串口，未出现可按 RESET';
  if (id === PRO) return '烧录测试中 · ' + proConfig(options).label + ' · 使用匹配电压、带 DTR 的 USB 转串口模块';
  if (id === MINIMA) return '烧录测试中 · 双击 RESET 进入 DFU 后选择 UNO R4 Minima USB 设备';
  if (id === R4_WIFI) return '烧录测试中 · 使用 UNO R4 WiFi 板载 USB 串口，写入主控 RA4M1';
  if (id === PICO) return '烧录测试中 · 按住 BOOTSEL 接入 USB，选择 RPI-RP2 盘；也可把 UF2 拖入该盘';
  if (espModels.get(id) === 'ESP8266') return '烧录测试中 · ' + (id.endsWith(':generic') ? '1 MB，GPIO0 接地后复位' : '4 MB，自动复位失败时按住 FLASH 再按 RST');
  if (espModels.has(id)) return '烧录测试中 · ' + (id.endsWith(':esp32cam') ? 'ESP32-CAM：GPIO0 接地后复位，写完断开 GPIO0 再复位' : '将写入完整固件，请核对板上型号');
  return '';
}

export function boardMatches(item, query) {
  const normalize = text => text.toLowerCase().replace(/[\s_:-]+/g, '');
  return normalize([item.label, item.value, item.group, item.chip].join(' ')).includes(normalize(query));
}

export function flashRestriction(fqbn, options, caps) {
  const desktop = !caps.android && !caps.ios && caps.isSecure !== false;
  if (fqbn === PICO) return desktop && caps.directory ? '' : '按住 BOOTSEL 连接 Pico，将下载的 UF2 拖到 RPI-RP2 盘。';
  if (fqbn === MINIMA) return desktop && caps.usb ? '' : 'Minima 需要电脑 Chrome / Edge 的 WebUSB，可下载 BIN。';
  if (fqbn === PRO) {
    try { proConfig(options); } catch (e) { return e.message; }
  }
  if ((fqbn === PRO || fqbn === R4_WIFI || espModels.has(fqbn)) && (!desktop || !caps.hasWebSerial)) {
    return '网页烧录测试中 · 请使用电脑 Chrome / Edge 的 Web Serial，当前可下载固件。';
  }
  if ((isBoardModel(fqbn) && fqbn !== PRO || fqbn.startsWith('esp8266:')) && !espModels.has(fqbn)) return '该型号仅支持下载固件。';
  if (isAVR32U4(fqbn) && (!desktop || !caps.hasWebSerial || !caps.supported)) {
    return 'ATmega32U4 烧录测试中 · 请使用电脑 Chrome / Edge 的 Web Serial，当前可下载 HEX。';
  }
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
  const expected = espModels.get(fqbn)?.replace('-', '').toLowerCase() ||
    (/^esp32:esp32:esp32(?:s[23]|c[356])?$/.test(fqbn) ? fqbn.split(':')[2] : '');
  if (!detected || !/^(ESP8266|ESP32(?:-[SC][0-9]+)?)$/.test(detected)) {
    throw new Error('无法确认 ESP 芯片型号，已停止烧录。请检查串口和开发板。');
  }
  if (detected.replace('-', '').toLowerCase() !== expected) {
    throw new Error('芯片不匹配：检测到 ' + detected + '，目标为 ' + expected + '。请重新选择开发板。');
  }
}

export async function verifyEspModel(fw, loader) {
  const chip = espModels.get(fw.baseFqbn);
  checkEspChip(fw.baseFqbn, loader.chip?.CHIP_NAME);
  if (!chip) return;
  const b = fw.bytes;
  const mb = fw.baseFqbn.endsWith(':generic') ? 1 : chip === 'ESP32-S3' ? 8 : 4;
  const legacy = chip === 'ESP8266';
  const boot = chip === 'ESP32' ? 4096 : 0;
  const app = legacy ? 4096 : 65536;
  const chipId = { ESP32: 0, 'ESP32-C3': 5, 'ESP32-S3': 9, 'ESP32-C6': 13 }[chip];
  if (fw.flashOffset !== '0x0' || fw.ext !== (legacy ? '.bin' : '.merged.bin') ||
      b.length < app + 24 || b.length > mb * 1048576 || b[boot] !== 0xe9 || b[app] !== 0xe9 ||
      (legacy ? (b[3] >> 4) !== (mb === 1 ? 2 : 4) || b.length > (mb === 1 ? 0xeb000 : 0x100000)
        : [boot, app].some(i => b[i+12] !== chipId || b[i+13] !== 0) || b[0x8000] !== 0xaa || b[0x8001] !== 0x50)) {
    throw new Error('固件格式、地址或芯片标识不匹配，未写入。');
  }
  const size = await loader.detectFlashSize();
  if (!/^\d+MB$/.test(size) || parseInt(size, 10) < mb) {
    throw new Error('无法确认 Flash 容量达到 ' + mb + ' MB，未写入。');
  }
}

export function firmwareFilename(name, fw) {
  const project = name.replace(/[\\/:*?"<>|]/g, '_');
  if (fw.baseFqbn === PICO) return project + '-pico.uf2';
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
  const strict = fw.archPool === 'stm32' || fw.archPool === 'extended' || isBoardModel(fw.baseFqbn) || isAVR32U4(fw.baseFqbn);
  if (cached && cached.length === fw.size && !strict) {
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
  if (strict && fw.archPool !== 'stm32' && (header !== expected || resp.headers.get('X-Firmware-Ext') !== fw.ext ||
      (fw.archPool !== 'avr' && (resp.headers.get('X-Flash-Offset') !== fw.flashOffset || resp.headers.get('X-Core-Version') !== fw.coreVersion)))) {
    throw new Error('固件格式、摘要、地址或内核与所选板型不匹配。');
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
