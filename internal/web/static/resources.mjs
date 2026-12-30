import { SOURCE_NAME } from './projects.mjs?v=1';

// The public catalog contains third-party libraries only. Keep a small set
// of common headers shared by the supported versions of each board family.
export function boardLibraries(fqbn) {
  const common = ['Wire', 'SPI', 'EEPROM'];
  const names = fqbn.startsWith('arduino:avr:') ? [...common, 'SoftwareSerial', 'HID']
    : fqbn.startsWith('STMicroelectronics:stm32:') ? [...common, 'SoftwareSerial', 'Servo', 'IWatchdog']
    : fqbn.startsWith('esp32:esp32:') ? [
      'WiFi', 'WebServer', 'HTTPClient', 'Preferences', ...common, 'LittleFS',
      'SD', 'SD_MMC', 'SPIFFS', 'FS', 'FFat', 'Ticker', 'Network', 'NetworkClientSecure',
      'WiFiClientSecure', 'ArduinoOTA', 'ESPmDNS', 'DNSServer', 'AsyncUDP',
      'HTTPUpdate', 'HTTPUpdateServer', 'Update', 'ETH', 'ESP32_NOW', 'ESP_I2S',
      ...(fqbn === 'esp32:esp32:esp32' ? ['BluetoothSerial'] : []),
    ] : [];
  return names.map(name => ({ name, header: name + '.h' }));
}

export const isHeader = name => SOURCE_NAME.test(name) && /\.(?:h|hpp)$/i.test(name);

const keywords = [
  [/neopixel|fastled/i, 'WS2812 WS2812B 灯带 彩灯 RGB 灯珠 全彩灯'],
  [/servo/i, '舵机 SG90 MG996R'],
  [/ssd1306|u8g2|sh1106/i, 'OLED 显示屏 屏幕'],
  [/liquidcrystal/i, 'LCD 1602 液晶屏 显示屏'],
  [/dht|bme280|sht3|aht/i, '温湿度 温度 湿度 传感器'],
  [/dht sensor/i, 'DHT11 DHT22'],
  [/dallastemperature/i, 'DS18B20 温度传感器'],
  [/pubsubclient/i, 'MQTT 物联网'],
  [/^wire$/i, 'I2C 总线'],
  [/^wifi$/i, '无线 网络 联网'],
];

export function matchesLibrary(lib, query) {
  const q = query.trim().toLowerCase();
  return [lib.name, lib.header, lib.sentence, lib.category].some(value => value?.toLowerCase().includes(q)) ||
    keywords.some(([pattern, words]) => pattern.test(lib.name) && words.toLowerCase().includes(q));
}

export function compatible(lib, fqbn) {
  const architectures = lib.architectures?.map(a => a.trim().toLowerCase()).filter(Boolean);
  return !architectures?.length || architectures.includes('*') || architectures.includes(fqbn.split(':')[1]);
}

export function sketchEntry(files) {
  const names = Object.keys(files).filter(name => /\.ino$/i.test(name));
  const roots = names.filter(name => /\bvoid\s+(?:setup|loop)\s*\(\s*(?:void\s*)?\)\s*\{/.test(
    files[name].replace(/\/\*[\s\S]*?\*\/|\/\/[^\n]*/g, ' ')));
  return names.find(name => name.toLowerCase() === 'sketch.ino') || roots[0];
}

export function asSketch(files, entry) {
  const result = { 'sketch.ino': files[entry] };
  for (const [name, content] of Object.entries(files)) {
    if (name !== entry) result[name] = content;
  }
  return result;
}

export function includesIn(source) {
  const result = new Map();
  const lines = source.replace(/\/\*[\s\S]*?\*\//g, ' ');
  for (const match of lines.matchAll(/^[ \t]*#[ \t]*include[ \t]*(?:"([^"\r\n]+)"|<([^>\r\n]+)>)/gm)) {
    result.set(match[1] || match[2], match[1] ? 'local' : 'library');
  }
  return result;
}

export function missingHeader(log) {
  return /(?:fatal )?error:\s*([a-z0-9_.+/-]+\.(?:h|hpp)):\s*No such file or directory/i.exec(log)?.[1] || '';
}

export function checkSourceNames(files, names, limit) {
  if (Object.keys(files).length + names.length > limit) throw new Error('每个项目最多 ' + limit + ' 个文件');
  const seen = new Set(Object.keys(files).map(name => name.toLowerCase()));
  for (const name of names) {
    if (!SOURCE_NAME.test(name) || name.length > 64) throw new Error('请使用 64 字符以内的英文文件名，支持 .h、.hpp、.cpp、.c 和 .ino');
    if (seen.has(name.toLowerCase())) throw new Error(name + ' 重名，未覆盖任何文件');
    seen.add(name.toLowerCase());
  }
}

// Read the entire batch before modifying the project. Revalidate after
// asynchronous reads in case the active project or its contents changed.
export async function readSources(batch, state, standalone = false) {
  const project = state.files;
  const existing = standalone ? {} : project;
  const names = batch.map(file => file.name);
  const check = () => {
    if (state.files !== project) throw new Error('项目已切换，请重新导入');
    checkSourceNames(existing, names, state.maxSourceFiles);
    const encoder = new TextEncoder();
    const used = Object.values(existing).reduce((n, text) => n + encoder.encode(text).length, 0);
    const total = batch.reduce((n, file) => n + file.size, used);
    if (total > state.maxSourceBytes) throw new Error('项目总大小超过 ' + Math.floor(state.maxSourceBytes / 1024) + ' KB，未导入');
  };
  check();
  const entries = await Promise.all(batch.map(async file => {
    const bytes = await file.arrayBuffer();
    let source;
    try { source = new TextDecoder('utf-8', { fatal: true }).decode(bytes); }
    catch { throw new Error('请将 ' + file.name + ' 转成 UTF-8 文本后重试'); }
    if (source.includes('\0')) throw new Error(file.name + ' 不是文本源码');
    return [file.name, source];
  }));
  check();
  return Object.fromEntries(entries);
}
