// The portable format contains editable source and build settings only.
// Never deserialize UI state, transport handles, firmware or database keys.
export const SOURCE_NAME = /^(?!.*\.\.)[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}\.(ino|h|hpp|c|cpp)$/i;
export const LEGACY_KEY = 'acbe_cloud_ide_v1';
const FORMAT = 'ck-arduino-project';
const VERSION = 1;
const encoder = new TextEncoder();

export function boardMenusForCore(board, coreVersion) {
  const menus = board?.options_by_core?.[coreVersion || board.default_core_version];
  if (Array.isArray(menus)) return menus;
  return Array.isArray(board?.options) ? board.options : [];
}

export function projectName(value) {
  if (typeof value !== 'string' || !value.trim() || value.trim().length > 64 ||
      /[\u0000-\u001f\u007f]/.test(value)) throw new Error('项目名须为 1 到 64 个字符');
  return value.trim();
}

export function snapshot(name, data) {
  const out = {
    name: projectName(name), fqbn: data.fqbn, coreVersion: data.coreVersion || '',
    boardOptions: { ...data.boardOptions }, standardLink: data.standardLink === true,
    files: { ...data.files }, activeFile: data.activeFile,
  };
  if (data.editorMode === 'blocks') out.editorMode = 'blocks';
  if (record(data.blocksWorkspace) && record(data.blocksWorkspace.blocks)) {
    out.blocksWorkspace = JSON.parse(JSON.stringify(data.blocksWorkspace));
  }
  return out;
}

export function encodeProject(data) {
  return JSON.stringify({ format: FORMAT, version: VERSION, ...snapshot(data.name, data) }, null, 2);
}

function record(v) {
  return !!v && typeof v === 'object' && !Array.isArray(v);
}

// Legacy sketches may exceed today's compiler limits. Keep them editable.
export function legacyProject(raw) {
  const old = JSON.parse(raw);
  if (!record(old?.files) || typeof old.files['sketch.ino'] !== 'string' ||
      !Object.entries(old.files).every(([k, v]) => typeof v === 'string' &&
        /^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}\.(ino|h|hpp|c|cpp)$/i.test(k)))
    throw new Error('旧草稿格式异常，已保留原数据');
  return snapshot('原有草稿', {
    ...old, fqbn: typeof old.fqbn === 'string' ? old.fqbn : 'esp32:esp32:esp32s3',
    activeFile: Object.hasOwn(old.files, old.activeFile) ? old.activeFile : 'sketch.ino',
  });
}

export function decodeProject(text, { maxSourceFiles = 20, maxSourceBytes = 524288 } = {}) {
  let data;
  try { data = JSON.parse(text); } catch { throw new Error('项目文件不是完整的 JSON'); }
  if (data?.format !== FORMAT || data.version !== VERSION) throw new Error('无法识别的项目格式或版本');
  if (!record(data.files) || !Object.hasOwn(data.files, 'sketch.ino')) throw new Error('缺少 sketch.ino');
  const entries = Object.entries(data.files);
  if (entries.length > maxSourceFiles) throw new Error('项目文件数量超限');
  const names = new Set();
  let size = 0;
  for (const [k, v] of entries) {
    if (!SOURCE_NAME.test(k) || names.has(k.toLowerCase()) || typeof v !== 'string')
      throw new Error('含非法文件名、重名文件或无效源码');
    names.add(k.toLowerCase());
    size += encoder.encode(v).length;
    if (size > maxSourceBytes) throw new Error('导入源码总大小超限');
  }
  if (!Object.hasOwn(data.files, data.activeFile) || typeof data.activeFile !== 'string' ||
      typeof data.fqbn !== 'string' || !/^[\w.-]+:[\w.-]+:[\w.-]+$/.test(data.fqbn) ||
      typeof data.coreVersion !== 'string' || !/^[\w.-]{0,64}$/.test(data.coreVersion) ||
      typeof data.standardLink !== 'boolean' || !record(data.boardOptions) ||
      !Object.entries(data.boardOptions).every(([k, v]) => /^[a-z0-9][\w.-]{0,63}$/i.test(k) &&
        typeof v === 'string' && v.length <= 256)) throw new Error('项目的活动文件或板卡参数无效');
  if (data.editorMode !== undefined && data.editorMode !== 'code' && data.editorMode !== 'blocks') {
    throw new Error('项目的编辑模式字段无效');
  }
  if (data.blocksWorkspace !== undefined && data.blocksWorkspace !== null) {
    if (!record(data.blocksWorkspace) || !record(data.blocksWorkspace.blocks)) {
      throw new Error('项目的积木工作区数据无效');
    }
    if (encoder.encode(JSON.stringify(data.blocksWorkspace)).length > maxSourceBytes) {
      throw new Error('项目的积木数据大小超限');
    }
  }
  return snapshot(data.name, data);
}

function request(req) {
  return new Promise((resolve, reject) => {
    req.onsuccess = () => resolve(req.result);
    req.onerror = () => reject(req.error);
  });
}

export async function openProjects() {
  const open = indexedDB.open('ck-arduino-projects', 1);
  open.onupgradeneeded = () => {
    open.result.createObjectStore('projects', { keyPath: 'id', autoIncrement: true });
    open.result.createObjectStore('meta');
  };
  const db = await request(open);
  db.onversionchange = () => db.close();

  // Keep the version check, write and current-project pointer in one transaction.
  async function transact(mode, work) {
    const tx = db.transaction(['projects', 'meta'], mode);
    let value;
    const done = new Promise((resolve, reject) => {
      tx.oncomplete = () => resolve(value);
      tx.onabort = () => reject(tx.error || new Error('项目保存已中止'));
    });
    try {
      value = await work(tx.objectStore('projects'), tx.objectStore('meta'));
    } catch (err) {
      try { tx.abort(); } catch {}
      await done.catch(() => {});
      throw err;
    }
    return done;
  }
  async function write(projects, meta, data, previous) {
    const row = { ...snapshot(data.name, data), updated: Date.now(), revision: 1 };
    if (previous) {
      const saved = await request(projects.get(previous.id));
      if (saved?.revision === previous.revision) {
        row.id = previous.id;
        row.revision = previous.revision + 1;
      } else {
        // A different tab changed or removed the project. Preserve both edits.
        row.name = row.name.slice(0, 57) + ' · 冲突副本';
      }
    }
    row.id = await request(projects.put(row));
    await request(meta.put(row.id, 'active'));
    return row;
  }
  return {
    close: () => db.close(),
    start(initial) {
      return transact('readwrite', async (projects, meta) => {
        const id = await request(meta.get('active'));
        if (id != null) {
          const saved = await request(projects.get(id));
          if (saved) return saved;
        }
        return write(projects, meta, initial());
      });
    },
    save(data, previous = null) {
      return transact('readwrite', (projects, meta) => write(projects, meta, data, previous));
    },
    select(id) {
      return transact('readwrite', async (projects, meta) => {
        const saved = await request(projects.get(id));
        if (!saved) throw new Error('项目已在其他页面删除');
        await request(meta.put(id, 'active'));
        return saved;
      });
    },
    list() {
      return transact('readonly', async projects => {
        const rows = [];
        await new Promise((resolve, reject) => {
          const cur = projects.openCursor();
          cur.onerror = () => reject(cur.error);
          cur.onsuccess = () => {
            const cursor = cur.result;
            if (!cursor) return resolve();
            const { id, name, revision, updated, files, fqbn, editorMode } = cursor.value;
            rows.push({ id, name, revision, updated, fqbn, editorMode: editorMode || 'code', count: Object.keys(files).length });
            cursor.continue();
          };
        });
        return rows.sort((a, b) => b.updated - a.updated || b.id - a.id);
      });
    },
    remove(row, currentId) {
      return transact('readwrite', async (projects, meta) => {
        const saved = await request(projects.get(row.id));
        if (!saved || saved.revision !== row.revision) throw new Error('项目已变更，请重新打开列表确认');
        if (row.id === currentId) throw new Error('请先切换至其他项目');
        await request(projects.delete(row.id));
        if (await request(meta.get('active')) === row.id && await request(projects.get(currentId)))
          await request(meta.put(currentId, 'active'));
      });
    },
  };
}
