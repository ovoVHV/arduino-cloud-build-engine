// Board-aware pin maps & hardware capability profiles for CK Arduino Studio Blockly mode.
// Covers all 9 whitelisted boards (AVR Uno/Nano/Mega + ESP32/S2/S3/C3/C5/C6).

const AVR_UNO_DIGITAL = [
  ['板载灯 (LED_BUILTIN)', 'LED_BUILTIN'],
  ['D2', '2'], ['D3 (PWM)', '3'], ['D4', '4'], ['D5 (PWM)', '5'],
  ['D6 (PWM)', '6'], ['D7', '7'], ['D8', '8'], ['D9 (PWM)', '9'],
  ['D10 (PWM)', '10'], ['D11 (PWM)', '11'], ['D12', '12'], ['D13 (LED)', '13'],
  ['A0', 'A0'], ['A1', 'A1'], ['A2', 'A2'], ['A3', 'A3'], ['A4 (SDA)', 'A4'], ['A5 (SCL)', 'A5'],
];

const AVR_UNO_PWM = [
  ['D3 (PWM)', '3'], ['D5 (PWM)', '5'], ['D6 (PWM)', '6'],
  ['D9 (PWM)', '9'], ['D10 (PWM)', '10'], ['D11 (PWM)', '11'],
];

const AVR_UNO_ANALOG = [
  ['A0', 'A0'], ['A1', 'A1'], ['A2', 'A2'], ['A3', 'A3'], ['A4', 'A4'], ['A5', 'A5'],
];

const AVR_NANO_ANALOG = [
  ...AVR_UNO_ANALOG, ['A6', 'A6'], ['A7', 'A7'],
];

const AVR_MEGA_DIGITAL = [
  ['板载灯 (LED_BUILTIN)', 'LED_BUILTIN'],
  ['D2 (PWM)', '2'], ['D3 (PWM)', '3'], ['D4 (PWM)', '4'], ['D5 (PWM)', '5'],
  ['D6 (PWM)', '6'], ['D7 (PWM)', '7'], ['D8 (PWM)', '8'], ['D9 (PWM)', '9'],
  ['D10 (PWM)', '10'], ['D11 (PWM)', '11'], ['D12 (PWM)', '12'], ['D13 (LED/PWM)', '13'],
  ['D20 (SDA)', '20'], ['D21 (SCL)', '21'], ['D22', '22'], ['D24', '24'], ['D26', '26'],
  ['D28', '28'], ['D30', '30'], ['D32', '32'], ['D44 (PWM)', '44'], ['D45 (PWM)', '45'], ['D46 (PWM)', '46'],
];

const AVR_MEGA_PWM = [
  ['D2', '2'], ['D3', '3'], ['D4', '4'], ['D5', '5'], ['D6', '6'], ['D7', '7'],
  ['D8', '8'], ['D9', '9'], ['D10', '10'], ['D11', '11'], ['D12', '12'], ['D13', '13'],
];

const AVR_MEGA_ANALOG = [
  ['A0', 'A0'], ['A1', 'A1'], ['A2', 'A2'], ['A3', 'A3'],
  ['A4', 'A4'], ['A5', 'A5'], ['A6', 'A6'], ['A7', 'A7'],
  ['A8', 'A8'], ['A9', 'A9'], ['A10', 'A10'], ['A11', 'A11'],
];

const ESP32_CLASSIC_IO = [
  ['GPIO 2 (板载灯)', '2'],
  ['GPIO 4', '4'], ['GPIO 5', '5'], ['GPIO 12', '12'], ['GPIO 13', '13'],
  ['GPIO 14', '14'], ['GPIO 15', '15'], ['GPIO 16 (RX2)', '16'], ['GPIO 17 (TX2)', '17'],
  ['GPIO 18', '18'], ['GPIO 19', '19'], ['GPIO 21 (SDA)', '21'], ['GPIO 22 (SCL)', '22'],
  ['GPIO 23', '23'], ['GPIO 25', '25'], ['GPIO 26', '26'], ['GPIO 27', '27'],
  ['GPIO 32', '32'], ['GPIO 33', '33'],
];

const ESP32_CLASSIC_ANALOG = [
  ['GPIO 32 (ADC1)', '32'], ['GPIO 33 (ADC1)', '33'], ['GPIO 34 (ADC1)', '34'],
  ['GPIO 35 (ADC1)', '35'], ['GPIO 36 (VP)', '36'], ['GPIO 39 (VN)', '39'],
];

const ESP32_S3_DIGITAL = [
  ['GPIO 48 (板载RGB)', '48'],
  ['GPIO 2', '2'], ['GPIO 4', '4'], ['GPIO 5', '5'], ['GPIO 6', '6'], ['GPIO 7', '7'],
  ['GPIO 8 (SDA)', '8'], ['GPIO 9 (SCL)', '9'], ['GPIO 10', '10'], ['GPIO 11', '11'],
  ['GPIO 12', '12'], ['GPIO 13', '13'], ['GPIO 14', '14'], ['GPIO 15', '15'],
  ['GPIO 16', '16'], ['GPIO 17', '17'], ['GPIO 18', '18'], ['GPIO 21', '21'],
  ['GPIO 38', '38'], ['GPIO 47', '47'],
];

const ESP32_S3_ANALOG = [
  ['GPIO 1 (ADC1)', '1'], ['GPIO 2 (ADC1)', '2'], ['GPIO 4 (ADC1)', '4'],
  ['GPIO 5 (ADC1)', '5'], ['GPIO 6 (ADC1)', '6'], ['GPIO 7 (ADC1)', '7'],
  ['GPIO 8 (ADC1)', '8'], ['GPIO 9 (ADC1)', '9'], ['GPIO 10 (ADC1)', '10'],
];

const ESP32_S2_DIGITAL = [
  ['GPIO 15 (板载灯)', '15'],
  ['GPIO 2', '2'], ['GPIO 3', '3'], ['GPIO 4', '4'], ['GPIO 5', '5'], ['GPIO 6', '6'],
  ['GPIO 7', '7'], ['GPIO 8 (SDA)', '8'], ['GPIO 9 (SCL)', '9'], ['GPIO 10', '10'],
  ['GPIO 11', '11'], ['GPIO 12', '12'], ['GPIO 13', '13'], ['GPIO 14', '14'],
  ['GPIO 16', '16'], ['GPIO 17', '17'], ['GPIO 18', '18'], ['GPIO 21', '21'],
  ['GPIO 33', '33'], ['GPIO 34', '34'], ['GPIO 35', '35'],
];

const ESP32_S2_ANALOG = [
  ['GPIO 1 (ADC1)', '1'], ['GPIO 2 (ADC1)', '2'], ['GPIO 3 (ADC1)', '3'],
  ['GPIO 4 (ADC1)', '4'], ['GPIO 5 (ADC1)', '5'], ['GPIO 6 (ADC1)', '6'],
  ['GPIO 7 (ADC1)', '7'], ['GPIO 8 (ADC1)', '8'], ['GPIO 9 (ADC1)', '9'], ['GPIO 10 (ADC1)', '10'],
];

const ESP32_C3_DIGITAL = [
  ['GPIO 8 (板载灯/SDA)', '8'],
  ['GPIO 2', '2'], ['GPIO 0', '0'], ['GPIO 1', '1'], ['GPIO 3', '3'], ['GPIO 4', '4'],
  ['GPIO 5', '5'], ['GPIO 6', '6'], ['GPIO 7', '7'], ['GPIO 9 (SCL)', '9'],
  ['GPIO 10', '10'], ['GPIO 20 (RX)', '20'], ['GPIO 21 (TX)', '21'],
];

const ESP32_C3_ANALOG = [
  ['GPIO 0 (ADC1)', '0'], ['GPIO 1 (ADC1)', '1'], ['GPIO 2 (ADC1)', '2'],
  ['GPIO 3 (ADC1)', '3'], ['GPIO 4 (ADC1)', '4'],
];

const ESP32_C6_DIGITAL = [
  ['GPIO 8 (板载RGB)', '8'],
  ['GPIO 2', '2'], ['GPIO 0', '0'], ['GPIO 1', '1'], ['GPIO 3', '3'], ['GPIO 4', '4'],
  ['GPIO 5', '5'], ['GPIO 6 (SDA)', '6'], ['GPIO 7 (SCL)', '7'],
  ['GPIO 10', '10'], ['GPIO 11', '11'], ['GPIO 15', '15'],
  ['GPIO 18', '18'], ['GPIO 19', '19'], ['GPIO 20', '20'], ['GPIO 21', '21'],
  ['GPIO 22', '22'], ['GPIO 23', '23'],
];

const ESP32_C6_ANALOG = [
  ['GPIO 0 (ADC1)', '0'], ['GPIO 1 (ADC1)', '1'], ['GPIO 2 (ADC1)', '2'],
  ['GPIO 3 (ADC1)', '3'], ['GPIO 4 (ADC1)', '4'], ['GPIO 5 (ADC1)', '5'], ['GPIO 6 (ADC1)', '6'],
];

const PROFILES = {
  'arduino:avr:uno': {
    label: 'Arduino Uno',
    family: 'avr',
    isEsp32: false,
    hasWiFi: false,
    ledPin: 'LED_BUILTIN',
    defaultRgbPin: '6',
    defaultServoPin: '9',
    defaultDhtPin: '4',
    defaultTrigPin: '7',
    defaultEchoPin: '8',
    defaultMp3Rx: '10',
    defaultMp3Tx: '11',
    servoHeader: 'Servo.h',
    i2cHint: 'SDA=A4, SCL=A5',
    digitalPins: AVR_UNO_DIGITAL,
    pwmPins: AVR_UNO_PWM,
    analogPins: AVR_UNO_ANALOG,
  },
  'arduino:avr:nano': {
    label: 'Arduino Nano',
    family: 'avr',
    isEsp32: false,
    hasWiFi: false,
    ledPin: 'LED_BUILTIN',
    defaultRgbPin: '6',
    defaultServoPin: '9',
    defaultDhtPin: '4',
    defaultTrigPin: '7',
    defaultEchoPin: '8',
    defaultMp3Rx: '10',
    defaultMp3Tx: '11',
    servoHeader: 'Servo.h',
    i2cHint: 'SDA=A4, SCL=A5',
    digitalPins: AVR_UNO_DIGITAL,
    pwmPins: AVR_UNO_PWM,
    analogPins: AVR_NANO_ANALOG,
  },
  'arduino:avr:mega': {
    label: 'Arduino Mega 2560',
    family: 'avr',
    isEsp32: false,
    hasWiFi: false,
    ledPin: 'LED_BUILTIN',
    defaultRgbPin: '6',
    defaultServoPin: '9',
    defaultDhtPin: '4',
    defaultTrigPin: '7',
    defaultEchoPin: '8',
    defaultMp3Rx: '10',
    defaultMp3Tx: '11',
    servoHeader: 'Servo.h',
    i2cHint: 'SDA=20, SCL=21',
    digitalPins: AVR_MEGA_DIGITAL,
    pwmPins: AVR_MEGA_PWM,
    analogPins: AVR_MEGA_ANALOG,
  },
  'esp32:esp32:esp32': {
    label: 'ESP32',
    family: 'esp32',
    isEsp32: true,
    hasWiFi: true,
    ledPin: '2',
    defaultRgbPin: '4',
    defaultServoPin: '13',
    defaultDhtPin: '4',
    defaultTrigPin: '5',
    defaultEchoPin: '18',
    defaultMp3Rx: '16',
    defaultMp3Tx: '17',
    servoHeader: 'ESP32Servo.h',
    i2cHint: 'SDA=21, SCL=22',
    // Classic GPIO34-39 are input-only and have no internal pull resistors.
    digitalPins: [...ESP32_CLASSIC_IO, ['GPIO 34 (仅输入)', '34'], ['GPIO 35 (仅输入)', '35']],
    outputPins: ESP32_CLASSIC_IO,
    pullupPins: ESP32_CLASSIC_IO,
    pwmPins: ESP32_CLASSIC_IO,
    analogPins: ESP32_CLASSIC_ANALOG,
  },
  'esp32:esp32:esp32s3': {
    label: 'ESP32-S3',
    family: 'esp32',
    isEsp32: true,
    hasWiFi: true,
    ledPin: '2',
    defaultRgbPin: '48',
    defaultServoPin: '13',
    defaultDhtPin: '4',
    defaultTrigPin: '5',
    defaultEchoPin: '6',
    defaultMp3Rx: '17',
    defaultMp3Tx: '18',
    servoHeader: 'ESP32Servo.h',
    i2cHint: 'SDA=8, SCL=9',
    digitalPins: ESP32_S3_DIGITAL,
    pwmPins: ESP32_S3_DIGITAL,
    analogPins: ESP32_S3_ANALOG,
  },
  'esp32:esp32:esp32s2': {
    label: 'ESP32-S2',
    family: 'esp32',
    isEsp32: true,
    hasWiFi: true,
    ledPin: '15',
    defaultRgbPin: '18',
    defaultServoPin: '13',
    defaultDhtPin: '4',
    defaultTrigPin: '5',
    defaultEchoPin: '6',
    defaultMp3Rx: '17',
    defaultMp3Tx: '18',
    servoHeader: 'ESP32Servo.h',
    i2cHint: 'SDA=8, SCL=9',
    digitalPins: ESP32_S2_DIGITAL,
    pwmPins: ESP32_S2_DIGITAL,
    analogPins: ESP32_S2_ANALOG,
  },
  'esp32:esp32:esp32c3': {
    label: 'ESP32-C3',
    family: 'esp32',
    isEsp32: true,
    hasWiFi: true,
    ledPin: '8',
    defaultRgbPin: '8',
    defaultServoPin: '5',
    defaultDhtPin: '4',
    defaultTrigPin: '6',
    defaultEchoPin: '7',
    defaultMp3Rx: '20',
    defaultMp3Tx: '21',
    servoHeader: 'ESP32Servo.h',
    i2cHint: 'SDA=8, SCL=9',
    digitalPins: ESP32_C3_DIGITAL,
    pwmPins: ESP32_C3_DIGITAL,
    analogPins: ESP32_C3_ANALOG,
  },
  'esp32:esp32:esp32c6': {
    label: 'ESP32-C6',
    family: 'esp32',
    isEsp32: true,
    hasWiFi: true,
    ledPin: '8',
    defaultRgbPin: '8',
    defaultServoPin: '5',
    defaultDhtPin: '4',
    defaultTrigPin: '6',
    defaultEchoPin: '7',
    defaultMp3Rx: '18',
    defaultMp3Tx: '19',
    servoHeader: 'ESP32Servo.h',
    i2cHint: 'SDA=6, SCL=7',
    digitalPins: ESP32_C6_DIGITAL,
    pwmPins: ESP32_C6_DIGITAL,
    analogPins: ESP32_C6_ANALOG,
  },
  'esp32:esp32:esp32c5': {
    label: 'ESP32-C5',
    family: 'esp32',
    isEsp32: true,
    hasWiFi: true,
    ledPin: '8',
    defaultRgbPin: '8',
    defaultServoPin: '5',
    defaultDhtPin: '4',
    defaultTrigPin: '6',
    defaultEchoPin: '7',
    defaultMp3Rx: '18',
    defaultMp3Tx: '19',
    servoHeader: 'ESP32Servo.h',
    i2cHint: 'SDA=6, SCL=7',
    digitalPins: ESP32_C6_DIGITAL,
    pwmPins: ESP32_C6_DIGITAL,
    analogPins: ESP32_C6_ANALOG,
  },
};

export function supportsBlocks(fqbn) {
  return typeof fqbn === 'string' && Object.hasOwn(PROFILES, fqbn);
}

// A pin profile alone does not mean this deployment can compile its blocks.
export function blocksSupport(board, preferred = '') {
  if (!supportsBlocks(board?.base_fqbn)) return { reason: '当前开发板暂不支持积木编程' };
  if (!PROFILES[board.base_fqbn].isEsp32) return { reason: '', coreVersion: '' };

  const versions = Array.isArray(board.core_versions)
    ? board.core_versions.map(c => c?.version)
    : [board.default_core_version];
  const compatible = versions.filter(v => typeof v === 'string' && v.startsWith('3.'));
  const coreVersion = compatible.includes(preferred) ? preferred : compatible[0];
  if (!coreVersion) return { reason: '当前环境不支持 ESP32 积木模式，需要安装 Core 3.x。可继续使用代码模式。' };
  return { reason: '', coreVersion };
}

export function getBoardProfile(fqbn) {
  const key = String(fqbn || '').split(':').slice(0, 3).join(':');
  if (!supportsBlocks(key)) throw new RangeError('当前开发板没有积木引脚配置');
  return PROFILES[key];
}

export const UNRESOLVED_PIN = 'CK_PIN_REQUIRED';

function boardPins(fqbn, kind) {
  const p = getBoardProfile(fqbn);
  switch (kind) {
    case 'digital':
    case 'input': return p.digitalPins;
    case 'output': return p.outputPins ?? p.digitalPins;
    case 'pullup': return p.pullupPins ?? p.digitalPins;
    case 'pwm': return p.pwmPins;
    case 'analog': return p.analogPins;
    default: throw new RangeError('未知的引脚用途');
  }
}

export function supportsPin(fqbn, kind, value) {
  return boardPins(fqbn, kind).some(([, pin]) => pin === value);
}

export function getPinOptionsForBoard(fqbn, kind = 'digital', currentValue = '') {
  const opts = boardPins(fqbn, kind).map(([label, val]) => [label, val]);
  const cur = String(currentValue ?? '').trim();
  if (cur && !opts.some(([, v]) => v === cur)) {
    opts.unshift([cur === UNRESOLVED_PIN ? '无法恢复，请重选' : `${cur} (待重选)`, cur]);
  }
  return opts;
}
