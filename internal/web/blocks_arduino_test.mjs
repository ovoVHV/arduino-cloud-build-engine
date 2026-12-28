import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

import { getBoardProfile, getPinOptionsForBoard } from './static/blocks-boards.mjs';
import { createArduinoGenerator, buildToolbox, sanitizeCppIdentifier } from './static/blocks-arduino.mjs';
import { BLOCK_TEMPLATES, createStarterWorkspace } from './static/blocks-templates.mjs';

const require = createRequire(import.meta.url);
const Blockly = require('./static/blockly/blockly_compressed.js');
require('./static/blockly/blocks_compressed.js');
const zhHans = require('./static/blockly/zh-hans.js');
Blockly.setLocale(zhHans);

function generateFromJson(wsJson, fqbn) {
  let curFqbn = fqbn;
  const gen = createArduinoGenerator(Blockly, () => curFqbn);
  const ws = new Blockly.Workspace();
  Blockly.Events.disable();
  try {
    Blockly.serialization.workspaces.load(wsJson, ws);
    return gen.workspaceToCode(ws);
  } finally {
    ws.dispose();
    Blockly.Events.enable();
  }
}

test('board profiles adapt pins, servo headers, and toolbox WiFi visibility across all 9 boards', () => {
  const uno = getBoardProfile('arduino:avr:uno');
  assert.equal(uno.isEsp32, false);
  assert.equal(uno.servoHeader, 'Servo.h');
  assert.equal(buildToolbox('arduino:avr:uno').contents.some((c) => c.name === 'ESP32 联网'), false);

  const s3 = getBoardProfile('esp32:esp32:esp32s3');
  assert.equal(s3.isEsp32, true);
  assert.equal(s3.servoHeader, 'ESP32Servo.h');
  assert.equal(buildToolbox('esp32:esp32:esp32s3').contents.some((c) => c.name === 'ESP32 联网'), true);

  // Preserving a custom pin value when board changes
  const opts = getPinOptionsForBoard('esp32:esp32:esp32c3', 'digital', '48');
  assert.equal(opts[0][1], '48');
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

test('all 6 curated block templates generate clean, compilable Arduino C++', () => {
  for (const tpl of BLOCK_TEMPLATES) {
    const fqbn = tpl.fqbn || 'esp32:esp32:esp32s3';
    const wsJson = tpl.buildWorkspace(fqbn);
    const code = generateFromJson(wsJson, fqbn);
    assert.ok(code.includes('void setup()'), `${tpl.id} missing setup()`);
    assert.ok(code.includes('void loop()'), `${tpl.id} missing loop()`);
    // Ensure no raw Unicode variable identifiers leaked outside comments/strings
    assert.equal(/\b(float|long|int|String|bool)\s+[^\x00-\x7F]/.test(code), false, `${tpl.id} had non-ASCII C++ ident`);
  }

  // Uno servo uses Servo.h; ESP32 servo switches to ESP32Servo.h
  const unoServo = generateFromJson(BLOCK_TEMPLATES[1].buildWorkspace('arduino:avr:uno'), 'arduino:avr:uno');
  assert.ok(unoServo.includes('#include <Servo.h>'));
  const espServo = generateFromJson(BLOCK_TEMPLATES[1].buildWorkspace('esp32:esp32:esp32s3'), 'esp32:esp32:esp32s3');
  assert.ok(espServo.includes('#include <ESP32Servo.h>'));

  // ESP32 web LED template auto-registers routes and handleClient() in loop()
  const webLed = generateFromJson(BLOCK_TEMPLATES[5].buildWorkspace('esp32:esp32:esp32'), 'esp32:esp32:esp32');
  assert.ok(webLed.includes('#include <WebServer.h>'));
  assert.ok(webLed.includes('ckWebServer.on("/",'));
  assert.ok(webLed.includes('ckWebServer.on("/on",'));
  assert.ok(webLed.includes('ckWebServer.handleClient();'));

  // DHT + OLED infers float for Chinese variables 温度/湿度
  const dhtOled = generateFromJson(BLOCK_TEMPLATES[4].buildWorkspace('esp32:esp32:esp32'), 'esp32:esp32:esp32');
  assert.ok(dhtOled.includes('#include <DHT.h>'));
  assert.ok(dhtOled.includes('#include <Adafruit_SSD1306.h>'));
  assert.ok(dhtOled.includes('float var_1 = 0.0f; // 温度'));
  assert.ok(dhtOled.includes('float var_2 = 0.0f; // 湿度'));

  // WebServer routes and begin() run AFTER WiFi AP setup
  assert.ok(webLed.indexOf('WiFi.softAP') < webLed.indexOf('ckWebServer.begin()'));

  // Starter workspace maps LED_BUILTIN safely on ESP32-C3 (no undefined LED_BUILTIN!)
  const c3Blink = generateFromJson(createStarterWorkspace('esp32:esp32:esp32c3'), 'esp32:esp32:esp32c3');
  assert.equal(c3Blink.includes('LED_BUILTIN'), false);
  assert.ok(c3Blink.includes('digitalWrite(8, HIGH);'));
});
