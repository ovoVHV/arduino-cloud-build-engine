import test from 'node:test';
import assert from 'node:assert/strict';
import { boardLibraries, includesIn, readSources, missingHeader, matchesLibrary, compatible, sketchEntry, asSketch } from './static/resources.mjs';

test('hardware aliases and architecture metadata guide library selection', () => {
  for (const q of ['灯带', '彩灯', 'ws2812']) assert(matchesLibrary({name:'Adafruit NeoPixel'}, q));
  assert(matchesLibrary({name:'ESP32Servo'}, '舵机'));
  assert(matchesLibrary({name:'ESP32-BLE-Gamepad'}, '蓝牙手柄'));
  assert(matchesLibrary({name:'DFRobotDFPlayerMini'}, '语音播报'));
  assert(matchesLibrary({name:'Adafruit MLX90614 Library'}, '体温'));
  assert(matchesLibrary({name:'IRremote'}, '红外遥控'));
  assert(matchesLibrary({name:'TFT_eSPI'}, '彩屏'));
  assert(matchesLibrary({name:'HX711'}, '电子秤'));
  assert(compatible({}, 'arduino:avr:uno'));
  assert(compatible({architectures:['*']}, 'arduino:avr:uno'));
  assert(!compatible({architectures:['esp32']}, 'arduino:avr:uno'));
});

test('a standalone sketch can reuse names and retains its accompanying files', async () => {
  const f = (name, text) => Object.assign(new Blob([text]), {name});
  const state = {files:{'sketch.ino':'untouched','led.h':'existing'},maxSourceFiles:2,maxSourceBytes:100};
  const entries = await readSources([f('led.h','new'), f('Blink.ino','void setup(void) {}')], state, true);
  assert.equal(sketchEntry({'part.ino':'// void setup() {}'}), undefined);
  assert.deepEqual(asSketch(entries,sketchEntry(entries)), {'sketch.ino':'void setup(void) {}','led.h':'new'});
  assert.equal(state.files['led.h'],'existing');
});

test('local and library includes, diagnostics and board families', () => {
  const includes = includesIn('// #include "old.h"\n# include "gif_frames.h"\n/*\n#include <X.h>\n*/\n#include<Wire.h>');
  assert.deepEqual([...includes], [['gif_frames.h','local'],['Wire.h','library']]);
  assert.equal(missingHeader('sketch.ino:1:10: fatal error: gif_frames.h: No such file or directory'), 'gif_frames.h');
  assert.equal(missingHeader('error: ld: No such file or directory'), '');
  assert(!boardLibraries('arduino:avr:uno').some(l => l.header === 'WiFi.h'));
  assert(boardLibraries('esp32:esp32:esp32s3').some(l => l.header === 'WiFi.h'));
  assert(boardLibraries('esp8266:esp8266:d1_mini').some(l => l.header === 'ESP8266WiFi.h'));
  assert(boardLibraries('arduino:renesas_uno:unor4wifi').some(l => l.header === 'WiFiS3.h'));
  assert(!boardLibraries('arduino:renesas_uno:minima').some(l => l.header === 'WiFiS3.h'));
  assert.deepEqual(boardLibraries('arduino:mbed_rp2040:pico').map(l => l.header), ['Wire.h', 'SPI.h', 'Scheduler.h']);
});

test('import validates the whole batch and respects concurrent project changes', async () => {
  const file = (name, text = 'abc') => Object.assign(new Blob([text]), {name});
  const state = { files:{'sketch.ino':'main'}, maxSourceFiles:3, maxSourceBytes:10 };
  const batch = [file('user.h'), file('main.cpp')];
  assert.deepEqual(await readSources(batch, state), {'user.h':'abc','main.cpp':'abc'});
  await assert.rejects(readSources([...batch, file('aux.c')],state), /最多/);
  await assert.rejects(readSources([batch[0], file('USER.h')],state), /重名/);
  await assert.rejects(readSources([file('sketch.ino')],state), /重名/);
  await assert.rejects(readSources([file('../file.h')],state), /文件名/);
  await assert.rejects(readSources([file('a.h','你好啊')],state), /超过/);
  await assert.rejects(readSources([file('b.h','\0')],state), /文本/);
  const pending = readSources(batch, state);
  state.files = {'sketch.ino':'new'};
  await assert.rejects(pending, /切换/);
  assert.deepEqual(state.files, {'sketch.ino':'new'});
});
