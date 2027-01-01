import { SOURCE_NAME } from './projects.mjs?v=2';

const utf8Decoder = new TextDecoder('utf-8', { fatal: true });
let gbkDecoder = null;
try {
  gbkDecoder = new TextDecoder('gb18030', { fatal: true });
} catch {}

// Decode UTF-8 (stripping UTF-8 BOM) or fall back cleanly to GB18030/GBK for Chinese
// Windows Arduino tutorials/editors, while rejecting binary files containing NUL bytes.
export function decodeSourceBytes(rawBytes, filename = '文件') {
  const bytes = rawBytes instanceof Uint8Array ? rawBytes : new Uint8Array(rawBytes);
  for (let i = 0; i < bytes.length; i++) {
    if (bytes[i] === 0) throw new Error(filename + ' 不是文本源码');
  }
  try {
    const text = utf8Decoder.decode(bytes);
    return { text: text.startsWith('\uFEFF') ? text.slice(1) : text, encoding: 'utf-8' };
  } catch {}
  if (gbkDecoder) {
    try {
      const text = gbkDecoder.decode(bytes);
      return { text: text.startsWith('\uFEFF') ? text.slice(1) : text, encoding: 'gbk' };
    } catch {}
  }
  throw new Error('请将 ' + filename + ' 转成 UTF-8 文本后重试');
}

// The public catalog contains third-party libraries only. Keep a small set
// of common headers shared by the supported versions of each board family.
export function boardLibraries(fqbn) {
  const common = ['Wire', 'SPI', 'EEPROM'];
  const names = fqbn.startsWith('arduino:avr:') ? [...common, 'SoftwareSerial', 'HID']
    : fqbn.startsWith('esp8266:esp8266:') ? [
      'ESP8266WiFi', 'ESP8266WebServer', 'ESP8266HTTPClient', 'ESP8266mDNS',
      ...common, 'LittleFS', 'SoftwareSerial', 'Servo', 'Ticker',
    ]
    : fqbn.startsWith('arduino:renesas_uno:') ? [
      ...(fqbn.endsWith(':unor4wifi') ? ['WiFiS3', 'Arduino_LED_Matrix'] : []),
      ...common, 'RTC', 'Arduino_CAN', 'SoftwareSerial',
    ]
    : fqbn === 'arduino:mbed_rp2040:pico' ? ['Wire', 'SPI', 'Scheduler']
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
  [/neopixel|fastled/i, 'WS2812 WS2812B 灯带 彩灯 RGB 灯珠 全彩灯 幻彩'],
  [/servo/i, '舵机 SG90 MG996R 机械臂 云台'],
  [/ssd1306|u8g2|sh1106|sh110x/i, 'OLED 显示屏 屏幕 128x64 0.96寸 1.3寸 中文显示'],
  [/tft|st7735|st7789|ili9341|ili9488|lvgl|gxepd|epaper/i, '彩屏 TFT 液晶屏 触摸屏 电子纸 墨水屏 图形界面 UI'],
  [/liquidcrystal|lcd/i, 'LCD 1602 2004 液晶屏 显示屏 字符屏'],
  [/max72|parola|tm1637|sevseg/i, '点阵 LED点阵 跑马灯 数码管 滚动字幕'],
  [/dht|bme280|bmp280|sht3|sht4|aht|hdc1080/i, '温湿度 温度 湿度 气压 大气压 传感器'],
  [/dht sensor/i, 'DHT11 DHT22 温湿度'],
  [/dallastemperature|onewire/i, 'DS18B20 温度传感器 单总线 水温'],
  [/mlx90614/i, '红外测温 非接触测温 体温 额温枪 物体温度'],
  [/irremote/i, '红外 红外遥控 遥控器 NEC 红外接收 红外发射'],
  [/dfplayer|i2s|audio|fft|mp3|tmrpcm/i, 'MP3 音乐 音频 播放器 语音播报 功放 喇叭 麦克风 频谱 FFT'],
  [/ble|nimble|bluetooth/i, '蓝牙 低功耗蓝牙 BLE 透传 无线连接'],
  [/gamepad|hid|keyboard|mouse/i, '手柄 游戏手柄 蓝牙手柄 键盘 鼠标 HID'],
  [/pubsubclient|mqtt/i, 'MQTT 物联网 云平台 巴法云 阿里云 华为云 订阅发布'],
  [/arduinojson/i, 'JSON 解析 序列化 接口数据 协议'],
  [/^wire$/i, 'I2C IIC 总线 两线通信'],
  [/^spi$/i, 'SPI 总线 高速通信'],
  [/^wifi$|webserver|httpclient|async|esp_now|espnow/i, '无线 网络 联网 配网 网页 局域网 服务器 HTTP ESP-NOW'],
  [/softwareserial/i, '软串口 串口 扩展串口 UART 透传'],
  [/stepper|accelstepper|motor/i, '步进电机 电机 28BYJ48 A4988 驱动 小车'],
  [/pwm|pca9685/i, 'PWM 舵机扩展板 16路舵机 调光 调速'],
  [/rtc|ds3231|ds1302|ds1307|time|ntp/i, '时钟 实时时钟 RTC 时间 日历 闹钟 网络对时'],
  [/mpu6050|mpu9250|bno055|icm|imu|lsm|qmc5883|hmc5883/i, '陀螺仪 加速度 姿态 角度 六轴 九轴 平衡车 罗盘 指南针'],
  [/newping|hcsr04|sr04|vl53|tof|ultrasonic/i, '超声波 测距 激光测距 避障 距离传感器'],
  [/rf24|nrf24|lora|radiohead|rc-switch|cc1101/i, '无线 射频 2.4G LoRa 远距离 433M 315M 遥控'],
  [/mfrc522|rfid|pn532|nfc/i, 'RFID NFC 刷卡 读卡器 门禁 IC卡'],
  [/hx711/i, '称重 压力传感器 电子秤 重量'],
  [/ina219|ina226|acs712|pzem/i, '电流 电压 功率 电量 监测 电流表'],
  [/bh1750|tsl2561|veml|apds|tcs3472|ccs811|mq|sgp30|pms/i, '光照 光强 颜色 色彩 空气质量 CO2 气体 甲醛 PM2.5'],
  [/gps|tinygps/i, 'GPS 定位 北斗 经纬度 导航'],
  [/onebutton|bounce|encoder|rotary|keypad/i, '按键 消抖 双击 长按 旋转编码器 矩阵键盘'],
  [/eeprom|preferences|littlefs|spiffs|sd/i, '存储 掉电保存 SD卡 TF卡 文件系统 读写'],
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

export function checkSourceNames(files, names, limit, { allowOverwrite = false } = {}) {
  const existingLow = new Set(Object.keys(files).map(name => name.toLowerCase()));
  const batchSeen = new Set();
  let newCount = 0;
  for (const name of names) {
    if (!SOURCE_NAME.test(name) || name.length > 64) throw new Error('请使用 64 字符以内的英文文件名，支持 .h、.hpp、.cpp、.c 和 .ino');
    const low = name.toLowerCase();
    if (batchSeen.has(low)) throw new Error(name + ' 重名，未覆盖任何文件');
    batchSeen.add(low);
    if (existingLow.has(low)) {
      if (!allowOverwrite) throw new Error(name + ' 重名，未覆盖任何文件');
    } else {
      newCount++;
    }
  }
  if (Object.keys(files).length + newCount > limit) throw new Error('每个项目最多 ' + limit + ' 个文件');
}

// Validate & normalize a standalone multi-file project batch ({ name, bytes }[]).
// Allows the primary .ino entry file to use a Chinese/Unicode name (e.g. 老人智能助手.ino),
// mapping it to sketch.ino while keeping its basename as the project title.
export function prepareStandaloneProject(rawItems, { maxSourceFiles = 20, maxSourceBytes = 524288, fallbackName = '导入项目' } = {}) {
  if (!rawItems?.length) throw new Error('未选择任何源码文件');
  if (rawItems.length > maxSourceFiles) throw new Error('每个项目最多 ' + maxSourceFiles + ' 个文件');

  const decoded = [];
  let convertedGbk = 0;
  const rawSeen = new Set();
  for (const item of rawItems) {
    const name = String(item.name || '').trim();
    if (!name || name.includes('/') || name.includes('\\') || name.includes('..')) {
      throw new Error('含非法文件名：' + name);
    }
    const low = name.toLowerCase();
    if (rawSeen.has(low)) throw new Error(name + ' 重名，未覆盖任何文件');
    rawSeen.add(low);
    const { text, encoding } = decodeSourceBytes(item.bytes, name);
    if (encoding === 'gbk') convertedGbk++;
    decoded.push({ name, text });
  }

  const rawMap = Object.fromEntries(decoded.map(d => [d.name, d.text]));
  const inoNames = decoded.filter(d => /\.ino$/i.test(d.name)).map(d => d.name);
  const entry = sketchEntry(rawMap) || (inoNames.length === 1 ? inoNames[0] : undefined);
  if (!entry) throw new Error('未找到包含 setup() 或 loop() 的主 .ino 文件');

  const files = { 'sketch.ino': rawMap[entry] };
  const extraNames = [];
  for (const { name, text } of decoded) {
    if (name === entry) continue;
    extraNames.push(name);
    files[name] = text;
  }
  checkSourceNames({ 'sketch.ino': files['sketch.ino'] }, extraNames, maxSourceFiles);

  const enc = new TextEncoder();
  const totalBytes = Object.values(files).reduce((n, t) => n + enc.encode(t).length, 0);
  if (totalBytes > maxSourceBytes) {
    throw new Error('项目总大小超过 ' + Math.floor(maxSourceBytes / 1024) + ' KB，未导入');
  }

  const rawBase = entry.slice(0, -4).trim();
  const projectTitle = (rawBase && rawBase.toLowerCase() !== 'sketch' ? rawBase : (fallbackName || rawBase || '导入项目'))
    .replace(/[\u0000-\u001f\u007f]/g, '')
    .trim()
    .slice(0, 64) || '导入项目';

  return { name: projectTitle, files, convertedGbk, originalEntry: entry };
}

// Read the entire batch before modifying the project. Revalidate after
// asynchronous reads in case the active project or its contents changed.
export async function readSources(batch, state, standalone = false, { allowOverwrite = false } = {}) {
  const project = state.files;
  const existing = standalone ? {} : project;
  const names = batch.map(file => file.name);
  const check = (decodedMap = null) => {
    if (state.files !== project) throw new Error('项目已切换，请重新导入');
    checkSourceNames(existing, names, state.maxSourceFiles, { allowOverwrite });
    const encoder = new TextEncoder();
    const merged = decodedMap ? { ...existing, ...decodedMap } : null;
    const total = merged
      ? Object.values(merged).reduce((n, text) => n + encoder.encode(text).length, 0)
      : Object.values(existing).reduce((n, text) => n + encoder.encode(text).length, 0) +
        batch.reduce((n, file) => n + file.size, 0);
    if (total > state.maxSourceBytes) throw new Error('项目总大小超过 ' + Math.floor(state.maxSourceBytes / 1024) + ' KB，未导入');
  };
  check();
  const entries = await Promise.all(batch.map(async file => {
    const bytes = new Uint8Array(await file.arrayBuffer());
    const { text } = decodeSourceBytes(bytes, file.name);
    return [file.name, text];
  }));
  const map = Object.fromEntries(entries);
  check(map);
  return map;
}
