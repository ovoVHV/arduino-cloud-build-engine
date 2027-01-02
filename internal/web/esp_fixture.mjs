import { createHash } from 'node:crypto';

export function sealTable(bytes) {
  bytes.set(createHash('md5').update(bytes.subarray(0x8000, 0x8040)).digest(), 0x8050);
}

// Independent reference checksums, an exact-fit 4 KiB app and erased tail.
export function espImage(id, boot, flashCode) {
  const bytes = new Uint8Array(0x12000);
  const view = new DataView(bytes.buffer);
  bytes[boot] = 0xe9;
  bytes[boot+1] = 1;
  bytes[boot+3] = flashCode;
  bytes[boot+12] = id;
  bytes[boot+23] = 1;
  view.setUint32(boot+28, 16, true);
  bytes[boot+63] = 0xef;
  bytes.set(createHash('sha256').update(bytes.subarray(boot, boot+64)).digest(), boot+64);
  bytes.fill(0xff, boot+96, 0x8000);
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

export function partitionSHA256(bytes) {
  return createHash('sha256').update(bytes.subarray(0x8000,0x8c00)).digest('hex');
}

// Independent SDK-equivalent tables; no production code used to seal them.
export function sdkImage(id, boot, flashCode, scheme = 'default') {
  const bytes = espImage(id, boot, flashCode);
  bytes.fill(0xff, 0x8000, 0x10000);
  const view = new DataView(bytes.buffer);
  let pos = 0x8000;
  const entry = (label, type, sub, start, size) => {
    bytes.fill(0, pos, pos+32);
    bytes.set([0xaa,0x50,type,sub], pos);
    view.setUint32(pos+4, start, true);
    view.setUint32(pos+8, size, true);
    bytes.set(Buffer.from(label), pos+12);
    pos += 32;
  };
  const storage = scheme === 'storage_4MB', huge = scheme === 'huge_app', big = scheme === 'default_8MB';
  if (storage) {
    entry('app0',0,0,0x10000,0x200000);
    entry('nvs',1,2,0x210000,0x100000);
  } else {
    entry('nvs',1,2,0x9000,0x5000);
    entry('otadata',1,0,0xe000,0x2000);
    const size = huge ? 0x300000 : big ? 0x330000 : 0x140000;
    entry('app0',0,0x10,0x10000,size);
    if (!huge) entry('app1',0,0x11,0x10000+size,size);
  }
  const end = big ? 0x7f0000 : 0x3f0000;
  const start = huge || storage ? 0x310000 : big ? 0x670000 : 0x290000;
  entry('spiffs',1,0x82,start,end-start);
  entry('coredump',1,3,end,0x10000);
  bytes.set([0xeb,0xeb],pos);
  bytes.set(createHash('md5').update(bytes.subarray(0x8000,pos)).digest(),pos+16);
  bytes.set([1,0,0,0],0xe000);
  bytes.set([0x9a,0x98,0x43,0x47],0xe01c);
  bytes.fill(0,0xf000,0xf004);
  return bytes;
}
