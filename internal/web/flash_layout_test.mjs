import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { join } from 'node:path';
import { espImage, sdkImage, sealTable, partitionSHA256 } from './esp_fixture.mjs';
import { validateBoardLayout, verifyEspModel } from './static/firmware.mjs';

const exported = process.env.ACBE_TEST_LAYOUT_EXPORT;
if (exported) {
  for (const [scheme, chip, mb] of [['app3M_fat9M_16MB','S3',16],['huge_app','C3',4],['defaultffat','S3',4]]) {
    for (const mode of ['cli','standard','warmup','split']) {
      test('SDK image: '+scheme+' '+mode, async () => {
        const bytes = await readFile(join(exported, scheme+'-'+mode+'.merged.bin'));
        const files = await verifyEspModel({bytes, baseFqbn:'esp32:esp32:esp32'+chip.toLowerCase(), boardOptions:{FlashSize:mb+'M',PartitionScheme:scheme},
          partitionSHA256:partitionSHA256(bytes), coreVersion:process.env.ACBE_TEST_LAYOUT_CORE,
          flashOffset:'0x0', ext:'.merged.bin'}, {chip:{CHIP_NAME:'ESP32-'+chip},detectFlashSize:async()=>mb+'MB'});
        assert.deepEqual(files.map(f => f.address), [0,0x8000,0xe000,0x10000]);
      });
    }
  }
}

test('reject oversized layouts even when FlashSize or PartitionScheme is implicit', () => {
  const menus = [{key:'FlashSize',default:'4M'}, {key:'PartitionScheme',default:'default',min_flash_mb:{default:4,fatflash:16}}];
  assert.throws(() => validateBoardLayout(menus,{PartitionScheme:'fatflash'}), /16 MB/);
  assert.throws(() => validateBoardLayout(menus,{FlashSize:'2M'}));
  validateBoardLayout(menus,{PartitionScheme:'fatflash', FlashSize:'16M'});
  menus.push({key:'USBMode',default:'hwcdc'});
  assert.throws(() => validateBoardLayout(menus,{DFUOnBoot:'dfu'}), /USB-OTG/);
  assert.throws(() => validateBoardLayout(menus,{FlashMode:'opi'}), /OPI PSRAM/);
  validateBoardLayout(menus,{DFUOnBoot:'dfu',USBMode:'default',FlashMode:'opi',PSRAM:'opi'});
});

test('generic ESP images: verify boot address, full table and physical capacity before writing', async () => {
  for (const [name, id, boot] of [['ESP32',0,4096],['ESP32-S2',2,4096],['ESP32-S3',9,0],['ESP32-C3',5,0],['ESP32-C5',23,8192],['ESP32-C6',13,0]]) {
    const bytes = sdkImage(id, boot, 0x40);
    const fw = {bytes, baseFqbn:'esp32:esp32:'+name.toLowerCase().replace('-',''),boardOptions:{FlashSize:'16M'},flashOffset:'0x0',ext:'.merged.bin'};
    Object.assign(fw, {coreVersion:'3.3.13', partitionSHA256:partitionSHA256(bytes)});
    let reads = 0;
    const run = size => verifyEspModel(fw,{chip:{CHIP_NAME:name},detectFlashSize:async()=>{reads++;return size;}});
    await assert.rejects(run('4MB'),/16 MB/);
    await assert.rejects(run(undefined));
    await run('16MB');
    new DataView(bytes.buffer).setUint32(0x8004, 0x1000000, true);
    sealTable(bytes);
    await assert.rejects(run('32MB'));
    assert.equal(reads, 3);
  }
});

test('bad partition geometry, app length and checksums stop before probing hardware', async () => {
  let reads = 0;
  const loader = {chip:{CHIP_NAME:'ESP32-S3'}, detectFlashSize:async()=>{ reads++; return '16MB'; }};
  for (const [offset, value] of [
    [0,0], [32,1], [64,0], [28,0x8000], [0x8028,0x2000], [0x8004,0x12001], [0x8002,0x10000000], [0x8022,1], [0x8022,0x1100],
    [0x8028,4095], [0x1001c,8192], [0x1001c,0xfffffffc], [0x10000,0xe9],
    [0x10020,1], [0x10ff0,1], [0x11000,0], [0x8040,0xffffffff], [0x8050,0], [0x8060,0],
  ]) {
    const bytes = espImage(9, 0, 0x40);
    new DataView(bytes.buffer).setUint32(offset, value, true);
    if (offset < 0x8040) sealTable(bytes);
    const fw = {bytes, baseFqbn:'esp32:esp32:esp32s3',boardOptions:{FlashSize:'16M'},flashOffset:'0x0',ext:'.merged.bin'};
    await assert.rejects(verifyEspModel(fw, loader), /未写入/, 'offset '+offset.toString(16));
  }
  assert.equal(reads, 0);
});
