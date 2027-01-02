import { sensors } from './blocks-modules.mjs?v=1';

// Prefixes are resolved against the active board toolbox, not the global block registry.
const groups = {
  '显示灯光': [
    ['oled_', 'OLED 图形屏', 'SSD1306 / SH1106', 'monitor', 'I2C', 'Adafruit_SSD1306 Adafruit_SH110X Adafruit_GFX'],
    ['u8x8_line', 'U8g2 文本屏', 'SSD1306 / SH1106', 'type', 'I2C', 'U8x8lib'],
    ['fastled_strip', 'FastLED', 'WS2812B 灯带', 'palette', '输出', '动态灯效 彩虹 RGB'],
    ['neopixel_', 'NeoPixel', 'WS2812 灯带', 'lightbulb', '输出', 'Adafruit_NeoPixel RGB'],
    ['lcd1602_', 'LCD1602', '液晶显示屏', 'monitor', 'I2C', 'LiquidCrystal_I2C'],
    ['tm1637_', 'TM1637', '四位数码管', 'timer', 'CLK / DIO', 'TM1637TinyDisplay'],
    ['max7219_', 'MAX7219', '8 × 8 点阵', 'blocks', 'DIN / CLK / CS', 'LedControl'],
  ],
  '传感器': [
    ...sensors.map(s => [s.type.slice(3), s.model, s.label, s.icon, 'I2C', s.header || s.driver]),
    ['dht_read', 'DHT11 / DHT22', '温湿度', 'thermometer', '单总线'],
    ['ds18b20_', 'DS18B20', '温度探头', 'thermometer', 'OneWire', 'DallasTemperature'],
    ['bme280_', 'BME280', '温湿度 / 气压', 'gauge', 'I2C', 'Adafruit_BME280'],
    ['aht20_', 'AHT20', '温湿度', 'thermometer', 'I2C', 'Adafruit_AHTX0'],
    ['bh1750_', 'BH1750', '环境光强度', 'sun', 'I2C'],
    ['mlx90614_', 'MLX90614', '红外测温', 'thermometer', 'I2C', 'Adafruit_MLX90614'],
    ['mpu6050_', 'MPU6050', '六轴姿态', 'move-3d', 'I2C', 'MPU6050_tockn'],
    ['ultrasonic_', 'HC-SR04', '超声波测距', 'ruler', 'TRIG / ECHO'],
    ['vl53l0x_', 'VL53L0X', '激光测距', 'ruler', 'I2C', 'Adafruit_VL53L0X'],
    ['hx711_', 'HX711', '电子秤', 'gauge', 'DOUT / SCK'],
    ['tcs34725_', 'TCS34725', '颜色识别', 'palette', 'I2C', 'Adafruit_TCS34725'],
    ['kalman', '卡尔曼滤波', '传感器平滑降噪', 'audio-waveform', '算法', 'SimpleKalmanFilter'],
  ],
  '驱动控制': [
    ['servo_', '舵机', '角度 / 释放', 'cog', 'PWM', p => p.servoHeader],
    ['pca9685_', 'PCA9685', '16 路舵机板', 'cog', 'I2C', 'Adafruit_PWMServoDriver'],
    ['dc_motor car_move', 'L298N / DRV8833', '直流电机与小车', 'cog', 'PWM'],
    ['stepper_', '步进电机', '28BYJ-48', 'cog', '四线', 'Stepper'],
    ['relay_', '继电器', '开关控制', 'zap', '数字输出'],
    ['dfplayer_', 'DFPlayer Mini', 'MP3 音频', 'music', 'UART', 'DFRobotDFPlayerMini'],
    ['buzzer_ tone no_tone', '蜂鸣器', '音调与节拍', 'music', '数字输出'],
  ],
  '通信与存储': [
    ['serial_', '串口', '读写与解析', 'cable', 'Serial'],
    ['uart2_', '辅助串口', '蓝牙 / 定位', 'radio', 'RX / TX', p => p.isEsp32 ? 'HardwareSerial' : 'SoftwareSerial'],
    ['i2c_', 'I2C 总线', '寄存器读写', 'cable', 'I2C', 'Wire'],
    ['rtc_', 'DS3231', '实时时钟', 'timer', 'I2C', 'RTClib'],
    ['rfid_', 'MFRC522', 'RFID 门禁', 'radio', 'SPI'],
    ['ir_', '红外遥控', 'NEC 收发', 'radio', '数字引脚', 'IRremote'],
    ['json_', 'ArduinoJson', '数据编码与解析', 'braces', 'JSON'],
    ['storage_', '掉电存储', '读写整数', 'database', '板载', p => p.isEsp32 ? 'Preferences NVS' : 'EEPROM'],
    ['wifi_', 'Wi-Fi', '联网与热点', 'wifi', 'ESP32'],
    ['espnow_', 'ESP-NOW', '无线收发', 'radio', 'ESP32'],
    ['mqtt_', 'MQTT', '发布与订阅', 'waypoints', 'ESP32', 'PubSubClient'],
    ['http_ webserver_', 'HTTP', '请求与网页服务', 'wifi', 'ESP32', 'WebServer HTTPClient'],
    ['ntp_', 'NTP', '网络对时', 'timer', 'ESP32'],
  ],
};

const catalog = Object.entries(groups).flatMap(([group, rows]) => rows.map(
  ([id, name, label, icon, bus, aliases = '']) => ({
    id, name, label, icon, bus, group, aliases, prefixes: id.split(' ').map(key => 'ck_' + key),
  }),
));

export const moduleFor = type => catalog.find(m => m.prefixes.some(prefix => type.startsWith(prefix)));
export const normalized = s => String(s).normalize('NFKC').toLowerCase()
  .replace(/\.(hpp|h)\b/g, '').replace(/[\s_.\-/]+/g, '');
export const matches = (text, query) => {
  const haystack = normalized(text);
  return query.trim().split(/\s+/).every(token => haystack.includes(normalized(token)));
};
export function keywords(m, profile) {
  if (!m) return '';
  const aliases = typeof m.aliases === 'function' ? m.aliases(profile) : m.aliases;
  return [m.name, m.label, aliases, m.bus, m.id].join(' ');
}

export function boardModules(toolbox) {
  const modules = new Map();
  for (const category of toolbox.contents) {
    for (const item of category.contents || []) {
      if (item.kind !== 'block') continue;
      const m = moduleFor(item.type);
      if (!m) continue;
      if (!modules.has(m)) modules.set(m, []);
      modules.get(m).push(item);
    }
  }
  return catalog.filter(m => modules.has(m)).map(m => ({ ...m, blocks: modules.get(m) }));
}
