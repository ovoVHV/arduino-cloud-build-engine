import { md5 } from './partition-md5.mjs';
import { layouts } from './esp-layouts.mjs?v=1';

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

export function validateBoardLayout(menus, options) {
  const partitions = menus.find(m => m.key === 'PartitionScheme');
  if (!partitions) return;
  const usbMode = menus.find(m => m.key === 'USBMode');
  if (usbMode && (options.MSCOnBoot === 'msc' || options.DFUOnBoot === 'dfu') &&
      (options.USBMode ?? usbMode.default) !== 'default') {
    throw new Error('启用 MSC 或 DFU 前，请将 USB 模式切换为 USB-OTG (TinyUSB)。');
  }
  if (options.FlashMode === 'opi' && options.PSRAM !== 'opi') {
    throw new Error('OPI Flash 需要 OPI PSRAM。请核对模组规格，常见 N16R8 的 Flash 模式为 QIO。');
  }
  const scheme = options.PartitionScheme ?? partitions.default;
  const required = partitions.min_flash_mb?.[scheme];
  const size = options.FlashSize ?? menus.find(m => m.key === 'FlashSize')?.default;
  if (!required || !/^(2|4|8|16|32)M$/.test(size)) throw new Error('分区或 Flash 配置无效，请刷新后重新选择。');
  if (parseInt(size, 10) < required) {
    throw new Error('分区 ' + scheme + ' 至少需要 ' + required + ' MB Flash，当前为 ' + size + '。请按实物容量选择更小的分区。');
  }
}

function erased(bytes, start, end) {
  for (let i = start; i < end; i++) if (bytes[i] !== 0xff) return false;
  return true;
}

// CLI images may be padded to flash capacity. Count the segment headers,
// payload, aligned checksum and optional digest against the actual app slot.
async function imageEnd(bytes, view, app, capacity) {
  const limit = Math.min(bytes.length, app + capacity);
  const count = bytes[app+1], hash = bytes[app+23];
  if (app+24 > limit || !count || count > 16 || hash > 1) return false;
  let pos = app+24, checksum = 0xef;
  for (let i = 0; i < count; i++) {
    if (pos+8 > limit) return false;
    const size = view.getUint32(pos+4, true);
    pos += 8;
    const end = pos+size;
    if (size % 4 || end > limit) return false;
    for (; pos < end; pos++) checksum ^= bytes[pos];
  }
  pos = Math.ceil((pos+1)/16)*16;
  if (pos > limit || bytes[pos-1] !== checksum) return false;
  if (hash) {
    if (pos+32 > limit || !globalThis.crypto?.subtle) return false;
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes.subarray(app, pos)));
    if (!digest.every((v, i) => v === bytes[pos+i])) return false;
    pos += 32;
  }
  return erased(bytes, pos, limit) ? pos : false;
}

const hex = bytes => Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
const sha256 = async bytes => hex(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)));
const md5hex = bytes => hex(md5(bytes));

export function firmwareCoreVersion(selected, submitted, completed) {
  const version = completed || submitted;
  if (!version || (selected && selected !== version) || (submitted && submitted !== version)) {
    throw new Error('服务器未返回一致的 ESP32 Core 版本，无法确认固件，请检查编译服务配置。');
  }
  return version;
}

async function espSegments(fw, boot, limit) {
  const bytes = fw.bytes;
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  const spans = [];
  let capacity = 0, ota = false;
  for (let i = 0x8000; i < 0x8c00; i += 32) {
    const magic = view.getUint16(i, true);
    if (magic === 0xebeb) {
      if (!capacity || !erased(bytes, i+2, i+16) || !erased(bytes, i+32, 0x8c00)) return false;
      const sum = md5(bytes.subarray(0x8000, i));
      if (!sum.every((v, j) => v === bytes[i+16+j])) return false;
      const bootEnd = await imageEnd(bytes, view, boot, 0x8000-boot);
      const appEnd = await imageEnd(bytes, view, 0x10000, capacity);
      if (!bootEnd || !appEnd || !erased(bytes, appEnd, bytes.length)) return false;
      const core = layouts[fw.coreVersion];
      const scheme = fw.boardOptions?.PartitionScheme || core?.defaults[fw.baseFqbn.split(':')[2]];
      const table = bytes.subarray(0x8000, 0x8c00);
      const digest = await sha256(table);
      if (digest !== core?.schemes[scheme] || digest !== fw.partitionSHA256) {
        throw new Error('分区表与所选板型、内核、分区方案或构建记录不符，未写入。请重新编译。');
      }
      const files = [{address:boot, data:bytes.subarray(boot, bootEnd)}, {address:0x8000, data:table}];
      // Never infer OTA from non-FF bytes. Some schemes use this space for data.
      if (ota) {
        const data = bytes.subarray(0xe000, 0x10000);
        if (await sha256(data) !== core.ota) return false;
        files.push({address:0xe000, data});
      }
      files.push({address:0x10000, data:bytes.subarray(0x10000, appEnd)});
      return files;
    }
    const start = view.getUint32(i + 4, true), len = view.getUint32(i + 8, true);
    if (magic !== 0x50aa || !len || start < 0x9000 || start + len > limit) return false;
    const app = bytes[i+2] === 0;
    if (len % 0x1000 || start % (app ? 0x10000 : 0x1000)) return false;
    if (bytes[i+2] === 1 && bytes[i+3] === 0) {
      if (start !== 0xe000 || len !== 0x2000) return false;
      ota = true;
    }
    if (spans.some(([lo, hi]) => start < hi && lo < start+len)) return false;
    spans.push([start, start+len]);
    if (app && start === 0x10000 && [0, 0x10].includes(bytes[i+3])) capacity = len;
  }
  return false;
}

export async function verifyEspModel(fw, loader) {
  checkEspChip(fw.baseFqbn, loader.chip?.CHIP_NAME);
  const chip = loader.chip.CHIP_NAME;
  const b = fw.bytes;
  const configured = fw.boardOptions?.FlashSize ?? '4M';
  const mb = espModels.has(fw.baseFqbn) ? (fw.baseFqbn.endsWith(':generic') ? 1 : chip === 'ESP32-S3' ? 8 : 4)
    : /^(2|4|8|16|32)M$/.test(configured) ? parseInt(configured, 10) : 0;
  const legacy = chip === 'ESP8266';
  let files;
  const boot = chip === 'ESP32-C5' ? 8192 : ['ESP32','ESP32-S2'].includes(chip) ? 4096 : 0;
  const app = legacy ? 4096 : 65536;
  const chipId = { ESP32: 0, 'ESP32-S2': 2, 'ESP32-C3': 5, 'ESP32-S3': 9, 'ESP32-C6': 13, 'ESP32-C5': 23 }[chip];
  if (!(b instanceof Uint8Array) || !mb || fw.flashOffset !== '0x0' || fw.ext !== (legacy ? '.bin' : '.merged.bin') ||
      b.length < app + 24 || b.length > mb * 1048576 || b[boot] !== 0xe9 || b[app] !== 0xe9 ||
      (legacy ? (b[3] >> 4) !== (mb === 1 ? 2 : 4) || b.length > (mb === 1 ? 0xeb000 : 0x100000)
        : [boot, app].some(i => b[i+12] !== chipId || b[i+13] !== 0) ||
          2 ** (b[boot+3] >> 4) !== mb || !(files = await espSegments(fw, boot, mb * 1048576)))) {
    throw new Error('固件格式、地址或芯片标识不匹配，未写入。');
  }
  let size;
  try { size = await loader.detectFlashSize(); } catch { /* Unknown capacity is not safe to write. */ }
  if (!/^\d+MB$/.test(size) || parseInt(size, 10) < mb) {
    throw new Error('无法确认 Flash 容量达到 ' + mb + ' MB，未写入。');
  }
  return legacy ? [{address:0, data:b}] : files;
}

export async function writeEspFirmware(fw, loader, {eraseAll, confirmChange, beforeWrite, progress}) {
  const fileArray = await verifyEspModel(fw, loader);
  const legacy = loader.chip.CHIP_NAME === 'ESP8266';
  if (!legacy) {
    if (!loader.IS_STUB) throw new Error('无法加载安全分段烧录所需的 Stub，未写入。');
    if (!eraseAll) {
      const table = fileArray.find(f => f.address === 0x8000).data;
      let device;
      try { device = await loader.flashMd5sum(0x8000, table.length); } catch {}
      if (!/^[a-f0-9]{32}$/i.test(device)) throw new Error('无法核对设备分区表，未写入。请检查串口后重试。');
      if (device.toLowerCase() !== md5hex(table) &&
          !await confirmChange('板上分区表与本次固件不同或为空。继续会改变分区布局，可能导致 WiFi 配置、NVS 和文件系统数据丢失。\n请先备份。确认要更改分区并烧录吗？')) {
        throw new Error('已取消分区变更，未写入。');
      }
    }
  }
  const total = fileArray.reduce((n, f) => n + f.data.length, 0);
  beforeWrite();
  await loader.writeFlash({
    fileArray, flashSize:'keep', flashMode:'keep', flashFreq:'keep', eraseAll, compress:true,
    ...(!legacy && {calculateMD5Hash: md5hex}),
    reportProgress(index, written, compressed) {
      const done = fileArray.slice(0, index).reduce((n, f) => n + f.data.length, 0);
      progress(done + Math.round(fileArray[index].data.length * written / compressed), total);
    },
  });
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
  const resp = await fetch(`/v1/jobs/${fw.jobId}/firmware`, {
    headers: fw.baseFqbn?.startsWith('esp32:') ? {'X-ACBE-ESP-Flash':'segments-v1'} : {},
  });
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
