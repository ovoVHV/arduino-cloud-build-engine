import test from 'node:test';
import assert from 'node:assert/strict';
import { validateBoardLayout, verifyEspModel } from './static/firmware.mjs';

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
    const bytes = new Uint8Array(70000);
    bytes[boot] = bytes[65536] = 0xe9;
    bytes[boot+12] = bytes[65536+12] = id;
    bytes[boot+3] = 0x40;
    bytes.set([0xaa,0x50,0,0,0,0,1,0,0,0,16,0],0x8000);
    bytes.set([0xaa,0x50,1,0,0,0,255,0,0,0,1,0],0x8020);
    bytes.set([0xeb,0xeb],0x8040);
    const fw = {bytes, baseFqbn:'esp32:esp32:'+name.toLowerCase().replace('-',''),boardOptions:{FlashSize:'16M'},flashOffset:'0x0',ext:'.merged.bin'};
    let reads = 0;
    const run = size => verifyEspModel(fw,{chip:{CHIP_NAME:name},detectFlashSize:async()=>{reads++;return size;}});
    await assert.rejects(run('4MB'),/16 MB/);
    await assert.rejects(run(undefined));
    await run('16MB');
    bytes[0x8028] = 1;
    await assert.rejects(run('32MB'));
    assert.equal(reads, 3);
  }
});
