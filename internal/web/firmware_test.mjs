import test from 'node:test';
import assert from 'node:assert/strict';
import { createHash, webcrypto } from 'node:crypto';
import { firmwareCoreVersion } from './static/firmware.mjs';
import { buildInputs, sameBuild, ensureFirmware, snapshotTarget, flashRestriction, checkEspChip, firmwareFilename, isBoardModel, boardMatches } from './static/firmware.mjs';

const digest = body => createHash('sha256').update(body).digest('hex');
const firmware = body => ({ jobId: 'demo', sha256: digest(body), size: body.length });

test('ESP32 firmware uses the server core and rejects inconsistent results', () => {
  assert.equal(firmwareCoreVersion('', '', '4.0.0'), '4.0.0');
  assert.equal(firmwareCoreVersion('3.3.13', '3.3.13', undefined), '3.3.13');
  assert.throws(() => firmwareCoreVersion('4.0.0', '', ''));
  assert.throws(() => firmwareCoreVersion('', '3.3.13', '4.0.0'));
  assert.throws(() => firmwareCoreVersion('3.3.13', '4.0.0', '4.0.0'));
});

test('firmware eligibility covers every file, board option, core and link mode', () => {
  const state = { fqbn:'esp32:esp32:esp32s3', boardOptions:{a:1,b:2}, files:{'sketch.ino':'a','pins.h':'4'} };
  const before = buildInputs(state, '3', false);
  const matches = () => sameBuild(before, buildInputs(state, '3', false));
  state.boardOptions = {b:2,a:1};
  assert(matches());
  assert(!sameBuild(before, buildInputs(state, '4', false)));
  assert(!sameBuild(before, buildInputs(state, '3', true)));
  state.files['pins.h'] = '8';
  assert(!matches());
  state.files = { ...before.files, 'another.h':'' };
  assert(!matches());
  delete state.files['another.h'];
  state.boardOptions.b = 5;
  assert(!matches());
  state.boardOptions.b = 2;
  state.fqbn = 'arduino:avr:uno';
  assert(!matches());
  assert.equal(firmwareFilename('my:demo', {baseFqbn:state.fqbn, archPool:'avr'}), 'my_demo-uno.hex');
});

test('model search tolerates punctuation and only supported models get a serial uploader', () => {
  const caps = { supported: true, hasWebSerial: true, isSecure: true };
  for (const model of ['esp32cam', 'esp32doit-devkit-v1', 'esp32wrover', 'lolin32', 'nodemcu-32s', 'XIAO_ESP32C3', 'XIAO_ESP32C6', 'XIAO_ESP32S3']) {
    const id = 'esp32:esp32:' + model;
    assert(isBoardModel(id));
    assert.equal(flashRestriction(id, {}, caps), '');
    assert.match(flashRestriction(id, {}, {...caps, hasWebSerial:false}), /下载/);
    assert(boardMatches({value:id}, model.replace(/[-_]/g, ' ').toLowerCase()));
  }
  assert(boardMatches({label:'Seeed XIAO ESP32S3'}, 'xiao esp32-s3'));
  assert(!boardMatches({label:'Seeed XIAO ESP32S3'}, 'esp32-c3'));
  const baseFqbn = 'arduino:avr:pro';
  assert.equal(flashRestriction(baseFqbn, {}, caps), '');
  assert.match(flashRestriction('esp32:esp32:unlisted', {}, caps), /下载/);
  assert.equal(firmwareFilename('Demo', {baseFqbn, boardOptions:{cpu:'8MHzatmega328'}}), 'Demo-pro-8MHzatmega328.hex');
});

test('32U4 boards require desktop Web Serial and keep HEX fallback', () => {
  const desktop = {supported:true,hasWebSerial:true,isSecure:true};
  for (const board of ['leonardo', 'micro']) {
    const baseFqbn = 'arduino:avr:' + board;
    assert.equal(flashRestriction(baseFqbn, {}, desktop), '');
    for (const missing of [{hasWebSerial:false},{android:true},{ios:true},{isSecure:false},{supported:false}]) {
      assert.match(flashRestriction(baseFqbn, {}, {...desktop,...missing}), /ATmega32U4.*HEX/);
    }
    assert.equal(firmwareFilename('Pulse', {baseFqbn,archPool:'avr'}), 'Pulse-' + board + '.hex');
  }
});

test('explicit chip identity and ability to upload are required', () => {
  for (const chip of ['ESP32','ESP32-C3','ESP32-C5','ESP32-C6','ESP32-S2','ESP32-S3']) {
    const fqbn = 'esp32:esp32:' + chip.toLowerCase().replace('-', '');
    assert(!isBoardModel(fqbn));
    checkEspChip(fqbn, chip);
    assert.throws(() => checkEspChip(fqbn, undefined));
    assert.throws(() => checkEspChip(fqbn, 'ESP32-S31'));
  }
  const mega = 'arduino:avr:mega';
  const desktop = {supported:true,hasWebSerial:true,isSecure:true};
  for (const opts of [{}, {cpu:'atmega2560'}]) {
    assert.equal(flashRestriction(mega, opts, desktop), '');
    for (const missing of [{hasWebSerial:false},{android:true},{ios:true},{isSecure:false}]) {
      assert.match(flashRestriction(mega, opts, {...desktop,...missing}), /测试中.*HEX/);
    }
  }
  assert.match(flashRestriction(mega, {cpu:'atmega328'}, desktop), /处理器/);
  assert.equal(flashRestriction(mega, {cpu:'atmega1280'}, {supported:true}), '');
  assert.match(flashRestriction('arduino:avr:uno', {}, {ios:true}), /iPhone/);
});

test('board and CPU options are frozen at submit time', () => {
  const board = { base_fqbn: 'arduino:avr:nano', arch_pool: 'avr' };
  const options = { cpu: 'atmega328old' };
  const target = snapshotTarget(board, options);
  options.cpu = 'atmega328';
  board.base_fqbn = 'arduino:avr:uno';
  assert.equal(target.boardOptions.cpu, 'atmega328old');
  assert.equal(target.baseFqbn, 'arduino:avr:nano');
});

test('STM32 downloads require matching offset, extension and core even after a cache hit', async t => {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'crypto');
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'crypto', original);
    else delete globalThis.crypto;
  });
  Object.defineProperty(globalThis, 'crypto', { configurable: true, value:webcrypto });
  const fw = { ...firmware('stm32'), archPool:'stm32', coreVersion:'2.12.0', flashOffset:'0x08000000' };
  const headers = { 'X-Firmware-Ext':'.bin', 'X-Core-Version':fw.coreVersion, 'X-Flash-Offset':fw.flashOffset };
  t.mock.method(globalThis, 'fetch', async () => new Response('stm32', { headers }));
  const verify = () => ensureFirmware({ ...fw }, () => {});
  await verify();
  for (const key of Object.keys(headers)) {
    const good = headers[key];
    headers[key] = 'wrong';
    await assert.rejects(verify(), /STM32/);
    headers[key] = good;
  }
});

test('only verified downloads are eligible for reuse', async t => {
  const original = Object.getOwnPropertyDescriptor(globalThis, 'crypto');
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'crypto', original);
    else delete globalThis.crypto;
  });
  const fw = firmware('good');
  const states = [];
  const get = () => ensureFirmware(fw, state => states.push(state));
  Object.defineProperty(globalThis, 'crypto', { configurable: true, value: undefined });
  await assert.rejects(get(), /HTTPS/);
  assert.deepEqual(states, ['active', 'error']);
  Object.defineProperty(globalThis, 'crypto', { configurable: true, value: webcrypto });
  let response;
  const request = t.mock.method(globalThis, 'fetch', async () => response);
  for (const [body, header] of [['bad!', digest('bad!')], ['bad!', fw.sha256], ['cut', fw.sha256]]) {
    response = new Response(body, { headers: { 'X-Firmware-SHA256': header } });
    await assert.rejects(get());
    assert.equal(fw.bytes, undefined);
    assert.equal(states.at(-1), 'error');
  }
  response = new Response('good');
  const pending = get();
  assert.equal(states.at(-1), 'active');
  assert.equal(get(), pending);
  await pending;
  assert.equal(states.at(-1), 'done');
  fw.bytes[0] = 0;
  const cached = await ensureFirmware(firmware('good'), () => {});
  assert.equal(Buffer.from(cached.bytes).toString(), 'good');
  assert.equal(request.mock.calls.length, 4);
});
