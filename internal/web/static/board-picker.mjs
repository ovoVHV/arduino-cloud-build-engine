// Scalable Board Picker Palette for CK Arduino Studio.
// Designed for 27 -> 100+ boards: instant multi-token fuzzy search, chip family tabs,
// pinned favorites + recent boards, 2-column compact cards, and full keyboard navigation.

const PINNED_STORAGE_KEY = 'ck.studio.pinnedBoards.v1';
const RECENT_STORAGE_KEY = 'ck.studio.recentBoards.v1';

const CHIP_ICON_SVG = '<svg class="bp-chip-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="6" y="6" width="12" height="12" rx="2"/><rect x="10" y="10" width="4" height="4"/><path d="M9 2v4M15 2v4M9 18v4M15 18v4M2 9h4M2 15h4M18 9h4M18 15h4"/></svg>';
const CARET_SVG = '<svg class="csel-caret" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="6 9 12 15 18 9"/></svg>';
const SEARCH_SVG = '<svg class="bp-search-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/></svg>';
const CHECK_SVG = '<svg class="bp-check-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.3" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polyline points="20 6 9 17 4 12"/></svg>';
const STAR_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polygon points="12 2 15.09 8.26 22 9.27 17 14.14 18.18 21.02 12 17.77 5.82 21.02 7 14.14 2 9.27 8.91 8.26 12 2"/></svg>';

const FAMILY_META = [
  { id: 'esp32', label: 'ESP32' },
  { id: 'avr', label: 'Arduino AVR' },
  { id: 'esp8266', label: 'ESP8266' },
  { id: 'arm', label: 'UNO R4 / Pico' },
  { id: 'stm32', label: 'STM32' },
  { id: 'other', label: '其他' },
];

const EXTRA_ALIASES = [
  { test: (v) => v.includes('esp32cam'), words: 'cam camera 摄像头 拍照' },
  { test: (v) => v.includes('XIAO_ESP32'), words: 'seeed 矽递 小板 xiao' },
  { test: (v) => v.includes('lolin32'), words: 'wemos lolin' },
  { test: (v) => v.startsWith('esp32:'), words: '乐鑫 espressif wifi 蓝牙 ble' },
  { test: (v) => v.startsWith('esp8266:'), words: '乐鑫 wifi 8266 d1 nodemcu' },
  { test: (v) => v === 'arduino:avr:uno' || v === 'arduino:avr:nano' || v === 'arduino:avr:pro', words: '328p atmega328p' },
  { test: (v) => v === 'arduino:avr:leonardo' || v === 'arduino:avr:micro', words: '32u4 atmega32u4 hid 键盘 鼠标' },
  { test: (v) => v === 'arduino:avr:mega', words: '2560 atmega2560 mega2560' },
  { test: (v) => v.includes('renesas_uno'), words: 'r4 ra4m1 瑞萨 renesas' },
  { test: (v) => v.includes('rp2040'), words: 'rp2040 树莓派 raspberry uf2' },
  { test: (v) => v.includes('stm32'), words: '蓝丸 bluepill f103 c8t6 st' },
];

export function getBoardFamily(item) {
  const v = String(item?.value || '');
  if (v.startsWith('esp32:')) return 'esp32';
  if (v.startsWith('arduino:avr:')) return 'avr';
  if (v.startsWith('esp8266:')) return 'esp8266';
  if (v.startsWith('arduino:renesas_uno:') || v.startsWith('arduino:mbed_rp2040:')) return 'arm';
  if (v.startsWith('STMicroelectronics:stm32:')) return 'stm32';
  return 'other';
}

export function getBoardFamilies(items) {
  const counts = new Map();
  for (const it of items) {
    const fam = getBoardFamily(it);
    counts.set(fam, (counts.get(fam) || 0) + 1);
  }
  const out = [{ id: 'all', label: '全部', count: items.length }];
  for (const meta of FAMILY_META) {
    const c = counts.get(meta.id) || 0;
    if (c > 0) out.push({ id: meta.id, label: meta.label, count: c });
  }
  return out;
}

function normalizeToken(text) {
  return String(text || '').toLowerCase().replace(/[\s_:-]+/g, '');
}

export function matchesBoardQuery(item, query) {
  const raw = String(query || '').trim();
  if (!raw) return true;
  const tokens = raw.split(/\s+/).map(normalizeToken).filter(Boolean);
  if (!tokens.length) return true;

  const v = String(item?.value || '');
  let aliasText = '';
  for (const a of EXTRA_ALIASES) {
    if (a.test(v)) aliasText += ' ' + a.words;
  }
  const haystack = normalizeToken([
    item.label,
    item.shortLabel,
    item.value,
    item.group,
    item.chip,
    item.sub,
    aliasText,
  ].join(' '));

  return tokens.every((tok) => haystack.includes(tok));
}

export function recordRecentBoard(recentIds, fqbn, max = 4) {
  if (!fqbn) return [...(recentIds || [])];
  const next = [fqbn, ...(recentIds || []).filter((id) => id !== fqbn)];
  return next.slice(0, max);
}

export function togglePinnedBoard(pinnedIds, fqbn) {
  if (!fqbn) return [...(pinnedIds || [])];
  const list = [...(pinnedIds || [])];
  const idx = list.indexOf(fqbn);
  if (idx >= 0) {
    list.splice(idx, 1);
    return list;
  }
  return [fqbn, ...list];
}

export function buildBoardSections(items, { query = '', family = 'all', pinnedIds = [], recentIds = [] } = {}) {
  const q = String(query || '').trim();
  const byValue = new Map(items.map((it) => [it.value, it]));

  // When searching, prefer active family first; if 0 matches in active family, automatically search all families.
  let crossFamilyFallback = false;
  if (q) {
    let matched = items.filter((it) => (family === 'all' || getBoardFamily(it) === family) && matchesBoardQuery(it, q));
    if (matched.length === 0 && family !== 'all') {
      matched = items.filter((it) => matchesBoardQuery(it, q));
      crossFamilyFallback = matched.length > 0;
    }
    const grouped = groupBoardItems(matched);
    return { sections: grouped, total: matched.length, crossFamilyFallback };
  }

  const filtered = family === 'all'
    ? items
    : items.filter((it) => getBoardFamily(it) === family);

  const sections = [];

  // Show pinned + recent quick-access section on the default "all" view
  if (family === 'all') {
    const quickSeen = new Set();
    const quickItems = [];
    for (const id of pinnedIds) {
      const it = byValue.get(id);
      if (it && !quickSeen.has(id)) {
        quickSeen.add(id);
        quickItems.push(it);
      }
    }
    for (const id of recentIds) {
      const it = byValue.get(id);
      if (it && !quickSeen.has(id)) {
        quickSeen.add(id);
        quickItems.push(it);
      }
    }
    if (quickItems.length > 0) {
      sections.push({
        title: pinnedIds.some((id) => byValue.has(id)) ? '收藏与最近使用' : '最近使用',
        isQuick: true,
        items: quickItems,
      });
    }
  }

  sections.push(...groupBoardItems(filtered));
  return { sections, total: filtered.length, crossFamilyFallback: false };
}

function groupBoardItems(list) {
  const map = new Map();
  for (const it of list) {
    const g = it.group || '开发板';
    if (!map.has(g)) map.set(g, []);
    map.get(g).push(it);
  }
  const out = [];
  for (const [title, groupItems] of map.entries()) {
    out.push({ title, isQuick: false, items: groupItems });
  }
  return out;
}

function readStoredIds(key) {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed.filter((x) => typeof x === 'string') : [];
  } catch {
    return [];
  }
}

function writeStoredIds(key, ids) {
  try {
    localStorage.setItem(key, JSON.stringify(ids));
  } catch {}
}

function shortBoardId(fqbn) {
  const parts = String(fqbn || '').split(':');
  return parts.length >= 3 ? parts[2] : fqbn;
}

export function createBoardPicker(container, {
  selectEl = null,
  placeholder = '选择开发板',
  onBeforeOpen = null,
  onClose = null,
  onChange = null,
} = {}) {
  let items = [];
  let currentValue = selectEl ? selectEl.value : '';
  let activeFamily = 'all';
  let pinnedIds = readStoredIds(PINNED_STORAGE_KEY);
  let recentIds = readStoredIds(RECENT_STORAGE_KEY);
  let isOpen = false;
  let focusIndex = -1;

  container.querySelector('.csel-trigger')?.remove();

  const trigger = document.createElement('button');
  trigger.type = 'button';
  trigger.className = 'csel-trigger bp-trigger';
  trigger.setAttribute('aria-haspopup', 'dialog');
  trigger.setAttribute('aria-expanded', 'false');
  trigger.title = '选择目标开发板（支持多关键词搜索与收藏 · 快捷键 Ctrl+Shift+B）';
  trigger.insertAdjacentHTML('beforeend', CHIP_ICON_SVG);
  const labelSpan = document.createElement('span');
  labelSpan.className = 'csel-label';
  trigger.appendChild(labelSpan);
  trigger.insertAdjacentHTML('beforeend', CARET_SVG);
  container.appendChild(trigger);

  // Modal backdrop + panel mounted on document.body
  const backdrop = document.createElement('div');
  backdrop.className = 'bp-backdrop hidden';
  backdrop.setAttribute('role', 'presentation');

  const panel = document.createElement('div');
  panel.className = 'bp-dialog';
  panel.setAttribute('role', 'dialog');
  panel.setAttribute('aria-modal', 'true');
  panel.setAttribute('aria-label', '选择目标开发板');

  const head = document.createElement('div');
  head.className = 'bp-head';

  const searchWrap = document.createElement('div');
  searchWrap.className = 'bp-search-wrap';
  searchWrap.insertAdjacentHTML('beforeend', SEARCH_SVG);
  const searchInput = document.createElement('input');
  searchInput.type = 'search';
  searchInput.className = 'bp-search';
  searchInput.placeholder = '搜索开发板、芯片或别名（如 S3、C6、8266、Nano、Pico、蓝丸）';
  searchInput.setAttribute('aria-label', '搜索开发板');
  searchInput.autocomplete = 'off';
  searchInput.spellcheck = false;
  const countSpan = document.createElement('span');
  countSpan.className = 'bp-count';
  const closeBtn = document.createElement('button');
  closeBtn.type = 'button';
  closeBtn.className = 'btn btn-icon btn-xs bp-close';
  closeBtn.setAttribute('aria-label', '关闭板卡选择');
  closeBtn.textContent = '×';
  searchWrap.append(searchInput, countSpan);
  head.append(searchWrap, closeBtn);

  const familyBar = document.createElement('div');
  familyBar.className = 'bp-families';
  familyBar.setAttribute('role', 'tablist');
  familyBar.setAttribute('aria-label', '芯片家族筛选');

  const body = document.createElement('div');
  body.className = 'bp-body';
  body.setAttribute('role', 'listbox');

  const foot = document.createElement('div');
  foot.className = 'bp-foot';
  const footHints = document.createElement('span');
  footHints.className = 'bp-foot-hints';
  footHints.textContent = '↑↓ 选择 · Enter 确认 · ☆ 收藏常用 · Ctrl+Shift+B 快速打开';
  const footFqbn = document.createElement('span');
  footFqbn.className = 'bp-foot-fqbn';
  foot.append(footHints, footFqbn);

  panel.append(head, familyBar, body, foot);
  backdrop.appendChild(panel);
  document.body.appendChild(backdrop);

  const renderLabel = () => {
    const active = items.find((it) => it.value === currentValue);
    if (active && currentValue !== '') {
      labelSpan.textContent = active.shortLabel || active.label;
      labelSpan.classList.remove('is-placeholder');
      footFqbn.textContent = active.value;
    } else {
      labelSpan.textContent = placeholder || (items[0]?.label ?? '');
      labelSpan.classList.toggle('is-placeholder', Boolean(placeholder));
      footFqbn.textContent = '';
    }
  };

  const selectBoard = (it) => {
    if (it.locked) {
      ctrl.close();
      it.onLockedClick?.();
      return;
    }
    const prev = currentValue;
    currentValue = it.value;
    recentIds = recordRecentBoard(recentIds, it.value, 4);
    writeStoredIds(RECENT_STORAGE_KEY, recentIds);
    if (selectEl) selectEl.value = it.value;
    renderLabel();
    ctrl.close();
    trigger.focus();
    if (onChange) {
      onChange(it.value, prev);
    } else if (selectEl) {
      selectEl.dispatchEvent(new Event('change'));
    }
  };

  const renderFamilies = () => {
    familyBar.replaceChildren();
    const fams = getBoardFamilies(items);
    for (const f of fams) {
      const btn = document.createElement('button');
      btn.type = 'button';
      btn.role = 'tab';
      const active = f.id === activeFamily;
      btn.className = 'bp-fam-btn' + (active ? ' active' : '');
      btn.setAttribute('aria-selected', String(active));
      btn.innerHTML = `<span>${f.label}</span><small>${f.count}</small>`;
      btn.onclick = (e) => {
        e.stopPropagation();
        activeFamily = f.id;
        renderFamilies();
        renderGrid();
      };
      familyBar.appendChild(btn);
    }
  };

  const getAllCards = () => Array.from(body.querySelectorAll('.bp-card:not(.is-locked)'));

  const setActiveCardFocus = (idx) => {
    const cards = getAllCards();
    if (!cards.length) {
      focusIndex = -1;
      return;
    }
    focusIndex = Math.max(0, Math.min(cards.length - 1, idx));
    cards.forEach((c, i) => c.classList.toggle('is-kbd', i === focusIndex));
    cards[focusIndex].scrollIntoView({ block: 'nearest' });
    const fqbn = cards[focusIndex].dataset.fqbn;
    if (fqbn) footFqbn.textContent = fqbn;
  };

  const renderGrid = () => {
    body.replaceChildren();
    focusIndex = -1;
    const pinnedSet = new Set(pinnedIds);
    const { sections, total, crossFamilyFallback } = buildBoardSections(items, {
      query: searchInput.value,
      family: activeFamily,
      pinnedIds,
      recentIds,
    });
    countSpan.textContent = `${total} 款`;

    if (crossFamilyFallback) {
      const note = document.createElement('div');
      note.className = 'bp-fallback-note';
      note.textContent = '当前分类无匹配，已自动在全部开发板中搜索';
      body.appendChild(note);
    }

    if (!sections.length) {
      const empty = document.createElement('div');
      empty.className = 'bp-empty';
      empty.innerHTML = '<strong>没有找到匹配的开发板</strong><span>试试输入芯片型号（如 S3、C6、8266、RP2040、328P）或清空筛选</span>';
      body.appendChild(empty);
      return;
    }

    for (const sec of sections) {
      const secEl = document.createElement('section');
      secEl.className = 'bp-section' + (sec.isQuick ? ' is-quick' : '');
      const titleEl = document.createElement('div');
      titleEl.className = 'bp-sec-title';
      titleEl.innerHTML = `<span>${sec.title}</span><small>${sec.items.length}</small>`;
      const grid = document.createElement('div');
      grid.className = 'bp-grid';

      for (const it of sec.items) {
        const isSel = it.value === currentValue && currentValue !== '';
        const isPinned = pinnedSet.has(it.value);
        const card = document.createElement('div');
        card.className = 'bp-card' + (isSel ? ' selected' : '') + (it.locked ? ' is-locked' : '');
        card.setAttribute('role', 'option');
        card.setAttribute('aria-selected', String(isSel));
        card.tabIndex = -1;
        card.dataset.fqbn = it.value;

        const top = document.createElement('div');
        top.className = 'bp-card-top';
        const nameEl = document.createElement('span');
        nameEl.className = 'bp-card-name';
        nameEl.textContent = it.label;

        const actions = document.createElement('span');
        actions.className = 'bp-card-actions';
        if (isSel && !it.locked) {
          actions.insertAdjacentHTML('beforeend', CHECK_SVG);
        }
        const pinBtn = document.createElement('button');
        pinBtn.type = 'button';
        pinBtn.className = 'bp-pin-btn' + (isPinned ? ' is-pinned' : '');
        pinBtn.title = isPinned ? '取消收藏' : '收藏到顶部常用';
        pinBtn.setAttribute('aria-label', pinBtn.title);
        pinBtn.innerHTML = STAR_SVG;
        pinBtn.onclick = (e) => {
          e.stopPropagation();
          pinnedIds = togglePinnedBoard(pinnedIds, it.value);
          writeStoredIds(PINNED_STORAGE_KEY, pinnedIds);
          renderGrid();
        };
        actions.appendChild(pinBtn);
        top.append(nameEl, actions);

        const meta = document.createElement('div');
        meta.className = 'bp-card-meta';
        const idText = shortBoardId(it.value);
        const chipLabel = it.chip ? `${it.chip}` : idText;
        const leftMeta = document.createElement('span');
        leftMeta.className = 'bp-card-chip';
        leftMeta.textContent = chipLabel === idText ? chipLabel : `${chipLabel} · ${idText}`;
        meta.appendChild(leftMeta);

        if (it.sub) {
          const badge = document.createElement('span');
          badge.className = 'bp-card-tag' + (it.sub.includes('测试') ? ' is-beta' : '');
          badge.textContent = it.sub;
          meta.appendChild(badge);
        }

        card.append(top, meta);
        card.onclick = (e) => {
          e.stopPropagation();
          selectBoard(it);
        };
        card.onmouseenter = () => {
          footFqbn.textContent = it.value;
        };
        grid.appendChild(card);
      }

      secEl.append(titleEl, grid);
      body.appendChild(secEl);
    }

    if (searchInput.value.trim()) {
      setActiveCardFocus(0);
    }
  };

  searchInput.oninput = () => renderGrid();

  panel.addEventListener('keydown', (e) => {
    if (e.isComposing) return;
    const cards = getAllCards();
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      ctrl.close();
      trigger.focus();
      return;
    }
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setActiveCardFocus(focusIndex < 0 ? 0 : focusIndex + 1);
      return;
    }
    if (e.key === 'ArrowUp') {
      e.preventDefault();
      if (focusIndex <= 0) {
        focusIndex = -1;
        cards.forEach((c) => c.classList.remove('is-kbd'));
        searchInput.focus();
      } else {
        setActiveCardFocus(focusIndex - 1);
      }
      return;
    }
    if (e.key === 'Enter' && cards.length > 0) {
      e.preventDefault();
      const target = cards[focusIndex >= 0 ? focusIndex : 0];
      target?.click();
    }
  });

  backdrop.addEventListener('click', (e) => {
    if (e.target === backdrop) {
      e.stopPropagation();
      ctrl.close();
    }
  });
  panel.addEventListener('click', (e) => e.stopPropagation());
  closeBtn.onclick = (e) => {
    e.stopPropagation();
    ctrl.close();
    trigger.focus();
  };

  const ctrl = {
    trigger,
    menu: backdrop,
    open() {
      onBeforeOpen?.(ctrl);
      isOpen = true;
      searchInput.value = '';
      renderFamilies();
      renderGrid();
      container.classList.add('open');
      trigger.setAttribute('aria-expanded', 'true');
      backdrop.classList.remove('hidden');
      // Scroll active board into view gently when not searching
      const selEl = body.querySelector('.bp-card.selected');
      if (selEl) selEl.scrollIntoView({ block: 'nearest' });
      if (window.innerWidth > 660) {
        requestAnimationFrame(() => searchInput.focus({ preventScroll: true }));
      }
    },
    close() {
      if (!isOpen) return;
      isOpen = false;
      container.classList.remove('open');
      trigger.setAttribute('aria-expanded', 'false');
      backdrop.classList.add('hidden');
      onClose?.(ctrl);
    },
    setItems(newItems, val) {
      items = Array.isArray(newItems) ? newItems : [];
      if (val !== undefined) currentValue = val;
      if (currentValue) {
        recentIds = recordRecentBoard(recentIds, currentValue, 4);
      }
      renderLabel();
      if (isOpen) {
        renderFamilies();
        renderGrid();
      }
    },
    setValue(val) {
      currentValue = val;
      if (val) {
        recentIds = recordRecentBoard(recentIds, val, 4);
        writeStoredIds(RECENT_STORAGE_KEY, recentIds);
      }
      renderLabel();
      if (isOpen) renderGrid();
    },
    getValue() {
      return currentValue;
    },
  };

  trigger.onclick = (e) => {
    e.stopPropagation();
    if (isOpen) ctrl.close();
    else ctrl.open();
  };

  // Global shortcut: Ctrl+Shift+B / Cmd+Shift+B opens the board picker quickly
  document.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && e.shiftKey && e.key.toLowerCase() === 'b') {
      e.preventDefault();
      if (isOpen) ctrl.close();
      else ctrl.open();
    }
  });

  renderLabel();
  return ctrl;
}
