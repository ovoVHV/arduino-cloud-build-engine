// Lazy-loaded graphical block programming workspace for CK Arduino Studio.
// Only fetched & initialized when the user activates Block Mode (0 KB overhead for Code Mode).

import { getBoardProfile, supportsBlocks } from './blocks-boards.mjs?v=4';
import { createArduinoGenerator, buildToolbox, checkWorkspacePins, refreshPinFields, searchToolboxBlocks } from './blocks-arduino.mjs?v=6';
import { BLOCK_TEMPLATES, createStarterWorkspace } from './blocks-templates.mjs?v=6';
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
      workspaceBackgroundColour: '#0b0f16',
      toolboxBackgroundColour: '#0f141e',
      toolboxForegroundColour: '#cbd5e1',
      flyoutBackgroundColour: '#131a26',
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

  function renderCodePreview(code) {
    lastCode = code || '';
    if (codePreviewEl) {
      codePreviewEl.innerHTML = highlightCpp(lastCode);
    }
  }

  function updateBoardHint() {
    if (!boardHintEl) return;
    const p = getBoardProfile(getFqbn());
    boardHintEl.textContent = p.hasWiFi
      ? `${p.label} · 含 WiFi 积木`
      : `${p.label} · 引脚已适配`;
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
      toolbox: buildToolbox(getFqbn()),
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
        startScale: isCompact() ? 0.76 : 0.88,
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

    workspace.addChangeListener((ev) => {
      if (suppressChange || !ev) return;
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
    Blockly.Events.disable();
    try {
      workspace.clear();
      const data = wsJson && typeof wsJson === 'object' && wsJson.blocks
        ? wsJson
        : createStarterWorkspace(getFqbn());
      Blockly.serialization.workspaces.load(data, workspace);
      refreshPinFields(workspace, { restoring: true });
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
          workspace.zoomToFit();
          workspace.scroll(workspace.scrollX || 0, Math.max(workspace.scrollY || 0, 12));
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
    workspace.updateToolbox(buildToolbox(getFqbn()));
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

  function searchBlocks(query) {
    if (!workspace) return 0;
    const q = String(query || '').trim();
    const flyout = workspace.getFlyout?.();
    if (!flyout) return 0;
    if (!q) {
      flyout.hide();
      return 0;
    }
    const matches = searchToolboxBlocks(getFqbn(), q);
    if (matches.length === 0) {
      flyout.show([{ kind: 'label', text: `未找到「${q}」相关积木` }]);
      return 0;
    }
    flyout.show([{ kind: 'label', text: `搜索「${q}」(${matches.length} 块)` }, ...matches]);
    return matches.length;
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
