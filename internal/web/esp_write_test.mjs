import test from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { inflateSync } from 'node:zlib';
import { ESPLoader } from './static/esptool.bundle.js';
import { writeEspFirmware, verifyEspModel } from './static/firmware.mjs';
import { sdkImage, partitionSHA256 } from './esp_fixture.mjs';

const md5 = bytes => createHash('md5').update(bytes).digest('hex');
function firmware(scheme='huge_app', padded=false) {
  const classic = scheme === 'storage_4MB';
  const raw = sdkImage(classic ? 0 : 9,classic ? 4096 : 0,0x20,scheme);
  const bytes = new Uint8Array(padded ? 0x400000 : raw.length).fill(0xff);
  bytes.set(raw);
  return {bytes, baseFqbn:classic ? 'esp32:esp32:esp32' : 'esp32:esp32:esp32s3', coreVersion:'3.3.13', flashOffset:'0x0',
    boardOptions:{PartitionScheme:scheme, FlashSize:'4M'}, ext:'.merged.bin', partitionSHA256:partitionSHA256(bytes)};
}

// Exercise the shipped compressor and flash commands. Only the chip/transport
// is simulated, including 4 KiB erase granularity and device-side readback.
function device(fw) {
  const flash = Buffer.alloc(0x400000,0x5a);
  flash.set(fw.bytes.subarray(0x8000,0x8c00),0x8000);
  const writes = [];
  const loader = Object.create(ESPLoader.prototype);
  Object.assign(loader, {
    chip:fw.baseFqbn.endsWith('s3') ? {CHIP_NAME:'ESP32-S3',BOOTLOADER_FLASH_OFFSET:0} : {CHIP_NAME:'ESP32',BOOTLOADER_FLASH_OFFSET:4096},
    IS_STUB:true, FLASH_WRITE_SIZE:16384,
    detectFlashSize:async()=>'4MB', debug(){}, info(){}, eraseFlash:async()=>flash.fill(0xff),
    flashMd5sum:async(addr,n)=>md5(flash.subarray(addr,addr+n)),
    async flashDeflBegin(n,compressed,addr) {
      writes.push({n,addr,chunks:[]});
      return Math.ceil(compressed/this.FLASH_WRITE_SIZE);
    },
    async flashDeflBlock(chunk) { writes.at(-1).chunks.push(chunk); },
    async flashDeflFinish() {
      const {n,addr,chunks} = writes.at(-1);
      const data = inflateSync(Buffer.concat(chunks));
      assert.equal(n,data.length);
      assert.deepEqual(data, Buffer.from(fw.bytes.subarray(addr,addr+n)));
      assert.equal(addr%4096,0);
      flash.fill(0xff,addr,addr+Math.ceil(n/4096)*4096);
      flash.set(data,addr);
    },
  });
  return {loader,flash,writes};
}

const opts = {eraseAll:false, beforeWrite(){}, progress(){}, confirmChange:()=>assert.fail('unexpected prompt')};
for (const padded of [false,true]) {
  test('bundled esptool skips NVS, filesystem and padding: padded='+padded, async () => {
    const fw = firmware('huge_app',padded);
    const {loader,flash,writes} = device(fw);
    await writeEspFirmware(fw,loader,opts);
    assert.deepEqual(writes.map(w=>[w.addr,w.n]), [[0,96],[0x8000,3072],[0xe000,8192],[0x10000,4096]]);
    for (const [lo,hi] of [[0x9000,0xe000],[0x11000,0x310000],[0x310000,0x400000]]) {
      assert.ok(flash.subarray(lo,hi).every(x=>x===0x5a));
    }
  });
}
test('factory layout does not write orphan OTA initialization bytes', async () => {
  const fw = firmware('storage_4MB',true);
  const {loader,flash,writes} = device(fw);
  await writeEspFirmware(fw,loader,opts);
  assert.deepEqual(writes.map(w=>w.addr), [4096,0x8000,0x10000]);
  assert.ok(flash.subarray(0x9000,0x10000).every(x=>x===0x5a));
  assert.ok(flash.subarray(0x210000).every(x=>x===0x5a));
});
test('changed layout requires consent, failed device check prevents writes', async () => {
  const fw = firmware(), {loader,writes,flash} = device(fw);
  flash.set(firmware('default').bytes.subarray(0x8000,0x8c00),0x8000);
  await assert.rejects(writeEspFirmware(fw,loader,{...opts,confirmChange:()=>false}), /已取消/);
  const probe = loader.flashMd5sum;
  loader.flashMd5sum = async()=>{throw Error('disconnected');};
  await assert.rejects(writeEspFirmware(fw,loader,opts), /无法核对/);
  assert.equal(writes.length,0);
  loader.flashMd5sum = probe;
  await writeEspFirmware(fw,loader,{...opts,confirmChange:msg=>msg.includes('数据丢失')});
  assert.equal(writes.length,4);
});
test('valid default table substituted for huge_app, corrupt boot and wrong artifact digest all fail', async () => {
  const fw = firmware('default'), {loader} = device(fw);
  await verifyEspModel(fw,loader);
  fw.boardOptions.PartitionScheme = 'huge_app';
  await assert.rejects(verifyEspModel(fw,loader),/分区表/);
  for (const change of [f=>f.bytes.fill(0,0,0x8000), f=>f.bytes[32]++, f=>f.bytes[64]++, f=>f.bytes[0xe000]++,
    f=>f.partitionSHA256='', f=>f.coreVersion='unknown']) {
    const f = firmware();
    change(f);
    await assert.rejects(verifyEspModel(f,loader),/未写入/);
  }
});
