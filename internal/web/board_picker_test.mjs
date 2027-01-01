import test from 'node:test';
import assert from 'node:assert/strict';
import {
  getBoardFamily,
  getBoardFamilies,
  matchesBoardQuery,
  recordRecentBoard,
  togglePinnedBoard,
  buildBoardSections,
  boardChipLabel,
} from './static/board-picker.mjs';

const SAMPLE_BOARDS = [
  { value: 'esp32:esp32:esp32c6', label: 'ESP32-C6 Dev Module', chip: 'ESP32-C6', group: 'ESP32 通用', sub: 'RISC-V' },
  { value: 'esp32:esp32:esp32s3', label: 'ESP32-S3 Dev Module', chip: 'ESP32-S3', group: 'ESP32 通用', sub: 'Xtensa' },
  { value: 'esp32:esp32:XIAO_ESP32C6', label: 'Seeed XIAO ESP32C6', chip: 'ESP32-C6', group: 'ESP32 开发板', sub: '烧录测试中' },
  { value: 'esp32:esp32:esp32cam', label: 'AI Thinker ESP32-CAM', chip: 'ESP32', group: 'ESP32 开发板', sub: '烧录测试中' },
  { value: 'arduino:avr:nano', label: 'Arduino Nano', chip: 'ATmega328P', group: 'Arduino AVR', sub: 'AVR' },
  { value: 'arduino:avr:pro', label: 'Arduino Pro or Pro Mini', chip: 'ATmega328P', group: 'Arduino AVR', sub: '烧录测试中' },
  { value: 'esp8266:esp8266:d1_mini', label: 'LOLIN(WEMOS) D1 R2 & mini', chip: 'ESP8266', group: 'ESP8266', sub: '烧录测试中' },
  { value: 'arduino:renesas_uno:unor4wifi', label: 'Arduino UNO R4 WiFi', chip: 'RA4M1', group: 'Arduino UNO R4', sub: '烧录测试中' },
  { value: 'arduino:mbed_rp2040:pico', label: 'Raspberry Pi Pico', chip: 'RP2040', group: 'Raspberry Pi', sub: '烧录测试中' },
  { value: 'STMicroelectronics:stm32:GenF1', label: 'STM32F103C8T6 Blue Pill', chip: 'STM32F103', group: 'STM32 系列', sub: 'UART' },
];

test('getBoardFamily and getBoardFamilies classify all hardware families dynamically', () => {
  assert.equal(getBoardFamily(SAMPLE_BOARDS[0]), 'esp32');
  assert.equal(getBoardFamily(SAMPLE_BOARDS[4]), 'avr');
  assert.equal(getBoardFamily(SAMPLE_BOARDS[6]), 'esp8266');
  assert.equal(getBoardFamily(SAMPLE_BOARDS[7]), 'arm');
  assert.equal(getBoardFamily(SAMPLE_BOARDS[8]), 'arm');
  assert.equal(getBoardFamily(SAMPLE_BOARDS[9]), 'stm32');

  const fams = getBoardFamilies(SAMPLE_BOARDS);
  assert.equal(fams[0].id, 'all');
  assert.equal(fams[0].count, 10);
  assert.equal(fams.find((f) => f.id === 'esp32').count, 4);
  assert.equal(fams.find((f) => f.id === 'arm').count, 2);
});

test('matchesBoardQuery supports multi-token fuzzy search and Chinese/chip aliases', () => {
  assert.equal(matchesBoardQuery(SAMPLE_BOARDS[2], 'xiao c6'), true);
  assert.equal(matchesBoardQuery(SAMPLE_BOARDS[2], '矽递 c6'), true);
  assert.equal(matchesBoardQuery(SAMPLE_BOARDS[3], '摄像头'), true);
  assert.equal(matchesBoardQuery(SAMPLE_BOARDS[9], '蓝丸'), true);
  assert.equal(matchesBoardQuery(SAMPLE_BOARDS[8], '树莓派 uf2'), true);
  assert.equal(matchesBoardQuery(SAMPLE_BOARDS[5], '328p mini'), true);
  assert.equal(matchesBoardQuery(SAMPLE_BOARDS[0], 'stm32'), false);
});

test('short board queries do not match siblings, vendor names or unsupported radios', () => {
  const list = [
    ...SAMPLE_BOARDS,
    { value: 'esp8266:esp8266:generic', label: 'Generic ESP8266' },
    { value: 'esp8266:esp8266:nodemcuv2', label: 'NodeMCU 1.0 ESP8266' },
    { value: 'arduino:avr:micro', label: 'Arduino Micro' },
    { value: 'esp32:esp32:esp32s2', label: 'ESP32-S2' },
    { value: 'arduino:avr:uno', label: 'Arduino Uno' },
  ];
  const find = q => list.filter(b => matchesBoardQuery(b, q)).map(b => b.value);
  assert.deepEqual(find('Ｄ１'), ['esp8266:esp8266:d1_mini']);
  assert.deepEqual(find('nodemcu 8266'), ['esp8266:esp8266:nodemcuv2']);
  assert.deepEqual(find('Micro'), ['arduino:avr:micro']);
  assert.deepEqual(find('s2 蓝牙'), []);
  assert.deepEqual(find('uno R3'), ['arduino:avr:uno']);
  assert.deepEqual(find('atmega168'), ['arduino:avr:nano', 'arduino:avr:pro']);
  assert.deepEqual(find('STMicroelectronics:stm32:GenF1'), ['STMicroelectronics:stm32:GenF1']);
  assert.equal(boardChipLabel({base_fqbn:'arduino:renesas_uno:unor4wifi'}), 'RA4M1');
  assert.equal(boardChipLabel({base_fqbn:'esp32:esp32:XIAO_ESP32C6',chip:'esp32c6'}), 'ESP32-C6');
});

test('buildBoardSections surfaces pinned/recent boards and falls back across families when searching', () => {
  const recent = recordRecentBoard(['arduino:avr:nano'], 'esp32:esp32:esp32c6', 4);
  assert.deepEqual(recent, ['esp32:esp32:esp32c6', 'arduino:avr:nano']);

  const pinned = togglePinnedBoard([], 'STMicroelectronics:stm32:GenF1');
  assert.deepEqual(pinned, ['STMicroelectronics:stm32:GenF1']);
  assert.deepEqual(togglePinnedBoard(pinned, 'STMicroelectronics:stm32:GenF1'), []);

  const defView = buildBoardSections(SAMPLE_BOARDS, { family: 'all', pinnedIds: pinned, recentIds: recent });
  assert.equal(defView.sections[0].isQuick, true);
  assert.deepEqual(
    defView.sections[0].items.map((b) => b.value),
    ['STMicroelectronics:stm32:GenF1', 'esp32:esp32:esp32c6', 'arduino:avr:nano'],
  );

  // Searching "蓝丸" while on the "avr" tab should auto-fallback across all families!
  const cross = buildBoardSections(SAMPLE_BOARDS, { family: 'avr', query: '蓝丸' });
  assert.equal(cross.crossFamilyFallback, true);
  assert.equal(cross.total, 1);
  assert.equal(cross.sections[0].items[0].value, 'STMicroelectronics:stm32:GenF1');
});
