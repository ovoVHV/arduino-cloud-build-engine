import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

import { blocksSupport, getBoardProfile, getPinOptionsForBoard, supportsBlocks } from './static/blocks-boards.mjs';
import { createArduinoGenerator, buildToolbox, checkWorkspacePins, refreshPinFields, searchToolboxBlocks, sanitizeCppIdentifier } from './static/blocks-arduino.mjs';
import { BLOCK_TEMPLATES, createStarterWorkspace } from './static/blocks-templates.mjs';
import { boardModules, keywords, matches } from './static/blocks-catalog.mjs';
import { sensors } from './static/blocks-modules.mjs';

const require = createRequire(import.meta.url);
const Blockly = require('./static/blockly/blockly_compressed.js');
require('./static/blockly/blocks_compressed.js');
const zhHans = require('./static/blockly/zh-hans.js');
Blockly.setLocale(zhHans);

function generateFromJson(wsJson, fqbn) {
  const gen = createArduinoGenerator(Blockly, () => fqbn);
  const ws = new Blockly.Workspace();
  Blockly.Events.disable();
  try {
    Blockly.serialization.workspaces.load(wsJson, ws);
    refreshPinFields(ws, { restoring: true });
    return gen.workspaceToCode(ws);
  } finally {
    ws.dispose();
    Blockly.Events.enable();
  }
}

test('blocks use explicit profiles and never borrow Uno or S3 pins', () => {
  for (const id of ['arduino:avr:micro', 'arduino:avr:pro', 'esp32:esp32:XIAO_ESP32C3',
    'esp32:esp32:esp32cam', 'esp32:esp32:future', 'esp8266:esp8266:d1_mini',
    'arduino:mbed_rp2040:pico', 'STMicroelectronics:stm32:GenF1', 'constructor', '']) {
    assert.equal(supportsBlocks(id), false);
    assert.throws(() => getBoardProfile(id), RangeError);
    assert.throws(() => createStarterWorkspace(id), RangeError);
  }
  assert.equal(getBoardProfile('arduino:avr:nano:cpu=atmega328old').label, 'Arduino Nano');
  assert(BLOCK_TEMPLATES.every(t => !t.fqbn || supportsBlocks(t.fqbn)));
});

test('ESP32 blocks only select installed Core 3.x versions, independently of the code default', () => {
  const board = { base_fqbn: 'esp32:esp32:esp32s3', default_core_version: '4.0.0' };
  for (const core_versions of [undefined, [], [{ version: '4.0.0' }]]) {
    const support = blocksSupport({ ...board, core_versions }, '3.3.13');
    assert.match(support.reason, /当前环境不支持 ESP32 积木模式.*Core 3\.x/);
    assert.equal(support.coreVersion, undefined);
  }
  const v3 = { version: '3.3.13' };
  const dual = { ...board, core_versions: [{ version: '4.0.0' }, v3] };
  assert.deepEqual(blocksSupport(dual, '4.0.0'), { reason: '', coreVersion: v3.version });
  assert.equal(blocksSupport({ ...board, core_versions: [v3] }).coreVersion, v3.version);
  assert.equal(blocksSupport({ ...board, default_core_version: v3.version }).coreVersion, v3.version);
  assert.equal(blocksSupport({ ...board, core_versions: [v3, { version: '3.3.10' }] }, '3.3.10').coreVersion, '3.3.10');
  assert.equal(blocksSupport({ base_fqbn: 'arduino:avr:nano' }).reason, '');
  assert(blocksSupport({ ...dual, base_fqbn: 'esp32:esp32:esp32cam' }).reason);
});

test('board profiles adapt pins, servo headers, toolbox IoT visibility, and instant keyword search', () => {
  const uno = getBoardProfile('arduino:avr:uno');
  assert.equal(uno.isEsp32, false);
  assert.equal(uno.servoHeader, 'Servo.h');
  assert.equal(buildToolbox('arduino:avr:uno').contents.some((c) => c.name === 'ESP32 物联网'), false);

  const s3 = getBoardProfile('esp32:esp32:esp32s3');
  assert.equal(s3.isEsp32, true);
  assert.equal(s3.servoHeader, 'ESP32Servo.h');
  assert.equal(buildToolbox('esp32:esp32:esp32s3').contents.some((c) => c.name === 'ESP32 物联网'), true);

  // Instant search finds Mixly blocks cleanly and respects board capabilities
  assert.ok(searchToolboxBlocks('arduino:avr:uno', '舵机').length >= 2);
  assert.ok(searchToolboxBlocks('arduino:avr:uno', '红外').length >= 4);
  assert.ok(searchToolboxBlocks('arduino:avr:uno', '小车').some((b) => b.type === 'ck_car_move'));
  assert.equal(searchToolboxBlocks('arduino:avr:uno', 'mqtt').length, 0);
  assert.ok(searchToolboxBlocks('esp32:esp32:esp32s3', 'mqtt').length >= 3);
  assert.ok(searchToolboxBlocks('esp32:esp32:esp32s3', 'espnow').length >= 6);
  assert.equal(searchToolboxBlocks('arduino:avr:uno', 'espnow').length, 0);
  assert.ok(searchToolboxBlocks('esp32:esp32:esp32s3', '中断').some((b) => b.type === 'ck_attach_interrupt'));

  const opts = getPinOptionsForBoard('esp32:esp32:esp32c3', 'digital', '48');
  assert.equal(opts[0][1], '48');
});

test('classic ESP32 input-only pins are not offered for driving or internal pull-ups', () => {
  const pins = (kind, board = 'esp32') => getPinOptionsForBoard('esp32:esp32:' + board, kind).map(([, v]) => v);
  for (const kind of ['output', 'pullup', 'pwm']) {
    assert.ok(pins(kind).includes('33'));
    for (const pin of ['34', '35', '36', '37', '38', '39']) assert.ok(!pins(kind).includes(pin));
    assert.ok(pins(kind, 'esp32s2').includes('34'), 'do not apply the classic restriction to S2');
  }
  for (const pin of ['34', '35']) assert.ok(pins('input').includes(pin));
  for (const pin of ['34', '35', '36', '39']) assert.ok(pins('analog').includes(pin));
});

test('classic ESP32 checks each pin direction and the actual mode generated by the block', () => {
  const board = 'esp32:esp32:esp32';
  createArduinoGenerator(Blockly, () => board);
  const ws = new Blockly.Workspace();
  Blockly.Events.disable();
  try {
    const check = (type, fields, conflict) => {
      Blockly.serialization.workspaces.load({ blocks: { languageVersion: 0, blocks: [{ type, fields }] } }, ws);
      refreshPinFields(ws, { restoring: true });
      const issue = checkWorkspacePins(ws, board);
      const label = type + JSON.stringify(fields);
      if (conflict) assert.match(issue, /仅输入，无内部上拉/, label);
      else assert.equal(issue, '', label);
      const [block] = ws.getBlocksByType(type);
      for (const [name, value] of Object.entries(fields)) assert.equal(block.getFieldValue(name), value, label);
    };
    for (const PIN of ['34', '35']) {
      for (const type of ['ck_digital_write', 'ck_pin_toggle', 'ck_analog_write', 'ck_relay_set',
        'ck_dht_read', 'ck_ds18b20_read', 'ck_tone']) check(type, { PIN }, true);
      for (const type of ['ck_analog_read', 'ck_pulse_in', 'ck_ir_recv_init']) check(type, { PIN }, false);
      for (const type of ['ck_pin_mode', 'ck_digital_read']) {
        check(type, { PIN, MODE: 'INPUT' }, false);
        check(type, { PIN, MODE: 'INPUT_PULLUP' }, true);
      }
      check('ck_pin_mode', { PIN, MODE: 'OUTPUT' }, true);
      check('ck_button_pressed', { PIN, TRIG: 'high' }, false);
      check('ck_button_pressed', { PIN, TRIG: 'low' }, true);
      check('ck_attach_interrupt', { PIN, MODE: 'RISING' }, false);
      check('ck_attach_interrupt', { PIN, MODE: 'FALLING' }, true);
      for (const [type, input, output] of [
        ['ck_uart2_init', 'RX', 'TX'], ['ck_dfplayer_init', 'RX', 'TX'],
        ['ck_ultrasonic_cm', 'ECHO', 'TRIG'], ['ck_shift_in', 'DATA', 'CLK'], ['ck_hx711_init', 'DOUT', 'SCK'],
      ]) {
        check(type, { [input]: PIN, [output]: '2' }, false);
        check(type, { [input]: '2', [output]: PIN }, true);
      }
    }
  } finally {
    ws.dispose();
    Blockly.Events.enable();
  }
});

test('changing boards never rewires blink pins after save and reload', () => {
  for (const [from, to, pin, conflict] of [
    ['esp32c3', 'esp32', '8', true], ['esp32s2', 'esp32c3', '15', true],
    ['esp32s3', 'esp32c3', '17', true], ['esp32s3', 'esp32c3', '2', false],
  ]) {
    let board = 'esp32:esp32:' + from;
    const gen = createArduinoGenerator(Blockly, () => board);
    const ws = new Blockly.Workspace();
    Blockly.Events.disable();
    try {
      Blockly.serialization.workspaces.load(createStarterWorkspace(board), ws);
      const low = () => ws.getBlocksByType('ck_digital_write').find(b => b.getFieldValue('STATE') === 'LOW');
      low().setFieldValue(pin, 'PIN');
      board = 'esp32:esp32:' + to;
      refreshPinFields(ws);
      assert.equal(!!checkWorkspacePins(ws, board), conflict);
      const before = gen.workspaceToCode(ws);
      assert.ok(before.includes(`digitalWrite(${pin}, LOW);`));
      const saved = Blockly.serialization.workspaces.save(ws);
      Blockly.serialization.workspaces.load(saved, ws);
      refreshPinFields(ws, { restoring: true });
      assert.equal(low().getFieldValue('PIN'), pin);
      assert.equal(gen.workspaceToCode(ws), before);
      assert.equal(!!checkWorkspacePins(ws, board), conflict);
      board = 'esp32:esp32:' + from;
      refreshPinFields(ws);
      assert.equal(checkWorkspacePins(ws, board), '');
    } finally {
      ws.dispose();
      Blockly.Events.enable();
    }
  }
});

test('pin fields keep their pin kind, not just their field name, through serialization', () => {
  const board = 'arduino:avr:uno';
  createArduinoGenerator(Blockly, () => board);
  const ws = new Blockly.Workspace();
  const blocks = [
    { type: 'ck_digital_write', fields: { PIN: '4' } },
    { type: 'ck_analog_write', fields: { PIN: '4' } },
    { type: 'ck_analog_read', fields: { PIN: 'A7' } },
    { type: 'ck_ultrasonic_cm', fields: { TRIG: '17', ECHO: '0' } },
    { type: 'ck_uart2_init', fields: { RX: '20', TX: '21' } },
    { type: 'ck_car_move', fields: { L1: '5', L2: '6', R1: '12', R2: '9' } },
  ];
  Blockly.Events.disable();
  try {
    Blockly.serialization.workspaces.load({ blocks: { languageVersion: 0, blocks } }, ws);
    Blockly.serialization.workspaces.load(Blockly.serialization.workspaces.save(ws), ws);
    for (const { type, fields } of blocks) {
      const [block] = ws.getBlocksByType(type);
      for (const [name, pin] of Object.entries(fields)) assert.equal(block.getFieldValue(name), pin);
    }
    const issue = checkWorkspacePins(ws, board);
    assert.match(issue, /不支持/);
    for (const { type } of blocks.slice(1)) {
      const [block] = ws.getBlocksByType(type);
      assert.match(checkWorkspacePins({ getAllBlocks: () => [block] }, board), /不支持/, type);
    }
    const field = ws.getBlocksByType('ck_analog_read')[0].getField('PIN');
    field.loadState('not a pin');
    assert.match(checkWorkspacePins(ws, board), /无法恢复/);
    assert.equal(field.getValue(), 'CK_PIN_REQUIRED');
    Blockly.serialization.workspaces.load({ blocks: { languageVersion: 0, blocks: [
      { type: 'ck_uart2_init', fields: { TX: '11' } },
    ] } }, ws);
    refreshPinFields(ws, { restoring: true });
    const [serial] = ws.getBlocksByType('ck_uart2_init');
    assert.equal(serial.getFieldValue('RX'), 'CK_PIN_REQUIRED');
    assert.equal(serial.getFieldValue('TX'), '11');
    assert.match(checkWorkspacePins(ws, board), /无法恢复/);
  } finally {
    ws.dispose();
    Blockly.Events.enable();
  }
});

test('module library uses the active board, including library header searches', () => {
  for (const board of ['arduino:avr:uno', 'esp32:esp32:esp32s3']) {
    const profile = getBoardProfile(board);
    const modules = boardModules(buildToolbox(board));
    for (const query of ['ESP32Servo.h', 'Preferences.h', 'HardwareSerial.h', 'SoftwareSerial.h', 'EEPROM.h']) {
      const available = ['SoftwareSerial.h', 'EEPROM.h'].includes(query) !== profile.isEsp32;
      assert.equal(modules.some(m => matches(keywords(m, profile), query)), available, board + query);
      assert.equal(searchToolboxBlocks(board, query).length > 0, available, board + query);
    }
    const ids = modules.map(m => m.id);
    assert.equal(new Set(ids).size, ids.length);
    assert.equal(ids.includes('mqtt_'), board.startsWith('esp32:'));
    assert.equal(ids.includes('espnow_'), board.startsWith('esp32:'));
    if (board.startsWith('esp32:')) assert.equal(ids.length, 47);
    for (const item of modules) {
      assert(item.blocks.length && item.blocks.every(b => Blockly.Blocks[b.type]), item.name);
    }
    for (const [query, type] of [
      ['Adafruit_INA219.h', 'ck_ina219_read'], ['Adafruit_ADS1X15.h', 'ck_ads1115_read'],
      ['U8x8lib.h', 'ck_u8x8_line'], ['SH1106', 'ck_oled_init'], ['FastLED.h', 'ck_fastled_strip'],
      ['SimpleKalmanFilter.h', 'ck_kalman'], ['SHT31 温湿度', 'ck_sht31_read'],
    ]) {
      assert(modules.some(m => matches(keywords(m, profile), query) && m.blocks.some(b => b.type === type)), query);
      assert(searchToolboxBlocks(board, query).some(b => b.type === type), query);
    }
  }
});

test('module examples keep pins, headers and generated code on all nine board profiles', () => {
  const examples = BLOCK_TEMPLATES.filter(t => t.id.startsWith('lab_'));
  assert.equal(examples.length, 12);
  const headers = new Map(sensors.map(s => [s.type, (s.header || s.driver) + '.h']));
  headers.set('ck_fastled_strip', 'FastLED.h');
  headers.set('ck_kalman', 'SimpleKalmanFilter.h');
  headers.set('ck_oled_init', 'Adafruit_SH110X.h');
  headers.set('ck_u8x8_line', 'U8x8lib.h');
  for (const board of [
    ...['uno', 'nano', 'mega'].map(id => 'arduino:avr:' + id),
    ...['esp32', 'esp32s2', 'esp32s3', 'esp32c3', 'esp32c5', 'esp32c6'].map(id => 'esp32:esp32:' + id),
  ]) {
    const gen = createArduinoGenerator(Blockly, () => board);
    const ws = new Blockly.Workspace();
    Blockly.Events.disable();
    try {
      for (const example of examples) {
        const id = example.id.slice(4), context = board + ' ' + id;
        Blockly.serialization.workspaces.load(example.buildWorkspace(board), ws);
        refreshPinFields(ws, { restoring: true });
        assert.equal(checkWorkspacePins(ws, board), '', context);
        const code = gen.workspaceToCode(ws);
        assert.equal(code.split('#include <' + headers.get(id) + '>').length, 2, context);
        assert.doesNotMatch(code, /#error|CK_PIN_REQUIRED|undefined/, context);
        const saved = Blockly.serialization.workspaces.save(ws);
        Blockly.serialization.workspaces.load(saved, ws);
        refreshPinFields(ws, { restoring: true });
        assert.equal(checkWorkspacePins(ws, board), '', context);
        assert.equal(gen.workspaceToCode(ws), code, context);
      }
    } finally {
      ws.dispose();
      Blockly.Events.enable();
    }
  }
});

function loopWith(...statements) {
  const DO = statements.reduceRight((next, b) => ({ block: next ? { ...b, next } : b }), null);
  return { blocks: { languageVersion: 0, blocks: [{ type: 'ck_loop', inputs: { DO } }] } };
}

test('drivers are initialized once per address and filters keep independent state', () => {
  const read = (type, fields) => ({ type: 'ck_serial_print', inputs: { TEXT: { block: { type, fields } } } });
  const code = generateFromJson(loopWith(
    read('ck_sht31_read', { ADDR: '0x44' }), read('ck_sht31_read', { ADDR: '0x44', METRIC: '1' }),
    read('ck_sht31_read', { ADDR: '0x45' }), read('ck_kalman'), read('ck_kalman'),
  ), 'arduino:avr:uno');
  assert.equal(code.split('.begin(0x44)').length, 2);
  assert.equal(code.split('.begin(0x45)').length, 2);
  assert.match(code, /Ready \? .*readHumidity\(\) : NAN/);
  assert.match(code, /SimpleKalmanFilter ckKalman1/);
  assert.match(code, /SimpleKalmanFilter ckKalman2/);
});

test('legacy OLED defaults to SSD1306; incompatible displays cannot be silently combined', () => {
  const board = 'arduino:avr:uno';
  const old = { type: 'ck_oled_init', fields: { ADDR: '0x3C' } };
  const next = { type: 'ck_oled_init', fields: { DRIVER: 'SH1106' } };
  assert.match(generateFromJson(loopWith(old), board), /Adafruit_SSD1306\.h/);
  assert.match(generateFromJson(loopWith(next), board), /SH110X_WHITE/);
  assert.match(generateFromJson(loopWith(old, next), board), /#error .*图形屏/);
  const text = { type: 'ck_u8x8_line', fields: { ADDR: '0x3C' } };
  assert.match(generateFromJson(loopWith(old, text), board), /#error .*I2C/);
  assert.doesNotMatch(generateFromJson(loopWith(old, { ...text, fields: { ADDR: '0x3D' } }), board), /#error/);
});

test('FastLED sizes one buffer per pin and clears stale trailing pixels', () => {
  const strip = (COUNT, FX) => ({ type: 'ck_fastled_strip', fields: { PIN: '6', COUNT, FX } });
  const code = generateFromJson(loopWith(strip(4, 'solid'), strip(8, 'rainbow'), strip(6, 'off')), 'arduino:avr:uno');
  assert.equal(code.split('FastLED.addLeds').length, 2);
  assert.match(code, /CRGB ckStrip\w+\[8\]/);
  assert.match(code, /fill_solid\(.+ \+ 4, 4, CRGB::Black\)/);
  assert.match(code, /fill_rainbow/);
  assert.match(code, /CHSV\(/);
});

test('sanitizeCppIdentifier handles Chinese names, reserved words, and uniqueness', () => {
  const used = new Map();
  const a = sanitizeCppIdentifier('温度', 'var', used);
  const b = sanitizeCppIdentifier('湿度', 'var', used);
  const c = sanitizeCppIdentifier('loop', 'var', used);
  assert.match(a, /^[a-zA-Z_][a-zA-Z0-9_]*$/);
  assert.match(b, /^[a-zA-Z_][a-zA-Z0-9_]*$/);
  assert.notEqual(a, b);
  assert.notEqual(c, 'loop');
});

test('all curated templates generate Arduino C++ with resolved pins and unique IDs', () => {
  assert.equal(new Set(BLOCK_TEMPLATES.map(t => t.id)).size, BLOCK_TEMPLATES.length);
  assert.equal(BLOCK_TEMPLATES.length, 23);
  for (const tpl of BLOCK_TEMPLATES) {
    const fqbn = tpl.fqbn || 'esp32:esp32:esp32s3';
    const wsJson = tpl.buildWorkspace(fqbn);
    const code = generateFromJson(wsJson, fqbn);
    assert.ok(code.includes('void setup()'), `${tpl.id} missing setup()`);
    assert.ok(code.includes('void loop()'), `${tpl.id} missing loop()`);
    assert.ok(!code.includes('CK_PIN_REQUIRED'), `${tpl.id} missing pin`);
    assert.equal(/\b(float|long|int|String|bool)\s+[^\x00-\x7F]/.test(code), false, `${tpl.id} had non-ASCII C++ ident`);
  }

  // Uno servo uses Servo.h; ESP32 servo switches to ESP32Servo.h
  const unoServo = generateFromJson(BLOCK_TEMPLATES[1].buildWorkspace('arduino:avr:uno'), 'arduino:avr:uno');
  assert.ok(unoServo.includes('#include <Servo.h>'));
  const espServo = generateFromJson(BLOCK_TEMPLATES[1].buildWorkspace('esp32:esp32:esp32s3'), 'esp32:esp32:esp32s3');
  assert.ok(espServo.includes('#include <ESP32Servo.h>'));

  // Smart Car uses L298N helper + ultrasonic
  const carCode = generateFromJson(BLOCK_TEMPLATES[2].buildWorkspace('arduino:avr:uno'), 'arduino:avr:uno');
  assert.ok(carCode.includes('void ckSetDcMotor(') && carCode.includes('ckReadUltrasonicCm('));

  // IR Remote uses IRremote.hpp v4 API
  const irCode = generateFromJson(BLOCK_TEMPLATES[5].buildWorkspace('arduino:avr:uno'), 'arduino:avr:uno');
  assert.ok(irCode.includes('#include <IRremote.hpp>') && irCode.includes('IrReceiver.decode()'));

  // TM1637 uses TM1637TinyDisplay.h
  const segCode = generateFromJson(BLOCK_TEMPLATES[6].buildWorkspace('arduino:avr:uno'), 'arduino:avr:uno');
  assert.ok(segCode.includes('#include <TM1637TinyDisplay.h>') && segCode.includes('ckSeg.showNumberDec('));

  // MQTT IoT uses PubSubClient + ArduinoJson + automatic callback + subscribe
  const mqttCode = generateFromJson(BLOCK_TEMPLATES[9].buildWorkspace('esp32:esp32:esp32c3'), 'esp32:esp32:esp32c3');
  assert.ok(mqttCode.includes('#include <PubSubClient.h>') && mqttCode.includes('#include <ArduinoJson.h>'));
  assert.ok(mqttCode.includes('void ckMqttCallback(') && mqttCode.includes('ckMqtt.subscribe("ck/demo/led")'));

  // ESP-NOW template generates dual-core compatible callbacks & safe loop dispatch
  const espNowCode = generateFromJson(BLOCK_TEMPLATES[10].buildWorkspace('esp32:esp32:esp32'), 'esp32:esp32:esp32');
  assert.ok(espNowCode.includes('#include <esp_now.h>'));
  assert.ok(espNowCode.includes('ESP_IDF_VERSION >= ESP_IDF_VERSION_VAL(5, 5, 0)'));
  assert.ok(espNowCode.includes('ckEspNowSendText('));
  assert.ok(espNowCode.includes('if (ckEspNowHasMsg)'));

  // Starter workspace maps LED_BUILTIN safely on ESP32-C3
  const c3Blink = generateFromJson(createStarterWorkspace('esp32:esp32:esp32c3'), 'esp32:esp32:esp32c3');
  assert.equal(c3Blink.includes('LED_BUILTIN'), false);
  assert.ok(c3Blink.includes('digitalWrite(8, HIGH);'));
  assert.doesNotMatch(c3Blink, /Serial|CK Ready/);
  assert.equal(c3Blink.match(/delay\(500\);/g)?.length, 2);
});

test('Mixly core & hardware abstractions adapt seamlessly between AVR and ESP32', () => {
  const wsJson = {
    blocks: {
      languageVersion: 0,
      blocks: [
        { type: 'ck_array_decl', x: 10, y: 10, fields: { TYPE: 'int', NAME: 'scores', LEN: 3, INIT: '10, 20, 30' } },
        {
          type: 'ck_attach_interrupt',
          x: 10,
          y: 80,
          fields: { PIN: '2', MODE: 'FALLING' },
          inputs: { DO: { block: { type: 'ck_pin_toggle', fields: { PIN: '4' } } } },
        },
        {
          type: 'ck_setup',
          x: 10,
          y: 180,
          inputs: {
            DO: {
              block: {
                type: 'ck_storage_write_int',
                inputs: { SLOT: { block: { type: 'math_number', fields: { NUM: 0 } } }, VAL: { block: { type: 'ck_array_get', fields: { NAME: 'scores' }, inputs: { IDX: { block: { type: 'math_number', fields: { NUM: 1 } } } } } } },
                next: {
                  block: {
                    type: 'ck_uart2_init',
                    fields: { RX: '10', TX: '11', BAUD: '9600' },
                    next: {
                      block: {
                        type: 'ck_buzzer_note',
                        fields: { PIN: '5', FREQ: '523', MS: '250' },
                      },
                    },
                  },
                },
              },
            },
          },
        },
      ],
    },
  };

  const avrCode = generateFromJson(wsJson, 'arduino:avr:uno');
  assert.ok(avrCode.includes('#include <EEPROM.h>'));
  assert.ok(avrCode.includes('#include <SoftwareSerial.h>'));
  assert.ok(avrCode.includes('int scores[3] = {10, 20, 30};'));
  assert.equal(avrCode.includes('IRAM_ATTR'), false);

  const espCode = generateFromJson(wsJson, 'esp32:esp32:esp32');
  assert.ok(espCode.includes('#include <Preferences.h>'));
  assert.ok(espCode.includes('#include <HardwareSerial.h>'));
  assert.ok(espCode.includes('ckUart2.begin(9600, SERIAL_8N1, 10, 11);'));
  assert.ok(espCode.includes('void IRAM_ATTR ckOnInterrupt_1()'));
});
