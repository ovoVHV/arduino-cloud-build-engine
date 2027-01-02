import {
  LEGACY_KEY, boardMenusForCore, decodeProject, encodeProject, legacyProject, openProjects, projectName, snapshot,
} from './projects.mjs?v=3';
import { trackEvent } from './telemetry.mjs?v=5';
import { setupSharing } from './project-share.mjs?v=1';
import { exportArduinoZip, extractProjectFromZip, extractProjectEntries } from './zip.mjs?v=1';
import { prepareStandaloneProject } from './resources.mjs?v=6';

const $ = id => document.getElementById(id);
const RECOVERY_PREFIX = 'ck-project-pending:';
const recoveryKey = RECOVERY_PREFIX + crypto.getRandomValues(new Uint32Array(4)).join('-');
const UNTITLED = '未命名项目';
const blank = 'void setup() {\n  \n}\n\nvoid loop() {\n  \n}\n';

function download(name, text, type) {
  downloadBytes(name, new Blob([text], { type }));
}

function downloadBytes(name, data, type = 'application/octet-stream') {
  const blob = data instanceof Blob ? data : new Blob([data], { type });
  const a = document.createElement('a');
  a.href = URL.createObjectURL(blob);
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

export function createProjectUI({ state, apply, toast, onImportHelpers, beforeManualSnapshot, shareInputs }) {
  const dialog = $('projectsDialog');
  const title = $('projectTitle');
  let db, current, pending, saving, switching = false, error = '';
  let sharing;
  let recoveryWritten = false;
  const read = (name = current.name) => snapshot(name, {
    ...state,
    standardLink: $('standardLinkChk')?.checked,
    // Draft edits, manual saves and exports must all keep the handwritten build target.
    ...state.protectedBuild,
    editorMode: state.protectedBuild ? 'code' : state.editorMode,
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
    const note = $('blocksSaved');
    note.textContent = label;
    note.dataset.state = mode;
    note.title = detail;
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
    beforeManualSnapshot?.();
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
  async function change(operation, shared = false) {
    if (switching || state.busy) {
      const note = '请等待当前操作完成再切换项目';
      if (shared) throw new Error(note);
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
      const modeNotice = apply(current);
      saved();
      dialog.close();
      toast(modeNotice || (shared ? '分享项目已另存到本机 · ' : '已打开 · ') + row.name);
    } catch (err) {
      const note = err.name === 'QuotaExceededError' ? '存储空间不足，请先导出项目' : err.message;
      if (shared) throw new Error(note);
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

  function validateDecodedProject(data) {
    const board = state.boards.find(b => b.base_fqbn === data.fqbn);
    if (state.boards.length && !board) throw new Error('当前不支持此开发板，请检查项目文件');
    if (board?.core_versions?.length && data.coreVersion &&
        !board.core_versions.some(c => c.version === data.coreVersion))
      throw new Error('此内核版本不可用，未导入');
    const menus = boardMenusForCore(board, data.coreVersion);
    if (board && Object.entries(data.boardOptions).some(([k, v]) =>
      !menus.some(o => o.key === k && o.choices.some(c => c.value === v))))
      throw new Error('项目包含当前开发板不支持的配置，未导入');
    return data;
  }

  function exportCurrentZip(nameOverride) {
    try {
      const targetName = (nameOverride != null ? nameOverride : (dialog.open ? title.value : current.name)) || current.name;
      const data = read(targetName);
      const { filename, bytes } = exportArduinoZip(data);
      const fileCount = Object.keys(data.files || {}).length;
      downloadBytes(filename, bytes, 'application/zip');
      trackEvent('project_export', { boardFqbn: state.fqbn, coreVersion: state.coreVersion, meta: { file_count: fileCount, format: 'zip' } });
      const msg = `已打包导出 ${filename}（含 ${fileCount} 个文件），解压后可直接用 Arduino IDE 打开`;
      if (dialog.open) message(msg); else toast(msg);
    } catch (err) {
      if (dialog.open) message(err.message, true); else toast(err.message);
    }
  }

  async function importFiles(fileList, { fromFolder = false } = {}) {
    const list = Array.from(fileList || []).filter(Boolean);
    if (!list.length) return;
    const reportError = (err) => {
      const txt = '导入失败 · ' + (err?.message || String(err));
      if (dialog.open) message(txt, true); else toast(txt);
    };
    const commitNewProject = async (data, extraNote = '') => {
      await create(data);
      trackEvent('project_import', { boardFqbn: data.fqbn, meta: { file_count: Object.keys(data.files || {}).length } });
      if (extraNote) toast(extraNote);
    };

    try {
      const single = list.length === 1 && !fromFolder ? list[0] : null;

      // 1. Full project backup (.ckproj.json / .json)
      if (single && /\.json$/i.test(single.name)) {
        if (single.size > state.maxSourceBytes * 6 + 65536) throw new Error('项目文件过大');
        const text = new TextDecoder('utf-8', { fatal: true }).decode(await single.arrayBuffer());
        const data = validateDecodedProject(decodeProject(text, state));
        await commitNewProject(data);
        return;
      }

      // 2. ZIP archive (.zip)
      if (single && /\.zip$/i.test(single.name)) {
        if (single.size > Math.max(state.maxSourceBytes * 8, 4 * 1024 * 1024)) throw new Error('ZIP 文件过大（上限 4 MB）');
        const zipBytes = new Uint8Array(await single.arrayBuffer());
        const fallback = single.name.replace(/\.zip$/i, '').slice(0, 64) || UNTITLED;
        const extracted = await extractProjectFromZip(zipBytes, { maxSourceBytes: state.maxSourceBytes, fallbackName: fallback });
        if (extracted.kind === 'ckproj') {
          const data = validateDecodedProject(decodeProject(extracted.text, state));
          await commitNewProject(data);
          return;
        }
        if (extracted.hasSketch) {
          const prepared = prepareStandaloneProject(extracted.entries, {
            maxSourceFiles: state.maxSourceFiles,
            maxSourceBytes: state.maxSourceBytes,
            fallbackName: extracted.suggestedName || fallback,
          });
          const data = {
            ...read(prepared.name),
            editorMode: 'code',
            blocksWorkspace: null,
            files: prepared.files,
            activeFile: 'sketch.ino',
          };
          const notes = [];
          if (prepared.convertedGbk > 0) notes.push(`已自动将 ${prepared.convertedGbk} 个 GBK 文件转为 UTF-8`);
          if (extracted.skippedOtherDirs > 0) notes.push(`已自动跳过 ${extracted.skippedOtherDirs} 个子目录杂文件`);
          await commitNewProject(data, notes.length ? `已导入 ${prepared.name}（${notes.join('；')}）` : '');
          return;
        }
        if (onImportHelpers) {
          if (dialog.open) dialog.close();
          await onImportHelpers(extracted.entries);
          return;
        }
        throw new Error('ZIP 中未找到 .ino 主程序文件');
      }

      // 3. Entire local folder (webkitdirectory or folder drag-drop)
      if (fromFolder) {
        const candidates = list.filter(f => /\.(ino|h|hpp|c|cpp|json)$/i.test(f.name) && f.size <= state.maxSourceBytes * 6 + 65536);
        if (!candidates.length) throw new Error('所选文件夹中未找到 .ino / .h / .hpp / .c / .cpp 文件');
        const rawEntries = await Promise.all(candidates.map(async f => ({
          path: f._relPath || f.webkitRelativePath || f.name,
          bytes: new Uint8Array(await f.arrayBuffer()),
        })));
        const firstRel = rawEntries[0].path.split('/')[0] || UNTITLED;
        const extracted = extractProjectEntries(rawEntries, { fallbackName: firstRel });
        if (extracted.kind === 'ckproj') {
          const data = validateDecodedProject(decodeProject(extracted.text, state));
          await commitNewProject(data);
          return;
        }
        if (extracted.hasSketch) {
          const prepared = prepareStandaloneProject(extracted.entries, {
            maxSourceFiles: state.maxSourceFiles,
            maxSourceBytes: state.maxSourceBytes,
            fallbackName: extracted.suggestedName || firstRel,
          });
          const data = {
            ...read(prepared.name),
            editorMode: 'code',
            blocksWorkspace: null,
            files: prepared.files,
            activeFile: 'sketch.ino',
          };
          const notes = [];
          if (prepared.convertedGbk > 0) notes.push(`已自动将 ${prepared.convertedGbk} 个 GBK 文件转为 UTF-8`);
          if (extracted.skippedOtherDirs > 0) notes.push(`已忽略 ${extracted.skippedOtherDirs} 个无关子目录文件`);
          await commitNewProject(data, notes.length ? `已导入文件夹 ${prepared.name}（${notes.join('；')}）` : '');
          return;
        }
        if (onImportHelpers) {
          if (dialog.open) dialog.close();
          await onImportHelpers(extracted.entries);
          return;
        }
        throw new Error('所选文件夹中未找到 .ino 主程序文件');
      }

      // 4. Multi-select or single source files (.ino + .h + .hpp + .c + .cpp)
      if (list.some(f => /\.(zip|json)$/i.test(f.name))) {
        throw new Error('导入 .zip 或 .ckproj.json 时请每次选择单个压缩包/项目文件');
      }
      const rawItems = await Promise.all(list.map(async f => {
        if (f.size > state.maxSourceBytes) throw new Error(`${f.name} 大小超过限制`);
        return { name: f.name, bytes: new Uint8Array(await f.arrayBuffer()) };
      }));
      const hasIno = rawItems.some(it => /\.ino$/i.test(it.name));
      if (hasIno) {
        const prepared = prepareStandaloneProject(rawItems, {
          maxSourceFiles: state.maxSourceFiles,
          maxSourceBytes: state.maxSourceBytes,
          fallbackName: UNTITLED,
        });
        const data = {
          ...read(prepared.name),
          editorMode: 'code',
          blocksWorkspace: null,
          files: prepared.files,
          activeFile: 'sketch.ino',
        };
        await commitNewProject(data, prepared.convertedGbk > 0 ? `已导入 ${prepared.name}（已自动将 ${prepared.convertedGbk} 个 GBK 文件转为 UTF-8）` : '');
        return;
      }

      // Helper files only (.h / .hpp / .c / .cpp) selected via "导入项目" -> add/update into current project
      if (onImportHelpers) {
        if (dialog.open) dialog.close();
        await onImportHelpers(rawItems);
        return;
      }
      throw new Error('请同时勾选主 .ino 文件，或使用左侧「导入本地文件」添加头文件');
    } catch (err) {
      reportError(err);
    }
  }

  function wire() {
    sharing = setupSharing({
      snapshot() {
        if (switching || state.busy) throw new Error('请等待当前操作完成再分享');
        beforeManualSnapshot?.();
        if (!state.boards.length) throw new Error('开发板信息不可用，请稍后重试');
        // Share what Compile uses, never the hidden handwritten source behind a block preview.
        const { files, coreVersion, standardLink } = shareInputs();
        const data = snapshot(dialog.open ? title.value : current.name, {
          ...state, files, coreVersion, standardLink,
          activeFile: state.editorMode === 'blocks' ? 'sketch.ino' : state.activeFile,
        });
        return JSON.parse(encodeProject(validateDecodedProject(data)));
      },
      async importCopy(raw) {
        if (!state.boards.length) throw new Error('未能读取开发板配置，请刷新重试');
        const data = validateDecodedProject(decodeProject(JSON.stringify(raw), state));
        await change(() => db.save(data), true);
      },
    });
    window.addEventListener('hashchange', sharing.receive);
    $('saveProjectBtn').onclick = manualSave;
    $('projectsBtn').onclick = async () => {
      if (switching) return;
      beforeManualSnapshot?.();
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
      ...read(UNTITLED), editorMode: state.editorMode, blocksWorkspace: null,
      files: { 'sketch.ino': state.editorMode === 'blocks' ? '' : blank }, activeFile: 'sketch.ino',
    });
    $('exportZip').onclick = () => exportCurrentZip(title.value);
    $('exportProject').onclick = () => {
      try {
        const data = read(title.value);
        download(data.name + '.ckproj.json', encodeProject(data), 'application/json;charset=utf-8');
        trackEvent('project_export', { boardFqbn: state.fqbn, coreVersion: state.coreVersion, meta: { file_count: Object.keys(data.files || {}).length, format: 'ckproj' } });
        message('已下载完整项目备份 (.ckproj.json)，含全部源码与板卡配置');
      } catch (err) { message(err.message, true); }
    };
    $('exportSource').onclick = () => {
      download(state.activeFile, state.files[state.activeFile], 'text/plain;charset=utf-8');
      trackEvent('project_export', { boardFqbn: state.fqbn, coreVersion: state.coreVersion, meta: { file_count: 1, format: 'single' } });
      message('已下载 ' + state.activeFile + '（仅当前文件）');
    };
    $('importProject').onclick = () => $('projectInput').click();
    $('projectInput').onchange = e => {
      const files = [...e.target.files];
      e.target.value = '';
      importFiles(files);
    };
    $('importFolder').onclick = () => $('folderInput').click();
    $('folderInput').onchange = e => {
      const files = [...e.target.files];
      e.target.value = '';
      importFiles(files, { fromFolder: true });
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
      const fresh = read(UNTITLED);
      // Only the first visit via the blocks entry starts without a sample sketch.
      if (new URL(location.href).searchParams.get('mode') === 'blocks' && !location.hash.startsWith('#share=')) {
        fresh.files['sketch.ino'] = '';
      }
      return fresh;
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

  return { init, save, create, openSources, exportZip: exportCurrentZip, importFiles, downloadText: download,
    receiveShare: () => sharing.receive() };
}
