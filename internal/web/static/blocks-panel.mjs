import { boardModules, keywords, matches, moduleFor } from './blocks-catalog.mjs?v=1';
import { icon } from './blocks-icons.mjs?v=1';
import { screenConflict } from './blocks-modules.mjs?v=1';
import { supportsPin, UNRESOLVED_PIN } from './blocks-boards.mjs?v=5';

const $ = id => document.getElementById(id);
const favoriteKey = 'ck.blockModules.favorites';
const categoryIcons = {
  '常用': 'star', '引脚': 'cpu', '运算': 'calculator',
  '输入/输出': 'cpu', '控制': 'repeat', '数学与逻辑': 'calculator', '文本': 'type',
  '变量': 'variable', '数组与声明': 'braces', '函数': 'square-function', '通信': 'radio',
  '传感器': 'thermometer', '执行器': 'cog', '显示与灯效': 'monitor', '存储': 'database', 'ESP32 物联网': 'wifi',
};
const element = (tag, className, value) => {
  const el = document.createElement(tag);
  if (className) el.className = className;
  if (value != null) el.textContent = value;
  return el;
};

// Keep the full board catalogue for search and the module picker.
export function classroomToolbox(full, modules, active) {
  const category = name => full.contents.find(c => c.name === name);
  const blocks = new Map(full.contents.flatMap(c => c.contents || []).map(item => [item.type, item]));
  const pick = types => types.split(' ').map(type => blocks.get(type)).filter(Boolean);
  return { kind: full.kind, contents: [
    { kind: 'category', name: '常用', colour: '#e89116',
      contents: pick('ck_loop ck_digital_write ck_delay controls_if controls_repeat_ext ck_digital_read ck_tone') },
    { ...category('控制'), contents: pick('ck_setup ck_loop ck_delay controls_if controls_repeat_ext controls_whileUntil controls_for controls_flow_statements') },
    { ...category('输入/输出'), name: '引脚', contents: pick('ck_digital_write ck_digital_read ck_analog_read ck_analog_write ck_pin_mode ck_tone ck_no_tone') },
    { ...category('数学与逻辑'), name: '运算', contents: pick('math_number math_arithmetic logic_compare logic_operation logic_negate logic_boolean ck_math_random ck_math_map') },
    { ...category('文本'), contents: pick('text ck_text_join ck_text_length ck_to_string ck_to_number') },
    category('变量'),
    ...modules.filter(m => active.has(m.id)).map(m => ({
      kind: 'category', name: m.name, colour: '#157ec3', contents: m.blocks,
    })),
  ] };
}

export function styleToolbox(host, modules) {
  for (const row of host.querySelectorAll('.blocklyToolboxCategory')) {
    const label = row.querySelector('.blocklyToolboxCategoryLabel')?.textContent;
    const slot = row.querySelector('.blocklyToolboxCategoryIcon');
    if (!slot) continue;
    row.title = label;
    row.style.setProperty('--category', row.style.borderLeftColor);
    slot.innerHTML = icon(categoryIcons[label] || modules.find(m => m.name === label)?.icon);
  }
}

export function setupBlockLibrary({ profile, templates, selectTemplate, showBlocks }) {
  const dialog = $('blockLibrary');
  const search = $('blQuery');
  let group, modules;
  let favorites = new Set();
  try {
    const saved = JSON.parse(localStorage.getItem(favoriteKey));
    if (Array.isArray(saved)) favorites = new Set(saved);
  } catch { /* Storage is optional. */ }

  function render() {
    const grid = $('blGrid');
    grid.replaceChildren();
    const list = modules.filter(m => (group === '全部' || group === m.group ||
      (group === '收藏' && favorites.has(m.id))) && matches(m.searchText, search.value));
    $('blSummary').textContent = `${list.length} 个模块 · ${list.reduce((n, m) => n + m.blocks.length, 0)} 块积木`;
    for (const btn of $('blFilters').children) btn.setAttribute('aria-pressed', String(btn.textContent === group));
    if (!list.length) {
      grid.append(element('div', 'bl-empty', group === '收藏' && !search.value ? '暂无收藏模块' : '当前板型没有匹配的模块'));
    }
    for (const m of list) {
      const row = element('div', 'bl-item');
      row.dataset.group = m.group;
      const pick = element('button', 'bl-pick');
      pick.title = `查看 ${m.name} 积木`;
      pick.innerHTML = icon(m.icon);
      const info = element('span');
      info.append(element('strong', '', m.name), element('small', '', m.label + ' · ' + m.bus));
      pick.append(info);
      pick.onclick = () => {
        dialog.close();
        showBlocks(m);
      };
      const star = element('button', 'bl-star');
      star.innerHTML = icon('star');
      const mark = () => {
        star.title = favorites.has(m.id) ? '取消收藏' : '收藏模块';
        star.setAttribute('aria-label', star.title + ' ' + m.name);
        star.setAttribute('aria-pressed', String(favorites.has(m.id)));
      };
      mark();
      star.onclick = () => {
        if (favorites.has(m.id)) favorites.delete(m.id);
        else favorites.add(m.id);
        try { localStorage.setItem(favoriteKey, JSON.stringify([...favorites])); } catch { /* Session only. */ }
        if (group === '收藏') render();
        else mark();
      };
      row.append(pick, star);
      const example = templates.find(t => m.blocks.some(b => 'lab_' + b.type === t.id));
      if (example) {
        const open = element('button', 'bl-example', '范例');
        open.title = '新建项目 · ' + example.name;
        open.setAttribute('aria-label', open.title);
        open.onclick = () => { dialog.close(); selectTemplate(example.id); };
        row.append(open);
      }
      grid.append(row);
    }
  }

  $('blockLibraryBtn').disabled = false;
  $('blockLibraryBtn').onclick = () => {
    const board = profile();
    group = '全部';
    search.value = '';
    $('blBoard').textContent = board.label;
    $('blBoard').title = board.i2cHint;
    $('blFilters').replaceChildren();
    for (const category of new Set(['全部', '收藏', ...modules.map(m => m.group)])) {
      const btn = element('button', '', category);
      btn.onclick = () => { group = category; render(); };
      $('blFilters').append(btn);
    }
    render();
    dialog.showModal();
    search.focus();
  };
  $('blRequest').onclick = () => {
    dialog.close();
    $('openLibReqBtn').click();
  };
  $('blClose').onclick = () => dialog.close();
  search.oninput = render;
  search.onkeydown = e => {
    if (e.key !== 'Enter' || e.isComposing) return;
    e.preventDefault();
    $('blGrid').querySelector('.bl-pick')?.click();
  };
  return toolbox => {
    const board = profile();
    modules = boardModules(toolbox).map(m => ({ ...m, searchText: keywords(m, board) }));
    return modules;
  };
}

const directions = {
  input: '输入', output: '输出', pullup: '上拉输入', pwm: 'PWM', analog: '模拟输入', digital: '数字引脚',
};

export function setupDevicePanel({ workspace, openPreview }) {
  const devices = $('blockDevices');
  const check = $('blockCheck');
  let data;
  function display(hardware) {
    devices.hidden = !hardware;
    $('blocksCodePreview').hidden = hardware;
    $('blocksCopyCodeBtn').hidden = hardware;
    $('panelCode').setAttribute('aria-pressed', String(!hardware));
    $('panelDevices').setAttribute('aria-pressed', String(hardware));
    if (hardware) render();
    $('blocksCodeToggleBtn').setAttribute('aria-pressed', String(!hardware));
    $('blocksCodeToggleBtn').classList.toggle('is-active', !hardware);
  }
  function render() {
    if (!data) return;
    const { pins, headers, bus, board, issue } = data;
    devices.replaceChildren();
    const section = label => devices.append(element('h3', '', label));
    const locate = (block, name, detail, conflict = false) => {
      const row = element('button', conflict ? 'wire-row invalid' : 'wire-row');
      row.title = '定位积木';
      row.append(element('strong', '', name), element('span', '', detail));
      row.onclick = () => {
        if (workspace.getBlockById(block.id)) {
          workspace.getToolbox()?.clearSelection();
          workspace.getFlyout()?.hide();
          workspace.centerOnBlock(block.id);
          block.select();
        }
      };
      devices.append(row);
    };
    section('引脚 · ' + board.label);
    for (const pin of pins.values()) {
      const value = pin.value === UNRESOLVED_PIN ? '待选择' :
        /^\d+$/.test(pin.value) ? (board.isEsp32 ? 'GPIO ' : 'D') + pin.value : pin.value;
      locate(pin.block, value, (pin.invalid ? '不兼容 · ' : '') + pin.label, pin.invalid);
    }
    if (bus.size) {
      section('I2C · ' + board.i2cHint);
      if (issue) devices.append(element('p', 'wire-error', issue));
      for (const { name, addr, block } of bus.values()) locate(block, name, addr || '默认地址', !!issue && isScreen(block));
    }
    if (!pins.size && !bus.size) devices.append(element('span', '', '无显式引脚'));
    section('依赖库 · ' + headers.length);
    for (const h of headers) devices.append(element('code', '', h));
    if (!headers.length) devices.append(element('span', '', '仅开发板核心'));
  }
  check.disabled = false;
  check.onclick = () => { openPreview(true); display(true); };
  $('blocksCodeToggleBtn').onclick = () => {
    const showingCode = devices.hidden && !$('blocksCodePane').classList.contains('is-collapsed');
    display(false);
    openPreview(!showingCode);
  };
  $('panelCode').onclick = () => display(false);
  $('panelDevices').onclick = () => display(true);
  return (code, board, fqbn) => {
    const blocks = workspace.getAllBlocks(false).filter(b => !b.isShadow() && b.isEnabled());
    const headers = [...new Set(Array.from(code.matchAll(/^#include\s+[<"]([^>"]+)[>"]/gm), m => m[1]))];
    const pins = new Map(), bus = new Map();
    const issue = screenConflict(blocks);
    let invalid = false;
    for (const block of blocks) {
      const m = moduleFor(block.type);
      if (m?.bus === 'I2C') {
        const addr = block.getFieldValue('ADDR');
        const name = isScreen(block) ? block.getFieldValue('DRIVER') || block.getFieldValue('MODEL') || m.name : m.name;
        const key = addr ? [m.id, name, addr].join(':') : m.id;
        if (!bus.has(key)) bus.set(key, { name, addr, block });
      }
      for (const input of block.inputList) {
        for (const field of input.fieldRow) {
          if (!field.pinKind) continue;
          const value = field.getValue();
          const kind = field.resolveKind();
          const conflict = !supportsPin(fqbn, kind, value);
          const label = [m?.name, field.name === 'PIN' ? '' : field.name, directions[kind] || kind].filter(Boolean).join(' · ');
          if (!pins.has(value + label)) pins.set(value + label, { value, label, block, invalid: conflict });
          invalid ||= conflict;
        }
      }
    }
    // Commands without an address refer to the corresponding initialization block.
    for (const { block, addr } of bus.values()) if (addr) bus.delete(moduleFor(block.type).id);
    data = { pins, headers, board, bus, issue };
    check.classList.toggle('invalid', invalid || !!issue);
    const count = new Set([...pins.values()].map(p => p.value)).size;
    check.querySelector('span').textContent = invalid ? '引脚冲突 · 定位' : issue ? '屏幕冲突 · 定位' :
      '查看接线';
    check.title = count + ' 个引脚，' + headers.length + ' 个库';
    $('blockCount').textContent = blocks.length + ' 块积木';
    if (!devices.hidden) render();
  };
}

function isScreen(block) {
  return block.type === 'ck_u8x8_line' || block.type.startsWith('ck_oled_');
}
