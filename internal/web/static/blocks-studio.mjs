// Lazy-loaded graphical block programming workspace for CK Arduino Studio.
// Only fetched & initialized when the user activates Block Mode (0 KB overhead for Code Mode).

import { getBoardProfile, supportsBlocks } from './blocks-boards.mjs?v=5';
import { createArduinoGenerator, buildToolbox, checkWorkspacePins, refreshPinFields, searchToolboxBlocks } from './blocks-arduino.mjs?v=9';
import { BLOCK_TEMPLATES, createStarterWorkspace } from './blocks-templates.mjs?v=8';
import { setupBlockLibrary, setupDevicePanel, styleToolbox, classroomToolbox } from './blocks-panel.mjs?v=2';
import { moduleFor } from './blocks-catalog.mjs?v=1';
import { highlightCpp } from './highlighter.js?v=2';

let runtimePromise = null;

function loadScriptOnce(src) {
  return new Promise((resolve, reject) => {
    const existing = document.querySelector(`script[data-ck-src="${src}"]`);
    if (existing && existing.dataset.loaded === '1') return resolve();
    const s = document.createElement('script');
    s.src = src;
    s.async = false;
    s.dataset.ckSrc = src;
    s.onload = () => {
      s.dataset.loaded = '1';
      resolve();
    };
    s.onerror = () => reject(new Error(`加载图形化引擎资源失败: ${src}`));
    document.head.appendChild(s);
  });
}

async function loadBlocklyRuntime() {
  if (window.Blockly && window.Blockly.Blocks && window.Blockly.Msg?.CONTROLS_IF_MSG_IF) {
    return window.Blockly;
  }
  if (!runtimePromise) {
    runtimePromise = (async () => {
      await loadScriptOnce('/static/blockly/blockly_compressed.js?v=12.5.1');
      await loadScriptOnce('/static/blockly/blocks_compressed.js?v=12.5.1');
      await loadScriptOnce('/static/blockly/zh-hans.js?v=12.5.1');
      if (!window.Blockly) throw new Error('Blockly 初始化异常');
      return window.Blockly;
    })().catch((err) => {
      runtimePromise = null;
      throw err;
    });
  }
  return runtimePromise;
}

function buildThemes(Blockly) {
  const fontStyle = {
    family: "'PingFang SC', 'Microsoft YaHei', -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif",
    weight: '500',
    size: 11.5,
  };
  const dark = Blockly.Theme.defineTheme('ck_dark', {
    base: Blockly.Themes.Zelos || Blockly.Themes.Classic,
    fontStyle,
    componentStyles: {
      workspaceBackgroundColour: '#101215',
      toolboxBackgroundColour: '#16181c',
      toolboxForegroundColour: '#cbd5e1',
      flyoutBackgroundColour: '#1c2026',
      flyoutForegroundColour: '#e2e8f0',
      flyoutOpacity: 0.96,
      scrollbarColour: '#334155',
      scrollbarOpacity: 0.65,
      insertionMarkerColour: '#2dd4bf',
      insertionMarkerOpacity: 0.4,
      cursorColour: '#2dd4bf',
    },
  });
  const light = Blockly.Theme.defineTheme('ck_light', {
    base: Blockly.Themes.Zelos || Blockly.Themes.Classic,
    fontStyle,
    componentStyles: {
      workspaceBackgroundColour: '#f8fafc',
      toolboxBackgroundColour: '#ffffff',
      toolboxForegroundColour: '#334155',
      flyoutBackgroundColour: '#f1f5f9',
      flyoutForegroundColour: '#0f172a',
      flyoutOpacity: 0.97,
      scrollbarColour: '#cbd5e1',
      scrollbarOpacity: 0.85,
      insertionMarkerColour: '#0d9488',
      insertionMarkerOpacity: 0.35,
      cursorColour: '#0d9488',
    },
  });
  return { dark, light };
}

export async function createBlocksStudio({
  containerEl,
  codePreviewEl,
  codePaneEl,
  templateSelectEl,
  boardHintEl,
  unsyncedBannerEl,
  getFqbn,
  isActive = () => true,
  getTheme,
  onCodeGenerated,
  onDraftChanged,
  onWorkspaceChanged,
  onSelectTemplate,
  onEjectToCode,
  toast,
}) {
  const Blockly = await loadBlocklyRuntime();
  const themes = buildThemes(Blockly);
  const generator = createArduinoGenerator(Blockly, getFqbn);
  const templates = BLOCK_TEMPLATES.filter(t => !t.fqbn || supportsBlocks(t.fqbn));

  const isCompact = () => window.innerWidth <= 960;
  let workspace = null;
  let suppressChange = false;
  let dirtySinceLoad = false;
  let draftProtected = false;
  let editedSinceLoad = false;
  let lastCode = '';
  let syncTimer = null;
  let resizeObserver = null;
  let updateDevices, updateLibrary;
  let fullToolbox = buildToolbox(getFqbn());
  let modules = [];
  const activeModules = new Set();
  const categories = document.getElementById('blocksAllCategories');
  function refreshCategories() {
    const all = categories.getAttribute('aria-pressed') === 'true';
    workspace.getToolbox()?.clearSelection();
    workspace.getFlyout()?.hide();
    workspace.updateToolbox(all ? fullToolbox : classroomToolbox(fullToolbox, modules, activeModules));
    styleToolbox(containerEl, modules);
    Blockly.svgResize(workspace);
  }
  function includeUsedModules() {
    for (const block of workspace.getAllBlocks(false)) {
      const module = moduleFor(block.type);
      if (module) activeModules.add(module.id);
    }
  }

  function renderCodePreview(code) {
    lastCode = code || '';
    if (codePreviewEl && codePreviewEl.textContent !== lastCode) {
      codePreviewEl.innerHTML = highlightCpp(lastCode);
    }
    updateDevices?.(lastCode, getBoardProfile(getFqbn()), getFqbn());
  }

  function updateBoardHint() {
    if (!boardHintEl) return;
    const p = getBoardProfile(getFqbn());
    boardHintEl.textContent = 'I2C · ' + p.i2cHint;
    boardHintEl.title = `当前工具箱已自动适配 ${p.label} 引脚与预编译库 (${p.i2cHint})`;
  }

  function emitCode(commitToProject, { forceAdopt = false, fromUserEdit = false } = {}) {
    if (!workspace) return '';
    const code = generator.workspaceToCode(workspace);
    renderCodePreview(code);
    if (fromUserEdit) editedSinceLoad = true;
    const json = serialize();
    if (forceAdopt) {
      draftProtected = false;
      dirtySinceLoad = true;
      if (unsyncedBannerEl) unsyncedBannerEl.classList.add('hidden');
      onCodeGenerated?.(code, json);
    } else if (commitToProject) {
      if (draftProtected) {
        // Keep hand-written sketch.ino untouched while persisting the block draft separately.
        onDraftChanged?.(code, json, editedSinceLoad);
      } else {
        dirtySinceLoad = true;
        if (unsyncedBannerEl) unsyncedBannerEl.classList.add('hidden');
        onCodeGenerated?.(code, json);
      }
    }
    return code;
  }

  function scheduleSync(commitToProject, { fromUserEdit = false } = {}) {
    clearTimeout(syncTimer);
    syncTimer = setTimeout(() => {
      if (!isActive()) return;
      emitCode(commitToProject, { fromUserEdit });
      if (commitToProject) onWorkspaceChanged?.(draftProtected);
    }, 110);
  }

  function mount() {
    const isLight = getTheme() === 'light';
    workspace = Blockly.inject(containerEl, {
      toolbox: fullToolbox,
      renderer: 'zelos',
      theme: isLight ? themes.light : themes.dark,
      media: '/static/blockly/media/',
      sounds: false,
      trashcan: true,
      grid: {
        spacing: 24,
        length: 2,
        colour: isLight ? 'rgba(15, 23, 42, 0.11)' : 'rgba(148, 163, 184, 0.15)',
        snap: true,
      },
      zoom: {
        controls: true,
        wheel: true,
        startScale: isCompact() ? 0.80 : 1,
        maxScale: 1.8,
        minScale: 0.45,
        scaleSpeed: 1.15,
        pinch: true,
      },
      move: {
        scrollbars: { horizontal: true, vertical: true },
        drag: true,
        wheel: true,
      },
    });

    updateDevices = setupDevicePanel({ workspace, openPreview: toggleCodePreview });
    updateLibrary = setupBlockLibrary({
      templates,
      profile: () => getBoardProfile(getFqbn()),
      selectTemplate: selectTemplateById,
      showBlocks(m) {
        activeModules.add(m.id);
        refreshCategories();
        document.getElementById('blocksSearchInput').value = m.name;
        document.getElementById('blocksSearchClear').classList.remove('hidden');
        showResults(m.name + ' · ' + (m.bus === 'I2C' ? getBoardProfile(getFqbn()).i2cHint : m.bus), m.blocks);
      },
    });
    modules = updateLibrary(fullToolbox);
    categories.onclick = () => {
      const all = categories.getAttribute('aria-pressed') !== 'true';
      categories.setAttribute('aria-pressed', String(all));
      categories.textContent = all ? '精简分类' : '全部分类';
      if (!all) includeUsedModules();
      resetSearch();
      refreshCategories();
    };
    workspace.addChangeListener((ev) => {
      if (suppressChange || !ev) return;
      if (ev.type === Blockly.Events.TOOLBOX_ITEM_SELECT && ev.newItem) resetSearch();
      if (ev.isUiEvent) return;
      const relevant =
        ev.type === Blockly.Events.BLOCK_CREATE ||
        ev.type === Blockly.Events.BLOCK_DELETE ||
        ev.type === Blockly.Events.BLOCK_CHANGE ||
        ev.type === Blockly.Events.BLOCK_MOVE ||
        ev.type === Blockly.Events.VAR_CREATE ||
        ev.type === Blockly.Events.VAR_DELETE ||
        ev.type === Blockly.Events.VAR_RENAME;
      if (!relevant) return;
      scheduleSync(true, { fromUserEdit: true });
    });

    if (typeof ResizeObserver === 'function') {
      resizeObserver = new ResizeObserver(() => {
        if (workspace && containerEl.offsetWidth > 0 && containerEl.offsetHeight > 0) {
          Blockly.svgResize(workspace);
        }
      });
      resizeObserver.observe(containerEl);
    }

    updateBoardHint();
    populateTemplateSelect();
  }

  function populateTemplateSelect() {
    if (!templateSelectEl) return;
    templateSelectEl.innerHTML = '<option value="">积木范例…</option>';
    for (const t of templates) {
      const opt = document.createElement('option');
      opt.value = t.id;
      opt.textContent = `${t.name} [${t.badge}]`;
      templateSelectEl.appendChild(opt);
    }
    templateSelectEl.onchange = () => {
      const id = templateSelectEl.value;
      if (!id) return;
      templateSelectEl.value = '';
      selectTemplateById(id);
    };
  }

  function serialize() {
    if (!workspace) return null;
    try {
      return Blockly.serialization.workspaces.save(workspace);
    } catch {
      return null;
    }
  }

  function ensureTopClearance() {
    if (!workspace) return;
    const tops = workspace.getTopBlocks(false) || [];
    if (!tops.length) return;
    let minY = Infinity;
    for (const b of tops) {
      const xy = b.getRelativeToSurfaceXY?.();
      if (xy && xy.y < minY) minY = xy.y;
    }
    if (Number.isFinite(minY) && minY < 16) {
      const dy = Math.round(20 - minY);
      const prevSuppress = suppressChange;
      suppressChange = true;
      Blockly.Events.disable();
      try {
        for (const b of tops) b.moveBy(0, dy);
      } finally {
        Blockly.Events.enable();
        suppressChange = prevSuppress;
      }
    }
  }

  function loadWorkspace(wsJson, { preserveExistingCode = false } = {}) {
    if (!workspace) return;
    clearTimeout(syncTimer);
    suppressChange = true;
    resetSearch();
    workspace.getToolbox()?.clearSelection();
    workspace.getFlyout()?.hide();
    Blockly.Events.disable();
    try {
      workspace.clear();
      const data = wsJson && typeof wsJson === 'object' && wsJson.blocks
        ? wsJson
        : createStarterWorkspace(getFqbn());
      Blockly.serialization.workspaces.load(data, workspace);
      refreshPinFields(workspace, { restoring: true });
      activeModules.clear();
      includeUsedModules();
      refreshCategories();
      ensureTopClearance();
      draftProtected = Boolean(preserveExistingCode);
      editedSinceLoad = false;
      dirtySinceLoad = !preserveExistingCode;
      if (unsyncedBannerEl) {
        unsyncedBannerEl.classList.toggle('hidden', !preserveExistingCode);
      }
      const code = generator.workspaceToCode(workspace);
      renderCodePreview(code);
      if (!preserveExistingCode) {
        onCodeGenerated?.(code, serialize());
      }
      requestAnimationFrame(() => {
        if (!workspace) return;
        Blockly.svgResize(workspace);
        if (isCompact()) {
          const metrics = workspace.getMetrics();
          const bounds = workspace.getBlocksBoundingBox();
          const fit = (metrics.viewWidth - 20) / Math.max(1, bounds.getWidth() + 28);
          const heightFit = (metrics.viewHeight - 26) / Math.max(1, bounds.getHeight() + 28);
          workspace.setScale(Math.max(0.54, Math.min(0.88, fit, heightFit)));
          workspace.scroll(0, 8);
        } else {
          workspace.scroll(16, 10);
        }
      });
    } finally {
      Blockly.Events.enable();
      suppressChange = false;
    }
  }

  function setTheme(theme) {
    if (!workspace) return;
    const isLight = theme === 'light';
    workspace.setTheme(isLight ? themes.light : themes.dark);
    const grid = workspace.getGrid?.();
    if (grid && grid.setColour) {
      grid.setColour(isLight ? 'rgba(15, 23, 42, 0.11)' : 'rgba(148, 163, 184, 0.15)');
    }
  }

  function refreshBoard({ emit = true } = {}) {
    if (!workspace) return;
    updateBoardHint();
    fullToolbox = buildToolbox(getFqbn());
    modules = updateLibrary(fullToolbox);
    resetSearch();
    if (emit) refreshCategories();
    // Re-generate code using the newly selected board's pin/header rules (e.g. Servo.h <-> ESP32Servo.h)
    if (emit) {
      refreshPinFields(workspace);
      emitCode(dirtySinceLoad);
    }
  }

  function resize() {
    if (workspace && containerEl.offsetWidth > 0 && containerEl.offsetHeight > 0) {
      Blockly.svgResize(workspace);
    }
  }

  function undo() {
    workspace?.undo(false);
  }

  function redo() {
    workspace?.undo(true);
  }

  function cleanUp() {
    if (!workspace) return;
    workspace.cleanUp();
    ensureTopClearance();
    workspace.zoomToFit();
    toast?.('已自动整理积木布局');
  }

  function zoomToFit() {
    workspace?.zoomToFit();
  }

  function flushForBuild() {
    clearTimeout(syncTimer);
    if (draftProtected) {
      // Compile current canvas blocks without silently overwriting protected hand-written sketch.ino!
      return emitCode(false);
    }
    return emitCode(true);
  }

  function adoptIntoSketch() {
    clearTimeout(syncTimer);
    return emitCode(true, { forceAdopt: true });
  }

  function toggleCodePreview(force) {
    if (!codePaneEl) return false;
    const nextOpen = typeof force === 'boolean' ? force : codePaneEl.classList.contains('is-collapsed');
    codePaneEl.classList.toggle('is-collapsed', !nextOpen);
    const toggle = document.getElementById('blocksCodeToggleBtn');
    const hardware = !document.getElementById('blockDevices').hidden;
    toggle.classList.toggle('is-active', nextOpen && !hardware);
    toggle.setAttribute('aria-pressed', String(nextOpen && !hardware));
    toggle.setAttribute('aria-expanded', String(nextOpen));
    requestAnimationFrame(() => resize());
    return nextOpen;
  }

  mount();

  function selectTemplateById(id) {
    if (!isActive()) return false;
    const tpl = templates.find((x) => x.id === id);
    if (!tpl) return false;
    const targetFqbn = tpl.fqbn || getFqbn();
    const wsJson = tpl.buildWorkspace(targetFqbn);
    onSelectTemplate?.(tpl, wsJson);
    return true;
  }

  function resetSearch() {
    document.getElementById('blocksSearchInput').value = '';
    document.getElementById('blocksSearchClear').classList.add('hidden');
  }

  function showResults(title, matches) {
    workspace.getToolbox()?.clearSelection();
    workspace.getFlyout()?.show([{ kind: 'label', text: title }, ...matches]);
    return matches.length;
  }

  function searchBlocks(query) {
    if (!workspace || !isActive()) return 0;
    const q = String(query || '').trim();
    if (!q) {
      workspace.getFlyout()?.hide();
      return 0;
    }
    const matches = searchToolboxBlocks(getFqbn(), q);
    return showResults(matches.length ? `匹配 ${matches.length} 块积木` : '当前板型没有匹配积木', matches);
  }

  return {
    loadWorkspace,
    serialize,
    pinConflict: () => checkWorkspacePins(workspace, getFqbn()),
    syncForSave: () => { if (isActive()) emitCode(true); },
    setTheme,
    refreshBoard,
    resize,
    undo,
    redo,
    cleanUp,
    zoomToFit,
    flushForBuild,
    adoptIntoSketch,
    toggleCodePreview,
    selectTemplateById,
    searchBlocks,
    templates,
    getCode: () => lastCode,
    isDirty: () => dirtySinceLoad,
    isDraftProtected: () => draftProtected,
    hasUserEdits: () => editedSinceLoad,
    ejectToCode: () => {
      const code = generator.workspaceToCode(workspace);
      renderCodePreview(code);
      onEjectToCode?.(code, { draftProtected });
    },
    destroy: () => {
      clearTimeout(syncTimer);
      resizeObserver?.disconnect();
      workspace?.dispose();
      workspace = null;
    },
  };
}
