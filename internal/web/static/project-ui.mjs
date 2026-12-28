import {
  LEGACY_KEY, decodeProject, encodeProject, legacyProject, openProjects, projectName, snapshot,
} from './projects.mjs?v=2';
import { trackEvent } from './telemetry.mjs?v=4';

const $ = id => document.getElementById(id);
const RECOVERY_PREFIX = 'ck-project-pending:';
const recoveryKey = RECOVERY_PREFIX + crypto.getRandomValues(new Uint32Array(4)).join('-');
const UNTITLED = '未命名项目';
const blank = 'void setup() {\n  \n}\n\nvoid loop() {\n  \n}\n';

function download(name, text, type) {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(new Blob([text], { type }));
  a.download = name.replace(/[\\/:*?"<>|]/g, '_');
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(a.href), 30000);
}

// A tab can disappear before an IndexedDB transaction completes. Recover an
// uncommitted snapshot as a separate project; never roll back a newer version.
async function recoverInterrupted(db, active) {
  let keys;
  try { keys = Object.keys(localStorage).filter(k => k.startsWith(RECOVERY_PREFIX)); }
  catch { return active; }
  for (const key of keys) {
    try {
      const data = JSON.parse(localStorage.getItem(key));
      if (encodeProject(active) !== encodeProject(data)) {
        active = await db.save({ ...data, name: data.name.slice(0, 58) + ' · 恢复' });
      }
      localStorage.removeItem(key);
    } catch { /* Leave the original recovery entry intact. */ }
  }
  return active;
}

export function createProjectUI({ state, apply, toast }) {
  const dialog = $('projectsDialog');
  const title = $('projectTitle');
  let db, current, pending, saving, switching = false, error = '';
  let recoveryWritten = false;
  const read = (name = current.name) => snapshot(name, {
    ...state,
    editorMode: state.blocksProtectedCode ? 'code' : state.editorMode,
    standardLink: $('standardLinkChk')?.checked,
  });

  function message(text, failed = false) {
    $('projectMessage').textContent = text;
    $('projectMessage').classList.toggle('error', failed);
  }

  function status(mode, label, detail) {
    $('projectName').textContent = current.name;
    $('projectsBtn').title = current.name + ' · 管理、导入和导出项目';
    $('saveProjectBtn').dataset.state = mode;
    $('saveProjectBtn').title = detail;
    $('saveState').textContent = label;
    if (dialog.open && mode === 'failed') message(detail, true);
  }

  function saved() {
    error = '';
    status('saved', '已存本机', '已保存到本机浏览器 · 点击或按 Ctrl / ⌘ + S 再次保存');
  }

  function failed(e) {
    const reason = e?.name === 'QuotaExceededError' ? '本机存储空间不足' : '浏览器存储不可用';
    const warn = reason + '，未保存！请从“项目”导出完整项目';
    if (error !== warn) toast(warn);
    error = warn;
    status('failed', '未保存', error);
  }

  function backup() {
    if (!pending) return;
    try {
      localStorage.setItem(recoveryKey, JSON.stringify(pending));
      recoveryWritten = true;
    } catch {}
  }

  // One transaction in flight per editor. Coalesce keystrokes while it commits.
  async function drain() {
    try {
      while (pending) {
        const data = pending;
        const row = await db.save(data, current);
        if (row.id !== current.id) {
          toast('其他页面已修改或删除此项目，当前编辑已另存为冲突副本');
          if (pending !== data) pending.name = row.name;
        }
        current = row;
        if (pending === data) pending = null;
      }
      if (recoveryWritten) {
        try { localStorage.removeItem(recoveryKey); recoveryWritten = false; } catch {}
      }
      saved();
      return true;
    } catch (err) {
      failed(err);
      return false;
    } finally {
      saving = null;
    }
  }

  function save() {
    if (!current || switching) return Promise.resolve(false);
    pending = read();
    if (!db) { failed(); return Promise.resolve(false); }
    status('pending', '保存中', '正在保存到此浏览器');
    if (!saving) saving = drain();
    return saving;
  }

  async function manualSave() {
    if (await save()) {
      trackEvent('project_save', { boardFqbn: state.fqbn, coreVersion: state.coreVersion, meta: { file_count: Object.keys(state.files || {}).length } });
      toast('已保存到本机浏览器 · ' + current.name);
    }
    else if (error) toast(error);
  }

  async function refreshList() {
    const list = $('projectList');
    list.replaceChildren();
    if (!db) return;
    const rows = await db.list();
    for (const row of rows) {
      const item = document.createElement('div');
      item.className = 'local-project';
      const info = document.createElement('div');
      const name = document.createElement('strong');
      name.textContent = row.name;
      const details = document.createElement('small');
      details.textContent = [row.editorMode === 'blocks' ? '积木' : '代码', row.fqbn.split(':').pop(), row.count + ' 个文件',
        new Date(row.updated).toLocaleString('zh-CN', { hour12: false })].join(' · ');
      info.append(name, details);
      item.append(info);
      if (row.id === current.id) {
        const marker = document.createElement('span');
        marker.setAttribute('aria-current', 'true');
        marker.textContent = '当前项目';
        item.append(marker);
      } else {
        const open = document.createElement('button');
        open.className = 'btn';
        open.textContent = '打开';
        open.onclick = () => {
          trackEvent('project_open', { boardFqbn: row.fqbn, meta: { file_count: row.count || 1 } });
          change(() => db.select(row.id));
        };
        const remove = document.createElement('button');
        remove.className = 'btn project-delete';
        remove.textContent = '删除';
        remove.onclick = async () => {
          if (switching || !confirm('要删除本机项目“' + row.name + '”及其全部文件吗？删除后无法撤销。')) return;
          try {
            await db.remove(row, current.id);
            await refreshList();
            message('已删除本机项目');
          } catch (err) { message(err.message, true); }
        };
        item.append(open, remove);
      }
      list.append(item);
    }
  }

  // Do not change the editor until the old draft and the new project are safe.
  async function change(operation) {
    if (switching || state.busy) {
      const note = '请等待当前操作完成再切换项目';
      if (dialog.open) message(note, true); else toast(note);
      return;
    }
    switching = true;
    const regions = document.querySelectorAll('.workspace, .topbar');
    regions.forEach(el => { el.inert = true; });
    dialog.inert = true;
    try {
      if (saving) await saving;
      if (pending || !db) throw new Error(error || '请先保存当前项目');
      const row = await operation();
      current = row;
      apply(current);
      saved();
      dialog.close();
      toast('已打开 · ' + row.name);
    } catch (err) {
      const note = err.name === 'QuotaExceededError' ? '存储空间不足，请先导出项目' : err.message;
      if (dialog.open) message(note, true); else toast(note);
    } finally {
      switching = false;
      dialog.inert = false;
      regions.forEach(el => { el.inert = false; });
    }
  }

  function create(data) {
    return change(() => db.save(data));
  }

  async function importFile(file) {
    if (!file) return;
    try {
      if (file.size > state.maxSourceBytes * 6 + 65536) throw new Error('项目文件过大');
      const text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer());
      let data;
      if (/\.ino$/i.test(file.name)) {
        if (file.size > state.maxSourceBytes) throw new Error('源码大小超限');
        data = { ...read(file.name.slice(0, -4).slice(0, 64) || UNTITLED),
          editorMode: 'code', blocksWorkspace: null,
          files: { 'sketch.ino': text }, activeFile: 'sketch.ino' };
      } else {
        data = decodeProject(text, state);
        const board = state.boards.find(b => b.base_fqbn === data.fqbn);
        if (state.boards.length && !board) throw new Error('当前不支持此开发板，请检查项目文件');
        if (board?.core_versions?.length && data.coreVersion &&
            !board.core_versions.some(c => c.version === data.coreVersion))
          throw new Error('此内核版本不可用，未导入');
        if (board && Object.entries(data.boardOptions).some(([k, v]) =>
          !board.options?.some(o => o.key === k && o.choices.some(c => c.value === v))))
          throw new Error('项目包含当前开发板不支持的配置，未导入');
      }
      if (dialog.open) {
        await create(data);
        trackEvent('project_import', { boardFqbn: data.fqbn, meta: { file_count: Object.keys(data.files || {}).length } });
      }
    } catch (err) { message('导入失败 · ' + err.message, true); }
  }

  function wire() {
    $('saveProjectBtn').onclick = manualSave;
    $('projectsBtn').onclick = async () => {
      if (switching) return;
      title.value = current.name;
      dialog.showModal();
      message(error, !!error);
      try {
        if (saving) await saving;
        await refreshList();
      } catch { message('本机项目列表读取失败，请先导出当前项目', true); }
    };
    $('closeProjects').onclick = () => dialog.close();
    $('renameProject').onclick = async () => {
      try {
        current.name = projectName(title.value);
        if (await save()) {
          title.value = current.name;
          message('已保存到本机浏览器');
          await refreshList();
        }
      } catch (err) { message(err.message, true); }
    };
    title.onkeydown = e => {
      if (!e.isComposing && e.key === 'Enter') { e.preventDefault(); $('renameProject').click(); }
    };
    $('copyProject').onclick = () => {
      try {
        const name = projectName(title.value);
        create(read(name === current.name ? name.slice(0, 58) + ' · 副本' : name));
      } catch (err) { message(err.message, true); }
    };
    $('newProject').onclick = () => create({
      ...read(UNTITLED), editorMode: 'code', blocksWorkspace: null, files: { 'sketch.ino': blank }, activeFile: 'sketch.ino',
    });
    $('exportProject').onclick = () => {
      try {
        const data = read(title.value);
        download(data.name + '.ckproj.json', encodeProject(data), 'application/json;charset=utf-8');
        trackEvent('project_export', { boardFqbn: state.fqbn, coreVersion: state.coreVersion, meta: { file_count: Object.keys(data.files || {}).length } });
        message('已请求下载完整项目，请检查浏览器下载记录');
      } catch (err) { message(err.message, true); }
    };
    $('exportSource').onclick = () => {
      download(state.activeFile, state.files[state.activeFile], 'text/plain;charset=utf-8');
      trackEvent('project_export', { boardFqbn: state.fqbn, coreVersion: state.coreVersion, meta: { file_count: 1 } });
      message('已请求下载 ' + state.activeFile + '，仅含当前文件');
    };
    $('importProject').onclick = () => $('projectInput').click();
    $('projectInput').onchange = e => {
      const file = e.target.files[0];
      e.target.value = '';
      importFile(file);
    };
    document.addEventListener('keydown', e => {
      if ((e.ctrlKey || e.metaKey) && !e.altKey && e.key?.toLowerCase() === 's') {
        e.preventDefault();
        if (dialog.open) $('renameProject').click(); else manualSave();
      }
    });
    window.addEventListener('pagehide', backup);
    document.addEventListener('visibilitychange', () => { if (document.hidden) backup(); });
    window.addEventListener('beforeunload', e => {
      if (pending && error) { e.preventDefault(); e.returnValue = true; }
    });
  }

  async function init() {
    const initial = () => {
      let raw;
      try { raw = localStorage.getItem(LEGACY_KEY); } catch {}
      if (raw) {
        try { return legacyProject(raw); }
        catch { toast('旧版草稿无法读取，原数据已保留。请检查浏览器站点存储。'); }
      }
      return read(UNTITLED);
    };
    try {
      db = await openProjects();
      current = await recoverInterrupted(db, await db.start(initial));
      saved();
    } catch (err) {
      db?.close();
      db = null;
      try { current = initial(); } catch { current = read(UNTITLED); }
      failed(err);
    }
    apply(current, true);
    wire();
  }

  function openSources(name, files, extra = {}) {
    return create({ ...read(name), editorMode: 'code', blocksWorkspace: null, files, activeFile: 'sketch.ino', ...extra });
  }

  return { init, save, create, openSources };
}
