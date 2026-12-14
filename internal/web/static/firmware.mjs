const verified = new Map();

export function snapshotTarget(board, options) {
  return Object.freeze({
    fqbn: board.base_fqbn,
    baseFqbn: board.base_fqbn,
    archPool: board.arch_pool,
    flashOffset: board.flash_offset || '0x0',
    ext: board.firmware_ext,
    displayName: board.display_name || board.base_fqbn,
    boardOptions: Object.freeze({ ...options }),
  });
}

async function fetchVerified(fw) {
  const expected = fw.sha256;
  if (!/^[a-f0-9]{64}$/.test(expected) || !Number.isSafeInteger(fw.size) || fw.size <= 0) {
    throw new Error('任务缺少有效的固件摘要或长度');
  }
  const cached = verified.get(expected);
  if (cached && cached.length === fw.size) {
    fw.delivery = { local: true };
    return cached.slice();
  }

  if (!globalThis.crypto?.subtle) throw new Error('无法在浏览器校验 SHA-256，请使用 HTTPS');
  const start = performance.now();
  const resp = await fetch(`/v1/jobs/${fw.jobId}/firmware`);
  if (!resp.ok) throw new Error(`下载固件失败 HTTP ${resp.status}`);
  const header = resp.headers.get('X-Firmware-SHA256');
  if (header && header !== expected) throw new Error('下载响应与任务的 SHA-256 不一致');
  const bytes = new Uint8Array(await resp.arrayBuffer());
  if (bytes.length !== fw.size) throw new Error('固件长度与任务不一致');
  const received = performance.now();
  const hash = await globalThis.crypto.subtle.digest('SHA-256', bytes);
  const actual = Array.from(new Uint8Array(hash), b => b.toString(16).padStart(2, '0')).join('');
  if (actual !== expected) throw new Error('固件 SHA-256 校验不一致');
  fw.delivery = { download: received - start, sha: performance.now() - received };
  verified.set(expected, bytes.slice());
  if (verified.size > 10) verified.delete(verified.keys().next().value);
  return bytes;
}

// Prefetch and a concurrent download share one verification. A failed attempt can be retried.
export function ensureFirmware(fw, render) {
  if (fw.bytes) return Promise.resolve(fw);
  if (fw.pending) return fw.pending;
  render('active');
  fw.pending = fetchVerified(fw).then(bytes => {
    fw.bytes = bytes;
    render('done');
    return fw;
  }, err => {
    render('error');
    throw err;
  }).finally(() => { fw.pending = null; });
  return fw.pending;
}
