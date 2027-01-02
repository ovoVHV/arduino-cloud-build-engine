import { createHash } from 'node:crypto';

export function sealTable(bytes) {
  bytes.set(createHash('md5').update(bytes.subarray(0x8000, 0x8040)).digest(), 0x8050);
}

// Independent reference checksums, an exact-fit 4 KiB app and erased tail.
export function espImage(id, boot, flashCode) {
  const bytes = new Uint8Array(0x12000);
  const view = new DataView(bytes.buffer);
  bytes[boot] = 0xe9;
  bytes[boot+3] = flashCode;
  bytes[boot+12] = id;
  bytes.set([0xaa,0x50,1,2,0,0x10,1,0,0,0x10],0x8000);
  bytes.set([0xaa,0x50,0,0,0,0,1,0,0,0x10],0x8020);
  bytes.fill(0xff, 0x8040, 0x8c00);
  bytes.set([0xeb,0xeb],0x8040);
  sealTable(bytes);
  bytes.set([0xe9, 1], 0x10000);
  bytes[0x1000c] = id;
  bytes[0x10017] = 1;
  view.setUint32(0x1001c, 4096-80, true);
  bytes[0x10fdf] = 0xef;
  bytes.set(createHash('sha256').update(bytes.subarray(0x10000, 0x10fe0)).digest(), 0x10fe0);
  bytes.fill(0xff, 0x11000);
  return bytes;
}
