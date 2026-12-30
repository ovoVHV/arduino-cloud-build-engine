// In-memory AN3155 device shared by Node and loopback browser tests.
export function simulatedBluePill({ id = 0x0410, capacity = 64, extended = false, fault = '' } = {}) {
  const memory = new Uint8Array(65536).fill(0x55);
  let controller, command, address, next = 'sync';
  function check(ok) { if (!ok) throw new Error('unexpected USART frame: ' + next); }
  function reply(...bytes) {
    controller.enqueue(Uint8Array.from(bytes.slice(0, 2)));
    if (bytes.length > 2) controller.enqueue(Uint8Array.from(bytes.slice(2)));
  }
  const port = {
    memory, erased: [], written: 0, closed: false,
    getInfo: () => ({ usbVendorId: 0x1a86, usbProductId: 0x7523 }),
    async open(opts) {
      check(opts.parity === 'even' && opts.dataBits === 8 && opts.stopBits === 1 && opts.baudRate === 57600);
      port.readable = new ReadableStream({ start(c) { controller = c; } });
      port.writable = new WritableStream({ write: handle });
    },
    async close() { port.closed = true; },
  };
  function handle(bytes) {
    const [a, b] = bytes;
    const xor = bytes.reduce((v, n) => v ^ n, 0);
    if (next === 'sync') {
      check(bytes.length === 1 && a === 0x7f);
      next = 'command';
      if (fault === 'disconnect') return controller.close();
      return reply(fault === 'nack' ? 0x1f : 0x79);
    }
    if (next === 'command') {
      check(xor === 255 && bytes.length === 2);
      command = a;
      if (a === 0) return reply(0x79, 5, 0x22, 0, 2, 0x11, 0x31, extended ? 0x44 : 0x43, 0x79);
      if (a === 2) return reply(0x79, 1, id >> 8, id & 255, 0x79);
      if (a === (extended ? 0x44 : 0x43)) next = 'erase';
      else { check(a === 0x11 || a === 0x31); next = 'address'; }
      return reply(0x79);
    }
    if (next === 'erase') {
      const count = (extended ? a * 256 + b : a) + 1;
      check(count <= 64 && bytes.length === (count + 1) * (extended ? 2 : 1) + 1 && xor === 0);
      for (let i = 0; i < count; i++) {
        check(extended ? bytes[i * 2 + 2] === 0 && bytes[i * 2 + 3] === i : bytes[i + 1] === i);
        port.erased.push(i);
        memory.fill(255, i * 1024, (i + 1) * 1024);
      }
    } else if (next === 'address') {
      check(xor === 0 && bytes.length === 5);
      address = new DataView(bytes.buffer, bytes.byteOffset).getUint32(0, false);
      next = command === 0x11 ? 'read' : 'write';
      return reply(0x79);
    } else if (next === 'read') {
      check(xor === 255 && bytes.length === 2);
      next = 'command';
      if (address === 0x1ffff7e0 && a === 1) return reply(0x79, capacity, 0);
      const offset = address - 0x08000000;
      check(offset >= 0 && offset + a < memory.length);
      const data = memory.slice(offset, offset + a + 1);
      if (fault === 'corrupt' && port.written) data[0] ^= 1;
      if (fault === 'protected') return reply(0x1f);
      return reply(0x79, ...data);
    } else {
      const offset = address - 0x08000000;
      check(next === 'write' && offset === port.written && offset + a < port.erased.length * 1024);
      check(xor === 0 && bytes.length === a + 3 && (a + 1) % 4 === 0);
      memory.set(bytes.subarray(1, -1), offset);
      port.written += a + 1;
    }
    next = 'command';
    reply(0x79);
  }
  return port;
}
