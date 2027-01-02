// CK Arduino Studio — Mixly-grade universal Blockly blocks, clean Arduino C++ generator,
// board-aware dynamic toolbox (12 categories, 120+ blocks), and instant keyword search.

import { getBoardProfile, getPinOptionsForBoard, supportsPin, UNRESOLVED_PIN } from './blocks-boards.mjs?v=5';
import {
  registerPeripheralBlocks,
  registerPeripheralGenerators,
  buildPeripheralCategories,
  PERIPH_COLORS,
} from './blocks-peripherals.mjs?v=4';
import { sensors, registerModules, moduleGenerators, screenConflict } from './blocks-modules.mjs?v=1';
import { keywords, matches, moduleFor } from './blocks-catalog.mjs?v=1';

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
  'setup', 'loop', 'Serial', 'Wire', 'SPI', 'WiFi', 'HIGH', 'LOW', 'INPUT', 'OUTPUT',
  'INPUT_PULLUP', 'LED_BUILTIN', 'delay', 'millis', 'micros', 'pinMode', 'digitalWrite',
  'digitalRead', 'analogRead', 'analogWrite', 'map', 'constrain', 'random', 'tone', 'noTone',
  'String', 'byte', 'word', 'boolean', 'min', 'max', 'abs', 'sq', 'sqrt', 'sin', 'cos', 'tan',
]);

const COLOUR_MAP = {
  io: '#059669',
  control: '#6653ba',
  math: '#2563eb',
  text: '#7c3aed',
  variables: '#d97706',
  functions: '#b45309',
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

function resolvePinExpr(rawPin) {
  return rawPin || UNRESOLVED_PIN;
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

const fqbnGetterByBlockly = new WeakMap();

function makePinDropdown(Blockly) {
  class PinDropdown extends Blockly.FieldDropdown {
    constructor(kind) {
      const resolveKind = typeof kind === 'function' ? kind : () => kind;
      super(function () {
        const fqbn = fqbnGetterByBlockly.get(Blockly)();
        return getPinOptionsForBoard(fqbn, resolveKind(), this.pendingPin ?? this.getValue())
          .map(([label, value]) => [label.replace(' (LED_BUILTIN)', ''), value]);
      });
      this.resolveKind = resolveKind;
      this.pinKind = resolveKind();
    }

    refreshLabel() {
      this.pinKind = this.resolveKind();
      this.setValue(this.getValue(), false);
      this.forceRerender();
    }

    // Blockly validates against a cached menu before assigning a restored or undone value.
    doClassValidation_(value) {
      const raw = typeof value === 'string' || typeof value === 'number' ? String(value) : '';
      const pin = /^(?:0|[1-9]\d{0,2}|A\d{1,2}|LED_BUILTIN)$/.test(raw) ? raw : UNRESOLVED_PIN;
      this.pendingPin = pin;
      this.getOptions(false);
      this.pendingPin = null;
      return super.doClassValidation_(pin);
    }

    loadState(value) {
      super.loadState(value ?? UNRESOLVED_PIN);
      this.pinRestored = true;
    }
  }
  return kind => new PinDropdown(kind);
}

function* workspacePinFields(workspace) {
  for (const block of workspace.getAllBlocks(false)) {
    for (const input of block.inputList) {
      for (const field of input.fieldRow) if (field.pinKind) yield field;
    }
  }
}

export function refreshPinFields(workspace, { restoring = false } = {}) {
  for (const field of workspacePinFields(workspace)) {
    if (restoring) {
      // An omitted field never receives loadState. Its constructor default is not user input.
      if (!field.pinRestored) field.setValue(UNRESOLVED_PIN, false);
    } else {
      field.refreshLabel();
    }
  }
}

export function checkWorkspacePins(workspace, fqbn) {
  const conflicts = new Set();
  for (const field of workspacePinFields(workspace)) {
    // MODE may change after the pin was loaded, including during undo and restore.
    if (field.pinKind !== field.resolveKind()) field.refreshLabel();
    const pin = field.getValue();
    const invalid = !supportsPin(fqbn, field.pinKind, pin);
    field.getSvgRoot()?.classList.toggle('ck-pin-conflict', invalid);
    if (invalid) {
      const inputOnly = supportsPin(fqbn, 'input', pin) && !supportsPin(fqbn, 'output', pin);
      conflicts.add(inputOnly ? `GPIO ${pin}（仅输入，无内部上拉）` : pin);
    }
  }
  if (!conflicts.size) return screenConflict(workspace.getAllBlocks(false));
  if (conflicts.has(UNRESOLVED_PIN)) return '部分引脚无法恢复。请重选标红引脚，暂不能烧录。';
  const pins = [...conflicts].slice(0, 5).join('、') + (conflicts.size > 5 ? ' 等' : '');
  return `当前板型不支持所选引脚：${pins}。请重选标红引脚或切回原板，暂不能烧录。`;
}

const registeredBlockly = new WeakSet();

export function registerArduinoBlocks(Blockly, getFqbn) {
  fqbnGetterByBlockly.set(Blockly, getFqbn);
  if (registeredBlockly.has(Blockly)) return;
  registeredBlockly.add(Blockly);

  const pinDropdown = makePinDropdown(Blockly);
  const def = (type, initFn) => {
    Blockly.Blocks[type] = { init: initFn };
  };

  // ==================== 1. 输入/输出 (In/Out) ====================
  def('ck_pin_mode', function () {
    this.appendDummyInput()
      .appendField('设置引脚')
      .appendField(pinDropdown(() => {
        const mode = this.getFieldValue('MODE');
        return mode === 'INPUT' ? 'input' : mode === 'INPUT_PULLUP' ? 'pullup' : 'output';
      }), 'PIN')
      .appendField('模式为')
      .appendField(new Blockly.FieldDropdown([['输出', 'OUTPUT'], ['输入', 'INPUT'], ['上拉输入', 'INPUT_PULLUP']]), 'MODE');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
  });

  def('ck_digital_write', function () {
    this.appendDummyInput()
      .appendField('将')
      .appendField(pinDropdown('output'), 'PIN')
      .appendField('设为')
      .appendField(new Blockly.FieldDropdown([['高电平', 'HIGH'], ['低电平', 'LOW']]), 'STATE');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
  });

  def('ck_pin_toggle', function () {
    this.appendDummyInput()
      .appendField('翻转引脚电平 引脚')
      .appendField(pinDropdown('output'), 'PIN');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('高变低、低变高，常用于指示灯闪烁或按键切换开关');
  });

  def('ck_digital_read', function () {
    this.appendDummyInput()
      .appendField('读取数字引脚')
      .appendField(pinDropdown(() => this.getFieldValue('MODE') === 'INPUT_PULLUP' ? 'pullup' : 'input'), 'PIN')
      .appendField(new Blockly.FieldDropdown([['普通输入', 'INPUT'], ['上拉输入(按键)', 'INPUT_PULLUP']]), 'MODE');
    this.setOutput(true, 'Number'); this.setColour(COLOUR_MAP.io);
  });

  def('ck_high_low', function () {
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['高电平 HIGH', 'HIGH'], ['低电平 LOW', 'LOW']]), 'STATE');
    this.setOutput(true, 'Number'); this.setColour(COLOUR_MAP.io);
  });

  def('ck_analog_read', function () {
    this.appendDummyInput().appendField('读取模拟引脚').appendField(pinDropdown('analog'), 'PIN');
    this.setOutput(true, 'Number'); this.setColour(COLOUR_MAP.io);
  });

  def('ck_analog_write', function () {
    this.appendDummyInput().appendField('PWM 输出 引脚').appendField(pinDropdown('pwm'), 'PIN').appendField('数值(0~255)');
    this.appendValueInput('VAL').setCheck('Number');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
  });

  def('ck_attach_interrupt', function () {
    this.appendDummyInput()
      .appendField('⚡ 当硬件中断 引脚')
      .appendField(pinDropdown(() => (this.getFieldValue('MODE') || 'FALLING') === 'FALLING' ? 'pullup' : 'input'), 'PIN')
      .appendField('触发方式')
      .appendField(new Blockly.FieldDropdown([
        ['下降沿 FALLING (按下)', 'FALLING'], ['上升沿 RISING', 'RISING'], ['电平变化 CHANGE', 'CHANGE'],
      ]), 'MODE');
    this.appendStatementInput('DO').appendField('执行 (ISR)');
    this.setColour(COLOUR_MAP.io);
    this.setTooltip('绑定外部硬件中断（ESP32 自动添加 IRAM_ATTR；中断内建议只做标志位或计数，不要写 delay）');
  });

  def('ck_detach_interrupt', function () {
    this.appendDummyInput().appendField('取消硬件中断 引脚').appendField(pinDropdown('input'), 'PIN');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
  });

  def('ck_pulse_in', function () {
    this.appendDummyInput()
      .appendField('读取脉冲时长 引脚')
      .appendField(pinDropdown('input'), 'PIN')
      .appendField(new Blockly.FieldDropdown([['高电平', 'HIGH'], ['低电平', 'LOW']]), 'STATE')
      .appendField('超时(us)');
    this.appendValueInput('TIMEOUT').setCheck('Number');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.io);
  });

  def('ck_shift_out', function () {
    this.appendDummyInput()
      .appendField('串行移位输出(74HC595) 数据')
      .appendField(pinDropdown('output'), 'DATA')
      .appendField('时钟')
      .appendField(pinDropdown('output'), 'CLK')
      .appendField(new Blockly.FieldDropdown([['高位先出 MSBFIRST', 'MSBFIRST'], ['低位先出 LSBFIRST', 'LSBFIRST']]), 'ORDER');
    this.appendValueInput('VAL').setCheck('Number').appendField('字节');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
  });

  def('ck_shift_in', function () {
    this.appendDummyInput()
      .appendField('串行移位输入 数据')
      .appendField(pinDropdown('input'), 'DATA')
      .appendField('时钟')
      .appendField(pinDropdown('output'), 'CLK')
      .appendField(new Blockly.FieldDropdown([['高位先入 MSBFIRST', 'MSBFIRST'], ['低位先入 LSBFIRST', 'LSBFIRST']]), 'ORDER');
    this.setOutput(true, 'Number'); this.setColour(COLOUR_MAP.io);
  });

  def('ck_tone', function () {
    this.appendDummyInput().appendField('蜂鸣器 引脚').appendField(pinDropdown('output'), 'PIN').appendField('频率(Hz)');
    this.appendValueInput('FREQ').setCheck('Number');
    this.appendValueInput('DUR').setCheck('Number').appendField('持续(ms)');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
  });

  def('ck_no_tone', function () {
    this.appendDummyInput().appendField('停止蜂鸣器 引脚').appendField(pinDropdown('output'), 'PIN');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.io);
  });

  // ==================== 2. 控制 (Control) ====================
  def('ck_setup', function () {
    this.appendDummyInput().appendField('当程序开始运行');
    this.appendStatementInput('DO');
    this.setColour(COLOUR_MAP.control);
  });

  def('ck_loop', function () {
    this.appendDummyInput().appendField('一直重复');
    this.appendStatementInput('DO');
    this.setColour(COLOUR_MAP.control);
  });

  def('ck_delay', function () {
    this.appendValueInput('TIME').setCheck('Number').appendField('等待');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['毫秒', 'ms'], ['秒', 's'], ['微秒', 'us']]), 'UNIT');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour('#b35b12');
  });

  def('ck_millis', function () {
    this.appendDummyInput()
      .appendField('开机已运行时间')
      .appendField(new Blockly.FieldDropdown([['毫秒 millis()', 'millis'], ['微秒 micros()', 'micros']]), 'UNIT');
    this.setOutput(true, 'Number'); this.setColour(COLOUR_MAP.control);
  });

  def('ck_every_ms', function () {
    this.appendValueInput('MS').setCheck('Number').appendField('每隔');
    this.appendDummyInput().appendField('毫秒执行一次（不阻塞）');
    this.appendStatementInput('DO');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.control);
  });

  def('ck_switch_case', function () {
    this.appendValueInput('EXPR').appendField('多分支匹配 switch');
    this.appendValueInput('C1').appendField('等于');
    this.appendStatementInput('DO1').appendField('执行');
    this.appendValueInput('C2').appendField('等于');
    this.appendStatementInput('DO2').appendField('执行');
    this.appendValueInput('C3').appendField('等于');
    this.appendStatementInput('DO3').appendField('执行');
    this.appendStatementInput('DEF').appendField('否则 (default)');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.control);
    this.setTooltip('类似 Mixly switch-case 多分支匹配（留空的 case 会自动省略）');
  });

  def('ck_return', function () {
    this.appendDummyInput().appendField('结束当前函数 (return)');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.control);
  });

  def('ck_comment', function () {
    this.appendDummyInput().appendField('// 注释').appendField(new Blockly.FieldTextInput('在这里写说明'), 'TEXT');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.control);
  });

  def('ck_raw_stmt', function () {
    this.appendDummyInput().appendField('自定义 C++ 语句').appendField(new Blockly.FieldTextInput('// code;'), 'CODE');
    this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.control);
  });

  def('ck_raw_expr', function () {
    this.appendDummyInput().appendField('自定义 C++ 表达式').appendField(new Blockly.FieldTextInput('0'), 'CODE');
    this.setOutput(true, null); this.setColour(COLOUR_MAP.control);
  });

  def('ck_raw_top', function () {
    this.appendDummyInput().appendField('自定义头文件 / 全局声明').appendField(new Blockly.FieldTextInput('#define MY_CONST 1'), 'CODE');
    this.setColour(COLOUR_MAP.control);
  });

  // ==================== 3. 数学与逻辑 (Math & Logic) ====================
  def('ck_ternary', function () {
    this.appendValueInput('COND').setCheck('Boolean').appendField('如果');
    this.appendValueInput('A').appendField('返回');
    this.appendValueInput('B').appendField('否则返回');
    this.setInputsInline(true); this.setOutput(true, null);
    this.setColour(COLOUR_MAP.math);
    this.setTooltip('C++ 三元条件表达式 (cond ? a : b)');
  });

  def('ck_math_map', function () {
    this.appendValueInput('VAL').setCheck('Number').appendField('映射');
    this.appendValueInput('FROM_LOW').setCheck('Number').appendField('从 [');
    this.appendValueInput('FROM_HIGH').setCheck('Number').appendField(',');
    this.appendValueInput('TO_LOW').setCheck('Number').appendField('] 到 [');
    this.appendValueInput('TO_HIGH').setCheck('Number').appendField(',');
    this.appendDummyInput().appendField(']');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
  });

  def('ck_math_constrain', function () {
    this.appendValueInput('VAL').setCheck('Number').appendField('限制');
    this.appendValueInput('LOW').setCheck('Number').appendField('在 [');
    this.appendValueInput('HIGH').setCheck('Number').appendField(',');
    this.appendDummyInput().appendField('] 之间');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
  });

  def('ck_math_random', function () {
    this.appendValueInput('MIN').setCheck('Number').appendField('随机整数 从');
    this.appendValueInput('MAX').setCheck('Number').appendField('到');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
  });

  def('ck_random_seed', function () {
    this.appendValueInput('SEED').setCheck('Number').appendField('设置随机数种子');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.math);
  });

  def('ck_math_minmax', function () {
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['较大值 max', 'max'], ['较小值 min', 'min']]), 'OP');
    this.appendValueInput('A').setCheck('Number').appendField('(');
    this.appendValueInput('B').setCheck('Number').appendField(',');
    this.appendDummyInput().appendField(')');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
  });

  def('ck_bitwise', function () {
    this.appendValueInput('A').setCheck('Number');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([
      ['按位与 &', '&'], ['按位或 |', '|'], ['按位异或 ^', '^'], ['左移 <<', '<<'], ['右移 >>', '>>'],
    ]), 'OP');
    this.appendValueInput('B').setCheck('Number');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
  });

  def('ck_bit_not', function () {
    this.appendValueInput('VAL').setCheck('Number').appendField('按位取反 ~');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
  });

  def('ck_cast', function () {
    this.appendDummyInput().appendField('强制转为').appendField(new Blockly.FieldDropdown([
      ['整数 (int)', 'int'], ['长整数 (long)', 'long'], ['小数 (float)', 'float'], ['字节 (byte)', 'byte'], ['字符 (char)', 'char'],
    ]), 'TYPE');
    this.appendValueInput('VAL');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.math);
  });

  // ==================== 4. 文本 (Text) ====================
  def('ck_char_literal', function () {
    this.appendDummyInput().appendField("单字符 '").appendField(new Blockly.FieldTextInput('A'), 'CH').appendField("'");
    this.setOutput(true, 'Number'); this.setColour(COLOUR_MAP.text);
  });

  def('ck_text_join', function () {
    this.appendValueInput('A').appendField('拼接文本');
    this.appendValueInput('B').appendField('+');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_to_string', function () {
    this.appendValueInput('VAL').appendField('转为文本');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([
      ['默认格式', 'default'], ['保留 1 位小数', 'dec1'], ['保留 2 位小数', 'dec2'], ['十六进制 HEX', 'HEX'], ['二进制 BIN', 'BIN'],
    ]), 'FMT');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_to_number', function () {
    this.appendValueInput('VAL').appendField('文本转');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['整数 toInt()', 'int'], ['小数 toFloat()', 'float']]), 'KIND');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_text_length', function () {
    this.appendValueInput('STR').appendField('文本长度');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_text_char_at', function () {
    this.appendValueInput('STR').appendField('取文本');
    this.appendValueInput('IDX').setCheck('Number').appendField('第(从0起)');
    this.appendDummyInput().appendField('个字符');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_text_substring', function () {
    this.appendValueInput('STR').appendField('截取文本');
    this.appendValueInput('FROM').setCheck('Number').appendField('从位置');
    this.appendValueInput('TO').setCheck('Number').appendField('到');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_text_index_of', function () {
    this.appendValueInput('STR').appendField('在文本');
    this.appendValueInput('SUB').appendField('中查找');
    this.appendDummyInput().appendField('的位置(-1为未找到)');
    this.setInputsInline(true); this.setOutput(true, 'Number');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_text_starts_ends', function () {
    this.appendValueInput('STR').appendField('文本');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['包含', 'contains'], ['以…开头', 'starts'], ['以…结尾', 'ends']]), 'MODE');
    this.appendValueInput('SUB');
    this.setInputsInline(true); this.setOutput(true, 'Boolean');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_text_replace', function () {
    this.appendValueInput('STR').appendField('将文本');
    this.appendValueInput('OLD').appendField('中的');
    this.appendValueInput('NEW').appendField('替换为');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.text);
  });

  def('ck_text_case_trim', function () {
    this.appendValueInput('STR').appendField('文本');
    this.appendDummyInput().appendField(new Blockly.FieldDropdown([['去首尾空格 trim', 'trim'], ['转大写 UPPER', 'upper'], ['转小写 lower', 'lower']]), 'OP');
    this.setInputsInline(true); this.setOutput(true, 'String');
    this.setColour(COLOUR_MAP.text);
  });

  // ==================== 5. 变量与数组 (Variables & Arrays) ====================
  def('ck_var_decl', function () {
    this.appendDummyInput()
      .appendField('定义全局变量')
      .appendField(new Blockly.FieldDropdown([
        ['整数 int', 'int'], ['长整数 long', 'long'], ['无符号长整 unsigned long', 'unsigned long'],
        ['小数 float', 'float'], ['文本 String', 'String'], ['布尔 bool', 'bool'], ['字节 byte', 'byte'], ['字符 char', 'char'],
      ]), 'TYPE')
      .appendField(new Blockly.FieldVariable('counter'), 'VAR')
      .appendField('=');
    this.appendValueInput('VALUE');
    this.setInputsInline(true); this.setColour(COLOUR_MAP.variables);
  });

  def('ck_array_decl', function () {
    this.appendDummyInput()
      .appendField('定义全局数组')
      .appendField(new Blockly.FieldDropdown([['整数 int', 'int'], ['小数 float', 'float'], ['字节 byte', 'byte'], ['文本 String', 'String']]), 'TYPE')
      .appendField(new Blockly.FieldTextInput('myList'), 'NAME')
      .appendField('[')
      .appendField(new Blockly.FieldNumber(5, 1, 256, 1), 'LEN')
      .appendField('] = {')
      .appendField(new Blockly.FieldTextInput('0, 0, 0, 0, 0'), 'INIT')
      .appendField('}');
    this.setColour(COLOUR_MAP.variables);
    this.setTooltip('声明固定长度全局数组（如 int myList[5] = {10, 20, 30, 40, 50};）');
  });

  def('ck_array_get', function () {
    this.appendDummyInput().appendField('读取数组').appendField(new Blockly.FieldTextInput('myList'), 'NAME').appendField('[');
    this.appendValueInput('IDX').setCheck('Number');
    this.appendDummyInput().appendField(']');
    this.setInputsInline(true); this.setOutput(true, null);
    this.setColour(COLOUR_MAP.variables);
  });

  def('ck_array_set', function () {
    this.appendDummyInput().appendField('设置数组').appendField(new Blockly.FieldTextInput('myList'), 'NAME').appendField('[');
    this.appendValueInput('IDX').setCheck('Number');
    this.appendValueInput('VAL').appendField('] =');
    this.setInputsInline(true); this.setPreviousStatement(true); this.setNextStatement(true);
    this.setColour(COLOUR_MAP.variables);
  });

  def('ck_array_len', function () {
    this.appendDummyInput().appendField('数组长度').appendField(new Blockly.FieldTextInput('myList'), 'NAME');
    this.setOutput(true, 'Number'); this.setColour(COLOUR_MAP.variables);
  });

  // Register all 70+ Mixly peripheral / sensor / actuator / display / IoT blocks
  registerPeripheralBlocks(Blockly, { pinDropdown });
  registerModules(Blockly, pinDropdown, PERIPH_COLORS);
}

// ==================== Variable Type Inference ====================
const STRING_PRODUCERS = new Set([
  'text', 'ck_text_join', 'ck_to_string', 'ck_text_char_at', 'ck_text_substring', 'ck_text_replace', 'ck_text_case_trim',
  'ck_serial_read_string', 'ck_uart2_read_string', 'ck_json_make', 'ck_rfid_read_uid',
  'ck_wifi_ip', 'ck_http_get', 'ck_http_post', 'ck_mqtt_payload', 'ck_webserver_arg',
  'ck_espnow_mac', 'ck_espnow_msg', 'ck_espnow_sender_mac',
]);
const FLOAT_PRODUCERS = new Set([
  ...sensors.filter(s => s.metrics).map(s => s.type), 'ck_kalman',
  'ck_dht_read', 'ck_ultrasonic_cm', 'ck_ds18b20_read', 'ck_bme280_read', 'ck_aht20_read',
  'ck_bh1750_read', 'ck_mlx90614_read', 'ck_mpu6050_read', 'ck_hx711_read', 'ck_esp_chip_temp',
  'math_single', 'math_trig', 'math_constant', 'math_random_float',
]);
const BOOL_PRODUCERS = new Set([
  'ck_mpr121_read',
  'logic_compare', 'logic_operation', 'logic_negate', 'logic_boolean', 'ck_text_starts_ends',
  'ck_serial_available', 'ck_uart2_available', 'ck_ir_recv_available', 'ck_button_pressed',
  'ck_wifi_connected', 'ck_espnow_send_ok',
]);

function inferExprType(block) {
  if (!block) return null;
  if (STRING_PRODUCERS.has(block.type)) return 'String';
  if (BOOL_PRODUCERS.has(block.type)) return 'bool';
  if (FLOAT_PRODUCERS.has(block.type)) return 'float';
  if (block.type === 'ck_json_get') return block.getFieldValue('KIND') === 'num' ? 'float' : 'String';
  if (block.type === 'ck_ntp_get') {
    const p = block.getFieldValue('PART');
    return (p === 'hms' || p === 'ymd') ? 'String' : 'long';
  }
  if (block.type === 'ck_to_number' || block.type === 'ck_serial_parse') {
    return block.getFieldValue('KIND') === 'float' ? 'float' : 'long';
  }
  if (block.type === 'ck_cast') {
    return block.getFieldValue('TYPE') === 'float' ? 'float' : 'long';
  }
  if (block.type === 'math_number') {
    return String(block.getFieldValue('NUM') ?? '0').includes('.') ? 'float' : 'long';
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
    this._mqttRoutes = [];
    this._espNowRecvBodies = [];
    this._varNames = new Map();
    this._varTypes = new Map();
    this._varDeclaredExplicit = new Set();
    this._fnNames = new Map();
    this._timerSeq = 0;
    this._routeSeq = 0;
    this._isrSeq = 0;
    this._filterSeq = 0;
    this._stripLengths = new Map();
    this._oledDriver = 'SSD1306';
    this._hasExplicitSerialBegin = false;
    this._usedSerial = false;
    this._hasNeoPixelInit = false;
    this._hasOledInit = false;
    this._hasDfPlayerInit = false;
    this._hasWebServer = false;
    this._hasMqttConnect = false;
    this._hasEspNowInit = false;

    const allBlocks = workspace ? workspace.getAllBlocks(false) : [];
    this._screenConflict = screenConflict(allBlocks);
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

    for (const b of allBlocks) {
      if (b.isEnabled && !b.isEnabled()) continue;
      if (b.type === 'ck_serial_begin') this._hasExplicitSerialBegin = true;
      if (b.type === 'ck_neopixel_init') this._hasNeoPixelInit = true;
      if (b.type === 'ck_oled_init') {
        this._hasOledInit = true;
        this._oledDriver = b.getFieldValue('DRIVER') || 'SSD1306';
      }
      if (b.type === 'ck_fastled_strip') {
        const pin = resolvePinExpr(b.getFieldValue('PIN'));
        this._stripLengths.set(pin, Math.max(this._stripLengths.get(pin) || 0, Number(b.getFieldValue('COUNT'))));
      }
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
  gen.addGlobal = function (key, code) { if (!this._globals.has(key)) this._globals.set(key, code); };
  gen.addSetup = function (key, code) { if (!this._setups.has(key)) this._setups.set(key, code); };
  gen.addSetupPost = function (key, code) { if (!this._setupsPost.has(key)) this._setupsPost.set(key, code); };
  gen.addLoopAuto = function (key, code) { if (!this._loopAuto.has(key)) this._loopAuto.set(key, code); };
  gen.addFunction = function (key, code) { if (!this._functions.has(key)) this._functions.set(key, code); };

  gen.scrub_ = function (block, code, thisOnly) {
    const nextBlock = block.nextConnection && block.nextConnection.targetBlock();
    const nextCode = thisOnly ? '' : this.blockToCode(nextBlock);
    return code + nextCode;
  };

  gen.finish = function () {
    if (this._usedSerial && !this._hasExplicitSerialBegin) {
      this.addSetup('serial_auto', 'Serial.begin(115200);');
    }

    // Wire MQTT subscription callback if any ck_mqtt_on_msg blocks exist
    if (this._mqttRoutes.length > 0) {
      const branches = this._mqttRoutes.map((r, i) =>
        `${i === 0 ? 'if' : 'else if'} (topicStr == ${escapeCppString(r.topic)}) {\n${indentLines(r.body, 2)}\n  }`,
      );
      this.addFunction(
        'ckMqttCallback',
        `void ckMqttCallback(char* topic, byte* payload, unsigned int length) {\n  String topicStr(topic);\n  ckMqttLastPayload = "";\n  for (unsigned int i = 0; i < length; i++) ckMqttLastPayload += (char)payload[i];\n  ${branches.join(' ')}\n}`,
      );
      this.addSetup('mqtt_cb', 'ckMqtt.setCallback(ckMqttCallback);');
      for (let i = 0; i < this._mqttRoutes.length; i++) {
        this.addSetupPost(`mqtt_sub_${i}`, `if (ckMqtt.connected()) ckMqtt.subscribe(${escapeCppString(this._mqttRoutes[i].topic)});`);
      }
    }

    if (this._espNowRecvBodies.length > 0) {
      if (!this._hasEspNowInit) {
        this.addSetup(
          'espnow_auto_init',
          'WiFi.mode(WIFI_STA);\nWiFi.disconnect();\nesp_wifi_set_channel(ckEspNowChannel, WIFI_SECOND_CHAN_NONE);\nif (esp_now_init() == ESP_OK) {\n  esp_now_register_send_cb(ckOnEspNowSent);\n  esp_now_register_recv_cb(ckOnEspNowRecv);\n}',
        );
      }
      const combined = this._espNowRecvBodies.map((b) => b.replace(/\n+$/, '')).filter(Boolean).join('\n');
      this.addLoopAuto(
        'espnow_dispatch',
        `if (ckEspNowHasMsg) {\n  ckEspNowHasMsg = false;\n  ckEspNowLastMsg = String(ckEspNowRxBuf);\n  ckEspNowLastMac = ckEspNowFormatMac(ckEspNowRxMac);\n${indentLines(combined, 2)}\n}`,
      );
    }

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

    if (this._screenConflict) sections.push(`#error "${this._screenConflict}"`);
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
    sections.push(setupLines.length ? `void setup() {\n${setupLines.join('\n')}\n}` : `void setup() {\n}`);

    const loopLines = [];
    for (const line of this._loopAuto.values()) loopLines.push(indentLines(line, 2));
    for (const body of this._loopUser) {
      if (body.trim()) loopLines.push(body.replace(/\n+$/, ''));
    }
    sections.push(loopLines.length ? `void loop() {\n${loopLines.join('\n')}\n}` : `void loop() {\n}`);

    return sections.join('\n\n') + '\n';
  };

  // ==================== Core Block Generators ====================
  const fb = gen.forBlock;

  // --- I/O ---
  fb['ck_pin_mode'] = (b, g) => `pinMode(${resolvePinExpr(b.getFieldValue('PIN'), g._profile)}, ${b.getFieldValue('MODE') || 'OUTPUT'});\n`;
  fb['ck_digital_write'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    g.addSetup(`pinMode_out_${pin}`, `pinMode(${pin}, OUTPUT);`);
    return `digitalWrite(${pin}, ${b.getFieldValue('STATE') || 'HIGH'});\n`;
  };
  fb['ck_pin_toggle'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    g.addSetup(`pinMode_out_${pin}`, `pinMode(${pin}, OUTPUT);`);
    return `digitalWrite(${pin}, !digitalRead(${pin}));\n`;
  };
  fb['ck_digital_read'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    g.addSetup(`pinMode_in_${pin}`, `pinMode(${pin}, ${b.getFieldValue('MODE') || 'INPUT'});`);
    return [`digitalRead(${pin})`, ORDER.ATOMIC];
  };
  fb['ck_high_low'] = (b) => [b.getFieldValue('STATE') || 'HIGH', ORDER.ATOMIC];
  fb['ck_analog_read'] = (b, g) => [`analogRead(${resolvePinExpr(b.getFieldValue('PIN'), g._profile)})`, ORDER.ATOMIC];
  fb['ck_analog_write'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const val = g.valueToCode(b, 'VAL', ORDER.NONE) || '128';
    g.addSetup(`pinMode_out_${pin}`, `pinMode(${pin}, OUTPUT);`);
    return `analogWrite(${pin}, constrain((int)(${val}), 0, 255));\n`;
  };
  fb['ck_attach_interrupt'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const mode = b.getFieldValue('MODE') || 'FALLING';
    const body = g.statementToCode(b, 'DO');
    const idx = ++g._isrSeq;
    const isrName = `ckOnInterrupt_${idx}`;
    const attr = g._profile.isEsp32 ? 'void IRAM_ATTR ' : 'void ';
    g.addFunction(isrName, `${attr}${isrName}() {\n${body}}`);
    g.addSetup(`pinMode_isr_${pin}`, `pinMode(${pin}, ${mode === 'FALLING' ? 'INPUT_PULLUP' : 'INPUT'});`);
    g.addSetupPost(`attach_isr_${idx}`, `attachInterrupt(digitalPinToInterrupt(${pin}), ${isrName}, ${mode});`);
    return '';
  };
  fb['ck_detach_interrupt'] = (b, g) => `detachInterrupt(digitalPinToInterrupt(${resolvePinExpr(b.getFieldValue('PIN'), g._profile)}));\n`;
  fb['ck_pulse_in'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const state = b.getFieldValue('STATE') || 'HIGH';
    const timeout = g.valueToCode(b, 'TIMEOUT', ORDER.NONE) || '30000';
    g.addSetup(`pinMode_in_${pin}`, `pinMode(${pin}, INPUT);`);
    return [`pulseIn(${pin}, ${state}, ${timeout})`, ORDER.ATOMIC];
  };
  fb['ck_shift_out'] = (b, g) => {
    const d = resolvePinExpr(b.getFieldValue('DATA'), g._profile);
    const c = resolvePinExpr(b.getFieldValue('CLK'), g._profile);
    const ord = b.getFieldValue('ORDER') || 'MSBFIRST';
    const val = g.valueToCode(b, 'VAL', ORDER.NONE) || '0';
    g.addSetup(`pinMode_out_${d}`, `pinMode(${d}, OUTPUT);`);
    g.addSetup(`pinMode_out_${c}`, `pinMode(${c}, OUTPUT);`);
    return `shiftOut(${d}, ${c}, ${ord}, (uint8_t)(${val}));\n`;
  };
  fb['ck_shift_in'] = (b, g) => {
    const d = resolvePinExpr(b.getFieldValue('DATA'), g._profile);
    const c = resolvePinExpr(b.getFieldValue('CLK'), g._profile);
    const ord = b.getFieldValue('ORDER') || 'MSBFIRST';
    g.addSetup(`pinMode_in_${d}`, `pinMode(${d}, INPUT);`);
    g.addSetup(`pinMode_out_${c}`, `pinMode(${c}, OUTPUT);`);
    return [`shiftIn(${d}, ${c}, ${ord})`, ORDER.ATOMIC];
  };
  fb['ck_tone'] = (b, g) => {
    const pin = resolvePinExpr(b.getFieldValue('PIN'), g._profile);
    const freq = g.valueToCode(b, 'FREQ', ORDER.NONE) || '440';
    const dur = g.valueToCode(b, 'DUR', ORDER.NONE) || '200';
    return String(dur).trim() === '0' ? `tone(${pin}, ${freq});\n` : `tone(${pin}, ${freq}, ${dur});\n`;
  };
  fb['ck_no_tone'] = (b, g) => `noTone(${resolvePinExpr(b.getFieldValue('PIN'), g._profile)});\n`;

  // --- Control ---
  fb['ck_setup'] = (b, g) => { g._setupUser.push(g.statementToCode(b, 'DO')); return ''; };
  fb['ck_loop'] = (b, g) => { g._loopUser.push(g.statementToCode(b, 'DO')); return ''; };
  fb['ck_delay'] = (b, g) => {
    const unit = b.getFieldValue('UNIT');
    const t = g.valueToCode(b, 'TIME', ORDER.NONE) || (unit === 's' ? '1' : '1000');
    if (unit === 's') {
      const ms = /^\d+(?:\.\d+)?$/.test(t) ? Math.round(Number(t) * 1000) : `((${t}) * 1000.0)`;
      return `delay(${ms});\n`;
    }
    return unit === 'us' ? `delayMicroseconds(${t});\n` : `delay(${t});\n`;
  };
  fb['ck_millis'] = (b) => [b.getFieldValue('UNIT') === 'micros' ? 'micros()' : 'millis()', ORDER.ATOMIC];
  fb['ck_every_ms'] = (b, g) => {
    const ms = g.valueToCode(b, 'MS', ORDER.RELATIONAL) || '1000';
    const body = g.statementToCode(b, 'DO');
    const idx = ++g._timerSeq;
    const varName = `_ckTimer_${idx}`;
    g.addGlobal(`timer_${idx}`, `unsigned long ${varName} = 0;`);
    return `if (millis() - ${varName} >= (unsigned long)(${ms})) {\n  ${varName} = millis();\n${body}}\n`;
  };
  fb['ck_switch_case'] = (b, g) => {
    const expr = g.valueToCode(b, 'EXPR', ORDER.NONE) || '0';
    let out = `switch ((long)(${expr})) {\n`;
    for (const n of [1, 2, 3]) {
      const c = g.valueToCode(b, 'C' + n, ORDER.NONE);
      const body = g.statementToCode(b, 'DO' + n);
      if (c) out += `  case ${c}: {\n${indentLines(body, 2)}\n    break;\n  }\n`;
    }
    const defBody = g.statementToCode(b, 'DEF');
    if (defBody.trim()) out += `  default: {\n${indentLines(defBody, 2)}\n    break;\n  }\n`;
    out += '}\n';
    return out;
  };
  fb['ck_return'] = () => 'return;\n';
  fb['ck_comment'] = (b) => `// ${String(b.getFieldValue('TEXT') || '').replace(/[\r\n]+/g, ' ')}\n`;
  fb['ck_raw_stmt'] = (b) => { const c = String(b.getFieldValue('CODE') || '').trim(); return c ? `${c}\n` : ''; };
  fb['ck_raw_expr'] = (b) => [String(b.getFieldValue('CODE') || '0').trim() || '0', ORDER.ATOMIC];
  fb['ck_raw_top'] = (b, g) => { const c = String(b.getFieldValue('CODE') || '').trim(); if (c) g._rawTop.push(c); return ''; };

  // --- Built-in Logic & Control ---
  fb['controls_if'] = (b, g) => {
    let n = 0; let code = '';
    do {
      const cond = g.valueToCode(b, 'IF' + n, ORDER.NONE) || 'false';
      const branch = g.statementToCode(b, 'DO' + n);
      code += (n === 0 ? 'if' : ' else if') + ` (${cond}) {\n${branch}}`;
      n++;
    } while (b.getInput('IF' + n));
    if (b.getInput('ELSE')) code += ` else {\n${g.statementToCode(b, 'ELSE')}}`;
    return code + '\n';
  };
  fb['logic_compare'] = (b, g) => {
    const ops = { EQ: '==', NEQ: '!=', LT: '<', LTE: '<=', GT: '>', GTE: '>=' };
    const op = ops[b.getFieldValue('OP')] || '==';
    const order = op === '==' || op === '!=' ? ORDER.EQUALITY : ORDER.RELATIONAL;
    return [`${g.valueToCode(b, 'A', order) || '0'} ${op} ${g.valueToCode(b, 'B', order) || '0'}`, order];
  };
  fb['logic_operation'] = (b, g) => {
    const op = b.getFieldValue('OP') === 'AND' ? '&&' : '||';
    const order = op === '&&' ? ORDER.LOGICAL_AND : ORDER.LOGICAL_OR;
    return [`${g.valueToCode(b, 'A', order) || 'false'} ${op} ${g.valueToCode(b, 'B', order) || 'false'}`, order];
  };
  fb['logic_negate'] = (b, g) => [`!${g.valueToCode(b, 'BOOL', ORDER.UNARY) || 'true'}`, ORDER.UNARY];
  fb['logic_boolean'] = (b) => [b.getFieldValue('BOOL') === 'TRUE' ? 'true' : 'false', ORDER.ATOMIC];
  fb['ck_ternary'] = (b, g) => {
    const cond = g.valueToCode(b, 'COND', ORDER.CONDITIONAL) || 'false';
    const a = g.valueToCode(b, 'A', ORDER.CONDITIONAL) || '0';
    const bl = g.valueToCode(b, 'B', ORDER.CONDITIONAL) || '0';
    return [`((${cond}) ? (${a}) : (${bl}))`, ORDER.ATOMIC];
  };
  fb['controls_repeat_ext'] = (b, g) => {
    const times = g.valueToCode(b, 'TIMES', ORDER.RELATIONAL) || '10';
    const idx = `_i${++g._timerSeq}`;
    return `for (int ${idx} = 0; ${idx} < (${times}); ${idx}++) {\n${g.statementToCode(b, 'DO')}}\n`;
  };
  fb['controls_whileUntil'] = (b, g) => {
    const until = b.getFieldValue('MODE') === 'UNTIL';
    let cond = g.valueToCode(b, 'BOOL', until ? ORDER.UNARY : ORDER.NONE) || 'false';
    if (until) cond = `!(${cond})`;
    return `while (${cond}) {\n${g.statementToCode(b, 'DO')}}\n`;
  };
  fb['controls_for'] = (b, g) => {
    const v = g.getVarName(b, 'VAR');
    const from = g.valueToCode(b, 'FROM', ORDER.ASSIGNMENT) || '0';
    const to = g.valueToCode(b, 'TO', ORDER.RELATIONAL) || '10';
    const by = g.valueToCode(b, 'BY', ORDER.ASSIGNMENT) || '1';
    return `for (${v} = (${from}); ${v} <= (${to}); ${v} += (${by})) {\n${g.statementToCode(b, 'DO')}}\n`;
  };
  fb['controls_flow_statements'] = (b) => (b.getFieldValue('FLOW') === 'CONTINUE' ? 'continue;\n' : 'break;\n');

  // --- Math ---
  fb['math_number'] = (b) => {
    const n = Number(b.getFieldValue('NUM'));
    return [Number.isFinite(n) ? String(n) : '0', n < 0 ? ORDER.UNARY : ORDER.ATOMIC];
  };
  fb['math_arithmetic'] = (b, g) => {
    const map = { ADD: ['+', ORDER.ADDITIVE], MINUS: ['-', ORDER.ADDITIVE], MULTIPLY: ['*', ORDER.MULTIPLICATIVE], DIVIDE: ['/', ORDER.MULTIPLICATIVE], POWER: [null, ORDER.ATOMIC] };
    const [op, order] = map[b.getFieldValue('OP')] || ['+', ORDER.ADDITIVE];
    const a = g.valueToCode(b, 'A', order) || '0';
    const bl = g.valueToCode(b, 'B', order) || '0';
    if (!op) { g.addInclude('math.h'); return [`pow(${a}, ${bl})`, ORDER.ATOMIC]; }
    return [`${a} ${op} ${bl}`, order];
  };
  fb['math_single'] = (b, g) => {
    const op = b.getFieldValue('OP');
    const arg = g.valueToCode(b, 'NUM', ORDER.NONE) || '0';
    g.addInclude('math.h');
    const tbl = { NEG: `-(${arg})`, ROOT: `sqrt(${arg})`, ABS: `fabs(${arg})`, LN: `log(${arg})`, LOG10: `log10(${arg})`, EXP: `exp(${arg})`, POW10: `pow(10, ${arg})` };
    return [tbl[op] || `(${arg})`, op === 'NEG' ? ORDER.UNARY : ORDER.ATOMIC];
  };
  fb['math_trig'] = (b, g) => {
    const op = b.getFieldValue('OP');
    const arg = g.valueToCode(b, 'NUM', ORDER.NONE) || '0';
    g.addInclude('math.h');
    const degToRad = `((${arg}) * PI / 180.0f)`;
    const tbl = {
      SIN: `sin(${degToRad})`, COS: `cos(${degToRad})`, TAN: `tan(${degToRad})`,
      ASIN: `(asin(${arg}) * 180.0f / PI)`, ACOS: `(acos(${arg}) * 180.0f / PI)`, ATAN: `(atan(${arg}) * 180.0f / PI)`,
    };
    return [tbl[op] || `sin(${degToRad})`, ORDER.ATOMIC];
  };
  fb['math_constant'] = (b) => {
    const map = { PI: 'PI', E: '2.7182818f', GOLDEN_RATIO: '1.6180339f', SQRT2: '1.4142135f', SQRT1_2: '0.7071067f', INFINITY: 'INFINITY' };
    return [map[b.getFieldValue('CONSTANT')] || 'PI', ORDER.ATOMIC];
  };
  fb['math_round'] = (b, g) => {
    const op = b.getFieldValue('OP'); const arg = g.valueToCode(b, 'NUM', ORDER.NONE) || '0';
    g.addInclude('math.h');
    return [op === 'ROUNDUP' ? `ceil(${arg})` : op === 'ROUNDDOWN' ? `floor(${arg})` : `round(${arg})`, ORDER.ATOMIC];
  };
  fb['math_modulo'] = (b, g) => [`((long)(${g.valueToCode(b, 'DIVIDEND', ORDER.MULTIPLICATIVE) || '0'}) % (long)(${g.valueToCode(b, 'DIVISOR', ORDER.MULTIPLICATIVE) || '1'}))`, ORDER.ATOMIC];
  fb['ck_math_map'] = (b, g) => [`map(${g.valueToCode(b, 'VAL', ORDER.NONE) || '0'}, ${g.valueToCode(b, 'FROM_LOW', ORDER.NONE) || '0'}, ${g.valueToCode(b, 'FROM_HIGH', ORDER.NONE) || '1023'}, ${g.valueToCode(b, 'TO_LOW', ORDER.NONE) || '0'}, ${g.valueToCode(b, 'TO_HIGH', ORDER.NONE) || '255'})`, ORDER.ATOMIC];
  fb['ck_math_constrain'] = (b, g) => [`constrain(${g.valueToCode(b, 'VAL', ORDER.NONE) || '0'}, ${g.valueToCode(b, 'LOW', ORDER.NONE) || '0'}, ${g.valueToCode(b, 'HIGH', ORDER.NONE) || '255'})`, ORDER.ATOMIC];
  fb['ck_math_random'] = (b, g) => [`random(${g.valueToCode(b, 'MIN', ORDER.NONE) || '0'}, (${g.valueToCode(b, 'MAX', ORDER.NONE) || '100'}) + 1)`, ORDER.ATOMIC];
  fb['ck_random_seed'] = (b, g) => `randomSeed(${g.valueToCode(b, 'SEED', ORDER.NONE) || 'analogRead(A0)'});\n`;
  fb['ck_math_minmax'] = (b, g) => {
    const fn = b.getFieldValue('OP') === 'min' ? 'min' : 'max';
    return [`${fn}((float)(${g.valueToCode(b, 'A', ORDER.NONE) || '0'}), (float)(${g.valueToCode(b, 'B', ORDER.NONE) || '0'}))`, ORDER.ATOMIC];
  };
  fb['ck_bitwise'] = (b, g) => {
    const op = b.getFieldValue('OP') || '&';
    const a = g.valueToCode(b, 'A', ORDER.SHIFT) || '0';
    const bl = g.valueToCode(b, 'B', ORDER.SHIFT) || '0';
    return [`((long)(${a}) ${op} (long)(${bl}))`, ORDER.ATOMIC];
  };
  fb['ck_bit_not'] = (b, g) => [`(~(long)(${g.valueToCode(b, 'VAL', ORDER.UNARY) || '0'}))`, ORDER.ATOMIC];
  fb['ck_cast'] = (b, g) => [`((${b.getFieldValue('TYPE') || 'int'})(${g.valueToCode(b, 'VAL', ORDER.UNARY) || '0'}))`, ORDER.ATOMIC];

  // --- Text ---
  fb['text'] = (b) => [escapeCppString(b.getFieldValue('TEXT')), ORDER.ATOMIC];
  fb['ck_char_literal'] = (b) => {
    const ch = String(b.getFieldValue('CH') || 'A').charAt(0) || 'A';
    const esc = ch === "'" || ch === '\\' ? '\\' + ch : ch;
    return [`'${esc}'`, ORDER.ATOMIC];
  };
  fb['ck_text_join'] = (b, g) => [`(String(${g.valueToCode(b, 'A', ORDER.NONE) || '""'}) + String(${g.valueToCode(b, 'B', ORDER.NONE) || '""'}))`, ORDER.ATOMIC];
  fb['ck_to_string'] = (b, g) => {
    const v = g.valueToCode(b, 'VAL', ORDER.NONE) || '0';
    const fmt = b.getFieldValue('FMT') || 'default';
    if (fmt === 'dec1') return [`String((float)(${v}), 1)`, ORDER.ATOMIC];
    if (fmt === 'dec2') return [`String((float)(${v}), 2)`, ORDER.ATOMIC];
    if (fmt === 'HEX') return [`String((long)(${v}), HEX)`, ORDER.ATOMIC];
    if (fmt === 'BIN') return [`String((long)(${v}), BIN)`, ORDER.ATOMIC];
    return [`String(${v})`, ORDER.ATOMIC];
  };
  fb['ck_to_number'] = (b, g) => {
    const v = g.valueToCode(b, 'VAL', ORDER.NONE) || '"0"';
    return [b.getFieldValue('KIND') === 'float' ? `String(${v}).toFloat()` : `String(${v}).toInt()`, ORDER.ATOMIC];
  };
  fb['ck_text_length'] = (b, g) => [`((int)String(${g.valueToCode(b, 'STR', ORDER.NONE) || '""'}).length())`, ORDER.ATOMIC];
  fb['ck_text_char_at'] = (b, g) => [`String(String(${g.valueToCode(b, 'STR', ORDER.NONE) || '""'}).charAt(${g.valueToCode(b, 'IDX', ORDER.NONE) || '0'}))`, ORDER.ATOMIC];
  fb['ck_text_substring'] = (b, g) => [`String(${g.valueToCode(b, 'STR', ORDER.NONE) || '""'}).substring(${g.valueToCode(b, 'FROM', ORDER.NONE) || '0'}, ${g.valueToCode(b, 'TO', ORDER.NONE) || '1'})`, ORDER.ATOMIC];
  fb['ck_text_index_of'] = (b, g) => [`String(${g.valueToCode(b, 'STR', ORDER.NONE) || '""'}).indexOf(String(${g.valueToCode(b, 'SUB', ORDER.NONE) || '""'}))`, ORDER.ATOMIC];
  fb['ck_text_starts_ends'] = (b, g) => {
    const s = `String(${g.valueToCode(b, 'STR', ORDER.NONE) || '""'})`;
    const sub = `String(${g.valueToCode(b, 'SUB', ORDER.NONE) || '""'})`;
    const m = b.getFieldValue('MODE');
    if (m === 'starts') return [`${s}.startsWith(${sub})`, ORDER.ATOMIC];
    if (m === 'ends') return [`${s}.endsWith(${sub})`, ORDER.ATOMIC];
    return [`(${s}.indexOf(${sub}) >= 0)`, ORDER.RELATIONAL];
  };
  fb['ck_text_replace'] = (b, g) => {
    g.addFunction('ckStrReplace', `String ckStrReplace(String s, const String& a, const String& b) {\n  s.replace(a, b);\n  return s;\n}`);
    return [`ckStrReplace(String(${g.valueToCode(b, 'STR', ORDER.NONE) || '""'}), String(${g.valueToCode(b, 'OLD', ORDER.NONE) || '""'}), String(${g.valueToCode(b, 'NEW', ORDER.NONE) || '""'}))`, ORDER.ATOMIC];
  };
  fb['ck_text_case_trim'] = (b, g) => {
    const op = b.getFieldValue('OP') || 'trim';
    const fn = op === 'upper' ? 'toUpperCase' : op === 'lower' ? 'toLowerCase' : 'trim';
    g.addFunction(`ckStr_${op}`, `String ckStr_${op}(String s) {\n  s.${fn}();\n  return s;\n}`);
    return [`ckStr_${op}(String(${g.valueToCode(b, 'STR', ORDER.NONE) || '""'}))`, ORDER.ATOMIC];
  };

  // --- Variables, Arrays & Procedures ---
  fb['ck_var_decl'] = (b, g) => {
    const ident = g.getVarName(b, 'VAR');
    const type = b.getFieldValue('TYPE') || 'long';
    const defVal = type === 'String' ? '""' : type === 'bool' ? 'false' : type === 'float' ? '0.0f' : '0';
    const val = g.valueToCode(b, 'VALUE', ORDER.ASSIGNMENT) || defVal;
    g.addGlobal(`var_explicit_${ident}`, `${type} ${ident} = ${val};`);
    return '';
  };
  fb['ck_array_decl'] = (b, g) => {
    const type = b.getFieldValue('TYPE') || 'int';
    const ident = sanitizeCppIdentifier(b.getFieldValue('NAME') || 'myList', 'arr');
    const len = Math.max(1, parseInt(b.getFieldValue('LEN'), 10) || 5);
    const init = String(b.getFieldValue('INIT') || '').trim();
    g.addGlobal(`arr_${ident}`, init ? `${type} ${ident}[${len}] = {${init}};` : `${type} ${ident}[${len}];`);
    return '';
  };
  fb['ck_array_get'] = (b, g) => {
    const ident = sanitizeCppIdentifier(b.getFieldValue('NAME') || 'myList', 'arr');
    const idx = g.valueToCode(b, 'IDX', ORDER.NONE) || '0';
    return [`${ident}[(int)(${idx})]`, ORDER.ATOMIC];
  };
  fb['ck_array_set'] = (b, g) => {
    const ident = sanitizeCppIdentifier(b.getFieldValue('NAME') || 'myList', 'arr');
    const idx = g.valueToCode(b, 'IDX', ORDER.NONE) || '0';
    const val = g.valueToCode(b, 'VAL', ORDER.ASSIGNMENT) || '0';
    return `${ident}[(int)(${idx})] = ${val};\n`;
  };
  fb['ck_array_len'] = (b) => {
    const ident = sanitizeCppIdentifier(b.getFieldValue('NAME') || 'myList', 'arr');
    return [`((int)(sizeof(${ident}) / sizeof(${ident}[0])))`, ORDER.ATOMIC];
  };
  fb['variables_get'] = (b, g) => [g.getVarName(b, 'VAR'), ORDER.ATOMIC];
  fb['variables_set'] = (b, g) => `${g.getVarName(b, 'VAR')} = ${g.valueToCode(b, 'VALUE', ORDER.ASSIGNMENT) || '0'};\n`;
  fb['math_change'] = (b, g) => `${g.getVarName(b, 'VAR')} += (${g.valueToCode(b, 'DELTA', ORDER.ASSIGNMENT) || '1'});\n`;

  fb['procedures_defnoreturn'] = (b, g) => {
    const fnName = sanitizeCppIdentifier(b.getFieldValue('NAME') || 'myTask', 'fn', g._fnNames);
    const args = (b.getVars ? b.getVars() : []).map((v) => `float ${sanitizeCppIdentifier(v, 'arg')}`);
    g.addFunction(`fn_${fnName}`, `void ${fnName}(${args.join(', ')}) {\n${g.statementToCode(b, 'STACK')}}`);
    return '';
  };
  fb['procedures_defreturn'] = (b, g) => {
    const fnName = sanitizeCppIdentifier(b.getFieldValue('NAME') || 'myCalc', 'fn', g._fnNames);
    const args = (b.getVars ? b.getVars() : []).map((v) => `float ${sanitizeCppIdentifier(v, 'arg')}`);
    const ret = g.valueToCode(b, 'RETURN', ORDER.NONE) || '0';
    g.addFunction(`fn_${fnName}`, `float ${fnName}(${args.join(', ')}) {\n${g.statementToCode(b, 'STACK')}  return ${ret};\n}`);
    return '';
  };
  fb['procedures_callnoreturn'] = (b, g) => {
    const fnName = sanitizeCppIdentifier(b.getFieldValue('NAME') || 'myTask', 'fn', g._fnNames);
    const args = [];
    for (let i = 0; i < ((b.arguments_ && b.arguments_.length) || 0); i++) args.push(g.valueToCode(b, 'ARG' + i, ORDER.NONE) || '0');
    return `${fnName}(${args.join(', ')});\n`;
  };
  fb['procedures_callreturn'] = (b, g) => {
    const fnName = sanitizeCppIdentifier(b.getFieldValue('NAME') || 'myCalc', 'fn', g._fnNames);
    const args = [];
    for (let i = 0; i < ((b.arguments_ && b.arguments_.length) || 0); i++) args.push(g.valueToCode(b, 'ARG' + i, ORDER.NONE) || '0');
    return [`${fnName}(${args.join(', ')})`, ORDER.ATOMIC];
  };
  fb['procedures_ifreturn'] = (b, g) => {
    const cond = g.valueToCode(b, 'CONDITION', ORDER.NONE) || 'false';
    return b.hasReturnValue_ ? `if (${cond}) {\n  return ${g.valueToCode(b, 'VALUE', ORDER.NONE) || '0'};\n}\n` : `if (${cond}) {\n  return;\n}\n`;
  };

  // Register all peripheral / sensor / actuator / display / storage / IoT generators
  registerPeripheralGenerators(gen, { ORDER, resolvePinExpr, pinIdSuffix, escapeCppString });
  moduleGenerators(gen, { ORDER, resolvePinExpr, pinIdSuffix });

  return gen;
}

// ==================== Dynamic Board-Aware Mixly Toolbox + Search ====================
const numShadow = (val) => ({ shadow: { type: 'math_number', fields: { NUM: val } } });
const txtShadow = (val) => ({ shadow: { type: 'text', fields: { TEXT: val } } });

function rawToolboxCategories(fqbn) {
  const p = getBoardProfile(fqbn);
  const core = [
    {
      kind: 'category',
      name: '输入/输出',
      colour: COLOUR_MAP.io,
      contents: [
        { kind: 'block', type: 'ck_digital_write', fields: { PIN: p.ledPin, STATE: 'HIGH' }, _kw: '数字 输出 点亮 熄灭 led high low digitalWrite' },
        { kind: 'block', type: 'ck_pin_toggle', fields: { PIN: p.ledPin }, _kw: '翻转 电平 toggle led' },
        { kind: 'block', type: 'ck_digital_read', fields: { PIN: p.digitalPins[1]?.[1] || p.ledPin }, _kw: '数字 输入 读取 按键 digitalRead' },
        { kind: 'block', type: 'ck_high_low', _kw: '高电平 低电平 high low' },
        { kind: 'block', type: 'ck_pin_mode', fields: { PIN: p.ledPin, MODE: 'OUTPUT' }, _kw: '引脚 模式 pinMode input output pullup' },
        { kind: 'block', type: 'ck_analog_read', fields: { PIN: p.analogPins[0]?.[1] || 'A0' }, _kw: '模拟 输入 adc analogRead' },
        { kind: 'block', type: 'ck_analog_write', fields: { PIN: p.pwmPins[0]?.[1] || p.ledPin }, inputs: { VAL: numShadow(128) }, _kw: 'pwm 模拟 输出 呼吸灯 analogWrite' },
        { kind: 'label', text: '── 中断 / 脉冲 / 移位 / 蜂鸣器 ──' },
        { kind: 'block', type: 'ck_attach_interrupt', fields: { PIN: p.digitalPins[1]?.[1] || p.ledPin }, _kw: '中断 外部中断 硬件中断 attachInterrupt isr' },
        { kind: 'block', type: 'ck_detach_interrupt', fields: { PIN: p.digitalPins[1]?.[1] || p.ledPin }, _kw: '取消中断 detachInterrupt' },
        { kind: 'block', type: 'ck_pulse_in', fields: { PIN: p.digitalPins[2]?.[1] || p.ledPin }, inputs: { TIMEOUT: numShadow(30000) }, _kw: '脉冲 pulseIn' },
        { kind: 'block', type: 'ck_shift_out', fields: { DATA: p.digitalPins[1]?.[1] || '2', CLK: p.digitalPins[2]?.[1] || '3' }, inputs: { VAL: numShadow(255) }, _kw: '移位 74hc595 shiftOut' },
        { kind: 'block', type: 'ck_shift_in', fields: { DATA: p.digitalPins[1]?.[1] || '2', CLK: p.digitalPins[2]?.[1] || '3' }, _kw: '移位 输入 shiftIn' },
        { kind: 'block', type: 'ck_tone', fields: { PIN: p.digitalPins[2]?.[1] || p.ledPin }, inputs: { FREQ: numShadow(523), DUR: numShadow(200) }, _kw: '蜂鸣器 发声 tone' },
        { kind: 'block', type: 'ck_no_tone', fields: { PIN: p.digitalPins[2]?.[1] || p.ledPin }, _kw: '停止 蜂鸣器 noTone' },
      ],
    },
    {
      kind: 'category',
      name: '控制',
      colour: COLOUR_MAP.control,
      contents: [
        { kind: 'block', type: 'ck_setup', _kw: '初始化 启动 setup' },
        { kind: 'block', type: 'ck_loop', _kw: '主循环 重复 loop' },
        { kind: 'block', type: 'ck_delay', fields: { UNIT: 's' }, inputs: { TIME: numShadow(1) }, _kw: '等待 延时 delay 秒 毫秒 微秒' },
        { kind: 'block', type: 'ck_every_ms', inputs: { MS: numShadow(1000) }, _kw: '定时 每隔 非阻塞 millis 计时器' },
        { kind: 'block', type: 'ck_millis', _kw: '运行时间 millis micros' },
        { kind: 'block', type: 'controls_if', _kw: '如果 判断 分支 if else' },
        { kind: 'block', type: 'ck_switch_case', inputs: { C1: numShadow(1), C2: numShadow(2), C3: numShadow(3) }, _kw: '多分支 匹配 switch case' },
        { kind: 'block', type: 'controls_repeat_ext', inputs: { TIMES: numShadow(5) }, _kw: '重复 循环 次数 repeat for' },
        { kind: 'block', type: 'controls_whileUntil', _kw: '当 直到 循环 while' },
        { kind: 'block', type: 'controls_for', inputs: { FROM: numShadow(0), TO: numShadow(10), BY: numShadow(1) }, _kw: '计数 循环 for' },
        { kind: 'block', type: 'controls_flow_statements', _kw: '跳出 继续 break continue' },
        { kind: 'block', type: 'ck_return', _kw: '返回 结束 return' },
        { kind: 'label', text: '── 注释 & 自定义 C++ 逃生舱 ──' },
        { kind: 'block', type: 'ck_comment', _kw: '注释 comment' },
        { kind: 'block', type: 'ck_raw_stmt', _kw: '自定义 c++ 代码 语句 raw' },
        { kind: 'block', type: 'ck_raw_expr', _kw: '自定义 c++ 表达式 raw' },
        { kind: 'block', type: 'ck_raw_top', _kw: '自定义 头文件 include 宏定义 全局' },
      ],
    },
    {
      kind: 'category',
      name: '数学与逻辑',
      colour: COLOUR_MAP.math,
      contents: [
        { kind: 'block', type: 'logic_compare', _kw: '比较 等于 大于 小于 compare' },
        { kind: 'block', type: 'logic_operation', _kw: '并且 或者 逻辑 and or' },
        { kind: 'block', type: 'logic_negate', _kw: '非 取反 not' },
        { kind: 'block', type: 'logic_boolean', _kw: '真 假 true false' },
        { kind: 'block', type: 'ck_ternary', inputs: { A: numShadow(1), B: numShadow(0) }, _kw: '三元 条件 运算 ternary' },
        { kind: 'label', text: '── 数学 / 映射 / 位运算 ──' },
        { kind: 'block', type: 'math_number', fields: { NUM: 0 }, _kw: '数字 常量 number' },
        { kind: 'block', type: 'math_arithmetic', inputs: { A: numShadow(1), B: numShadow(1) }, _kw: '加 减 乘 除 幂 算术' },
        { kind: 'block', type: 'math_single', inputs: { NUM: numShadow(9) }, _kw: '绝对值 平方根 abs sqrt log' },
        { kind: 'block', type: 'math_trig', inputs: { NUM: numShadow(45) }, _kw: '三角函数 sin cos tan' },
        { kind: 'block', type: 'math_round', inputs: { NUM: numShadow(3.14) }, _kw: '取整 四舍五入 round ceil floor' },
        { kind: 'block', type: 'math_modulo', inputs: { DIVIDEND: numShadow(10), DIVISOR: numShadow(3) }, _kw: '取余 模 mod' },
        { kind: 'block', type: 'math_constant', _kw: '圆周率 pi 常数' },
        { kind: 'block', type: 'ck_math_map', inputs: { VAL: numShadow(512), FROM_LOW: numShadow(0), FROM_HIGH: numShadow(p.isEsp32 ? 4095 : 1023), TO_LOW: numShadow(0), TO_HIGH: numShadow(255) }, _kw: '映射 map' },
        { kind: 'block', type: 'ck_math_constrain', inputs: { VAL: numShadow(150), LOW: numShadow(0), HIGH: numShadow(255) }, _kw: '限幅 约束 constrain' },
        { kind: 'block', type: 'ck_math_random', inputs: { MIN: numShadow(1), MAX: numShadow(100) }, _kw: '随机数 random' },
        { kind: 'block', type: 'ck_random_seed', inputs: { SEED: numShadow(0) }, _kw: '随机种子 randomSeed' },
        { kind: 'block', type: 'ck_math_minmax', inputs: { A: numShadow(10), B: numShadow(20) }, _kw: '最大值 最小值 max min' },
        { kind: 'block', type: 'ck_bitwise', inputs: { A: numShadow(1), B: numShadow(2) }, _kw: '位运算 按位 左移 右移 bitwise' },
        { kind: 'block', type: 'ck_bit_not', inputs: { VAL: numShadow(0) }, _kw: '按位取反' },
        { kind: 'block', type: 'ck_cast', inputs: { VAL: numShadow(3.14) }, _kw: '类型转换 强转 int float byte char' },
      ],
    },
    {
      kind: 'category',
      name: '文本',
      colour: COLOUR_MAP.text,
      contents: [
        { kind: 'block', type: 'text', fields: { TEXT: 'Hello CK!' }, _kw: '文本 字符串 string text' },
        { kind: 'block', type: 'ck_char_literal', _kw: '单字符 char' },
        { kind: 'block', type: 'ck_text_join', inputs: { A: txtShadow('值: '), B: numShadow(0) }, _kw: '拼接 文本 连接 concat' },
        { kind: 'block', type: 'ck_to_string', inputs: { VAL: numShadow(3.14) }, _kw: '转文本 小数 十六进制 二进制 hex bin String' },
        { kind: 'block', type: 'ck_to_number', inputs: { VAL: txtShadow('123') }, _kw: '文本转数字 toInt toFloat' },
        { kind: 'block', type: 'ck_text_length', inputs: { STR: txtShadow('Hello') }, _kw: '长度 length' },
        { kind: 'block', type: 'ck_text_char_at', inputs: { STR: txtShadow('Hello'), IDX: numShadow(0) }, _kw: '字符 charAt' },
        { kind: 'block', type: 'ck_text_substring', inputs: { STR: txtShadow('Hello'), FROM: numShadow(0), TO: numShadow(2) }, _kw: '截取 子串 substring' },
        { kind: 'block', type: 'ck_text_index_of', inputs: { STR: txtShadow('Hello'), SUB: txtShadow('e') }, _kw: '查找 indexOf' },
        { kind: 'block', type: 'ck_text_starts_ends', inputs: { STR: txtShadow('CMD:ON'), SUB: txtShadow('CMD:') }, _kw: '包含 开头 结尾 startsWith endsWith' },
        { kind: 'block', type: 'ck_text_replace', inputs: { STR: txtShadow('A-B'), OLD: txtShadow('-'), NEW: txtShadow('_') }, _kw: '替换 replace' },
        { kind: 'block', type: 'ck_text_case_trim', inputs: { STR: txtShadow('  hi  ') }, _kw: '大写 小写 去空格 trim upper lower' },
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
      name: '数组与声明',
      colour: COLOUR_MAP.variables,
      contents: [
        { kind: 'block', type: 'ck_var_decl', inputs: { VALUE: numShadow(0) }, _kw: '全局变量 定义 类型 int float String bool byte' },
        { kind: 'label', text: '── 数组 (Array) ──' },
        { kind: 'block', type: 'ck_array_decl', _kw: '数组 列表 定义 array list' },
        { kind: 'block', type: 'ck_array_get', inputs: { IDX: numShadow(0) }, _kw: '数组 读取 元素 array' },
        { kind: 'block', type: 'ck_array_set', inputs: { IDX: numShadow(0), VAL: numShadow(1) }, _kw: '数组 赋值 修改 array' },
        { kind: 'block', type: 'ck_array_len', _kw: '数组 长度 sizeof' },
      ],
    },
    {
      kind: 'category',
      name: '函数',
      colour: COLOUR_MAP.functions,
      custom: 'PROCEDURE',
    },
    { kind: 'sep' },
    ...buildPeripheralCategories(p),
  ];
  return core;
}

function stripSearchMeta(node) {
  if (!node || typeof node !== 'object') return node;
  const { _kw, ...rest } = node;
  if (Array.isArray(rest.contents)) {
    rest.contents = rest.contents.map(stripSearchMeta);
  }
  return rest;
}

export function buildToolbox(fqbn) {
  return {
    kind: 'categoryToolbox',
    contents: rawToolboxCategories(fqbn).map(stripSearchMeta),
  };
}

export function searchToolboxBlocks(fqbn, rawQuery) {
  const q = String(rawQuery || '').trim().toLowerCase();
  if (!q) return [];
  const profile = getBoardProfile(fqbn);
  const results = [];
  for (const cat of rawToolboxCategories(fqbn)) {
    if (!Array.isArray(cat.contents)) continue;
    const catName = String(cat.name || '').toLowerCase();
    for (const item of cat.contents) {
      if (item.kind !== 'block') continue;
      const hay = [catName, item.type, item._kw, keywords(moduleFor(item.type), profile)].join(' ');
      if (matches(hay, q)) {
        results.push(stripSearchMeta(item));
        if (results.length >= 24) return results;
      }
    }
  }
  return results;
}
