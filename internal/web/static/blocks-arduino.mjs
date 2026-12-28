// CK Arduino Studio — Board-aware Blockly blocks, Arduino C++ generator, and dynamic toolbox.
// Pure ES module compatible with both Browser and Node.js unit tests (Blockly v12+).

import { getBoardProfile, getPinOptionsForBoard } from './blocks-boards.mjs?v=1';

export const ORDER = {
  ATOMIC: 0,
  MEMBER: 1,
  UNARY: 2,
  MULTIPLICATIVE: 3,
  ADDITIVE: 4,
  SHIFT: 5,
  RELATIONAL: 6,
  EQUALITY: 7,
  BITWISE_AND: 8,
  BITWISE_XOR: 9,
  BITWISE_OR: 10,
  LOGICAL_AND: 11,
  LOGICAL_OR: 12,
  CONDITIONAL: 13,
  ASSIGNMENT: 14,
  NONE: 99,
};

const RESERVED_CPP = new Set([
  'alignas', 'alignof', 'and', 'and_eq', 'asm', 'auto', 'bitand', 'bitor', 'bool', 'break',
  'case', 'catch', 'char', 'class', 'compl', 'const', 'constexpr', 'continue', 'default',
  'delete', 'do', 'double', 'else', 'enum', 'explicit', 'export', 'extern', 'false', 'float',
  'for', 'friend', 'goto', 'if', 'inline', 'int', 'long', 'mutable', 'namespace', 'new',
  'noexcept', 'not', 'nullptr', 'operator', 'or', 'private', 'protected', 'public', 'register',
  'return', 'short', 'signed', 'sizeof', 'static', 'struct', 'switch', 'template', 'this',
  'throw', 'true', 'try', 'typedef', 'typename', 'union', 'unsigned', 'using', 'virtual',
  'void', 'volatile', 'while',
  // Arduino core symbols to avoid shadowing
  'setup', 'loop', 'Serial', 'Wire', 'SPI', 'WiFi', 'HIGH', 'LOW', 'INPUT', 'OUTPUT',
  'INPUT_PULLUP', 'LED_BUILTIN', 'delay', 'millis', 'micros', 'pinMode', 'digitalWrite',
  'digitalRead', 'analogRead', 'analogWrite', 'map', 'constrain', 'random', 'tone', 'noTone',
  'String', 'byte', 'word', 'boolean', 'min', 'max', 'abs', 'sq', 'sqrt', 'sin', 'cos', 'tan',
]);

const COLOUR_PRESETS = [
  ['● 红色', '255, 0, 0'],
  ['● 橙色', '255, 96, 0'],
  ['● 黄色', '255, 210, 0'],
  ['● 绿色', '0, 220, 60'],
  ['● 青色', '0, 220, 255'],
  ['● 蓝色', '0, 90, 255'],
  ['● 紫色', '170, 0, 255'],
  ['● 粉色', '255, 40, 150'],
  ['○ 白色', '255, 255, 255'],
  ['× 熄灭', '0, 0, 0'],
];

const COLOUR_MAP = {
  structure: '#0d9488',
  logic: '#2563eb',
  math: '#7c3aed',
  variables: '#d97706',
  io: '#059669',
  serial: '#0284c7',
  peripherals: '#ea580c',
  esp32: '#db2777',
};

export function escapeCppString(raw) {
  return '"' + String(raw ?? '')
    .replace(/\\/g, '\\\\')
    .replace(/"/g, '\\"')
    .replace(/\r/g, '\\r')
    .replace(/\n/g, '\\n')
    .replace(/\t/g, '\\t') + '"';
}

export function sanitizeCppIdentifier(rawName, prefix = 'v', usedMap = null) {
  const raw = String(rawName || '').trim();
  if (usedMap && usedMap.has(raw)) return usedMap.get(raw);
  let base = raw.replace(/[^a-zA-Z0-9_]/g, '_').replace(/_+/g, '_').replace(/^_+|_+$/g, '');
  const isFallback = !base;
  if (isFallback) {
    base = prefix;
  } else if (/^[0-9]/.test(base)) {
    base = `${prefix}_${base}`;
  }
  if (RESERVED_CPP.has(base)) {
    base = `ck_${base}`;
  }
  let candidate = isFallback ? `${base}_1` : base;
  if (usedMap) {
    const taken = new Set(usedMap.values());
    let n = isFallback ? 2 : 1;
    while (taken.has(candidate) || RESERVED_CPP.has(candidate)) {
      candidate = `${base}_${n++}`;
    }
    usedMap.set(raw, candidate);
  }
  return candidate;
}

function resolvePinExpr(rawPin, profile) {
  const pin = String(rawPin || '').trim();
  if (!pin) return profile.ledPin || '2';
  if (pin === 'LED_BUILTIN' && profile.isEsp32) {
    return profile.ledPin || '2';
  }
  return pin;
}

function pinIdSuffix(pinExpr) {
  return String(pinExpr).replace(/[^a-zA-Z0-9]/g, '_');
}

function indentLines(code, spaces = 2) {
  const pad = ' '.repeat(spaces);
  return String(code || '')
    .split('\n')
    .map((line) => (line.trim() ? pad + line : ''))
    .join('\n')
    .replace(/\n{3,}/g, '\n\n')
    .trimEnd();
}

function pinDropdown(Blockly, getFqbn, kind = 'digital', fallback = '') {
  return new Blockly.FieldDropdown(function () {
    const cur = this && typeof this.getValue === 'function' ? this.getValue() : fallback;
    return getPinOptionsForBoard(getFqbn(), kind, cur);
  });
}

// Track registration per Blockly instance so repeated imports are idempotent.
const registeredBlockly = new WeakSet();

export function registerArduinoBlocks(Blockly, getFqbn) {
  if (registeredBlockly.has(Blockly)) return;
  registeredBlockly.add(Blockly);

  const def = (type, initFn) => {
    Blockly.Blocks[type] = { init: initFn };
  };

  // ==================== 1. 程序结构 ====================
  def('ck_setup', function () {
    this.appendDummyInput().appendField('⚡ 当开发板启动时 (setup)');
    this.appendStatementInput('DO');
    this.setColour(COLOUR_MAP.structure);
    this.setTooltip('开发板上电或复位后只执行一次的初始化代码（对应 Arduino void setup()）');
  });

  def('ck_loop', function () {
    this.appendDummyInput().appendField('🔁 一直重复执行 (loop)');
    this.appendStatementInput('DO');
    this.setColour(COLOUR_MAP.structure);
    this.setTooltip('初始化完成后不断循环运行的主程序（对应 Arduino void loop()）');
  });

  def('ck_delay', function () {
    this.appendValueInput('TIME').setCheck('Number').appendField('等待');
    this.appendDummyInput().appendField(
      new Blockly.FieldDropdown([['毫秒 (ms)', 'ms'], ['微秒 (us)', 'us']]),
      'UNIT',
    );
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.structure);
    this.setTooltip('暂停程序指定时间（1000 毫秒 = 1 秒）');
  });

  def('ck_millis', function () {
    this.appendDummyInput()
      .appendField('开机已运行时间')
      .appendField(new Blockly.FieldDropdown([['毫秒 millis()', 'millis'], ['微秒 micros()', 'micros']]), 'UNIT');
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.structure);
    this.setTooltip('获取开发板启动至今的运行时间');
  });

  def('ck_every_ms', function () {
    this.appendValueInput('MS').setCheck('Number').appendField('每隔');
    this.appendDummyInput().appendField('毫秒执行一次（不阻塞）');
    this.appendStatementInput('DO');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.structure);
    this.setTooltip('使用 millis() 定时触发，不会像 delay() 那样卡死其他任务和网页响应');
  });

  def('ck_comment', function () {
    this.appendDummyInput()
      .appendField('// 注释')
      .appendField(new Blockly.FieldTextInput('在这里写说明'), 'TEXT');
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.structure);
    this.setTooltip('给代码添加中文说明注释，不影响程序运行');
  });

  def('ck_raw_stmt', function () {
    this.appendDummyInput()
      .appendField('自定义 C++ 语句')
      .appendField(new Blockly.FieldTextInput('// code;'), 'CODE');
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.structure);
    this.setTooltip('高级逃生舱：在当前位置直接插入一行原生 Arduino C++ 语句');
  });

  def('ck_raw_top', function () {
    this.appendDummyInput()
      .appendField('自定义头文件 / 全局声明')
      .appendField(new Blockly.FieldTextInput('#define MY_CONST 1'), 'CODE');
    this.setColour(COLOUR_MAP.structure);
    this.setTooltip('在程序顶部插入自定义 #include、宏定义或全局变量声明');
  });

  // ==================== 2. 数学与文本扩展 ====================
  def('ck_math_map', function () {
    this.appendValueInput('VAL').setCheck('Number').appendField('映射');
    this.appendValueInput('FROM_LOW').setCheck('Number').appendField('从 [');
    this.appendValueInput('FROM_HIGH').setCheck('Number').appendField(',');
    this.appendValueInput('TO_LOW').setCheck('Number').appendField('] 到 [');
    this.appendValueInput('TO_HIGH').setCheck('Number').appendField(',');
    this.appendDummyInput().appendField(']');
    this.setInputsInline(true);
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
    this.setTooltip('将数值按比例映射到一个新范围（Arduino map()）');
  });

  def('ck_math_constrain', function () {
    this.appendValueInput('VAL').setCheck('Number').appendField('限制');
    this.appendValueInput('LOW').setCheck('Number').appendField('在 [');
    this.appendValueInput('HIGH').setCheck('Number').appendField(',');
    this.appendDummyInput().appendField('] 之间');
    this.setInputsInline(true);
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
    this.setTooltip('将数值限制在最小值和最大值之间（Arduino constrain()）');
  });

  def('ck_math_random', function () {
    this.appendValueInput('MIN').setCheck('Number').appendField('随机整数 从');
    this.appendValueInput('MAX').setCheck('Number').appendField('到');
    this.setInputsInline(true);
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
    this.setTooltip('生成包含最小值和最大值的随机整数');
  });

  def('ck_text_join', function () {
    this.appendValueInput('A').appendField('拼接文本');
    this.appendValueInput('B').appendField('+');
    this.setInputsInline(true);
    this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.math);
    this.setTooltip('把两段文字或数字拼成 Arduino String');
  });

  def('ck_to_string', function () {
    this.appendValueInput('VAL').appendField('转为文本');
    this.setInputsInline(true);
    this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.math);
    this.setTooltip('把数字或布尔值转换成文本 String(...)');
  });

  def('ck_to_number', function () {
    this.appendValueInput('VAL').appendField('文本转');
    this.appendDummyInput().appendField(
      new Blockly.FieldDropdown([['整数 toInt()', 'int'], ['小数 toFloat()', 'float']]),
      'KIND',
    );
    this.setInputsInline(true);
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
    this.setTooltip('将文本解析为整数或小数');
  });

  // ==================== 3. 显式全局变量 ====================
  def('ck_var_decl', function () {
    this.appendDummyInput()
      .appendField('定义全局变量')
      .appendField(
        new Blockly.FieldDropdown([
          ['整数 int', 'int'],
          ['长整数 long', 'long'],
          ['小数 float', 'float'],
          ['文本 String', 'String'],
          ['布尔 bool', 'bool'],
        ]),
        'TYPE',
      )
      .appendField(new Blockly.FieldVariable('counter'), 'VAR')
      .appendField('=');
    this.appendValueInput('VALUE');
    this.setInputsInline(true);
    this.setColour(COLOUR_MAP.variables);
    this.setTooltip('显式指定全局变量的 C++ 数据类型和初始值（不放此块也会自动推断类型）');
  });

  // ==================== 4. 引脚 I/O ====================
  def('ck_pin_mode', function () {
    this.appendDummyInput()
      .appendField('设置引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN')
      .appendField('模式为')
      .appendField(
        new Blockly.FieldDropdown([
          ['输出 OUTPUT', 'OUTPUT'],
          ['输入 INPUT', 'INPUT'],
          ['上拉输入 INPUT_PULLUP', 'INPUT_PULLUP'],
        ]),
        'MODE',
      );
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('设置指定 GPIO 引脚为输入或输出模式');
  });

  def('ck_digital_write', function () {
    this.appendDummyInput()
      .appendField('数字输出 引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN')
      .appendField('设为')
      .appendField(new Blockly.FieldDropdown([['高电平 HIGH (亮)', 'HIGH'], ['低电平 LOW (灭)', 'LOW']]), 'STATE');
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('输出高/低电平（自动在 setup() 中配置 pinMode 为 OUTPUT）');
  });

  def('ck_digital_read', function () {
    this.appendDummyInput()
      .appendField('读取数字引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN')
      .appendField(
        new Blockly.FieldDropdown([
          ['普通输入', 'INPUT'],
          ['上拉输入(按键)', 'INPUT_PULLUP'],
        ]),
        'MODE',
      );
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('读取引脚高低电平（高电平=1，低电平=0）');
  });

  def('ck_high_low', function () {
    this.appendDummyInput().appendField(
      new Blockly.FieldDropdown([['高电平 HIGH', 'HIGH'], ['低电平 LOW', 'LOW']]),
      'STATE',
    );
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('数字电平常量 HIGH (1) / LOW (0)');
  });

  def('ck_analog_read', function () {
    this.appendDummyInput()
      .appendField('读取模拟引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'analog'), 'PIN');
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('读取 ADC 模拟值（AVR 为 0~1023，ESP32 默认 0~4095）');
  });

  def('ck_analog_write', function () {
    this.appendDummyInput()
      .appendField('PWM 输出 引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'pwm'), 'PIN')
      .appendField('数值(0~255)');
    this.appendValueInput('VAL').setCheck('Number');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('输出 PWM 模拟信号（可用于呼吸灯、调速）');
  });

  def('ck_tone', function () {
    this.appendDummyInput()
      .appendField('蜂鸣器 引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN')
      .appendField('频率(Hz)');
    this.appendValueInput('FREQ').setCheck('Number');
    this.appendValueInput('DUR').setCheck('Number').appendField('持续(ms)');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('驱动无源蜂鸣器发出指定频率声音（持续填 0 表示一直响）');
  });

  def('ck_no_tone', function () {
    this.appendDummyInput()
      .appendField('停止蜂鸣器 引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN');
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('停止指定引脚的蜂鸣器发声');
  });

  def('ck_pulse_in', function () {
    this.appendDummyInput()
      .appendField('读取脉冲时长 引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN')
      .appendField(new Blockly.FieldDropdown([['高电平', 'HIGH'], ['低电平', 'LOW']]), 'STATE')
      .appendField('超时(us)');
    this.appendValueInput('TIMEOUT').setCheck('Number');
    this.setInputsInline(true);
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('测量引脚高/低电平脉冲宽度（单位微秒）');
  });

  // ==================== 5. 串口通信 ====================
  def('ck_serial_begin', function () {
    this.appendDummyInput()
      .appendField('初始化串口 波特率')
      .appendField(
        new Blockly.FieldDropdown([
          ['115200 (推荐)', '115200'],
          ['9600', '9600'],
          ['57600', '57600'],
          ['460800', '460800'],
        ]),
        'BAUD',
      );
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.serial);
    this.setTooltip('开启串口通信，方便在底部「串口监视器」查看输出');
  });

  def('ck_serial_print', function () {
    this.appendValueInput('TEXT').appendField('串口打印');
    this.appendDummyInput().appendField(
      new Blockly.FieldDropdown([['并换行', 'println'], ['不换行', 'print']]),
      'MODE',
    );
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.serial);
    this.setTooltip('向串口监视器打印文字或数值（未手动初始化时自动补 Serial.begin(115200)）');
  });

  def('ck_serial_available', function () {
    this.appendDummyInput().appendField('串口收到新数据');
    this.setOutput(true, 'Boolean');
    this.setColour(COLOUR_MAP.serial);
    this.setTooltip('判断电脑/手机是否通过串口发来了数据');
  });

  def('ck_serial_read_string', function () {
    this.appendDummyInput().appendField('读取串口一行文本');
    this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.serial);
    this.setTooltip('读取串口输入的一整行字符串（自动去除首尾换行空格）');
  });

  // ==================== 6. 常用外设 ====================
  def('ck_servo_write', function () {
    this.appendDummyInput()
      .appendField('舵机 引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'pwm'), 'PIN')
      .appendField('转到角度');
    this.appendValueInput('ANGLE').setCheck('Number');
    this.appendDummyInput().appendField('° (0~180)');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('控制舵机旋转到指定角度（AVR 自动用 Servo.h，ESP32 自动用 ESP32Servo.h）');
  });

  def('ck_neopixel_init', function () {
    this.appendDummyInput()
      .appendField('初始化 WS2812 彩灯 引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN');
    this.appendValueInput('COUNT').setCheck('Number').appendField('灯珠数');
    this.appendValueInput('BRIGHT').setCheck('Number').appendField('亮度(0~255)');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('初始化 WS2812 / NeoPixel 彩灯带或 ESP32-S3 板载 RGB 灯 (GPIO 48)');
  });

  def('ck_neopixel_set_preset', function () {
    this.appendValueInput('IDX').setCheck('Number').appendField('WS2812 第');
    this.appendDummyInput()
      .appendField('颗灯设为')
      .appendField(new Blockly.FieldDropdown(COLOUR_PRESETS), 'COLOR')
      .appendField('并刷新');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('设置单颗 WS2812 彩灯为预设颜色并立即点亮（编号从 0 开始）');
  });

  def('ck_neopixel_set_rgb', function () {
    this.appendValueInput('IDX').setCheck('Number').appendField('WS2812 第');
    this.appendValueInput('R').setCheck('Number').appendField('颗灯 R');
    this.appendValueInput('G').setCheck('Number').appendField('G');
    this.appendValueInput('B').setCheck('Number').appendField('B');
    this.appendDummyInput().appendField('并刷新');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('通过 R/G/B (0~255) 数值精确控制彩灯颜色');
  });

  def('ck_neopixel_fill', function () {
    this.appendDummyInput()
      .appendField('WS2812 全部灯珠设为')
      .appendField(new Blockly.FieldDropdown(COLOUR_PRESETS), 'COLOR');
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('把整条灯带全部点亮为指定颜色（选熄灭即全关）');
  });

  def('ck_dht_read', function () {
    this.appendDummyInput()
      .appendField('读取')
      .appendField(new Blockly.FieldDropdown([['DHT11', 'DHT11'], ['DHT22', 'DHT22']]), 'MODEL')
      .appendField('引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN')
      .appendField('的')
      .appendField(new Blockly.FieldDropdown([['温度 (°C)', 'temp'], ['湿度 (%)', 'hum']]), 'METRIC');
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('读取 DHT11/DHT22 温湿度传感器数值（自动初始化 DHT 库）');
  });

  def('ck_ultrasonic_cm', function () {
    this.appendDummyInput()
      .appendField('HC-SR04 超声波测距(cm) Trig')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'TRIG')
      .appendField('Echo')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'ECHO');
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('测量前方障碍物距离（厘米，全板卡通用，零额外库依赖）');
  });

  def('ck_ds18b20_read', function () {
    this.appendDummyInput()
      .appendField('读取 DS18B20 温度(°C) 引脚')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'PIN');
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('读取单总线防水温度传感器 DS18B20 温度');
  });

  def('ck_oled_init', function () {
    this.appendDummyInput()
      .appendField('初始化 OLED 128×64 屏幕 (I2C 地址')
      .appendField(new Blockly.FieldDropdown([['0x3C (常用)', '0x3C'], ['0x3D', '0x3D']]), 'ADDR')
      .appendField(')');
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('初始化 SSD1306 I2C OLED 屏幕（接线请连接开发板默认 SDA/SCL）');
  });

  def('ck_oled_clear', function () {
    this.appendDummyInput().appendField('OLED 清屏缓存');
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('清空 OLED 显示缓存，通常在绘制新一帧前调用');
  });

  def('ck_oled_text', function () {
    this.appendValueInput('X').setCheck('Number').appendField('OLED 在 X');
    this.appendValueInput('Y').setCheck('Number').appendField('Y');
    this.appendDummyInput()
      .appendField('字号')
      .appendField(new Blockly.FieldDropdown([['1 (小)', '1'], ['2 (中)', '2'], ['3 (大)', '3']]), 'SIZE')
      .appendField('显示');
    this.appendValueInput('TEXT');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('在 OLED 指定坐标绘制英文/数字文本（需配合「OLED 刷新显示」生效）');
  });

  def('ck_oled_show', function () {
    this.appendDummyInput().appendField('OLED 刷新显示画面');
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('把缓存中的内容一次性刷新到 OLED 屏幕上');
  });

  def('ck_dfplayer_init', function () {
    this.appendDummyInput()
      .appendField('初始化 DFPlayer MP3 串口 RX')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'RX')
      .appendField('TX')
      .appendField(pinDropdown(Blockly, getFqbn, 'digital'), 'TX');
    this.appendValueInput('VOL').setCheck('Number').appendField('音量(0~30)');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('初始化 DFPlayer Mini MP3 音频模块（ESP32 用硬串口，AVR 用软串口）');
  });

  def('ck_dfplayer_cmd', function () {
    this.appendDummyInput()
      .appendField('DFPlayer MP3')
      .appendField(
        new Blockly.FieldDropdown([
          ['播放第 N 首', 'play'],
          ['设置音量 (0~30)', 'volume'],
          ['暂停播放', 'pause'],
          ['继续播放', 'start'],
          ['下一首', 'next'],
        ]),
        'CMD',
      );
    this.appendValueInput('ARG').setCheck('Number').appendField('参数');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.peripherals);
    this.setTooltip('控制 DFPlayer 播放指定曲目、调音量或切歌（暂停/继续/下一首会忽略参数）');
  });

  // ==================== 7. ESP32 联网与特色 ====================
  def('ck_wifi_connect', function () {
    this.appendValueInput('SSID').appendField('连接 WiFi 名称');
    this.appendValueInput('PASS').appendField('密码');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.esp32);
    this.setTooltip('连接路由器 WiFi（仅 ESP32 系列支持，最多等待 10 秒并在串口打印 IP）');
  });

  def('ck_wifi_ap', function () {
    this.appendValueInput('SSID').appendField('开启 WiFi 热点 名称');
    this.appendValueInput('PASS').appendField('密码(≥8位)');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.esp32);
    this.setTooltip('让 ESP32 自己发射 WiFi 热点，手机直连后访问 192.168.4.1');
  });

  def('ck_wifi_connected', function () {
    this.appendDummyInput().appendField('WiFi 已连接');
    this.setOutput(true, 'Boolean');
    this.setColour(COLOUR_MAP.esp32);
    this.setTooltip('判断 ESP32 是否已成功连上 WiFi 路由器');
  });

  def('ck_wifi_ip', function () {
    this.appendDummyInput().appendField('本机 WiFi IP 地址');
    this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.esp32);
    this.setTooltip('获取 ESP32 当前局域网 IP 或热点 IP 字符串');
  });

  def('ck_webserver_route', function () {
    this.appendDummyInput()
      .appendField('🌐 当网页访问路径')
      .appendField(new Blockly.FieldTextInput('/'), 'ROUTE');
    this.appendStatementInput('DO').appendField('执行');
    this.appendValueInput('RESP').appendField('并返回网页内容');
    this.setColour(COLOUR_MAP.esp32);
    this.setTooltip('在 ESP32 上开启 80 端口网页服务，手机浏览器访问该路径即可控制硬件');
  });

  def('ck_esp_free_heap', function () {
    this.appendDummyInput().appendField('ESP32 剩余内存 (KB)');
    this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.esp32);
    this.setTooltip('读取 ESP32 当前可用堆内存大小（KB）');
  });

  def('ck_esp_deep_sleep', function () {
    this.appendValueInput('SEC').setCheck('Number').appendField('ESP32 深度休眠');
    this.appendDummyInput().appendField('秒后自动重启');
    this.setInputsInline(true);
    this.setPreviousStatement(true);
    this.setNextStatement(true);
    this.setColour(COLOUR_MAP.esp32);
    this.setTooltip('进入低功耗 Deep Sleep，定时唤醒重新运行 setup()');
  });
}

// ==================== Variable Type Inference ====================
const STRING_PRODUCERS = new Set(['text', 'ck_text_join', 'ck_to_string', 'ck_serial_read_string', 'ck_wifi_ip']);
const FLOAT_PRODUCERS = new Set(['ck_dht_read', 'ck_ultrasonic_cm', 'ck_ds18b20_read', 'math_single', 'math_trig', 'math_constant', 'math_random_float']);
const BOOL_PRODUCERS = new Set(['logic_compare', 'logic_operation', 'logic_negate', 'logic_boolean', 'ck_serial_available', 'ck_wifi_connected']);

function inferExprType(block) {
  if (!block) return null;
  if (STRING_PRODUCERS.has(block.type)) return 'String';
  if (BOOL_PRODUCERS.has(block.type)) return 'bool';
  if (FLOAT_PRODUCERS.has(block.type)) return 'float';
  if (block.type === 'ck_to_number') {
    return block.getFieldValue('KIND') === 'float' ? 'float' : 'long';
  }
  if (block.type === 'math_number') {
    const raw = String(block.getFieldValue('NUM') ?? '0');
    return raw.includes('.') ? 'float' : 'long';
  }
  if (block.type === 'math_arithmetic') {
    const op = block.getFieldValue('OP');
    if (op === 'DIVIDE' || op === 'POWER') return 'float';
    const a = inferExprType(block.getInputTargetBlock('A'));
    const b = inferExprType(block.getInputTargetBlock('B'));
    return a === 'float' || b === 'float' ? 'float' : 'long';
  }
  return null;
}

// ==================== Arduino C++ Generator ====================
export function createArduinoGenerator(Blockly, getFqbn) {
  registerArduinoBlocks(Blockly, getFqbn);

  const gen = new Blockly.Generator('Arduino');
  gen.INDENT = '  ';
  gen.ORDER_ATOMIC = ORDER.ATOMIC;
  gen.ORDER_NONE = ORDER.NONE;

  gen.init = function (workspace) {
    this._profile = getBoardProfile(getFqbn());
    this._includes = new Map();
    this._globals = new Map();
    this._setups = new Map();
    this._setupsPost = new Map();
    this._loopAuto = new Map();
    this._functions = new Map();
    this._setupUser = [];
    this._loopUser = [];
    this._rawTop = [];
    this._varNames = new Map();
    this._varTypes = new Map();
    this._varDeclaredExplicit = new Set();
    this._fnNames = new Map();
    this._timerSeq = 0;
    this._routeSeq = 0;
    this._hasExplicitSerialBegin = false;
    this._usedSerial = false;
    this._hasNeoPixelInit = false;
    this._hasOledInit = false;
    this._hasDfPlayerInit = false;
    this._hasWebServer = false;

    const allBlocks = workspace ? workspace.getAllBlocks(false) : [];

    // 1. Pre-register variable names & explicit types
    const varMap = workspace && workspace.getVariableMap ? workspace.getVariableMap() : null;
    const vars = varMap && varMap.getAllVariables ? varMap.getAllVariables() : [];
    for (const v of vars) {
      const name = typeof v.getName === 'function' ? v.getName() : v.name;
      sanitizeCppIdentifier(name, 'var', this._varNames);
    }

    const lookupVar = (b, fieldName = 'VAR') => {
      const id = b.getFieldValue(fieldName);
      const vm = b.workspace?.getVariableMap?.();
      const model = vm?.getVariableById?.(id) || b.workspace?.getVariableById?.(id);
      return model ? (typeof model.getName === 'function' ? model.getName() : model.name) : id;
    };

    // 2. Scan workspace for explicit var declarations, inferred types, and explicit initializations
    for (const b of allBlocks) {
      if (b.isEnabled && !b.isEnabled()) continue;
      if (b.type === 'ck_serial_begin') this._hasExplicitSerialBegin = true;
      if (b.type === 'ck_neopixel_init') this._hasNeoPixelInit = true;
      if (b.type === 'ck_oled_init') this._hasOledInit = true;
      if (b.type === 'ck_dfplayer_init') this._hasDfPlayerInit = true;

      if (b.type === 'ck_var_decl') {
        const rawName = lookupVar(b, 'VAR');
        const ident = sanitizeCppIdentifier(rawName, 'var', this._varNames);
        this._varTypes.set(ident, b.getFieldValue('TYPE') || 'long');
        this._varDeclaredExplicit.add(ident);
      } else if (b.type === 'variables_set') {
        const rawName = lookupVar(b, 'VAR');
        const ident = sanitizeCppIdentifier(rawName, 'var', this._varNames);
        if (!this._varDeclaredExplicit.has(ident)) {
          const inferred = inferExprType(b.getInputTargetBlock('VALUE'));
          const prev = this._varTypes.get(ident);
          if (inferred === 'String') this._varTypes.set(ident, 'String');
          else if (inferred === 'float' && prev !== 'String') this._varTypes.set(ident, 'float');
          else if (inferred === 'bool' && !prev) this._varTypes.set(ident, 'bool');
          else if (!prev) this._varTypes.set(ident, 'long');
        }
      }
    }
  };

  gen.getVarName = function (block, fieldName = 'VAR') {
    const id = block.getFieldValue(fieldName);
    const vm = block.workspace?.getVariableMap?.();
    const model = vm?.getVariableById?.(id) || block.workspace?.getVariableById?.(id);
    const raw = model ? (typeof model.getName === 'function' ? model.getName() : model.name) : id;
    const ident = sanitizeCppIdentifier(raw, 'var', this._varNames);
    if (!this._varTypes.has(ident)) this._varTypes.set(ident, 'long');
    return ident;
  };

  gen.addInclude = function (header) {
    const h = String(header || '').trim();
    if (!h) return;
    if (!this._includes.has(h)) {
      this._includes.set(h, h.startsWith('<') || h.startsWith('"') ? `#include ${h}` : `#include <${h}>`);
    }
  };

  gen.addGlobal = function (key, code) {
    if (!this._globals.has(key)) this._globals.set(key, code);
  };

  gen.addSetup = function (key, code) {
    if (!this._setups.has(key)) this._setups.set(key, code);
  };

  gen.addSetupPost = function (key, code) {
    if (!this._setupsPost.has(key)) this._setupsPost.set(key, code);
  };

  gen.addLoopAuto = function (key, code) {
    if (!this._loopAuto.has(key)) this._loopAuto.set(key, code);
  };

  gen.addFunction = function (key, code) {
    if (!this._functions.has(key)) this._functions.set(key, code);
  };

  gen.scrub_ = function (block, code, thisOnly) {
    const nextBlock = block.nextConnection && block.nextConnection.targetBlock();
    const nextCode = thisOnly ? '' : this.blockToCode(nextBlock);
    return code + nextCode;
  };

  gen.finish = function (_topCode) {
    // Auto-inject Serial.begin if serial blocks were used without explicit begin
    if (this._usedSerial && !this._hasExplicitSerialBegin) {
      this.addSetup('serial_auto', 'Serial.begin(115200);');
    }

    // Declare inferred variables that weren't explicitly declared via ck_var_decl
    const varDecls = [];
    for (const [rawName, ident] of this._varNames.entries()) {
      if (this._varDeclaredExplicit.has(ident)) continue;
      const t = this._varTypes.get(ident) || 'long';
      const defVal = t === 'String' ? '""' : t === 'bool' ? 'false' : t === 'float' ? '0.0f' : '0';
      const note = rawName !== ident ? ` // ${rawName}` : '';
      varDecls.push(`${t} ${ident} = ${defVal};${note}`);
    }

    const sections = [];
    sections.push(`// 由 CK Arduino Studio 图形化积木自动生成 · 目标板卡: ${this._profile.label}`);

    const includes = Array.from(this._includes.values());
    if (includes.length) sections.push(includes.join('\n'));

    if (this._rawTop.length) sections.push(this._rawTop.join('\n'));

    const globals = [...Array.from(this._globals.values()), ...varDecls];
    if (globals.length) sections.push(globals.join('\n'));

    const fns = Array.from(this._functions.values());
    if (fns.length) sections.push(fns.join('\n\n'));

    const setupLines = [];
    for (const line of this._setups.values()) setupLines.push(indentLines(line, 2));
    for (const body of this._setupUser) {
      if (body.trim()) setupLines.push(body.replace(/\n+$/, ''));
    }
    for (const line of this._setupsPost.values()) setupLines.push(indentLines(line, 2));
    if (this._hasWebServer) setupLines.push('  ckWebServer.begin();');
    sections.push(
      setupLines.length
        ? `void setup() {\n${setupLines.join('\n')}\n}`
        : `void setup() {\n}`,
    );

    const loopLines = [];
    for (const line of this._loopAuto.values()) loopLines.push(indentLines(line, 2));
    for (const body of this._loopUser) {
      if (body.trim()) loopLines.push(body.replace(/\n+$/, ''));
    }
    sections.push(
      loopLines.length
        ? `void loop() {\n${loopLines.join('\n')}\n}`
        : `void loop() {\n}`,
    );

    return sections.join('\n\n') + '\n';
  };

  // ==================== Block Generators ====================
  const fb = gen.forBlock;

  // --- Structure ---
  fb['ck_setup'] = (block, g) => {
    const body = g.statementToCode(block, 'DO');
    g._setupUser.push(body);
    return '';
  };

  fb['ck_loop'] = (block, g) => {
    const body = g.statementToCode(block, 'DO');
    g._loopUser.push(body);
    return '';
  };

  fb['ck_delay'] = (block, g) => {
    const t = g.valueToCode(block, 'TIME', ORDER.NONE) || '1000';
    const unit = block.getFieldValue('UNIT');
    return unit === 'us' ? `delayMicroseconds(${t});\n` : `delay(${t});\n`;
  };

  fb['ck_millis'] = (block) => {
    const unit = block.getFieldValue('UNIT');
    return [unit === 'micros' ? 'micros()' : 'millis()', ORDER.ATOMIC];
  };

  fb['ck_every_ms'] = (block, g) => {
    const ms = g.valueToCode(block, 'MS', ORDER.RELATIONAL) || '1000';
    const body = g.statementToCode(block, 'DO');
    const idx = ++g._timerSeq;
    const varName = `_ckTimer_${idx}`;
    g.addGlobal(`timer_${idx}`, `unsigned long ${varName} = 0;`);
    return `if (millis() - ${varName} >= (unsigned long)(${ms})) {\n  ${varName} = millis();\n${body}}\n`;
  };

  fb['ck_comment'] = (block) => {
    const text = String(block.getFieldValue('TEXT') || '').replace(/[\r\n]+/g, ' ');
    return `// ${text}\n`;
  };

  fb['ck_raw_stmt'] = (block) => {
    const code = String(block.getFieldValue('CODE') || '').trim();
    return code ? `${code}\n` : '';
  };

  fb['ck_raw_top'] = (block, g) => {
    const code = String(block.getFieldValue('CODE') || '').trim();
    if (code) g._rawTop.push(code);
    return '';
  };

  // --- Built-in Logic & Control ---
  fb['controls_if'] = (block, g) => {
    let n = 0;
    let code = '';
    do {
      const cond = g.valueToCode(block, 'IF' + n, ORDER.NONE) || 'false';
      const branch = g.statementToCode(block, 'DO' + n);
      code += (n === 0 ? 'if' : ' else if') + ` (${cond}) {\n${branch}}`;
      n++;
    } while (block.getInput('IF' + n));
    if (block.getInput('ELSE')) {
      const branch = g.statementToCode(block, 'ELSE');
      code += ` else {\n${branch}}`;
    }
    return code + '\n';
  };

  fb['logic_compare'] = (block, g) => {
    const ops = { EQ: '==', NEQ: '!=', LT: '<', LTE: '<=', GT: '>', GTE: '>=' };
    const op = ops[block.getFieldValue('OP')] || '==';
    const order = op === '==' || op === '!=' ? ORDER.EQUALITY : ORDER.RELATIONAL;
    const a = g.valueToCode(block, 'A', order) || '0';
    const b = g.valueToCode(block, 'B', order) || '0';
    return [`${a} ${op} ${b}`, order];
  };

  fb['logic_operation'] = (block, g) => {
    const op = block.getFieldValue('OP') === 'AND' ? '&&' : '||';
    const order = op === '&&' ? ORDER.LOGICAL_AND : ORDER.LOGICAL_OR;
    const a = g.valueToCode(block, 'A', order) || 'false';
    const b = g.valueToCode(block, 'B', order) || 'false';
    return [`${a} ${op} ${b}`, order];
  };

  fb['logic_negate'] = (block, g) => {
    const arg = g.valueToCode(block, 'BOOL', ORDER.UNARY) || 'true';
    return [`!${arg}`, ORDER.UNARY];
  };

  fb['logic_boolean'] = (block) => [block.getFieldValue('BOOL') === 'TRUE' ? 'true' : 'false', ORDER.ATOMIC];

  fb['controls_repeat_ext'] = (block, g) => {
    const times = g.valueToCode(block, 'TIMES', ORDER.RELATIONAL) || '10';
    const body = g.statementToCode(block, 'DO');
    const idx = `_i${++g._timerSeq}`;
    return `for (int ${idx} = 0; ${idx} < (${times}); ${idx}++) {\n${body}}\n`;
  };

  fb['controls_whileUntil'] = (block, g) => {
    const until = block.getFieldValue('MODE') === 'UNTIL';
    let cond = g.valueToCode(block, 'BOOL', until ? ORDER.UNARY : ORDER.NONE) || 'false';
    if (until) cond = `!(${cond})`;
    const body = g.statementToCode(block, 'DO');
    return `while (${cond}) {\n${body}}\n`;
  };

  fb['controls_for'] = (block, g) => {
    const v = g.getVarName(block, 'VAR');
    const from = g.valueToCode(block, 'FROM', ORDER.ASSIGNMENT) || '0';
    const to = g.valueToCode(block, 'TO', ORDER.RELATIONAL) || '10';
    const by = g.valueToCode(block, 'BY', ORDER.ASSIGNMENT) || '1';
    const body = g.statementToCode(block, 'DO');
    return `for (${v} = (${from}); ${v} <= (${to}); ${v} += (${by})) {\n${body}}\n`;
  };

  fb['controls_flow_statements'] = (block) => (block.getFieldValue('FLOW') === 'CONTINUE' ? 'continue;\n' : 'break;\n');

  // --- Built-in Math & Text ---
  fb['math_number'] = (block) => {
    const n = Number(block.getFieldValue('NUM'));
    return [Number.isFinite(n) ? String(n) : '0', n < 0 ? ORDER.UNARY : ORDER.ATOMIC];
  };

  fb['math_arithmetic'] = (block, g) => {
    const map = {
      ADD: ['+', ORDER.ADDITIVE],
      MINUS: ['-', ORDER.ADDITIVE],
      MULTIPLY: ['*', ORDER.MULTIPLICATIVE],
      DIVIDE: ['/', ORDER.MULTIPLICATIVE],
      POWER: [null, ORDER.ATOMIC],
    };
    const [op, order] = map[block.getFieldValue('OP')] || ['+', ORDER.ADDITIVE];
    const a = g.valueToCode(block, 'A', order) || '0';
    const b = g.valueToCode(block, 'B', order) || '0';
    if (!op) {
      g.addInclude('math.h');
      return [`pow(${a}, ${b})`, ORDER.ATOMIC];
    }
    return [`${a} ${op} ${b}`, order];
  };

  fb['math_single'] = (block, g) => {
    const op = block.getFieldValue('OP');
    const arg = g.valueToCode(block, 'NUM', ORDER.NONE) || '0';
    g.addInclude('math.h');
    switch (op) {
      case 'NEG': return [`-(${arg})`, ORDER.UNARY];
      case 'ROOT': return [`sqrt(${arg})`, ORDER.ATOMIC];
      case 'ABS': return [`fabs(${arg})`, ORDER.ATOMIC];
      case 'LN': return [`log(${arg})`, ORDER.ATOMIC];
      case 'LOG10': return [`log10(${arg})`, ORDER.ATOMIC];
      case 'EXP': return [`exp(${arg})`, ORDER.ATOMIC];
      case 'POW10': return [`pow(10, ${arg})`, ORDER.ATOMIC];
      default: return [`(${arg})`, ORDER.ATOMIC];
    }
  };

  fb['math_round'] = (block, g) => {
    const op = block.getFieldValue('OP');
    const arg = g.valueToCode(block, 'NUM', ORDER.NONE) || '0';
    g.addInclude('math.h');
    if (op === 'ROUNDUP') return [`ceil(${arg})`, ORDER.ATOMIC];
    if (op === 'ROUNDDOWN') return [`floor(${arg})`, ORDER.ATOMIC];
    return [`round(${arg})`, ORDER.ATOMIC];
  };

  fb['math_modulo'] = (block, g) => {
    const a = g.valueToCode(block, 'DIVIDEND', ORDER.MULTIPLICATIVE) || '0';
    const b = g.valueToCode(block, 'DIVISOR', ORDER.MULTIPLICATIVE) || '1';
    return [`((long)(${a}) % (long)(${b}))`, ORDER.ATOMIC];
  };

  fb['ck_math_map'] = (block, g) => {
    const v = g.valueToCode(block, 'VAL', ORDER.NONE) || '0';
    const fl = g.valueToCode(block, 'FROM_LOW', ORDER.NONE) || '0';
    const fh = g.valueToCode(block, 'FROM_HIGH', ORDER.NONE) || '1023';
    const tl = g.valueToCode(block, 'TO_LOW', ORDER.NONE) || '0';
    const th = g.valueToCode(block, 'TO_HIGH', ORDER.NONE) || '255';
    return [`map(${v}, ${fl}, ${fh}, ${tl}, ${th})`, ORDER.ATOMIC];
  };

  fb['ck_math_constrain'] = (block, g) => {
    const v = g.valueToCode(block, 'VAL', ORDER.NONE) || '0';
    const lo = g.valueToCode(block, 'LOW', ORDER.NONE) || '0';
    const hi = g.valueToCode(block, 'HIGH', ORDER.NONE) || '255';
    return [`constrain(${v}, ${lo}, ${hi})`, ORDER.ATOMIC];
  };

  fb['ck_math_random'] = (block, g) => {
    const lo = g.valueToCode(block, 'MIN', ORDER.NONE) || '0';
    const hi = g.valueToCode(block, 'MAX', ORDER.NONE) || '100';
    return [`random(${lo}, (${hi}) + 1)`, ORDER.ATOMIC];
  };

  fb['text'] = (block) => [escapeCppString(block.getFieldValue('TEXT')), ORDER.ATOMIC];

  fb['ck_text_join'] = (block, g) => {
    const a = g.valueToCode(block, 'A', ORDER.NONE) || '""';
    const b = g.valueToCode(block, 'B', ORDER.NONE) || '""';
    return [`(String(${a}) + String(${b}))`, ORDER.ATOMIC];
  };

  fb['ck_to_string'] = (block, g) => {
    const v = g.valueToCode(block, 'VAL', ORDER.NONE) || '0';
    return [`String(${v})`, ORDER.ATOMIC];
  };

  fb['ck_to_number'] = (block, g) => {
    const v = g.valueToCode(block, 'VAL', ORDER.NONE) || '"0"';
    const kind = block.getFieldValue('KIND');
    return [kind === 'float' ? `String(${v}).toFloat()` : `String(${v}).toInt()`, ORDER.ATOMIC];
  };

  // --- Variables & Procedures ---
  fb['ck_var_decl'] = (block, g) => {
    const ident = g.getVarName(block, 'VAR');
    const type = block.getFieldValue('TYPE') || 'long';
    const defVal = type === 'String' ? '""' : type === 'bool' ? 'false' : type === 'float' ? '0.0f' : '0';
    const val = g.valueToCode(block, 'VALUE', ORDER.ASSIGNMENT) || defVal;
    g.addGlobal(`var_explicit_${ident}`, `${type} ${ident} = ${val};`);
    return '';
  };

  fb['variables_get'] = (block, g) => [g.getVarName(block, 'VAR'), ORDER.ATOMIC];

  fb['variables_set'] = (block, g) => {
    const ident = g.getVarName(block, 'VAR');
    const val = g.valueToCode(block, 'VALUE', ORDER.ASSIGNMENT) || '0';
    return `${ident} = ${val};\n`;
  };

  fb['math_change'] = (block, g) => {
    const ident = g.getVarName(block, 'VAR');
    const delta = g.valueToCode(block, 'DELTA', ORDER.ASSIGNMENT) || '1';
    return `${ident} += (${delta});\n`;
  };

  fb['procedures_defnoreturn'] = (block, g) => {
    const rawName = block.getFieldValue('NAME') || 'myTask';
    const fnName = sanitizeCppIdentifier(rawName, 'fn', g._fnNames);
    const args = (block.getVars ? block.getVars() : []).map((v) => `float ${sanitizeCppIdentifier(v, 'arg')}`);
    const body = g.statementToCode(block, 'STACK');
    g.addFunction(`fn_${fnName}`, `void ${fnName}(${args.join(', ')}) {\n${body}}`);
    return '';
  };

  fb['procedures_defreturn'] = (block, g) => {
    const rawName = block.getFieldValue('NAME') || 'myCalc';
    const fnName = sanitizeCppIdentifier(rawName, 'fn', g._fnNames);
    const args = (block.getVars ? block.getVars() : []).map((v) => `float ${sanitizeCppIdentifier(v, 'arg')}`);
    const body = g.statementToCode(block, 'STACK');
    const ret = g.valueToCode(block, 'RETURN', ORDER.NONE) || '0';
    g.addFunction(`fn_${fnName}`, `float ${fnName}(${args.join(', ')}) {\n${body}  return ${ret};\n}`);
    return '';
  };

  fb['procedures_callnoreturn'] = (block, g) => {
    const rawName = block.getFieldValue('NAME') || 'myTask';
    const fnName = sanitizeCppIdentifier(rawName, 'fn', g._fnNames);
    const args = [];
    const argCount = (block.arguments_ && block.arguments_.length) || 0;
    for (let i = 0; i < argCount; i++) {
      args.push(g.valueToCode(block, 'ARG' + i, ORDER.NONE) || '0');
    }
    return `${fnName}(${args.join(', ')});\n`;
  };

  fb['procedures_callreturn'] = (block, g) => {
    const rawName = block.getFieldValue('NAME') || 'myCalc';
    const fnName = sanitizeCppIdentifier(rawName, 'fn', g._fnNames);
    const args = [];
    const argCount = (block.arguments_ && block.arguments_.length) || 0;
    for (let i = 0; i < argCount; i++) {
      args.push(g.valueToCode(block, 'ARG' + i, ORDER.NONE) || '0');
    }
    return [`${fnName}(${args.join(', ')})`, ORDER.ATOMIC];
  };

  fb['procedures_ifreturn'] = (block, g) => {
    const cond = g.valueToCode(block, 'CONDITION', ORDER.NONE) || 'false';
    if (block.hasReturnValue_) {
      const val = g.valueToCode(block, 'VALUE', ORDER.NONE) || '0';
      return `if (${cond}) {\n  return ${val};\n}\n`;
    }
    return `if (${cond}) {\n  return;\n}\n`;
  };

  // --- Pin I/O ---
  fb['ck_pin_mode'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const mode = block.getFieldValue('MODE') || 'OUTPUT';
    return `pinMode(${pin}, ${mode});\n`;
  };

  fb['ck_digital_write'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const state = block.getFieldValue('STATE') || 'HIGH';
    g.addSetup(`pinMode_out_${pin}`, `pinMode(${pin}, OUTPUT);`);
    return `digitalWrite(${pin}, ${state});\n`;
  };

  fb['ck_digital_read'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const mode = block.getFieldValue('MODE') || 'INPUT';
    g.addSetup(`pinMode_in_${pin}`, `pinMode(${pin}, ${mode});`);
    return [`digitalRead(${pin})`, ORDER.ATOMIC];
  };

  fb['ck_high_low'] = (block) => [block.getFieldValue('STATE') || 'HIGH', ORDER.ATOMIC];

  fb['ck_analog_read'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    return [`analogRead(${pin})`, ORDER.ATOMIC];
  };

  fb['ck_analog_write'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const val = g.valueToCode(block, 'VAL', ORDER.NONE) || '128';
    g.addSetup(`pinMode_out_${pin}`, `pinMode(${pin}, OUTPUT);`);
    return `analogWrite(${pin}, constrain((int)(${val}), 0, 255));\n`;
  };

  fb['ck_tone'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const freq = g.valueToCode(block, 'FREQ', ORDER.NONE) || '440';
    const dur = g.valueToCode(block, 'DUR', ORDER.NONE) || '200';
    return String(dur).trim() === '0' ? `tone(${pin}, ${freq});\n` : `tone(${pin}, ${freq}, ${dur});\n`;
  };

  fb['ck_no_tone'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    return `noTone(${pin});\n`;
  };

  fb['ck_pulse_in'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const state = block.getFieldValue('STATE') || 'HIGH';
    const timeout = g.valueToCode(block, 'TIMEOUT', ORDER.NONE) || '30000';
    g.addSetup(`pinMode_in_${pin}`, `pinMode(${pin}, INPUT);`);
    return [`pulseIn(${pin}, ${state}, ${timeout})`, ORDER.ATOMIC];
  };

  // --- Serial ---
  fb['ck_serial_begin'] = (block, g) => {
    g._usedSerial = true;
    const baud = block.getFieldValue('BAUD') || '115200';
    return `Serial.begin(${baud});\n`;
  };

  fb['ck_serial_print'] = (block, g) => {
    g._usedSerial = true;
    const txt = g.valueToCode(block, 'TEXT', ORDER.NONE) || '""';
    const mode = block.getFieldValue('MODE') === 'print' ? 'print' : 'println';
    return `Serial.${mode}(${txt});\n`;
  };

  fb['ck_serial_available'] = (_block, g) => {
    g._usedSerial = true;
    return ['(Serial.available() > 0)', ORDER.RELATIONAL];
  };

  fb['ck_serial_read_string'] = (_block, g) => {
    g._usedSerial = true;
    g.addFunction(
      'ckReadSerialLine',
      `String ckReadSerialLine() {\n  String s = Serial.readStringUntil('\\n');\n  s.trim();\n  return s;\n}`,
    );
    return ['ckReadSerialLine()', ORDER.ATOMIC];
  };

  // --- Peripherals ---
  fb['ck_servo_write'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const angle = g.valueToCode(block, 'ANGLE', ORDER.NONE) || '90';
    const obj = `ckServo_${pinIdSuffix(pin)}`;
    g.addInclude(g._profile.servoHeader);
    g.addGlobal(`servo_${obj}`, `Servo ${obj};`);
    g.addSetup(`servo_attach_${obj}`, `${obj}.attach(${pin});`);
    return `${obj}.write(constrain((int)(${angle}), 0, 180));\n`;
  };

  const ensureNeoPixel = (g, pin, count, bright) => {
    g.addInclude('Adafruit_NeoPixel.h');
    g.addGlobal('neopixel_obj', `Adafruit_NeoPixel ckPixels(${count}, ${pin}, NEO_GRB + NEO_KHZ800);`);
    if (bright != null) {
      g.addSetup('neopixel_begin', `ckPixels.begin();\nckPixels.setBrightness(${bright});\nckPixels.show();`);
    } else {
      g.addSetup('neopixel_begin', `ckPixels.begin();\nckPixels.setBrightness(50);\nckPixels.show();`);
    }
  };

  fb['ck_neopixel_init'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const count = g.valueToCode(block, 'COUNT', ORDER.NONE) || '1';
    const bright = g.valueToCode(block, 'BRIGHT', ORDER.NONE) || '50';
    g.addInclude('Adafruit_NeoPixel.h');
    g.addGlobal('neopixel_obj', `Adafruit_NeoPixel ckPixels(${count}, ${pin}, NEO_GRB + NEO_KHZ800);`);
    return `ckPixels.begin();\nckPixels.setBrightness(constrain((int)(${bright}), 0, 255));\nckPixels.show();\n`;
  };

  fb['ck_neopixel_set_preset'] = (block, g) => {
    if (!g._hasNeoPixelInit) ensureNeoPixel(g, g._profile.defaultRgbPin || '48', '1');
    const idx = g.valueToCode(block, 'IDX', ORDER.NONE) || '0';
    const rgb = block.getFieldValue('COLOR') || '255, 0, 0';
    return `ckPixels.setPixelColor(${idx}, ckPixels.Color(${rgb}));\nckPixels.show();\n`;
  };

  fb['ck_neopixel_set_rgb'] = (block, g) => {
    if (!g._hasNeoPixelInit) ensureNeoPixel(g, g._profile.defaultRgbPin || '48', '1');
    const idx = g.valueToCode(block, 'IDX', ORDER.NONE) || '0';
    const r = g.valueToCode(block, 'R', ORDER.NONE) || '255';
    const gr = g.valueToCode(block, 'G', ORDER.NONE) || '0';
    const b = g.valueToCode(block, 'B', ORDER.NONE) || '128';
    return `ckPixels.setPixelColor(${idx}, ckPixels.Color(constrain((int)(${r}), 0, 255), constrain((int)(${gr}), 0, 255), constrain((int)(${b}), 0, 255)));\nckPixels.show();\n`;
  };

  fb['ck_neopixel_fill'] = (block, g) => {
    if (!g._hasNeoPixelInit) ensureNeoPixel(g, g._profile.defaultRgbPin || '48', '1');
    const rgb = block.getFieldValue('COLOR') || '0, 0, 0';
    return `ckPixels.fill(ckPixels.Color(${rgb}));\nckPixels.show();\n`;
  };

  fb['ck_dht_read'] = (block, g) => {
    const model = block.getFieldValue('MODEL') || 'DHT11';
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const metric = block.getFieldValue('METRIC') || 'temp';
    const obj = `ckDht_${pinIdSuffix(pin)}`;
    g.addInclude('DHT.h');
    g.addGlobal(`dht_${obj}`, `DHT ${obj}(${pin}, ${model});`);
    g.addSetup(`dht_begin_${obj}`, `${obj}.begin();`);
    return [metric === 'hum' ? `${obj}.readHumidity()` : `${obj}.readTemperature()`, ORDER.ATOMIC];
  };

  fb['ck_ultrasonic_cm'] = (block, g) => {
    const trig = resolvePinExpr(block.getFieldValue('TRIG'), g._profile);
    const echo = resolvePinExpr(block.getFieldValue('ECHO'), g._profile);
    g.addFunction(
      'ckReadUltrasonicCm',
      `float ckReadUltrasonicCm(int trigPin, int echoPin) {\n  pinMode(trigPin, OUTPUT);\n  pinMode(echoPin, INPUT);\n  digitalWrite(trigPin, LOW);\n  delayMicroseconds(2);\n  digitalWrite(trigPin, HIGH);\n  delayMicroseconds(10);\n  digitalWrite(trigPin, LOW);\n  unsigned long us = pulseIn(echoPin, HIGH, 30000UL);\n  if (us == 0) return -1.0f;\n  return (us * 0.0343f) * 0.5f;\n}`,
    );
    return [`ckReadUltrasonicCm(${trig}, ${echo})`, ORDER.ATOMIC];
  };

  fb['ck_ds18b20_read'] = (block, g) => {
    const pin = resolvePinExpr(block.getFieldValue('PIN'), g._profile);
    const sfx = pinIdSuffix(pin);
    g.addInclude('OneWire.h');
    g.addInclude('DallasTemperature.h');
    g.addGlobal(`ow_${sfx}`, `OneWire ckOneWire_${sfx}(${pin});\nDallasTemperature ckDs18_${sfx}(&ckOneWire_${sfx});`);
    g.addSetup(`ds18_begin_${sfx}`, `ckDs18_${sfx}.begin();`);
    g.addFunction(
      `ds18_read_${sfx}`,
      `float ckReadDS18B20_${sfx}() {\n  ckDs18_${sfx}.requestTemperatures();\n  return ckDs18_${sfx}.getTempCByIndex(0);\n}`,
    );
    return [`ckReadDS18B20_${sfx}()`, ORDER.ATOMIC];
  };

  const ensureOled = (g, addr = '0x3C') => {
    g.addInclude('Wire.h');
    g.addInclude('Adafruit_GFX.h');
    g.addInclude('Adafruit_SSD1306.h');
    g.addGlobal('oled_obj', 'Adafruit_SSD1306 ckOled(128, 64, &Wire, -1);');
    if (!g._hasOledInit) {
      g.addSetup('oled_begin', `Wire.begin();\nckOled.begin(SSD1306_SWITCHCAPVCC, ${addr});\nckOled.clearDisplay();\nckOled.setTextColor(SSD1306_WHITE);`);
    }
  };

  fb['ck_oled_init'] = (block, g) => {
    const addr = block.getFieldValue('ADDR') || '0x3C';
    ensureOled(g, addr);
    return `Wire.begin();\nckOled.begin(SSD1306_SWITCHCAPVCC, ${addr});\nckOled.clearDisplay();\nckOled.setTextColor(SSD1306_WHITE);\nckOled.display();\n`;
  };

  fb['ck_oled_clear'] = (_block, g) => {
    ensureOled(g);
    return 'ckOled.clearDisplay();\n';
  };

  fb['ck_oled_text'] = (block, g) => {
    ensureOled(g);
    const x = g.valueToCode(block, 'X', ORDER.NONE) || '0';
    const y = g.valueToCode(block, 'Y', ORDER.NONE) || '0';
    const sz = block.getFieldValue('SIZE') || '1';
    const txt = g.valueToCode(block, 'TEXT', ORDER.NONE) || '""';
    return `ckOled.setTextSize(${sz});\nckOled.setCursor(${x}, ${y});\nckOled.print(${txt});\n`;
  };

  fb['ck_oled_show'] = (_block, g) => {
    ensureOled(g);
    return 'ckOled.display();\n';
  };

  const ensureDfPlayer = (g, rx, tx) => {
    g.addInclude('DFRobotDFPlayerMini.h');
    if (g._profile.isEsp32) {
      g.addInclude('HardwareSerial.h');
      g.addGlobal('dfp_serial', 'HardwareSerial ckMp3Serial(1);');
    } else {
      g.addInclude('SoftwareSerial.h');
      g.addGlobal('dfp_serial', `SoftwareSerial ckMp3Serial(${rx}, ${tx});`);
    }
    g.addGlobal('dfp_obj', 'DFRobotDFPlayerMini ckMp3;');
  };

  fb['ck_dfplayer_init'] = (block, g) => {
    const rx = resolvePinExpr(block.getFieldValue('RX'), g._profile);
    const tx = resolvePinExpr(block.getFieldValue('TX'), g._profile);
    const vol = g.valueToCode(block, 'VOL', ORDER.NONE) || '20';
    ensureDfPlayer(g, rx, tx);
    const beginSerial = g._profile.isEsp32
      ? `ckMp3Serial.begin(9600, SERIAL_8N1, ${rx}, ${tx});`
      : 'ckMp3Serial.begin(9600);';
    return `${beginSerial}\nif (ckMp3.begin(ckMp3Serial)) {\n  ckMp3.volume(constrain((int)(${vol}), 0, 30));\n}\n`;
  };

  fb['ck_dfplayer_cmd'] = (block, g) => {
    if (!g._hasDfPlayerInit) {
      ensureDfPlayer(g, g._profile.defaultMp3Rx || '16', g._profile.defaultMp3Tx || '17');
    }
    const cmd = block.getFieldValue('CMD') || 'play';
    const arg = g.valueToCode(block, 'ARG', ORDER.NONE) || '1';
    if (cmd === 'volume') return `ckMp3.volume(constrain((int)(${arg}), 0, 30));\n`;
    if (cmd === 'pause') return 'ckMp3.pause();\n';
    if (cmd === 'start') return 'ckMp3.start();\n';
    if (cmd === 'next') return 'ckMp3.next();\n';
    return `ckMp3.play(${arg});\n`;
  };

  // --- ESP32 WiFi & WebServer ---
  fb['ck_wifi_connect'] = (block, g) => {
    if (!g._profile.isEsp32) return '// [提示] WiFi 积木仅支持 ESP32 系列开发板\n';
    g._usedSerial = true;
    g.addInclude('WiFi.h');
    const ssid = g.valueToCode(block, 'SSID', ORDER.NONE) || '"MyWiFi"';
    const pass = g.valueToCode(block, 'PASS', ORDER.NONE) || '"12345678"';
    g.addFunction(
      'ckConnectWiFi',
      `void ckConnectWiFi(const String& ssid, const String& pass) {\n  WiFi.mode(WIFI_STA);\n  WiFi.begin(ssid.c_str(), pass.c_str());\n  unsigned long startMs = millis();\n  while (WiFi.status() != WL_CONNECTED && millis() - startMs < 10000UL) {\n    delay(250);\n  }\n  if (WiFi.status() == WL_CONNECTED) {\n    Serial.print("[WiFi] Connected IP: ");\n    Serial.println(WiFi.localIP());\n  } else {\n    Serial.println("[WiFi] Connect timeout");\n  }\n}`,
    );
    return `ckConnectWiFi(String(${ssid}), String(${pass}));\n`;
  };

  fb['ck_wifi_ap'] = (block, g) => {
    if (!g._profile.isEsp32) return '// [提示] WiFi 热点积木仅支持 ESP32 系列开发板\n';
    g._usedSerial = true;
    g.addInclude('WiFi.h');
    const ssid = g.valueToCode(block, 'SSID', ORDER.NONE) || '"CK-ESP32"';
    const pass = g.valueToCode(block, 'PASS', ORDER.NONE) || '"12345678"';
    return `WiFi.mode(WIFI_AP);\nWiFi.softAP(String(${ssid}).c_str(), String(${pass}).c_str());\nSerial.print("[AP] IP: ");\nSerial.println(WiFi.softAPIP());\n`;
  };

  fb['ck_wifi_connected'] = (_block, g) => {
    if (!g._profile.isEsp32) return ['false', ORDER.ATOMIC];
    g.addInclude('WiFi.h');
    return ['(WiFi.status() == WL_CONNECTED)', ORDER.RELATIONAL];
  };

  fb['ck_wifi_ip'] = (_block, g) => {
    if (!g._profile.isEsp32) return ['String("0.0.0.0")', ORDER.ATOMIC];
    g.addInclude('WiFi.h');
    return ['(WiFi.getMode() == WIFI_AP ? WiFi.softAPIP().toString() : WiFi.localIP().toString())', ORDER.ATOMIC];
  };

  fb['ck_webserver_route'] = (block, g) => {
    if (!g._profile.isEsp32) return '';
    g.addInclude('WiFi.h');
    g.addInclude('WebServer.h');
    g.addGlobal('webserver_obj', 'WebServer ckWebServer(80);');
    g.addLoopAuto('webserver_loop', 'ckWebServer.handleClient();');

    const rawRoute = String(block.getFieldValue('ROUTE') || '/').trim() || '/';
    const route = rawRoute.startsWith('/') ? rawRoute : '/' + rawRoute;
    const body = g.statementToCode(block, 'DO');
    const resp = g.valueToCode(block, 'RESP', ORDER.NONE) || '"OK"';
    const idx = ++g._routeSeq;
    const fnName = `ckHandleRoute_${idx}`;
    g.addFunction(
      fnName,
      `void ${fnName}() {\n${body}  ckWebServer.send(200, "text/html; charset=utf-8", String(${resp}));\n}`,
    );
    g._hasWebServer = true;
    g.addSetupPost(`webserver_route_${idx}`, `ckWebServer.on(${escapeCppString(route)}, ${fnName});`);
    return '';
  };

  fb['ck_esp_free_heap'] = (_block, g) => {
    if (!g._profile.isEsp32) return ['0', ORDER.ATOMIC];
    return ['(ESP.getFreeHeap() / 1024)', ORDER.ATOMIC];
  };

  fb['ck_esp_deep_sleep'] = (block, g) => {
    if (!g._profile.isEsp32) return '// [提示] Deep Sleep 积木仅支持 ESP32 系列\n';
    const sec = g.valueToCode(block, 'SEC', ORDER.NONE) || '10';
    return `esp_sleep_enable_timer_wakeup((uint64_t)(${sec}) * 1000000ULL);\nesp_deep_sleep_start();\n`;
  };

  return gen;
}

// ==================== Dynamic Board-Aware Toolbox ====================
const numShadow = (val) => ({ shadow: { type: 'math_number', fields: { NUM: val } } });
const txtShadow = (val) => ({ shadow: { type: 'text', fields: { TEXT: val } } });

export function buildToolbox(fqbn) {
  const p = getBoardProfile(fqbn);
  const categories = [
    {
      kind: 'category',
      name: '结构',
      colour: COLOUR_MAP.structure,
      contents: [
        { kind: 'block', type: 'ck_setup' },
        { kind: 'block', type: 'ck_loop' },
        { kind: 'block', type: 'ck_delay', inputs: { TIME: numShadow(1000) } },
        { kind: 'block', type: 'ck_every_ms', inputs: { MS: numShadow(1000) } },
        { kind: 'block', type: 'ck_millis' },
        { kind: 'block', type: 'ck_comment' },
        { kind: 'block', type: 'ck_raw_stmt' },
        { kind: 'block', type: 'ck_raw_top' },
      ],
    },
    {
      kind: 'category',
      name: '逻辑',
      colour: COLOUR_MAP.logic,
      contents: [
        { kind: 'block', type: 'controls_if' },
        { kind: 'block', type: 'logic_compare' },
        { kind: 'block', type: 'logic_operation' },
        { kind: 'block', type: 'logic_negate' },
        { kind: 'block', type: 'logic_boolean' },
        { kind: 'block', type: 'controls_repeat_ext', inputs: { TIMES: numShadow(5) } },
        { kind: 'block', type: 'controls_whileUntil' },
        {
          kind: 'block',
          type: 'controls_for',
          inputs: { FROM: numShadow(0), TO: numShadow(10), BY: numShadow(1) },
        },
        { kind: 'block', type: 'controls_flow_statements' },
      ],
    },
    {
      kind: 'category',
      name: '数学与文本',
      colour: COLOUR_MAP.math,
      contents: [
        { kind: 'block', type: 'math_number', fields: { NUM: 0 } },
        { kind: 'block', type: 'math_arithmetic', inputs: { A: numShadow(1), B: numShadow(1) } },
        { kind: 'block', type: 'math_single', inputs: { NUM: numShadow(9) } },
        { kind: 'block', type: 'math_round', inputs: { NUM: numShadow(3.14) } },
        { kind: 'block', type: 'math_modulo', inputs: { DIVIDEND: numShadow(10), DIVISOR: numShadow(3) } },
        {
          kind: 'block',
          type: 'ck_math_map',
          inputs: {
            VAL: numShadow(512),
            FROM_LOW: numShadow(0),
            FROM_HIGH: numShadow(p.isEsp32 ? 4095 : 1023),
            TO_LOW: numShadow(0),
            TO_HIGH: numShadow(255),
          },
        },
        { kind: 'block', type: 'ck_math_constrain', inputs: { VAL: numShadow(150), LOW: numShadow(0), HIGH: numShadow(255) } },
        { kind: 'block', type: 'ck_math_random', inputs: { MIN: numShadow(1), MAX: numShadow(100) } },
        { kind: 'block', type: 'text', fields: { TEXT: 'Hello CK!' } },
        { kind: 'block', type: 'ck_text_join', inputs: { A: txtShadow('数值: '), B: numShadow(0) } },
        { kind: 'block', type: 'ck_to_string', inputs: { VAL: numShadow(0) } },
        { kind: 'block', type: 'ck_to_number', inputs: { VAL: txtShadow('123') } },
      ],
    },
    {
      kind: 'category',
      name: '变量',
      colour: COLOUR_MAP.variables,
      custom: 'VARIABLE',
    },
    {
      kind: 'category',
      name: '函数',
      colour: COLOUR_MAP.variables,
      custom: 'PROCEDURE',
    },
    {
      kind: 'sep',
    },
    {
      kind: 'category',
      name: '引脚 I/O',
      colour: COLOUR_MAP.io,
      contents: [
        { kind: 'block', type: 'ck_digital_write', fields: { PIN: p.ledPin, STATE: 'HIGH' } },
        { kind: 'block', type: 'ck_digital_read', fields: { PIN: p.digitalPins[1]?.[1] || p.ledPin } },
        { kind: 'block', type: 'ck_high_low' },
        { kind: 'block', type: 'ck_pin_mode', fields: { PIN: p.ledPin, MODE: 'OUTPUT' } },
        { kind: 'block', type: 'ck_analog_read', fields: { PIN: p.analogPins[0]?.[1] || 'A0' } },
        { kind: 'block', type: 'ck_analog_write', fields: { PIN: p.pwmPins[0]?.[1] || p.ledPin }, inputs: { VAL: numShadow(128) } },
        { kind: 'block', type: 'ck_tone', fields: { PIN: p.digitalPins[2]?.[1] || p.ledPin }, inputs: { FREQ: numShadow(523), DUR: numShadow(200) } },
        { kind: 'block', type: 'ck_no_tone', fields: { PIN: p.digitalPins[2]?.[1] || p.ledPin } },
        { kind: 'block', type: 'ck_pulse_in', fields: { PIN: p.digitalPins[2]?.[1] || p.ledPin }, inputs: { TIMEOUT: numShadow(30000) } },
      ],
    },
    {
      kind: 'category',
      name: '串口',
      colour: COLOUR_MAP.serial,
      contents: [
        { kind: 'block', type: 'ck_serial_begin', fields: { BAUD: '115200' } },
        { kind: 'block', type: 'ck_serial_print', inputs: { TEXT: txtShadow('Hello Arduino!') } },
        { kind: 'block', type: 'ck_serial_available' },
        { kind: 'block', type: 'ck_serial_read_string' },
      ],
    },
    {
      kind: 'category',
      name: '常用外设',
      colour: COLOUR_MAP.peripherals,
      contents: [
        { kind: 'label', text: '── 舵机 & WS2812 彩灯 ──' },
        { kind: 'block', type: 'ck_servo_write', fields: { PIN: p.defaultServoPin }, inputs: { ANGLE: numShadow(90) } },
        {
          kind: 'block',
          type: 'ck_neopixel_init',
          fields: { PIN: p.defaultRgbPin },
          inputs: { COUNT: numShadow(1), BRIGHT: numShadow(50) },
        },
        { kind: 'block', type: 'ck_neopixel_set_preset', inputs: { IDX: numShadow(0) } },
        {
          kind: 'block',
          type: 'ck_neopixel_set_rgb',
          inputs: { IDX: numShadow(0), R: numShadow(0), G: numShadow(180), B: numShadow(255) },
        },
        { kind: 'block', type: 'ck_neopixel_fill' },
        { kind: 'label', text: '── 传感器 (DHT / 超声波 / DS18B20) ──' },
        { kind: 'block', type: 'ck_dht_read', fields: { MODEL: 'DHT22', PIN: p.defaultDhtPin, METRIC: 'temp' } },
        { kind: 'block', type: 'ck_ultrasonic_cm', fields: { TRIG: p.defaultTrigPin, ECHO: p.defaultEchoPin } },
        { kind: 'block', type: 'ck_ds18b20_read', fields: { PIN: p.defaultDhtPin } },
        { kind: 'label', text: `── OLED 屏幕 (${p.i2cHint}) ──` },
        { kind: 'block', type: 'ck_oled_init' },
        { kind: 'block', type: 'ck_oled_clear' },
        { kind: 'block', type: 'ck_oled_text', inputs: { X: numShadow(0), Y: numShadow(0), TEXT: txtShadow('CK Studio') } },
        { kind: 'block', type: 'ck_oled_show' },
        { kind: 'label', text: '── DFPlayer MP3 音频 ──' },
        { kind: 'block', type: 'ck_dfplayer_init', fields: { RX: p.defaultMp3Rx, TX: p.defaultMp3Tx }, inputs: { VOL: numShadow(20) } },
        { kind: 'block', type: 'ck_dfplayer_cmd', inputs: { ARG: numShadow(1) } },
      ],
    },
  ];

  // Auto-show ESP32 networking category ONLY on ESP32 boards so AVR beginners never drag uncompilable blocks!
  if (p.hasWiFi) {
    categories.push({
      kind: 'category',
      name: 'ESP32 联网',
      colour: COLOUR_MAP.esp32,
      contents: [
        { kind: 'block', type: 'ck_wifi_connect', inputs: { SSID: txtShadow('MyWiFi'), PASS: txtShadow('12345678') } },
        { kind: 'block', type: 'ck_wifi_ap', inputs: { SSID: txtShadow('CK-ESP32'), PASS: txtShadow('12345678') } },
        { kind: 'block', type: 'ck_wifi_connected' },
        { kind: 'block', type: 'ck_wifi_ip' },
        { kind: 'block', type: 'ck_webserver_route', fields: { ROUTE: '/' }, inputs: { RESP: txtShadow('<h1>Hello CK Studio!</h1>') } },
        { kind: 'block', type: 'ck_esp_free_heap' },
        { kind: 'block', type: 'ck_esp_deep_sleep', inputs: { SEC: numShadow(10) } },
      ],
    });
  }

  return { kind: 'categoryToolbox', contents: categories };
}
