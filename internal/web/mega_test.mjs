import assert from 'node:assert/strict';
import { test } from 'node:test';
import { readFile } from 'node:fs/promises';

const source = await readFile(new URL('./static/avr-flasher.js', import.meta.url));
const { parseIntelHex, flashMega2560 } = await import('data:text/javascript;base64,' + source.toString('base64'));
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
