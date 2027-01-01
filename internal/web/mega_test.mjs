import assert from 'node:assert/strict';
import { test } from 'node:test';
import { readFile } from 'node:fs/promises';
import { proConfig } from './static/firmware.mjs';

const source = await readFile(new URL('./static/avr-flasher.js', import.meta.url));
const { parseIntelHex, flashMega2560, flashAvrUno } = await import('data:text/javascript;base64,' + source.toString('base64'));
const xor = bytes => bytes.reduce((a, b) => a ^ b, 0);
const reset = ':040000000C9400015B\n';
const end = ':00000001FF\n';
const small = reset + end;
const large = reset + ':020000040002F8\n:020000001234B8\n:020000040003F7\n:02DFFE0055AA22\n' + end;
const encode = text => new TextEncoder().encode(text);

test('reject invalid HEX before opening a port, preserve segment/linear address semantics', async () => {
  const bad = [reset, end, reset + small, small + end, small.replace('5B', 'ZZ'), small.replace('5B', '5A'),
    small.replace(':04', ':05'), reset + ':020000040003F7\n:01E00000FF20\n' + end,
    reset + ':0100000400FB\n' + end, ':02000000FFFF00\n' + end];
  let opened = false;
  for (const text of bad) {
    await assert.rejects(flashMega2560({ port: { open() { opened = true; } }, hexBytes: encode(text) }), /HEX|Flash/);
  }
  assert(!opened);
  const {image} = parseIntelHex(reset + ':020000020010EC\n:020000040001F9\n:020000001234B8\n' + end);
  assert.equal(image[65536], 0x12);
  assert.equal(image[256], 255);
});

function device(fault) {
  const memory = new Uint8Array(0x40000).fill(255);
  if (fault === 'erase') memory[0x3c000] = 0;
  let stream, offset = 0, seq = 1;
  const state = { writes: 0, verified: 0, released: false, left: false, locked: false };
  const port = {
    async open(opts) { assert.equal(opts.baudRate, 115200); },
    async close() { state.released = !this.readable.locked && !this.writable.locked; },
    async setSignals() {},
    readable: new ReadableStream({ start(c) { stream = c; } }),
    writable: new WritableStream({ write(pkt) {
      assert.equal(pkt[0], 0x1b);
      assert.equal(pkt[1], seq++ & 255);
      assert.equal(pkt[2] * 256 + pkt[3], pkt.length - 6);
      assert.equal(pkt[4], 14);
      assert.equal(xor(pkt), 0);
      const [cmd, ...args] = pkt.slice(5, -1);
      const body = [cmd, 0];
      switch (cmd) {
        case 1:
          stream.enqueue(Uint8Array.of(13, 10));
          body.push(8, ...encode('AVRISP_2'));
          break;
        case 0x10: break;
        case 0x1b:
          if (fault === 'disconnect') return stream.close();
          body.push(fault === 'chip' ? 0 : [30, 152, 1][args[3]], fault === 'status' ? 1 : 0);
          break;
        case 6:
          assert.equal(args[0], 128);
          offset = 2 * (args[1] * 65536 + args[2] * 256 + args[3]);
          assert(offset % 256 === 0 && offset < 0x3e000);
          break;
        case 0x13:
          assert(state.locked);
          assert.equal(offset, 256 * state.writes++);
          assert.equal(args.length, 265);
          memory.set(args.slice(9), offset);
          if (fault === 'lostAck') return stream.close();
          break;
        case 0x14:
          if (state.writes) assert.equal(offset, 256 * state.verified++);
          body.push(...memory.slice(offset, offset + 256), 0);
          if (fault === 'corrupt') body[2] ^= 1;
          break;
        case 0x11:
          assert.equal(state.verified, state.writes);
          state.left = true;
          break;
        default: assert.fail('unexpected command: ' + cmd);
      }
      const reply = [27, pkt[1], body.length >> 8, body.length & 255, 14, ...body];
      if (fault === 'sequence') reply[1]++;
      reply.push(xor(reply) ^ (fault === 'checksum' ? 1 : 0));
      stream.enqueue(Uint8Array.from(reply.slice(0, 3)));
      stream.enqueue(Uint8Array.from(reply.slice(3)));
    } }),
  };
  const run = text => flashMega2560({ port, hexBytes: encode(text), beforeWrite() {
    if (fault === 'changed') throw new Error('target changed');
    state.locked = true;
  } });
  return {run, state, memory};
}

test('full application span: contiguous erase, extended addresses, sequence wrap, readback and leave', async () => {
  const {run, state, memory} = device();
  await run(large);
  assert.deepEqual(state, {writes:992, verified:992, released:true, left:true, locked:true});
  assert.equal(memory[0x20000], 0x12);
  assert.equal(memory[0x3dfff], 0xaa);
  assert(memory.subarray(0x3e000).every(b => b === 255));
});

for (const fault of ['chip','disconnect','checksum','sequence','status','changed','erase','lostAck','corrupt']) {
  test('fail closed and release serial port: ' + fault, async () => {
    const {run, state} = device(fault);
    await assert.rejects(run(fault === 'erase' ? large : small), /STK500v2|芯片不匹配|stream closed|target changed|额外擦除|读回校验/);
    assert(state.released && !state.left);
    assert.equal(state.writes, ['lostAck','corrupt'].includes(fault) ? 1 : 0);
  });
}

function stk500v1Device(mode = 'delayed_dup_sync', pro) {
  let saved;
  let stream;
  let syncCalls = 0;
  let inProgMode = false;
  const state = { pages: 0, locked: false, left: false, released: false };
  const port = {
    async open({baudRate}) { if (pro) assert.equal(baudRate, pro.cpu === 'atmega168' ? 19200 : 57600); },
    async close() { state.released = !this.readable.locked && !this.writable.locked; },
    async setSignals() {},
    readable: new ReadableStream({
      start(c) {
        stream = c;
        // Pre-reset sketch noise sitting in the OS serial RX FIFO
        c.enqueue(Uint8Array.of(0x00, 0x0d, 0x0a));
      },
    }),
    writable: new WritableStream({
      write(pkt) {
        const cmd = pkt[0];
        if (cmd === 0x30) {
          syncCalls++;
          if (mode === 'delayed_dup_sync' && syncCalls === 1) {
            // Simulate bootloader waking up right after attempt #1 times out (340ms > 320ms),
            // delivering a late [0x14, 0x10] right as attempt #2 runs.
            setTimeout(() => stream.enqueue(Uint8Array.of(0x14, 0x10)), 340);
            return;
          }
          if (mode === 'delayed_dup_sync' && syncCalls === 2) {
            // Bootloader also echoes an extra queued [0x14, 0x10] back-to-back!
            stream.enqueue(Uint8Array.of(0x14, 0x10, 0x14, 0x10));
            return;
          }
          stream.enqueue(Uint8Array.of(0x14, 0x10));
        } else if (cmd === 0x75) {
          if (mode === 'require_progmode' && !inProgMode) {
            stream.enqueue(Uint8Array.of(0x15, 0x00, 0x00, 0x00, 0x00));
          } else if (mode === 'bad_sig_frame') {
            stream.enqueue(Uint8Array.of(0x15, 0xde, 0xad, 0xbe, 0xef));
          } else if (mode === 'wrong_chip' || pro?.cpu === 'atmega168') {
            stream.enqueue(Uint8Array.of(0x14, 0x1e, 0x94, 0x06, 0x10));
          } else {
            stream.enqueue(Uint8Array.of(0x14, 0x1e, 0x95, 0x0f, 0x10));
          }
        } else if (cmd === 0x50) {
          inProgMode = true;
          stream.enqueue(Uint8Array.of(0x14, 0x10));
        } else if (cmd === 0x55) {
          stream.enqueue(Uint8Array.of(0x14, 0x10));
        } else if (cmd === 0x64) {
          assert(state.locked);
          saved = pkt.slice(4,-1);
          state.pages++;
          stream.enqueue(Uint8Array.of(0x14, 0x10));
        } else if (cmd === 0x74) {
          assert(pro && saved.length === 128);
          if (mode === 'corrupt') saved[0] ^= 1;
          stream.enqueue(Uint8Array.of(0x14, ...saved, 0x10));
        } else if (cmd === 0x51) {
          state.left = true;
          inProgMode = false;
          stream.enqueue(Uint8Array.of(0x14, 0x10));
        }
      },
    }),
  };
  const run = () => flashAvrUno({
    port,
    hexBytes: encode(small),
    cpu: 'atmega328',
    baudRate: 115200,
    ...pro,
    beforeWrite() { state.locked = true; },
  });
  return { run, state };
}

test('Pro Mini checks bootloader limits, speed, signature and page readback', async () => {
  for (const cpu of ['8MHzatmega168','16MHzatmega168','8MHzatmega328','16MHzatmega328']) {
    const config = proConfig({cpu});
    assert.equal(config.capacity, cpu.endsWith('168') ? 14336 : 30720);
    const device = stk500v1Device('pro', config);
    await device.run();
    assert.equal(device.state.pages,1);
    assert(device.state.released);
  }
  assert.throws(() => proConfig({cpu:'atmega1280'}));
  await assert.rejects(stk500v1Device('corrupt', proConfig({})).run(), /读回/);
  await assert.rejects(flashAvrUno({ ...proConfig({}), hexBytes:encode(reset + ':01780000FF88\n' + end) }), /Flash/);
});

test('STK500v1 drains pre-reset noise and delayed duplicate sync replies before reading signature', async () => {
  const { run, state } = stk500v1Device('delayed_dup_sync');
  await run();
  assert.deepEqual(state, { pages: 1, locked: true, left: true, released: true });
});

test('STK500v1 falls back to STK_ENTER_PROGMODE before STK_READ_SIGN on strict bootloaders', async () => {
  const { run, state } = stk500v1Device('require_progmode');
  await run();
  assert.deepEqual(state, { pages: 1, locked: true, left: true, released: true });
});

test('STK500v1 fails closed with raw hex on invalid signature frame and wrong chip', async () => {
  const bad = stk500v1Device('bad_sig_frame');
  await assert.rejects(bad.run(), /芯片签名响应无效（收到: 15 de ad be ef）/);
  assert.equal(bad.state.pages, 0);
  assert.equal(bad.state.locked, false);
  assert.equal(bad.state.released, true);

  const wrong = stk500v1Device('wrong_chip');
  await assert.rejects(wrong.run(), /芯片不匹配.*1e 95 0f.*1e 94 06/);
  assert.equal(wrong.state.pages, 0);
  assert.equal(wrong.state.locked, false);
  assert.equal(wrong.state.released, true);
});
