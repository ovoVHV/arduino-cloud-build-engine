import test from 'node:test';
import assert from 'node:assert/strict';
import { createHash, webcrypto } from 'node:crypto';
import { ensureFirmware, snapshotTarget } from './static/firmware.mjs';

const digest = body => createHash('sha256').update(body).digest('hex');
const firmware = body => ({ jobId: 'demo', sha256: digest(body), size: body.length });

test('board and CPU options are frozen at submit time', () => {
  const board = { base_fqbn: 'arduino:avr:nano', arch_pool: 'avr' };
  const options = { cpu: 'atmega328old' };
  const target = snapshotTarget(board, options);
  options.cpu = 'atmega328';
  board.base_fqbn = 'arduino:avr:uno';
  assert.equal(target.boardOptions.cpu, 'atmega328old');
  assert.equal(target.baseFqbn, 'arduino:avr:nano');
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
