import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const source = await readFile(new URL('./static/avr-flasher.js', import.meta.url));
const { flashCaterina, caterinaMode, caterinaBootPort, caterinaFilters } =
  await import('data:text/javascript;base64,' + source.toString('base64'));
const leo = 'arduino:avr:leonardo', micro = 'arduino:avr:micro';
const usb = (usbProductId, usbVendorId = 0x2341) => ({getInfo: () => ({usbProductId, usbVendorId})});
const hex = extra => new TextEncoder().encode(':040000000C9400015B\n' + extra + ':00000001FF\n');

test('only matching Arduino USB IDs are eligible for automatic reset or manual boot selection', () => {
  for (const [fqbn, pid] of [[leo, 0x36], [micro, 0x37], [micro, 0x237]]) {
    for (const vid of pid === 0x237 ? [0x2341] : [0x2341,0x2a03]) {
      assert.equal(caterinaMode(usb(pid,vid),fqbn), 'boot');
      assert.equal(caterinaMode(usb(pid | 0x8000,vid),fqbn), 'sketch');
      assert.equal(caterinaMode(usb(pid,vid),fqbn === leo ? micro : leo), null);
    }
    assert(caterinaFilters(fqbn,true).every(f => f.usbProductId < 0x8000));
  }
  assert.equal(caterinaMode(usb(0x36,0x1234),leo),null);
  assert.equal(caterinaMode({...usb(0x36),isWebUSB:true},leo),null);
});

test('reset follows only a fresh granted port or explicitly authorized bootloader', async () => {
  const boot = usb(0x36), old = usb(0x36), unrelated = usb(0x37);
  const events = [];
  const port = {...usb(0x8036),
    async open(o) { events.push(o.baudRate); },
    async setSignals(o) { events.push(o.dataTerminalReady); },
    async close() { events.push('closed'); },
  };
  const run = (before, after, authorize) => {
    let n = 0;
    return caterinaBootPort({port, fqbn:leo, checkTarget() {}, authorize,
      serial:{getPorts: async () => n++ ? after : before}});
  };
  assert.equal(await run([port],[boot,unrelated]),boot);
  assert.deepEqual(events,[1200,true,false,'closed']);
  assert.equal(await caterinaBootPort({port:boot,fqbn:leo}),boot);
  await assert.rejects(caterinaBootPort({port:unrelated,fqbn:leo}),/板型/);
  await assert.rejects(run([], [boot]), /断开/);
  await assert.rejects(run([port,old],[boot],async () => old), /本次复位/);
  await assert.rejects(run([port],[old,boot],async () => unrelated), /本次复位/);
  await assert.rejects(run([port],[old,boot],async () => { throw new Error('cancel'); }), /cancel/);
  assert.equal(await run([port],[],async filters => {
    assert.deepEqual(filters,caterinaFilters(leo,true));
    return boot;
  }),boot);
});

function device(fqbn, fault) {
  const state = {writes:0,reads:0,open:false,released:false,locked:false,exit:false};
  const memory = new Uint8Array(0x7000);
  let stream, address;
  const port = {
    ...usb(fqbn === micro ? 0x37 : 0x36),
    async open(o) { assert.equal(o.baudRate,57600); state.open = true; },
    async close() { state.released = !this.readable.locked && !this.writable.locked; },
    readable: new ReadableStream({start(c) { stream = c; }}),
    writable: new WritableStream({write(packet) {
      const [op,...args] = packet;
      let reply = [13];
      switch (String.fromCharCode(op)) {
        case 'S': reply = new TextEncoder().encode(fault === 'id' ? 'INVALID' : 'CATERIN'); break;
        case 'b': reply = [89,0,fault === 'block' ? 64 : 128]; break;
        case 'P': break;
        case 's':
          if (fault === 'timeout') return;
          reply = [fault === 'chip' ? 0 : 0x87,0x95,0x1e];
          break;
        case 'A':
          address = 2 * (args[0] * 256 + args[1]);
          assert(address % 128 === 0 && address < memory.length);
          if (fault === 'address') reply = [63];
          break;
        case 'B':
          assert(state.locked);
          assert.deepEqual(args.slice(0,3),[0,128,70]);
          assert.equal(args.length,131);
          assert.equal(address,128 * state.writes++);
          memory.set(args.slice(3),address);
          if (fault === 'lost') return stream.close();
          break;
        case 'g':
          assert.deepEqual(args,[0,128,70]);
          assert.equal(address,128 * state.reads++);
          reply = memory.slice(address,address + 128);
          if (fault === 'corrupt') reply[1] ^= 1;
          break;
        case 'L': assert.equal(state.reads,state.writes); break;
        case 'E': state.exit = true; break;
        default: assert.fail('unexpected AVR109 command: ' + op);
      }
      stream.enqueue(Uint8Array.from(reply.slice(0,1)));
      if (reply.length > 1) stream.enqueue(Uint8Array.from(reply.slice(1)));
    }}),
  };
  const run = (override = {}) => flashCaterina({
    port,fw:{archPool:'avr',baseFqbn:fqbn,fullFqbn:fqbn,ext:'.hex',bytes:hex(''),...override},
    beforeWrite() {
      if (fault === 'changed') throw new Error('changed');
      state.locked = true;
    },
  });
  return {state, memory, run};
}

test('both boards write and read back through the last application page, never the bootloader', async () => {
  for (const fqbn of [leo,micro]) {
    const {run,state,memory} = device(fqbn);
    await run({bytes:hex(':016FFF00AAE7\n')});
    assert.deepEqual(state,{writes:224,reads:224,open:true,released:true,locked:true,exit:true});
    assert.equal(memory[0x6fff],0xaa);
    assert.equal(memory[0x100],0xff);
  }
});

test('reject the wrong firmware or an address in the bootloader before opening', async () => {
  const {run,state} = device(leo);
  for (const invalid of [{ext:'.bin'},{baseFqbn:micro},{fullFqbn:micro},{bytes:hex(':01700000FF90\n')}]) {
    await assert.rejects(run(invalid),/板型|应用区/);
    assert(!state.open);
  }
});

for (const fault of ['id','block','chip','timeout','address','changed','lost','corrupt']) {
  test('AVR109 stops without retry and releases locks: ' + fault, async () => {
    const {run,state} = device(leo,fault);
    await assert.rejects(run(), /Caterina|AVR109|芯片|timeout|changed|stream closed|读回校验/);
    assert(state.released && !state.exit);
    assert.equal(state.writes,['corrupt','lost'].includes(fault) ? 1 : 0);
  });
}
