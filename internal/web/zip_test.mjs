import test from 'node:test';
import assert from 'node:assert/strict';
import { deflateRawSync } from 'node:zlib';
import {
  crc32,
  decodeZip,
  encodeZip,
  exportArduinoZip,
  extractProjectEntries,
  extractProjectFromZip,
} from './static/zip.mjs';
import {
  decodeSourceBytes,
  prepareStandaloneProject,
  readSources,
} from './static/resources.mjs';

const enc = new TextEncoder();

// Helper to craft a real DEFLATE (method 8) ZIP archive (mirrors Windows/macOS/GitHub ZIPs)
function buildDeflateZip(items, { flags = 0x0800, fakeUncompSize = null } = {}) {
  const localParts = [];
  const centralParts = [];
  let offset = 0;
  for (const { path, data } of items) {
    const nameBytes = enc.encode(path);
    const raw = data instanceof Uint8Array ? data : enc.encode(data);
    const comp = deflateRawSync(raw);
    const crc = crc32(raw);
    const uncompSize = fakeUncompSize != null ? fakeUncompSize : raw.length;

    const lh = new Uint8Array(30 + nameBytes.length);
    const lv = new DataView(lh.buffer);
    lv.setUint32(0, 0x04034b50, true);
    lv.setUint16(4, 20, true);
    lv.setUint16(6, flags, true);
    lv.setUint16(8, 8, true); // DEFLATE
    lv.setUint32(14, crc, true);
    lv.setUint32(18, comp.length, true);
    lv.setUint32(22, uncompSize, true);
    lv.setUint16(26, nameBytes.length, true);
    lh.set(nameBytes, 30);

    const ch = new Uint8Array(46 + nameBytes.length);
    const cv = new DataView(ch.buffer);
    cv.setUint32(0, 0x02014b50, true);
    cv.setUint16(4, 20, true);
    cv.setUint16(6, 20, true);
    cv.setUint16(8, flags, true);
    cv.setUint16(10, 8, true); // DEFLATE
    cv.setUint32(16, crc, true);
    cv.setUint32(20, comp.length, true);
    cv.setUint32(24, uncompSize, true);
    cv.setUint16(28, nameBytes.length, true);
    cv.setUint32(42, offset, true);
    ch.set(nameBytes, 46);

    localParts.push(lh, comp);
    centralParts.push(ch);
    offset += lh.length + comp.length;
  }
  const cdSize = centralParts.reduce((n, p) => n + p.length, 0);
  const eocd = new Uint8Array(22);
  const ev = new DataView(eocd.buffer);
  ev.setUint32(0, 0x06054b50, true);
  ev.setUint16(8, items.length, true);
  ev.setUint16(10, items.length, true);
  ev.setUint32(12, cdSize, true);
  ev.setUint32(16, offset, true);
  const out = new Uint8Array(offset + cdSize + 22);
  let pos = 0;
  for (const p of localParts) { out.set(p, pos); pos += p.length; }
  for (const p of centralParts) { out.set(p, pos); pos += p.length; }
  out.set(eocd, pos);
  return out;
}

test('exportArduinoZip and extractProjectFromZip round-trip Chinese multi-file projects cleanly', async () => {
  const project = {
    name: '老人智能助手',
    files: {
      'sketch.ino': '#include "DualRx.h"\nvoid setup() { DualRx::begin(); }\nvoid loop() {}\n',
      'DualRx.h': '#pragma once\nnamespace DualRx { inline void begin() {} }\n',
      'helper.cpp': '#include "DualRx.h"\nint helperVal() { return 42; }\n',
    },
  };
  const { filename, bytes } = exportArduinoZip(project);
  assert.equal(filename, '老人智能助手.zip');

  const rawEntries = await decodeZip(bytes);
  assert.deepEqual(
    rawEntries.map(e => e.path),
    ['老人智能助手/老人智能助手.ino', '老人智能助手/DualRx.h', '老人智能助手/helper.cpp'],
  );

  const extracted = await extractProjectFromZip(bytes, { fallbackName: 'fallback' });
  assert.equal(extracted.kind, 'sources');
  assert.equal(extracted.hasSketch, true);
  assert.equal(extracted.suggestedName, '老人智能助手');

  const prepared = prepareStandaloneProject(extracted.entries, { fallbackName: extracted.suggestedName });
  assert.equal(prepared.name, '老人智能助手');
  assert.deepEqual(prepared.files, project.files);
  assert.equal(prepared.convertedGbk, 0);
});

test('decodeZip handles real DEFLATE archives, ignores macOS/GitHub junk, and verifies CRC-32', async () => {
  const zipBytes = buildDeflateZip([
    { path: '__MACOSX/MyBot/._MyBot.ino', data: 'junk' },
    { path: 'MyBot/.DS_Store', data: 'junk' },
    { path: 'MyBot/README.md', data: '# docs' },
    { path: 'MyBot/MyBot.ino', data: 'void setup(){}\nvoid loop(){}\n' },
    { path: 'MyBot/DualRx.h', data: '#pragma once\n' },
    { path: 'MyBot/examples/demo/demo.ino', data: 'void setup(){}\n' },
  ]);

  const extracted = await extractProjectFromZip(zipBytes);
  assert.equal(extracted.kind, 'sources');
  assert.equal(extracted.hasSketch, true);
  assert.equal(extracted.skippedOtherDirs, 1);
  assert.deepEqual(extracted.entries.map(e => e.name).sort(), ['DualRx.h', 'MyBot.ino']);

  // Corrupt 1 byte inside compressed stream or CRC -> must fail closed
  const tampered = zipBytes.slice();
  const decoded = await decodeZip(zipBytes);
  assert.equal(decoded.length, 6);
  // Flip CRC bit in Central Directory
  const eocdOffset = tampered.length - 22;
  const cdOffset = new DataView(tampered.buffer).getUint32(eocdOffset + 16, true);
  tampered[cdOffset + 16] ^= 0xff;
  await assert.rejects(decodeZip(tampered), /校验失败/);
});

test('decodeZip rejects encrypted archives, ZIP bombs (including lying headers), and ambiguous peer sketches', async () => {
  const encrypted = buildDeflateZip([{ path: 'a.ino', data: 'void setup(){}' }], { flags: 0x0801 });
  await assert.rejects(decodeZip(encrypted), /加密/);

  const bomb = buildDeflateZip(
    [{ path: 'bomb.ino', data: 'A'.repeat(20000) }],
    { fakeUncompSize: 10 }, // lying header claims 10 bytes, actual inflated is 20,000 bytes
  );
  await assert.rejects(decodeZip(bomb, { maxTotalBytes: 4096 }), /超限/);

  const twoProjects = encodeZip([
    { path: 'projA/a.ino', data: 'void setup(){}' },
    { path: 'projB/b.ino', data: 'void setup(){}' },
  ]);
  await assert.rejects(extractProjectFromZip(twoProjects), /多个并列工程目录/);
});

test('extractProjectEntries handles helper-only packs and embedded .ckproj.json cleanly', () => {
  const helpersOnly = extractProjectEntries([
    { path: 'driver_pack/DualRx.h', bytes: enc.encode('#pragma once\n') },
    { path: 'driver_pack/DualRx.cpp', bytes: enc.encode('#include "DualRx.h"\n') },
  ]);
  assert.equal(helpersOnly.kind, 'sources');
  assert.equal(helpersOnly.hasSketch, false);
  assert.deepEqual(helpersOnly.entries.map(e => e.name), ['DualRx.h', 'DualRx.cpp']);

  const ckprojOnly = extractProjectEntries([
    { path: 'backup/my.ckproj.json', bytes: enc.encode('{"format":"ck-arduino-project"}') },
  ]);
  assert.equal(ckprojOnly.kind, 'ckproj');
  assert.match(ckprojOnly.text, /ck-arduino-project/);
});

test('decodeSourceBytes strips UTF-8 BOM, auto-converts GBK, and readSources supports opt-in overwrite', async () => {
  const bomBytes = new Uint8Array([0xef, 0xbb, 0xbf, ...enc.encode('#include <Arduino.h>\n')]);
  const bomDecoded = decodeSourceBytes(bomBytes, 'sketch.ino');
  assert.equal(bomDecoded.text, '#include <Arduino.h>\n');
  assert.equal(bomDecoded.encoding, 'utf-8');

  // GBK bytes for "// 老人\nvoid setup(){}\n" -> 老人 = 0xC0 0xCF 0xC8 0xCB
  const gbkBytes = new Uint8Array([
    0x2f, 0x2f, 0x20, 0xc0, 0xcf, 0xc8, 0xcb, 0x0a,
    ...enc.encode('void setup(){}\n'),
  ]);
  const gbkDecoded = decodeSourceBytes(gbkBytes, '老人.ino');
  assert.equal(gbkDecoded.encoding, 'gbk');
  assert.equal(gbkDecoded.text, '// 老人\nvoid setup(){}\n');

  const prepared = prepareStandaloneProject([
    { name: '老人智能助手.ino', bytes: gbkBytes },
    { name: 'DualRx.h', bytes: enc.encode('#pragma once\n') },
  ]);
  assert.equal(prepared.name, '老人智能助手');
  assert.equal(prepared.convertedGbk, 1);
  assert.equal(prepared.files['sketch.ino'], '// 老人\nvoid setup(){}\n');
  assert.equal(prepared.files['DualRx.h'], '#pragma once\n');

  // readSources default still rejects duplicates; opt-in allowOverwrite permits updating existing files
  const f = (name, text) => Object.assign(new Blob([text]), { name });
  const state = { files: { 'sketch.ino': 'main', 'DualRx.h': 'old' }, maxSourceFiles: 3, maxSourceBytes: 100 };
  await assert.rejects(readSources([f('DualRx.h', 'new')], state), /重名/);
  const updated = await readSources([f('DualRx.h', 'new')], state, false, { allowOverwrite: true });
  assert.deepEqual(updated, { 'DualRx.h': 'new' });
});
