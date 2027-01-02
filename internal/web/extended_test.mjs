import test from 'node:test';
import assert from 'node:assert/strict';
import { sdkImage, partitionSHA256 } from './esp_fixture.mjs';
import { flashPico, flashMinima, flashR4WiFi, validateImage } from './static/extended-flasher.mjs';
import { PICO, MINIMA, R4_WIFI, flashRestriction, verifyEspModel, firmwareFilename } from './static/firmware.mjs';

function fixture(id) {
  const pico = id === PICO;
  const bytes = new Uint8Array(pico ? 1024 : 4160);
  const data = new DataView(bytes.buffer);
  if (pico) {
    for (let i=0; i<2; i++) {
      [0x0a324655,0x9e5d5157,0x2000,0x10000000+i*256,256,i,2,0xe48bff56].forEach((v,n) => data.setUint32(i*512+n*4,v,true));
      data.setUint32(i*512+508,0x0ab16f30,true);
    }
  } else {
    data.setUint32(0,0x20007f00,true);
    data.setUint32(4,0x4081,true);
  }
  return { baseFqbn:id, fullFqbn:id, archPool:'extended', ext:pico ? '.uf2' : '.bin', bytes,
    flashOffset:pico ? '0x10000000' : '0x4000' };
}

test('new transports are independent and unsupported browsers retain downloads', () => {
  assert.equal(flashRestriction(PICO, {}, {directory:true}), '');
  assert.equal(flashRestriction(MINIMA, {}, {usb:true}), '');
  assert.match(flashRestriction(PICO, {}, {hasWebSerial:true}), /UF2/);
  assert.match(flashRestriction(MINIMA, {}, {hasWebSerial:true}), /WebUSB/);
  assert.match(flashRestriction(R4_WIFI, {}, {usb:true}), /Web Serial/);
  assert.equal(firmwareFilename('Basic', fixture(PICO)), 'Basic-pico.uf2');
  const fw = fixture(MINIMA);
  assert.throws(() => validateImage(fw, R4_WIFI));
  fw.bytes[4] = 0;
  assert.throws(() => validateImage(fw, MINIMA));
});

test('Pico requires the RP2040 volume and every UF2 family and address before creating a file', async () => {
  let marker = 'Board-ID: RPI-RP2350', written = 0, locked = false;
  const fw = fixture(PICO);
  const port = { async getFileHandle(name, opts) {
    if (name === 'INFO_UF2.TXT') return {getFile: async () => ({ size: marker.length, text: async () => marker })};
    assert(locked && opts.create && name.endsWith('.UF2'));
    return {createWritable:async () => ({write: async b => {written += b.length;}, close:async () => {}})};
  }};
  const run = () => flashPico({fw, port, beforeWrite(){locked=true;}, onProgress(){}});
  await assert.rejects(run(), /BOOTSEL/);
  marker = 'Model: Raspberry Pi RP2\r\nBoard-ID: RPI-RP2\r\n';
  for (const pos of [28,524,1023]) {
    fw.bytes[pos] ^= 1;
    await assert.rejects(run(), /UF2/);
    fw.bytes[pos] ^= 1;
  }
  assert(!locked && written === 0);
  await run();
  assert.equal(written,1024);
});

test('Minima checks USB identity, DFU idle, transfer status, block order and manifestation', async () => {
  const fw = fixture(MINIMA);
  let state = 2, locked = false, block = 0, closed = false;
  const port = {vendorId:0x2341, productId:0x0069,
    configuration:{interfaces:[{interfaceNumber:0, alternate:{alternateSetting:0},
      alternates:[{alternateSetting:0,interfaceClass:254,interfaceSubclass:1,interfaceProtocol:2}]}]},
    async open(){}, async close(){closed=true;}, async claimInterface(){}, async releaseInterface(){},
    async controlTransferIn({request}) {
      assert.equal(request,3);
      const data = new DataView(Uint8Array.of(0,0,0,0,state,0).buffer);
      if (state === 4) state = 5;
      return {status:'ok',data};
    },
    async controlTransferOut({request,value}, b) {
      assert(locked && request === 1 && value === block++);
      assert.deepEqual(b, fw.bytes.subarray(value*64,value*64+64));
      state = b.length ? 4 : 8;
      return {status:'ok', bytesWritten:b.length};
    },
  };
  const run = () => flashMinima({fw,port,beforeWrite(){locked=true;},onProgress(){}});
  await assert.rejects(run(), /Minima/);
  port.productId = 0x0369;
  state = 10;
  await assert.rejects(run(), /DFU/);
  assert(!locked && closed);
  state = 2;
  await run();
  assert.equal(block,66);
  assert.equal(state,8);
});

test('R4 WiFi uses only the board bridge and waits for bootloader and page acknowledgements', async () => {
  for (const fault of ['port','version','ack','ok']) {
    let stream, locked = false, touched = false, reset = false, blocks = 0;
    const serial = {getInfo:() => ({usbVendorId:0x2341,usbProductId:fault==='port'?0x006d:0x1002}),
      async open({baudRate}) { assert.equal(baudRate,touched ? 230400 : 1200); touched=true; },
      async close(){},
      readable:new ReadableStream({start(c){stream=c;}}),
      writable:new WritableStream({write(b){
        const reply = value => stream.enqueue(new TextEncoder().encode(value));
        if (b.length === 4096) { assert(locked); blocks++; return; }
        const cmd = new TextDecoder().decode(b);
        if (cmd === 'N#') return reply('\n\r');
        if (cmd === 'V#') return reply(fault==='version' ? 'unknown' : 'Arduino Bootloader (SAM-BA extended) 2.0 [Arduino:IKXYZ]\n\r');
        assert(locked);
        if (cmd === 'X00000000#') return reply('X\n\r');
        if (cmd === 'S00000000,00001000#') return;
        if (cmd === 'Y00000000,00000000#') return reply('Y\n\r');
        if (cmd === 'K#') { reset=true; return; }
        assert.equal(cmd,blocks===1 ? 'Y00000000,00001000#' : 'Y00001000,00001000#');
        reply(fault==='ack' ? '!' : 'Y\n\r');
      }}),
    };
    const run = () => flashR4WiFi({fw:fixture(R4_WIFI),port:serial,beforeWrite(){locked=true;},onProgress(){}});
    if (fault === 'ok') await run();
    else await assert.rejects(run(), /UNO R4/);
    assert.equal(reset,fault==='ok');
    assert.equal(blocks,fault==='ok' ? 2 : fault==='ack' ? 1 : 0);
    assert.equal(touched,fault!=='port');
    assert(!serial.readable.locked && !serial.writable.locked);
  }
});

test('all 11 ESP variants reject wrong chip, capacity, offset and damaged image headers', async () => {
  for (const [chip, num, names] of [
    ['ESP32',0,['esp32cam','esp32doit-devkit-v1','esp32wrover','lolin32','nodemcu-32s']],
    ['ESP32-S3',9,['XIAO_ESP32S3']], ['ESP32-C3',5,['XIAO_ESP32C3']], ['ESP32-C6',13,['XIAO_ESP32C6']],
    ['ESP8266',0,['generic','nodemcuv2','d1_mini']],
  ]) for (const name of names) {
    const legacy = chip==='ESP8266';
    const app = legacy ? 4096 : 65536, boot = chip==='ESP32' ? 4096 : 0;
    const scheme = name === 'esp32cam' ? 'huge_app' : chip === 'ESP32-S3' ? 'default_8MB' : 'default';
    const bytes = legacy ? new Uint8Array(70000) : sdkImage(num, boot, chip === 'ESP32-S3' ? 0x30 : 0x20, scheme);
    if (legacy) {
      bytes[app] = bytes[boot] = 0xe9;
      bytes[3] = name==='generic' ? 0x20 : 0x40;
    }
    const fw = {bytes,baseFqbn:(legacy ? 'esp8266:esp8266:' : 'esp32:esp32:')+name,flashOffset:'0x0',ext:legacy ? '.bin' : '.merged.bin'};
    Object.assign(fw, {coreVersion:'3.3.13', partitionSHA256:partitionSHA256(bytes)});
    const run = (chipName=chip,size='8MB') => verifyEspModel(fw,{chip:{CHIP_NAME:chipName},detectFlashSize:async()=>size});
    await run();
    await assert.rejects(run(legacy?'ESP32':'ESP8266'));
    await assert.rejects(run(chip,'512KB'));
    fw.flashOffset = '0x1000';
    await assert.rejects(run());
    fw.flashOffset = '0x0';
    bytes[app] = 0;
    await assert.rejects(run());
  }
});
