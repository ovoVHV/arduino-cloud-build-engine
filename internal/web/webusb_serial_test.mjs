import test from 'node:test';
import assert from 'node:assert/strict';
import {
  ch341GetDivisor,
  ftdiEncodeBaudRate,
  stripFtdiStatusBytes,
  WebUSBSerialPort,
} from './static/webusb-serial.js';

function ch341ActualBaud(regVal) {
  const div = 0x100 - ((regVal >> 8) & 0xff);
  const ps = regVal & 0x03;
  const fact = (regVal >> 2) & 0x01;
  assert.equal((regVal & 0x80) !== 0, true, 'CH341 clock enable bit 7 must be set');
  const clkDiv = 1 << (12 - 3 * ps - fact);
  return 48000000 / (clkDiv * div);
}

function makeMockUsb(vid, pid, interfaces, rxQueue = []) {
  const log = [];
  let rxIdx = 0;
  return {
    log,
    vendorId: vid,
    productId: pid,
    opened: false,
    configuration: { interfaces },
    async open() { this.opened = true; log.push(['open']); },
    async close() { this.opened = false; log.push(['close']); },
    async selectConfiguration(n) { log.push(['cfg', n]); },
    async claimInterface(n) { log.push(['claim', n]); },
    async releaseInterface(n) { log.push(['release', n]); },
    async controlTransferOut(setup, data) {
      log.push([
        'ctrl',
        setup.requestType,
        setup.recipient,
        setup.request,
        setup.value,
        setup.index,
        data ? new Uint8Array(data) : null,
      ]);
      return { status: 'ok' };
    },
    async transferOut(ep, data) {
      log.push(['tx', ep, new Uint8Array(data)]);
      return { status: 'ok', bytesWritten: data.byteLength };
    },
    async transferIn() {
      if (rxIdx < rxQueue.length) {
        const chunk = rxQueue[rxIdx++];
        return { status: 'ok', data: new DataView(chunk.buffer, chunk.byteOffset, chunk.byteLength) };
      }
      await new Promise((r) => setTimeout(r, 15));
      return { status: 'ok', data: new DataView(new ArrayBuffer(0)) };
    },
  };
}

const vendorIfaces = [{
  interfaceNumber: 0,
  alternates: [{
    alternateSetting: 0,
    interfaceClass: 0xff,
    endpoints: [
      { endpointNumber: 2, direction: 'in', type: 'bulk', packetSize: 64 },
      { endpointNumber: 2, direction: 'out', type: 'bulk', packetSize: 64 },
    ],
  }],
}];

const cdcIfaces = [
  { interfaceNumber: 0, alternates: [{ alternateSetting: 0, interfaceClass: 0x02, endpoints: [{ endpointNumber: 1, direction: 'in', type: 'interrupt', packetSize: 8 }] }] },
  {
    interfaceNumber: 1,
    alternates: [{
      alternateSetting: 0,
      interfaceClass: 0x0a,
      endpoints: [
        { endpointNumber: 2, direction: 'in', type: 'bulk', packetSize: 64 },
        { endpointNumber: 2, direction: 'out', type: 'bulk', packetSize: 64 },
      ],
    }],
  },
];

test('CH340/CH341 divisor stays within 0.5% across standard Arduino & ESP32 baud rates', () => {
  for (const baud of [9600, 19200, 57600, 74880, 115200, 230400, 460800, 921600]) {
    const reg = ch341GetDivisor(baud);
    const actual = ch341ActualBaud(reg);
    const errPct = (Math.abs(actual - baud) / baud) * 100;
    assert.ok(errPct < 0.5, `baud ${baud} -> actual ${actual.toFixed(1)} (${errPct.toFixed(3)}%)`);
  }
});

test('FTDI baud encoding and multi-packet 2-byte status stripping', () => {
  assert.deepEqual(ftdiEncodeBaudRate(115200), { value: 26, index: 0 });
  assert.deepEqual(ftdiEncodeBaudRate(460800), { value: 0x4006, index: 0 });
  assert.deepEqual(ftdiEncodeBaudRate(921600), { value: 0x8003, index: 0 });
  assert.deepEqual(ftdiEncodeBaudRate(3000000), { value: 0x0000, index: 0 });

  const raw = new Uint8Array(64 + 5);
  raw[0] = 0x01; raw[1] = 0x60; raw[2] = 0x41; raw[63] = 0x42;
  raw[64] = 0x01; raw[65] = 0x60; raw[66] = 0x43; raw[68] = 0x45;
  const out = stripFtdiStatusBytes(raw, 64);
  assert.equal(out.length, 65);
  assert.equal(out[0], 0x41);
  assert.equal(out[61], 0x42);
  assert.equal(out[62], 0x43);
  assert.equal(out[64], 0x45);
  assert.equal(stripFtdiStatusBytes(new Uint8Array([0x01, 0x60]), 64).length, 0);
});

test('CH340 WebUSB driver preserves DTR/RTS independently and supports in-place setBaudRate', async () => {
  const dev = makeMockUsb(0x1a86, 0x7523, vendorIfaces, [new Uint8Array([0x14, 0x10])]);
  const port = new WebUSBSerialPort(dev);
  await port.open({ baudRate: 115200 });
  assert.equal(port.driverName, 'ch34x');
  await port.setSignals({ requestToSend: true });
  await port.setSignals({ dataTerminalReady: true });
  await port.setSignals({ requestToSend: false });
  await port.setBaudRate(460800);
  const w = port.writable.getWriter();
  await w.write(new Uint8Array([0x30, 0x20]));
  w.releaseLock();
  const r = port.readable.getReader();
  const { value } = await r.read();
  assert.deepEqual(Array.from(value), [0x14, 0x10]);
  await r.cancel();
  r.releaseLock();
  await port.close();
  const modemCtrls = dev.log.filter((x) => x[0] === 'ctrl' && x[3] === 0xa4).map((x) => x[4]);
  assert.deepEqual(modemCtrls, [0xff, 0xbf, 0x9f, 0xdf]);
});

test('CP2102, CDC-ACM (CH343/Espressif/Uno16U2), and FTDI WebUSB drivers initialize and transfer cleanly', async () => {
  // CP2102
  const cpDev = makeMockUsb(0x10c4, 0xea60, vendorIfaces);
  const cpPort = new WebUSBSerialPort(cpDev);
  await cpPort.open({ baudRate: 115200 });
  assert.equal(cpPort.driverName, 'cp210x');
  await cpPort.setSignals({ dataTerminalReady: false, requestToSend: true });
  await cpPort.setBaudRate(921600);
  await cpPort.close();
  assert.deepEqual(cpDev.log.filter((x) => x[0] === 'ctrl' && x[3] === 0x07).map((x) => x[4]), [0x0300, 0x0302]);
  assert.deepEqual(cpDev.log.filter((x) => x[0] === 'ctrl' && x[3] === 0x00).map((x) => x[4]), [1, 0]);

  // CDC-ACM (CH343/CH9102/Espressif/Arduino ATmega16U2)
  const cdcDev = makeMockUsb(0x1a86, 0x55d4, cdcIfaces);
  const cdcPort = new WebUSBSerialPort(cdcDev);
  await cdcPort.open({ baudRate: 115200 });
  assert.equal(cdcPort.driverName, 'cdc');
  await cdcPort.setSignals({ dataTerminalReady: true, requestToSend: false });
  await cdcPort.close();
  assert.deepEqual(cdcDev.log.filter((x) => x[0] === 'claim').map((x) => x[1]), [0, 1]);
  assert.deepEqual(cdcDev.log.filter((x) => x[0] === 'ctrl' && x[3] === 0x22).map((x) => x[4]), [0, 1]);

  // FTDI FT232R
  const ftdiDev = makeMockUsb(0x0403, 0x6001, vendorIfaces, [new Uint8Array([0x01, 0x60]), new Uint8Array([0x01, 0x60, 0x48, 0x49])]);
  const ftdiPort = new WebUSBSerialPort(ftdiDev);
  await ftdiPort.open({ baudRate: 115200 });
  assert.equal(ftdiPort.driverName, 'ftdi');
  const r = ftdiPort.readable.getReader();
  const { value } = await r.read();
  assert.deepEqual(Array.from(value), [0x48, 0x49]);
  await r.cancel();
  r.releaseLock();
  await ftdiPort.close();
});
