// Zero-dependency PKZIP reader/writer for multi-file Arduino sketches (.ino/.h/.hpp/.c/.cpp).
// Uses STORE on write for universal OS/IDE compatibility and supports STORE + DEFLATE on read.

const utf8Enc = new TextEncoder();
const utf8DecFatal = new TextDecoder('utf-8', { fatal: true });
let gbkDec = null;
try {
  gbkDec = new TextDecoder('gb18030', { fatal: true });
} catch {}

const CRC_TABLE = (() => {
  const table = new Uint32Array(256);
  for (let i = 0; i < 256; i++) {
    let c = i;
    for (let k = 0; k < 8; k++) {
      c = (c & 1) ? (0xedb88320 ^ (c >>> 1)) : (c >>> 1);
    }
    table[i] = c >>> 0;
  }
  return table;
})();

export function crc32(bytes) {
  let c = 0xffffffff;
  for (let i = 0; i < bytes.length; i++) {
    c = CRC_TABLE[(c ^ bytes[i]) & 0xff] ^ (c >>> 8);
  }
  return (c ^ 0xffffffff) >>> 0;
}

function dosDateTime(date = new Date()) {
  const year = Math.max(1980, Math.min(2107, date.getFullYear()));
  const dosTime = ((date.getHours() & 0x1f) << 11) |
    ((date.getMinutes() & 0x3f) << 5) |
    ((date.getSeconds() >> 1) & 0x1f);
  const dosDate = (((year - 1980) & 0x7f) << 9) |
    (((date.getMonth() + 1) & 0x0f) << 5) |
    (date.getDate() & 0x1f);
  return { dosTime, dosDate };
}

export function encodeZip(entries) {
  const now = dosDateTime();
  const localParts = [];
  const centralParts = [];
  let offset = 0;

  for (const entry of entries) {
    const cleanPath = String(entry.path || '').replace(/\\/g, '/').replace(/^\/+/, '');
    if (!cleanPath || cleanPath.includes('..')) throw new Error('无效的 ZIP 文件路径');
    const nameBytes = utf8Enc.encode(cleanPath);
    const dataBytes = entry.data instanceof Uint8Array
      ? entry.data
      : utf8Enc.encode(String(entry.data ?? ''));
    const crc = crc32(dataBytes);
    const { dosTime, dosDate } = entry.mtime ? dosDateTime(entry.mtime) : now;

    // Local File Header (30 bytes + name)
    const lh = new Uint8Array(30 + nameBytes.length);
    const lv = new DataView(lh.buffer);
    lv.setUint32(0, 0x04034b50, true);
    lv.setUint16(4, 20, true);          // version needed: 2.0
    lv.setUint16(6, 0x0800, true);      // UTF-8 filename flag
    lv.setUint16(8, 0, true);           // method 0: STORE
    lv.setUint16(10, dosTime, true);
    lv.setUint16(12, dosDate, true);
    lv.setUint32(14, crc, true);
    lv.setUint32(18, dataBytes.length, true);
    lv.setUint32(22, dataBytes.length, true);
    lv.setUint16(26, nameBytes.length, true);
    lv.setUint16(28, 0, true);
    lh.set(nameBytes, 30);

    // Central Directory Header (46 bytes + name)
    const ch = new Uint8Array(46 + nameBytes.length);
    const cv = new DataView(ch.buffer);
    cv.setUint32(0, 0x02014b50, true);
    cv.setUint16(4, 20, true);
    cv.setUint16(6, 20, true);
    cv.setUint16(8, 0x0800, true);
    cv.setUint16(10, 0, true);
    cv.setUint16(12, dosTime, true);
    cv.setUint16(14, dosDate, true);
    cv.setUint32(16, crc, true);
    cv.setUint32(20, dataBytes.length, true);
    cv.setUint32(24, dataBytes.length, true);
    cv.setUint16(28, nameBytes.length, true);
    cv.setUint16(30, 0, true);
    cv.setUint16(32, 0, true);
    cv.setUint16(34, 0, true);
    cv.setUint16(36, 0, true);
    cv.setUint32(38, 0, true);
    cv.setUint32(42, offset, true);
    ch.set(nameBytes, 46);

    localParts.push(lh, dataBytes);
    centralParts.push(ch);
    offset += lh.length + dataBytes.length;
  }

  const centralSize = centralParts.reduce((n, p) => n + p.length, 0);
  const eocd = new Uint8Array(22);
  const ev = new DataView(eocd.buffer);
  ev.setUint32(0, 0x06054b50, true);
  ev.setUint16(4, 0, true);
  ev.setUint16(6, 0, true);
  ev.setUint16(8, entries.length, true);
  ev.setUint16(10, entries.length, true);
  ev.setUint32(12, centralSize, true);
  ev.setUint32(16, offset, true);
  ev.setUint16(20, 0, true);

  const out = new Uint8Array(offset + centralSize + 22);
  let pos = 0;
  for (const p of localParts) { out.set(p, pos); pos += p.length; }
  for (const p of centralParts) { out.set(p, pos); pos += p.length; }
  out.set(eocd, pos);
  return out;
}

async function inflateRawBounded(compressed, maxBytes) {
  if (typeof DecompressionStream !== 'function') {
    throw new Error('当前浏览器不支持解压 DEFLATE 压缩包，请先解压后再导入');
  }
  const ds = new DecompressionStream('deflate-raw');
  const writer = ds.writable.getWriter();
  const writeDone = writer.write(compressed).then(() => writer.close());
  const reader = ds.readable.getReader();
  const chunks = [];
  let total = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      total += value.byteLength;
      if (total > maxBytes) {
        await reader.cancel();
        throw new Error('ZIP 解压后体积超限，已停止导入');
      }
      chunks.push(value);
    }
    await writeDone;
  } catch (err) {
    writeDone.catch(() => {});
    throw err;
  }
  const out = new Uint8Array(total);
  let pos = 0;
  for (const c of chunks) { out.set(c, pos); pos += c.byteLength; }
  return out;
}

function decodeZipName(nameBytes, isUtf8) {
  if (isUtf8) return utf8DecFatal.decode(nameBytes);
  try { return utf8DecFatal.decode(nameBytes); } catch {}
  if (gbkDec) {
    try { return gbkDec.decode(nameBytes); } catch {}
  }
  return new TextDecoder('utf-8').decode(nameBytes);
}

export async function decodeZip(input, { maxEntries = 300, maxTotalBytes = 4 * 1024 * 1024 } = {}) {
  const bytes = input instanceof Uint8Array ? input : new Uint8Array(input);
  if (bytes.length < 22) throw new Error('不是有效的 ZIP 压缩包');
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);

  // Locate End of Central Directory (supports optional trailing archive comment up to 64 KiB)
  let eocdPos = -1;
  const minPos = Math.max(0, bytes.length - 65557);
  for (let i = bytes.length - 22; i >= minPos; i--) {
    if (view.getUint32(i, true) === 0x06054b50) {
      const commentLen = view.getUint16(i + 20, true);
      if (i + 22 + commentLen === bytes.length) {
        eocdPos = i;
        break;
      }
    }
  }
  if (eocdPos < 0) throw new Error('ZIP 压缩包结构不完整或已损坏');

  const diskNum = view.getUint16(eocdPos + 4, true);
  const cdDisk = view.getUint16(eocdPos + 6, true);
  const entryCount = view.getUint16(eocdPos + 10, true);
  const cdSize = view.getUint32(eocdPos + 12, true);
  const cdOffset = view.getUint32(eocdPos + 16, true);
  if (diskNum !== 0 || cdDisk !== 0 || entryCount === 0xffff || cdOffset === 0xffffffff || cdSize === 0xffffffff) {
    throw new Error('暂不支持分卷或 ZIP64 压缩包，请解压后直接导入源码文件');
  }
  if (entryCount > maxEntries) {
    throw new Error(`ZIP 内文件数量过多（>${maxEntries}），请解压后仅导入源码目录`);
  }
  if (cdOffset + cdSize > eocdPos) {
    throw new Error('ZIP 目录区偏移越界或已损坏');
  }

  const results = [];
  let pos = cdOffset;
  let totalUncompressed = 0;

  for (let idx = 0; idx < entryCount; idx++) {
    if (pos + 46 > cdOffset + cdSize || view.getUint32(pos, true) !== 0x02014b50) {
      throw new Error('ZIP 目录记录损坏');
    }
    const flags = view.getUint16(pos + 8, true);
    const method = view.getUint16(pos + 10, true);
    const expectedCrc = view.getUint32(pos + 16, true);
    const compSize = view.getUint32(pos + 20, true);
    const uncompSize = view.getUint32(pos + 24, true);
    const nameLen = view.getUint16(pos + 28, true);
    const extraLen = view.getUint16(pos + 30, true);
    const commentLen = view.getUint16(pos + 32, true);
    const localOffset = view.getUint32(pos + 42, true);

    const nameEnd = pos + 46 + nameLen;
    if (nameEnd + extraLen + commentLen > cdOffset + cdSize) {
      throw new Error('ZIP 目录条目越界');
    }
    const rawPath = decodeZipName(bytes.subarray(pos + 46, nameEnd), (flags & 0x0800) !== 0);
    pos = nameEnd + extraLen + commentLen;

    const normPath = rawPath.replace(/\\/g, '/');
    if (normPath.endsWith('/')) continue; // directory marker
    if (flags & 1) throw new Error('暂不支持加密 ZIP 压缩包，请先解压后再导入');

    if (localOffset + 30 > bytes.length || view.getUint32(localOffset, true) !== 0x04034b50) {
      throw new Error(`ZIP 条目 ${normPath} 文件头损坏`);
    }
    const lhNameLen = view.getUint16(localOffset + 26, true);
    const lhExtraLen = view.getUint16(localOffset + 28, true);
    const dataStart = localOffset + 30 + lhNameLen + lhExtraLen;
    const dataEnd = dataStart + compSize;
    if (dataEnd > bytes.length) throw new Error(`ZIP 条目 ${normPath} 数据不完整`);

    const remainingBudget = maxTotalBytes - totalUncompressed;
    if (uncompSize > remainingBudget) {
      throw new Error('ZIP 解压后总大小超限，请解压后仅导入源码文件');
    }

    const compressed = bytes.subarray(dataStart, dataEnd);
    let data;
    if (method === 0) {
      data = compressed.slice();
    } else if (method === 8) {
      data = await inflateRawBounded(compressed, remainingBudget);
    } else {
      throw new Error(`ZIP 使用了不支持的压缩算法（method=${method}），请解压后导入`);
    }
    if (crc32(data) !== expectedCrc) {
      throw new Error(`ZIP 内文件 ${normPath} 校验失败（已损坏）`);
    }
    totalUncompressed += data.byteLength;
    results.push({ path: normPath, bytes: data });
  }
  return results;
}

export function sanitizeSketchFolderName(name) {
  const cleaned = String(name || '')
    .trim()
    .replace(/[\\/:*?"<>|\u0000-\u001f\u007f]+/g, '_')
    .replace(/^\.+|\.+$/g, '')
    .trim()
    .slice(0, 48);
  return cleaned || 'sketch';
}

// Package all project source files into an Arduino-IDE-compatible folder inside a .zip.
export function exportArduinoZip(projectData) {
  const files = projectData?.files || {};
  const folder = sanitizeSketchFolderName(projectData?.name);
  const names = Object.keys(files).sort((a, b) => (a === 'sketch.ino' ? -1 : b === 'sketch.ino' ? 1 : a.localeCompare(b)));

  // Desktop Arduino IDE opens <folder>/<folder>.ino directly without asking to move files.
  const targetMainIno = `${folder}.ino`;
  const collides = names.some(n => n !== 'sketch.ino' && n.toLowerCase() === targetMainIno.toLowerCase());
  const folderRoot = collides ? 'sketch' : folder;
  const mainInoName = collides ? 'sketch.ino' : targetMainIno;

  const entries = names.map(name => ({
    path: `${folderRoot}/${name === 'sketch.ino' ? mainInoName : name}`,
    data: files[name] ?? '',
  }));
  return {
    filename: `${folder}.zip`,
    bytes: encodeZip(entries),
  };
}

const JUNK_SEGMENTS = new Set(['__macosx', '.git', '.svn', '.vscode', '.pio', 'build', 'node_modules']);
const JUNK_BASENAMES = new Set(['.ds_store', 'thumbs.db', 'desktop.ini']);
const SOURCE_EXT_RE = /\.(ino|h|hpp|c|cpp)$/i;

export function isIgnoredPath(relPath) {
  const segs = String(relPath || '').replace(/\\/g, '/').split('/').filter(Boolean);
  if (!segs.length) return true;
  for (let i = 0; i < segs.length; i++) {
    const low = segs[i].toLowerCase();
    if (segs[i] === '..' || segs[i] === '.') return true;
    if (i < segs.length - 1 && (JUNK_SEGMENTS.has(low) || low.startsWith('.'))) return true;
    if (i === segs.length - 1 && (JUNK_BASENAMES.has(low) || low.startsWith('.'))) return true;
  }
  return false;
}

// Pick the active sketch directory from a flat or nested set of { path, bytes } entries
// (works identically for ZIP extraction and local directory picker / folder drag-drop).
export function extractProjectEntries(rawEntries, { fallbackName = '' } = {}) {
  const valid = [];
  let ckprojEntry = null;

  for (const item of rawEntries) {
    const norm = String(item.path || '').replace(/\\/g, '/').replace(/^\/+/, '');
    if (isIgnoredPath(norm)) continue;
    const slash = norm.lastIndexOf('/');
    const dir = slash >= 0 ? norm.slice(0, slash) : '';
    const base = slash >= 0 ? norm.slice(slash + 1) : norm;
    if (!base) continue;
    if (/\.ckproj\.json$/i.test(base) && !ckprojEntry) {
      ckprojEntry = { dir, base, bytes: item.bytes };
    }
    if (SOURCE_EXT_RE.test(base)) {
      valid.push({ dir, base, depth: dir ? dir.split('/').length : 0, bytes: item.bytes });
    }
  }

  if (!valid.length && ckprojEntry) {
    return { kind: 'ckproj', text: utf8DecFatal.decode(ckprojEntry.bytes) };
  }
  if (!valid.length) {
    throw new Error('未找到 .ino / .h / .hpp / .c / .cpp 源码文件');
  }

  const inoItems = valid.filter(e => /\.ino$/i.test(e.base));
  let selectedDir = null;

  if (inoItems.length > 0) {
    // Choose the shallowest directory containing an .ino file (skips nested examples/ sketches).
    const minDepth = Math.min(...inoItems.map(e => e.depth));
    const shallowDirs = [...new Set(inoItems.filter(e => e.depth === minDepth).map(e => e.dir))];
    if (shallowDirs.length > 1) {
      const preview = shallowDirs.slice(0, 3).map(d => d || '(根目录)').join('、');
      throw new Error(`发现多个并列工程目录（${preview}），请先解压并选择其中单个工程`);
    }
    selectedDir = shallowDirs[0];
  } else {
    // Header/source-only pack (e.g. DualRx.h + DualRx.cpp)
    const dirs = [...new Set(valid.map(e => e.dir))];
    if (dirs.length > 1) {
      const minDepth = Math.min(...valid.map(e => e.depth));
      const shallowDirs = [...new Set(valid.filter(e => e.depth === minDepth).map(e => e.dir))];
      if (shallowDirs.length > 1) {
        throw new Error('源码分散在多个子目录中，请先选择包含源码的单个文件夹');
      }
      selectedDir = shallowDirs[0];
    } else {
      selectedDir = dirs[0];
    }
  }

  const picked = valid.filter(e => e.dir === selectedDir);
  const skippedOtherDirs = valid.length - picked.length;
  const dirLabel = selectedDir ? selectedDir.split('/').pop() : '';
  return {
    kind: 'sources',
    hasSketch: picked.some(e => /\.ino$/i.test(e.base)),
    suggestedName: dirLabel || fallbackName,
    skippedOtherDirs,
    entries: picked.map(e => ({ name: e.base, bytes: e.bytes })),
  };
}

export async function extractProjectFromZip(zipBytes, { maxSourceBytes = 524288, fallbackName = '' } = {}) {
  const entries = await decodeZip(zipBytes, {
    maxEntries: 300,
    maxTotalBytes: Math.max(maxSourceBytes * 6, 3 * 1024 * 1024),
  });
  return extractProjectEntries(entries, { fallbackName });
}
