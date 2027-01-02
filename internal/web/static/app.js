import { ESPLoader, Transport } from '/static/esptool.bundle.js';
import { mountSerialMonitor } from './serial-monitor.mjs?v=1';
import { flashAvrUno, flashMega2560, flashCaterina, caterinaMode, caterinaBootPort, caterinaFilters } from '/static/avr-flasher.js?v=6';
import { flashPico, flashMinima, flashR4WiFi } from './extended-flasher.mjs?v=5';
import { BLUE_PILL, BLUE_PILL_TARGET, bluePillTarget, flashBluePill } from './stm32-flasher.mjs?v=2';
import { initTelemetry, trackEvent, trackCodeEditOnce, normalizeClientErrorCode } from './telemetry.mjs?v=5';
import {
  getSerialTransportCapabilities,
  requestCompatSerialPort,
  getGrantedCompatSerialPorts,
  inspectUSBDevice,
  isSameCompatPort,
} from '/static/webusb-serial.js?v=3';
import { TEMPLATES } from '/static/templates.js?v=8';
import { highlightCpp, parseGccDiagnostic } from '/static/highlighter.js?v=2';
import { computeEditorKeyEdit, findMatchingBracket, applyEditorEdit } from '/static/editor-assist.mjs?v=1';
import { buildInputs, sameBuild, ensureFirmware, snapshotTarget, flashRestriction, writeEspFirmware, firmwareFilename, isMega2560, isAVR32U4, isBoardModel,
  isExtended, flashHint, proConfig, PICO, MINIMA, R4_WIFI, PRO, validateBoardLayout, firmwareCoreVersion } from '/static/firmware.mjs?v=13';

import { waitForJob, deliveryTiming, transportDetail } from '/static/job-delivery.mjs?v=2';
import { SOURCE_NAME, boardMenusForCore } from '/static/projects.mjs?v=3';
import { createProjectUI } from '/static/project-ui.mjs?v=15';
import { boardChipLabel, createBoardPicker } from './board-picker.mjs?v=2';
import { blocksSupport, supportsBlocks } from './blocks-boards.mjs?v=5';

import { boardLibraries, checkSourceNames, decodeSourceBytes, includesIn, isHeader, missingHeader,
  prepareStandaloneProject, readSources, matchesLibrary, compatible, sketchEntry, asSketch } from './resources.mjs?v=6';

const THEME_KEY = 'acbe_cloud_ide_theme';
const SIDEBAR_KEY = 'ck.studio.sidebar.collapsed';
const mobileSidebar = window.matchMedia('(max-width: 820px), (max-height: 500px) and (min-width: 560px) and (max-width: 960px)');
const phoneViewport = window.matchMedia('(max-width: 660px), (max-height: 500px) and (min-width: 560px) and (max-width: 960px)');

function isPhoneViewport() {
  return phoneViewport.matches;
}

function syncPhoneChromeMetrics() {
  const bar = document.querySelector('.topbar');
  if (bar) {
    document.documentElement.style.setProperty('--phone-top-h', `${Math.round(bar.getBoundingClientRect().height)}px`);
  }
}

function syncMobileBackdrop() {
  const bd = $('mobileSheetBackdrop');
  if (!bd) return;
  if (!isPhoneViewport()) {
    bd.classList.add('hidden');
    return;
  }
  const sidebarOpen = !$('sidebar')?.classList.contains('collapsed');
  const consoleOpen = $('consolePane')?.classList.contains('is-mobile-open');
  bd.classList.toggle('hidden', !(sidebarOpen || consoleOpen));
  syncPhoneChromeMetrics();
}

function setMobileConsoleOpen(open) {
  const pane = $('consolePane');
  if (!pane) return;
  pane.classList.toggle('is-mobile-open', Boolean(open));
  $('mobileConsoleBtn')?.classList.toggle('is-open', Boolean(open));
  if (open && isPhoneViewport()) {
    // Close slide-over sidebar when opening console sheet so overlays never stack confusingly
    if (!$('sidebar')?.classList.contains('collapsed')) setSidebarOpen(false);
  }
  syncMobileBackdrop();
}

const state = {
  boards: [],
  libraries: [],
  libCategory: 'all',
  fqbn: 'esp32:esp32:esp32s3',
  coreVersion: '',
  boardOptions: {},
  files: { 'sketch.ino': TEMPLATES[0].files['sketch.ino'] },
  activeFile: 'sketch.ino',
  editorMode: 'code', // 'code' | 'blocks'
  blocksWorkspace: null,
  protectedBuild: null,
  blocksSyncedCode: null,
  blocksEditedSinceEnter: false,
  activeLine: 1,
  cursorOffset: 0,
  lastBracketSig: '',
  errorLinesByFile: {}, // { filename: Set<number> }
  maxSourceFiles: 20,
  maxSourceBytes: 512 * 1024,
  fileFilter: '',
  resource: 'files',
  libraryStatus: 'loading',
  renamingFile: null,
  tabPopKbIndex: -1,
  busy: false,
  writing: false,
  lastFirmware: null,
  serial: {
    port: null,
    reader: null,
    writer: null,
    connected: false,
    baud: 115200,
    operation: '',
    closing: null,
    sending: null,
    revision: 0,
  },
};

const $ = (id) => document.getElementById(id);

/* ================= Reusable Custom Floating Dropdowns ================= */
const openDropdowns = new Set();
const dropdownRegistry = new Map(); // id -> controller
const optionMenus = []; // cleaned up on options re-render

const CARET_SVG = '<svg class="csel-caret" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><polyline points="6 9 12 15 18 9"/></svg>';
const CHECK_SVG = '<svg class="csel-check" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"/></svg>';

function closeAllDropdowns(except = null) {
  for (const ctrl of Array.from(openDropdowns)) {
    if (ctrl !== except) ctrl.close();
  }
}

function positionAnchoredPopover(popEl, anchorEl = null, { preferCenter = false } = {}) {
  if (!popEl) return;
  const vw = window.innerWidth;
  const vh = window.innerHeight;
  const bar = document.querySelector('.topbar');
  const barBottom = bar ? Math.round(bar.getBoundingClientRect().bottom) : 44;

  if (vw <= 820 || isPhoneViewport()) {
    const topPx = barBottom + 6;
    popEl.style.top = `${topPx}px`;
    if (vw <= 660) {
      popEl.style.left = '8px';
      popEl.style.right = '8px';
    } else {
      const popW = popEl.offsetWidth || (popEl.id === 'optionsDrawer' ? 488 : popEl.id === 'mobileMorePopover' ? 360 : 320);
      const rect = anchorEl ? anchorEl.getBoundingClientRect() : null;
      let leftPx = rect ? Math.round(rect.left + rect.width / 2 - popW / 2) : 8;
      leftPx = Math.max(8, Math.min(vw - popW - 8, leftPx));
      popEl.style.left = `${leftPx}px`;
      popEl.style.right = 'auto';
    }
    popEl.style.maxHeight = `${Math.max(160, vh - topPx - 8)}px`;
    return;
  }

  popEl.style.right = 'auto';
  const rect = anchorEl ? anchorEl.getBoundingClientRect() : null;
  const topPx = Math.max(barBottom + 6, rect ? Math.round(rect.bottom + 6) : barBottom + 6);
  popEl.style.top = `${topPx}px`;
  popEl.style.maxHeight = `${Math.max(180, vh - topPx - 36)}px`;
  const popW = popEl.offsetWidth || (popEl.id === 'optionsDrawer' ? 488 : popEl.id === 'queuePopover' ? 416 : 320);
  let leftPx = 10;
  if (rect) {
    leftPx = preferCenter ? Math.round(rect.left + rect.width / 2 - popW / 2) : Math.round(rect.left);
  }
  leftPx = Math.max(8, Math.min(vw - popW - 8, leftPx));
  popEl.style.left = `${leftPx}px`;
}

function repositionOpenPopovers() {
  const qPop = $('queuePopover');
  if (qPop && !qPop.classList.contains('hidden')) positionAnchoredPopover(qPop, $('queuePill'));
  const oPop = $('optionsDrawer');
  if (oPop && oPop.classList.contains('open')) positionAnchoredPopover(oPop, state.editorMode === 'blocks' ? $('mobileMoreBtn') : $('toggleOptsBtn'), { preferCenter: true });
  const pPop = $('portPopover');
  if (pPop && !pPop.classList.contains('hidden')) positionAnchoredPopover(pPop, $('selectPortBtn'));
  const mPop = $('mobileMorePopover');
  if (mPop && !mPop.classList.contains('hidden')) positionAnchoredPopover(mPop, $('mobileMoreBtn'));
  const dPop = $('blocksDraftPopover');
  if (dPop && !dPop.classList.contains('hidden')) positionDraftPopover();
}

function positionDraftPopover() {
  const pop = $('blocksDraftPopover');
  const anchor = $('blocksUnsyncedBanner');
  if (!pop || !anchor) return;
  const r = anchor.getBoundingClientRect();
  const popW = pop.offsetWidth || 290;
  const left = Math.max(8, Math.min(window.innerWidth - popW - 8, Math.round(r.left)));
  const top = Math.max(44, Math.round(r.bottom + 6));
  pop.style.left = `${left}px`;
  pop.style.right = 'auto';
  pop.style.top = `${top}px`;
}

function closeTopPopovers(except = null) {
  if (except !== 'queue') $('queuePopover')?.classList.add('hidden');
  if (except !== 'options') $('optionsDrawer')?.classList.remove('open');
  if (except !== 'port') $('portPopover')?.classList.add('hidden');
  if (except !== 'mobileMore') $('mobileMorePopover')?.classList.add('hidden');
  if (except !== 'draft') $('blocksDraftPopover')?.classList.add('hidden');
  if (except !== 'tabs') closeTabPopover();
}

function mountDropdown(container, { selectEl = null, placeholder = '', openUp = false, keepDrawerOpen = false, menuMinWidth = 0, onChange = null, filter = null } = {}) {
  let items = [];
  let currentValue = selectEl ? selectEl.value : '';
  let activeAnchorEl = null;

  // Remove any previous trigger inside container
  container.querySelector('.csel-trigger')?.remove();

  const trigger = document.createElement('button');
  trigger.type = 'button';
  trigger.className = 'csel-trigger';
  const labelSpan = document.createElement('span');
  labelSpan.className = 'csel-label';
  trigger.appendChild(labelSpan);
  trigger.insertAdjacentHTML('beforeend', CARET_SVG);
  container.appendChild(trigger);

  const menu = document.createElement('div');
  menu.className = 'csel-menu';
  const list = filter ? document.createElement('div') : menu;
  list.setAttribute('role', 'listbox');
  let search;
  if (filter) {
    search = document.createElement('input');
    search.type = 'search';
    search.className = 'board-search';
    search.placeholder = '搜索开发板或芯片';
    search.setAttribute('aria-label', search.placeholder);
    search.autocomplete = 'off';
    menu.append(search, list);
    search.oninput = () => renderMenu();
    search.onkeydown = e => {
      if (e.isComposing) return;
      const first = list.querySelector('button');
      if (e.key === 'Enter' && first) {
        e.preventDefault();
        first.click();
        trigger.focus();
      } else if (e.key === 'ArrowDown' && first) {
        e.preventDefault();
        first.focus();
      } else if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        ctrl.close();
        trigger.focus();
      }
    };
  }
  document.body.appendChild(menu);

  const positionMenu = (anchorEl = null, { forceUp = false } = {}) => {
    const refEl = anchorEl || trigger;
    const r = refEl.getBoundingClientRect();
    const minW = Math.min(window.innerWidth - 16, Math.max(menuMinWidth, r.width));
    menu.style.minWidth = `${minW}px`;
    const menuH = Math.min(320, menu.scrollHeight || 220);
    const spaceBelow = window.innerHeight - r.bottom - 10;
    const spaceAbove = r.top - 10;
    const wantUp = forceUp || openUp;
    const showAbove = wantUp ? (spaceAbove >= 90 || spaceAbove > spaceBelow) : (spaceBelow < menuH && spaceAbove > spaceBelow);
    menu.style.maxHeight = Math.min(320, showAbove ? spaceAbove : spaceBelow) + 'px';
    if (showAbove) {
      menu.style.top = `${Math.max(8, r.top - menuH - 5)}px`;
    } else {
      menu.style.top = `${Math.min(window.innerHeight - 40, r.bottom + 5)}px`;
    }
    const menuW = Math.max(minW, menu.offsetWidth || minW);
    const left = Math.max(8, Math.min(window.innerWidth - menuW - 8, r.left));
    menu.style.left = `${left}px`;
  };

  const renderLabel = () => {
    const active = items.find((it) => it.value === currentValue);
    if (active && (!placeholder || currentValue !== '')) {
      labelSpan.textContent = active.shortLabel || active.label;
      labelSpan.classList.remove('is-placeholder');
    } else {
      labelSpan.textContent = placeholder || (items[0]?.label ?? '');
      labelSpan.classList.toggle('is-placeholder', Boolean(placeholder));
    }
  };

  const renderMenu = () => {
    list.replaceChildren();
    menu.scrollTop = 0;
    let lastGroup = null;
    for (const it of items) {
      if (filter && !filter(it, search.value)) continue;
      if (it.group && it.group !== lastGroup) {
        lastGroup = it.group;
        const grp = document.createElement('div');
        grp.className = 'csel-group';
        grp.textContent = it.group;
        list.appendChild(grp);
      }
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.setAttribute('role', 'option');
      btn.setAttribute('aria-selected', String(it.value === currentValue));
      btn.className = 'csel-opt'
        + (it.value === currentValue && (!placeholder || currentValue !== '') ? ' selected' : '')
        + (it.locked ? ' is-locked' : '');
      if (it.locked) btn.setAttribute('aria-disabled', 'true');
      const main = document.createElement('span');
      main.className = 'csel-opt-main';
      main.textContent = it.label;
      btn.appendChild(main);

      const right = document.createElement('span');
      right.className = 'csel-opt-right';
      if (it.sub) {
        const sub = document.createElement('span');
        sub.className = 'csel-opt-sub';
        sub.textContent = it.sub;
        right.appendChild(sub);
      }
      if (!it.locked && it.value === currentValue && (!placeholder || currentValue !== '')) {
        right.insertAdjacentHTML('beforeend', CHECK_SVG);
      }
      if (right.childNodes.length > 0) btn.appendChild(right);

      btn.onclick = (e) => {
        e.stopPropagation();
        if (it.locked) {
          ctrl.close();
          it.onLockedClick?.();
          return;
        }
        const prev = currentValue;
        currentValue = it.value;
        if (selectEl) selectEl.value = it.value;
        renderLabel();
        ctrl.close();
        if (onChange) {
          onChange(it.value, prev);
        } else if (selectEl) {
          selectEl.dispatchEvent(new Event('change'));
        }
      };
      list.appendChild(btn);
    }
    if (search && !list.childElementCount) {
      const empty = document.createElement('div');
      empty.className = 'csel-group';
      empty.textContent = '没有匹配的开发板';
      list.appendChild(empty);
    }
  };

  const ctrl = {
    open(anchorOverride = null, opts = {}) {
      closeAllDropdowns(ctrl);
      if (!keepDrawerOpen) closeTopPopovers();
      activeAnchorEl = anchorOverride || null;
      if (search) search.value = '';
      renderMenu();
      container.classList.add('open');
      menu.classList.add('open');
      positionMenu(activeAnchorEl, opts);
      openDropdowns.add(ctrl);
      if (search && !isPhoneViewport()) search.focus({ preventScroll: true });
    },
    close() {
      activeAnchorEl = null;
      container.classList.remove('open');
      menu.classList.remove('open');
      openDropdowns.delete(ctrl);
    },
    setItems(newItems, val) {
      items = newItems;
      if (val !== undefined) currentValue = val;
      else if (selectEl) currentValue = selectEl.value;
      renderLabel();
    },
    setValue(val) {
      currentValue = val;
      if (selectEl) selectEl.value = val;
      renderLabel();
    },
    syncFromSelect() {
      if (!selectEl) return;
      currentValue = selectEl.value;
      renderLabel();
    },
    destroy() {
      ctrl.close();
      menu.remove();
    },
    _container: container,
    _menu: menu,
    get _anchor() { return activeAnchorEl; },
  };

  trigger.onclick = (e) => {
    e.stopPropagation();
    if (menu.classList.contains('open')) ctrl.close();
    else ctrl.open();
  };

  if (selectEl && items.length === 0 && selectEl.options.length > 0) {
    items = Array.from(selectEl.options)
      .filter((o) => !(placeholder && o.value === ''))
      .map((o) => ({ value: o.value, label: o.textContent }));
    currentValue = selectEl.value;
    renderLabel();
  }

  return ctrl;
}

document.addEventListener('click', (e) => {
  for (const ctrl of Array.from(openDropdowns)) {
    const inAnchor = ctrl._anchor && ctrl._anchor.contains(e.target);
    if (!ctrl._container.contains(e.target) && !ctrl._menu.contains(e.target) && !inAnchor) {
      ctrl.close();
    }
  }
});
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    closeAllDropdowns();
    closeTopPopovers();
    closeInlineNewFile();
    if (state.renamingFile) {
      state.renamingFile = null;
      renderFileListAndTabs();
    }
    closeLibReqModal();
    closeUsbDiagModal();
    if (isPhoneViewport() && $('consolePane')?.classList.contains('is-mobile-open')) setMobileConsoleOpen(false);
    if (mobileSidebar.matches && !$('sidebar').classList.contains('collapsed')) setSidebarOpen(false);
  }
});
window.addEventListener('resize', () => {
  // The centered picker stays open when a mobile keyboard changes the viewport.
  closeAllDropdowns(dropdownRegistry.get('board'));
  closeTabPopover();
  repositionOpenPopovers();
  syncResponsivePlaceholders();
  syncPhoneChromeMetrics();
  syncMobileBackdrop();
  if (window.innerWidth <= 960) {
    const cp = $('blocksCodePane');
    if (cp && !cp.classList.contains('is-collapsed')) {
      cp.classList.add('is-collapsed');
      $('blocksCodeToggleBtn')?.classList.remove('is-active');
    }
  }
  if (!isPhoneViewport()) {
    $('blocksArea')?.classList.remove('is-toolbox-hidden');
    $('blocksToolboxToggleBtn')?.classList.add('is-active');
    $('blocksToolboxToggleBtn')?.setAttribute('aria-pressed', 'true');
  }
});

function syncResponsivePlaceholders() {
  const narrow = isPhoneViewport();
  const blkSearch = $('blocksSearchInput');
  if (blkSearch) {
    blkSearch.placeholder = narrow ? '搜积木' : '搜积木，例如灯、舵机';
  }
  const draftLbl = $('blocksDraftLabel');
  if (draftLbl) {
    draftLbl.textContent = state.blocksEditedSinceEnter
      ? (narrow ? '草稿*' : '积木草稿已修改')
      : (narrow ? '原代码' : '原代码已保留');
  }
}

let toastTimer = null;
function showToast(msg) {
  const el = $('toast');
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => el.classList.remove('show'), 2200);
}

function applyTheme(theme, remember = true) {
  const isLight = theme === 'light';
  document.documentElement.setAttribute('data-theme', isLight ? 'light' : 'dark');
  $('themeIconSun').classList.toggle('hidden', !isLight);
  $('themeIconMoon').classList.toggle('hidden', isLight);
  if (remember) {
    try { localStorage.setItem(THEME_KEY, isLight ? 'light' : 'dark'); } catch (_) {}
  }
  blocksStudio?.setTheme(isLight ? 'light' : 'dark');
}

function loadTheme() {
  try {
    const savedTheme = localStorage.getItem(THEME_KEY);
    const useLight = savedTheme ? savedTheme === 'light' : state.editorMode === 'blocks';
    applyTheme(useLight ? 'light' : 'dark', false);
  } catch (_) {
    applyTheme(state.editorMode === 'blocks' ? 'light' : 'dark', false);
  }
}

const projects = createProjectUI({
  state,
  apply: applyProject,
  beforeManualSnapshot: () => blocksStudio?.syncForSave(),
  shareInputs: () => {
    if (state.editorMode === 'blocks' && (!blocksStudio || blocksFqbn !== state.fqbn)) {
      throw new Error('积木工作区尚未就绪，请稍后重试');
    }
    return currentInputs();
  },
  toast: showToast,
  onImportHelpers: importHelperRawItems,
});
function currentInputs() {
  const board = currentBoard();
  const effectiveState = (state.editorMode === 'blocks' && state.protectedBuild && blocksStudio)
    ? { ...state, files: { 'sketch.ino': blocksStudio.getCode() || '' } }
    : state;
  return buildInputs(effectiveState, activeCoreVersionForBoard(board), isEspBoard(board) && !isBoardModel(board.base_fqbn) && $('standardLinkChk').checked);
}

function savePersisted() {
  if (state.lastFirmware && !sameBuild(state.lastFirmware.inputs, currentInputs())) invalidateFirmware();
  return projects.save();
}

function invalidateFirmware() {
  state.lastFirmware = null;
  $('downloadBtn').disabled = true;
  if ($('mobDownloadBtn')) $('mobDownloadBtn').disabled = true;
  $('queueCard').classList.add('hidden');
  $('headerRecovery').classList.add('hidden');
  hideBuildBadges();
  setPipeline(null);
  setProgress(0, false);
  setStage('待重新编译', 'pill-amber', '代码或板卡配置已修改，请重新编译');
}

function clearErase() {
  if (!$('eraseAllChk').checked) return;
  $('eraseAllChk').checked = false;
  updateFqbnPreview();
}

function chooseDevice(port) {
  if (port !== state.serial.port) clearErase();
  state.serial.port = port;
}

function syncBlocksButton() {
  const btn = $('modeBlocksBtn');
  const board = currentBoard();
  // Keep the explanation accessible on touch screens when only the SDK is missing.
  btn.disabled = !board || !supportsBlocks(state.fqbn);
  btn.title = blocksSupport(board).reason || '图形化积木编程';
}

function flashCapabilities() {
  return { ...getSerialTransportCapabilities(),
    usb: typeof navigator.usb?.requestDevice === 'function', directory: typeof window.showDirectoryPicker === 'function' };
}

function flashLimit() {
  return flashRestriction(state.fqbn, state.boardOptions, flashCapabilities());
}

function blockPinConflict() {
  return state.editorMode === 'blocks' ? blocksStudio?.pinConflict() || '' : '';
}

function refreshFlashAction() {
  const reason = flashLimit();
  const conflict = blockPinConflict();
  const btn = $('flashBtn');
  const ext = state.fqbn === PICO ? 'UF2' : currentBoard()?.arch_pool === 'avr' ? 'HEX' : 'BIN';
  const blocks = state.editorMode === 'blocks';
  btn.querySelector('span').textContent = reason ? '下载 ' + ext : blocks ? '上传运行' : '烧录';
  btn.disabled = state.busy || !currentBoard() || !!conflict;
  btn.title = conflict || reason || (blocks ? '把作品上传到开发板' : '校验固件并烧录到所选设备');
  btn.classList.toggle('download-only', !!reason);
  const uart = state.fqbn === BLUE_PILL;
  $('flashNotice').classList.toggle('pin-conflict', !!conflict);
  $('flashNotice').textContent = conflict || reason || flashHint(state.fqbn, state.boardOptions) || (uart
    ? 'STM32 测试中 · 3.3V 串口：TX 接 PA10，RX 接 PA9，GND 共地。BOOT0=1、BOOT1=0，按复位后烧录。'
    : isMega2560(state.fqbn, state.boardOptions) ? 'Mega 2560 网页烧录测试中 · STK500v2 · 写入后自动读回校验'
    : $('eraseAllChk').checked ? '本次烧录将整片擦除，清除旧分区和设备数据' : '');
  $('flashNotice').classList.toggle('hidden', !$('flashNotice').textContent);
}

function applyProject(data, initial = false) {
  clearErase();
  state.fqbn = data.fqbn;
  state.coreVersion = data.coreVersion;
  state.boardOptions = { ...data.boardOptions };
  state.files = { ...data.files };
  state.activeFile = data.activeFile;
  // During startup the board catalogue is not available until refreshBoards().
  const wantsBlocks = data.editorMode === 'blocks' && supportsBlocks(state.fqbn);
  const modeNotice = wantsBlocks && !initial ? blocksSupport(currentBoard()).reason : '';
  state.editorMode = wantsBlocks && !modeNotice ? 'blocks' : 'code';
  state.blocksWorkspace = data.blocksWorkspace || null;
  state.protectedBuild = null;
  state.blocksEditedSinceEnter = false;
  state.blocksSyncedCode = state.editorMode === 'blocks' ? (data.files['sketch.ino'] || '') : null;
  $('standardLinkChk').checked = data.standardLink;
  if (initial) return;

  state.activeLine = 1;
  state.fileFilter = '';
  state.renamingFile = null;
  state.errorLinesByFile = {};
  state.lastFirmware = null;
  $('downloadBtn').disabled = true;
  if ($('mobDownloadBtn')) $('mobDownloadBtn').disabled = true;
  $('fileSearch').value = '';
  $('boardSelect').value = state.fqbn;
  dropdownRegistry.get('board')?.setValue(state.fqbn);
  closeInlineNewFile();
  closeTabPopover();
  setResource('files', false);
  clearBuildLog();
  $('queueCard').classList.add('hidden');
  hideBuildBadges();
  setProgress(0);
  setStage('就绪', '');
  setPipeline(null);
  if (state.boards.length) sanitizeOptionsForBoard(currentBoard());
  renderOptionsDrawer();
  syncEditorFromState();
  setEditorMode(state.editorMode, { fromProject: true, silent: true });
  return modeNotice;
}

/* ================= Lazy-Loaded Graphical Block Studio ================= */
let blocksStudio = null;
let blocksLoadingPromise = null;
let blocksOpenedOnce = false;
let blocksFqbn = '';
let modeRevision = 0;

let codeConsoleCompact = false;
function updateModeButtonsUI(mode) {
  const isBlocks = mode === 'blocks';
  const pane = $('consolePane');
  if (document.body.classList.contains('classroom') !== isBlocks) {
    if (isBlocks) codeConsoleCompact = pane.classList.contains('compact');
    pane.classList.toggle('compact', isBlocks || codeConsoleCompact);
    setMobileConsoleOpen(false);
    document.body.classList.toggle('classroom', isBlocks);
    $('blockTools').hidden = !isBlocks;
    $('projectBtnLabel').textContent = isBlocks ? '我的作品' : '项目';
    closeTopPopovers();
    loadTheme();
    updatePortUI();
  }
  if (isBlocks) {
    blocksStudio?.toggleCodePreview(false);
    $('blocksCodePane').classList.add('is-collapsed');
    $('blocksStage').textContent = $('stagePill').textContent;
  }
  syncBoardPicker(dropdownRegistry.get('board'));
  $('modeCodeBtn')?.classList.toggle('active', !isBlocks);
  $('modeCodeBtn')?.setAttribute('aria-selected', String(!isBlocks));
  $('modeBlocksBtn')?.classList.toggle('active', isBlocks);
  $('modeBlocksBtn')?.setAttribute('aria-selected', String(isBlocks));
  $('codeEditorArea')?.classList.toggle('hidden', isBlocks);
  $('blocksArea')?.classList.toggle('hidden', !isBlocks);
  document.querySelector('.main-col')?.classList.toggle('is-blocks-mode', isBlocks);
  restoreSidebar();
  syncTemplatePickerForMode();
  const codePane = $('blocksCodePane');
  const toggleBtn = $('blocksCodeToggleBtn');
  if (codePane && toggleBtn) {
    toggleBtn.classList.toggle('is-active', !codePane.classList.contains('is-collapsed'));
  }
}

function promptModeSwitchDialog({
  title = '确认如何处理原代码',
  desc = '当前项目保留有原有手写 sketch.ino，你在积木画布中也做了修改。请选择下一步操作：',
  showKeep = true,
  overwriteLabel = '用积木代码覆盖 sketch.ino',
} = {}) {
  const dlg = $('modeSwitchDialog');
  if (!dlg || typeof dlg.showModal !== 'function') {
    return Promise.resolve(confirm(desc) ? 'overwrite' : 'cancel');
  }
  $('modeSwitchTitle').textContent = title;
  $('modeSwitchDesc').textContent = desc;
  const keepBtn = $('modeSwitchKeepBtn');
  if (keepBtn) keepBtn.classList.toggle('hidden', !showKeep);
  const ovBtn = $('modeSwitchOverwriteBtn');
  if (ovBtn) ovBtn.textContent = overwriteLabel;
  dlg.returnValue = 'cancel';
  return new Promise((resolve) => {
    dlg.addEventListener('close', () => resolve(dlg.returnValue || 'cancel'), { once: true });
    dlg.showModal();
  });
}

function updateBlocksProtectionBanner() {
  const pill = $('blocksUnsyncedBanner');
  const txt = $('blocksUnsyncedText');
  const lbl = $('blocksDraftLabel');
  if (!pill) return;
  pill.classList.toggle('hidden', !state.protectedBuild);
  if (!state.protectedBuild) {
    $('blocksDraftPopover')?.classList.add('hidden');
  }
  if (lbl) {
    const narrow = window.innerWidth <= 660;
    lbl.textContent = state.blocksEditedSinceEnter
      ? (narrow ? '草稿*' : '积木草稿已修改')
      : (narrow ? '原代码' : '原代码已保留');
  }
  if (txt && state.protectedBuild) {
    txt.textContent = state.blocksEditedSinceEnter
      ? '积木草稿已修改（原手写 sketch.ino 仍安全保留）；直接编译将使用当前积木，切回「代码」时可二选一。'
      : '原手写 sketch.ino 不会被自动改写；直接点「代码」可无损恢复，直接编译将使用当前积木。';
  }
}

async function ensureBlocksStudio() {
  if (blocksStudio) return blocksStudio;
  if (!blocksLoadingPromise) {
    $('blocksLoading')?.classList.remove('hidden');
    blocksLoadingPromise = (async () => {
      const mod = await import('/static/blocks-studio.mjs?v=14');
      const codePane = $('blocksCodePane');
      codePane.classList.add('is-collapsed');
      const inst = await mod.createBlocksStudio({
        containerEl: $('blocklyDiv'),
        codePreviewEl: $('blocksCodePreview'),
        codePaneEl: codePane,
        templateSelectEl: $('blockTemplateSelect'),
        boardHintEl: $('blocksBoardHint'),
        unsyncedBannerEl: $('blocksUnsyncedBanner'),
        // A hidden or still-loading workspace must not follow code-only board changes.
        getFqbn: () => blocksFqbn,
        isActive: () => state.editorMode === 'blocks' && state.fqbn === blocksFqbn,
        getTheme: () => (document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark'),
        onCodeGenerated: (code, wsJson) => {
          state.blocksWorkspace = wsJson;
          state.protectedBuild = null;
          state.blocksSyncedCode = code;
          state.files['sketch.ino'] = code;
          if (state.activeFile === 'sketch.ino') {
            $('codeEditor').value = code;
            renderHighlightAndGutter();
          }
          updateBlocksProtectionBanner();
          if (state.lastFirmware && !sameBuild(state.lastFirmware.inputs, currentInputs())) {
            invalidateFirmware();
          }
        },
        onDraftChanged: (_code, wsJson, edited) => {
          state.blocksWorkspace = wsJson;
          if (edited) state.blocksEditedSinceEnter = true;
          updateBlocksProtectionBanner();
          if (state.lastFirmware && !sameBuild(state.lastFirmware.inputs, currentInputs())) {
            invalidateFirmware();
          }
        },
        onWorkspaceChanged: () => {
          refreshFlashAction();
          trackCodeEditOnce(state.fqbn, activeCoreVersionForBoard(currentBoard()));
          savePersisted();
        },
        onSelectTemplate: async (tpl, wsJson) => {
          const targetFqbn = tpl.fqbn || state.fqbn;
          const target = state.boards.find(b => b.base_fqbn === targetFqbn);
          if (!target) return showToast('该范例所需的开发板暂不可用');
          const { reason } = blocksSupport(target);
          if (reason) return showToast(reason);
          // The draft board can differ from the protected handwritten project's target.
          blocksStudio.syncForSave();
          const sample = {
            name: tpl.name,
            fqbn: targetFqbn,
            coreVersion: tpl.fqbn ? '' : state.coreVersion,
            boardOptions: { ...(tpl.fqbn ? tpl.options : state.boardOptions) },
            standardLink: !tpl.fqbn && $('standardLinkChk').checked,
            files: { 'sketch.ino': '' },
            activeFile: 'sketch.ino',
            editorMode: 'blocks',
            blocksWorkspace: wsJson,
          };
          if (!await projects.save()) return;
          trackEvent('example_load', { boardFqbn: targetFqbn, meta: { template: tpl.id, editor_mode: 'blocks' } });
          await projects.create(sample);
        },
        onEjectToCode: async (code, { draftProtected = false } = {}) => {
          if (draftProtected) {
            const choice = await promptModeSwitchDialog({
              title: '用积木代码覆盖原 sketch.ino？',
              desc: '当前项目保留有原有手写 sketch.ino。是否用积木生成的 Arduino C++ 代码覆盖它并进入代码编辑器？',
              showKeep: true,
              overwriteLabel: '确认覆盖 sketch.ino 并转手写',
            });
            if (choice === 'cancel') return;
            if (choice === 'keep') {
              await setEditorMode('code', { forceKeepCode: true, silent: true });
              showToast('已保留原手写代码并返回');
              return;
            }
          }
          const conflict = blockPinConflict();
          if (conflict) return showToast(conflict);
          blocksStudio?.adoptIntoSketch();
          state.blocksEditedSinceEnter = false;
          state.blocksSyncedCode = code;
          state.files['sketch.ino'] = code;
          state.activeFile = 'sketch.ino';
          await setEditorMode('code', { forceKeepCode: true, silent: true });
          syncEditorFromState();
          savePersisted();
          showToast('已转为代码编辑模式，可自由修改 C++');
        },
        toast: showToast,
      });
      $('blocksLoading')?.classList.add('hidden');
      blocksStudio = inst;
      syncTemplatePickerForMode();
      return inst;
    })().catch((err) => {
      blocksLoadingPromise = null;
      $('blocksLoading')?.classList.add('hidden');
      throw err;
    });
  }
  return blocksLoadingPromise;
}

async function setEditorMode(mode, { fromProject = false, silent = false, forceKeepCode = false } = {}) {
  const next = mode === 'blocks' ? 'blocks' : 'code';
  if (state.writing || (!fromProject && next === state.editorMode)) return;
  const boardAtEntry = state.fqbn;
  const support = next === 'blocks' ? blocksSupport(currentBoard(), state.coreVersion) : null;
  if (support?.reason) return showToast(support.reason);
  const revision = ++modeRevision;

  if (next === 'code') {
    // Keep a generated sketch with unresolved pins attached to its editable canvas.
    if (!fromProject && !state.protectedBuild) {
      const conflict = blockPinConflict();
      if (conflict) return showToast(conflict);
    }
    if (!fromProject && !forceKeepCode && state.protectedBuild && state.blocksEditedSinceEnter) {
      const choice = await promptModeSwitchDialog({
        title: '切回「代码」模式：如何处理积木修改？',
        desc: '你在积木画布中做了改动，当前项目同时保留有原有手写 sketch.ino（及项目内其他文件）。',
        showKeep: true,
        overwriteLabel: '用积木代码覆盖 sketch.ino',
      });
      if (choice === 'cancel') return;
      if (choice === 'overwrite' && blocksStudio) {
        const conflict = blockPinConflict();
        if (conflict) return showToast(conflict);
        blocksStudio.adoptIntoSketch();
        state.blocksEditedSinceEnter = false;
        showToast('已用积木生成代码更新 sketch.ino');
      }
    }
    const original = state.protectedBuild;
    state.editorMode = 'code';
    state.blocksEditedSinceEnter = false;
    if (original) {
      state.protectedBuild = null;
      state.fqbn = original.fqbn;
      state.coreVersion = original.coreVersion;
      state.boardOptions = original.boardOptions;
      $('standardLinkChk').checked = original.standardLink;
      $('noCacheChk').checked = original.noCache;
      $('eraseAllChk').checked = false;
      renderLocalHeaders();
    }
    updateModeButtonsUI('code');
    syncCoreControls();
    renderOptionsDrawer();
    syncEditorFromState();
    if (!fromProject) {
      savePersisted();
      if (original && !silent) showToast('已恢复原手写代码和编译配置');
    }
    return;
  }

  // Entering graphical block mode (lazy-loaded on demand).
  // Protect ANY non-empty hand-written code, code examples (including multi-file templates),
  // or multi-file projects so peeking at Block Mode can NEVER silently overwrite sketch.ino!
  const currentCode = (state.files['sketch.ino'] || '').trim();
  const hasExtraFiles = Object.keys(state.files).some((k) => k !== 'sketch.ino');
  const isEmptyOrBlank = !currentCode || /^void\s+setup\s*\(\s*\)\s*\{\s*\}\s*void\s+loop\s*\(\s*\)\s*\{\s*\}$/.test(currentCode);
  const matchesSyncedBlocks = Boolean(state.blocksSyncedCode && currentCode === state.blocksSyncedCode.trim());
  const openedAsPureBlockProject = fromProject && state.editorMode === 'blocks' && !hasExtraFiles;
  const preserveExistingCode = hasExtraFiles || (!openedAsPureBlockProject && !isEmptyOrBlank && !matchesSyncedBlocks);

  // Capture the code target before the blocks SDK filters out incompatible options.
  state.protectedBuild = preserveExistingCode ? {
    fqbn: state.fqbn,
    coreVersion: state.coreVersion,
    boardOptions: { ...state.boardOptions },
    standardLink: $('standardLinkChk').checked,
    noCache: $('noCacheChk').checked,
  } : null;
  state.editorMode = 'blocks';
  blocksFqbn = state.fqbn;
  state.blocksEditedSinceEnter = false;
  const switchedCore = support.coreVersion && state.coreVersion && state.coreVersion !== support.coreVersion;
  if (support.coreVersion) state.coreVersion = support.coreVersion;
  if (switchedCore) {
    sanitizeOptionsForBoard(currentBoard());
    updateFqbnPreview();
  }
  updateModeButtonsUI('blocks');
  syncCoreControls();
  renderOptionsDrawer();

  try {
    const targetWorkspace = state.blocksWorkspace;
    const studio = await ensureBlocksStudio();
    if (revision !== modeRevision || state.editorMode !== 'blocks') return;
    studio.setTheme(document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark');
    studio.refreshBoard({ emit: false });
    const hadEmptySketch = !(state.files['sketch.ino'] || '').trim();
    studio.loadWorkspace(targetWorkspace, { preserveExistingCode });
    refreshFlashAction();
    updateBlocksProtectionBanner();
    if (!preserveExistingCode && (!fromProject || hadEmptySketch)) {
      savePersisted();
    }
    if (!blocksOpenedOnce) {
      blocksOpenedOnce = true;
      trackEvent('blocks_mode_open', {
        boardFqbn: state.fqbn,
        coreVersion: activeCoreVersionForBoard(currentBoard()),
        meta: { editor_mode: 'blocks' },
      });
    }
    if (switchedCore && state.coreVersion === support.coreVersion && state.fqbn === boardAtEntry) {
      showToast('ESP32 积木模式仅支持 Core 3.x，已自动切换至 Core ' + support.coreVersion);
    } else if (!silent) {
      showToast(preserveExistingCode
        ? '原代码已保留，切回代码模式即可恢复'
        : '已打开积木画布');
    }
  } catch (err) {
    if (revision !== modeRevision) return;
    await setEditorMode('code', { fromProject: true, forceKeepCode: true, silent: true });
    showToast(err?.message || '图形化积木引擎加载失败');
  }
}

function currentBoard() {
  return state.boards.find((b) => b.base_fqbn === state.fqbn) || null;
}

function isEspBoard(board) {
  const pool = board?.arch_pool ?? board?.archPool;
  return pool === 'esp32_xtensa' || pool === 'esp32_riscv';
}

function activeCoreVersionForBoard(b) {
  if (b?.arch_pool === 'stm32' || b?.arch_pool === 'extended') return b.default_core_version;
  if (state.editorMode === 'blocks' && isEspBoard(b)) {
    return blocksSupport(b, state.coreVersion).coreVersion || '';
  }
  if (!b || !Array.isArray(b.core_versions) || b.core_versions.length === 0) return b?.default_core_version || '';
  if (state.coreVersion && b.core_versions.some((c) => c.version === state.coreVersion)) {
    return state.coreVersion;
  }
  return b.default_core_version || b.core_versions[0].version || '';
}

function setActiveCoreVersion(ver, silent = false) {
  const b = currentBoard();
  if (!b || !Array.isArray(b.core_versions) || b.core_versions.length === 0) return;
  if (state.editorMode === 'blocks' && !String(ver || '').startsWith('3.')) {
    syncCoreControls();
    if (!silent) {
      showToast('ESP32 积木模式仅支持 Core 3.x（如需 Core 4.0 请切到「代码」模式）');
    }
    return;
  }
  const opt = b.core_versions.find((c) => c.version === ver);
  if (!opt) return;
  const changed = state.coreVersion !== opt.version;
  state.coreVersion = opt.version;
  sanitizeOptionsForBoard(b);
  syncCoreControls();
  renderOptionsDrawer();
  updateFqbnPreview();
  savePersisted();
  if (!silent && changed) {
    showToast(`已热切内核：${opt.label}${opt.summary ? `（${opt.summary}）` : ''}`);
  }
}

function syncCoreControls() {
  const b = currentBoard();
  const cores = (b && Array.isArray(b.core_versions)) ? b.core_versions : [];
  const hasMulti = cores.length > 0;
  const ver = activeCoreVersionForBoard(b);
  if (ver && !state.coreVersion) state.coreVersion = ver;

  const picker = $('corePicker');
  const sep = $('coreSep');
  const pill = $('coreStatusPill');
  const isV4 = ver.startsWith('4.');

  picker?.classList.toggle('hidden', !hasMulti);
  sep?.classList.toggle('hidden', !hasMulti);
  if (picker) picker.dataset.coreTier = isV4 ? 'v4' : 'v3';

  if (hasMulti) {
    const isBlocksMode = state.editorMode === 'blocks';
    const sel = $('coreSelect');
    if (sel) {
      sel.innerHTML = '';
      for (const c of cores) {
        if (isBlocksMode && !String(c.version || '').startsWith('3.')) continue;
        const o = document.createElement('option');
        o.value = c.version;
        o.textContent = c.label;
        if (c.version === ver) o.selected = true;
        sel.appendChild(o);
      }
    }
    const coreCtrl = dropdownRegistry.get('core');
    if (coreCtrl) {
      coreCtrl.setItems(
        cores.map((c) => {
          const lockedInBlocks = isBlocksMode && !String(c.version || '').startsWith('3.');
          return {
            value: c.version,
            label: c.label,
            shortLabel: `v${c.version}`,
            sub: lockedInBlocks ? '仅代码模式' : (isBlocksMode ? '积木支持 3.x' : (c.summary || (c.is_default ? '默认' : ''))),
            group: isBlocksMode ? 'ESP32 积木模式（仅支持 Core 3.x）' : 'ESP32 Arduino 内核（热切换 · 缓存隔离）',
            locked: lockedInBlocks,
            onLockedClick: lockedInBlocks
              ? () => showToast(`ESP32 积木模式仅支持 Core 3.x，切回「代码」模式可切换 Core ${c.version}`)
              : null,
          };
        }),
        ver,
      );
    }
  }

  if (pill) {
    pill.classList.toggle('hidden', !hasMulti);
    pill.classList.toggle('is-v4', isV4);
    if (hasMulti) {
      pill.textContent = `Core ${ver}`;
    }
  }
}

function renderCoreSegmentedSection() {
  const wrap = $('coreSegSection');
  if (!wrap) return;
  const b = currentBoard();
  const cores = (b && Array.isArray(b.core_versions)) ? b.core_versions : [];
  if (cores.length === 0) {
    wrap.classList.add('hidden');
    wrap.innerHTML = '';
    return;
  }
  const activeVer = activeCoreVersionForBoard(b);
  wrap.classList.remove('hidden');
  wrap.innerHTML = '';

  const isBlocksMode = state.editorMode === 'blocks';
  const head = document.createElement('div');
  head.className = 'core-seg-head';
  head.innerHTML = isBlocksMode
    ? '<span class="core-seg-title">ESP32 内核版本</span><span class="core-seg-note">积木模式仅支持 3.x</span>'
    : '<span class="core-seg-title">ESP32 内核版本</span><span class="core-seg-note">独立缓存 · 即切即用</span>';
  wrap.appendChild(head);

  const grid = document.createElement('div');
  grid.className = 'core-seg-grid';
  for (const c of cores) {
    const isActive = c.version === activeVer;
    const isV4 = c.version.startsWith('4.');
    const lockedInBlocks = isBlocksMode && !String(c.version || '').startsWith('3.');
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'core-seg-btn' + (isActive ? ' active' : '') + (isV4 ? ' is-v4' : '') + (lockedInBlocks ? ' is-locked' : '');
    if (lockedInBlocks) {
      btn.disabled = true;
      btn.title = 'ESP32 积木模式仅支持 Core 3.x，切换到代码模式即可使用 Core ' + c.version;
    }
    const badgeText = lockedInBlocks ? '仅代码模式' : (c.is_default ? '默认推荐' : (isV4 ? 'IDF 6' : '可选'));
    btn.innerHTML = `
      <span class="core-seg-top">
        <span class="core-seg-ver">v${c.version}</span>
        <span class="core-seg-tag">${badgeText}</span>
      </span>
      <span class="core-seg-desc">${lockedInBlocks ? 'ESP 积木仅支持 3.x，切代码模式可用' : (c.summary || c.label)}</span>
    `;
    btn.onclick = (e) => {
      e.stopPropagation();
      closeAllDropdowns();
      setActiveCoreVersion(c.version);
    };
    grid.appendChild(btn);
  }
  wrap.appendChild(grid);
}

function fileDotClass(name) {
  const low = name.toLowerCase();
  if (low.endsWith('.h') || low.endsWith('.hpp')) return 'file-dot-h';
  if (low.endsWith('.cpp') || low.endsWith('.c')) return 'file-dot-cpp';
  return 'file-dot-ino';
}

function clearErrors() {
  const hadAny = Object.keys(state.errorLinesByFile).length > 0;
  state.errorLinesByFile = {};
  renderHighlightAndGutter();
  if (hadAny && !state.renamingFile) renderFileListAndTabs();
}

function recordErrorLine(file, lineNo) {
  // Match exact filename or fallback to sketch.ino for sketch.ino.cpp diagnostics
  const target = state.files[file] ? file : (file.startsWith('sketch.ino') ? 'sketch.ino' : null);
  if (!target || !lineNo) return null;
  if (!state.errorLinesByFile[target]) state.errorLinesByFile[target] = new Set();
  const prevSize = state.errorLinesByFile[target].size;
  state.errorLinesByFile[target].add(lineNo);
  if (target === state.activeFile) renderHighlightAndGutter();
  if (state.errorLinesByFile[target].size !== prevSize && !state.renamingFile) {
    renderFileListAndTabs();
  }
  return target;
}

function jumpToLine(file, lineNo, colNo = 1) {
  if (file && state.files[file] && file !== state.activeFile) {
    state.files[state.activeFile] = $('codeEditor').value;
    state.activeFile = file;
    syncEditorFromState();
    savePersisted();
  }
  const editor = $('codeEditor');
  const lines = editor.value.split('\n');
  const clampedLine = Math.max(1, Math.min(lineNo, lines.length));
  let offset = 0;
  for (let i = 0; i < clampedLine - 1; i++) offset += lines[i].length + 1;
  offset += Math.max(0, Math.min(colNo - 1, lines[clampedLine - 1].length));

  editor.focus();
  editor.setSelectionRange(offset, offset);
  const lineHeight = 22;
  const targetTop = Math.max(0, (clampedLine - 4) * lineHeight);
  editor.scrollTop = targetTop;
  syncScroll();
  updateCursorInfo();
}

function appendBuildLog(text, cls = '', diag = null) {
  const el = $('buildLog');
  const div = document.createElement('div');
  div.className = 'log-line' + (cls ? ' ' + cls : '');
  div.textContent = text;
  if (diag) {
    const targetFile = recordErrorLine(diag.file, diag.line);
    if (targetFile) {
      div.classList.add('clickable');
      div.title = `点击跳转到 ${targetFile}:${diag.line}`;
      div.onclick = () => jumpToLine(targetFile, diag.line, diag.col);
    }
  }
  el.appendChild(div);
  el.scrollTop = el.scrollHeight;
}

function clearBuildLog() {
  $('buildLog').innerHTML = '';
  $('headerRecovery').classList.add('hidden');
}

function setPipeline(activeStep, status = 'active') {
  const order = ['submit', 'queue', 'compile', 'verify', 'flash'];
  const activeIdx = order.indexOf(activeStep);
  document.querySelectorAll('#pipeline .pipe-step').forEach((el) => {
    const idx = order.indexOf(el.dataset.step);
    el.className = 'pipe-step';
    if (activeIdx === -1) return;
    if (idx < activeIdx) {
      el.classList.add('done');
    } else if (idx === activeIdx) {
      el.classList.add(status);
    }
  });
}

function setStage(text, pillClass = '', fullTitle = '') {
  const pill = $('stagePill');
  pill.textContent = text;
  pill.title = fullTitle || text;
  pill.className = 'pill' + (pillClass ? ' ' + pillClass : '');
  const stage = $('blocksStage');
  stage.textContent = text === '烧录完成' ? '上传完成' : text === '固件已就绪' ? '编译通过' : text;
  stage.className = pillClass;
  stage.title = pill.title;
  const dot = $('mobConsoleDot');
  if (dot) {
    dot.classList.remove('is-busy', 'is-ok', 'is-err');
    if (pillClass === 'pill-green') dot.classList.add('is-ok');
    else if (pillClass === 'pill-red') dot.classList.add('is-err');
    else if (pillClass === 'pill-blue' || pillClass === 'pill-amber') dot.classList.add('is-busy');
  }
}

function setProgress(pct, indeterminate = false) {
  const fill = $('progressFill');
  fill.classList.toggle('indeterminate', indeterminate);
  fill.style.width = indeterminate ? '32%' : `${Math.max(0, Math.min(100, pct))}%`;
}

function renderHighlightAndGutter() {
  const editor = $('codeEditor');
  const code = editor.value;
  const errSet = state.errorLinesByFile[state.activeFile] || null;
  const hasCollapsedCursor = editor.selectionStart === editor.selectionEnd;
  const matchBrackets = hasCollapsedCursor ? findMatchingBracket(code, editor.selectionStart || 0) : null;
  state.lastBracketSig = matchBrackets ? `${matchBrackets.openIdx}:${matchBrackets.closeIdx}:${matchBrackets.matched}` : '';

  $('codeHighlight').innerHTML = highlightCpp(code, {
    activeLine: state.activeLine,
    errorLines: errSet,
    matchBrackets,
  });

  const lineCount = code.split('\n').length;
  const gutter = $('lineGutter');
  let html = '';
  for (let i = 1; i <= lineCount; i++) {
    let cls = 'gutter-num';
    if (errSet && errSet.has(i)) cls += ' is-err';
    else if (i === state.activeLine) cls += ' is-active';
    html += `<span class="${cls}">${i}</span>`;
  }
  gutter.innerHTML = html;
  syncScroll();
}

function syncScroll() {
  const editor = $('codeEditor');
  const hl = $('codeHighlight');
  hl.scrollTop = editor.scrollTop;
  hl.scrollLeft = editor.scrollLeft;
  $('lineGutter').scrollTop = editor.scrollTop;
}

function updateCursorInfo() {
  const editor = $('codeEditor');
  const pos = editor.selectionStart || 0;
  const selEnd = editor.selectionEnd || pos;
  state.cursorOffset = pos;
  const before = editor.value.slice(0, pos);
  const lines = before.split('\n');
  const ln = lines.length;
  const col = lines[lines.length - 1].length + 1;
  $('cursorPos').textContent = `Ln ${ln}, Col ${col}`;

  const mb = pos === selEnd ? findMatchingBracket(editor.value, pos) : null;
  const nextBracketSig = mb ? `${mb.openIdx}:${mb.closeIdx}:${mb.matched}` : '';
  if (ln !== state.activeLine || nextBracketSig !== state.lastBracketSig) {
    state.activeLine = ln;
    renderHighlightAndGutter();
  }
}

const FILE_NAME_RE = SOURCE_NAME;
const RENAME_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 20h9"/><path d="M16.5 3.5a2.121 2.121 0 1 1 3 3L7 19l-4 1 1-4 12.5-12.5z"/></svg>';
const DOWNLOAD_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>';
const TAB_CHECK_SVG = '<svg class="tab-pop-check" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round"><polyline points="20 6 9 17 4 12"/></svg>';

function sortedFileNames() {
  return Object.keys(state.files).sort((a, b) => {
    if (a === 'sketch.ino') return -1;
    if (b === 'sketch.ino') return 1;
    return a.localeCompare(b);
  });
}

function hasFileCaseInsensitive(name, ignoreName = null) {
  const low = name.toLowerCase();
  return Object.keys(state.files).some((k) => k !== ignoreName && k.toLowerCase() === low);
}

function updateFileQuotaUI() {
  const count = Object.keys(state.files).length;
  const max = state.maxSourceFiles || 20;
  const badge = $('fileCountBadge');
  if (badge) {
    badge.textContent = `${count} / ${max}`;
    badge.classList.toggle('is-full', count >= max);
    badge.classList.toggle('is-warn', count >= Math.max(1, max - 3) && count < max);
  }
  const popQuota = $('tabPopQuota');
  if (popQuota) popQuota.textContent = `${count} / ${max}`;
  $('clearExtraFilesBtn')?.classList.toggle('hidden', count <= 1);
  $('addFileBtn').title = count >= max
    ? `已达单次编译上限（${max} 个文件），请先清理多余文件`
    : '新建 .h / .hpp / .cpp / .c / .ino 文件';
}

function bumpFileQuotaBadge() {
  const badge = $('fileCountBadge');
  if (!badge) return;
  badge.classList.remove('is-bump');
  void badge.offsetWidth;
  badge.classList.add('is-bump');
}

function sidebarKey() {
  return state.editorMode === 'blocks' ? SIDEBAR_KEY + '.blocks' : SIDEBAR_KEY;
}

function restoreSidebar() {
  let collapsed = state.editorMode === 'blocks';
  try { collapsed = (localStorage.getItem(sidebarKey()) ?? String(collapsed)) === 'true'; } catch (_) {}
  $('sidebar').classList.toggle('collapsed', mobileSidebar.matches || collapsed);
  syncResourceNavigation();
  syncMobileBackdrop();
}

function setSidebarOpen(open) {
  $('sidebar').classList.toggle('collapsed', !open);
  if (!mobileSidebar.matches) {
    try { localStorage.setItem(sidebarKey(), String(!open)); } catch (_) {}
  }
  if (open && isPhoneViewport() && $('consolePane')?.classList.contains('is-mobile-open')) {
    $('consolePane').classList.remove('is-mobile-open');
    $('mobileConsoleBtn')?.classList.remove('is-open');
  }
  syncResourceNavigation();
  syncMobileBackdrop();
}

function setResource(resource, reveal = true) {
  const files = resource === 'files';
  const changed = state.resource !== resource;
  state.resource = resource;
  $('filesSection').classList.toggle('hidden', !files);
  $('libsSection').classList.toggle('hidden', files);
  if (changed) {
    $('libSearch').value = '';
    state.libCategory = 'all';
  }
  if (!files) {
    renderLibraryCategories();
    renderLibraries($('libSearch').value);
  }
  if (reveal) setSidebarOpen(true);
  else syncResourceNavigation();
}

function syncResourceNavigation() {
  const sidebar = $('sidebar');
  const visible = !sidebar.classList.contains('collapsed');
  const toggle = $('toggleSidebarBtn');
  toggle.setAttribute('aria-expanded', String(visible));
  toggle.title = visible ? '收起侧栏' : '展开侧栏：我的文件、自带库、第三方库';
  toggle.setAttribute('aria-label', toggle.title);
  if (!visible && sidebar.contains(document.activeElement)) toggle.focus({ preventScroll: true });
  sidebar.inert = state.writing || !visible;
  document.querySelectorAll('[data-resource]').forEach(btn => {
    btn.setAttribute('aria-pressed', String(visible && state.resource === btn.dataset.resource));
  });
}

function searchLibrary(name, resource = 'third') {
  setResource(resource);
  state.libCategory = 'all';
  $('libSearch').value = name;
  renderLibraryCategories();
  renderLibraries(name);
}

function changeInclude(filename, start, length, text) {
  switchActiveFile(filename);
  const editor = $('codeEditor');
  const delta = text.length - length;
  const adjust = pos => pos < start ? pos : Math.max(start, pos + delta);
  const scroll = editor.scrollTop;
  applyEditorEdit(editor, { replaceStart: start, replaceEnd: start + length, insertText: text,
    selStart: adjust(editor.selectionStart), selEnd: adjust(editor.selectionEnd) });
  if (state.files[filename] !== editor.value) editor.dispatchEvent(new Event('input'));
  editor.scrollTop = scroll + (scroll > 0 && text.endsWith('\n') ? 22 : 0);
  syncScroll();
  renderFileListAndTabs();
  updateCursorInfo();
}

function insertHeader(name, local) {
  const target = local ? 'sketch.ino' : state.activeFile;
  const src = state.files[target];
  if (includesIn(src).has(name)) return showToast(target + ' 已引用 ' + name);
  const inc = local ? '#include "' + name + '"' : '#include <' + name + '>';
  const offset = /^#pragma[ \t]+once[ \t]*\r?\n/.exec(src)?.[0].length || 0;
  changeInclude(target, offset, 0, inc + '\n');
  showToast('已在 ' + target + ' 中添加 ' + inc);
}

function syncHeaderButton(btn, headers) {
  const name = btn.dataset.header;
  const used = headers.has(name);
  const wrongCase = !used && [...headers.keys()].find(h => h.toLowerCase() === name.toLowerCase());
  btn.disabled = used;
  btn.textContent = used ? '已引入' : wrongCase ? '修正引用' : '引入';
  return wrongCase;
}

function caseRepair(container, name) {
  const actual = Object.keys(state.files).find(key => key.toLowerCase() === name.toLowerCase());
  if (!actual || name === actual) return false;
  const file = Object.keys(state.files).find(key => includesIn(state.files[key]).has(name));
  if (!file) return false;
  container.append('大小写不一致：' + name + ' / ' + actual,
    sourceAction('修正引用', () => fixHeaderCase(file, name, actual)));
  return true;
}

function fixHeaderCase(file, name, actual) {
  const source = state.files[file];
  const directives = source.replace(/\/\*[\s\S]*?\*\//g, s => s.replace(/[^\n]/g, ' '));
  const line = [...directives.matchAll(/^([ \t]*#[ \t]*include[ \t]*["<])([^">\n]+)[">]/gm)].find(m => m[2] === name);
  if (line && Object.hasOwn(state.files, actual)) {
    changeInclude(file, line.index + line[1].length, name.length, actual);
    $('headerRecovery').classList.add('hidden');
    showToast('已修正为 ' + actual);
  }
}

function boardRepair(container, name) {
  if (!state.fqbn.startsWith('arduino:avr:') || !['WiFi.h', 'WebServer.h', 'Preferences.h', 'ESP32Servo.h'].includes(name)) return false;
  const board = currentBoard()?.display_name || 'AVR';
  container.append(board + ' 不含此 ESP32 库：' + name, sourceAction('另开入门示例', () => {
    const id = state.fqbn === 'arduino:avr:uno' ? 'uno_blink_serial' : 'serial_heartbeat';
    const example = TEMPLATES.find(t => t.id === id);
    projects.openSources(example.name, example.files);
  }));
  return true;
}

function sourceAction(text, fn) {
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.className = 'source-action';
  btn.textContent = text;
  btn.onclick = fn;
  return btn;
}

function fileActions(container, name) {
  if (caseRepair(container, name) || boardRepair(container, name)) return;
  if (isHeader(name)) {
    if (Object.hasOwn(state.files, name)) {
      container.append(sourceAction('打开项目文件', () => { setResource('files'); switchActiveFile(name); }));
    } else if (name.toLowerCase() === 'gif_frames.h') {
      container.append('通常是 GIF 帧数据文件，请使用原工程或生成工具提供的文件。',
        sourceAction('导入本地文件', () => $('sourceInput').click()));
    } else {
      container.append(sourceAction('导入本地文件', () => $('sourceInput').click()),
        sourceAction('新建 ' + name, () => openInlineNewFile(name)));
    }
  }
  container.append(sourceAction('申请新库', () => openLibReqModal(name)));
}

function showHeaderRecovery(name) {
  const box = $('headerRecovery');
  box.replaceChildren();
  box.dataset.header = name;
  const label = document.createElement('strong');
  label.textContent = '找不到 ' + name;
  box.append(label);
  box.classList.remove('hidden');
  if (caseRepair(box, name) || boardRepair(box, name)) return;
  fileActions(box, name);
  box.append(sourceAction('查找库', () => searchLibrary(name, boardLibraries(state.fqbn).some(lib => lib.header === name) ? 'builtin' : 'third')));
}

function renderLocalHeaders() {
  const box = $('localHeaders');
  box.replaceChildren();
  const includes = new Map();
  for (const src of Object.values(state.files)) {
    for (const [name, kind] of includesIn(src || '')) {
      if (!includes.has(name) || kind === 'local') includes.set(name, kind);
    }
  }
  const recovery = $('headerRecovery');
  if (Object.hasOwn(state.files, recovery.dataset.header)) recovery.classList.add('hidden');
  for (const [name, kind] of includes) {
    if (!isHeader(name) || Object.hasOwn(state.files, name)) continue;
    if ([...boardLibraries(state.fqbn), ...state.libraries].some(lib => lib.header === name)) continue;
    const row = document.createElement('div');
    row.className = 'header-needed';
    if (caseRepair(row, name) || boardRepair(row, name)) {
      box.append(row);
      continue;
    }
    if (kind !== 'local') continue;
    const label = document.createElement('span');
    label.textContent = name + ' 不在项目中';
    row.append(label, sourceAction('导入文件', () => $('sourceInput').click()));
    if (name.toLowerCase() !== 'gif_frames.h') row.append(sourceAction('新建同名文件', () => openInlineNewFile(name)));
    box.append(row);
  }
}

function addSources(entries) {
  state.files[state.activeFile] = $('codeEditor').value;
  for (const name of Object.keys(entries)) {
    const low = name.toLowerCase();
    for (const existing of Object.keys(state.files)) {
      if (existing !== name && existing.toLowerCase() === low) {
        delete state.files[existing];
        if (state.activeFile === existing) state.activeFile = name;
      }
    }
  }
  Object.assign(state.files, entries);
  state.activeFile = Object.keys(entries)[0];
  state.activeLine = 1;
  state.renamingFile = null;
  state.fileFilter = $('fileSearch').value = '';
  closeInlineNewFile();
  setResource('files', false);
  syncEditorFromState();
  savePersisted();
  $('codeEditor').focus();
}

async function importHelperRawItems(rawItems) {
  if (!rawItems?.length) return;
  const decoded = {};
  let convertedGbk = 0;
  for (const item of rawItems) {
    const { text, encoding } = decodeSourceBytes(item.bytes, item.name);
    if (encoding === 'gbk') convertedGbk++;
    decoded[item.name] = text;
  }
  const names = Object.keys(decoded);
  const dupNames = names.filter(n => hasFileCaseInsensitive(n));
  let allowOverwrite = false;
  if (dupNames.length > 0) {
    if (!confirm(`以下文件在当前项目中已存在，是否覆盖更新？\n${dupNames.join('、')}`)) return;
    allowOverwrite = true;
  }
  checkSourceNames(state.files, names, state.maxSourceFiles, { allowOverwrite });
  const merged = { ...state.files };
  for (const name of names) {
    const low = name.toLowerCase();
    for (const ex of Object.keys(merged)) {
      if (ex !== name && ex.toLowerCase() === low) delete merged[ex];
    }
    merged[name] = decoded[name];
  }
  const totalBytes = Object.values(merged).reduce((n, t) => n + new TextEncoder().encode(t).length, 0);
  if (totalBytes > state.maxSourceBytes) {
    throw new Error('项目总大小超过 ' + Math.floor(state.maxSourceBytes / 1024) + ' KB，未导入');
  }
  addSources(decoded);
  const gbkTip = convertedGbk > 0 ? `（已自动将 ${convertedGbk} 个 GBK 转为 UTF-8）` : '';
  const verb = dupNames.length > 0 ? '已导入/更新 ' : '已导入 ';
  showToast((names.length === 1 ? verb + names[0] : verb + names.length + ' 个文件') + gbkTip);
}

async function collectDroppedFiles(dataTransfer) {
  const items = dataTransfer?.items ? [...dataTransfer.items] : [];
  const entries = items.map(it => (typeof it.webkitGetAsEntry === 'function' ? it.webkitGetAsEntry() : null)).filter(Boolean);
  if (!entries.length) {
    return { files: [...(dataTransfer?.files || [])], fromFolder: false };
  }
  const hasDir = entries.some(en => en.isDirectory);
  if (!hasDir) {
    return { files: [...(dataTransfer?.files || [])], fromFolder: false };
  }
  const collected = [];
  const walk = async (entry, prefix = '') => {
    if (collected.length >= 300) return;
    if (entry.isFile) {
      const file = await new Promise((res, rej) => entry.file(res, rej));
      Object.defineProperty(file, '_relPath', { value: prefix + entry.name, configurable: true });
      collected.push(file);
    } else if (entry.isDirectory) {
      const reader = entry.createReader();
      for (;;) {
        const chunk = await new Promise((res, rej) => reader.readEntries(res, rej));
        if (!chunk.length) break;
        for (const child of chunk) {
          await walk(child, prefix + entry.name + '/');
        }
      }
    }
  };
  for (const en of entries) await walk(en, '');
  return { files: collected, fromFolder: true };
}

async function importSources(batch, { fromFolder = false } = {}) {
  if (!batch.length || $('importChoice').open) return;
  try {
    // Route folder drops, .zip archives, and .ckproj.json backups through unified project importer
    if (fromFolder || (batch.length === 1 && /\.(zip|json)$/i.test(batch[0].name))) {
      await projects.importFiles(batch, { fromFolder });
      return;
    }
    if (batch.some(f => /\.(zip|json)$/i.test(f.name))) {
      throw new Error('请单独拖入或选择 .zip / .ckproj.json 文件');
    }
    const original = state.files;
    const hasSketch = batch.some(file => /\.ino$/i.test(file.name));
    if (hasSketch) {
      const rawItems = await Promise.all(batch.map(async f => {
        if (f.size > state.maxSourceBytes) throw new Error(`${f.name} 大小超限`);
        return { name: f.name, bytes: new Uint8Array(await f.arrayBuffer()) };
      }));
      const prepared = prepareStandaloneProject(rawItems, {
        maxSourceFiles: state.maxSourceFiles,
        maxSourceBytes: state.maxSourceBytes,
        fallbackName: '导入项目',
      });
      const dialog = $('importChoice');
      const appendOk = rawItems.every(it => SOURCE_NAME.test(it.name) && it.name.length <= 64 && !hasFileCaseInsensitive(it.name));
      $('appendSource').disabled = !appendOk;
      $('importDetail').textContent = prepared.originalEntry + ' · ' + batch.length + ' 个文件。新项目会保留原工程。' +
        (!appendOk ? '含中文文件名或与当前项目重名，请作为新项目打开。' : '追加可能导致 setup 或 loop 重复定义。');
      dialog.returnValue = 'cancel';
      const decision = new Promise(resolve => dialog.addEventListener('close', () => resolve(dialog.returnValue), { once: true }));
      dialog.showModal();
      const choice = await decision;
      if (original !== state.files) throw new Error('项目已切换，请重新导入');
      if (choice === 'new') {
        await projects.openSources(prepared.name, prepared.files);
        if (prepared.convertedGbk > 0) {
          showToast(`已导入 ${prepared.name}（已自动将 ${prepared.convertedGbk} 个 GBK 文件转为 UTF-8）`);
        }
        return;
      }
      if (choice !== 'append') return;
      const entries = await readSources(batch, state);
      addSources(entries);
      showToast(batch.length === 1 ? '已导入 ' + batch[0].name : '已导入 ' + batch.length + ' 个文件');
      return;
    }

    const rawItems = await Promise.all(batch.map(async f => {
      if (f.size > state.maxSourceBytes) throw new Error(`${f.name} 大小超限`);
      return { name: f.name, bytes: new Uint8Array(await f.arrayBuffer()) };
    }));
    if (original !== state.files) throw new Error('项目已切换，请重新导入');
    await importHelperRawItems(rawItems);
  } catch (err) {
    showToast(err.message || '文件读取失败，请重新选择');
  }
}

function openInlineNewFile(name = '') {
  setResource('files');
  if (Object.keys(state.files).length >= state.maxSourceFiles) {
    bumpFileQuotaBadge();
    showToast('文件数量已达上限，请先清理不需要的文件');
    return;
  }
  state.renamingFile = null;
  const inp = $('inlineNewFileInput');
  $('inlineNewFileRow').classList.remove('hidden');
  inp.value = name;
  inp.focus();
  inp.setSelectionRange(0, name.lastIndexOf('.') > 0 ? name.lastIndexOf('.') : name.length);
}

function closeInlineNewFile() {
  $('inlineNewFileRow').classList.add('hidden');
  $('inlineNewFileInput').value = '';
}

function confirmInlineNewFile() {
  const inp = $('inlineNewFileInput');
  const clean = inp.value.trim();
  if (!clean) return closeInlineNewFile();
  try {
    checkSourceNames(state.files, [clean], state.maxSourceFiles);
  } catch (err) {
    showToast(err.message);
    inp.focus();
    inp.select();
    return;
  }
  addSources({ [clean]: isHeader(clean) ? '#pragma once\n' : '' });
  showToast('已新建 ' + clean);
}

function commitRenameFile(oldName, rawNewName) {
  const clean = (rawNewName || '').trim();
  state.renamingFile = null;
  if (!clean || clean === oldName) {
    renderFileListAndTabs();
    return;
  }
  if (!FILE_NAME_RE.test(clean) || clean.length > 64) {
    showToast('文件名不合法：需以字母/数字开头，后缀为 .h / .hpp / .cpp / .c / .ino');
    renderFileListAndTabs();
    return;
  }
  if (hasFileCaseInsensitive(clean, oldName)) {
    showToast(`文件 ${clean} 已存在`);
    renderFileListAndTabs();
    return;
  }
  state.files[state.activeFile] = $('codeEditor').value;
  const content = state.files[oldName];
  delete state.files[oldName];
  state.files[clean] = content;
  if (state.errorLinesByFile[oldName]) {
    state.errorLinesByFile[clean] = state.errorLinesByFile[oldName];
    delete state.errorLinesByFile[oldName];
  }
  if (state.activeFile === oldName) state.activeFile = clean;
  syncEditorFromState();
  savePersisted();
  showToast(`已重命名为 ${clean}`);
}

function deleteProjectFile(name) {
  if (name === 'sketch.ino') return;
  if (!confirm(`确定删除 ${name} 吗？`)) return;
  state.files[state.activeFile] = $('codeEditor').value;
  delete state.files[name];
  delete state.errorLinesByFile[name];
  if (state.renamingFile === name) state.renamingFile = null;
  if (state.activeFile === name) {
    state.activeFile = 'sketch.ino';
    state.activeLine = 1;
  }
  syncEditorFromState();
  savePersisted();
  showToast(`已删除 ${name}`);
}

function clearExtraFiles() {
  const extras = Object.keys(state.files).filter((k) => k !== 'sketch.ino');
  if (extras.length === 0) return;
  if (!confirm(`确定一键清理全部 ${extras.length} 个多余文件，仅保留 sketch.ino 吗？`)) return;
  state.files[state.activeFile] = $('codeEditor').value;
  const mainCode = state.files['sketch.ino'] ?? '';
  const mainErrs = state.errorLinesByFile['sketch.ino'];
  state.files = { 'sketch.ino': mainCode };
  state.errorLinesByFile = mainErrs ? { 'sketch.ino': mainErrs } : {};
  state.activeFile = 'sketch.ino';
  state.activeLine = 1;
  state.renamingFile = null;
  state.fileFilter = '';
  const fs = $('fileSearch');
  if (fs) fs.value = '';
  closeInlineNewFile();
  closeTabPopover();
  syncEditorFromState();
  savePersisted();
  showToast(`已清理 ${extras.length} 个多余文件`);
}

function updateTabOverflowVisibility() {
  const tabs = $('editorTabs');
  const anchor = $('tabOverflowAnchor');
  const countEl = $('tabOverflowCount');
  if (!tabs || !anchor) return;
  const total = Object.keys(state.files).length;
  if (countEl) countEl.textContent = String(total);
  // Include the space the overflow button itself would give back to the tabs.
  const extra = anchor.offsetWidth ? anchor.offsetWidth + parseFloat(getComputedStyle(anchor.parentElement).columnGap) : 0;
  const overflowing = tabs.scrollWidth > tabs.clientWidth + extra + 2;
  const show = total > 3 || overflowing;
  anchor.classList.toggle('hidden', !show);
  if (!show) closeTabPopover();
}

function positionTabPopover() {
  const pop = $('tabListPopover');
  if (!pop) return;
  if (window.innerWidth <= 820) {
    const bar = document.querySelector('.editor-tabs-bar');
    const topPx = bar ? Math.round(bar.getBoundingClientRect().bottom + 6) : 120;
    pop.style.top = `${topPx}px`;
    pop.style.maxHeight = `${Math.max(160, window.innerHeight - topPx - 12)}px`;
  } else {
    pop.style.top = '';
    pop.style.maxHeight = '';
  }
}

function closeTabPopover() {
  const pop = $('tabListPopover');
  if (!pop || pop.classList.contains('hidden')) return;
  pop.classList.add('hidden');
  state.tabPopKbIndex = -1;
}

function renderTabPopoverList() {
  const listEl = $('tabPopList');
  if (!listEl) return;
  const q = ($('tabPopSearch')?.value || '').trim().toLowerCase();
  const names = sortedFileNames().filter((n) => !q || n.toLowerCase().includes(q));
  listEl.innerHTML = '';

  if (names.length === 0) {
    const empty = document.createElement('div');
    empty.className = 'file-empty';
    empty.textContent = `未找到包含“${q}”的文件`;
    listEl.appendChild(empty);
    state.tabPopKbIndex = -1;
    return;
  }

  if (state.tabPopKbIndex >= names.length) state.tabPopKbIndex = 0;

  names.forEach((name, idx) => {
    const isActive = name === state.activeFile;
    const errCount = state.errorLinesByFile[name]?.size || 0;
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'tab-pop-item'
      + (isActive ? ' active' : '')
      + (idx === state.tabPopKbIndex ? ' is-kb' : '');
    btn.title = name;
    btn.dataset.filename = name;

    const left = document.createElement('span');
    left.className = 'tab-pop-item-left';
    const dot = document.createElement('span');
    dot.className = `file-dot ${fileDotClass(name)}`;
    const lbl = document.createElement('span');
    lbl.className = 'tab-pop-item-name';
    lbl.textContent = name;
    left.appendChild(dot);
    left.appendChild(lbl);
    btn.appendChild(left);

    if (errCount > 0) {
      const eb = document.createElement('span');
      eb.className = 'file-err-badge';
      eb.textContent = String(errCount);
      btn.appendChild(eb);
    } else if (isActive) {
      btn.insertAdjacentHTML('beforeend', TAB_CHECK_SVG);
    }

    btn.onclick = () => {
      closeTabPopover();
      switchActiveFile(name);
    };
    listEl.appendChild(btn);
  });
}

function openTabPopover() {
  const pop = $('tabListPopover');
  if (!pop) return;
  closeAllDropdowns();
  closeTopPopovers('tabs');
  pop.classList.remove('hidden');
  positionTabPopover();
  const search = $('tabPopSearch');
  if (search) search.value = '';
  state.tabPopKbIndex = -1;
  renderTabPopoverList();
  setTimeout(() => search?.focus(), 10);
}

function renderFileListAndTabs() {
  const list = $('fileList');
  const tabs = $('editorTabs');
  const searchEl = $('fileSearch');
  list.innerHTML = '';
  tabs.innerHTML = '';

  const allNames = sortedFileNames();
  document.querySelector('.main-col')?.classList.toggle('has-multi-files', allNames.length > 1);
  const mainHeaders = includesIn(state.files['sketch.ino']);
  renderLocalHeaders();
  const totalCount = allNames.length;
  const q = state.fileFilter.trim().toLowerCase();

  if (searchEl) {
    searchEl.classList.toggle('hidden', totalCount < 5 && q === '');
  }

  const visibleNames = q
    ? allNames.filter((n) => n.toLowerCase().includes(q))
    : allNames;

  let activeRowEl = null;
  if (visibleNames.length === 0) {
    const empty = document.createElement('div');
    empty.className = 'file-empty';
    empty.textContent = `未找到匹配“${state.fileFilter.trim()}”的文件`;
    list.appendChild(empty);
  } else {
    for (const name of visibleNames) {
      const dotCls = fileDotClass(name);
      const isActive = name === state.activeFile;
      const errCount = state.errorLinesByFile[name]?.size || 0;

      const row = document.createElement('div');
      row.className = 'file-item' + (isActive ? ' active' : '');
      row.title = name;

      if (state.renamingFile === name) {
        const dot = document.createElement('span');
        dot.className = `file-dot ${dotCls}`;
        const inp = document.createElement('input');
        inp.type = 'text';
        inp.className = 'file-rename-input';
        inp.value = name;
        inp.maxLength = 68;
        inp.autocomplete = 'off';
        inp.spellcheck = false;
        let settled = false;
        const finish = (apply) => {
          if (settled) return;
          settled = true;
          if (apply) commitRenameFile(name, inp.value);
          else {
            state.renamingFile = null;
            renderFileListAndTabs();
          }
        };
        inp.onkeydown = (e) => {
          e.stopPropagation();
          if (e.key === 'Enter') { e.preventDefault(); finish(true); }
          else if (e.key === 'Escape') { e.preventDefault(); finish(false); }
        };
        inp.onblur = () => finish(true);
        inp.onclick = (e) => e.stopPropagation();
        row.appendChild(dot);
        row.appendChild(inp);
        list.appendChild(row);
        setTimeout(() => {
          inp.focus();
          const dotIdx = name.lastIndexOf('.');
          inp.setSelectionRange(0, dotIdx > 0 ? dotIdx : name.length);
        }, 0);
        continue;
      }

      const left = document.createElement('div');
      left.className = 'file-item-left';
      const dot = document.createElement('span');
      dot.className = `file-dot ${dotCls}`;
      const nameSpan = document.createElement('span');
      nameSpan.className = 'file-item-name';
      nameSpan.textContent = name;
      left.appendChild(dot);
      left.appendChild(nameSpan);
      row.appendChild(left);
      row.onclick = () => switchActiveFile(name);
      if (isHeader(name)) {
        const btn = sourceAction('', e => {
          e.stopPropagation();
          const wrongCase = syncHeaderButton(btn, includesIn(state.files['sketch.ino']));
          if (wrongCase) return fixHeaderCase('sketch.ino', wrongCase, name);
          insertHeader(name, true);
        });
        btn.title = 'sketch.ino: #include "' + name + '"';
        btn.dataset.header = name;
        syncHeaderButton(btn, mainHeaders);
        row.appendChild(btn);
      }

      if (errCount > 0) {
        const eb = document.createElement('span');
        eb.className = 'file-err-badge';
        eb.textContent = String(errCount);
        eb.title = `${errCount} 处编译错误`;
        row.appendChild(eb);
      }

      const acts = document.createElement('div');
      acts.className = 'file-item-actions';

      const dl = document.createElement('button');
      dl.type = 'button';
      dl.className = 'file-act-btn file-dl';
      dl.title = `下载 ${name}`;
      dl.innerHTML = DOWNLOAD_SVG;
      dl.onclick = (e) => {
        e.stopPropagation();
        state.files[state.activeFile] = $('codeEditor').value;
        projects.downloadText(name, state.files[name] ?? '', 'text/plain;charset=utf-8');
        showToast(`已下载 ${name}`);
      };
      acts.appendChild(dl);

      if (name !== 'sketch.ino') {
        const ren = document.createElement('button');
        ren.type = 'button';
        ren.className = 'file-act-btn file-rename';
        ren.title = `重命名 ${name}`;
        ren.innerHTML = RENAME_SVG;
        ren.onclick = (e) => {
          e.stopPropagation();
          closeInlineNewFile();
          state.renamingFile = name;
          renderFileListAndTabs();
        };

        const del = document.createElement('button');
        del.type = 'button';
        del.className = 'file-act-btn file-del';
        del.textContent = '×';
        del.title = `删除 ${name}`;
        del.onclick = (e) => {
          e.stopPropagation();
          deleteProjectFile(name);
        };

        acts.appendChild(ren);
        acts.appendChild(del);
      }
      row.appendChild(acts);
      list.appendChild(row);
      if (isActive) activeRowEl = row;
    }
  }

  let activeTabEl = null;
  for (const name of allNames) {
    const dotCls = fileDotClass(name);
    const isActive = name === state.activeFile;
    const errCount = state.errorLinesByFile[name]?.size || 0;

    const tab = document.createElement('button');
    tab.type = 'button';
    tab.className = 'editor-tab' + (isActive ? ' active' : '');
    tab.title = name;
    const dot = document.createElement('span');
    dot.className = `file-dot ${dotCls}`;
    const lbl = document.createElement('span');
    lbl.className = 'editor-tab-name';
    lbl.textContent = name;
    tab.appendChild(dot);
    tab.appendChild(lbl);
    if (errCount > 0) {
      const eb = document.createElement('span');
      eb.className = 'file-err-badge';
      eb.textContent = String(errCount);
      tab.appendChild(eb);
    }
    tab.onclick = () => switchActiveFile(name);
    tabs.appendChild(tab);
    if (isActive) activeTabEl = tab;
  }

  updateFileQuotaUI();
  updateTabOverflowVisibility();
  if (activeTabEl || activeRowEl) {
    requestAnimationFrame(() => {
      activeTabEl?.scrollIntoView({ inline: 'nearest', block: 'nearest' });
      activeRowEl?.scrollIntoView({ block: 'nearest' });
      updateTabOverflowVisibility();
    });
  }
  const pop = $('tabListPopover');
  if (pop && !pop.classList.contains('hidden')) {
    renderTabPopoverList();
  }
}

function switchActiveFile(name) {
  if (name === state.activeFile) return;
  state.files[state.activeFile] = $('codeEditor').value;
  state.activeFile = name;
  state.activeLine = 1;
  syncEditorFromState();
  savePersisted();
}

function syncEditorFromState() {
  const editor = $('codeEditor');
  editor.value = state.files[state.activeFile] || '';
  renderFileListAndTabs();
  if (state.resource !== 'files') renderLibraries($('libSearch').value);
  renderHighlightAndGutter();
  updateCursorInfo();
  updateFqbnPreview();
}

function activeMenusForBoard(b) {
  return boardMenusForCore(b, activeCoreVersionForBoard(b));
}

function updateUploadOptionHighlights() {
  const b = currentBoard();
  const esp = isEspBoard(b) && !isBoardModel(b.base_fqbn);
  const baudMod = esp && Boolean($('flashBaudSelect')?.value && $('flashBaudSelect').value !== '460800');
  const eraseMod = esp && Boolean($('eraseAllChk')?.checked);
  const stdMod = esp && Boolean($('standardLinkChk')?.checked);
  $('espFlashOptsWrap')?.classList.toggle('is-modified', baudMod);
  $('eraseAllWrap')?.classList.toggle('is-modified', eraseMod);
  $('stdLinkWrap')?.classList.toggle('is-modified', stdMod);
  return (baudMod ? 1 : 0) + (eraseMod ? 1 : 0) + (stdMod ? 1 : 0);
}

function updateFqbnPreview() {
  const b = currentBoard();
  syncBlocksButton();
  const unavailable = !b && state.boards.length > 0;
  if (!state.busy) $('compileBtn').disabled = $('flashBtn').disabled = unavailable;
  if (!b) {
    if (unavailable) {
      $('flashNotice').textContent = '当前板型暂未启用。工程已保留，可继续编辑或导出。';
      $('flashNotice').classList.remove('hidden');
      $('fqbnPreview').textContent = state.fqbn === BLUE_PILL ? BLUE_PILL_TARGET : state.fqbn;
      $('toggleOptsBtn').disabled = true;
      $('optionsDrawer').classList.remove('open');
      syncCoreControls();
    }
    return;
  }
  refreshFlashAction();
  const entries = Object.entries(state.boardOptions).sort((a, c) => a[0].localeCompare(c[0]));
  const fqbnStr = entries.length
    ? `${b.base_fqbn}:${entries.map(([k, v]) => `${k}=${v}`).join(',')}`
    : b.base_fqbn;
  $('fqbnPreview').textContent = b.base_fqbn === BLUE_PILL ? bluePillTarget(state.boardOptions) : fqbnStr;

  const esp = isEspBoard(b) && !isBoardModel(b.base_fqbn);
  const menus = activeMenusForBoard(b);
  const hasOpts = menus.length > 0 || isEspBoard(b);
  $('toggleOptsBtn').disabled = !hasOpts;
  $('toggleOptsBtn').title = b.base_fqbn === BLUE_PILL ? '配置串口、USB、编译优化、调试与运行库' : '板卡与烧录配置';
  if (!hasOpts) $('optionsDrawer').classList.remove('open');
  $('espFlashSection')?.classList.toggle('hidden', !esp);
  $('espFlashOptsWrap')?.classList.toggle('hidden', !esp);
  $('eraseAllWrap')?.classList.toggle('hidden', !esp);
  $('stdLinkWrap')?.classList.toggle('hidden', !esp);

  const extraCount = updateUploadOptionHighlights();
  const totalMod = entries.length + extraCount;
  const badge = $('optsCountBadge');
  if (totalMod > 0) {
    badge.textContent = String(totalMod);
    badge.classList.remove('hidden');
  } else {
    badge.classList.add('hidden');
  }
  syncCoreControls();
}

function shortOptLabel(label) {
  return String(label || '').replace(/\s*\([^)]*\)\s*$/, '').trim() || label;
}

function renderOptionsDrawer() {
  const b = currentBoard();
  const grid = $('optionsGrid');
  const uploadSlot = $('uploadModeSlot');
  const presetRow = $('presetRow');
  while (optionMenus.length) optionMenus.pop().destroy();
  grid.innerHTML = '';
  if (uploadSlot) uploadSlot.innerHTML = '';
  presetRow.innerHTML = '';
  renderCoreSegmentedSection();
  if (b?.base_fqbn === BLUE_PILL) {
    const section = $('coreSegSection');
    section.classList.remove('hidden');
    const title = document.createElement('strong');
    title.className = 'core-seg-title';
    title.textContent = 'STM32F103C8T6 · Blue Pill · ' + b.default_core_version;
    const info = document.createElement('span');
    info.className = 'core-seg-note';
    info.textContent = '64 KiB Flash · 20 KiB RAM · USART1 烧录 · 0x08000000';
    section.replaceChildren(title, info);
  }
  const menus = activeMenusForBoard(b);
  if (!b || menus.length === 0) return;

  if (b.presets && b.presets.length > 0) {
    for (const p of b.presets) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.className = 'preset-btn';
      btn.textContent = p.label;
      btn.onclick = (e) => {
        e.stopPropagation();
        closeAllDropdowns();
        state.boardOptions = { ...(p.options || {}) };
        sanitizeOptionsForBoard(b);
        renderOptionsDrawer();
        updateFqbnPreview();
        savePersisted();
        showToast(`已应用预设：${p.label}`);
      };
      presetRow.appendChild(btn);
    }
  }

  const appendOptionRow = (menu, parent) => {
    const row = document.createElement('div');
    const curVal = state.boardOptions[menu.key] ?? menu.default;
    const isMod = curVal !== menu.default;
    row.className = 'opt-row' + (isMod ? ' is-modified' : '');

    const label = document.createElement('span');
    label.className = 'opt-label';
    const dot = document.createElement('span');
    if (menu.fast_path === 'upload_only') {
      dot.className = 'opt-dot opt-dot-upload';
      dot.title = '仅影响烧录方式，不触发重新编译';
    } else if (menu.fast_path === 'zero_cold_start') {
      dot.className = 'opt-dot opt-dot-fast';
      dot.title = '复用预编译底座（零冷启动）';
    } else {
      dot.className = 'opt-dot opt-dot-dyn';
      dot.title = '首次配置后缓存复用';
    }
    const nameSpan = document.createElement('span');
    nameSpan.textContent = shortOptLabel(menu.label);
    nameSpan.title = menu.label;
    label.appendChild(dot);
    label.appendChild(nameSpan);

    const csel = document.createElement('div');
    csel.className = 'csel';
    const ctrl = mountDropdown(csel, {
      keepDrawerOpen: true,
      menuMinWidth: menu.key === 'PartitionScheme' ? 308 : 232,
      onChange: (val) => {
        if (val === menu.default) {
          delete state.boardOptions[menu.key];
          row.classList.remove('is-modified');
        } else {
          state.boardOptions[menu.key] = val;
          row.classList.add('is-modified');
        }
        updateFqbnPreview();
        savePersisted();
        try { validateBoardLayout(menus, state.boardOptions); } catch (e) { showToast(e.message); }
      },
    });
    ctrl.setItems(
      menu.choices.map((ch) => ({
        value: ch.value,
        label: ch.label,
        sub: ch.value === menu.default ? '默认' : '',
      })),
      curVal,
    );
    optionMenus.push(ctrl);

    row.appendChild(label);
    row.appendChild(csel);
    parent.appendChild(row);
  };

  const groups = [
    { title: b.base_fqbn === BLUE_PILL ? '串口与 USB' : '存储与核心', match: c => c === 'flash' || c === 'hardware' || (b.base_fqbn === BLUE_PILL && c === 'usb') },
    { title: 'USB 配置', match: c => b.base_fqbn !== BLUE_PILL && c === 'usb' },
    { title: b.base_fqbn === BLUE_PILL ? '编译与调试' : '运行与调试', match: c => c === 'runtime' },
  ];
  const uploadMenus = menus.filter((m) => m.category === 'upload');
  const activeGroups = groups
    .map((g) => ({ title: g.title, items: menus.filter((m) => g.match(m.category)) }))
    .filter((g) => g.items.length > 0);

  for (const grp of activeGroups) {
    if (activeGroups.length > 1) {
      const h = document.createElement('div');
      h.className = 'opt-sec-title';
      h.textContent = grp.title;
      grid.appendChild(h);
    }
    for (const menu of grp.items) appendOptionRow(menu, grid);
  }

  if (uploadSlot && uploadMenus.length > 0) {
    for (const menu of uploadMenus) appendOptionRow(menu, uploadSlot);
  }
  updateUploadOptionHighlights();
}

function sanitizeOptionsForBoard(b) {
  const menus = activeMenusForBoard(b);
  if (!b || menus.length === 0) {
    if (!b) return;
    state.boardOptions = {};
    return;
  }
  const valid = {};
  for (const m of menus) {
    const v = state.boardOptions[m.key];
    if (v && v !== m.default && m.choices.some((c) => c.value === v)) {
      valid[m.key] = v;
    }
  }
  state.boardOptions = valid;
}

const LIB_CAT_GROUPS = [
  { id: 'all', label: '全部', match: () => true },
  { id: 'sensors', label: '传感器', match: (c) => c === 'sensors' },
  { id: 'display', label: '显示/灯效', match: (c) => c === 'display' },
  { id: 'comm', label: '通信/网络', match: (c) => c === 'communication' },
  { id: 'control', label: '电机/IO', match: (c) => c === 'device control' || c === 'signal input/output' },
  { id: 'other', label: '数据/工具', match: (c) => !['sensors', 'display', 'communication', 'device control', 'signal input/output'].includes(c) },
];

function renderLibraryCategories() {
  const wrap = $('libCats');
  wrap.classList.toggle('hidden', state.resource !== 'third');
  if (state.resource !== 'third') return;
  wrap.innerHTML = '';
  for (const g of LIB_CAT_GROUPS) {
    const cnt = state.libraries.filter((l) => g.match((l.category || '').toLowerCase())).length;
    if (g.id !== 'all' && cnt === 0) continue;
    const btn = document.createElement('button');
    btn.className = 'lib-cat-btn' + (state.libCategory === g.id ? ' active' : '');
    btn.textContent = `${g.label} ${cnt}`;
    btn.onclick = () => {
      state.libCategory = g.id;
      renderLibraryCategories();
      renderLibraries($('libSearch').value);
    };
    wrap.appendChild(btn);
  }
}

function renderLibraries(filter = '') {
  const q = filter.trim().toLowerCase();
  const catGroup = LIB_CAT_GROUPS.find((g) => g.id === state.libCategory) || LIB_CAT_GROUPS[0];
  const list = $('libList');
  list.innerHTML = '';
  const builtin = state.resource === 'builtin';
  const catalog = builtin ? boardLibraries(state.fqbn) : state.libraries;
  const matches = lib => matchesLibrary(lib, q);
  const items = catalog.filter(lib => catGroup.match((lib.category || '').toLowerCase()) && (!q || matches(lib)));
  items.sort((a, b) => Number(compatible(b, state.fqbn)) - Number(compatible(a, state.fqbn)));
  const targetHeaders = includesIn(state.files[state.activeFile]);
  $('libTarget').textContent = '引入到 ' + state.activeFile;
  const platform = state.fqbn === PICO ? 'Pico' : [MINIMA, R4_WIFI].includes(state.fqbn) ? 'UNO R4' :
    state.fqbn.split(':')[1].toUpperCase();
  $('libSource').textContent = builtin ? platform + ' 常用自带库' : '预装第三方库';
  $('libCount').textContent = items.length === catalog.length ? catalog.length : items.length + ' / ' + catalog.length;
  if (items.length === 0) {
    const empty = document.createElement('div');
    empty.className = 'lib-empty-wrap';
    const msg = document.createElement('span');
    empty.appendChild(msg);
    if (!builtin && state.libraryStatus === 'loading') {
      msg.textContent = '正在读取库目录…';
    } else if (!builtin && state.libraryStatus === 'error') {
      msg.textContent = '未能加载第三方库目录';
      empty.append(sourceAction('重新加载', fetchLibraries));
    } else if (q) {
      msg.textContent = '当前目录未找到「' + filter.trim() + '」';
      const other = builtin ? state.libraries : boardLibraries(state.fqbn);
      if (catalog.some(matches)) {
        empty.append(sourceAction('在所有分类中搜索', () => searchLibrary(filter.trim())));
      } else if (other.some(matches)) {
        empty.append(sourceAction(builtin ? '查看第三方库' : '查看开发板自带库',
          () => searchLibrary(filter.trim(), builtin ? 'third' : 'builtin')));
      }
      fileActions(empty, filter.trim());
    } else {
      msg.textContent = '当前目录暂无可用库';
    }
    list.appendChild(empty);
    return;
  }
  for (const lib of items) {
    const archs = (lib.architectures || []).map((a) => a.toLowerCase());
    let archBadge = '';
    if (archs.length > 0 && !archs.includes('*')) {
      if (archs.includes('esp32') && !archs.includes('avr')) {
        archBadge = '<span class="lib-arch-badge lib-arch-esp32">ESP32</span>';
      } else if (archs.includes('avr') && !archs.includes('esp32')) {
        archBadge = '<span class="lib-arch-badge lib-arch-avr">AVR</span>';
      }
    }
    const card = document.createElement('div');
    card.className = 'lib-card';
    card.title = lib.sentence ? `${lib.name} — ${lib.sentence}` : lib.name;
    card.innerHTML = `
      <div class="lib-card-top">
        <span class="lib-name"></span>
        ${archBadge}
        <span class="lib-ver"></span>
      </div>
      <div class="lib-card-sub">
        <span class="lib-hdr"></span>
        <button class="lib-insert-btn" type="button"></button>
      </div>
    `;
    card.querySelector('.lib-name').textContent = lib.name;
    card.querySelector('.lib-ver').textContent = lib.version ? 'v' + lib.version : '';
    card.querySelector('.lib-hdr').textContent = '<' + lib.header + '>';
    const button = card.querySelector('.lib-insert-btn');
    const supported = compatible(lib, state.fqbn);
    button.disabled = !supported || targetHeaders.has(lib.header);
    button.textContent = !supported ? '不兼容' : button.disabled ? '已引入' : '+ 引入';
    button.title = state.activeFile + ': #include <' + lib.header + '>';
    if (!supported) {
      const note = document.createElement('div');
      note.className = 'lib-warning';
      note.textContent = '不支持当前板型，适用架构：' + archs.join(' / ');
      if (/servo/i.test(lib.name)) note.append(sourceAction('查看其他舵机库', () => searchLibrary('舵机')));
      card.append(note);
    }
    button.onclick = () => {
      insertHeader(lib.header, false);
      renderLibraries(filter);
    };
    list.appendChild(card);
  }
}

function formatEtaText(sec) {
  const s = Math.max(1, Math.round(sec));
  if (s < 60) return `预计约 ${s} 秒`;
  const m = Math.floor(s / 60);
  const r = s % 60;
  return r > 0 ? `预计约 ${m} 分 ${r} 秒` : `预计约 ${m} 分钟`;
}

function estimatePoolEta(pool, queued, statsByPool) {
  if (queued <= 0) return '无需排队';
  if (pool === 'stm32' || pool === 'extended') return '等待编译';
  const avrQ = statsByPool.avr?.queued || 0;
  const rvQ = statsByPool.esp32_riscv?.queued || 0;
  const totRun =
    (statsByPool.avr?.running || 0) +
    (statsByPool.esp32_riscv?.running || 0) +
    (statsByPool.esp32_xtensa?.running || 0);
  const slots = Math.max(4, totRun);
  let work = 0;
  if (pool === 'avr') work = queued * 1.6;
  else if (pool === 'esp32_riscv') work = avrQ * 1.6 + queued * 5.5;
  else work = avrQ * 1.6 + rvQ * 5.5 + queued * 6.5;
  return formatEtaText(work / slots);
}

let queueStreamES = null;
let queueStreamReconnectTimer = null;
let queueFailCount = 0;
let lastQueueEventAt = 0;
let queueLastStats = {
  avr: { queued: 0, running: 0 },
  esp32_riscv: { queued: 0, running: 0 },
  esp32_xtensa: { queued: 0, running: 0 },
};
let queueLastMaxDepth = 500;

function formatClockHMS(tsMs) {
  const d = tsMs ? new Date(tsMs) : new Date();
  const pad = (n) => String(n).padStart(2, '0');
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

function setQueueConnBadge(mode) {
  const badge = $('qpLiveBadge');
  const txt = $('qpLiveText');
  const dot = $('serverDot');
  if (badge && txt) {
    badge.classList.remove('is-live', 'is-reconnecting', 'is-offline');
    if (mode === 'live') {
      badge.classList.add('is-live');
      txt.textContent = 'LIVE';
    } else if (mode === 'reconnecting') {
      badge.classList.add('is-reconnecting');
      txt.textContent = '重连中';
    } else {
      badge.classList.add('is-offline');
      txt.textContent = '离线';
    }
  }
  if (dot) {
    dot.classList.toggle('is-pulse', mode === 'live');
  }
}

function applyQueueSnapshot(statsByPool, maxDepth = 500, tsMs = Date.now()) {
  queueFailCount = 0;
  lastQueueEventAt = Date.now();
  queueLastStats = {
    ...(statsByPool?.extended ? { extended: statsByPool.extended } : {}),
    ...(statsByPool?.stm32 ? { stm32: statsByPool.stm32 } : {}),
    avr: { queued: statsByPool?.avr?.queued || 0, running: statsByPool?.avr?.running || 0 },
    esp32_riscv: { queued: statsByPool?.esp32_riscv?.queued || 0, running: statsByPool?.esp32_riscv?.running || 0 },
    esp32_xtensa: { queued: statsByPool?.esp32_xtensa?.queued || 0, running: statsByPool?.esp32_xtensa?.running || 0 },
  };
  queueLastMaxDepth = maxDepth || 500;

  const { totalQueued, totalRunning } = queueTotals(queueLastStats);

  const qPill = $('queuePill');
  if (totalQueued === 0 && totalRunning === 0) {
    $('queueText').textContent = '在线';
    qPill.className = 'status-chip status-green queue-pill-btn';
    $('serverDot').style.background = 'var(--green)';
  } else if (totalQueued === 0) {
    $('queueText').textContent = `编译中 ${totalRunning}`;
    qPill.className = 'status-chip pill-blue queue-pill-btn';
    $('serverDot').style.background = 'var(--accent)';
  } else {
    $('queueText').textContent = `排队 ${totalQueued} · 编 ${totalRunning}`;
    qPill.className = (totalQueued > 20 ? 'status-chip pill-amber' : 'status-chip status-green') + ' queue-pill-btn';
    $('serverDot').style.background = totalQueued > 20 ? 'var(--amber)' : 'var(--green)';
  }
  setQueueConnBadge('live');
  renderQueuePopover(queueLastStats, queueLastMaxDepth, tsMs);
}

function markQueueDisconnected(hardOffline = false) {
  const qPill = $('queuePill');
  if (!hardOffline && navigator.onLine !== false) {
    $('queueText').textContent = '重连中';
    qPill.className = 'status-chip pill-amber queue-pill-btn';
    $('serverDot').style.background = 'var(--amber)';
    setQueueConnBadge('reconnecting');
    return;
  }
  $('queueText').textContent = '离线';
  qPill.className = 'status-chip pill-red queue-pill-btn';
  $('serverDot').style.background = 'var(--red)';
  setQueueConnBadge('offline');
}

function queueTotals(pools) {
  const stats = Object.values(pools);
  return {
    totalQueued: stats.reduce((n, pool) => n + (pool?.queued || 0), 0),
    totalRunning: stats.reduce((n, pool) => n + (pool?.running || 0), 0),
  };
}

function renderQueuePopover(statsByPool, maxDepth = 500, tsMs = null) {
  const rows = $('qpRows');
  const cap = $('qpCapText');
  if (!rows || !cap) return;
  const { totalQueued, totalRunning } = queueTotals(statsByPool);
  cap.textContent = `总排队 ${totalQueued} / ${maxDepth} · 编译中 ${totalRunning}`;
  const upd = $('qpUpdatedAt');
  if (upd && tsMs) upd.textContent = `实时 · ${formatClockHMS(tsMs)}`;

  const defs = [
    { key: 'avr', label: 'AVR (Uno / Nano / Mega)', prio: '高优先', cls: 'is-avr' },
    { key: 'esp32_riscv', label: 'ESP32 RISC-V (C3 / C5 / C6)', prio: '中优先', cls: 'is-rv' },
    { key: 'esp32_xtensa', label: 'ESP32 Xtensa (ESP32 / S2 / S3)', prio: '标准', cls: 'is-xt' },
  ];
  if (statsByPool.extended) defs.push({ key: 'extended', label: 'ESP8266 / UNO R4 / Pico', prio: '标准', cls: 'is-xt' });
  if (statsByPool.stm32) defs.push({ key: 'stm32', label: 'STM32 (Blue Pill)', prio: '标准', cls: 'is-xt' });
  const scaleMax = Math.max(4, totalQueued + totalRunning, ...defs.map((d) => (statsByPool[d.key]?.queued || 0) + (statsByPool[d.key]?.running || 0)));
  rows.innerHTML = '';
  for (const d of defs) {
    const q = statsByPool[d.key]?.queued || 0;
    const r = statsByPool[d.key]?.running || 0;
    const pct = q + r === 0 ? 0 : Math.max(8, Math.min(100, Math.round(((q + r) / scaleMax) * 100)));

    const row = document.createElement('div');
    row.className = 'qp-row';
    const top = document.createElement('div');
    top.className = 'qp-row-top';
    const left = document.createElement('span');
    left.className = 'qp-pool-name';
    left.textContent = d.label + ' ';
    const pr = document.createElement('span');
    pr.className = 'qp-prio';
    pr.textContent = d.prio;
    left.appendChild(pr);
    const right = document.createElement('span');
    right.className = 'qp-nums' + (q + r > 0 ? ' is-busy' : '');
    const etaStr = q > 0 ? estimatePoolEta(d.key, q, statsByPool) : (r > 0 ? '编译中' : '空闲');
    right.textContent = `排 ${q} · 编 ${r} · ${etaStr}`;
    top.appendChild(left);
    top.appendChild(right);

    const bar = document.createElement('div');
    bar.className = 'qp-bar';
    const fill = document.createElement('div');
    fill.className = `qp-bar-fill ${d.cls}`;
    fill.style.width = `${pct}%`;
    bar.appendChild(fill);

    row.appendChild(top);
    row.appendChild(bar);
    rows.appendChild(row);
  }
}

async function pollQueueStatusOnce() {
  try {
    const resp = await fetch('/v1/queue/status', { cache: 'no-store' });
    if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
    const data = await resp.json();
    applyQueueSnapshot(data.pools || {}, data.max_queue_depth || 500, data.ts || Date.now());
    return true;
  } catch (_) {
    queueFailCount++;
    markQueueDisconnected(queueFailCount >= 2 || navigator.onLine === false);
    return false;
  }
}

function connectQueueStream(forceRestart = false) {
  if (queueStreamReconnectTimer) {
    clearTimeout(queueStreamReconnectTimer);
    queueStreamReconnectTimer = null;
  }
  if (queueStreamES && !forceRestart && queueStreamES.readyState === EventSource.OPEN) {
    return;
  }
  if (queueStreamES) {
    try { queueStreamES.close(); } catch (_) {}
    queueStreamES = null;
  }
  if (typeof EventSource === 'undefined') {
    pollQueueStatusOnce();
    return;
  }
  try {
    const es = new EventSource('/v1/queue/stream');
    queueStreamES = es;
    es.addEventListener('queue_status', (ev) => {
      try {
        const data = JSON.parse(ev.data);
        applyQueueSnapshot(data.pools || {}, data.max_queue_depth || 500, data.ts || Date.now());
      } catch (_) {}
    });
    es.addEventListener('heartbeat', (ev) => {
      queueFailCount = 0;
      lastQueueEventAt = Date.now();
      let tsMs = Date.now();
      try {
        const data = JSON.parse(ev.data);
        if (data && data.ts) tsMs = data.ts;
      } catch (_) {}
      setQueueConnBadge('live');
      const upd = $('qpUpdatedAt');
      if (upd) upd.textContent = `实时 · ${formatClockHMS(tsMs)}`;
    });
    es.onerror = () => {
      if (queueStreamES !== es) return;
      try { es.close(); } catch (_) {}
      queueStreamES = null;
      queueFailCount++;
      markQueueDisconnected(queueFailCount >= 2 || navigator.onLine === false);
      // Probe lightweight JSON immediately on first hiccup, then reconnect SSE cleanly.
      const delayMs = queueFailCount === 1 ? 1200 : Math.min(8000, queueFailCount * 2000);
      queueStreamReconnectTimer = setTimeout(async () => {
        const ok = await pollQueueStatusOnce();
        if (ok || navigator.onLine !== false) {
          connectQueueStream(true);
        }
      }, delayMs);
    };
  } catch (_) {
    pollQueueStatusOnce();
  }
}

let activeJobTracker = null;

function stopActiveJobTimer() {
  if (activeJobTracker?.timer) {
    clearInterval(activeJobTracker.timer);
    activeJobTracker.timer = null;
  }
}

function updateQueueCard({ mode = 'queue', title = '', sub = '', eta = '', pct = 0, meta = '', showCancel = false, elapsedText = null }) {
  const card = $('queueCard');
  if (!card) return;
  card.classList.remove('hidden', 'mode-compile', 'mode-done', 'mode-err');
  if (mode === 'compile') card.classList.add('mode-compile');
  else if (mode === 'done') card.classList.add('mode-done');
  else if (mode === 'err') card.classList.add('mode-err');
  $('qcTitle').textContent = title;
  $('qcSub').textContent = sub;
  $('qcSub').title = sub;
  $('qcEta').textContent = eta;
  $('qcFill').style.width = `${Math.max(0, Math.min(100, pct))}%`;
  $('qcMeta').textContent = meta;
  $('cancelJobBtn').classList.toggle('hidden', !showCancel);
  if (elapsedText !== null) $('qcElapsed').textContent = elapsedText;
}

async function cancelActiveJob() {
  const jid = activeJobTracker?.jobId;
  if (!jid) return;
  const btn = $('cancelJobBtn');
  btn.disabled = true;
  btn.textContent = '取消中...';
  try {
    const resp = await fetch(`/v1/jobs/${jid}/cancel`, { method: 'POST' });
    if (resp.ok) {
      appendBuildLog(`[取消] 已取消任务 ${jid}`, 'log-line-warn');
      showToast('已取消当前排队任务');
    } else {
      const d = await resp.json().catch(() => ({}));
      showToast(d.error || '任务已开始或结束，无法取消');
    }
  } catch (err) {
    showToast(`取消失败：${err.message}`);
  } finally {
    btn.disabled = false;
    btn.textContent = '取消排队';
  }
}

function syncBoardPicker(ctrl) {
  if (!ctrl) return;
  syncBlocksButton();
  const available = state.editorMode === 'blocks'
    ? state.boards.filter(b => !blocksSupport(b).reason) : state.boards;
  const sel = $('boardSelect');
  sel.replaceChildren(...available.map(b => new Option(b.display_name || b.base_fqbn, b.base_fqbn)));
  sel.value = state.fqbn;
  const groupRank = b => b.arch_pool === 'avr' ? 2 : b.arch_pool === 'stm32' ? 3 :
    b.base_fqbn.startsWith('esp8266:') ? 4 : b.base_fqbn === PICO ? 6 : b.arch_pool === 'extended' ? 5 : isBoardModel(b.base_fqbn) ? 1 : 0;
  const groups = ['ESP32 通用', 'ESP32 开发板', 'Arduino AVR', 'STM32 系列', 'ESP8266', 'Arduino UNO R4', 'Raspberry Pi'];
  const caps = flashCapabilities();
  const sorted = [...available].sort((a, b) => groupRank(a) - groupRank(b) ||
    (a.display_name || a.base_fqbn).localeCompare(b.display_name || b.base_fqbn));
  ctrl.setItems(sorted.map(b => {
    const id = b.base_fqbn;
    const options = id === state.fqbn ? state.boardOptions : {};
    const reason = flashRestriction(id, options, caps);
    const ext = id === PICO ? 'UF2' : b.arch_pool === 'avr' ? 'HEX' : 'BIN';
    const beta = id === BLUE_PILL || isAVR32U4(id) || isBoardModel(id) || isExtended(id) || isMega2560(id, options);
    return {
      value: id,
      label: (b.display_name || id).replace('（测试中）', ''),
      shortLabel: id === BLUE_PILL ? 'STM32F103C8T6' : undefined,
      chip: boardChipLabel(b),
      group: groups[groupRank(b)],
      sub: reason ? '下载 ' + ext : beta ? '烧录测试中' : '可烧录',
    };
  }), state.fqbn);
}

async function refreshBoards(initial = false) {
  try {
    const resp = await fetch('/v1/boards', { cache: 'no-store', headers: { 'X-ACBE-AVR32U4': 'download', 'X-ACBE-Board-Models': 'download', 'X-ACBE-Extended': 'flash-v1' } });
    if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
    const data = await resp.json();
    state.boards = data.boards || [];
    for (const id of ['shareProjectBtn', 'shareProject']) {
      $(id).classList.toggle('hidden', !data.project_sharing);
    }
    if (typeof data.max_source_files === 'number' && data.max_source_files > 0) {
      state.maxSourceFiles = data.max_source_files;
    }
    if (typeof data.max_source_bytes === 'number' && data.max_source_bytes > 0) {
      state.maxSourceBytes = data.max_source_bytes;
    }
    updateFileQuotaUI();
    const statsByPool = {};
    for (const b of state.boards) {
      if (!statsByPool[b.arch_pool]) {
        statsByPool[b.arch_pool] = { queued: b.queue?.queued || 0, running: b.queue?.running || 0 };
      }
    }
    applyQueueSnapshot(statsByPool, data.max_queue_depth || 500, Date.now());

    if (initial) {
      const entry = new URL(location.href);
      const sharing = entry.hash.startsWith('#share=');
      const requested = sharing ? null : entry.searchParams.get('board');
      const openBlocks = !sharing && entry.searchParams.get('mode') === 'blocks';
      const linked = state.boards.find(b => b.base_fqbn === requested);
      if (linked && state.fqbn !== requested) {
        const reason = state.editorMode === 'blocks' && blocksSupport(linked).reason;
        if (reason) {
          showToast(reason);
        } else {
          state.fqbn = requested;
          state.boardOptions = {};
          clearErase();
        }
      }
      if (state.editorMode === 'blocks') {
        const { reason } = blocksSupport(currentBoard());
        if (reason) {
          state.editorMode = 'code';
          state.blocksSyncedCode = null;
          showToast(reason);
        }
      }
      sanitizeOptionsForBoard(currentBoard());
      syncBoardPicker(dropdownRegistry.get('board'));
      if (state.resource !== 'files') renderLibraries($('libSearch').value);
      renderLocalHeaders();
      renderOptionsDrawer();
      updateFqbnPreview();
      syncTemplatePickerForMode();

      // Consume link presets with the board catalogue, even if libraries are still loading.
      if (state.boards.length && (linked || openBlocks)) {
        if (linked) entry.searchParams.delete('board');
        if (openBlocks) entry.searchParams.delete('mode');
        history.replaceState(history.state, '', entry);
      }
      if (openBlocks || state.editorMode === 'blocks') {
        setEditorMode('blocks', { fromProject: true, silent: true });
      }
    }
  } catch (_) {
    queueFailCount++;
    markQueueDisconnected(queueFailCount >= 2 || navigator.onLine === false);
  }
}

async function fetchLibraries() {
  state.libraryStatus = 'loading';
  if (state.resource === 'third') renderLibraries($('libSearch').value);
  try {
    const resp = await fetch('/v1/libraries');
    if (!resp.ok) throw new Error();
    const data = await resp.json();
    if (!Array.isArray(data.libraries)) throw new Error();
    state.libraries = data.libraries;
    state.libraryStatus = 'ready';
    renderLocalHeaders();
  } catch {
    state.libraryStatus = 'error';
  }
  if (state.resource === 'third') {
    renderLibraryCategories();
    renderLibraries($('libSearch').value);
  }
}

function syncTemplatePickerForMode() {
  const sel = $('templateSelect');
  const ctrl = dropdownRegistry.get('template');
  if (!sel || !ctrl) return;
  const isBlocks = state.editorMode === 'blocks';
  const blockTpls = blocksStudio?.templates || [];
  if (isBlocks) {
    sel.innerHTML = '<option value="">积木范例</option>';
    for (const t of blockTpls) {
      const opt = document.createElement('option');
      opt.value = t.id;
      opt.textContent = t.name;
      sel.appendChild(opt);
    }
    ctrl.setItems(
      blockTpls.map((t) => ({ value: t.id, label: t.name, sub: t.badge })),
      '',
    );
    const lbl = $('templatePicker')?.querySelector('.csel-label');
    if (lbl) lbl.textContent = '积木范例';
  } else {
    sel.innerHTML = '<option value="">示例</option>';
    const templates = TEMPLATES.filter(t => t.fqbn !== BLUE_PILL || state.boards.some(b => b.base_fqbn === BLUE_PILL));
    for (const t of templates) {
      const opt = document.createElement('option');
      opt.value = t.id;
      opt.textContent = t.name;
      sel.appendChild(opt);
    }
    ctrl.setItems(
      templates.map((t) => ({
        value: t.id,
        label: t.name,
        sub: t.id === 'serial_heartbeat' ? '当前板型' : t.fqbn === BLUE_PILL ? 'STM32' : t.fqbn.includes('avr') ? 'AVR' : t.fqbn.split(':').pop().toUpperCase(),
      })),
      '',
    );
    const lbl = $('templatePicker')?.querySelector('.csel-label');
    if (lbl) lbl.textContent = '示例';
  }
}

function populateTemplates() {
  const sel = $('templateSelect');
  const applyTemplateById = (tplId) => {
    if (!tplId) return;
    if (state.editorMode === 'blocks') {
      blocksStudio?.selectTemplateById(tplId);
      sel.value = '';
      dropdownRegistry.get('template')?.setValue('');
      const lbl = $('templatePicker')?.querySelector('.csel-label');
      if (lbl) lbl.textContent = '积木范例';
      return;
    }
    const tpl = TEMPLATES.find((x) => x.id === tplId);
    if (!tpl) return;
    const universal = tpl.id === 'serial_heartbeat';
    trackEvent('example_load', { boardFqbn: universal ? state.fqbn : tpl.fqbn, meta: { template: tpl.id } });
    if (universal) projects.openSources(tpl.name, tpl.files);
    else projects.create({
      name: tpl.name, fqbn: tpl.fqbn, boardOptions: tpl.options,
      files: tpl.files, activeFile: 'sketch.ino',
    });
    sel.value = '';
    dropdownRegistry.get('template')?.setValue('');
  };
  sel.onchange = () => applyTemplateById(sel.value);
  const tplCtrl = mountDropdown($('templatePicker'), {
    selectEl: sel,
    placeholder: '示例',
    menuMinWidth: 344,
    onChange: (val) => applyTemplateById(val),
  });
  dropdownRegistry.set('template', tplCtrl);
  syncTemplatePickerForMode();
}

function verifyDownload(fw) {
  return ensureFirmware(fw, phase => {
    if (state.lastFirmware !== fw) return;
    if (!sameBuild(fw.inputs, currentInputs())) return invalidateFirmware();
    const done = phase === 'done';
    const failed = phase === 'error';
    if (done && fw.delivery) {
      const { local, download, sha } = fw.delivery;
      appendBuildLog(local ? '[固件] 浏览器已校验缓存命中' :
        '[固件] 下载 ' + Math.round(download) + 'ms · SHA-256 校验 ' + Math.round(sha) + 'ms', 'log-line-info');
    }
    const title = done ? '固件已就绪' : failed ? '固件下载或校验失败' : '编译完成 · 正在下载和校验固件';
    const stageShort = done ? '固件已就绪' : failed ? '校验失败' : '校验固件中…';
    const color = done ? 'pill-green' : failed ? 'pill-red' : 'pill-blue';
    setPipeline('verify', phase);
    setStage(stageShort, color, title);
    if (done && !state.busy) document.dispatchEvent(new Event('studio:success'));
    setProgress(done ? 100 : failed ? 0 : 95, false);
    const badge = $('shaPill');
    badge.textContent = done ? `SHA-256 ✓ ${fw.sha256.slice(0, 10)}` : failed ? '未通过校验' : 'SHA-256 校验中';
    badge.className = `pill ${color}`;
    updateQueueCard({
      ...fw.summary, title,
      mode: done ? 'done' : failed ? 'err' : 'compile',
      pct: done ? 100 : failed ? 0 : 95,
    });
  });
}

function formatBytes(n) {
  if (n >= 1024 * 1024) return (n / (1024 * 1024)).toFixed(2) + ' MB';
  if (n >= 1024) return (n / 1024).toFixed(1) + ' KB';
  return n + ' B';
}

function hideBuildBadges() {
  for (const id of ['timePill', 'sizePill', 'flashGauge', 'ramGauge', 'shaPill', 'cachePill']) {
    $(id).classList.add('hidden');
  }
}

async function runCompile(withFlash = false) {
  const board = currentBoard();
  if (!board) throw new Error('尚未加载开发板列表');
  if (state.editorMode === 'blocks') {
    const { reason } = blocksSupport(board);
    if (reason) throw new Error(reason);
  }
  if (state.editorMode === 'blocks' && blocksStudio) {
    blocksStudio.flushForBuild();
  } else {
    state.files[state.activeFile] = $('codeEditor').value;
  }
  savePersisted();

  const target = snapshotTarget(board, state.boardOptions);
  validateBoardLayout(activeMenusForBoard(board), target.boardOptions);
  const inputs = currentInputs();

  const fileNames = Object.keys(inputs.files);
  if (fileNames.some(f => f.toLowerCase() === 'sketch.ino.cpp')) {
    throw new Error('sketch.ino.cpp 是 Arduino 自动生成的文件名，请将自己的文件改名为其他 .cpp 文件。');
  }
  if (fileNames.length > state.maxSourceFiles) {
    throw new Error(`工程文件数量超限（当前 ${fileNames.length} 个，上限 ${state.maxSourceFiles} 个），请先清理多余文件`);
  }
  const enc = new TextEncoder();
  const totalBytes = fileNames.reduce((acc, k) => acc + enc.encode(inputs.files[k] || '').length, 0);
  if (totalBytes > state.maxSourceBytes) {
    throw new Error(`工程源码总大小超限（当前 ${formatBytes(totalBytes)}，上限 ${formatBytes(state.maxSourceBytes)}）`);
  }

  if (state.editorMode !== 'blocks') switchConsoleTab('build');
  clearBuildLog();
  clearErrors();
  hideBuildBadges();
  $('downloadBtn').disabled = true;
  if ($('mobDownloadBtn')) $('mobDownloadBtn').disabled = true;
  $('queueCard').classList.add('hidden');
  state.lastFirmware = null;

  const t0 = performance.now();
  setPipeline('submit', 'active');
  setStage('提交中...', 'pill-blue');
  setProgress(12, true);
  const coreVer = activeCoreVersionForBoard(board);
  if (state.editorMode === 'blocks' && state.protectedBuild) {
    appendBuildLog('[积木模式] 正在编译当前画布积木生成的 sketch.ino（原手写代码未改动）', 'log-line-info');
  }
  appendBuildLog(`[提交] ${board.display_name}${coreVer ? ` · Core ${coreVer}` : ''} · ${$('fqbnPreview').textContent}`, 'log-line-info');

  const stdLink = inputs.standardLink;
  const payload = {
    fqbn: target.baseFqbn,
    core_version: coreVer || undefined,
    board_options: Object.keys(target.boardOptions).length ? target.boardOptions : undefined,
    files: inputs.files,
    no_cache: $('noCacheChk').checked,
    standard_link: stdLink || undefined,
  };

  const submitUrl = stdLink ? '/v1/jobs' : '/v1/jobs?wait_ms=900&wait_compile=1';
  const submitResp = await fetch(submitUrl, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
  const submitData = await submitResp.json().catch(() => null);
  if (!submitData || submitResp.status >= 500) {
    setPipeline('submit', 'error');
    throw new Error('编译服务暂时不可用（HTTP ' + submitResp.status + '），请稍后重试。');
  }
  const submitMs = performance.now() - t0;
  if (!submitResp.ok) {
    setPipeline('submit', 'error');
    throw new Error(submitData.error || `提交失败 HTTP ${submitResp.status}`);
  }

  if (target.archPool === 'stm32' && (submitData.base_fqbn !== BLUE_PILL || submitData.full_fqbn !== bluePillTarget(target.boardOptions) ||
      submitData.arch_pool !== 'stm32' || submitData.core_version !== coreVer)) {
    setPipeline('submit', 'error');
    throw new Error('编译任务与所选 STM32 蓝板不匹配。');
  }
  if (target.baseFqbn === 'arduino:avr:mega' || isAVR32U4(target.baseFqbn) || isBoardModel(target.baseFqbn) || isExtended(target.baseFqbn)) {
    const cpu = target.boardOptions.cpu;
    const full = target.baseFqbn + (cpu ? ':cpu=' + cpu : '');
    if (submitData.base_fqbn !== target.baseFqbn || submitData.arch_pool !== target.archPool || submitData.full_fqbn !== full ||
        (target.archPool !== 'avr' && submitData.core_version !== coreVer)) {
      setPipeline('submit', 'error');
      throw new Error('编译任务与所选板型或内核不匹配。');
    }
  }
  const jobId = submitData.job_id;
  stopActiveJobTimer();
  const streamedLogLines = new Set();
  let via = '提交直返';
  const trace = {};
  let job = null;

  if (['succeeded', 'failed', 'cancelled'].includes(submitData.status)) {
    appendBuildLog('[提交] 任务 ' + jobId + ' 已直接返回结果', 'log-line-info');
    job = submitData;
  } else {
    const initPos = Math.max(1, submitData.queue_position || 1);
    const tracker = {
      jobId,
      phase: submitData.queue_position > 1 ? 'queued' : 'gate',
      initialPos: initPos,
      currentPos: initPos,
      submitAt: t0,
      compileStartAt: null,
      lastSnap: null,
      timer: null,
    };
    activeJobTracker = tracker;

  const renderLivePhase = () => {
    const now = performance.now();
    const totalS = ((now - tracker.submitAt) / 1000).toFixed(1);
    if (tracker.phase === 'queued') {
      const pos = tracker.currentPos;
      const ahead = Math.max(0, pos - 1);
      const passed = Math.max(0, tracker.initialPos - pos);
      const ratio = tracker.initialPos > 1 ? passed / tracker.initialPos : 0.15;
      const cardPct = Math.max(8, Math.min(92, Math.round(ratio * 100)));
      const stripPct = Math.max(8, Math.min(58, Math.round(8 + ratio * 50)));
      const s = tracker.lastSnap;
      const etaTxt = s?.eta_sec ? formatEtaText(s.eta_sec) : '估算中...';
      const metaTxt = s
        ? `进度：已前进 ${passed}/${tracker.initialPos} 位  ·  全站排队 ${s.total_queued}（AVR ${s.avr_queued} / RISC-V ${s.riscv_queued} / Xtensa ${s.xtensa_queued}${s.stm32_queued ? ' / STM32 ' + s.stm32_queued : ''}） ·  编译中 ${s.total_running}`
        : `当前池：${board.arch_pool}  ·  正在同步实时排队进度...`;
      setProgress(stripPct, false);
      setStage(`排队第 ${pos} 位`, 'pill-amber');
      updateQueueCard({
        mode: 'queue',
        title: ahead > 0 ? `排队第 ${pos} 位（前方还有 ${ahead} 人）` : '排队第 1 位（下一位轮到你）',
        sub: board.display_name,
        eta: etaTxt,
        pct: cardPct,
        meta: metaTxt,
        showCancel: true,
        elapsedText: `已等 ${totalS}s`,
      });
    } else if (tracker.phase === 'gate') {
      setProgress(62, true);
      updateQueueCard({
        mode: 'queue',
        title: '即将开始 · 等待空闲编译核',
        sub: board.display_name,
        eta: '马上轮到',
        pct: 94,
        meta: '已出队完成缓存校验，正在按优先级申请 CPU 编译槽位（等待超 15 秒自动防饥饿提权）',
        showCancel: true,
        elapsedText: `已等 ${totalS}s`,
      });
    } else if (tracker.phase === 'compiling') {
      const compS = tracker.compileStartAt ? ((now - tracker.compileStartAt) / 1000).toFixed(1) : '0.0';
      const fakePct = Math.min(92, Math.round(22 + 70 * (1 - Math.exp(-parseFloat(compS) / 6))));
      setProgress(Math.min(82, Math.round(64 + (fakePct - 22) * 0.25)), false);
      updateQueueCard({
        mode: 'compile',
        title: '隔离沙箱编译中...',
        sub: board.display_name,
        eta: `编译 ${compS}s`,
        pct: fakePct,
        meta: `任务 ${jobId} 正在编译链接固件（总耗时 ${totalS}s）`,
        showCancel: true,
        elapsedText: `总 ${totalS}s`,
      });
    }
  };

  if (submitData.queue_position > 1) {
    setPipeline('queue', 'active');
    appendBuildLog(`[排队] 任务 ${jobId} 已入队（当前第 ${submitData.queue_position} 位，前方 ${submitData.queue_position - 1} 人）`, 'log-line-warn');
  } else {
    setPipeline('queue', 'active');
    setStage('准备编译...', 'pill-blue');
    appendBuildLog(`[提交] 任务 ${jobId} 已入队，正在分配隔离编译槽位...`, 'log-line-info');
  }
  renderLivePhase();
  tracker.timer = setInterval(renderLivePhase, 250);

  const enterCompiling = () => {
    if (tracker.phase === 'compiling') return;
    tracker.phase = 'compiling';
    tracker.compileStartAt = performance.now();
    setPipeline('compile', 'active');
    setStage('云端编译中...', 'pill-blue');
    renderLivePhase();
  };

  const enterGateWait = () => {
    if (tracker.phase === 'compiling') return;
    tracker.phase = 'gate';
    setPipeline('queue', 'active');
    setStage('等待空闲核...', 'pill-amber');
    renderLivePhase();
  };

  try {
    ({ job, via } = await waitForJob(jobId, {
      queue: (e) => {
        try {
          const snap = JSON.parse(e.data);
          if (tracker.phase === 'compiling') return;
          tracker.phase = 'queued';
          tracker.lastSnap = snap;
          if (snap.position > tracker.initialPos) tracker.initialPos = snap.position;
          tracker.currentPos = Math.max(1, snap.position || 1);
          setPipeline('queue', 'active');
          renderLivePhase();
        } catch (_) {}
      },

      log: (e) => {
        try {
          enterCompiling();
          const obj = JSON.parse(e.data);
          if (obj.line) {
            streamedLogLines.add(obj.line.trim());
            const diag = parseGccDiagnostic(obj.line);
            const isErr = diag?.severity === 'error' || /error:|fatal error:/i.test(obj.line);
            const isWarn = diag?.severity === 'warning' || /warning:/i.test(obj.line);
            appendBuildLog(obj.line, isErr ? 'log-line-err' : isWarn ? 'log-line-warn' : '', diag);
          }
        } catch (_) {}
      },

      // Backend ClaimJob emits 'started' (keep 'running' as defensive alias).
      started: enterGateWait,
      running: enterGateWait,

      // Worker crash recovery or retryable failure emits 'requeued' -> return cleanly to queue progress.
      requeued: (e) => {
        let reason = '节点重排';
        try {
          const obj = JSON.parse(e.data);
          if (obj.reason) reason = obj.reason;
          else if (obj.error_message) reason = obj.error_message;
        } catch (_) {}
        tracker.phase = 'queued';
        tracker.compileStartAt = null;
        tracker.lastSnap = null;
        setPipeline('queue', 'active');
        setStage('重新排队中...', 'pill-amber');
        appendBuildLog(`[重排] 编译节点异常或触发重试（${reason}），已自动重新进入排队...`, 'log-line-warn');
        renderLivePhase();
      },

      compiling: enterCompiling,
    }, { trace }));
  } finally {
    stopActiveJobTimer();
  }
  }
  if (!sameBuild(inputs, currentInputs())) {
    invalidateFirmware();
    throw new Error('编译期间源码或板卡配置已变化，请重新编译。');
  }
  if (job.status !== 'succeeded') {
    const endS = ((performance.now() - t0) / 1000).toFixed(1);
    setPipeline(job.status === 'cancelled' ? 'queue' : 'compile', 'error');
    updateQueueCard({
      mode: 'err',
      title: job.status === 'cancelled' ? '已取消排队' : '编译失败',
      sub: board.display_name,
      eta: job.status === 'cancelled' ? '已中止' : '请查看报错',
      pct: 100,
      meta: job.error_message || `任务状态：${job.status}`,
      showCancel: false,
      elapsedText: `${endS}s`,
    });
    if (job.log_tail) {
      const tailLines = job.log_tail.split('\n').filter((l) => l.trim());
      if (streamedLogLines.size === 0) {
        for (const line of tailLines) {
          const diag = parseGccDiagnostic(line);
          appendBuildLog(line, 'log-line-err', diag);
        }
      } else {
        // Avoid duplicating lines already streamed via SSE (even when backend LogLineLimit capped live events).
        let unseenStart = tailLines.length;
        for (let i = tailLines.length - 1; i >= 0; i--) {
          if (streamedLogLines.has(tailLines[i].trim())) break;
          unseenStart = i;
        }
        for (let i = unseenStart; i < tailLines.length; i++) {
          const line = tailLines[i];
          const diag = parseGccDiagnostic(line);
          appendBuildLog(line, 'log-line-err', diag);
        }
      }
    }
    const header = missingHeader(job.log_tail || '') || missingHeader(job.error_message || '') ||
      missingHeader([...streamedLogLines].join('\n'));
    if (header && job.status === 'failed') showHeaderRecovery(header);
    if (!header && /redefinition of .*\b(setup|loop)\b/i.test(job.log_tail || '')) {
      const entry = Object.keys(state.files).find(name => name !== 'sketch.ino' && sketchEntry({ [name]: state.files[name] }));
      if (entry) showResultActions('程序入口重复：' + entry + ' 和 sketch.ino', sourceAction('另开 ' + entry, () => {
        const files = Object.fromEntries(Object.entries(state.files).filter(([name]) => !/\.ino$/i.test(name) || name === entry));
        projects.openSources(entry.slice(0, -4), asSketch(files, entry));
      }));
    }
    const message = header ? '找不到 ' + header : job.error_message;
    throw new Error(job.status === 'cancelled' ? '编译已取消' :
      (!message || /^exit status/.test(message) ? '编译失败，请检查标红的代码行。' : message));
  }

  const totalMs = performance.now() - t0;
  const timing = deliveryTiming(job, totalMs, submitMs, via, submitResp.headers.get('Server-Timing'));
  const totalSec = (totalMs / 1000).toFixed(2);
  if (job.log_tail) {
    for (const line of job.log_tail.split('\n')) {
      if (!line.trim() || streamedLogLines.has(line.trim())) continue;
      const diag = parseGccDiagnostic(line);
      appendBuildLog(line, diag?.severity === 'warning' ? 'log-line-warn' : '', diag);
    }
  }
  appendBuildLog(timing.log, 'log-line-info');
  const network = transportDetail(submitUrl, t0, trace);
  if (network) appendBuildLog('[提交链路] ' + network, 'log-line-info');
  const compileMs = job.cache_hit ? 0 : job.compile_ms;
  const compileSec = compileMs != null ? (compileMs / 1000).toFixed(2) : totalSec;
  if ((isAVR32U4(target.baseFqbn) || isBoardModel(target.baseFqbn) || isExtended(target.baseFqbn)) &&
      ((job.job_id ?? (via === 'SSE' ? jobId : '')) !== jobId || job.firmware_name !== 'firmware' + target.ext ||
       (job.arch_pool && job.arch_pool !== target.archPool) || (job.core_version && job.core_version !== coreVer) ||
       (job.base_fqbn && job.base_fqbn !== target.baseFqbn) || (job.full_fqbn && job.full_fqbn !== submitData.full_fqbn))) {
    throw new Error('返回固件与编译任务或目标板型不匹配。');
  }
  const builtCore = isEspBoard(board) ? firmwareCoreVersion(coreVer, submitData.core_version, job.core_version) : coreVer;
  const fwRecord = {
    ...target, jobId, inputs, coreVersion: builtCore,
    fullFqbn: submitData.full_fqbn,
    size: job.firmware_size,
    name: job.firmware_name || `firmware${target.ext}`,
    sha256: job.firmware_sha256,
    partitionSHA256: job.partition_sha256,
  };
  fwRecord.name = firmwareFilename($('projectName').textContent, fwRecord);
  state.lastFirmware = fwRecord;
  $('downloadBtn').disabled = withFlash;
  if ($('mobDownloadBtn')) $('mobDownloadBtn').disabled = withFlash;

  const timePill = $('timePill');
  timePill.textContent = job.cache_hit ? `缓存命中 · 总计 ${totalSec}s` : `编译 ${compileSec}s · 总计 ${totalSec}s`;
  timePill.className = 'pill pill-green';
  timePill.classList.remove('hidden');

  const sizePill = $('sizePill');
  sizePill.textContent = `${fwRecord.name} (${formatBytes(fwRecord.size)})`;
  sizePill.title = sizePill.textContent;
  sizePill.className = 'pill pill-blue';
  sizePill.classList.remove('hidden');

  if (job.flash_bytes > 0) {
    const pct = job.flash_max_bytes > 0 ? Math.min(100, Math.round((job.flash_bytes / job.flash_max_bytes) * 100)) : 0;
    $('flashGaugeText').textContent = `Flash ${formatBytes(job.flash_bytes)}${pct ? ` (${pct}%)` : ''}`;
    $('flashGaugeFill').style.width = `${pct || 20}%`;
    $('flashGauge').classList.remove('hidden');
  }
  if (job.ram_bytes > 0) {
    const pct = job.ram_max_bytes > 0 ? Math.min(100, Math.round((job.ram_bytes / job.ram_max_bytes) * 100)) : 0;
    $('ramGaugeText').textContent = `RAM ${formatBytes(job.ram_bytes)}${pct ? ` (${pct}%)` : ''}`;
    $('ramGaugeFill').style.width = `${pct || 15}%`;
    $('ramGauge').classList.remove('hidden');
  }


  if (job.cache_hit) {
    const cp = $('cachePill');
    cp.textContent = '命中缓存';
    cp.className = 'pill pill-green';
    cp.classList.remove('hidden');
  }

  const linkTag = job.link_mode === 'split-link' ? ' · 分体链接' : (job.link_mode === 'standard' ? ' · 标准链接' : '');
  appendBuildLog(
    `[编译完成] ${fwRecord.name} (${fwRecord.size} B) 编译 ${compileSec}s / 总计 ${totalSec}s${linkTag}`,
    'log-line-ok',
  );
  fwRecord.summary = {
    sub: `${fwRecord.name} (${formatBytes(fwRecord.size)})`,
    eta: job.cache_hit ? '命中缓存' : `纯编译 ${compileSec}s`,
    meta: timing.meta,
    elapsedText: `${totalSec}s`,
  };
  activeJobTracker = null;
  refreshBoards(false);
  const verification = verifyDownload(fwRecord);
  if (withFlash) {
    try {
      await verification;
    } finally {
      const dis = state.lastFirmware !== fwRecord;
      $('downloadBtn').disabled = dis;
      if ($('mobDownloadBtn')) $('mobDownloadBtn').disabled = dis;
    }
  } else {
    verification.catch(err => {
      if (state.lastFirmware === fwRecord) {
        appendBuildLog(`[提示] ${err.message}，点击下载可重试`, 'log-line-warn');
      }
    });
  }
  return fwRecord;
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

const USB_PORT_LABELS = {
  '303a:1001': 'ESP32 USB',
  '303a:0002': 'ESP32-S2',
  '303a:0009': 'ESP32-S3',
  '1a86:7523': 'CH340',
  '1a86:55d4': 'CH9102',
  '1a86:55d3': 'CH343',
  '1a86:7522': 'CH340',
  '10c4:ea60': 'CP2102',
  '10c4:ea70': 'CP2105',
  '0403:6001': 'FT232',
  '0403:6015': 'FT231X',
  '067b:2303': 'PL2303',
};

const USB_VENDOR_LABELS = {
  '303a': 'Espressif',
  '1a86': 'CH34x',
  '10c4': 'CP210x',
  '0403': 'FTDI',
  '2341': 'Arduino',
  '2a03': 'Arduino',
  '2e8a': 'RP2040',
  '067b': 'PL2303',
};

function describeSerialPort(port) {
  const caps = getSerialTransportCapabilities();
  if (!port) {
    const label = caps.defaultMode === 'webusb' ? '选串口 (OTG)' : '选串口';
    return { short: label, detail: '未选择串口', viaWebUSB: caps.defaultMode === 'webusb' };
  }
  let info = {};
  try { info = port.getInfo ? (port.getInfo() || {}) : {}; } catch (_) {}
  const vid = info.usbVendorId ? info.usbVendorId.toString(16).padStart(4, '0') : '';
  const pid = info.usbProductId ? info.usbProductId.toString(16).padStart(4, '0') : '';
  const key = vid && pid ? `${vid}:${pid}` : '';
  const base = (key && USB_PORT_LABELS[key]) || (vid && USB_VENDOR_LABELS[vid]) || 'USB 串口';
  const viaWebUSB = Boolean(port.isWebUSB);
  const short = viaWebUSB ? `${base}·OTG` : base;
  const driverHint = viaWebUSB ? ` [WebUSB OTG${port.driverName ? ' · ' + port.driverName : ''}]` : '';
  const detail = (key ? `${base} (${vid.toUpperCase()}:${pid.toUpperCase()})` : base) + driverHint;
  return { short, detail, viaWebUSB };
}

function updatePortUI() {
  const btn = $('selectPortBtn');
  const txt = $('portBtnText');
  const switchBtn = $('serialSwitchPortBtn');
  const port = state.serial.port;
  const conn = state.serial.connected;
  const caps = getSerialTransportCapabilities();
  if (btn && txt) {
    btn.classList.toggle('has-port', Boolean(port));
    btn.classList.toggle('is-open', Boolean(port && conn));
    if (!port) {
      txt.textContent = state.editorMode === 'blocks' ? '连接设备' : caps.defaultMode === 'webusb' ? '选串口 (OTG)' : '选串口';
      if (caps.ios && !caps.supported) {
        btn.title = 'iOS / iPadOS 浏览器暂未开放 USB / 串口权限；手机 OTG 烧录请使用安卓 Chrome / Edge';
      } else if (caps.defaultMode === 'webusb') {
        btn.title = '点击通过安卓 OTG (WebUSB) 选择开发板（支持 CH340 / CP2102 / CH343 / FT232 / ESP32 / Uno）';
      } else {
        btn.title = '点击选择开发板串口（WebSerial / WebUSB OTG）';
      }
    } else {
      const { short, detail } = describeSerialPort(port);
      txt.textContent = short;
      btn.title = conn
        ? `串口已连接：${detail} (${state.serial.baud} baud) · 点击切换串口`
        : `已选串口：${detail} · 点击切换其他串口`;
    }
  }
  if (switchBtn) {
    const label = describeSerialPort(port);
    $('serialPortName').textContent = label.short;
    switchBtn.title = port ? label.detail + ' · 切换设备' : '选择串口设备';
  }
  const summary = $('portCurSummary');
  if (summary) {
    summary.textContent = port ? describeSerialPort(port).short : '未选择';
  }
  const webUsbBtn = $('pickWebUSBBt');
  const webSerBtn = $('pickWebSerialBt');
  if (webUsbBtn) {
    webUsbBtn.disabled = !caps.hasWebUSB;
    webUsbBtn.classList.toggle('is-recommended', caps.hasWebUSB && caps.defaultMode === 'webusb');
  }
  if (webSerBtn) {
    webSerBtn.disabled = !caps.hasWebSerial;
    webSerBtn.classList.toggle('is-recommended', caps.hasWebSerial && caps.defaultMode === 'webserial');
  }
}

async function selectSerialPort(reconnectIfConnected = true, preferredMode = null, forUpload = false) {
  if (serialInUse()) return null;
  if (state.busy && !forUpload) {
    showToast('当前正在编译或烧录，请完成后再切换串口');
    return null;
  }
  const caps = getSerialTransportCapabilities();
  if (!caps.supported) {
    const msg = caps.ios
      ? 'iPhone / iPad 浏览器暂未开放 USB / 串口权限；你仍可在线写代码、编译并下载固件。手机 OTG 直刷请使用安卓/鸿蒙 + Chrome / Edge。'
      : '当前浏览器不支持 WebSerial 或 WebUSB，请使用 Chrome / Edge 浏览器（HTTPS）';
    showToast(msg);
    appendBuildLog(`[提示] ${msg}`, 'log-line-err');
    return null;
  }
  setSerialOperation('选择中');
  try {
    const newPort = await requestCompatSerialPort(preferredMode);
    if (isSameCompatPort(newPort, state.serial.port)) {
      updateSerialUI();
      showToast(`当前串口：${describeSerialPort(newPort).detail}`);
      return state.serial.port;
    }
    const wasConnected = state.serial.connected;
    if (wasConnected && !await disconnectSerial(false)) {
      showToast('原串口释放失败，未切换设备');
      return null;
    }
    chooseDevice(newPort);
    updateSerialUI();
    const { detail } = describeSerialPort(newPort);
    trackEvent('device_connect', {
      boardFqbn: state.fqbn,
      coreVersion: state.coreVersion,
      meta: { transport: newPort.isWebUSB ? 'webusb' : 'webserial' },
    });
    if ($('serialPane').classList.contains('hidden')) showToast(`已选择串口：${detail}`);
    appendBuildLog(`[串口] 已选择设备：${detail}`, 'log-line-info');
    if (wasConnected && reconnectIfConnected) {
      await openMonitorPort(newPort);
    }
    return newPort;
  } catch (err) {
    if (err?.name === 'NotFoundError') {
      const note = forUpload ? '已取消选择串口，未开始烧录' : '已取消选择串口';
      showToast(note);
      appendBuildLog('[串口] ' + note, 'log-line-info');
      return null;
    }
    const msg = err?.message || String(err);
    trackEvent('device_connect_fail', {
      boardFqbn: state.fqbn,
      coreVersion: state.coreVersion,
      meta: { transport: preferredMode || 'auto', error_code: normalizeClientErrorCode(err) },
    });
    showToast(`选择串口失败：${msg}`);
    appendBuildLog(`[串口错误] ${msg}`, 'log-line-err');
    return null;
  } finally {
    setSerialOperation('');
  }
}

function appendUsbDiagLog(line) {
  const el = $('usbDiagLog');
  if (!el) return;
  const ts = new Date().toTimeString().slice(0, 8);
  el.textContent += `[${ts}] ${line}\n`;
  el.scrollTop = el.scrollHeight;
}

async function renderUsbDiagCapabilities() {
  const caps = getSerialTransportCapabilities();
  const uaEl = $('usbDiagUaLine');
  if (uaEl) {
    uaEl.textContent = `${caps.android ? '移动/鸿蒙触控环境' : (caps.ios ? 'iOS/iPadOS' : '桌面环境')} · ${caps.isSecure ? 'HTTPS 安全上下文' : '非 HTTPS'} · 触控点=${navigator.maxTouchPoints || 0}`;
  }
  const box = $('usbDiagCaps');
  if (box) {
    box.innerHTML = `
      <div class="diag-cap-card">
        <span class="diag-cap-lbl">WebUSB（OTG 推荐）</span>
        <span class="diag-cap-val ${caps.hasWebUSB ? 'is-ok' : 'is-bad'}">${caps.hasWebUSB ? '✓ 可用 (navigator.usb)' : '✕ 浏览器未提供'}</span>
      </div>
      <div class="diag-cap-card">
        <span class="diag-cap-lbl">WebSerial（系统串口）</span>
        <span class="diag-cap-val ${caps.hasWebSerial ? (caps.android ? 'is-warn' : 'is-ok') : 'is-bad'}">${caps.hasWebSerial ? (caps.android ? '⚠ 可用（多仅蓝牙）' : '✓ 可用 (navigator.serial)') : '✕ 浏览器未提供'}</span>
      </div>
      <div class="diag-cap-card">
        <span class="diag-cap-lbl">默认优先通道</span>
        <span class="diag-cap-val">${caps.defaultMode === 'webusb' ? 'WebUSB OTG' : (caps.defaultMode === 'webserial' ? 'WebSerial' : '不可用')}</span>
      </div>
      <div class="diag-cap-card">
        <span class="diag-cap-lbl">当前已选设备</span>
        <span class="diag-cap-val ${state.serial.port ? 'is-ok' : ''}">${state.serial.port ? describeSerialPort(state.serial.port).short : '未选择'}</span>
      </div>
    `;
  }
  if ($('diagScanWebUsbBtn')) $('diagScanWebUsbBtn').disabled = !caps.hasWebUSB;
  if ($('diagScanAllUsbBtn')) $('diagScanAllUsbBtn').disabled = !caps.hasWebUSB;
  if ($('diagScanSerialBtn')) $('diagScanSerialBtn').disabled = !caps.hasWebSerial;
  if ($('diagProbePortBtn')) $('diagProbePortBtn').disabled = !state.serial.port;
}

async function openUsbDiagModal() {
  const modal = $('usbDiagModal');
  if (!modal) return;
  closeAllDropdowns();
  closeTopPopovers();
  await renderUsbDiagCapabilities();
  const logEl = $('usbDiagLog');
  if (logEl) {
    const caps = getSerialTransportCapabilities();
    logEl.textContent = '';
    appendUsbDiagLog(`UA: ${navigator.userAgent}`);
    appendUsbDiagLog(`Platform: ${navigator.platform || '-'} | maxTouchPoints=${navigator.maxTouchPoints || 0} | HTTPS=${caps.isSecure}`);
    appendUsbDiagLog(`API: WebUSB=${caps.hasWebUSB} | WebSerial=${caps.hasWebSerial} | defaultMode=${caps.defaultMode}`);
    if (caps.hasWebUSB) {
      try {
        const devs = await navigator.usb.getDevices();
        appendUsbDiagLog(`已授权 WebUSB 设备数: ${devs.length}`);
        for (const d of devs) {
          const info = inspectUSBDevice(d);
          appendUsbDiagLog(`  - ${info.vidHex}:${info.pidHex} ${info.manufacturerName} ${info.productName} | driver=${info.matchedDriver || '不支持'} | ifaces=${info.interfaces.join('; ')}`);
        }
      } catch (e) {
        appendUsbDiagLog(`读取已授权 WebUSB 设备失败: ${e?.message || e}`);
      }
    }
    if (caps.hasWebSerial) {
      try {
        const ports = await navigator.serial.getPorts();
        appendUsbDiagLog(`已授权 WebSerial 端口数: ${ports.length}`);
      } catch (e) {
        appendUsbDiagLog(`读取已授权 WebSerial 失败: ${e?.message || e}`);
      }
    }
    appendUsbDiagLog('提示：鸿蒙/安卓接 OTG 请先点「扫描 OTG 串口 (WebUSB)」；若仍空白，再点「无过滤扫全部 USB」排查线材或冷门芯片。');
  }
  modal.classList.remove('hidden');
}

function closeUsbDiagModal() {
  $('usbDiagModal')?.classList.add('hidden');
}

async function runUsbDiagScan(mode) {
  if (state.busy || serialInUse() || state.serial.connected) {
    return appendUsbDiagLog('串口正在使用中，请先断开监视器或等待操作结束。');
  }
  setSerialOperation('扫描中');
  appendUsbDiagLog(`>>> 开始扫描 (${mode})...`);
  try {
    const port = await requestCompatSerialPort(mode);
    if (port.isWebUSB) {
      const info = inspectUSBDevice(port.usbDevice);
      appendUsbDiagLog(`发现 USB 设备: VID=${info.vidHex} PID=${info.pidHex} 厂商="${info.manufacturerName}" 产品="${info.productName}"`);
      appendUsbDiagLog(`接口描述符: ${info.interfaces.join(' | ') || '无'}`);
      if (info.canUse) {
        appendUsbDiagLog(`✓ 匹配驱动: ${info.matchedDriver}（已自动设为当前烧录/串口设备）`);
        chooseDevice(port);
        updateSerialUI();
      } else {
        appendUsbDiagLog(`✕ 未匹配串口驱动: ${info.driverError}`);
      }
    } else {
      const { detail } = describeSerialPort(port);
      appendUsbDiagLog(`✓ WebSerial 选中设备: ${detail}（已自动设为当前串口）`);
      chooseDevice(port);
      updateSerialUI();
    }
    await renderUsbDiagCapabilities();
  } catch (err) {
    if (err?.name === 'NotFoundError') {
      appendUsbDiagLog('未选择设备（弹窗为空或已取消）。若电源灯亮但无过滤也看不到任何 USB 设备：请检查①数据线是否仅充电线、②OTG 转接头、③手机设置里是否开启 OTG。');
    } else {
      appendUsbDiagLog(`扫描报错: ${err?.name || 'Error'}: ${err?.message || err}`);
    }
  } finally {
    setSerialOperation('');
  }
}

async function runUsbDiagProbe() {
  if (state.busy || serialInUse()) return appendUsbDiagLog('串口正在使用中，请稍候。');
  const port = state.serial.port;
  if (!port) {
    appendUsbDiagLog('请先扫描并选中一个设备。');
    return;
  }
  if (state.serial.connected) {
    appendUsbDiagLog('串口监视器正在占用该端口，请先断开串口监视器再测。');
    return;
  }
  appendUsbDiagLog(`>>> 尝试打开设备 (${describeSerialPort(port).detail}) @ 115200 baud...`);
  setSerialOperation('检测中');
  try {
    await port.open({ baudRate: 115200 });
    appendUsbDiagLog(`✓ open(115200) 成功！${port.isWebUSB ? `实际启用驱动=${port.driverName}` : ''}`);
    await port.setSignals({ dataTerminalReady: false, requestToSend: false });
    appendUsbDiagLog('✓ setSignals(DTR=0, RTS=0) 成功！');
    if (port.setBaudRate) {
      await port.setBaudRate(460800);
      appendUsbDiagLog('✓ setBaudRate(460800) 原位切波特率成功！');
      await port.setBaudRate(115200);
    }
    await port.close();
    appendUsbDiagLog('✓ close() 正常释放。该设备可以直接点击「烧录」或「连接串口」使用！');
    showToast('USB 通信握手测试通过！');
  } catch (err) {
    appendUsbDiagLog(`✕ 试连失败: ${err?.name || 'Error'}: ${err?.message || err}`);
    try { await port.close(); } catch (_) {}
  } finally {
    setSerialOperation('');
  }
}

// Direct hardware reset on raw WebSerial port (bypasses esptool-js HardReset bugs where
// RTS was never pulled high before releasing and stale _DTR_state could pull IO0 low).
async function hardResetPort(port, archPool = 'esp32') {
  if (archPool === 'avr') {
    // Arduino Uno/Nano auto-reset capacitor is triggered by a DTR low->high pulse.
    await port.setSignals({ dataTerminalReady: false, requestToSend: false });
    await sleep(60);
    await port.setSignals({ dataTerminalReady: true, requestToSend: true });
    await sleep(120);
    return;
  }
  // ESP32 / S2 / S3 / C3 / C5 / C6 (CH340, CP2102, CH9102, FT232, and Espressif USB-Serial/JTAG):
  // Keep DTR=false (IO0=HIGH -> normal boot mode), pulse RTS=true (EN=LOW) -> RTS=false (EN=HIGH).
  await port.setSignals({ dataTerminalReady: false, requestToSend: false });
  await sleep(30);
  await port.setSignals({ dataTerminalReady: false, requestToSend: true });
  await sleep(120);
  await port.setSignals({ dataTerminalReady: false, requestToSend: false });
  await sleep(80);
}

async function resetBoardHardware(fromSerialTab = false) {
  if (serialInUse()) return showToast('串口正在使用中，请稍候');
  if (state.fqbn === BLUE_PILL) return showToast('请按蓝板上的 RESET 键复位');
  if (state.busy) {
    showToast('当前正在编译或烧录，请稍候');
    return;
  }
  const caps = getSerialTransportCapabilities();
  if (!caps.supported) {
    const msg = caps.ios
      ? 'iPhone / iPad 浏览器暂未开放 USB / 串口权限；请使用安卓 OTG 或电脑 Chrome / Edge'
      : '当前浏览器不支持 WebSerial 或 WebUSB，请使用 Chrome / Edge（HTTPS）';
    showToast(msg);
    appendBuildLog(`[错误] ${msg}`, 'log-line-err');
    return;
  }
  const board = currentBoard();
  const archPool = board?.arch_pool || 'esp32';
  setSerialOperation('复位中');
  try {
    let port = state.serial.port;
    if (!port) {
      port = await requestCompatSerialPort();
      chooseDevice(port);
      updateSerialUI();
    }
    if (state.serial.connected) {
      await hardResetPort(port, archPool);
      serialMonitor.note(`已硬件复位开发板 (${archPool === 'avr' ? 'DTR' : 'EN/RTS'})`);
      if (!fromSerialTab) appendBuildLog('[复位] 已通过当前串口硬件复位开发板。', 'log-line-ok');
    } else {
      let opened = false;
      try {
        await port.open({ baudRate: 115200 });
        opened = true;
        await hardResetPort(port, archPool);
      } finally {
        if (opened) {
          try { await port.close(); } catch (_) {}
        }
      }
      appendBuildLog(`[复位] 已发送复位信号 (${archPool === 'avr' ? 'DTR' : 'EN/RTS'})，可通过串口查看运行输出。`, 'log-line-ok');
    }
    showToast('已发送复位信号');
  } catch (err) {
    if (err?.name === 'NotFoundError') return; // user cancelled port picker
    const msg = err?.message || String(err);
    if (fromSerialTab) serialMonitor.note('复位失败：' + msg, true);
    else appendBuildLog(`[复位失败] ${msg}`, 'log-line-err');
    showToast('复位失败，请检查串口连接');
  } finally {
    setSerialOperation('');
  }
}

// Keep the Web Serial picker in a click handler, even after a long cloud build.
function caterinaPrompt(title, note, label, filters, selected) {
  const dialog = $('caterinaDialog');
  const proceed = $('caterinaContinue');
  $('caterinaTitle').textContent = title;
  $('caterinaNote').textContent = note;
  proceed.textContent = label;
  return new Promise((resolve, reject) => {
    const cancel = () => {
      dialog.close();
      reject(new Error('已取消，未写入。'));
    };
    $('caterinaCancel').onclick = dialog.oncancel = cancel;
    proceed.onclick = () => {
      dialog.close();
      resolve(selected || navigator.serial.requestPort({ filters }));
    };
    dialog.showModal();
  });
}

async function selectCaterinaTarget(fw, request) {
  const current = state.serial.port;
  const selected = caterinaMode(current, fw.baseFqbn) ? current : null;
  const description = selected ? describeSerialPort(selected).detail + '。' : '只连接目标板，选择它的 USB 串口。';
  const port = await caterinaPrompt(fw.displayName, description +
    '将覆盖原程序并读回校验。复位后如需再次授权，请选新出现的启动串口。列表为空时按 RESET。',
    selected ? '确认烧录' : '选择串口并烧录', caterinaFilters(fw.baseFqbn), selected);
  if (current !== state.serial.port || !caterinaMode(port, fw.baseFqbn) || port.connected === false) {
    throw new Error('设备已改变或板型不符，请重新选择。');
  }
  if (!sameBuild(request.intended, currentInputs()) || state.lastFirmware !== fw) throw new Error('工程已变化，请重新编译。');
  if (current !== port) {
    if (state.serial.connected) await releaseMonitorForUpload();
    chooseDevice(port);
    updateSerialUI();
  }
  request.port = port;
}

let caterinaResetPort = null;

function assertFlashTarget(fw, { port, eraseAll, intended }) {
  const conflict = blockPinConflict();
  if (conflict) throw new Error(conflict);
  if (!port || (![PICO, MINIMA].includes(fw.baseFqbn) && port !== state.serial.port)) throw new Error('设备已改变或断开，请重新选择。');
  if (!sameBuild(intended, fw.inputs) || fw.baseFqbn !== intended.fqbn) throw new Error('烧录目标已改变，请重试。');
  if (eraseAll && (!isEspBoard(fw) || isBoardModel(fw.baseFqbn))) throw new Error('该板型不支持整片擦除。');
  if (eraseAll && !$('eraseAllChk').checked) throw new Error('整片擦除确认已失效，请重新核对目标。');
  if (!fw.bytes || state.lastFirmware !== fw || !sameBuild(fw.inputs, currentInputs())) {
    throw new Error('工程或板型已变化，请重新编译。');
  }
  if (flashLimit()) throw new Error(flashLimit());
}

function setWriteLock(locked) {
  state.writing = locked;
  if (locked) dropdownRegistry.get('board')?.close();
  for (const el of document.querySelectorAll('.top-center, .studio-bar, .editor-area, #blocksArea, #toggleSidebarBtn, #coreStatusPill')) {
    el.inert = locked;
  }
  syncResourceNavigation();
}

async function flashFirmwareToHardware(fw, request) {
  const { port, eraseAll, baudrate } = request;
  const direct = [PICO, MINIMA].includes(fw.baseFqbn);
  const wasConnected = !direct && state.serial.connected;
  assertFlashTarget(fw, request);
  const id = fw.baseFqbn;
  const caterina = isAVR32U4(id);
  if (isBoardModel(id) || isExtended(id)) {
    const device = direct ? (port.productName || port.name || 'USB') : describeSerialPort(port).detail;
    const note = id === PRO ? proConfig(fw.boardOptions).label : id.startsWith('esp') ? '同一芯片可能用于多款板，请核对丝印和容量。' : '';
    if (!confirm('烧录测试中 · ' + fw.displayName + '\n' + device + '\n' + note + '\n将覆盖原程序。确认写入？')) {
      throw new Error('已取消，未写入。');
    }
  }
  const mega = isMega2560(fw.baseFqbn, fw.boardOptions);
  // Ask before resetting: the bootloader cannot wait for a confirmation dialog.
  if (mega && !confirm('Mega 2560 网页烧录测试中，请确认开发板为 ATmega2560。\n' + describeSerialPort(port).detail +
      '\n将覆盖原程序并读回校验。烧录期间请勿断开 USB。确认写入？')) {
    throw new Error('已取消，未写入。');
  }
  if (wasConnected) await releaseMonitorForUpload();
  assertFlashTarget(fw, request);
  // After the handshake, freeze edits for the physical write. Never abort a write midway on an edit.
  const beforeWrite = () => {
    assertFlashTarget(fw, request);
    if (caterina && request.port.connected === false) throw new Error('启动串口已断开，请按 RESET 重试。');
    closeAllDropdowns();
    closeTopPopovers();
    setWriteLock(true);
    setStage('正在写入', 'pill-amber');
  };
  setPipeline('flash', 'active');
  const flashTransport = id === PICO ? 'uf2' : id === MINIMA || port.isWebUSB ? 'webusb' : 'webserial';
  trackEvent('flash_start', {
    boardFqbn: fw.baseFqbn || state.fqbn,
    coreVersion: fw.coreVersion || state.coreVersion,
    jobId: fw.jobId || '',
    meta: { transport: flashTransport, erase_all: eraseAll },
  });
  if (port.isWebUSB) {
    appendBuildLog(`[OTG] 使用 WebUSB 驱动直连烧录：${describeSerialPort(port).detail}`, 'log-line-info');
  }

  setStage('正在核对芯片', 'pill-amber');
  setProgress(0, false);

  try {
    if (direct || id === R4_WIFI) {
      const flash = id === PICO ? flashPico : id === MINIMA ? flashMinima : flashR4WiFi;
      await flash({ port, fw, beforeWrite, onProgress: pct => {
        setProgress(pct, false);
        setStage('写入 ' + pct + '%', 'pill-amber');
      } });
    } else if (fw.archPool === 'stm32' || mega || caterina) {
      const flash = caterina ? flashCaterina : mega ? flashMega2560 : flashBluePill;
      if (caterina) {
        caterinaResetPort = port;
        setStage('等待启动串口', 'pill-amber');
        const boot = await caterinaBootPort({
          port, fqbn: id, serial: navigator.serial,
          checkTarget: () => assertFlashTarget(fw, request),
          authorize: filters => caterinaPrompt('授权启动串口', fw.displayName +
            ' 已请求复位。请选新出现的串口；若列表空白，在选择窗口打开时按一下板上的 RESET。', '选择启动串口', filters),
        });
        assertFlashTarget(fw, request);
        if (boot.connected === false) throw new Error('启动串口已断开，请按 RESET 重试。');
        request.port = boot;
        chooseDevice(boot);
        caterinaResetPort = boot;
        updateSerialUI();
        setStage('正在核对芯片', 'pill-amber');
      }
      await flash({
        port: request.port, fw,
        hexBytes: fw.bytes,
        beforeWrite: mega || caterina ? beforeWrite : pages => {
          assertFlashTarget(fw, request);
          if (!confirm('网页烧录测试中，请核对板上丝印为 STM32F103C8T6 Blue Pill。\n' + describeSerialPort(port).detail +
              '\n检测到 0x0410 / 64 KiB，不能仅凭此区分具体型号。\n将从 0x08000000 擦写前 ' + pages +
              ' 页，覆盖原程序和可能存在的自定义引导程序。确认写入？')) {
            throw new Error('已取消，未擦除或写入。');
          }
          beforeWrite();
        },
        onLog: line => appendBuildLog(line, 'log-line-info'),
        onProgress: (phase, n, total) => {
          const pct = Math.round(100 * n / total);
          setProgress((phase === '写入' ? 0 : 50) + pct / 2, false);
          setStage((caterina ? 'AVR ' : mega ? 'Mega ' : 'STM32 ') + phase + ' ' + pct + '%', 'pill-amber');
        },
      });
    } else if (fw.archPool === 'avr') {
      const cpu = fw.boardOptions.cpu || 'atmega328';
      let baudRate = 115200;
      if (cpu === 'atmega328old' || cpu === 'atmega1280') baudRate = 57600;
      else if (cpu === 'atmega168') baudRate = 19200;
      await flashAvrUno({
        port, cpu, beforeWrite,
        hexBytes: fw.bytes,
        baudRate,
        ...(id === PRO ? proConfig(fw.boardOptions) : {}),
        boardName: fw.displayName || 'Arduino AVR',
        onLog: (msg) => appendBuildLog(msg, 'log-line-info'),
        onProgress: (written, total) => {
          const pct = Math.round((written / total) * 100);
          setProgress(pct, false);
          setStage(`AVR 烧录 ${pct}%`, 'pill-amber');
        },
      });
    } else if (isEspBoard(fw) || id.startsWith('esp8266:')) {
      const transport = new Transport(port, false);
      const terminal = {
        clean() {},
        writeLine(data) { appendBuildLog(`[esptool] ${data}`); },
        write(data) {
          const clean = String(data).replace(/\r/g, '').trim();
          if (clean) appendBuildLog(`[esptool] ${clean}`);
        },
      };
      const loader = new ESPLoader({ transport, baudrate, romBaudrate: 115200, terminal });
      try {
        appendBuildLog(`[ESP] 正在握手并加载烧录 Stub（目标波特率 ${baudrate}）...`, 'log-line-info');
        const chipName = await loader.main('default_reset');
        appendBuildLog(`[ESP] 已识别芯片: ${chipName}`, 'log-line-ok');
        await writeEspFirmware(fw, loader, {
          eraseAll, beforeWrite, confirmChange: message => confirm(message),
          progress: (written, total) => {
            const pct = Math.round((written / total) * 100);
            setProgress(pct, false);
            setStage(`ESP 烧录 ${pct}% (${formatBytes(written)}/${formatBytes(total)})`, 'pill-amber');
          },
        });
        // Perform real hardware reset into normal application boot mode!
        // Note: esptool.bundle.js's built-in HardReset.reset() omits setRTS(true) and its
        // Transport.setSignals() leaves _DTR_state stuck true, so calling loader.after('hard_reset')
        // leaves the chip stuck in the flasher stub. Reset directly via WebSerial signals (or RTC WDT for USB-OTG).
        let usedWdt = false;
        const isUsbOtg = typeof loader.usesUsbOtg === 'function'
          ? await loader.usesUsbOtg().catch(() => false)
          : false;
        if (isUsbOtg && typeof loader.chip?.watchdogReset === 'function') {
          try {
            appendBuildLog('[ESP] 检测到原生 USB-OTG，正在通过硬件看门狗复位芯片...', 'log-line-info');
            await loader.chip.watchdogReset(loader);
            usedWdt = true;
          } catch (_) {}
        }
        if (!usedWdt) {
          appendBuildLog('[ESP] 正在拉低 EN/RTS 硬件复位芯片进入运行模式...', 'log-line-info');
          await hardResetPort(port, 'esp32');
        }
        appendBuildLog(`[ESP] 写入和${usedWdt ? '看门狗' : '硬件'}复位完成。`, 'log-line-ok');
      } finally {
        try { await transport.disconnect(); } catch (_) {}
      }
    } else throw new Error('该架构没有可用的烧录器。');
  } catch (err) {
    setPipeline('flash', 'error');
    trackEvent('flash_failed', {
      boardFqbn: fw.baseFqbn || state.fqbn,
      coreVersion: fw.coreVersion || state.coreVersion,
      jobId: fw.jobId || '',
      meta: { transport: flashTransport, error_code: normalizeClientErrorCode(err) },
    });
    throw err;
  } finally {
    if (caterina) {
      if (state.serial.port === caterinaResetPort) chooseDevice(null);
      caterinaResetPort = null;
      updateSerialUI();
    }
  }

  setPipeline('flash', 'done');
  setStage(id === PICO ? 'UF2 已写入' : '烧录完成', 'pill-green');
  setProgress(100, false);
  trackEvent('flash_succeeded', {
    boardFqbn: fw.baseFqbn || state.fqbn,
    coreVersion: fw.coreVersion || state.coreVersion,
    jobId: fw.jobId || '',
    meta: { transport: flashTransport },
  });
  if (caterina) {
    showResultActions(fw.displayName + ' 已写入并读回校验，重启后可重新连接串口。',
      sourceAction('连接运行串口', () => { switchConsoleTab('serial'); connectSerial(); }));
    return;
  }
  if (direct) {
    showResultActions(id === PICO ? 'UF2 已写入，请确认 Pico 自动重启。' : 'DFU 传输完成，请复位确认程序运行。');
    return;
  }
  const result = fw.archPool === 'stm32' ? '已读回校验，请将 BOOT0 拨回 0 并按 RESET 运行'
    : mega ? 'Mega 2560 已写入并读回校验，运行状态待确认' : '已写入 ' + fw.displayName + '，运行状态待确认';
  showResultActions(result, sourceAction('查看串口输出', () => {
    switchConsoleTab('serial');
    if (!state.serial.connected && state.serial.port === port) connectSerial(port);
  }));

  if (wasConnected) {
    const revision = state.serial.revision;
    setTimeout(() => {
      if (state.serial.port === port && state.serial.revision === revision) connectSerial(port);
    }, 500);
  }
}

function serialError(err) {
  if (err.name === 'NotFoundError') return '已取消选择串口';
  if (/device has been lost|port.*closed|disconnected/i.test(String(err))) return '设备连接已断开，请检查 USB 数据线。';
  if (/failed to open|access denied|busy|already open|networkerror/i.test(String(err))) {
    return '无法打开串口，请关闭占用串口的程序，检查 USB 数据线后重新选口。';
  }
  if (/timed? ?out|timeout|failed to connect/i.test(err.message)) return '设备响应超时，请核对板型、串口和启动模式。';
  return err.message || String(err);
}

function showResultActions(message, ...buttons) {
  const box = $('headerRecovery');
  delete box.dataset.header;
  box.replaceChildren(message, ...buttons);
  box.classList.remove('hidden');
}

async function handleAction(withFlash) {
  if (state.editorMode === 'blocks') {
    const { reason } = blocksSupport(currentBoard());
    if (reason) return showToast(reason);
    if (blocksFqbn !== state.fqbn || !blocksStudio) {
      return showToast('积木工作区尚未就绪，请检查板卡或切换至代码模式');
    }
    if (withFlash) {
      const conflict = blockPinConflict();
      if (conflict) return showToast(conflict);
    }
  }
  if (state.busy || !currentBoard()) {
    if (!state.busy) showToast('开发板列表尚未就绪，请检查网络并刷新。');
    return;
  }
  const downloadOnly = withFlash && !!flashLimit();
  const upload = withFlash && !downloadOnly;
  if (upload && serialInUse()) return showToast('串口正在使用中，请完成后再烧录。');
  const controls = ['compileBtn', 'flashBtn', 'resetBoardBtn', 'selectPortBtn', 'serialConnectBtn', 'serialSwitchPortBtn', 'eraseAllChk'];
  const intended = currentInputs();
  const direct = [PICO, MINIMA].includes(intended.fqbn);
  const caterina = isAVR32U4(intended.fqbn);
  const request = { intended, eraseAll: upload && isEspBoard(currentBoard()) && !isBoardModel(intended.fqbn) && $('eraseAllChk').checked,
    baudrate: isExtended(intended.fqbn) || isBoardModel(intended.fqbn) ? 115200 : Number($('flashBaudSelect').value) || 460800 };
  state.busy = true;
  for (const id of controls) $(id).disabled = true;
  updateSerialUI();
  let flashing = false;
  try {
    if (state.editorMode !== 'blocks') switchConsoleTab('build');
    if (upload && !caterina) {
      // Ask while the user gesture is still active. Never silently re-pick a detached device.
      if (direct) {
        try {
          request.port = intended.fqbn === PICO ? await window.showDirectoryPicker({mode:'readwrite'}) :
            await navigator.usb.requestDevice({filters:[{vendorId:0x2341, productId:0x0369}]});
        } catch (err) {
          if (['AbortError','NotFoundError'].includes(err.name)) return showToast('已取消选择，未写入。');
          return showToast('无法打开设备，请检查权限，或编译后下载固件。');
        }
      } else {
        const nativeOnly = intended.fqbn === BLUE_PILL || isMega2560(intended.fqbn, state.boardOptions) ||
          isBoardModel(intended.fqbn) || isExtended(intended.fqbn);
        const selected = nativeOnly && state.serial.port?.isWebUSB ? null : state.serial.port;
        request.port = selected || await selectSerialPort(false, nativeOnly ? 'webserial' : null, true);
      }
      if (!request.port) return;
      if (!sameBuild(intended, currentInputs())) throw new Error('项目已变化，请重新确认烧录目标。');
      if (request.eraseAll && !confirm('确认仅本次整片擦除？\n' + currentBoard().display_name + ' · ' +
        describeSerialPort(request.port).detail + '\n将永久清除全部分区、WiFi 配置、NVS 与文件系统数据，无法撤销。')) {
        showToast('已取消，未擦除或写入');
        return;
      }
      // Picking a new device clears the switch. Only the confirmation above can re-arm it.
      if (request.eraseAll) {
        $('eraseAllChk').checked = true;
        updateFqbnPreview();
      }
    }
    let fw = state.lastFirmware;
    if (withFlash && !$('noCacheChk').checked && fw && sameBuild(fw.inputs, currentInputs())) {
      await verifyDownload(fw);
    } else {
      fw = await runCompile(withFlash);
    }
    if (downloadOnly) await downloadLastFirmware();
    if (upload) {
      flashing = true;
      $('headerRecovery').classList.add('hidden');
      $('queueCard').classList.add('hidden');
      if (caterina) await selectCaterinaTarget(fw, request);
      await flashFirmwareToHardware(fw, request);
    }
    if (fw.bytes && state.lastFirmware === fw) document.dispatchEvent(new Event('studio:success'));
  } catch (err) {
    const network = !flashing && /Failed to fetch|NetworkError|Load failed|not valid JSON|网络|编译服务暂时/.test(err.message);
    const message = flashing && !direct ? serialError(err) : network ? '编译服务连接异常，请检查网络后重试。' : err.message;
    const title = flashing ? (state.writing ? '写入可能中断' : '未写入设备') :
      network ? '连接异常' : err.message === '编译已取消' ? '已取消' : '编译未完成';
    if (state.editorMode === 'blocks') switchConsoleTab('build');
    setStage(title, 'pill-red');
    setProgress(0, false);
    if (flashing || network || !$('cancelJobBtn').classList.contains('hidden')) $('queueCard').classList.add('hidden');
    if (flashing) {
      setPipeline('flash', 'error');
      if (direct) showResultActions(message, sourceAction('下载固件', downloadLastFirmware));
      else if (caterina) showResultActions(message, sourceAction('重试烧录', () => handleAction(true)), sourceAction('下载 HEX', downloadLastFirmware));
      else showResultActions(message, sourceAction('重新选口', () => selectSerialPort()), sourceAction('USB 诊断', openUsbDiagModal));
    } else if (network) {
      setPipeline('submit', 'error');
      showResultActions(message, sourceAction('重试编译', () => handleAction(false)));
    }
    appendBuildLog('[错误] ' + message, 'log-line-err');
  } finally {
    if (state.writing) setWriteLock(false);
    if (upload) clearErase();
    state.busy = false;
    for (const id of controls) $(id).disabled = false;
    refreshFlashAction();
    updateSerialUI();
  }
}

async function downloadLastFirmware() {
  const fw = state.lastFirmware;
  if (!fw) return;
  if (!sameBuild(fw.inputs, currentInputs())) return invalidateFirmware();
  try {
    await verifyDownload(fw);
  } catch (err) {
    if (state.lastFirmware === fw) {
      appendBuildLog(`[错误] ${err?.message || err}`, 'log-line-err');
      showToast('下载固件失败');
    }
    return;
  }
  if (state.lastFirmware !== fw || !fw.bytes) return;
  if (!sameBuild(fw.inputs, currentInputs())) return invalidateFirmware();
  const blob = new Blob([fw.bytes], { type: 'application/octet-stream' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = fw.name;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
  showToast(`已下载 ${fw.name}`);
}

// Serial Monitor
let serialMonitor;

function serialInUse() {
  const { operation, closing, sending } = state.serial;
  return Boolean(operation || closing || sending);
}

function setSerialOperation(operation) {
  state.serial.operation = operation;
  if (operation) state.serial.revision++;
  updateSerialUI();
}

function updateSerialUI() {
  const { connected, operation, closing } = state.serial;
  const busy = state.busy || serialInUse();
  $('serialPane').classList.toggle('connected', connected);
  $('serialConnectBtn').querySelector('span').textContent = connected ? '断开' : '连接';
  $('serialStatePill').title = $('serialStatePill').textContent =
    operation || (closing ? '断开中' : connected ? '已连接' : '未连接');
  $('serialEmpty').textContent = connected ? '等待接收数据' : '等待连接';
  for (const id of ['serialConnectBtn', 'serialSwitchPortBtn', 'serialBaudSelect', 'resetBoardBtn', 'selectPortBtn']) {
    $(id).disabled = busy;
  }
  $('serialBaudPicker').querySelector('.csel-trigger').disabled = busy;
  $('serialResetBtn').disabled = busy || !connected;
  $('serialSendBtn').disabled = busy || !connected;
  updatePortUI();
}

async function readSerial(reader) {
  try {
    while (state.serial.reader === reader) {
      const { done, value } = await reader.read();
      if (state.serial.reader !== reader) return;
      if (done) break;
      if (value?.length) serialMonitor.receive(value);
    }
  } catch (err) {
    if (state.serial.reader === reader) serialMonitor.note(serialError(err), true);
  }
  if (state.serial.reader === reader) await disconnectSerial(true, '串口断开，请检查设备并重新选口');
}

async function openMonitorPort(port) {
  const baud = Number($('serialBaudSelect').value);
  let opened = false, reader, writer;
  setSerialOperation('连接中');
  try {
    await port.open({ baudRate: baud });
    opened = true;
    if (isEspBoard(currentBoard())) {
      // Release EN and IO0 after opening an ESP serial port.
      try { await port.setSignals({ dataTerminalReady: false, requestToSend: false }); } catch (_) {}
    }
    if (state.serial.port !== port) throw new Error('设备已拔出，请重新选择串口');
    if (!port.readable || !port.writable) throw new Error('串口未提供可用的读写通道，请重新连接');
    reader = port.readable.getReader();
    writer = port.writable.getWriter();
  } catch (err) {
    reader?.releaseLock();
    if (opened) {
      try { await port.close(); } catch (_) {}
    }
    const message = '连接失败：' + serialError(err);
    serialMonitor.note(message, true);
    showToast(message);
    return;
  }
  Object.assign(state.serial, { reader, writer, baud, connected: true });
  serialMonitor.note('已连接 ' + describeSerialPort(port).detail + ' · ' + baud + ' baud');
  readSerial(reader);
}

async function connectSerial(existingPort = null) {
  if (state.busy || serialInUse() || state.serial.connected) return;
  const port = existingPort || await selectSerialPort(false);
  if (!port || port !== state.serial.port || state.busy || serialInUse()) return;
  try {
    await openMonitorPort(port);
  } finally {
    setSerialOperation('');
  }
}

// Only release a port owned by the monitor, never one held by a flasher.
// Detach the reader first so a late read/cancel cannot close a new session.
async function disconnectSerial(forgetPort = false, note = '') {
  const serial = state.serial;
  const { port, reader, writer, closing } = serial;
  serial.revision++;
  if (forgetPort) chooseDevice(null);
  if (note) serialMonitor.note(note, forgetPort);
  if (closing || !reader) {
    updateSerialUI();
    return closing || true;
  }
  serial.reader = serial.writer = null;
  serial.sending = null;
  serial.connected = false;
  serial.closing = (async () => {
    try { await reader.cancel(); } catch (_) {}
    reader.releaseLock();
    writer.releaseLock();
    await port.close();
    return true;
  })().catch(err => {
    if (serial.port === port) {
      chooseDevice(null);
      serialMonitor.note('释放串口失败：' + serialError(err), true);
    }
    return false;
  }).finally(() => {
    serial.closing = null;
    updateSerialUI();
  });
  updateSerialUI();
  return serial.closing;
}

async function releaseMonitorForUpload() {
  const port = state.serial.port;
  if (!await disconnectSerial() || port !== state.serial.port) {
    throw new Error('串口已断开或释放失败，未开始写入。请重新选口。');
  }
  serialMonitor.note('已为烧录释放串口');
}

async function changeMonitorBaud() {
  const { connected, port, baud } = state.serial;
  if (!connected || Number($('serialBaudSelect').value) === baud) return;
  if (state.busy || serialInUse()) {
    dropdownRegistry.get('serialBaud').setValue(String(baud));
    return;
  }
  setSerialOperation('切换中');
  try {
    if (await disconnectSerial() && state.serial.port === port) await openMonitorPort(port);
  } finally {
    setSerialOperation('');
  }
}

async function writeSerial(bytes) {
  const { writer } = state.serial;
  if (!writer || state.busy || serialInUse()) return false;
  state.serial.sending = writer;
  updateSerialUI();
  try {
    await writer.write(bytes);
    return state.serial.writer === writer;
  } catch (err) {
    if (state.serial.writer === writer) {
      serialMonitor.note('发送失败：' + serialError(err), true);
      await disconnectSerial(true);
    }
    return false;
  } finally {
    if (state.serial.sending === writer) state.serial.sending = null;
    updateSerialUI();
  }
}

function switchConsoleTab(tab) {
  $('consolePane').classList.remove('compact');
  if (isPhoneViewport()) setMobileConsoleOpen(true);
  if (document.activeElement === $('codeEditor')) $('codeEditor').blur();
  const isBuild = tab === 'build';
  if (!isBuild) {
    trackEvent('serial_open', { boardFqbn: state.fqbn, coreVersion: state.coreVersion });
  }
  $('tabBuildBtn').classList.toggle('active', isBuild);
  $('tabSerialBtn').classList.toggle('active', !isBuild);
  $('buildPane').classList.toggle('hidden', !isBuild);
  $('serialPane').classList.toggle('hidden', isBuild);
  $('consolePane').classList.toggle('serial-active', !isBuild);
  if (!isBuild) serialMonitor.refresh();
  requestAnimationFrame(() => blocksStudio?.resize());
}

function setupConsoleResizer() {
  const resizer = $('consoleResizer');
  const pane = $('consolePane');
  let startY = 0;
  let startH = 0;
  let dragging = false;

  const beginDrag = (clientY) => {
    dragging = true;
    startY = clientY;
    startH = pane.getBoundingClientRect().height;
    resizer.classList.add('dragging');
    document.body.style.userSelect = 'none';
  };
  const moveDrag = (clientY) => {
    if (!dragging) return;
    const delta = startY - clientY;
    const nextH = Math.max(120, Math.min(window.innerHeight * 0.72, startH + delta));
    pane.style.height = `${nextH}px`;
  };
  const endDrag = () => {
    if (!dragging) return;
    dragging = false;
    resizer.classList.remove('dragging');
    document.body.style.userSelect = '';
  };

  resizer.addEventListener('mousedown', (e) => beginDrag(e.clientY));
  window.addEventListener('mousemove', (e) => moveDrag(e.clientY));
  window.addEventListener('mouseup', endDrag);

  resizer.addEventListener('touchstart', (e) => {
    if (e.touches[0]) beginDrag(e.touches[0].clientY);
  }, { passive: true });
  window.addEventListener('touchmove', (e) => {
    if (dragging && e.touches[0]) moveDrag(e.touches[0].clientY);
  }, { passive: true });
  window.addEventListener('touchend', endDrag);
}

function openLibReqModal(prefillName = '') {
  const modal = $('libReqModal');
  if (!modal) return;
  closeAllDropdowns();
  closeTopPopovers();
  const fb = $('libReqFeedback');
  if (fb) {
    fb.className = 'lib-req-feedback hidden';
    fb.textContent = '';
  }
  const tag = $('libReqBoardTag');
  if (tag) {
    const core = activeCoreVersionForBoard(currentBoard());
    const coreTxt = core ? ` · Core ${core}` : '';
    tag.textContent = `当前环境：${state.fqbn}${coreTxt}`;
  }
  const nameInput = $('libReqName');
  if (nameInput && prefillName && (!nameInput.value || nameInput.value === nameInput.dataset.prefill)) {
    nameInput.dataset.prefill = prefillName;
    nameInput.value = prefillName;
  }
  modal.classList.remove('hidden');
  setTimeout(() => nameInput?.focus(), 20);
}

function closeLibReqModal() {
  $('libReqModal')?.classList.add('hidden');
}

async function submitLibRequest(e) {
  e.preventDefault();
  const btn = $('submitLibReqBtn');
  const fb = $('libReqFeedback');
  const libraryName = ($('libReqName')?.value || '').trim();
  const repoUrl = ($('libReqUrl')?.value || '').trim();
  const contact = ($('libReqContact')?.value || '').trim();
  const notes = ($('libReqNotes')?.value || '').trim();

  const showFb = (ok, msg) => {
    if (!fb) return;
    fb.className = `lib-req-feedback ${ok ? 'is-ok' : 'is-err'}`;
    fb.textContent = msg;
  };

  if (libraryName.length < 2) {
    showFb(false, '请填写至少 2 个字符的库名称');
    return;
  }
  if (btn) {
    btn.disabled = true;
    btn.textContent = '提交中...';
  }
  try {
    const resp = await fetch('/v1/library-requests', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        library_name: libraryName,
        board_fqbn: state.fqbn,
        core_version: activeCoreVersionForBoard(currentBoard()),
        repo_url: repoUrl,
        contact,
        notes,
      }),
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      showFb(false, data.error || `提交失败（HTTP ${resp.status}），也可以直接加作者 QQ 1302600171`);
      return;
    }
    showFb(true, `提交成功（编号 #${data.id || '-'}），作者会尽快处理！`);
    $('libReqForm')?.reset();
    showToast('已提交库兼容申请');
  } catch (_) {
    showFb(false, '网络异常提交失败，可以直接联系作者 QQ 1302600171');
  } finally {
    if (btn) {
      btn.disabled = false;
      btn.textContent = '提交申请';
    }
  }
}

function wireEvents() {
  const editor = $('codeEditor');
  const compactEditor = () => {
    if (window.innerWidth <= 820 && !state.busy) $('consolePane').classList.add('compact');
  };
  editor.addEventListener('focus', compactEditor);
  editor.addEventListener('click', compactEditor);
  $('standardLinkChk').addEventListener('change', () => {
    updateFqbnPreview();
    savePersisted();
  });
  $('eraseAllChk')?.addEventListener('change', () => {
    updateFqbnPreview();
  });
  let suppressInput = false;
  let outlineTimer;
  const commitEdit = () => {
    clearTimeout(outlineTimer);
    outlineTimer = setTimeout(() => {
      if (state.resource !== 'files') renderLibraries($('libSearch').value);
      renderLocalHeaders();
      if (state.activeFile !== 'sketch.ino') return;
      const includes = includesIn(state.files['sketch.ino']);
      for (const btn of $('fileList').querySelectorAll('[data-header]')) {
        syncHeaderButton(btn, includes);
      }
    }, 350);
    state.files[state.activeFile] = editor.value;
    renderHighlightAndGutter();
    updateCursorInfo();
    savePersisted();
    trackCodeEditOnce(state.fqbn, state.coreVersion);
  };

  editor.addEventListener('input', () => {
    if (suppressInput) return;
    commitEdit();
  });
  editor.addEventListener('scroll', syncScroll);
  editor.addEventListener('click', updateCursorInfo);
  editor.addEventListener('keyup', updateCursorInfo);
  editor.addEventListener('select', updateCursorInfo);

  editor.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
      e.preventDefault();
      handleAction(e.shiftKey);
      return;
    }

    const edit = computeEditorKeyEdit(
      editor.value,
      editor.selectionStart,
      editor.selectionEnd,
      e.key,
      {
        ctrlKey: e.ctrlKey,
        metaKey: e.metaKey,
        altKey: e.altKey,
        shiftKey: e.shiftKey,
        isComposing: e.isComposing || e.keyCode === 229,
      },
    );
    if (!edit) return;

    e.preventDefault();
    if (typeof edit.skipTo === 'number') {
      applyEditorEdit(editor, edit);
      updateCursorInfo();
      return;
    }

    suppressInput = true;
    try {
      applyEditorEdit(editor, edit);
    } finally {
      suppressInput = false;
    }
    commitEdit();
  });

  $('toggleSidebarBtn').onclick = () => {
    const open = $('toggleSidebarBtn').getAttribute('aria-expanded') === 'true';
    closeTabPopover();
    setSidebarOpen(!open);
  };
  document.querySelectorAll('[data-resource]').forEach(btn => {
    btn.onclick = () => setResource(btn.dataset.resource);
  });
  mobileSidebar.addEventListener('change', restoreSidebar);
  new ResizeObserver(() => {
    requestAnimationFrame(() => {
      updateTabOverflowVisibility();
      $('editorTabs').querySelector('.active')?.scrollIntoView({ inline: 'nearest', block: 'nearest' });
    });
  }).observe($('editorTabs'));
  $('themeBtn').onclick = () => {
    const cur = document.documentElement.getAttribute('data-theme');
    applyTheme(cur === 'light' ? 'dark' : 'light');
  };

  $('fqbnPreview').onclick = async () => {
    try {
      await navigator.clipboard.writeText($('fqbnPreview').textContent);
      showToast('已复制完整 FQBN');
    } catch (_) {}
  };

  dropdownRegistry.set('board', createBoardPicker($('boardPicker'), {
    selectEl: $('boardSelect'),
    placeholder: '板型不可用',
    onBeforeOpen: (ctrl) => {
      syncBoardPicker(ctrl);
      closeAllDropdowns(ctrl);
      closeTopPopovers();
      openDropdowns.add(ctrl);
    },
    onClose: (ctrl) => {
      openDropdowns.delete(ctrl);
    },
  }));
  dropdownRegistry.set('core', mountDropdown($('corePicker'), {
    selectEl: $('coreSelect'),
    menuMinWidth: 278,
    onChange: (val) => setActiveCoreVersion(val),
  }));
  $('coreStatusPill')?.addEventListener('click', (e) => {
    e.stopPropagation();
    const ctrl = dropdownRegistry.get('core');
    if (ctrl) ctrl.open($('coreStatusPill'), { forceUp: true });
  });
  dropdownRegistry.set('flashBaud', mountDropdown($('flashBaudPicker'), {
    selectEl: $('flashBaudSelect'),
    keepDrawerOpen: true,
    menuMinWidth: 232,
    onChange: () => updateFqbnPreview(),
  }));
  dropdownRegistry.set('serialBaud', mountDropdown($('serialBaudPicker'), {
    selectEl: $('serialBaudSelect'),
    openUp: true,
    menuMinWidth: 132,
  }));

  $('boardSelect').onchange = () => {
    const prevBoard = state.fqbn;
    const next = $('boardSelect').value;
    const board = state.boards.find(b => b.base_fqbn === next);
    const support = state.editorMode === 'blocks' ? blocksSupport(board, state.coreVersion) : null;
    if (state.writing || !board || support?.reason) {
      syncBoardPicker(dropdownRegistry.get('board'));
      return showToast(support?.reason || '当前模式不可选择该开发板');
    }
    state.fqbn = next;
    if (support?.coreVersion) state.coreVersion = support.coreVersion;
    if (prevBoard !== state.fqbn) {
      clearErase();
      trackEvent('board_select', { boardFqbn: state.fqbn, coreVersion: state.coreVersion, meta: { from_board: prevBoard } });
    }
    dropdownRegistry.get('board')?.setValue(state.fqbn);
    if (state.resource !== 'files') renderLibraries($('libSearch').value);
    renderLocalHeaders();
    sanitizeOptionsForBoard(currentBoard());
    syncCoreControls();
    renderOptionsDrawer();
    updateFqbnPreview();
    if (state.editorMode === 'blocks') {
      blocksFqbn = state.fqbn;
      blocksStudio?.refreshBoard();
      refreshFlashAction();
    }
    savePersisted();
  };

  $('modeCodeBtn')?.addEventListener('click', () => setEditorMode('code'));
  $('modeBlocksBtn')?.addEventListener('click', () => setEditorMode('blocks'));
  $('blocksToolboxToggleBtn')?.addEventListener('click', () => {
    const area = $('blocksArea');
    const btn = $('blocksToolboxToggleBtn');
    if (!area || !btn) return;
    const hiding = !area.classList.contains('is-toolbox-hidden');
    area.classList.toggle('is-toolbox-hidden', hiding);
    btn.classList.toggle('is-active', !hiding);
    btn.setAttribute('aria-pressed', String(!hiding));
    requestAnimationFrame(() => {
      blocksStudio?.resize();
      blocksStudio?.zoomToFit();
    });
  });
  $('mobileConsoleBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    closeAllDropdowns();
    closeTopPopovers();
    const isOpen = $('consolePane')?.classList.contains('is-mobile-open');
    setMobileConsoleOpen(!isOpen);
  });
  $('mobileSheetBackdrop')?.addEventListener('click', () => {
    if ($('consolePane')?.classList.contains('is-mobile-open')) setMobileConsoleOpen(false);
    if (!$('sidebar')?.classList.contains('collapsed') && isPhoneViewport()) setSidebarOpen(false);
  });
  $('blocksUndoBtn')?.addEventListener('click', () => blocksStudio?.undo());
  $('blocksRedoBtn')?.addEventListener('click', () => blocksStudio?.redo());
  $('blocksCleanBtn')?.addEventListener('click', () => blocksStudio?.cleanUp());
  $('blocksFitBtn')?.addEventListener('click', () => blocksStudio?.zoomToFit());
  $('blocksEjectBtn')?.addEventListener('click', () => blocksStudio?.ejectToCode());
  $('blocksUnsyncedBanner')?.addEventListener('click', (e) => {
    e.stopPropagation();
    const pop = $('blocksDraftPopover');
    if (!pop) return;
    const opening = pop.classList.contains('hidden');
    closeAllDropdowns();
    closeTopPopovers(opening ? 'draft' : null);
    pop.classList.toggle('hidden', !opening);
    if (opening) {
      updateBlocksProtectionBanner();
      positionDraftPopover();
    }
  });
  $('closeDraftPopBtn')?.addEventListener('click', () => $('blocksDraftPopover')?.classList.add('hidden'));
  $('blocksKeepCodeBtn')?.addEventListener('click', () => {
    $('blocksDraftPopover')?.classList.add('hidden');
    setEditorMode('code', { forceKeepCode: true, silent: false });
  });
  $('blocksAdoptBtn')?.addEventListener('click', async () => {
    $('blocksDraftPopover')?.classList.add('hidden');
    const choice = await promptModeSwitchDialog({
      title: '用积木代码替换 sketch.ino？',
      desc: '确认后，当前积木画布生成的 Arduino C++ 代码将写入并覆盖 sketch.ino（之后积木编辑会自动同步到 sketch.ino）。',
      showKeep: false,
      overwriteLabel: '确认用积木替换 sketch.ino',
    });
    if (choice === 'overwrite' && blocksStudio) {
      blocksStudio.adoptIntoSketch();
      state.blocksEditedSinceEnter = false;
      updateBlocksProtectionBanner();
      savePersisted();
      showToast('已将当前积木同步写入 sketch.ino');
    }
  });
  const blkSearchEl = $('blocksSearchInput');
  const blkSearchClr = $('blocksSearchClear');
  if (blkSearchEl) {
    const runBlkSearch = () => {
      const q = blkSearchEl.value || '';
      blkSearchClr?.classList.toggle('hidden', !q.trim());
      blocksStudio?.searchBlocks(q);
    };
    let searchTimer;
    const queueSearch = () => {
      clearTimeout(searchTimer);
      const value = blkSearchEl.value;
      searchTimer = setTimeout(() => {
        if (blkSearchEl.value === value) runBlkSearch();
      }, 110);
    };
    blkSearchEl.addEventListener('input', (e) => {
      clearTimeout(searchTimer);
      if (!e.isComposing) queueSearch();
    });
    blkSearchEl.addEventListener('compositionend', queueSearch);
    blkSearchEl.addEventListener('keydown', (e) => {
      if (e.key === 'Escape' && !e.isComposing) {
        clearTimeout(searchTimer);
        blkSearchEl.value = '';
        runBlkSearch();
        blkSearchEl.blur();
      }
    });
    blkSearchClr?.addEventListener('click', () => {
      clearTimeout(searchTimer);
      blkSearchEl.value = '';
      runBlkSearch();
      blkSearchEl.focus();
    });
  }
  $('blocksOutput').onclick = () => {
    const pane = $('consolePane');
    const open = isPhoneViewport() ? pane.classList.contains('is-mobile-open') : !pane.classList.contains('compact');
    if (open && !pane.classList.contains('serial-active')) $('toggleConsoleBtn').click();
    else switchConsoleTab('build');
  };
  $('blocksCancel').onclick = () => $('cancelJobBtn').click();
  $('blocksCloseCodeBtn')?.addEventListener('click', () => {
    blocksStudio?.toggleCodePreview(false);
    $('blocksCodeToggleBtn')?.classList.remove('is-active');
  });
  $('blocksCopyCodeBtn')?.addEventListener('click', async () => {
    const code = blocksStudio?.getCode() || state.files['sketch.ino'] || '';
    try {
      await navigator.clipboard.writeText(code);
      showToast('已复制生成的 Arduino C++ 代码');
    } catch {
      showToast('复制失败，请手动选中复制');
    }
  });

  $('toggleOptsBtn').onclick = (e) => {
    e.stopPropagation();
    const drawer = $('optionsDrawer');
    const opening = !drawer.classList.contains('open');
    closeAllDropdowns();
    closeTopPopovers(opening ? 'options' : null);
    drawer.classList.toggle('open', opening);
    if (opening) positionAnchoredPopover(drawer, state.editorMode === 'blocks' ? $('mobileMoreBtn') : $('toggleOptsBtn'), { preferCenter: true });
  };
  $('closeOptsBtn').onclick = () => {
    closeAllDropdowns();
    $('optionsDrawer').classList.remove('open');
  };

  $('resetOptsBtn').onclick = () => {
    state.boardOptions = {};
    const b = currentBoard();
    const resetCore = state.editorMode === 'blocks' ? blocksSupport(b).coreVersion : b?.default_core_version;
    if (resetCore) state.coreVersion = resetCore;
    if ($('eraseAllChk')) $('eraseAllChk').checked = false;
    if ($('standardLinkChk')) $('standardLinkChk').checked = false;
    if ($('flashBaudSelect')) {
      $('flashBaudSelect').value = '460800';
      dropdownRegistry.get('flashBaud')?.setValue('460800');
    }
    renderOptionsDrawer();
    updateFqbnPreview();
    savePersisted();
    showToast('已恢复默认板卡与烧录配置');
  };

  $('addFileBtn').onclick = () => openInlineNewFile();
  $('exportZipQuickBtn')?.addEventListener('click', () => {
    state.files[state.activeFile] = $('codeEditor').value;
    projects.exportZip();
  });
  $('clearExtraFilesBtn')?.addEventListener('click', () => clearExtraFiles());
  $('inlineNewFileOk')?.addEventListener('click', () => confirmInlineNewFile());
  $('inlineNewFileCancel')?.addEventListener('click', () => closeInlineNewFile());
  $('inlineNewFileInput')?.addEventListener('keydown', (e) => {
    e.stopPropagation();
    if (e.key === 'Enter') {
      e.preventDefault();
      confirmInlineNewFile();
    } else if (e.key === 'Escape') {
      e.preventDefault();
      closeInlineNewFile();
    }
  });
  $('fileSearch')?.addEventListener('input', (e) => {
    state.fileFilter = e.target.value;
    renderFileListAndTabs();
  });
  $('addHeaderBtn').onclick = () => openInlineNewFile('helper.h');
  $('importSourceBtn').onclick = () => $('sourceInput').click();
  $('sourceInput').onchange = e => {
    const files = [...e.target.files];
    e.target.value = '';
    importSources(files);
  };
  const drop = $('filesSection');
  drop.ondragover = e => {
    if (!e.dataTransfer.types.includes('Files')) return;
    e.preventDefault();
    drop.classList.add('drop-active');
  };
  drop.ondragleave = e => { if (!drop.contains(e.relatedTarget)) drop.classList.remove('drop-active'); };
  drop.ondrop = async e => {
    e.preventDefault();
    drop.classList.remove('drop-active');
    try {
      const { files, fromFolder } = await collectDroppedFiles(e.dataTransfer);
      importSources(files, { fromFolder });
    } catch {
      importSources([...e.dataTransfer.files]);
    }
  };

  // Mouse wheel horizontal scrolling for overflowing editor tabs
  $('editorTabs')?.addEventListener('wheel', (e) => {
    const tabs = $('editorTabs');
    if (!tabs || tabs.scrollWidth <= tabs.clientWidth) return;
    if (Math.abs(e.deltaY) > Math.abs(e.deltaX)) {
      e.preventDefault();
      tabs.scrollLeft += e.deltaY;
    }
  }, { passive: false });

  // Quick file switcher popover
  $('tabOverflowBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    const pop = $('tabListPopover');
    if (!pop) return;
    if (pop.classList.contains('hidden')) openTabPopover();
    else closeTabPopover();
  });
  $('tabPopSearch')?.addEventListener('input', () => {
    state.tabPopKbIndex = 0;
    renderTabPopoverList();
  });
  $('tabPopSearch')?.addEventListener('keydown', (e) => {
    const items = Array.from($('tabPopList')?.querySelectorAll('.tab-pop-item') || []);
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      if (items.length === 0) return;
      state.tabPopKbIndex = (state.tabPopKbIndex + 1) % items.length;
      renderTabPopoverList();
      $('tabPopList')?.querySelector('.tab-pop-item.is-kb')?.scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (items.length === 0) return;
      state.tabPopKbIndex = (state.tabPopKbIndex - 1 + items.length) % items.length;
      renderTabPopoverList();
      $('tabPopList')?.querySelector('.tab-pop-item.is-kb')?.scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'Enter') {
      e.preventDefault();
      const target = items[state.tabPopKbIndex >= 0 ? state.tabPopKbIndex : 0];
      if (target?.dataset.filename) {
        closeTabPopover();
        switchActiveFile(target.dataset.filename);
      }
    } else if (e.key === 'Escape') {
      e.preventDefault();
      closeTabPopover();
    }
  });

  $('libSearch').oninput = (e) => renderLibraries(e.target.value);
  $('openLibReqBtn').onclick = () => openLibReqModal(state.resource === 'files' ? '' : $('libSearch').value.trim());
  $('closeLibReqBtn')?.addEventListener('click', closeLibReqModal);
  $('cancelLibReqBtn')?.addEventListener('click', closeLibReqModal);
  $('libReqModal')?.addEventListener('click', (e) => {
    if (e.target === $('libReqModal')) closeLibReqModal();
  });
  $('libReqForm')?.addEventListener('submit', submitLibRequest);
  const flashChipBadge = (badgeId, okText, origText) => {
    const b = $(badgeId);
    if (!b) return;
    b.textContent = okText;
    clearTimeout(b._tm);
    b._tm = setTimeout(() => { b.textContent = origText; }, 1800);
  };
  $('copyAuthorQQBtn')?.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText('1302600171');
      flashChipBadge('copyQQBadge', '已复制 ✓', '复制');
      showToast('已复制 QQ：1302600171，打开 QQ 搜索添加即可');
    } catch (_) {
      showToast('作者 QQ：1302600171');
    }
  });
  $('copyAuthorMailBtn')?.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText('1302600171@qq.com');
      flashChipBadge('copyMailBadge', '已复制 ✓', '复制');
      showToast('已复制邮箱：1302600171@qq.com');
    } catch (_) {
      showToast('作者邮箱：1302600171@qq.com');
    }
  });
  $('openQQMailLink')?.addEventListener('click', () => {
    navigator.clipboard?.writeText('1302600171@qq.com').catch(() => {});
    showToast('已顺手复制收件邮箱：1302600171@qq.com');
  });
  $('openGithubIssueLink')?.addEventListener('click', () => {
    const lib = ($('libReqName')?.value || '').trim();
    const link = $('openGithubIssueLink');
    if (link) {
      const title = lib ? `[Library Request] ${lib}` : '[Library Request] ';
      link.href = `https://github.com/ovoVHV/arduino-cloud-build-engine/issues/new?title=${encodeURIComponent(title)}`;
    }
  });
  $('cancelJobBtn').onclick = cancelActiveJob;
  $('queuePill').onclick = (e) => {
    e.stopPropagation();
    const pop = $('queuePopover');
    const opening = pop.classList.contains('hidden');
    closeAllDropdowns();
    closeTopPopovers(opening ? 'queue' : null);
    pop.classList.toggle('hidden', !opening);
    if (opening) {
      positionAnchoredPopover(pop, $('queuePill'));
      pollQueueStatusOnce();
      if (!queueStreamES || queueStreamES.readyState !== EventSource.OPEN) {
        connectQueueStream(true);
      }
    }
  };

  function openGuideDialog() {
    closeAllDropdowns();
    closeTopPopovers();
    const dlg = $('guideDialog');
    if (dlg && typeof dlg.showModal === 'function' && !dlg.open) {
      dlg.showModal();
      try { localStorage.setItem('ck.studio.guide.seen', '1'); } catch (_) {}
    }
  }
  $('openGuideBtn')?.addEventListener('click', openGuideDialog);
  $('closeGuideBtn')?.addEventListener('click', () => $('guideDialog')?.close());
  $('guideDoneBtn')?.addEventListener('click', () => $('guideDialog')?.close());
  $('guideOpenDiagBtn')?.addEventListener('click', () => {
    $('guideDialog')?.close();
    openUsbDiagModal();
  });
  $('guideDialog')?.addEventListener('click', (e) => {
    if (e.target === $('guideDialog')) $('guideDialog').close();
  });

  function syncMobileMoreUI() {
    $('blocksCompileBtn').disabled = $('compileBtn').disabled;
    $('blocksOptionsBtn').disabled = $('toggleOptsBtn').disabled;
    $('blocksShareBtn').hidden = $('shareProjectBtn').classList.contains('hidden') || $('shareProjectBtn').hidden;
    $('blocksShareBtn').disabled = $('shareProjectBtn').disabled;
    if ($('mobTemplateTitle')) {
      $('mobTemplateTitle').textContent = state.editorMode === 'blocks' ? '积木范例' : '示例模板';
    }
    if ($('mobSaveState') && $('saveState')) {
      $('mobSaveState').textContent = $('saveState').textContent || '已存本机';
    }
    if ($('mobProjectSub') && $('projectName')) {
      $('mobProjectSub').textContent = $('projectName').textContent || '新建 / 切换 / 导入导出';
    }
    if ($('mobDownloadBtn') && $('downloadBtn')) {
      $('mobDownloadBtn').disabled = $('downloadBtn').disabled;
    }
    if ($('mobNoCacheChk') && $('noCacheChk')) {
      $('mobNoCacheChk').checked = $('noCacheChk').checked;
    }
  }
  const blockActions = {
    blocksCompileBtn: () => $('compileBtn').click(),
    blocksOptionsBtn: () => $('toggleOptsBtn').click(),
    blocksSerialBtn: () => switchConsoleTab('serial'),
    blocksFilesBtn: () => setSidebarOpen(true),
    blocksHandwriteBtn: () => $('blocksEjectBtn').click(),
    blocksShareBtn: () => $('shareProjectBtn').click(),
  };
  for (const [id, action] of Object.entries(blockActions)) {
    $(id).onclick = e => {
      e.stopPropagation();
      $('mobileMorePopover').classList.add('hidden');
      if (!state.writing && state.editorMode === 'blocks') action();
    };
  }
  $('mobileMoreBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    const pop = $('mobileMorePopover');
    if (!pop) return;
    const opening = pop.classList.contains('hidden');
    closeAllDropdowns();
    closeTopPopovers(opening ? 'mobileMore' : null);
    pop.classList.toggle('hidden', !opening);
    if (opening) {
      syncMobileMoreUI();
      positionAnchoredPopover(pop, $('mobileMoreBtn'));
    }
  });
  $('closeMobileMoreBtn')?.addEventListener('click', () => $('mobileMorePopover')?.classList.add('hidden'));
  $('mobTemplateBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    $('mobileMorePopover')?.classList.add('hidden');
    dropdownRegistry.get('template')?.open($('mobileMoreBtn'));
  });
  $('mobProjectsBtn')?.addEventListener('click', () => {
    $('mobileMorePopover')?.classList.add('hidden');
    $('projectsBtn')?.click();
  });
  $('mobResetBtn')?.addEventListener('click', () => {
    $('mobileMorePopover')?.classList.add('hidden');
    resetBoardHardware(false);
  });
  $('mobDownloadBtn')?.addEventListener('click', () => {
    $('mobileMorePopover')?.classList.add('hidden');
    downloadLastFirmware();
  });
  $('mobLibReqBtn')?.addEventListener('click', () => {
    $('mobileMorePopover')?.classList.add('hidden');
    openLibReqModal(state.resource === 'files' ? '' : $('libSearch').value.trim());
  });
  $('mobSurveyBtn')?.addEventListener('click', () => {
    $('mobileMorePopover')?.classList.add('hidden');
    $('surveyBtn')?.click();
  });
  $('mobGuideBtn')?.addEventListener('click', () => {
    $('mobileMorePopover')?.classList.add('hidden');
    openGuideDialog();
  });
  $('mobThemeBtn')?.addEventListener('click', () => {
    $('mobileMorePopover')?.classList.add('hidden');
    const cur = document.documentElement.getAttribute('data-theme');
    applyTheme(cur === 'light' ? 'dark' : 'light');
  });
  $('mobPrivacyBtn')?.addEventListener('click', () => {
    $('mobileMorePopover')?.classList.add('hidden');
    $('privacyBtn')?.click();
  });
  $('mobNoCacheChk')?.addEventListener('change', (e) => {
    if ($('noCacheChk')) $('noCacheChk').checked = Boolean(e.target.checked);
  });
  $('noCacheChk')?.addEventListener('change', (e) => {
    if ($('mobNoCacheChk')) $('mobNoCacheChk').checked = Boolean(e.target.checked);
  });

  document.addEventListener('click', (e) => {
    const path = typeof e.composedPath === 'function' ? e.composedPath() : [];
    const inside = (el) => Boolean(el && (el.contains(e.target) || path.includes(el)));
    const qPop = $('queuePopover');
    if (qPop && !qPop.classList.contains('hidden') && !inside($('queuePillWrap')) && !inside(qPop)) {
      qPop.classList.add('hidden');
    }
    const oPop = $('optionsDrawer');
    const inMenu = e.target.closest?.('.csel-menu') || path.some((n) => n?.classList?.contains('csel-menu'));
    if (oPop && oPop.classList.contains('open') && !inside($('optsAnchor')) && !inside(oPop) && !inMenu) {
      closeAllDropdowns();
      oPop.classList.remove('open');
    }
    const pPop = $('portPopover');
    if (pPop && !pPop.classList.contains('hidden') && !inside($('portAnchor')) && !inside(pPop)) {
      pPop.classList.add('hidden');
    }
    const mPop = $('mobileMorePopover');
    if (mPop && !mPop.classList.contains('hidden') && !inside($('mobileMoreBtn')) && !inside(mPop)) {
      mPop.classList.add('hidden');
    }
    const dPop = $('blocksDraftPopover');
    if (dPop && !dPop.classList.contains('hidden') && !inside($('blocksUnsyncedBanner')) && !inside(dPop)) {
      dPop.classList.add('hidden');
    }
    const tWrap = $('tabOverflowAnchor');
    const tPop = $('tabListPopover');
    if (tWrap && tPop && !tPop.classList.contains('hidden') && !inside(tWrap)) {
      closeTabPopover();
    }
  });
  $('compileBtn').onclick = () => handleAction(false);
  $('flashBtn').onclick = () => handleAction(true);
  if ($('resetBoardBtn')) $('resetBoardBtn').onclick = () => resetBoardHardware(false);
  $('downloadBtn').onclick = downloadLastFirmware;
  $('clearLogBtn').onclick = () => {
    clearBuildLog();
    clearErrors();
    if (!state.busy) $('queueCard').classList.add('hidden');
  };
  $('tabBuildBtn').onclick = () => switchConsoleTab('build');
  $('tabSerialBtn').onclick = () => switchConsoleTab('serial');
  $('toggleConsoleBtn')?.addEventListener('click', () => {
    const pane = $('consolePane');
    if (!pane) return;
    if (isPhoneViewport()) {
      setMobileConsoleOpen(false);
      return;
    }
    pane.classList.toggle('compact');
    requestAnimationFrame(() => {
      blocksStudio?.resize();
      blocksStudio?.zoomToFit();
    });
  });

  $('selectPortBtn')?.addEventListener('click', (e) => {
    e.stopPropagation();
    const pop = $('portPopover');
    if (!pop) {
      selectSerialPort(true);
      return;
    }
    const opening = pop.classList.contains('hidden');
    closeAllDropdowns();
    closeTopPopovers(opening ? 'port' : null);
    pop.classList.toggle('hidden', !opening);
    if (opening) {
      updatePortUI();
      positionAnchoredPopover(pop, $('selectPortBtn'));
    }
  });
  $('pickWebUSBBt')?.addEventListener('click', () => {
    $('portPopover')?.classList.add('hidden');
    selectSerialPort(true, 'webusb');
  });
  $('pickWebSerialBt')?.addEventListener('click', () => {
    $('portPopover')?.classList.add('hidden');
    selectSerialPort(true, 'webserial');
  });
  $('openUsbDiagBtn')?.addEventListener('click', () => {
    $('portPopover')?.classList.add('hidden');
    openUsbDiagModal();
  });
  $('closeUsbDiagBtn')?.addEventListener('click', closeUsbDiagModal);
  $('closeUsbDiagOkBtn')?.addEventListener('click', closeUsbDiagModal);
  $('usbDiagModal')?.addEventListener('click', (e) => {
    if (e.target === $('usbDiagModal')) closeUsbDiagModal();
  });
  $('diagScanWebUsbBtn')?.addEventListener('click', () => runUsbDiagScan('webusb'));
  $('diagScanAllUsbBtn')?.addEventListener('click', () => runUsbDiagScan('webusb-all'));
  $('diagScanSerialBtn')?.addEventListener('click', () => runUsbDiagScan('webserial'));
  $('diagProbePortBtn')?.addEventListener('click', runUsbDiagProbe);
  $('copyUsbDiagBtn')?.addEventListener('click', async () => {
    try {
      await navigator.clipboard.writeText($('usbDiagLog')?.textContent || '');
      showToast('已复制 USB 诊断报告');
    } catch (_) {
      showToast('请长按或手动复制日志内容');
    }
  });
  serialMonitor = mountSerialMonitor({ write: writeSerial, notify: showToast });
  $('serialSwitchPortBtn').onclick = () => selectSerialPort(true);
  $('serialConnectBtn').onclick = () => {
    if (serialInUse() || state.busy) return;
    if (state.serial.connected) disconnectSerial(false, '已断开串口');
    else connectSerial(state.serial.port);
  };
  $('serialResetBtn').onclick = () => resetBoardHardware(true);
  $('serialBaudSelect').onchange = changeMonitorBaud;
  $('serialSendBtn').setAttribute('aria-label', '发送数据');
  updateSerialUI();

  setupConsoleResizer();
  setResource('files', false);
}

async function init() {
  initTelemetry();
  loadTheme();
  restoreSidebar();
  await projects.init();
  populateTemplates();
  wireEvents();
  syncEditorFromState();
  syncResponsivePlaceholders();
  syncPhoneChromeMetrics();
  phoneViewport.addEventListener('change', () => {
    restoreSidebar();
    syncPhoneChromeMetrics();
    syncResponsivePlaceholders();
    if (!isPhoneViewport()) setMobileConsoleOpen(false);
    requestAnimationFrame(() => {
      blocksStudio?.resize();
      blocksStudio?.zoomToFit();
    });
  });
  $('codeEditor').disabled = false;
  appendBuildLog('项目已打开 · ' + $('projectName').textContent, 'log-line-info');
  {
    const logEl = $('buildLog');
    if (logEl) {
      const hintRow = document.createElement('div');
      hintRow.className = 'log-line log-guide-row';
      const hintTxt = document.createElement('span');
      hintTxt.textContent = '就绪 · Ctrl+Enter 编译，Ctrl+Shift+B 快速切换开发板。';
      const guideBtn = document.createElement('button');
      guideBtn.type = 'button';
      guideBtn.className = 'log-guide-btn';
      guideBtn.textContent = '上手指南与驱动说明';
      guideBtn.onclick = () => $('openGuideBtn')?.click();
      hintRow.append(hintTxt, guideBtn);
      logEl.appendChild(hintRow);
    }
  }
  trackEvent('editor_open', { boardFqbn: state.fqbn, coreVersion: state.coreVersion });
  const shared = location.hash.startsWith('#share=');
  const regions = document.querySelectorAll('.workspace, .topbar');
  if (shared) regions.forEach(el => { el.inert = true; });
  const libraries = fetchLibraries();
  await refreshBoards(true);
  if (shared) {
    try { await projects.receiveShare(); }
    finally { regions.forEach(el => { el.inert = false; }); }
  }
  await libraries;
  connectQueueStream(true);
  updateSerialUI();

  getGrantedCompatSerialPorts().then((ports) => {
    if (!state.busy && !serialInUse() && !state.serial.port && ports.length === 1) {
      chooseDevice(ports[0]);
      updateSerialUI();
    }
  }).catch(() => {});

  if (navigator.serial?.addEventListener) {
    navigator.serial.addEventListener('disconnect', async (ev) => {
      if (ev.target === caterinaResetPort) return;
      if (state.serial.port && !state.serial.port.isWebUSB && ev.target === state.serial.port) {
        await disconnectSerial(true, '串口设备已拔出');
        showToast('串口设备已拔出');
      }
    });
  }
  if (navigator.usb?.addEventListener) {
    navigator.usb.addEventListener('disconnect', async (ev) => {
      if (state.serial.port && state.serial.port.isWebUSB && ev.device === state.serial.port.usbDevice) {
        await disconnectSerial(true, 'OTG 串口设备已拔出');
        showToast('OTG 串口设备已拔出');
      }
    });
  }

  window.addEventListener('online', () => {
    pollQueueStatusOnce().then(() => connectQueueStream(true));
  });
  window.addEventListener('offline', () => {
    markQueueDisconnected(true);
  });
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'visible') {
      pollQueueStatusOnce();
      if (!queueStreamES || queueStreamES.readyState !== EventSource.OPEN) {
        connectQueueStream(true);
      }
    }
  });
  // Safety watchdog: recover if SSE dropped or went silently stale (half-open connection)
  setInterval(() => {
    if (document.visibilityState !== 'visible') return;
    const isStale = lastQueueEventAt > 0 && (Date.now() - lastQueueEventAt > 45000);
    if (!queueStreamES || queueStreamES.readyState !== EventSource.OPEN || isStale) {
      pollQueueStatusOnce().then((ok) => {
        if (ok) connectQueueStream(true);
      });
    }
  }, 8000);
}

init();
