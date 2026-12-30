import test from 'node:test';
import assert from 'node:assert/strict';
import { BLUE_PILL, BLUE_PILL_TARGET, bluePillTarget, flashBluePill } from './static/stm32-flasher.mjs';
import { flashRestriction, firmwareFilename } from './static/firmware.mjs';
import { simulatedBluePill } from './stm32-device.fixture.mjs';

function image(size = 1025) {
  const bytes = new Uint8Array(size).fill(0x23);
  const view = new DataView(bytes.buffer);
  view.setUint32(0, 0x20005000, true);
  view.setUint32(4, 0x08000081, true);
  return { bytes, size, baseFqbn: BLUE_PILL, fullFqbn: BLUE_PILL_TARGET, boardOptions: {}, archPool: 'stm32', ext: '.bin', flashOffset: '0x08000000' };
}
const run = (port, fw, beforeWrite = () => {}) => flashBluePill({ port, fw, beforeWrite, onLog() {}, onProgress() {} });

test('Blue Pill: only native desktop Web Serial; BIN download fallback', () => {
  assert.equal(flashRestriction(BLUE_PILL, {}, { hasWebSerial: true, supported: true }), '');
  for (const caps of [{hasWebUSB: true}, {hasWebSerial: true, android: true}, {hasWebSerial: true, isSecure: false}]) {
    assert.match(flashRestriction(BLUE_PILL, {}, { ...caps, supported: true }), /BIN/);
  }
  assert.equal(firmwareFilename('blink', image()), 'blink-STM32F103C8T6.bin');
});

test('Blue Pill options must match the submitted target before opening the port', async () => {
  const fw = { ...image(), boardOptions: { usb:'CDCgen', opt:'o2std' } };
  const port = simulatedBluePill();
  await assert.rejects(run(port, fw));
  assert.equal(port.readable, undefined);
  assert.throws(() => bluePillTarget({opt:'osstd,pnum=OTHER'}));
  assert.throws(() => bluePillTarget({upload_method:'dfuMethod'}));
  fw.fullFqbn = bluePillTarget(fw.boardOptions);
  assert.equal(fw.fullFqbn, BLUE_PILL_TARGET + ',opt=o2std,usb=CDCgen');
  await run(port, fw);
  assert.equal(port.written, 1028);
});

test('Blue Pill: page erase, aligned blocks, fragmented readback, unchanged other pages', async () => {
  for (const extended of [false, true]) {
    const port = simulatedBluePill({ extended });
    const fw = image();
    let confirmations = 0;
    await run(port, fw, pages => {
      assert.equal(pages, 2);
      assert.equal(port.erased.length, 0);
      confirmations++;
    });
    assert.equal(confirmations, 1);
    assert.deepEqual(port.erased, [0, 1]);
    assert.equal(port.written, 1028);
    assert.deepEqual(port.memory.slice(0, fw.size), fw.bytes);
    assert.equal(port.memory[1025], 255);
    assert.equal(port.memory[2048], 0x55);
    assert(port.closed);
  }
});

test('Blue Pill: reject wrong target, oversize, bad vectors and offset before opening', async () => {
  for (const fw of [image(65537), {...image(), baseFqbn: 'arduino:avr:uno'}, {...image(), flashOffset: '0x0'},
    {...image(), boardOptions: {cpu:'other'}}, {...image(), bytes:new Uint8Array(1025)}]) {
    const port = simulatedBluePill();
    await assert.rejects(run(port, fw));
    assert.equal(port.readable, undefined);
  }
});

test('Blue Pill: wrong ID/capacity, NACK, protection, disconnect and user rejection never erase', async () => {
  for (const options of [{id:0x414}, {capacity:128}, {fault:'protected'}, {fault:'disconnect'}, {fault:'nack'}, {fault:'cancel'}]) {
    const port = simulatedBluePill(options);
    let confirmed = false;
    await assert.rejects(run(port, image(), () => { confirmed = true; throw new Error('cancel'); }));
    assert.equal(confirmed, options.fault === 'cancel');
    assert.deepEqual(port.erased, []);
    assert.equal(port.written, 0);
    assert(port.closed);
  }
});

test('Blue Pill: a corrupt readback is never reported as success', async () => {
  const port = simulatedBluePill({fault:'corrupt'});
  await assert.rejects(run(port, image()), /读回校验失败/);
  assert(port.closed);
});
