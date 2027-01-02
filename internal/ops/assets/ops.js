import {
  PALETTE, TRAFFIC_COLORS, esc, fmtNum, fmtBytes, fmtSec, fmtMS, sparklineHTML,
  renderLineChart, renderBarChart, renderProportionBar, renderHBarList, renderDonutChart, renderDataTable,
} from './charts.js?v=5';

const VIEW_TITLES = {
  overview: '经营总览',
  builds: '编译与 AI 审计',
  growth: '用户增长与留存',
  sources: '流量来源与推广',
  devices: '用户设备画像',
  boards: '开发板分析',
  libraries: '库生态与缺失库',
  funnel: '产品转化漏斗',
  feedback: '问卷与需求中心',
  commercial: '商业分析中心',
  sysops: '系统运维中心',
};

const PRESET_LABELS = {
  today: '今日',
  yesterday: '昨日',
  '7d': '近 7 天',
  '30d': '近 30 天',
  '90d': '近 90 天',
  ytd: '今年以来',
  all: '全部历史',
  custom: '自定义区间',
};

// Plain-Chinese jargon & metric explanations rendered in smart floating tooltips (?)
const TERMS = {
  uv: {
    title: '去重访客数 (UV)',
    desc: '所选北京时间区间内去重后的浏览器匿名标识（acbe_vid）数量。跨多天按唯一 ID 精确去重，绝不把每天的 UV 简单相加。',
    hint: '同一人换浏览器或清缓存会记为新访客，适合看趋势，不等同实名自然人数。',
  },
  pv: {
    title: '页面访问量 (PV)',
    desc: '网页被打开或刷新的总次数。如果 PV 明显大于 UV，说明用户反复打开页面或在多标签页使用。',
  },
  new_returning: {
    title: '新访客 / 回访老用户',
    desc: '单日视图：历史来过的老用户重复打开只计入「回访老用户」与 PV，绝不计入「新访客」。多日视图：区间前已来过或跨多天回来使用的老用户均归入「回访老用户」，仅单日首访者计入「新访客」。',
    hint: '两者互斥相加等于区间去重 UV；已开启 Cookie + localStorage 双重防丢失恢复，老用户清 Cookie 也不易被误当新访客。',
  },
  builds: {
    title: '权威编译次数',
    desc: '以 PostgreSQL 后端真实记录的编译任务为准（前端断网或拦截埋点也不会漏记），并且已按顶部流量筛选排除测试流量。',
  },
  success_rate: {
    title: '编译成功率',
    desc: '编译成功次数 ÷ (成功 + 失败次数)。不包含用户主动取消的任务。',
    hint: '成功率偏低时，可去「库生态与缺失库」查看是缺库、选错板卡还是用户代码语法错误。',
  },
  downloads: {
    title: '固件下载次数',
    desc: '后端 API 实际返回 200 且通过 SHA-256 校验的固件下载交付次数，不是前端点按钮次数。',
  },
  flashes: {
    title: '真机烧录成功次数',
    desc: '用户通过浏览器 WebSerial（电脑）或 WebUSB OTG（安卓）真实写入开发板并收到烧录完成回执的次数。',
  },
  p50: {
    title: '中位耗时 (P50)',
    desc: '把所有编译按耗时从小到大排，正中间那一条的耗时——代表「一半用户都比这个时间更快」。',
  },
  p95: {
    title: '95 分位耗时 (P95)',
    desc: '95% 的编译都在该时间内完成，只有最慢的 5% 超过它。它最贴近用户实际体感到的「慢不慢」。',
    hint: '跨多日基于原始明细精确重算，绝不对每日 P95 简单取平均。',
  },
  p99: {
    title: '99 分位长尾耗时 (P99)',
    desc: '最慢 1% 的极端情况（如首次冷编 220 个源码文件的超重库或并发排队高峰）。',
  },
  cache_hit: {
    title: '成品缓存秒出 (Cache Hit)',
    desc: '当代码、开发板、Core 版本和选项与历史编译完全一致时，直接复验并秒出已编译固件，通常 0.1 秒内完成，零 CPU 消耗。',
  },
  split_link: {
    title: '分体加速 (Split-Link)',
    desc: 'CK 引擎的核心加速技术：提前把庞大的 ESP32 底层运行时链接成底座，用户每次只需链接自己的小段代码再拼接，把 20~30s 压缩到 1~4s。',
    hint: '目前默认对 QEMU 实测通过的 ESP32 / C3 / C5 开启，遇到不支持的段会自动回退标准全链接。',
  },
  link_mode: {
    title: '编译加速路径说明',
    desc: '共三种路径：① 缓存秒出（最快，免编译）；② 分体加速 Split-Link（仅链接用户代码，极速）；③ 标准全链接（官方完整链接器兜底，保证 100% 兼容）。',
  },
  pch: {
    title: 'PCH 预编译头 (Precompiled Header)',
    desc: '提前把 Arduino.h、WiFi、Adafruit_GFX、U8g2 等超大头文件解析成二进制快照，省去每次编译重新解析数万行头文件的时间。',
    hint: 'dyn: 开头代表按热门重库动态命中的专属预编译头。',
  },
  no_cache: {
    title: '强制重编 (no_cache)',
    desc: '本次编译主动跳过成品缓存，强制走完整编译流程（IDE 中打开「重编」开关或脚本传参触发）。',
    hint: '普通用户也可能测速点重编，因此后台不会仅凭 no_cache 判定为测试流量。',
  },
  stage_timing: {
    title: '三段式耗时条（排队 / 编译 / 交付）',
    desc: '橙色 = 排队与等待编译槽位；青色 = 纯编译+链接耗时；蓝色 = 打包校验与上传交付。一眼看出慢在排队还是慢在编译。',
  },
  traffic_external: {
    title: '真实外部用户 (external)',
    desc: '普通开发者正常访问并编译的流量。经营总览默认只看这一项，避免把你自己或 AI 的测试当成真实用户增长。',
  },
  traffic_ai: {
    title: 'AI 测试流量 (ai_test)',
    desc: '由 AI 代理（Antigravity / Codex / Claude 等）通过专用签名链接、X-ACBE-Traffic-Token 或 AI 特征 UA 发起的测试。',
    hint: '若某次 AI 忘了带凭证，可在「访客与 AI 会话溯源」中一键整批改标纠偏。',
  },
  traffic_auto: {
    title: '自动化回归与压测 (automated_test)',
    desc: 'Playwright/Puppeteer 无头浏览器、CI 回归脚本、curl / Python 客户端或带签名 Token 的并发压测流量。',
  },
  test_compute: {
    title: '测试与内测算力占比',
    desc: 'AI 测试 + 自动化压测 + 管理员内测 + 缓存预热消耗的编译总秒数 ÷ 全站编译总秒数，帮你评估测试占了多少服务器资源。',
  },
  behavior_hint: {
    title: '行为画像提示（辅助参考）',
    desc: '系统根据「有无页面浏览 PV、是否高频强制重编、有无真机烧录/下载」给出提示，帮你快速发现漏标为普通用户的 AI 或脚本。',
    hint: '此提示仅作参考，不会偷偷修改你的统计分类，由你决定是否一键改标。',
  },
  dau_mau: {
    title: 'DAU / WAU / MAU 与粘性',
    desc: 'DAU = 日活跃访客，WAU = 近 7 日去重活跃，MAU = 近 30 日去重活跃。粘性 = DAU ÷ MAU，衡量用户回来的频率。',
    hint: '工具类产品粘性达到 10%~20% 说明开始形成日常复购习惯。',
  },
  cohort: {
    title: '首访留存队列 (Cohort 矩阵)',
    desc: '把同一天第一次来的新访客编成一组，看他们在次日 (D+1)、7 日后 (D+7)、30 日后 (D+30) 是否回来使用。',
    hint: '还没到对应天数的格子明确显示「未满期」，绝不显示为 0%。',
  },
  churn: {
    title: '7 日滚动流失率',
    desc: '在前一个 7 天活跃过的访客里，有多少比例在最近 7 天没有再回来。数值越低越好。',
  },
  utm: {
    title: 'UTM 推广追踪参数',
    desc: '附在网址后的追踪标签（如 ?utm_source=xianyu&utm_campaign=esp32），把不同链接发到闲鱼、B站、微信群后，后台即可自动统计哪个渠道真正带来了编译用户。',
  },
  webserial: {
    title: 'WebSerial（电脑网页直连串口）',
    desc: '桌面 Chrome / Edge 内置的浏览器串口接口，插上 USB 线即可直接在网页烧录 ESP32 / Arduino 并查看串口监视器，免装驱动软件。',
  },
  webusb: {
    title: 'WebUSB（安卓 OTG 网页直连）',
    desc: '允许安卓 Chrome 通过 OTG 数据线直接与 CH340 / CP2102 / CDC 芯片通信，实现手机/平板免安装 App 烧录。iOS Safari 暂不支持。',
  },
  unique_builds: {
    title: '防误判三维度（用户 / 指纹 / 总失败）',
    desc: '若 1 个用户反复编译同一份出错代码 30 次：总失败 = 30，但「独立用户 = 1」「独立构建指纹 = 1」。按独立用户排序能避免单个误操作误导缺库决策。',
  },
  demand_score: {
    title: '需求透明排序公式',
    desc: '得分 = 受影响用户×3 + 提及票数×2 + 商业价值(1-5)×4 − 开发成本(1-5)×1.5。所有权重完全透明，帮你决定先做什么功能最划算。',
  },
  commercial_sim: {
    title: '商业测算边界说明',
    desc: '未接支付系统前，真实实收恒定为 ¥0.00。模拟器严格区分为「假设推演」，用于倒推实现月入 ¥3,000+ 所需的 MAU 和付费率目标。',
  },
  slot: {
    title: '动态编译槽位 (Slot)',
    desc: '服务器同时并行执行的编译进程上限。4C4G 宿主机根据实时剩余内存与负载动态调节（通常 2~4 槽位），防止高并发时 OOM 宕机。',
  },
  shm: {
    title: '内存盘 (/dev/shm)',
    desc: '放在物理内存中的高速临时工作目录，用来存放编译中间 .o 文件以减少磁盘 IO。使用过高时会自动清理。',
  },
  gc: {
    title: '自动回收 (GC) 与数据持久保留',
    desc: '源码、固件与临时缓存按策略自动清理以防 39GB 磁盘写满；所有去标识化后的运营汇总与编译指标独立持久保存在 PostgreSQL，绝不随 GC 丢失。',
  },
};

function tip(key) {
  const t = TERMS[key];
  if (!t) return '';
  return `<button type="button" class="tip-trigger" data-tip="${esc(key)}" aria-label="${esc(t.title)}">?</button>`;
}

const TRAFFIC_STYLE = {
  external: { cls: 'tag-accent', name: '真实用户' },
  ai_test: { cls: 'tag-purple', name: 'AI 测试' },
  automated_test: { cls: 'tag-blue', name: '自动化/压测' },
  admin_internal: { cls: 'tag-amber', name: '管理员内测' },
  warmup: { cls: 'tag-cyan', name: '缓存预热' },
  bot: { cls: 'tag-red', name: '爬虫/扫描' },
  health_check: { cls: '', name: '健康检查' },
  historical_uncertain: { cls: '', name: '历史存量' },
};

function trafficBadge(tc, customLabel = '') {
  const st = TRAFFIC_STYLE[tc] || { cls: '', name: tc || '未知' };
  const label = customLabel || st.name;
  return `<span class="tag ${st.cls}"><span class="tag-dot"></span>${esc(label)}</span>`;
}

const RECLASSIFY_OPTIONS = [
  { val: 'external', label: '真实外部用户' },
  { val: 'ai_test', label: 'AI 测试流量' },
  { val: 'automated_test', label: '自动化回归 / 压测' },
  { val: 'admin_internal', label: '管理员人工内测' },
  { val: 'warmup', label: '系统缓存预热' },
  { val: 'bot', label: '爬虫 / 扫描' },
];

const state = {
  view: 'overview',
  renderedView: '',
  preset: '30d',
  start: '',
  end: '',
  compare: 'previous',
  traffic: 'external',
  user: 'admin',
  origin: window.location.origin,
  internalMarker: false,
  definitions: [],
  // Sub-tabs & view-local filters
  buildTab: 'log',
  buildFilter: { classFilter: '', status: 'all', board: 'all', noCache: false, q: '' },
  lastTokenRes: null,
  libTab: 'diag',
  reqStatus: 'all',
  reqQuery: '',
  fbTab: 'demands',
  showNewDemand: false,
  showUtmForm: false,
  surveyStatus: 'all',
  demandStatus: 'all',
  feedbackQuery: '',
  sysTab: 'perf',
};

const $ = (id) => document.getElementById(id);

function showToast(msg) {
  const el = $('toast');
  if (!el) return;
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(el._tm);
  el._tm = setTimeout(() => el.classList.remove('show'), 2800);
}

function copyText(txt, okMsg = '已复制到剪贴板') {
  if (!txt) return;
  if (navigator.clipboard?.writeText) {
    navigator.clipboard.writeText(txt).then(() => showToast(okMsg)).catch(() => fallbackCopy(txt, okMsg));
  } else {
    fallbackCopy(txt, okMsg);
  }
}

function fallbackCopy(txt, okMsg) {
  const ta = document.createElement('textarea');
  ta.value = txt;
  ta.style.position = 'fixed';
  ta.style.opacity = '0';
  document.body.appendChild(ta);
  ta.select();
  try { document.execCommand('copy'); showToast(okMsg); } catch { showToast('复制失败，请手动选中复制'); }
  document.body.removeChild(ta);
}

// ==================== Smooth Motion, Cache & In-Place Update Engine ====================
const prefersReducedMotion = () => Boolean(window.matchMedia?.('(prefers-reduced-motion: reduce)').matches);

function setOverlayOpen(el, open) {
  if (!el) return;
  el.classList.toggle('is-open', Boolean(open));
  el.setAttribute('aria-hidden', open ? 'false' : 'true');
}

const API_CACHE_TTL_MS = 15000;
const API_CACHE_MAX = 40;
const apiCache = new Map();
let viewLoadSeq = 0;
let viewAbortCtrl = null;
let activeLoadForceRefresh = false;
let loadDoneTimer = null;
let kpiRafIds = [];

function makeAbortError() {
  const e = new Error('aborted');
  e.name = 'AbortError';
  return e;
}

function isAbortError(err) {
  return Boolean(err && (err.name === 'AbortError' || err.message === 'aborted'));
}

function startLoadIndicator() {
  const bar = $('opsLoadBar');
  const btn = $('refreshBtn');
  clearTimeout(loadDoneTimer);
  if (bar) {
    bar.classList.remove('is-done');
    bar.classList.add('is-active');
  }
  if (btn) btn.classList.add('is-spinning');
}

function finishLoadIndicator() {
  const bar = $('opsLoadBar');
  const btn = $('refreshBtn');
  if (btn) btn.classList.remove('is-spinning');
  if (bar) {
    bar.classList.remove('is-active');
    bar.classList.add('is-done');
    clearTimeout(loadDoneTimer);
    loadDoneTimer = setTimeout(() => bar.classList.remove('is-done'), 420);
  }
}

function syncSlidingThumb(groupEl, activeSel, thumbClass, instant = false) {
  if (!groupEl) return;
  const active = groupEl.querySelector(activeSel);
  if (!active || groupEl.offsetWidth === 0 || active.offsetWidth === 0) return;

  let thumb = groupEl.querySelector(`:scope > .${thumbClass}`);
  if (!thumb) {
    thumb = document.createElement('span');
    thumb.className = thumbClass;
    thumb.setAttribute('aria-hidden', 'true');
    groupEl.prepend(thumb);
  }

  const firstPaint = !groupEl.classList.contains('has-thumb');
  if (instant || firstPaint) groupEl.classList.add('no-anim');

  const left = active.offsetLeft;
  const width = active.offsetWidth;
  thumb.style.transform = `translate3d(${left}px, 0, 0)`;
  thumb.style.width = `${width}px`;
  groupEl.classList.add('has-thumb');

  if (instant || firstPaint) {
    requestAnimationFrame(() => groupEl.classList.remove('no-anim'));
  }
}

function syncAllSubtabs(root, instant = false) {
  if (!root) return;
  root.querySelectorAll('.subtabs').forEach((el) => {
    syncSlidingThumb(el, '.subtab-btn.active', 'subtab-thumb', instant);
  });
}

function animateSubtabHost(host) {
  if (!host || prefersReducedMotion()) return;
  host.classList.remove('subtab-enter');
  void host.offsetWidth;
  host.classList.add('subtab-enter');
}

function skeletonHTML() {
  return `<div class="skel-shell" aria-label="正在加载运营数据">
    <div class="skel-strip"></div>
    <div class="kpi-grid">
      <div class="skel-kpi"><div class="skel-line w-45"></div><div class="skel-line h-lg w-60"></div><div class="skel-line w-75"></div></div>
      <div class="skel-kpi"><div class="skel-line w-45"></div><div class="skel-line h-lg w-55"></div><div class="skel-line w-70"></div></div>
      <div class="skel-kpi"><div class="skel-line w-50"></div><div class="skel-line h-lg w-65"></div><div class="skel-line w-75"></div></div>
      <div class="skel-kpi"><div class="skel-line w-40"></div><div class="skel-line h-lg w-50"></div><div class="skel-line w-65"></div></div>
    </div>
    <div class="grid-2">
      <div class="skel-card"><div class="skel-line w-35"></div><div class="skel-chart"></div></div>
      <div class="skel-card"><div class="skel-line w-35"></div><div class="skel-chart"></div></div>
    </div>
  </div>`;
}

function kpiCardKey(card, idx) {
  const lblEl = card.querySelector('.kpi-label-l') || card.querySelector('.kpi-label');
  const raw = (lblEl?.textContent || '').replace(/\?/g, '').replace(/\s+/g, ' ').trim();
  return raw || `kpi_${idx}`;
}

function parseKpiValNodes(valEl) {
  const walker = document.createTreeWalker(valEl, NodeFilter.SHOW_TEXT);
  const nodes = [];
  const nums = [];
  let skeleton = '';
  let node;
  while ((node = walker.nextNode())) {
    const text = node.nodeValue || '';
    const isFixedScale = /^\s*\/\s*5\s*$/.test(text);
    const parts = [];
    const re = /-?\d[\d,]*(?:\.\d+)?/g;
    let lastIdx = 0;
    let m;
    while ((m = re.exec(text))) {
      if (m.index > lastIdx) {
        const lit = text.slice(lastIdx, m.index);
        parts.push({ type: 'text', text: lit });
        skeleton += lit;
      }
      const rawNum = m[0];
      const cleaned = rawNum.replace(/,/g, '');
      const val = Number(cleaned);
      const dotIdx = cleaned.indexOf('.');
      const decimals = dotIdx >= 0 ? cleaned.length - dotIdx - 1 : 0;
      const useCommas = rawNum.includes(',') || (decimals === 0 && Math.abs(val) >= 1000);
      parts.push({
        type: 'num',
        index: nums.length,
        value: val,
        decimals,
        useCommas,
        skipInitial: isFixedScale,
      });
      nums.push(val);
      skeleton += '#';
      lastIdx = m.index + rawNum.length;
    }
    if (lastIdx < text.length) {
      const tail = text.slice(lastIdx);
      parts.push({ type: 'text', text: tail });
      skeleton += tail;
    }
    nodes.push({ node, parts });
  }
  return { nodes, nums, skeleton: skeleton.replace(/\s+/g, ' ').trim() };
}

function formatTweenNum(val, decimals, useCommas) {
  if (decimals > 0) {
    const fixed = val.toFixed(decimals);
    if (!useCommas) return fixed;
    const [intPart, fracPart] = fixed.split('.');
    return `${Number(intPart).toLocaleString('zh-CN')}.${fracPart}`;
  }
  const rounded = Math.round(val);
  return useCommas ? rounded.toLocaleString('zh-CN') : String(rounded);
}

function cancelKpiTweens() {
  for (const id of kpiRafIds) cancelAnimationFrame(id);
  kpiRafIds = [];
}

function snapshotKpis(root) {
  const map = new Map();
  if (!root) return map;
  const seen = new Map();
  root.querySelectorAll('.kpi-card').forEach((card, idx) => {
    const valEl = card.querySelector('.kpi-val');
    if (!valEl) return;
    const baseKey = kpiCardKey(card, idx);
    const n = (seen.get(baseKey) || 0) + 1;
    seen.set(baseKey, n);
    const key = n > 1 ? `${baseKey}#${n}` : baseKey;
    const parsed = parseKpiValNodes(valEl);
    map.set(key, { nums: parsed.nums, skeleton: parsed.skeleton });
  });
  return map;
}

function animateKpis(root, prevMap, isSameView) {
  cancelKpiTweens();
  if (!root || prefersReducedMotion()) return;

  const jobs = [];
  const seen = new Map();

  root.querySelectorAll('.kpi-card').forEach((card, idx) => {
    const valEl = card.querySelector('.kpi-val');
    if (!valEl) return;
    const baseKey = kpiCardKey(card, idx);
    const n = (seen.get(baseKey) || 0) + 1;
    seen.set(baseKey, n);
    const key = n > 1 ? `${baseKey}#${n}` : baseKey;
    const next = parseKpiValNodes(valEl);
    const prev = isSameView && prevMap ? prevMap.get(key) : null;

    if (isSameView && prev) {
      if (prev.skeleton === next.skeleton && prev.nums.length === next.nums.length && next.nums.length > 0) {
        const changed = next.nums.some((v, i) => Number.isFinite(v) && Number.isFinite(prev.nums[i]) && v !== prev.nums[i]);
        if (changed) {
          card.classList.add('kpi-changed');
          jobs.push({ nodes: next.nodes, froms: prev.nums, tos: next.nums });
        }
      } else if (prev.skeleton !== next.skeleton) {
        card.classList.add('kpi-changed');
        valEl.classList.add('kpi-val-swap');
      }
      return;
    }

    if (!isSameView && next.nums.length > 0) {
      const froms = next.nums.map((v, i) => {
        const part = next.nodes.flatMap((x) => x.parts).find((p) => p.type === 'num' && p.index === i);
        if (part?.skipInitial || !Number.isFinite(v) || v === 0) return v;
        return 0;
      });
      if (froms.some((fv, i) => fv !== next.nums[i])) {
        jobs.push({ nodes: next.nodes, froms, tos: next.nums });
      }
    }
  });

  if (!jobs.length) return;

  const writeFrame = (progress) => {
    for (const job of jobs) {
      for (const { node, parts } of job.nodes) {
        let out = '';
        for (const p of parts) {
          if (p.type === 'text') {
            out += p.text;
          } else {
            const from = job.froms[p.index];
            const to = job.tos[p.index];
            const cur = progress >= 1 ? to : from + (to - from) * progress;
            out += formatTweenNum(cur, p.decimals, p.useCommas);
          }
        }
        node.nodeValue = out;
      }
    }
  };

  // Paint initial frame synchronously before next paint so there is zero snap/flicker
  writeFrame(0);
  const duration = isSameView ? 380 : 420;
  const start = performance.now();

  const tick = (now) => {
    const raw = Math.min(1, (now - start) / duration);
    const eased = raw >= 1 ? 1 : 1 - Math.pow(2, -10 * raw);
    writeFrame(eased);
    if (raw < 1) {
      kpiRafIds.push(requestAnimationFrame(tick));
    } else {
      kpiRafIds = [];
    }
  };
  kpiRafIds.push(requestAnimationFrame(tick));
}

// ==================== Floating Smart Tooltip Controller ====================
function initTooltips() {
  const tipEl = $('opsTip');
  if (!tipEl) return;
  let activeBtn = null;

  const show = (btn) => {
    const key = btn.dataset.tip;
    const item = TERMS[key];
    if (!item) return;
    activeBtn = btn;
    tipEl.innerHTML = `<div class="ops-tip-title">${esc(item.title)}</div><div>${esc(item.desc)}</div>` +
      (item.hint ? `<div class="ops-tip-hint">${esc(item.hint)}</div>` : '');
    const tw = tipEl.offsetWidth || 290;
    const th = tipEl.offsetHeight || 90;
    const rect = btn.getBoundingClientRect();
    let left = rect.left + rect.width / 2 - tw / 2;
    left = Math.max(10, Math.min(window.innerWidth - tw - 10, left));
    let top = rect.bottom + 8;
    if (top + th > window.innerHeight - 10) {
      top = Math.max(10, rect.top - th - 8);
    }
    tipEl.style.left = `${left}px`;
    tipEl.style.top = `${top}px`;
    setOverlayOpen(tipEl, true);
  };

  const hide = () => {
    activeBtn = null;
    setOverlayOpen(tipEl, false);
  };

  document.addEventListener('mouseover', (e) => {
    const btn = e.target.closest?.('.tip-trigger');
    if (btn) show(btn);
  });
  document.addEventListener('mouseout', (e) => {
    if (activeBtn && e.target.closest?.('.tip-trigger') === activeBtn) hide();
  });
  document.addEventListener('focusin', (e) => {
    const btn = e.target.closest?.('.tip-trigger');
    if (btn) show(btn);
  });
  document.addEventListener('focusout', (e) => {
    if (activeBtn && e.target.closest?.('.tip-trigger') === activeBtn) hide();
  });
  document.addEventListener('click', (e) => {
    const btn = e.target.closest?.('.tip-trigger');
    if (btn) {
      e.preventDefault();
      e.stopPropagation();
      if (activeBtn === btn && tipEl.classList.contains('is-open')) hide();
      else show(btn);
    } else if (tipEl.classList.contains('is-open')) {
      hide();
    }
  });
  window.addEventListener('scroll', hide, true);
}

// ==================== API & Common Helpers ====================
function buildQuery(extra = {}) {
  const p = new URLSearchParams();
  p.set('preset', state.preset);
  if (state.preset === 'custom' && state.start && state.end) {
    p.set('start', state.start);
    p.set('end', state.end);
  }
  p.set('compare', state.compare);
  p.set('traffic', state.traffic);
  for (const [k, v] of Object.entries(extra)) {
    if (v !== undefined && v !== null && v !== '') p.set(k, String(v));
  }
  return p.toString();
}

async function apiGet(path, extra = {}) {
  const isViewCall = path !== 'drilldown' && path !== 'bootstrap';
  const force = isViewCall && (activeLoadForceRefresh || extra.refresh === '1');
  const signal = isViewCall ? viewAbortCtrl?.signal : undefined;
  const qs = buildQuery(extra);
  const cacheable = isViewCall && path !== 'sysops';
  const cacheKey = `${path}?${qs}`;

  if (cacheable && !force) {
    const hit = apiCache.get(cacheKey);
    if (hit && Date.now() - hit.ts < API_CACHE_TTL_MS) {
      if (signal?.aborted) throw makeAbortError();
      return hit.data;
    }
  }

  let res;
  try {
    res = await fetch(`/ops/api/${path}${qs ? '?' + qs : ''}`, { credentials: 'same-origin', signal });
  } catch (err) {
    if (isAbortError(err) || signal?.aborted) throw makeAbortError();
    throw err;
  }
  if (signal?.aborted) throw makeAbortError();
  if (res.status === 401) {
    window.location.href = '/ops/login';
    throw new Error('登录已失效');
  }
  const data = await res.json().catch(() => ({}));
  if (signal?.aborted) throw makeAbortError();
  if (!res.ok) throw new Error(data.error || `请求失败 (${res.status})`);

  if (cacheable) {
    if (apiCache.size >= API_CACHE_MAX) {
      const oldest = apiCache.keys().next().value;
      if (oldest !== undefined) apiCache.delete(oldest);
    }
    apiCache.set(cacheKey, { ts: Date.now(), data });
  }
  return data;
}

async function apiPost(path, payload) {
  const res = await fetch(`/ops/api/${path}`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(payload),
  });
  if (res.status === 401) {
    window.location.href = '/ops/login';
    throw new Error('登录已失效');
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `保存失败 (${res.status})`);
  apiCache.clear();
  return data;
}

function renderDelta(delta, suffix = '', invertGood = false, zeroBaseHint = '') {
  if (!delta) return zeroBaseHint ? `<span class="soft">${zeroBaseHint}</span>` : '';
  if (delta.change_pct === null || delta.change_pct === undefined) {
    if (zeroBaseHint) return `<span class="soft">${zeroBaseHint}</span>`;
    if (delta.current > 0 && delta.previous === 0) {
      return `<span class="soft">较上期 +${fmtNum(delta.current)}${esc(suffix)}</span>`;
    }
    return `<span class="soft">无对比基期</span>`;
  }
  const pct = Number(delta.change_pct);
  let cls = 'delta-flat';
  if (pct > 0) cls = invertGood ? 'delta-down' : 'delta-up';
  if (pct < 0) cls = invertGood ? 'delta-up' : 'delta-down';
  const sign = pct > 0 ? '+' : '';
  return `<span class="delta-pill ${cls}">${sign}${pct.toFixed(1)}%</span><span class="soft">基期 ${fmtNum(delta.previous)}${esc(suffix)}</span>`;
}

function openDrawer(title, html) {
  $('drawerTitle').textContent = title;
  $('drawerBody').innerHTML = html;
  setOverlayOpen($('drawerBackdrop'), true);
  setOverlayOpen($('sideDrawer'), true);
}

function closeDrawer() {
  setOverlayOpen($('drawerBackdrop'), false);
  setOverlayOpen($('sideDrawer'), false);
}

function jumpToBuildsAudit(classFilter = '') {
  state.view = 'builds';
  state.buildTab = 'log';
  state.buildFilter.classFilter = classFilter;
  window.location.hash = 'builds';
  loadCurrentView();
}

function updateTopbarMeta(rangeObj = null) {
  const chip = $('rangeChip');
  if (chip) {
    const nextText = (rangeObj?.start_day && rangeObj?.end_day)
      ? (rangeObj.start_day === rangeObj.end_day
        ? rangeObj.start_day
        : `${rangeObj.start_day.slice(5)} ~ ${rangeObj.end_day.slice(5)}`)
      : (PRESET_LABELS[state.preset] || state.preset);
    if (chip.textContent !== nextText) {
      chip.textContent = nextText;
      if (!prefersReducedMotion()) {
        chip.classList.remove('is-bump');
        void chip.offsetWidth;
        chip.classList.add('is-bump');
      }
    }
  }
  const ps = $('presetSelect');
  if (ps && ps.value !== state.preset) ps.value = state.preset;
  document.querySelectorAll('#quickPresetGroup .seg-btn').forEach((b) => {
    b.classList.toggle('active', b.dataset.preset === state.preset);
  });
  syncSlidingThumb($('quickPresetGroup'), '.seg-btn.active', 'seg-thumb');
  const wrap = $('trafficPillWrap');
  if (wrap) {
    wrap.classList.toggle('is-test', ['ai_test', 'ai_and_auto', 'internal_test'].includes(state.traffic));
    wrap.classList.toggle('is-all', ['all', 'external_historical'].includes(state.traffic));
  }
}

function updateAIBadge(aiAndAutoCount) {
  const b = $('navAIBadge');
  if (!b) return;
  const n = Number(aiAndAutoCount || 0);
  b.textContent = n > 999 ? '999+' : n;
  b.hidden = n <= 0;
}

async function openDrilldown(dim, val) {
  openDrawer('正在加载明细...', '<div class="loading-box">加载下钻数据...</div>');
  try {
    const d = await apiGet('drilldown', { dim, val });
    $('drawerTitle').textContent = d.title || `${dim}: ${val}`;
    if (!d.rows || !d.rows.length) {
      $('drawerBody').innerHTML = '<div class="empty-box">该维度在所选时间与流量筛选下暂无明细记录</div>';
      return;
    }
    const keys = Object.keys(d.rows[0]);
    const labelMap = {
      job_id: '任务ID', time: '北京时间', board: '开发板', core: '内核', core_version: '内核',
      status: '状态', cache_hit: '缓存命中', link_mode: '加速路径', compile_ms: '编译(ms)', queue_ms: '排队(ms)',
      failure_category: '失败归类', missing_header: '缺失头文件', traffic_class: '流量类型', device: '设备/系统',
      options: '板卡配置', builds: '编译数', unique_users: '独立用户', success_rate: '成功率%', p95_compile_ms: 'P95(ms)',
      succeeded: '成功', failed: '失败', category: '归类', total_failures: '总失败', unique_builds: '独立构建',
      last_seen: '最近出现', referrer: '引荐域', utm_source: 'UTM Source', utm_campaign: 'UTM Campaign',
      visitors: '访客UV', sessions: '会话', builders: '编译访客', conversion_pct: '转化%',
    };
    const holder = document.createElement('div');
    $('drawerBody').innerHTML = '';
    $('drawerBody').appendChild(holder);
    renderDataTable(holder, {
      columns: keys.map((k) => ({
        key: k,
        label: labelMap[k] || k,
        render: k === 'traffic_class' ? (r) => trafficBadge(r[k]) : undefined,
      })),
      rows: d.rows,
      pageSize: 15,
      searchable: true,
    });
  } catch (err) {
    $('drawerBody').innerHTML = `<div class="error-box">下钻失败：${esc(err.message)}</div>`;
  }
}

function openGlossary() {
  const rows = state.definitions || [];
  const html = rows.map((d) => `
    <div class="card" style="margin-bottom:10px;padding:13px 15px;box-shadow:none">
      <div style="display:flex;justify-content:space-between;align-items:center;gap:8px;margin-bottom:5px">
        <strong style="font-size:13px">${esc(d.metric)}</strong>
        <span class="tag tag-accent">${esc(d.scope)}</span>
      </div>
      <div class="muted" style="font-size:12.5px;line-height:1.65">${esc(d.definition)}</div>
    </div>
  `).join('');
  openDrawer('术语释义与指标计算口径', html || '<div class="empty-box">暂无说明</div>');
}

function syncInternalMarkerUI() {
  const btn = $('internalMarkerBtn');
  const dot = $('internalMarkerDot');
  const txt = $('internalMarkerText');
  if (btn) btn.classList.toggle('is-active', state.internalMarker);
  if (dot) dot.classList.toggle('is-on', state.internalMarker);
  if (txt) txt.textContent = state.internalMarker ? '本机已隔离(内测中)' : '本机内测隔离';
}

// ==================== Module 1: Overview (Executive, Clean 4×2) ====================
async function renderOverview(root, forceRefresh = false) {
  const d = await apiGet('overview', forceRefresh ? { refresh: '1' } : {});
  updateTopbarMeta(d.range);

  // Sidebar badges
  const libBadge = $('navLibBadge');
  if (libBadge) {
    libBadge.textContent = d.pending_lib_requests || 0;
    libBadge.hidden = !(d.pending_lib_requests > 0);
  }
  const demBadge = $('navDemandBadge');
  if (demBadge) {
    demBadge.textContent = d.pending_demands || 0;
    demBadge.hidden = !(d.pending_demands > 0);
  }

  const tb = d.traffic_breakdown || [];
  const aiCount = tb.filter((x) => x.traffic_class === 'ai_test' || x.traffic_class === 'automated_test')
    .reduce((a, b) => a + Number(b.builds || 0), 0);
  updateAIBadge(aiCount);

  const histEntry = tb.find((x) => x.traffic_class === 'historical_uncertain');
  const showHistPrompt = state.traffic === 'external' && histEntry && histEntry.builds > 0 && d.kpis.builds.current === 0;
  const totalPending = (d.pending_lib_requests || 0) + (d.pending_demands || 0);
  const trend = d.trend || [];
  const uvPerPV = d.kpis.uv.current > 0 ? (d.kpis.pv.current / d.kpis.uv.current).toFixed(1) : '0.0';
  const dlRate = d.kpis.builds.current > 0 ? ((d.kpis.downloads.current / d.kpis.builds.current) * 100).toFixed(0) : '0';

  root.innerHTML = `
    ${showHistPrompt ? `
      <div class="notice-strip">
        <div>
          <strong>当前仅展示升级后的真实外部流量：</strong>
          所选区间另有 <b>${fmtNum(histEntry.builds)}</b> 次升级前历史编译归类为「历史存量」（不把 no_cache 误当测试）。
        </div>
        <button type="button" class="btn btn-sm btn-primary" id="switchWithHistBtn">含历史存量查看</button>
      </div>
    ` : ''}

    <!-- Sleek Single-Line Live Pulse Strip -->
    <div class="live-strip">
      <div class="live-strip-items">
        <span class="live-kv"><span class="dot-live"></span>活跃 <strong>${fmtNum(d.current_active_users)}</strong></span>
        <span class="live-sep"></span>
        <span class="live-kv">今日 UV <strong>${fmtNum(d.today_uv)}</strong> · PV ${fmtNum(d.today_pv)}</span>
        <span class="live-sep"></span>
        <span class="live-kv">编译 <strong>${fmtNum(d.today_builds)}</strong><span class="soft">/${fmtNum(d.cumulative_builds)}</span></span>
        <span class="live-sep"></span>
        <span class="live-kv">AI/测试 <strong style="color:var(--purple)">${fmtNum(aiCount)}</strong></span>
        ${totalPending > 0 ? `<span class="live-sep"></span><span class="live-kv">待办 <strong style="color:var(--amber)">${fmtNum(totalPending)}</strong></span>` : ''}
      </div>
      <button type="button" class="btn btn-xs btn-ghost" id="ovGoAuditBtn">AI 审计 →</button>
    </div>

    <!-- Bento 4×2 KPI Grid (2-col compact on phones, sparkline-accented on desktop) -->
    <div class="kpi-grid">
      <div class="kpi-card is-accent-teal">
        <div class="kpi-label"><span class="kpi-label-l">去重访客 UV ${tip('uv')}</span></div>
        <div class="kpi-body-row">
          <div class="kpi-val">${fmtNum(d.kpis.uv.current)}</div>
          ${sparklineHTML(trend.map((x) => x.uv), '#0d9488')}
        </div>
        <div class="kpi-sub">${renderDelta(d.kpis.uv, '', false, `今日 ${fmtNum(d.today_uv)} · 累计 ${fmtNum(d.cumulative_users)}`)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">页面访问 PV ${tip('pv')}</span></div>
        <div class="kpi-body-row">
          <div class="kpi-val">${fmtNum(d.kpis.pv.current)}</div>
          ${sparklineHTML(trend.map((x) => x.pv), '#d97706')}
        </div>
        <div class="kpi-sub">${renderDelta(d.kpis.pv, '', false, `今日 ${fmtNum(d.today_pv)} · 人均 ${uvPerPV} 页`)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">新访客 / 回访老客 ${tip('new_returning')}</span></div>
        <div class="kpi-body-row">
          <div class="kpi-val">${fmtNum(d.kpis.new_users.current)} <small>/ ${fmtNum(d.kpis.returning_users.current)}</small></div>
        </div>
        <div class="kpi-sub">${renderDelta(d.kpis.new_users, '', false, `今日新客 ${fmtNum(d.today_new_users)} · 老客回访 ${fmtNum(d.today_returning_users)}`)}</div>
      </div>
      <div class="kpi-card is-accent-blue">
        <div class="kpi-label"><span class="kpi-label-l">区间编译 ${tip('builds')}</span></div>
        <div class="kpi-body-row">
          <div class="kpi-val">${fmtNum(d.kpis.builds.current)}</div>
          ${sparklineHTML(trend.map((x) => x.builds), '#2563eb')}
        </div>
        <div class="kpi-sub">${renderDelta(d.kpis.builds, '', false, `人均 ${Number(d.kpis.avg_builds_per_user.current).toFixed(1)} 次 · 累计 ${fmtNum(d.cumulative_builds)}`)}</div>
      </div>

      <div class="kpi-card is-accent-green">
        <div class="kpi-label"><span class="kpi-label-l">编译成功率 ${tip('success_rate')}</span></div>
        <div class="kpi-body-row">
          <div class="kpi-val">${Number(d.kpis.build_success_rate.current).toFixed(1)}<small>%</small></div>
        </div>
        <div class="kpi-sub">${renderDelta(d.kpis.build_success_rate, '%', false, `缓存秒出率 ${Number(d.range_cache_hit_rate).toFixed(0)}%`)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">固件下载 ${tip('downloads')}</span></div>
        <div class="kpi-body-row">
          <div class="kpi-val">${fmtNum(d.kpis.downloads.current)}</div>
          ${sparklineHTML(trend.map((x) => x.downloads), '#2563eb')}
        </div>
        <div class="kpi-sub">${renderDelta(d.kpis.downloads, '', false, `下载/编译比 ${dlRate}% · 今日 ${fmtNum(d.today_downloads)}`)}</div>
      </div>
      <div class="kpi-card is-accent-purple">
        <div class="kpi-label"><span class="kpi-label-l">真机烧录 ${tip('flashes')}</span></div>
        <div class="kpi-body-row">
          <div class="kpi-val">${fmtNum(d.kpis.flash_successes.current)}</div>
        </div>
        <div class="kpi-sub">${renderDelta(d.kpis.flash_successes, '', false, `今日烧录 ${fmtNum(d.today_flash_successes)} 次`)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">冷编 P95 ${tip('p95')} / 缓存 ${tip('cache_hit')}</span></div>
        <div class="kpi-body-row">
          <div class="kpi-val">${fmtMS(d.range_p95_compile_ms)} <small>· ${Number(d.range_cache_hit_rate).toFixed(0)}%</small></div>
        </div>
        <div class="kpi-sub">问卷 ${fmtNum(d.kpis.new_surveys.current)} 份 · 库申请 ${fmtNum(d.pending_lib_requests)} 待审</div>
      </div>
    </div>

    <!-- Interactive Traffic Split Proportion Bar (Real vs AI vs Automated vs Internal) -->
    <div class="card">
      <div class="card-head">
        <div class="card-title-wrap">
          <h2 class="card-title">全站流量构成（真实用户 vs AI 测试 vs 自动化） ${tip('traffic_ai')}</h2>
          <div class="card-sub">按所选时间区间统计全站所有编译与访问；点击任意分类即可进入「编译与 AI 审计」查看明细或一键纠偏</div>
        </div>
        <button type="button" class="btn btn-xs btn-ghost" id="ovAuditLinkBtn">去配置 AI 测试链接 →</button>
      </div>
      <div id="ovTrafficBar"></div>
    </div>

    <!-- 2 Clean Gradient Trends -->
    <div class="grid-2">
      <div class="card">
        <div class="card-head">
          <div class="card-title-wrap">
            <h2 class="card-title">编译与交付趋势</h2>
            <div class="card-sub">${d.trend_granularity === 'hour' ? '按小时' : '按日'}（点击数据节点下钻当日任务）</div>
          </div>
        </div>
        <div id="ovBuildChart"></div>
      </div>
      <div class="card">
        <div class="card-head">
          <div class="card-title-wrap">
            <h2 class="card-title">访问人数 UV 与页面 PV 趋势</h2>
            <div class="card-sub">对比基期 ${esc(d.compare_range.start_day)} ~ ${esc(d.compare_range.end_day)}</div>
          </div>
        </div>
        <div id="ovTrafficChart"></div>
      </div>
    </div>

    <!-- 3 Compact Leaderboards -->
    <div class="grid-3">
      <div class="card">
        <div class="card-head"><h2 class="card-title">热门开发板</h2><span class="card-sub">点击下钻</span></div>
        <div id="ovTopBoards"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">热门来源渠道</h2><span class="card-sub">点击下钻</span></div>
        <div id="ovTopChannels"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">热门库 Top 8</h2><span class="card-sub">点击下钻</span></div>
        <div id="ovTopLibs"></div>
      </div>
    </div>

    <!-- Compact Funnel Snapshot -->
    <div class="card">
      <div class="card-head">
        <h2 class="card-title">核心产品转化速览</h2>
        <button type="button" class="btn btn-xs btn-ghost" id="ovGoFunnelBtn">查看完整双分支漏斗 →</button>
      </div>
      <div id="ovMiniFunnel"></div>
    </div>

    <div class="footnote">
      <span>数据起止：编译记录自 ${esc(d.coverage.earliest_build_day || '—')} · 行为埋点自 ${esc(d.coverage.earliest_event_day || '待首条事件')} · 累计访客标识 ${fmtNum(d.cumulative_users)}</span>
      <span>${esc(d.coverage.visitor_disclaimer)}</span>
    </div>
  `;

  $('switchWithHistBtn')?.addEventListener('click', () => {
    state.traffic = 'external_historical';
    $('trafficSelect').value = 'external_historical';
    loadCurrentView();
  });
  $('ovGoAuditBtn')?.addEventListener('click', () => jumpToBuildsAudit(''));
  $('ovAuditLinkBtn')?.addEventListener('click', () => {
    state.view = 'builds';
    state.buildTab = 'setup';
    window.location.hash = 'builds';
    loadCurrentView();
  });
  $('ovGoFunnelBtn')?.addEventListener('click', () => {
    state.view = 'funnel';
    window.location.hash = 'funnel';
    loadCurrentView();
  });

  renderProportionBar($('ovTrafficBar'), tb.map((t) => ({
    traffic_class: t.traffic_class,
    label: t.label,
    value: Math.max(Number(t.builds || 0), Number(t.visitors || 0)),
    valueText: `${fmtNum(t.builds)}编 / ${fmtNum(t.visitors)}访`,
    color: TRAFFIC_COLORS[t.traffic_class] || PALETTE[0],
    title: `${t.label}：编译 ${t.builds} 次，访客 ${t.visitors} 个（点击查看明细）`,
  })), {
    onClick: (it) => jumpToBuildsAudit(it.traffic_class),
    emptyText: '所选时间段暂无流量记录',
  });

  renderLineChart($('ovBuildChart'), {
    labels: trend.map((x) => x.label),
    series: [
      { name: '总编译', data: trend.map((x) => x.builds), color: PALETTE[0] },
      { name: '成功', data: trend.map((x) => x.build_successes), color: PALETTE[6] },
      { name: '失败', data: trend.map((x) => x.build_failures), color: PALETTE[4] },
      { name: '固件下载', data: trend.map((x) => x.downloads), color: PALETTE[1] },
    ],
    onClickIndex: (idx) => { if (trend[idx]?.day) openDrilldown('day', trend[idx].day); },
  });

  renderLineChart($('ovTrafficChart'), {
    labels: trend.map((x) => x.label),
    series: [
      { name: '访客 UV', data: trend.map((x) => x.uv), color: PALETTE[1] },
      { name: '新增访客', data: trend.map((x) => x.new_users), color: PALETTE[0] },
      { name: '回访老用户', data: trend.map((x) => x.returning_users), color: PALETTE[2] },
      { name: '页面 PV', data: trend.map((x) => x.pv), color: PALETTE[3] },
    ],
    onClickIndex: (idx) => { if (trend[idx]?.day) openDrilldown('day', trend[idx].day); },
  });

  renderHBarList($('ovTopBoards'), (d.top_boards || []).map((b) => ({
    key: b.key, label: b.label, value: b.count, sub: `${b.unique_users}人 · 成功${b.success_rate}%`,
  })), { onClick: (it) => openDrilldown('board', it.key), emptyText: '区间内暂无编译记录' });

  renderHBarList($('ovTopChannels'), (d.top_channels || []).map((c) => ({
    key: c.key, label: c.label, value: c.count, sub: `编译${c.unique_users}人 (${c.success_rate}%)`,
  })), { onClick: (it) => openDrilldown('channel', it.key), emptyText: '暂无来源数据' });

  renderHBarList($('ovTopLibs'), (d.top_libraries || []).map((l) => ({
    key: l.key, label: l.label, value: l.count, sub: `${l.unique_users}人 · 成功${l.success_rate}%`,
  })), { onClick: (it) => openDrilldown('library', it.key), emptyText: '暂无库使用记录' });

  renderHBarList($('ovMiniFunnel'), (d.funnel_snapshot || []).map((f) => ({
    label: f.label, value: f.users, sub: `转化 ${f.rate_pct}%`, valueText: `${fmtNum(f.users)} 人`,
  })), { emptyText: '暂无漏斗数据' });
}

// ==================== Module 2: Build & AI Traffic Audit Center (NEW) ====================
function renderStageMiniBar(r) {
  const q = Number(r.queue_ms || 0) + Number(r.prepare_ms || 0) + Number(r.gate_ms || 0);
  const c = Number(r.compile_ms || 0);
  const p = Number(r.publish_ms || 0);
  const tot = Math.max(1, q + c + p);
  const qp = ((q / tot) * 100).toFixed(1);
  const cp = ((c / tot) * 100).toFixed(1);
  const pp = ((p / tot) * 100).toFixed(1);
  const title = `排队/准备 ${fmtMS(q)} · 纯编译 ${fmtMS(c)} · 交付 ${fmtMS(p)} · 端到端 ${fmtMS(r.e2e_ms || tot)}`;
  return `<div class="stage-bar" title="${esc(title)}">
    <span style="width:${qp}%;background:var(--amber)"></span>
    <span style="width:${cp}%;background:var(--accent)"></span>
    <span style="width:${pp}%;background:var(--blue)"></span>
  </div>`;
}

function compilerStages(row) {
  if (row.cache_hit) return '<div class="soft">整包固件命中，未进入编译器</div>';
  const s = row.compile_stages;
  if (!s) return '<div class="soft">未采集编译器分段数据</div>';
  const parts = s.cli
    ? [['准备与回退', s.setup_ms], ['Arduino CLI', s.cli_ms], ['读取固件', s.pack_ms]]
    : [
      ...(s.prior_ms ? [['前次尝试', s.prior_ms]] : []),
      ['板卡配置', s.profile_ms], ['依赖解析与库查找', s.resolve_ms], ['预处理与 PCH', s.setup_ms],
      ['草图', s.sketch_ms], ['额外等库', s.wait_ms],
      ...(s.override_ms != null ? [['自定义库', s.override_ms]] : []),
      ['链接', s.link_ms], ['打包与缓存写入', s.pack_ms]
    ];
  const max = Math.max(1, ...parts.map(([, ms]) => Number(ms || 0)));
  const lines = parts.map(([name, ms]) => {
    const width = (Number(ms || 0) / max * 100).toFixed(1);
    const time = ms == null ? '未采集' : ms === 0 ? '&lt;1ms' : fmtMS(ms);
    return `<div style="display:grid;grid-template-columns:8.5em 1fr 5.5em;align-items:center;gap:8px;font-size:12px;margin-top:6px">
      <span>${name}</span><div class="stage-bar" style="width:100%"><span style="width:${width}%;background:var(--accent)"></span></div>
      <strong style="text-align:right;font-variant-numeric:tabular-nums">${time}</strong></div>`;
  }).join('');
  const hits = s.units ? `对象命中 ${Number(s.unit_hits)}/${Number(s.units)}` : '未启用对象缓存';
  return `<div style="margin-top:12px">${lines}<div class="soft" style="font-size:12px;margin-top:8px">${hits}</div></div>`;
}

function libraryBadges(row) {
  if (!row.libraries?.length) return '<span class="soft">未记录库明细</span>';
  const labels = { hit: '归档命中', inherited: '继承基础配置', cold: '新编译', header: '仅头文件',
    vendor: '厂商预编译', override: '自定义重编', override_hit: '自定义命中' };
  const stages = row.compile_stages?.libs;
  const badges = row.libraries.map((name, i) => {
    const lib = stages?.[i];
    if (!lib) return `<span class="tag">${esc(name)}</span>`;
    const tone = ['cold', 'override'].includes(lib.status) ? 'tag-amber' : 'tag-green';
    const detail = [name, labels[lib.status], lib.plan_hit ? '兼容性命中' : '', lib.work_ms ? fmtMS(lib.work_ms) : ''];
    return `<span class="tag ${tone}" style="white-space:normal;overflow-wrap:anywhere">${esc(detail.filter(Boolean).join(' · '))}</span>`;
  }).join('');
  return `<div style="display:flex;gap:6px;flex-wrap:wrap">${badges}</div>${stages?.some(l => l.work_ms)
    ? '<div class="soft" style="margin-top:6px;font-size:12px">库任务可与草图并行，单库耗时不累加到总耗时。</div>' : ''}`;
}

function diagnosticHTML(row, compact = false) {
  const [first, ...rest] = (row.log_excerpt || '').split('\n');
  const note = row.log_note || (!first ? '暂无具体诊断。' : '');
  const more = rest.length && compact
    ? `<details><summary>另 ${rest.length} 条诊断</summary>${esc(rest.join('\n'))}</details>`
    : '';
  return `<div class="diagnostic ${compact ? 'mono' : 'code-box'}">${esc(compact ? first : row.log_excerpt)}${more}</div>` +
    (note ? `<div class="soft diagnostic-note">${esc(note)}</div>` : '');
}

function openBuildInspector(row, onMutated) {
  const optHTML = RECLASSIFY_OPTIONS.map((o) =>
    `<option value="${o.val}" ${o.val === row.traffic_class ? 'selected' : ''}>${esc(o.label)}</option>`
  ).join('');

  const qTotal = Number(row.queue_ms || 0) + Number(row.prepare_ms || 0) + Number(row.gate_ms || 0);
  const stageTot = Math.max(1, qTotal + Number(row.compile_ms || 0) + Number(row.publish_ms || 0));
  const statusTag = row.status === 'succeeded'
    ? '<span class="tag tag-green">编译成功</span>'
    : (row.status === 'failed' ? '<span class="tag tag-red">编译失败</span>' : `<span class="tag">${esc(row.status)}</span>`);

  const linkTag = row.cache_hit
    ? '<span class="tag tag-green">缓存秒出</span>'
    : (row.link_mode === 'split-link' ? '<span class="tag tag-purple">分体加速 Split-Link</span>' : '<span class="tag">标准全链接</span>');

  const deliveryBadges = [
    row.downloaded ? `<span class="tag tag-blue">已下载 ×${row.download_count || 1}</span>` : '',
    row.flash_succeeded ? '<span class="tag tag-green">烧录成功</span>' : '',
    row.flash_failed && !row.flash_succeeded ? '<span class="tag tag-red">烧录失败</span>' : '',
    !row.downloaded && !row.flash_started ? '<span class="soft">仅编译未交付</span>' : '',
  ].filter(Boolean).join(' ');

  const libsHTML = libraryBadges(row);

  const html = `
    <div style="display:flex;align-items:center;gap:8px;flex-wrap:wrap;margin-bottom:14px">
      ${trafficBadge(row.traffic_class, row.traffic_label)}
      ${statusTag}
      ${linkTag}
      ${row.no_cache ? '<span class="tag tag-amber">强制重编 no_cache</span>' : ''}
      ${(row.signals || []).map((s) => `<span class="tag">${esc(s)}</span>`).join('')}
    </div>

    ${row.status === 'failed' ? `
      <div class="failure-diagnosis">
        <div class="drawer-section-title">诊断与日志摘要
          ${row.failure_category ? `<span class="tag tag-red">${esc(row.failure_label)}</span>` : ''}
          ${row.missing_header ? `<span class="tag mono">${esc(row.missing_header)}</span>` : ''}
        </div>
        ${diagnosticHTML(row)}
      </div>
    ` : ''}

    <!-- 1-Click Retroactive Reclassification -->
    <div class="collapsible-box" style="margin-bottom:16px">
      <div class="drawer-section-title" style="margin-bottom:8px">流量归属纠偏（漏标 AI 测试 / 内测一键改标）</div>
      <div class="inline-edit" style="margin-bottom:8px">
        <select id="biTargetClass">${optHTML}</select>
        <input id="biReason" placeholder="改标说明（可选，如：Codex测试）" style="flex:1;min-width:160px" />
      </div>
      <div style="display:flex;gap:8px;flex-wrap:wrap">
        <button type="button" class="btn btn-xs btn-primary" id="biReclassJob">仅改标此条编译</button>
        ${row.visitor_id ? `<button type="button" class="btn btn-xs btn-purple" id="biReclassVis">整批改标该访客 (${esc(row.visitor_short)})</button>` : ''}
      </div>
      <div class="soft" style="font-size:11px;margin-top:6px">改标后自动同步更新历史编译事实、事件及每日聚合统计，无需重启服务。</div>
    </div>

    <!-- Stage Timing Breakdown -->
    <div style="margin-bottom:16px">
      <div class="drawer-section-title">编译阶段耗时拆解 ${tip('stage_timing')}</div>
      <div class="stage-bar" style="width:100%;height:10px;margin-bottom:10px">
        <span style="width:${((qTotal / stageTot) * 100).toFixed(1)}%;background:var(--amber)"></span>
        <span style="width:${((Number(row.compile_ms || 0) / stageTot) * 100).toFixed(1)}%;background:var(--accent)"></span>
        <span style="width:${((Number(row.publish_ms || 0) / stageTot) * 100).toFixed(1)}%;background:var(--blue)"></span>
      </div>
      <div class="detail-kv-grid">
        <div class="detail-kv"><div class="detail-kv-k">排队 / 准备 / 槽位等待</div><div class="detail-kv-v">${fmtMS(row.queue_ms)} / ${fmtMS(row.prepare_ms)} / ${fmtMS(row.gate_ms)}</div></div>
        <div class="detail-kv"><div class="detail-kv-k">纯编译耗时 / 交付上传 / 端到端</div><div class="detail-kv-v">${fmtMS(row.compile_ms)} / ${fmtMS(row.publish_ms)} / <b>${fmtMS(row.e2e_ms)}</b></div></div>
      </div>
      ${compilerStages(row)}
    </div>

    <!-- Full Technical Specs -->
    <div class="detail-kv-grid">
      <div class="detail-kv"><div class="detail-kv-k">任务 ID / 提交时间 (北京)</div><div class="detail-kv-v mono">${esc(row.job_id)}<div class="soft" style="font-weight:400">${esc(row.bj_day ? `${row.bj_day.slice(0, 4)}-${row.created_at}` : row.created_at)}</div></div></div>
      <div class="detail-kv"><div class="detail-kv-k">开发板 / 架构 / 内核</div><div class="detail-kv-v">${esc(row.board_name)}<div class="soft" style="font-weight:400">${esc(row.arch_label)} · Core ${esc(row.core_version || '默认')}</div></div></div>
      <div class="detail-kv"><div class="detail-kv-k">加速路径与原因</div><div class="detail-kv-v">${esc(row.link_mode_label)}${row.link_reason ? `<div class="soft" style="font-weight:400">${esc(row.link_reason)}</div>` : ''}</div></div>
      <div class="detail-kv"><div class="detail-kv-k">预编译头 (PCH) ${tip('pch')}</div><div class="detail-kv-v">${esc(row.pch_label)}</div></div>
      <div class="detail-kv"><div class="detail-kv-k">板卡配置参数</div><div class="detail-kv-v mono" style="font-size:11.5px">${esc(row.options_summary || '默认配置')}</div></div>
      <div class="detail-kv"><div class="detail-kv-k">固件与资源占用</div><div class="detail-kv-v">${row.firmware_size ? fmtBytes(row.firmware_size) : '—'}${row.flash_bytes ? `<div class="soft" style="font-weight:400">Flash ${fmtBytes(row.flash_bytes)} · RAM ${fmtBytes(row.ram_bytes)}</div>` : ''}</div></div>
      <div class="detail-kv"><div class="detail-kv-k">交付结果</div><div class="detail-kv-v">${deliveryBadges}</div></div>
      <div class="detail-kv"><div class="detail-kv-k">访客 / 终端 / 来源</div><div class="detail-kv-v">${esc(row.visitor_short || '无访客ID')}<div class="soft" style="font-weight:400">${esc(row.device_type)} · ${esc(row.os_family)} · ${esc(row.browser_family)} · ${esc(row.channel_label)}</div></div></div>
    </div>

    <div class="drawer-section">
      <div class="drawer-section-title">依赖库与缓存 (${(row.libraries || []).length})</div>
      ${libsHTML}
    </div>

    ${row.status !== 'failed' && row.log_excerpt ? `
      <div class="drawer-section">
        <div class="drawer-section-title">日志摘要</div>
        ${diagnosticHTML(row)}
      </div>
    ` : ''}
  `;

  openDrawer(`编译详情 · ${row.job_short}`, html);
  $('drawerBody').scrollTop = 0;

  const doReclass = async (scope, targetId) => {
    const newClass = $('biTargetClass').value;
    const reason = $('biReason').value.trim();
    try {
      const res = await apiPost('reclassify', { scope, target_id: targetId, new_class: newClass, reason });
      showToast(`改标成功：更新 ${res.facts_updated} 条编译、${res.events_updated} 条事件`);
      closeDrawer();
      if (onMutated) onMutated();
    } catch (err) {
      showToast('改标失败：' + err.message);
    }
  };
  $('biReclassJob')?.addEventListener('click', () => doReclass('job', row.job_id));
  $('biReclassVis')?.addEventListener('click', () => {
    if (!confirm(`确认将访客 ${row.visitor_short} 名下所有历史编译、访问与事件统一改标为「${$('biTargetClass').selectedOptions[0].text}」？`)) return;
    doReclass('visitor', row.visitor_id);
  });
}

async function renderBuildsAudit(root) {
  const f = state.buildFilter;
  const d = await apiGet('builds', {
    class_filter: f.classFilter,
    status: f.status,
    board: f.board,
    no_cache: f.noCache ? '1' : '',
    visitor_job: f.visitor?.job || '',
    q: f.q,
  });
  updateTopbarMeta(d.range);
  updateAIBadge((d.ai_test_builds || 0) + (d.auto_test_builds || 0));

  const pctOf = (n) => (d.total_all_builds > 0 ? ((Number(n || 0) / d.total_all_builds) * 100).toFixed(1) : '0.0');

  root.innerHTML = `
    <!-- 4-Card Summary Strip -->
    <div class="kpi-grid">
      <div class="kpi-card is-accent-teal">
        <div class="kpi-label"><span class="kpi-label-l">真实外部用户编译 ${tip('traffic_external')}</span></div>
        <div class="kpi-val">${fmtNum(d.real_builds)}</div>
        <div class="kpi-sub">占全站 ${pctOf(d.real_builds)}% · 共 ${fmtNum(d.total_all_builds)} 次</div>
      </div>
      <div class="kpi-card is-accent-purple">
        <div class="kpi-label"><span class="kpi-label-l">AI 测试编译 ${tip('traffic_ai')}</span><span class="tag tag-purple">AI</span></div>
        <div class="kpi-val" style="color:var(--purple)">${fmtNum(d.ai_test_builds)}</div>
        <div class="kpi-sub">占全站 ${pctOf(d.ai_test_builds)}% · 自动排除经营</div>
      </div>
      <div class="kpi-card is-accent-blue">
        <div class="kpi-label"><span class="kpi-label-l">自动化回归 / 压测 ${tip('traffic_auto')}</span><span class="tag tag-blue">CI</span></div>
        <div class="kpi-val" style="color:var(--blue)">${fmtNum(d.auto_test_builds)}</div>
        <div class="kpi-sub">内测/预热另计 ${fmtNum(d.internal_builds)} 次</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">测试算力占比 ${tip('test_compute')}</span></div>
        <div class="kpi-val">${Number(d.test_compute_pct || 0).toFixed(1)}<small>%</small></div>
        <div class="kpi-sub">区间总算力 ${fmtSec(d.total_compute_sec)}</div>
      </div>
    </div>

    <!-- All-Class Interactive Proportion Bar -->
    <div class="card">
      <div class="card-head">
        <div class="card-title-wrap">
          <h2 class="card-title">全站编译流量分布（点击任意分类直接筛选）</h2>
          <div class="card-sub">完整展示所有 8 类流量，不受顶部「仅真实用户」隐藏，方便一眼核对 AI 测试与真实用户边界</div>
        </div>
        ${f.classFilter ? `<button type="button" class="btn btn-xs btn-ghost" id="baClearClassBtn">取消单项筛选 (${esc(f.classFilter)})</button>` : ''}
      </div>
      <div id="baClassBar"></div>
    </div>

    <!-- Segmented Sub-Tabs -->
    <div class="subtabs-bar">
      <div class="subtabs" id="baSubtabs">
        <button type="button" class="subtab-btn ${state.buildTab === 'log' ? 'active' : ''}" data-tab="log">编译流水明细 (${fmtNum(d.total_matched)})</button>
        <button type="button" class="subtab-btn ${state.buildTab === 'visitors' ? 'active' : ''}" data-tab="visitors">访客与 AI 会话溯源 (${fmtNum((d.visitor_clusters || []).length)})</button>
        <button type="button" class="subtab-btn ${state.buildTab === 'setup' ? 'active' : ''}" data-tab="setup">AI 测试接入与防污染配置</button>
      </div>
      ${state.buildTab !== 'setup' ? `<button type="button" class="btn btn-xs btn-purple" id="baQuickTokenBtn">+ 生成 AI 专用测试链接</button>` : ''}
    </div>

    <div id="baTabHost"></div>
  `;

  $('baClearClassBtn')?.addEventListener('click', () => {
    state.buildFilter.classFilter = '';
    loadCurrentView();
  });
  $('baQuickTokenBtn')?.addEventListener('click', () => {
    state.buildTab = 'setup';
    loadCurrentView();
  });
  $('baSubtabs').querySelectorAll('.subtab-btn').forEach((b) => {
    b.addEventListener('click', () => {
      if (state.buildTab === b.dataset.tab) return;
      state.buildTab = b.dataset.tab;
      const host = $('baTabHost');
      renderBuildAuditTab(host, d);
      animateSubtabHost(host);
      $('baSubtabs').querySelectorAll('.subtab-btn').forEach((x) => x.classList.toggle('active', x.dataset.tab === state.buildTab));
      syncSlidingThumb($('baSubtabs'), '.subtab-btn.active', 'subtab-thumb');
      const qb = $('baQuickTokenBtn');
      if (qb) qb.hidden = state.buildTab === 'setup';
    });
  });

  renderProportionBar($('baClassBar'), (d.class_breakdown || []).map((c) => ({
    traffic_class: c.traffic_class,
    label: c.label,
    value: c.builds,
    valueText: `${fmtNum(c.builds)} 次`,
    color: TRAFFIC_COLORS[c.traffic_class] || PALETTE[0],
    title: `${c.label}：${c.description}（成功 ${c.succeeded} / 失败 ${c.failed} / 算力 ${c.compute_sec}s）`,
  })), {
    onClick: (it) => {
      state.buildFilter.classFilter = state.buildFilter.classFilter === it.traffic_class ? '' : it.traffic_class;
      state.buildTab = 'log';
      loadCurrentView();
    },
    emptyText: '所选时间段暂无编译记录',
  });

  renderBuildAuditTab($('baTabHost'), d);
}

function renderBuildAuditTab(host, d) {
  const f = state.buildFilter;
  if (state.buildTab === 'log') {
    const boardOpts = (d.available_boards || []).map((b) =>
      `<option value="${esc(b)}" ${f.board === b ? 'selected' : ''}>${esc(b)}</option>`
    ).join('');

    host.innerHTML = `
      <div class="card">
        <div class="filter-bar">
          <select id="baClassSel" class="ctrl-select">
            <option value="" ${f.classFilter === '' ? 'selected' : ''}>遵循顶部流量筛选</option>
            <option value="all" ${f.classFilter === 'all' ? 'selected' : ''}>全部流量 (8类全显)</option>
            <option value="external" ${f.classFilter === 'external' ? 'selected' : ''}>仅真实外部用户</option>
            <option value="ai_test" ${f.classFilter === 'ai_test' ? 'selected' : ''}>仅 AI 测试流量</option>
            <option value="automated_test" ${f.classFilter === 'automated_test' ? 'selected' : ''}>仅自动化回归/压测</option>
            <option value="admin_internal" ${f.classFilter === 'admin_internal' ? 'selected' : ''}>仅管理员人工内测</option>
            <option value="warmup" ${f.classFilter === 'warmup' ? 'selected' : ''}>仅系统缓存预热</option>
            <option value="historical_uncertain" ${f.classFilter === 'historical_uncertain' ? 'selected' : ''}>仅历史不确定流量</option>
          </select>
          <select id="baStatusSel" class="ctrl-select">
            <option value="all" ${f.status === 'all' ? 'selected' : ''}>全部状态</option>
            <option value="succeeded" ${f.status === 'succeeded' ? 'selected' : ''}>仅成功</option>
            <option value="failed" ${f.status === 'failed' ? 'selected' : ''}>仅失败</option>
          </select>
          <select id="baBoardSel" class="ctrl-select">
            <option value="all">全部开发板</option>
            ${boardOpts}
          </select>
          <label class="check-inline">
            <input type="checkbox" id="baNoCacheChk" ${f.noCache ? 'checked' : ''} />
            <span>仅强制重编</span> ${tip('no_cache')}
          </label>
          <input type="search" id="baSearchInp" class="table-search" value="${esc(f.q)}" placeholder="搜索任务ID / 访客 / 库名 / 头文件..." />
          <button type="button" class="btn btn-sm btn-primary" id="baApplyBtn">查询</button>
          <button type="button" class="btn btn-sm btn-ghost" id="baResetBtn">重置</button>
        </div>
        ${f.visitor ? `<div class="ba-visitor-filter"><button type="button" id="baClearVisitor" class="btn btn-sm btn-ghost" title="清除访客筛选" aria-label="清除访客筛选">访客 ${esc(f.visitor.label)} &times;</button><span class="soft">匹配 ${fmtNum(d.total_matched)} 条</span></div>` : ''}
        <div id="baLogTable"></div>
      </div>
    `;

    const applyFilter = () => {
      f.classFilter = $('baClassSel').value;
      f.status = $('baStatusSel').value;
      f.board = $('baBoardSel').value;
      f.noCache = $('baNoCacheChk').checked;
      f.q = $('baSearchInp').value.trim();
      loadCurrentView();
    };
    $('baApplyBtn').addEventListener('click', applyFilter);
    $('baClearVisitor')?.addEventListener('click', () => {
      delete f.visitor;
      loadCurrentView();
    });
    $('baSearchInp').addEventListener('keydown', (e) => { if (e.key === 'Enter') applyFilter(); });
    $('baResetBtn').addEventListener('click', () => {
      state.buildFilter = { classFilter: '', status: 'all', board: 'all', noCache: false, q: '' };
      loadCurrentView();
    });

    const rowById = new Map((d.builds || []).map((r) => [r.job_id, r]));
    renderDataTable($('baLogTable'), {
      columns: [
        {
          key: 'created_at', label: '时间 / 任务',
          render: (r) => `<div>${esc(r.created_at)}</div><div class="mono soft">${esc(r.job_short)}</div>`,
        },
        {
          key: 'traffic_class', labelHTML: `流量归类 ${tip('traffic_ai')}`,
          render: (r) => {
            const sigs = (r.signals || []).slice(0, 2).map((s) =>
              `<span class="soft" style="font-size:11px">· ${esc(s)}</span>`
            ).join(' ');
            return `<div>${trafficBadge(r.traffic_class, r.traffic_label)}</div>${sigs ? `<div style="margin-top:3px">${sigs}</div>` : ''}`;
          },
        },
        {
          key: 'board_name', label: '开发板 / 内核',
          render: (r) => `<div><b>${esc(r.board_name)}</b> ${r.core_version ? `<span class="tag">${esc(r.core_version)}</span>` : ''}</div>` +
            (r.options_summary ? `<div class="mono soft" style="font-size:11px;max-width:190px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap" title="${esc(r.options_summary)}">${esc(r.options_summary)}</div>` : ''),
        },
        {
          key: 'compile_ms', labelHTML: `状态与耗时 ${tip('stage_timing')}`,
          render: (r) => {
            const st = r.status === 'succeeded'
              ? `<span class="tag tag-green">成功</span>`
              : `<span class="tag tag-red" title="${esc(r.failure_label)}">${esc(r.failure_label || '失败')}</span>`;
            const first = r.status === 'failed' && (r.log_excerpt || r.log_note || '').split('\n')[0];
            const reason = first ? `<div class="mono diagnostic-preview" title="${esc(first)}">${esc(first)}</div>` : '';
            return `<div style="display:flex;align-items:center;gap:6px">${st}<b>${fmtMS(r.compile_ms)}</b><span class="soft" style="font-size:11px">总${fmtMS(r.e2e_ms)}</span></div>${reason}${renderStageMiniBar(r)}`;
          },
        },
        {
          key: 'link_mode', labelHTML: `加速路径 ${tip('link_mode')}`,
          render: (r) => {
            const cls = r.cache_hit ? 'tag-green' : (r.link_mode === 'split-link' ? 'tag-purple' : '');
            const libsTxt = (r.libraries && r.libraries.length) ? `${r.libraries.length}库` : '纯核心';
            return `<div><span class="tag ${cls}">${esc(r.link_mode_label)}</span></div><div class="soft" style="font-size:11px;margin-top:2px">${esc(r.pch_label)} · ${libsTxt}</div>`;
          },
        },
        {
          key: 'device_type', label: '交付与终端',
          render: (r) => {
            const del = [
              r.flash_succeeded ? '<span class="tag tag-green">烧录✓</span>' : '',
              r.downloaded ? '<span class="tag tag-blue">下载</span>' : '',
            ].filter(Boolean).join(' ') || '<span class="soft">未交付</span>';
            const visitor = r.visitor_id && r.visitor_short
              ? `<button type="button" class="ba-visitor mono" data-jid="${esc(r.job_id)}" title="只看此访客的编译记录">访客 ${esc(r.visitor_short)}</button>`
              : '<div class="soft ba-no-visitor">无访客编号</div>';
            return `<div>${del}</div><div class="soft" style="font-size:11px;margin-top:2px">${esc(r.os_family)} · ${esc(r.browser_family)}</div>${visitor}`;
          },
        },
        {
          key: 'job_id', label: '审计操作', sortable: false,
          render: (r) => `<button type="button" class="btn btn-xs btn-ghost ba-inspect" data-jid="${esc(r.job_id)}">详情 / 改标</button>`,
        },
      ],
      rows: d.builds || [],
      pageSize: 15,
      searchable: false,
      emptyText: '当前筛选条件下暂无编译流水（可把顶部流量切到「全部流量」查看历史与测试记录）',
      onRender: (wrap) => {
        wrap.querySelectorAll('.ba-visitor').forEach((btn) => {
          btn.addEventListener('click', () => {
            const row = rowById.get(btn.dataset.jid);
            if (!row?.visitor_id) return;
            f.visitor = { job: row.job_id, label: row.visitor_short };
            loadCurrentView();
          });
        });
        wrap.querySelectorAll('.ba-inspect').forEach((btn) => {
          btn.addEventListener('click', () => {
            const row = rowById.get(btn.dataset.jid);
            if (row) openBuildInspector(row, () => loadCurrentView());
          });
        });
      },
    });
    return;
  }

  if (state.buildTab === 'visitors') {
    host.innerHTML = `
      <div class="card">
        <div class="card-head">
          <div class="card-title-wrap">
            <h2 class="card-title">按访客聚类溯源与一键整批纠偏 ${tip('behavior_hint')}</h2>
            <div class="card-sub">把同一个浏览器/会话的全部编译聚合展示。如果发现某次 AI 测试忘了带链接而被归成「真实用户」，直接右侧选择「AI 测试流量」并点「整批改标」即可瞬间修正历史汇总。</div>
          </div>
        </div>
        <div id="baVisTable"></div>
      </div>
    `;

    renderDataTable($('baVisTable'), {
      columns: [
        {
          key: 'visitor_short', label: '匿名访客 / 活跃时段',
          render: (r) => `<div class="mono"><b>${esc(r.visitor_short)}</b></div><div class="soft" style="font-size:11px">${esc(r.first_seen)} ~ ${esc(r.last_seen)}</div>`,
        },
        { key: 'traffic_class', label: '当前归类', render: (r) => trafficBadge(r.traffic_class, r.traffic_label) },
        {
          key: 'hint_tag', labelHTML: `行为画像 ${tip('behavior_hint')}`,
          render: (r) => {
            const hi = r.hint_tag.includes('疑似') || r.hint_tag.includes('核实')
              ? 'tag-amber'
              : (r.hint_tag.includes('烧录') ? 'tag-green' : (r.hint_tag.includes('AI') ? 'tag-purple' : ''));
            return `<span class="tag ${hi}">${esc(r.hint_tag)}</span>`;
          },
        },
        {
          key: 'builds', label: '编译 (成/败)', num: true,
          render: (r) => `<b>${fmtNum(r.builds)}</b> <span class="soft">(${r.succeeded}/${r.failed})</span>${r.no_cache_builds > 0 ? `<div class="soft" style="font-size:11px">重编 ${r.no_cache_builds}</div>` : ''}`,
        },
        {
          key: 'pageviews', label: '页面 PV', num: true,
          render: (r) => r.pageviews === 0 && r.builds >= 2
            ? `<span class="tag tag-amber">0 PV</span>`
            : fmtNum(r.pageviews),
        },
        {
          key: 'flash_successes', label: '下载 / 烧录', num: true,
          render: (r) => `${fmtNum(r.downloads)} / <b>${fmtNum(r.flash_successes)}</b>`,
        },
        { key: 'compute_sec', label: '消耗算力', num: true, render: (r) => fmtSec(r.compute_sec) },
        {
          key: 'device_summary', label: '终端与板卡',
          render: (r) => `<div style="font-size:12px">${esc(r.device_summary)}</div><div class="soft" style="font-size:11px">${esc((r.boards || []).slice(0, 3).join(', '))}</div>`,
        },
        {
          key: 'visitor_id', label: '整批改标', sortable: false,
          render: (r) => {
            const defTarget = r.traffic_class === 'external' ? 'ai_test' : 'external';
            const opts = RECLASSIFY_OPTIONS.map((o) =>
              `<option value="${o.val}" ${o.val === defTarget ? 'selected' : ''}>${esc(o.label)}</option>`
            ).join('');
            return `<div class="inline-edit" style="flex-wrap:nowrap">
              <select class="vis-tc" style="width:118px">${opts}</select>
              <button type="button" class="btn btn-xs btn-purple vis-reclass" data-vid="${esc(r.visitor_id)}" data-short="${esc(r.visitor_short)}">改标</button>
            </div>`;
          },
        },
      ],
      rows: d.visitor_clusters || [],
      pageSize: 15,
      emptyText: '当前流量筛选下暂无有访客标识的编译聚类（可把顶部切换为「全部流量」）',
      onRender: (wrap) => {
        wrap.querySelectorAll('.vis-reclass').forEach((btn) => {
          btn.addEventListener('click', async () => {
            const sel = btn.closest('.inline-edit').querySelector('.vis-tc');
            const targetClass = sel.value;
            const targetLabel = sel.selectedOptions[0].text;
            if (!confirm(`确认将访客 ${btn.dataset.short} 的全部历史编译与访问统一改标为「${targetLabel}」？`)) return;
            try {
              const res = await apiPost('reclassify', {
                scope: 'visitor',
                target_id: btn.dataset.vid,
                new_class: targetClass,
                reason: '访客聚类整批纠偏',
              });
              showToast(`已整批改标：更新 ${res.facts_updated} 条编译、${res.events_updated} 条事件`);
              loadCurrentView();
            } catch (err) { showToast('改标失败：' + err.message); }
          });
        });
      },
    });
    return;
  }

  // Tab 3: AI Test Setup & Anti-Pollution Token Generator
  host.innerHTML = `
    <div class="step-grid">
      <div class="step-card">
        <div class="step-num">1</div>
        <div class="step-title">AI 浏览器测试（零误伤推荐）</div>
        <div class="step-desc">在下方生成「AI 专用测试链接」发给 Antigravity / Codex / Claude。AI 浏览器打开一次后，服务端会自动写入 <b>HttpOnly 加密 Cookie</b> 并跳回主页，随后所有访问、编译、烧录都会精准归入 <b>AI 测试流量</b>。</div>
      </div>
      <div class="step-card">
        <div class="step-num">2</div>
        <div class="step-title">脚本 / API / 压测自动识别</div>
        <div class="step-desc">curl、Python、Playwright、HeadlessChrome 及常见 AI Agent 的 User-Agent 已被服务端自动识别；高可信场景可在请求头带上 <b>X-ACBE-Traffic-Token</b>（HMAC 防伪签名），普通用户无法伪造。</div>
      </div>
      <div class="step-card">
        <div class="step-num">3</div>
        <div class="step-title">事后零残留一键纠偏</div>
        <div class="step-desc">如果哪次 AI 测试忘了带链接或使用了普通 Chrome，切到「访客与 AI 会话溯源」标签，即可按设备/无 PV/高频重编线索一键整批改标，历史日汇总同步刷新。</div>
      </div>
    </div>

    <div class="card card-zone-sim">
      <div class="card-head">
        <div class="card-title-wrap">
          <h2 class="card-title">生成加密签名测试凭证（AI 测试 / 自动化压测 / 缓存预热）</h2>
          <div class="card-sub">使用服务端 ACBE_SESSION_SECRET 签发，带有效期且自动记入管理员审计日志</div>
        </div>
      </div>
      <div class="form-grid" style="max-width:740px;grid-template-columns:minmax(270px,1.45fr) minmax(200px,1fr)">
        <label class="field">
          <span>测试流量类别</span>
          <select id="tkClassSel">
            <option value="ai_test">AI 测试流量 (ai_test · 附带浏览器直达链接)</option>
            <option value="automated_test">自动化回归 / 压测 (automated_test)</option>
            <option value="warmup">系统缓存预热 (warmup)</option>
          </select>
        </label>
        <label class="field">
          <span>凭证有效期</span>
          <select id="tkHoursSel">
            <option value="2">2 小时（临时单次测试）</option>
            <option value="24" selected>24 小时（推荐）</option>
            <option value="168">7 天（长期调试）</option>
            <option value="720">30 天（CI/定时回归）</option>
          </select>
        </label>
      </div>
      <div class="form-actions">
        <button type="button" class="btn btn-sm btn-purple" id="tkGenBtn">生成签名测试凭证</button>
      </div>

      <div id="tkOutput" style="margin-top:14px"></div>
    </div>
  `;

  const renderTokenOutput = (res) => {
    const out = $('tkOutput');
    if (!out || !res) return;
    out.innerHTML = `
      <div style="padding:14px 16px;border-radius:10px;background:var(--surface-alt);border:1px solid var(--border)">
        <div style="display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:8px;margin-bottom:8px">
          <div>${trafficBadge(res.traffic_class, res.label)} <span class="soft" style="font-size:12px;margin-left:6px">有效期至：${esc(res.expires_at)}</span></div>
        </div>
        ${res.browser_url ? `
          <div class="code-block-head">
            <span>① AI 浏览器直达测试链接（打开后自动写入 AI 隔离 Cookie 并跳回主页）</span>
            <button type="button" class="btn btn-xs btn-primary" data-copy="url">复制链接</button>
          </div>
          <div class="code-box">${esc(res.browser_url)}</div>

          <div class="code-block-head">
            <span>② 发给 AI 的一句话指令（直接粘贴到聊天框即可）</span>
            <button type="button" class="btn btn-xs btn-purple" data-copy="prompt">复制提示词</button>
          </div>
          <div class="code-box">${esc(res.ai_prompt)}</div>
        ` : ''}

        <div class="code-block-head">
          <span>${res.browser_url ? '③' : '①'} API / curl / 脚本请求头</span>
          <button type="button" class="btn btn-xs btn-ghost" data-copy="header">复制请求头</button>
        </div>
        <div class="code-box">${esc(res.header_line)}</div>

        ${res.browser_url ? `
          <div class="soft" style="font-size:11.5px;margin-top:10px">
            测试完成后如需退出本浏览器的 AI 标记，访问 <span class="mono">${esc(res.clear_url)}</span> 即可立即清除。
          </div>
        ` : ''}
      </div>
    `;
    out.querySelector('[data-copy="url"]')?.addEventListener('click', () => copyText(res.browser_url, '已复制 AI 浏览器测试链接'));
    out.querySelector('[data-copy="prompt"]')?.addEventListener('click', () => copyText(res.ai_prompt, '已复制 AI 测试提示词'));
    out.querySelector('[data-copy="header"]')?.addEventListener('click', () => copyText(res.header_line, '已复制 HTTP 请求头'));
  };

  if (state.lastTokenRes) renderTokenOutput(state.lastTokenRes);

  $('tkGenBtn').addEventListener('click', async () => {
    try {
      const res = await apiPost('traffic-token', {
        traffic_class: $('tkClassSel').value,
        hours: Number($('tkHoursSel').value),
      });
      state.lastTokenRes = res;
      renderTokenOutput(res);
      showToast('已生成防伪签名测试凭证');
    } catch (err) {
      showToast('生成失败：' + err.message);
    }
  });
}

// ==================== Module 3: Growth & Retention ====================
async function renderGrowth(root) {
  const d = await apiGet('growth');
  updateTopbarMeta(d.range);
  const fmtRet = (v) => (v === null || v === undefined ? '未满期' : `${Number(v).toFixed(1)}%`);

  root.innerHTML = `
    <!-- Clean 4-col KPI Grid -->
    <div class="kpi-grid">
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">DAU / WAU / MAU ${tip('dau_mau')}</span></div>
        <div class="kpi-val">${fmtNum(d.dau)} <small>/ ${fmtNum(d.wau)} / ${fmtNum(d.mau)}</small></div>
        <div class="kpi-sub">粘性 DAU÷MAU = <b>${Number(d.stickiness_pct).toFixed(1)}%</b></div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">次日 / 7日 / 30日留存 ${tip('cohort')}</span></div>
        <div class="kpi-val">${fmtRet(d.d1_retention_pct)} <small>/ ${fmtRet(d.d7_retention_pct)} / ${fmtRet(d.d30_retention_pct)}</small></div>
        <div class="kpi-sub">仅统计已满观察期的首访队列</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">高频 / 重度用户</span></div>
        <div class="kpi-val">${fmtNum(d.frequent_users)} <small>/ ${fmtNum(d.heavy_users)}</small></div>
        <div class="kpi-sub">最长连续使用 ${fmtNum(d.max_streak_days)} 天 · 区间编译访客 ${fmtNum(d.range_build_users)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">单次访问停留时长</span></div>
        <div class="kpi-val">${fmtSec(d.p50_session_sec)}</div>
        <div class="kpi-sub">均值 ${fmtSec(d.avg_session_sec)} · P90 ${fmtSec(d.p90_session_sec)}</div>
      </div>
    </div>

    <!-- Compact User Funnel Strip -->
    <div class="live-strip">
      <div class="live-strip-items">
        <span class="live-kv">区间访客 <strong>${fmtNum(d.range_visitors)}</strong></span>
        <span class="soft">→</span>
        <span class="live-kv">产生会话 <strong>${fmtNum(d.range_sessions)}</strong></span>
        <span class="soft">→</span>
        <span class="live-kv">有效活跃 <strong>${fmtNum(d.range_active_users)}</strong></span>
        <span class="soft">→</span>
        <span class="live-kv">提交编译 <strong>${fmtNum(d.range_build_users)}</strong></span>
      </div>
      <span class="soft" style="font-size:11.5px">口径：第一方匿名浏览器标识</span>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">新增与回访每日趋势</h2><span class="card-sub">堆叠柱状图</span></div>
        <div id="grDailyChart"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">7 日滚动流失趋势 ${tip('churn')}</h2><span class="card-sub">前 7 天活跃者在近 7 天未回访比例</span></div>
        <div id="grChurnChart"></div>
      </div>
    </div>

    <div class="grid-3">
      <div class="card"><div class="card-head"><h2 class="card-title">编译频率分布</h2></div><div id="grFreq"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">会话停留时长分布</h2></div><div id="grDur"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">连续使用天数分布</h2></div><div id="grStreak"></div></div>
    </div>

    <div class="card">
      <div class="card-head">
        <h2 class="card-title">首访日期留存队列矩阵 (Cohort) ${tip('cohort')}</h2>
        <span class="card-sub">未满观察期严格标注「未满期」，绝不显示为 0%</span>
      </div>
      <div class="table-wrap" id="grCohortTable"></div>
    </div>

    <div class="footnote"><span>${esc(d.disclaimer)}</span></div>
  `;

  const dg = d.daily_growth || [];
  renderBarChart($('grDailyChart'), {
    labels: dg.map((x) => x.label),
    stacked: true,
    series: [
      { name: '新增访客', data: dg.map((x) => x.new_users), color: PALETTE[0] },
      { name: '回访访客', data: dg.map((x) => x.returning_users), color: PALETTE[1] },
    ],
  });

  const ch = (d.churn_trend || []).filter((x) => x.churn_rate_pct !== null);
  renderLineChart($('grChurnChart'), {
    labels: ch.map((x) => x.label),
    unit: '%',
    series: [{ name: '7日流失率', data: ch.map((x) => x.churn_rate_pct), color: PALETTE[4] }],
  });

  renderHBarList($('grFreq'), (d.frequency_distribution || []).map((x) => ({ label: x.bucket, value: x.users, sub: `${x.pct}%` })));
  renderHBarList($('grDur'), (d.duration_distribution || []).map((x) => ({ label: x.bucket, value: x.users, sub: `${x.pct}%` })));
  renderHBarList($('grStreak'), (d.streak_distribution || []).map((x) => ({ label: x.bucket, value: x.users, sub: `${x.pct}%` })));

  const heatBg = (pct) => {
    const alpha = Math.min(0.42, Math.max(0.06, Number(pct) / 140));
    return `background:rgba(13,148,136,${alpha.toFixed(2)})`;
  };
  const cohorts = d.cohorts || [];
  const renderCell = (mature, users, pct) => {
    if (!mature) return `<td class="cohort-cell cohort-immature">未满期</td>`;
    return `<td class="cohort-cell" style="${heatBg(pct)}">${Number(pct).toFixed(1)}% <small class="muted">(${users})</small></td>`;
  };
  $('grCohortTable').innerHTML = cohorts.length
    ? `<table class="ops-table">
        <thead><tr><th>首访日期 (北京)</th><th class="num">队列人数</th><th style="text-align:center">次日留存 (D+1)</th><th style="text-align:center">7日留存 (D+7)</th><th style="text-align:center">30日留存 (D+30)</th></tr></thead>
        <tbody>${cohorts.map((c) => `<tr>
          <td class="mono">${esc(c.cohort_day)}</td>
          <td class="num"><b>${fmtNum(c.cohort_size)}</b></td>
          ${renderCell(c.d1_mature, c.d1_users, c.d1_pct)}
          ${renderCell(c.d7_mature, c.d7_users, c.d7_pct)}
          ${renderCell(c.d30_mature, c.d30_users, c.d30_pct)}
        </tr>`).join('')}</tbody>
      </table>`
    : '<div class="empty-box">所选区间内暂无首访队列数据</div>';
}

// ==================== Module 4: Traffic Sources & Collapsible UTM Generator ====================
async function renderSources(root) {
  const d = await apiGet('sources');
  updateTopbarMeta(d.range);

  root.innerHTML = `
    <div class="grid-2-1">
      <div class="card">
        <div class="card-head">
          <div class="card-title-wrap">
            <h2 class="card-title">各渠道访客与编译转化明细</h2>
            <div class="card-sub">点击渠道名可下钻详细引荐与活动</div>
          </div>
          <button type="button" class="btn btn-xs btn-primary" id="toggleUtmFormBtn">${state.showUtmForm ? '收起生成器' : '+ 创建推广链接 (UTM)'}</button>
        </div>
        <div id="srcChannelTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">渠道访客分布</h2></div>
        <div id="srcDonut"></div>
      </div>
    </div>

    <div class="card" id="utmPanel" ${state.showUtmForm ? '' : 'hidden'}>
      <div class="card-head">
        <div class="card-title-wrap">
          <h2 class="card-title">推广链接生成器 (UTM) ${tip('utm')}</h2>
          <div class="card-sub">投放到闲鱼、微信群、B站、GitHub 后自动追踪真实编译转化</div>
        </div>
        <div style="display:flex;gap:6px;flex-wrap:wrap" id="utmPresets">
          <button type="button" class="btn btn-xs btn-ghost" data-p="xianyu|listing|esp32_free">闲鱼商品页</button>
          <button type="button" class="btn btn-xs btn-ghost" data-p="wechat|group|arduino_study">微信技术群</button>
          <button type="button" class="btn btn-xs btn-ghost" data-p="qq|group|maker_club">QQ 交流群</button>
          <button type="button" class="btn btn-xs btn-ghost" data-p="bilibili|video|otg_demo">B站简介</button>
          <button type="button" class="btn btn-xs btn-ghost" data-p="github|readme|open_source">GitHub</button>
        </div>
      </div>
      <form id="utmForm">
        <div class="form-grid">
          <label class="field"><span>链接备注名称 *</span><input id="utmLabel" placeholder="例如：闲鱼-ESP32免装IDE" required maxlength="80" /></label>
          <label class="field"><span>utm_source (来源) *</span><input id="utmSource" placeholder="xianyu / wechat / bilibili" required maxlength="64" /></label>
          <label class="field"><span>utm_medium (媒介)</span><input id="utmMedium" placeholder="listing / group / video" maxlength="64" /></label>
          <label class="field"><span>utm_campaign (活动)</span><input id="utmCampaign" placeholder="2026_q4_promo" maxlength="80" /></label>
          <label class="field"><span>utm_content (素材)</span><input id="utmContent" placeholder="cover_a / comment_top" maxlength="80" /></label>
          <label class="field"><span>落地页路径</span><input id="utmPath" value="/" maxlength="80" /></label>
        </div>
        <div class="code-box" style="margin-top:10px" id="utmPreview">${esc(state.origin)}/</div>
        <div class="form-actions">
          <button type="submit" class="btn btn-sm btn-primary">保存并复制链接</button>
          <button type="button" class="btn btn-sm btn-ghost" id="utmCopyPreviewBtn">仅复制预览</button>
        </div>
      </form>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">外部引荐域名排行</h2></div>
        <div id="srcRefTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">UTM 活动归因效果 ${tip('utm')}</h2></div>
        <div id="srcUtmTable"></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">已保存的推广链接库</h2></div>
      <div id="srcSavedLinks"></div>
    </div>

    <div class="footnote"><span>${esc(d.disclaimer)}</span></div>
  `;

  $('toggleUtmFormBtn').addEventListener('click', () => {
    state.showUtmForm = !state.showUtmForm;
    $('utmPanel').hidden = !state.showUtmForm;
    $('toggleUtmFormBtn').textContent = state.showUtmForm ? '收起生成器' : '+ 创建推广链接 (UTM)';
  });

  renderDonutChart($('srcDonut'), (d.channels || []).map((c) => ({ label: c.label, value: c.visitors })), { centerLabel: '渠道 UV' });

  const updatePreview = () => {
    const q = new URLSearchParams();
    if ($('utmSource').value.trim()) q.set('utm_source', $('utmSource').value.trim());
    if ($('utmMedium').value.trim()) q.set('utm_medium', $('utmMedium').value.trim());
    if ($('utmCampaign').value.trim()) q.set('utm_campaign', $('utmCampaign').value.trim());
    if ($('utmContent').value.trim()) q.set('utm_content', $('utmContent').value.trim());
    const p = ($('utmPath').value.trim() || '/').startsWith('/') ? ($('utmPath').value.trim() || '/') : '/';
    $('utmPreview').textContent = `${state.origin}${p}${q.toString() ? '?' + q.toString() : ''}`;
  };
  ['utmSource', 'utmMedium', 'utmCampaign', 'utmContent', 'utmPath'].forEach((id) => $(id).addEventListener('input', updatePreview));
  $('utmPresets').querySelectorAll('button').forEach((b) => {
    b.addEventListener('click', () => {
      const [src, med, camp] = b.dataset.p.split('|');
      $('utmLabel').value = b.textContent;
      $('utmSource').value = src;
      $('utmMedium').value = med;
      $('utmCampaign').value = camp;
      updatePreview();
    });
  });
  $('utmCopyPreviewBtn').addEventListener('click', () => copyText($('utmPreview').textContent, '已复制推广链接'));
  $('utmForm').addEventListener('submit', async (e) => {
    e.preventDefault();
    try {
      const res = await apiPost('utm-links', {
        action: 'create',
        label: $('utmLabel').value.trim(),
        utm_source: $('utmSource').value.trim(),
        utm_medium: $('utmMedium').value.trim(),
        utm_campaign: $('utmCampaign').value.trim(),
        utm_content: $('utmContent').value.trim(),
        target_path: $('utmPath').value.trim() || '/',
      });
      copyText(res.full_url, '已保存并复制推广链接！');
      state.showUtmForm = false;
      loadCurrentView();
    } catch (err) { showToast('保存失败：' + err.message); }
  });

  renderDataTable($('srcChannelTable'), {
    columns: [
      { key: 'label', label: '来源渠道', render: (r) => `<span class="clickable" data-ch="${esc(r.channel)}">${esc(r.label)}</span>` },
      { key: 'visitors', label: 'UV', num: true, render: (r) => `<b>${fmtNum(r.visitors)}</b>` },
      { key: 'share_pct', label: '占比', num: true, render: (r) => `${r.share_pct}%` },
      { key: 'builders', label: '编译访客', num: true },
      { key: 'conversion_pct', label: '转化率', num: true, render: (r) => `<span class="tag tag-accent">${r.conversion_pct}%</span>` },
      { key: 'builds', label: '编译', num: true },
      { key: 'flash_successes', label: '烧录✓', num: true },
    ],
    rows: d.channels || [],
    searchable: false,
    onRender: (wrap) => {
      wrap.querySelectorAll('[data-ch]').forEach((el) => {
        el.addEventListener('click', () => openDrilldown('channel', el.dataset.ch));
      });
    },
  });

  renderDataTable($('srcRefTable'), {
    columns: [
      { key: 'domain', label: '引荐域名', render: (r) => `<span class="mono">${esc(r.domain)}</span>` },
      { key: 'visitors', label: 'UV', num: true },
      { key: 'builders', label: '编译访客', num: true },
      { key: 'conversion_pct', label: '转化%', num: true, render: (r) => `${r.conversion_pct}%` },
    ],
    rows: d.referrers || [],
    emptyText: '暂无外部引荐记录',
  });

  renderDataTable($('srcUtmTable'), {
    columns: [
      { key: 'utm_source', label: 'Source' },
      { key: 'utm_medium', label: 'Medium' },
      { key: 'utm_campaign', label: 'Campaign' },
      { key: 'visitors', label: 'UV', num: true },
      { key: 'builders', label: '编译访客', num: true },
      { key: 'conversion_pct', label: '转化%', num: true, render: (r) => `${r.conversion_pct}%` },
    ],
    rows: d.utm_campaigns || [],
    emptyText: '暂无 UTM 投放访问记录',
  });

  renderDataTable($('srcSavedLinks'), {
    columns: [
      { key: 'label', label: '推广名称' },
      { key: 'utm_source', label: 'Source / Campaign', render: (r) => `${esc(r.utm_source)}${r.utm_campaign ? ' · ' + esc(r.utm_campaign) : ''}` },
      { key: 'full_url', label: '完整推广链接', render: (r) => `<span class="mono" style="word-break:break-all">${esc(r.full_url)}</span>` },
      { key: 'created_at', label: '创建时间' },
      {
        key: 'id', label: '操作', sortable: false, render: (r) =>
          `<div class="inline-edit"><button type="button" class="btn btn-xs btn-ghost utm-copy" data-url="${esc(r.full_url)}">复制</button>` +
          `<button type="button" class="btn btn-xs btn-danger utm-del" data-id="${r.id}">删</button></div>`,
      },
    ],
    rows: d.saved_links || [],
    emptyText: '尚未创建推广链接',
    onRender: (wrap) => {
      wrap.querySelectorAll('.utm-copy').forEach((b) => {
        b.addEventListener('click', () => copyText(b.dataset.url, '已复制链接'));
      });
      wrap.querySelectorAll('.utm-del').forEach((b) => {
        b.addEventListener('click', async () => {
          if (!confirm('确认删除该推广链接记录？')) return;
          await apiPost('utm-links', { action: 'delete', id: Number(b.dataset.id) });
          showToast('已删除');
          loadCurrentView();
        });
      });
    },
  });
}

// ==================== Module 5: User Device Profile ====================
async function renderDevices(root) {
  const d = await apiGet('devices');
  updateTopbarMeta(d.range);
  const cap = d.capabilities || {};

  root.innerHTML = `
    <div class="kpi-grid kpi-grid-3">
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">WebSerial 支持率 ${tip('webserial')}</span></div>
        <div class="kpi-val">${Number(cap.webserial_pct || 0).toFixed(1)}<small>%</small></div>
        <div class="kpi-sub">支持 ${fmtNum(cap.webserial_yes)} · 不支持 ${fmtNum(cap.webserial_no)} · 未上报 ${fmtNum(cap.webserial_unknown)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">WebUSB (OTG) 支持率 ${tip('webusb')}</span></div>
        <div class="kpi-val">${Number(cap.webusb_pct || 0).toFixed(1)}<small>%</small></div>
        <div class="kpi-sub">支持 ${fmtNum(cap.webusb_yes)} · 不支持 ${fmtNum(cap.webusb_no)} · 未上报 ${fmtNum(cap.webusb_unknown)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">已捕获设备兼容故障</span></div>
        <div class="kpi-val">${fmtNum((d.compat_issues || []).reduce((a, b) => a + b.events, 0))}</div>
        <div class="kpi-sub">按终端 / 系统 / 浏览器 / 错误码聚类</div>
      </div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">终端形态占比（电脑 / 手机 / 平板）</h2></div>
        <div id="devTypeDonut"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">移动端 vs 桌面端访问趋势</h2></div>
        <div id="devTrendChart"></div>
      </div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">操作系统与编译/烧录成功率</h2></div>
        <div id="devOSTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">浏览器与编译/烧录成功率</h2></div>
        <div id="devBrowserTable"></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">设备连接与烧录兼容性故障排行</h2><span class="card-sub">来自真实连接/烧录失败事件</span></div>
      <div id="devCompatTable"></div>
    </div>

    <div class="footnote"><span>${esc(d.disclaimer)}</span></div>
  `;

  renderDonutChart($('devTypeDonut'), (d.device_types || []).map((x) => ({ label: x.label, value: x.visitors })), { centerLabel: '终端 UV' });
  const tr = d.trend || [];
  renderBarChart($('devTrendChart'), {
    labels: tr.map((x) => x.label),
    stacked: true,
    series: [
      { name: '电脑端', data: tr.map((x) => x.desktop), color: PALETTE[0] },
      { name: '手机端', data: tr.map((x) => x.mobile), color: PALETTE[1] },
      { name: '平板端', data: tr.map((x) => x.tablet), color: PALETTE[2] },
      { name: '未知', data: tr.map((x) => x.unknown), color: '#94a3b8' },
    ],
  });

  const devCols = [
    { key: 'label', label: '名称' },
    { key: 'visitors', label: 'UV', num: true },
    { key: 'share_pct', label: '占比', num: true, render: (r) => `${r.share_pct}%` },
    { key: 'builds', label: '编译', num: true },
    { key: 'build_success_rate', label: '编译成功%', num: true, render: (r) => `${r.build_success_rate}%` },
    { key: 'flash_success_rate', label: '烧录成功%', num: true, render: (r) => (r.flash_starts > 0 ? `${r.flash_success_rate}% (${r.flash_successes})` : '—') },
  ];
  renderDataTable($('devOSTable'), { columns: devCols, rows: d.os_families || [], searchable: false });
  renderDataTable($('devBrowserTable'), { columns: devCols, rows: d.browsers || [], searchable: false });
  renderDataTable($('devCompatTable'), {
    columns: [
      { key: 'device_type', label: '终端' },
      { key: 'os_family', label: '系统' },
      { key: 'browser', label: '浏览器' },
      { key: 'event_name', label: '阶段', render: (r) => r.event_name === 'flash_failed' ? '<span class="tag tag-red">烧录失败</span>' : '<span class="tag tag-amber">连接失败</span>' },
      { key: 'error_code', label: '错误分类', render: (r) => `<span class="mono">${esc(r.error_code)}</span>` },
      { key: 'unique_users', label: '影响用户', num: true },
      { key: 'events', label: '次数', num: true },
    ],
    rows: d.compat_issues || [],
    emptyText: '所选时段内暂无设备连接/烧录报错',
  });
}

// ==================== Module 6: Boards Analysis ====================
async function renderBoards(root) {
  const d = await apiGet('boards');
  updateTopbarMeta(d.range);

  root.innerHTML = `
    <div class="kpi-grid kpi-grid-3">
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">区间总编译次数 ${tip('builds')}</span></div>
        <div class="kpi-val">${fmtNum(d.total_builds)}</div>
        <div class="kpi-sub">覆盖白名单全 9 款开发板</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">分体加速占比 ${tip('split_link')}</span></div>
        <div class="kpi-val">${Number(d.split_link_pct).toFixed(1)}<small>%</small></div>
        <div class="kpi-sub">Split-Link ${fmtNum(d.split_link_total)} · 标准全链接 ${fmtNum(d.standard_link_total)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">成品缓存秒出 ${tip('cache_hit')}</span></div>
        <div class="kpi-val">${fmtNum(d.cache_hit_total)}</div>
        <div class="kpi-sub">免编译直接验签交付</div>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">开发板综合排行</h2><span class="card-sub">点击板卡名下钻参数与内核</span></div>
      <div id="bdMainTable"></div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">AVR / Xtensa / RISC-V 架构占比</h2></div>
        <div id="bdArchDonut"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">ESP32 Arduino Core 版本分布</h2></div>
        <div id="bdCoreTable"></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">各架构冷编耗时 P95 趋势 (ms) ${tip('p95')}</h2></div>
      <div id="bdLatencyChart"></div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">Flash / PSRAM / 分区表配置热度</h2></div>
        <div id="bdOptionsTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">新增开发板需求排行</h2><span class="card-sub">来自问卷与需求池</span></div>
        <div id="bdDemandTable"></div>
      </div>
    </div>
  `;

  renderDataTable($('bdMainTable'), {
    columns: [
      { key: 'board_name', label: '开发板', render: (r) => `<span class="clickable" data-b="${esc(r.base_fqbn)}">${esc(r.board_name)}</span>` },
      { key: 'arch_pool', label: '架构池' },
      { key: 'unique_users', label: '独立用户', num: true },
      { key: 'builds', label: '编译数', num: true, render: (r) => `<b>${fmtNum(r.builds)}</b>` },
      { key: 'success_rate', label: '成功率', num: true, render: (r) => `<span class="tag ${r.success_rate >= 85 ? 'tag-green' : 'tag-amber'}">${r.success_rate}%</span>` },
      { key: 'p50_compile_ms', labelHTML: `P50 ${tip('p50')}`, num: true, render: (r) => fmtMS(r.p50_compile_ms) },
      { key: 'p95_compile_ms', labelHTML: `P95 ${tip('p95')}`, num: true, render: (r) => fmtMS(r.p95_compile_ms) },
      { key: 'split_link_pct', labelHTML: `分体加速 ${tip('split_link')}`, num: true, render: (r) => `${r.split_link_pct}%` },
      { key: 'cache_hit_rate', labelHTML: `缓存命中 ${tip('cache_hit')}`, num: true, render: (r) => `${r.cache_hit_rate}%` },
      { key: 'flash_success_rate', label: '烧录成功%', num: true, render: (r) => r.flash_starts > 0 ? `${r.flash_success_rate}% (${r.flash_successes}/${r.flash_starts})` : '—' },
    ],
    rows: d.boards || [],
    onRender: (wrap) => {
      wrap.querySelectorAll('[data-b]').forEach((el) => {
        el.addEventListener('click', () => openDrilldown('board', el.dataset.b));
      });
    },
  });

  renderDonutChart($('bdArchDonut'), (d.arch_share || []).map((a) => ({ label: a.label, value: a.builds })), { centerLabel: '总编译' });

  renderDataTable($('bdCoreTable'), {
    columns: [
      { key: 'core_version', label: 'ESP32 Core 版本', render: (r) => `<span class="tag tag-blue">${esc(r.core_version)}</span>` },
      { key: 'builds', label: '编译数', num: true },
      { key: 'share_pct', label: '占比', num: true, render: (r) => `${r.share_pct}%` },
      { key: 'unique_users', label: '独立用户', num: true },
      { key: 'success_rate', label: '成功率', num: true, render: (r) => `${r.success_rate}%` },
      { key: 'p95_ms', labelHTML: `冷编 P95 ${tip('p95')}`, num: true, render: (r) => fmtMS(r.p95_ms) },
    ],
    rows: d.core_versions || [],
    searchable: false,
  });

  const lt = d.latency_trend || [];
  renderLineChart($('bdLatencyChart'), {
    labels: lt.map((x) => x.label),
    unit: 'ms',
    series: [
      { name: '全板 P95', data: lt.map((x) => x.all_p95_ms), color: PALETTE[0] },
      { name: '全板 P50', data: lt.map((x) => x.all_p50_ms), color: PALETTE[1] },
      { name: 'Xtensa P95', data: lt.map((x) => x.xtensa_p95_ms), color: PALETTE[2] },
      { name: 'RISC-V P95', data: lt.map((x) => x.riscv_p95_ms), color: PALETTE[3] },
      { name: 'AVR P95', data: lt.map((x) => x.avr_p95_ms), color: PALETTE[6] },
    ],
  });

  renderDataTable($('bdOptionsTable'), {
    columns: [
      { key: 'board_name', label: '开发板' },
      { key: 'options_summary', label: '配置参数组合', render: (r) => `<span class="mono">${esc(r.options_summary)}</span>` },
      { key: 'builds', label: '次数', num: true },
      { key: 'unique_users', label: '独立用户', num: true },
      { key: 'success_rate', label: '成功率', num: true, render: (r) => `${r.success_rate}%` },
    ],
    rows: d.popular_options || [],
    pageSize: 8,
  });

  renderDataTable($('bdDemandTable'), {
    columns: [
      { key: 'board_text', label: '用户呼声板卡型号' },
      { key: 'source', label: '来源' },
      { key: 'count', label: '提及数', num: true },
      { key: 'latest_at', label: '最近时间' },
    ],
    rows: d.new_board_demands || [],
    searchable: false,
    emptyText: '暂无新增开发板申请',
  });
}

// ==================== Module 7: Library Ecosystem & Missing Libraries (Sub-Tabbed) ====================
async function renderLibraries(root) {
  const d = await apiGet('libraries', { status: state.reqStatus, q: state.reqQuery });
  updateTopbarMeta(d.range);

  const pendingReqs = (d.requests || []).filter((x) => x.status === 'pending').length;

  root.innerHTML = `
    <div class="subtabs-bar">
      <div class="subtabs" id="libSubtabs">
        <button type="button" class="subtab-btn ${state.libTab === 'diag' ? 'active' : ''}" data-tab="diag">缺失库与失败诊断 (${fmtNum((d.missing_headers || []).length)})</button>
        <button type="button" class="subtab-btn ${state.libTab === 'eco' ? 'active' : ''}" data-tab="eco">热门库与板卡矩阵 (${fmtNum((d.top_libraries || []).length)})</button>
        <button type="button" class="subtab-btn ${state.libTab === 'requests' ? 'active' : ''}" data-tab="requests">用户库申请管理 (${fmtNum(d.total_requests)}${pendingReqs ? ` · 待审${pendingReqs}` : ''})</button>
      </div>
      <span class="soft" style="font-size:12px">防误判三维度去重 ${tip('unique_builds')}</span>
    </div>
    <div id="libTabHost"></div>
  `;

  $('libSubtabs').querySelectorAll('.subtab-btn').forEach((b) => {
    b.addEventListener('click', () => {
      if (state.libTab === b.dataset.tab) return;
      state.libTab = b.dataset.tab;
      const host = $('libTabHost');
      renderLibTab(host, d);
      animateSubtabHost(host);
      $('libSubtabs').querySelectorAll('.subtab-btn').forEach((x) => x.classList.toggle('active', x.dataset.tab === state.libTab));
      syncSlidingThumb($('libSubtabs'), '.subtab-btn.active', 'subtab-thumb');
    });
  });

  renderLibTab($('libTabHost'), d);
}

function renderLibTab(host, d) {
  if (state.libTab === 'diag') {
    host.innerHTML = `
      <div class="grid-2">
        <div class="card">
          <div class="card-head"><h2 class="card-title">失败原因智能归类</h2><span class="card-sub">区分缺库 / 选错板 / 架构冲突 / 代码错</span></div>
          <div id="libFailDonut"></div>
        </div>
        <div class="card">
          <div class="card-head"><h2 class="card-title">失败归类三维度对照 ${tip('unique_builds')}</h2></div>
          <div id="libFailCatTable"></div>
        </div>
      </div>

      <div class="card">
        <div class="card-head">
          <h2 class="card-title">缺失头文件排行榜（点击头文件下钻板卡与内核）</h2>
          <span class="card-sub">按独立受影响用户数降序，防止单人反复提交干扰</span>
        </div>
        <div id="libMissingTable"></div>
      </div>

      <div class="card">
        <div class="card-head"><h2 class="card-title">不兼容库 / 选错开发板 / Core 版本冲突排行</h2></div>
        <div id="libIncompatTable"></div>
      </div>
    `;

    renderDonutChart($('libFailDonut'), (d.failure_categories || []).map((c) => ({ label: c.label, value: c.total_failures })), { centerLabel: '总失败' });

    renderDataTable($('libFailCatTable'), {
      columns: [
        { key: 'label', label: '诊断类别' },
        { key: 'total_failures', label: '总失败次', num: true },
        { key: 'unique_users', labelHTML: `独立用户 ${tip('unique_builds')}`, num: true, render: (r) => `<b>${fmtNum(r.unique_users)}</b>` },
        { key: 'unique_builds', label: '独立构建指纹', num: true },
        { key: 'share_pct', label: '占比', num: true, render: (r) => `${r.share_pct}%` },
      ],
      rows: d.failure_categories || [],
      searchable: false,
    });

    renderDataTable($('libMissingTable'), {
      columns: [
        { key: 'header', label: '缺失头文件', render: (r) => `<span class="clickable mono" data-mh="${esc(r.header)}">${esc(r.header)}</span>` },
        { key: 'category_label', label: '判定类别', render: (r) => `<span class="tag ${r.category === 'missing_library' ? 'tag-red' : 'tag-amber'}">${esc(r.category_label)}</span>` },
        { key: 'unique_users', labelHTML: `独立受影响用户 ${tip('unique_builds')}`, num: true, render: (r) => `<b>${fmtNum(r.unique_users)}</b>` },
        { key: 'unique_builds', label: '独立构建数', num: true },
        { key: 'total_failures', label: '总失败次', num: true },
        { key: 'affected_boards', label: '涉及开发板', render: (r) => esc((r.affected_boards || []).join(', ')) },
        { key: 'last_seen', label: '最近出现' },
      ],
      rows: d.missing_headers || [],
      emptyText: '区间内未捕获缺失头文件报错',
      onRender: (wrap) => {
        wrap.querySelectorAll('[data-mh]').forEach((el) => {
          el.addEventListener('click', () => openDrilldown('missing_header', el.dataset.mh));
        });
      },
    });

    renderDataTable($('libIncompatTable'), {
      columns: [
        { key: 'header', label: '涉及库 / 头文件', render: (r) => `<span class="mono">${esc(r.header)}</span>` },
        { key: 'category_label', label: '冲突类型', render: (r) => `<span class="tag tag-amber">${esc(r.category_label)}</span>` },
        { key: 'unique_users', label: '受影响用户', num: true },
        { key: 'unique_builds', label: '独立构建', num: true },
        { key: 'total_failures', label: '总失败', num: true },
        { key: 'affected_boards', label: '板卡', render: (r) => esc((r.affected_boards || []).join(', ')) },
      ],
      rows: d.incompatible_issues || [],
      pageSize: 10,
      emptyText: '暂无架构/内核不兼容报错',
    });
    return;
  }

  if (state.libTab === 'eco') {
    host.innerHTML = `
      <div class="card">
        <div class="card-head"><h2 class="card-title">热门库排行与环比增长</h2><span class="card-sub">点击库名下钻板卡分布</span></div>
        <div id="libTopTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">库 × 开发板组合矩阵 Top 30</h2></div>
        <div id="libMatrixTable"></div>
      </div>
    `;
    renderDataTable($('libTopTable'), {
      columns: [
        { key: 'library', label: '库名称', render: (r) => `<span class="clickable" data-lib="${esc(r.library)}">${esc(r.library)}</span>` },
        { key: 'builds', label: '使用次数', num: true },
        { key: 'unique_users', label: '独立用户', num: true },
        { key: 'growth_pct', label: '环比增长', num: true, render: (r) => r.growth_pct === null ? '<span class="soft">新增</span>' : `<span class="tag ${r.growth_pct >= 0 ? 'tag-green' : 'tag-red'}">${r.growth_pct >= 0 ? '+' : ''}${r.growth_pct}%</span>` },
        { key: 'success_rate', label: '成功率', num: true, render: (r) => `${r.success_rate}%` },
      ],
      rows: d.top_libraries || [],
      pageSize: 12,
      onRender: (wrap) => {
        wrap.querySelectorAll('[data-lib]').forEach((el) => {
          el.addEventListener('click', () => openDrilldown('library', el.dataset.lib));
        });
      },
    });
    renderDataTable($('libMatrixTable'), {
      columns: [
        { key: 'library', label: '库名' },
        { key: 'board_name', label: '开发板' },
        { key: 'builds', label: '编译次数', num: true },
        { key: 'unique_users', label: '独立用户', num: true },
        { key: 'success_rate', label: '成功率', num: true, render: (r) => `${r.success_rate}%` },
      ],
      rows: d.lib_board_matrix || [],
      pageSize: 12,
    });
    return;
  }

  // Tab 3: Library Requests Management
  host.innerHTML = `
    <div class="card">
      <div class="card-head">
        <h2 class="card-title">重复库申请聚合与需求热度排行</h2>
        <span class="card-sub">热度分 = 申请次数×4 + 同名缺库受影响用户×3 + 优先级加权</span>
      </div>
      <div id="libGroupTable"></div>
    </div>

    <div class="card">
      <div class="card-head">
        <h2 class="card-title">用户提交的库兼容申请（共 ${fmtNum(d.total_requests)} 份）</h2>
        <div class="inline-edit">
          <select id="libReqStatusSel">
            <option value="all" ${state.reqStatus === 'all' ? 'selected' : ''}>全部状态</option>
            <option value="pending" ${state.reqStatus === 'pending' ? 'selected' : ''}>待处理</option>
            <option value="reviewing" ${state.reqStatus === 'reviewing' ? 'selected' : ''}>处理中</option>
            <option value="supported" ${state.reqStatus === 'supported' ? 'selected' : ''}>已支持</option>
            <option value="declined" ${state.reqStatus === 'declined' ? 'selected' : ''}>暂不支持</option>
          </select>
          <input type="search" id="libReqSearchInp" value="${esc(state.reqQuery)}" placeholder="搜索库名/板卡/备注..." />
          <button type="button" class="btn btn-xs btn-primary" id="libReqFilterBtn">筛选</button>
        </div>
      </div>
      <div id="libReqTable"></div>
    </div>
  `;

  renderDataTable($('libGroupTable'), {
    columns: [
      { key: 'canonical_name', label: '聚合库名', render: (r) => `<b>${esc(r.canonical_name)}</b>` },
      { key: 'heat_score', label: '热度分', num: true, render: (r) => `<span class="tag tag-accent">${r.heat_score}</span>` },
      { key: 'request_count', label: '申请总数', num: true },
      { key: 'missing_header_users', label: '编译缺库用户', num: true },
      { key: 'status', label: '状态' },
      { key: 'boards', label: '涉及板卡', render: (r) => esc((r.boards || []).join(', ') || '—') },
      {
        key: 'canonical_id', label: '重复合并', sortable: false, render: (r) =>
          r.request_count > 1 && r.merged_count < r.request_count - 1
            ? `<button type="button" class="btn btn-xs btn-ghost lib-merge" data-key="${esc(r.normalized_key)}" data-id="${r.canonical_id}">合并重复项</button>`
            : '<span class="soft">—</span>',
      },
    ],
    rows: d.request_groups || [],
    searchable: false,
    emptyText: '暂无用户提交的库申请',
    onRender: (wrap) => {
      wrap.querySelectorAll('.lib-merge').forEach((b) => {
        b.addEventListener('click', async () => {
          const res = await apiPost('libraries', { action: 'merge', normalized_key: b.dataset.key, canonical_id: Number(b.dataset.id) });
          showToast(`已合并 ${res.merged || 0} 条重复申请`);
          loadCurrentView();
        });
      });
    },
  });

  $('libReqFilterBtn').addEventListener('click', () => {
    state.reqStatus = $('libReqStatusSel').value;
    state.reqQuery = $('libReqSearchInp').value.trim();
    loadCurrentView();
  });

  renderDataTable($('libReqTable'), {
    columns: [
      { key: 'id', label: 'ID', num: true },
      { key: 'library_name', label: '库名 / 链接', render: (r) => `<b>${esc(r.library_name)}</b>${r.merged_into_id ? ` <span class="tag">已合并#${r.merged_into_id}</span>` : ''}${r.repo_url ? `<br><a href="${esc(r.repo_url)}" target="_blank" rel="noopener noreferrer">${esc(r.repo_url)}</a>` : ''}` },
      { key: 'board', label: '板卡 / 内核', render: (r) => `${esc(r.board || '—')}${r.core_version ? ' · ' + esc(r.core_version) : ''}` },
      { key: 'note', label: '说明 / 联系', render: (r) => `${esc(r.note || '—')}${r.contact ? `<div class="soft">联系: ${esc(r.contact)}</div>` : ''}` },
      { key: 'created_at', label: '提交时间' },
      {
        key: 'status', label: '处理操作', sortable: false, render: (r) => `
          <div class="inline-edit">
            <select class="lr-st" data-id="${r.id}">
              <option value="pending" ${r.status === 'pending' ? 'selected' : ''}>待处理</option>
              <option value="reviewing" ${r.status === 'reviewing' ? 'selected' : ''}>处理中</option>
              <option value="supported" ${r.status === 'supported' ? 'selected' : ''}>已支持</option>
              <option value="declined" ${r.status === 'declined' ? 'selected' : ''}>暂不支持</option>
            </select>
            <select class="lr-pr" data-id="${r.id}">
              <option value="low" ${r.priority === 'low' ? 'selected' : ''}>低</option>
              <option value="medium" ${r.priority === 'medium' ? 'selected' : ''}>中</option>
              <option value="high" ${r.priority === 'high' ? 'selected' : ''}>高</option>
            </select>
            <input class="lr-note" data-id="${r.id}" value="${esc(r.admin_notes || '')}" placeholder="备注..." style="width:108px" />
            <button type="button" class="btn btn-xs btn-primary lr-save" data-id="${r.id}">保存</button>
            <button type="button" class="btn btn-xs btn-danger lr-del" data-id="${r.id}">删</button>
          </div>`,
      },
    ],
    rows: d.requests || [],
    searchable: false,
    emptyText: '暂无匹配的库兼容申请',
    onRender: (wrap) => {
      wrap.querySelectorAll('.lr-save').forEach((b) => {
        b.addEventListener('click', async () => {
          const w = b.closest('.inline-edit');
          await apiPost('libraries', {
            action: 'update', id: Number(b.dataset.id),
            status: w.querySelector('.lr-st').value,
            priority: w.querySelector('.lr-pr').value,
            admin_notes: w.querySelector('.lr-note').value,
          });
          showToast('库申请状态已更新');
          loadCurrentView();
        });
      });
      wrap.querySelectorAll('.lr-del').forEach((b) => {
        b.addEventListener('click', async () => {
          if (!confirm('确认永久删除该条库申请记录？')) return;
          await apiPost('libraries', { action: 'delete', id: Number(b.dataset.id) });
          showToast('已删除');
          loadCurrentView();
        });
      });
    },
  });
}

// ==================== Module 8: Product Funnel ====================
async function renderFunnel(root) {
  const d = await apiGet('funnel');
  updateTopbarMeta(d.range);
  const pc = d.post_compile || {};
  const topUsers = Math.max(1, (d.main_stages && d.main_stages[0]?.users) || 1);

  const stageRows = (list, barClass = '') => list.map((s, idx) => {
    const w = Math.min(100, Math.round((s.users / topUsers) * 100));
    const delay = Math.min(idx * 45, 270);
    return `<div class="funnel-row">
      <div style="font-weight:600;font-size:12.5px">${esc(s.label)}</div>
      <div class="funnel-track"><div class="funnel-bar ${barClass}" style="width:${w}%;--f-delay:${delay}ms"></div></div>
      <div class="funnel-nums"><b>${fmtNum(s.users)} 人</b> · 步转化 ${s.step_conv_pct}% <span class="soft">(流失 ${s.drop_off_pct}%)</span></div>
    </div>`;
  }).join('');

  root.innerHTML = `
    <div class="kpi-grid">
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">首次编译成功中位耗时</span></div>
        <div class="kpi-val">${d.first_success_sample > 0 ? fmtSec(d.first_success_p50_sec) : '—'}</div>
        <div class="kpi-sub">均值 ${d.first_success_sample > 0 ? fmtSec(d.first_success_avg_sec) : '—'} · 样本 ${fmtNum(d.first_success_sample)} 人</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">首编失败后重试率</span></div>
        <div class="kpi-val">${Number(d.retry_rate_pct).toFixed(1)}<small>%</small></div>
        <div class="kpi-sub">首编失败 ${fmtNum(d.first_fail_users)} 人 · 重试 ${fmtNum(d.retried_after_fail)} 人</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">首编失败最终修复率</span></div>
        <div class="kpi-val">${Number(d.recovery_rate_pct).toFixed(1)}<small>%</small></div>
        <div class="kpi-sub">最终成功 ${fmtNum(d.recovered_after_fail)} 人</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">编译后实际交付率</span></div>
        <div class="kpi-val">${Number(pc.action_adoption_pct || 0).toFixed(1)}<small>%</small></div>
        <div class="kpi-sub">仅下载 ${fmtNum(pc.download_only_users)} · 仅烧录 ${fmtNum(pc.flash_only_users)} · 两者 ${fmtNum(pc.both_paths_users)} · 离开 ${fmtNum(pc.neither_action_users)}</div>
      </div>
    </div>

    <div class="card">
      <div class="card-head">
        <h2 class="card-title">核心使用路径与双分支交付漏斗</h2>
        <span class="card-sub">独立去重访客口径 · 按钮点击不等同交付成功</span>
      </div>
      <div class="funnel-flow">${stageRows(d.main_stages || [])}</div>
      <div class="funnel-branches">
        <div>
          <h3 style="margin:0 0 10px;font-size:13px;color:var(--blue);display:flex;align-items:center;gap:6px">路径 A · 固件下载分支 ${tip('downloads')}</h3>
          <div class="funnel-flow">${stageRows(d.download_branch || [], 'is-dl')}</div>
        </div>
        <div>
          <h3 style="margin:0 0 10px;font-size:13px;color:var(--purple);display:flex;align-items:center;gap:6px">路径 B · 浏览器在线烧录分支 ${tip('flashes')}</h3>
          <div class="funnel-flow">${stageRows(d.flash_branch || [], 'is-fl')}</div>
        </div>
      </div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">工程管理与串口工具使用</h2></div>
        <div id="fnFeatureTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">示例模板使用排行</h2></div>
        <div id="fnExampleTable"></div>
      </div>
    </div>

    <div class="footnote"><span>${esc(d.disclaimer)}</span></div>
  `;

  renderDataTable($('fnFeatureTable'), {
    columns: [
      { key: 'label', label: 'IDE 功能事件' },
      { key: 'events', label: '触发次数', num: true },
      { key: 'unique_users', label: '独立访客', num: true },
    ],
    rows: d.feature_usage || [],
    searchable: false,
    emptyText: '等待前端行为事件上报',
  });
  renderDataTable($('fnExampleTable'), {
    columns: [
      { key: 'template', label: '示例模板 ID' },
      { key: 'loads', label: '加载次数', num: true },
      { key: 'unique_users', label: '独立访客', num: true },
    ],
    rows: d.example_usage || [],
    searchable: false,
    emptyText: '暂无示例模板加载记录',
  });
}

// ==================== Module 9: Surveys & Unified Demand Center (Sub-Tabbed) ====================
async function renderFeedback(root) {
  const d = await apiGet('feedback', { status: state.surveyStatus, demand_status: state.demandStatus, q: state.feedbackQuery });

  root.innerHTML = `
    <div class="kpi-grid kpi-grid-3">
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">累计有效问卷</span></div>
        <div class="kpi-val">${fmtNum(d.total_surveys)}</div>
        <div class="kpi-sub">5★ ${d.rating_dist[4]} · 4★ ${d.rating_dist[3]} · 3★ ${d.rating_dist[2]} · 1-2★ ${d.rating_dist[0] + d.rating_dist[1]}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">平均满意度评分</span></div>
        <div class="kpi-val">${Number(d.avg_rating || 0).toFixed(2)} <small>/ 5</small></div>
        <div class="kpi-sub">好评率 (≥4★) ${Number(d.satisfied_pct || 0).toFixed(1)}%</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">产品需求池条目 ${tip('demand_score')}</span></div>
        <div class="kpi-val">${fmtNum((d.demands || []).length)}</div>
        <div class="kpi-sub">按透明决策得分自动排序</div>
      </div>
    </div>

    <div class="subtabs-bar">
      <div class="subtabs" id="fbSubtabs">
        <button type="button" class="subtab-btn ${state.fbTab === 'demands' ? 'active' : ''}" data-tab="demands">产品需求池 (${fmtNum((d.demands || []).length)})</button>
        <button type="button" class="subtab-btn ${state.fbTab === 'surveys' ? 'active' : ''}" data-tab="surveys">用户问卷明细 (${fmtNum(d.total_surveys)})</button>
        <button type="button" class="subtab-btn ${state.fbTab === 'insights' ? 'active' : ''}" data-tab="insights">分布洞察与审计日志</button>
      </div>
    </div>

    <div id="fbTabHost"></div>
  `;

  $('fbSubtabs').querySelectorAll('.subtab-btn').forEach((b) => {
    b.addEventListener('click', () => {
      if (state.fbTab === b.dataset.tab) return;
      state.fbTab = b.dataset.tab;
      const host = $('fbTabHost');
      renderFeedbackTab(host, d);
      animateSubtabHost(host);
      $('fbSubtabs').querySelectorAll('.subtab-btn').forEach((x) => x.classList.toggle('active', x.dataset.tab === state.fbTab));
      syncSlidingThumb($('fbSubtabs'), '.subtab-btn.active', 'subtab-thumb');
    });
  });

  renderFeedbackTab($('fbTabHost'), d);
}

function renderFeedbackTab(host, d) {
  if (state.fbTab === 'demands') {
    host.innerHTML = `
      <div class="card">
        <div class="card-head">
          <div class="card-title-wrap">
            <h2 class="card-title">产品需求优先级中心 ${tip('demand_score')}</h2>
            <div class="card-sub">${esc(d.scoring_formula)}</div>
          </div>
          <div class="inline-edit">
            <select id="dmStatusSel">
              <option value="all" ${state.demandStatus === 'all' ? 'selected' : ''}>全部状态</option>
              <option value="pending" ${state.demandStatus === 'pending' ? 'selected' : ''}>待评估</option>
              <option value="planned" ${state.demandStatus === 'planned' ? 'selected' : ''}>已排期</option>
              <option value="in_progress" ${state.demandStatus === 'in_progress' ? 'selected' : ''}>开发中</option>
              <option value="done" ${state.demandStatus === 'done' ? 'selected' : ''}>已完成</option>
              <option value="declined" ${state.demandStatus === 'declined' ? 'selected' : ''}>暂不做</option>
            </select>
            <button type="button" class="btn btn-xs btn-ghost" id="dmFilterBtn">筛选</button>
            <button type="button" class="btn btn-xs btn-primary" id="dmToggleFormBtn">${state.showNewDemand ? '收起' : '+ 新增需求'}</button>
          </div>
        </div>

        <form id="newDemandForm" class="collapsible-box" ${state.showNewDemand ? '' : 'hidden'}>
          <div class="form-grid">
            <label class="field"><span>新增需求标题 *</span><input id="dmTitle" placeholder="例如：支持 ESP32-P4 / 离线仿真器" required maxlength="140" /></label>
            <label class="field"><span>类型</span>
              <select id="dmType"><option value="feature">功能</option><option value="board">新开发板</option><option value="library">库生态</option><option value="blocks">图形化积木</option><option value="simulator">仿真</option><option value="ux">体验优化</option></select>
            </label>
            <label class="field"><span>受影响用户数</span><input id="dmUsers" type="number" min="1" value="5" /></label>
            <label class="field"><span>提及/投票数</span><input id="dmVotes" type="number" min="1" value="3" /></label>
            <label class="field"><span>商业化价值 (1-5)</span><input id="dmImpact" type="number" min="1" max="5" value="4" /></label>
            <label class="field"><span>开发成本 (1-5)</span><input id="dmEffort" type="number" min="1" max="5" value="3" /></label>
          </div>
          <div class="form-actions">
            <button type="submit" class="btn btn-sm btn-primary">添加至需求池</button>
            <span class="soft" id="dmScorePreview">预计排序分：32.5</span>
          </div>
        </form>

        <div id="fbDemandTable"></div>
      </div>
    `;

    $('dmToggleFormBtn').addEventListener('click', () => {
      state.showNewDemand = !state.showNewDemand;
      $('newDemandForm').hidden = !state.showNewDemand;
      $('dmToggleFormBtn').textContent = state.showNewDemand ? '收起' : '+ 新增需求';
    });
    const calcPreview = () => {
      const s = Number($('dmUsers').value || 0) * 3 + Number($('dmVotes').value || 0) * 2 + Number($('dmImpact').value || 3) * 4 - Number($('dmEffort').value || 3) * 1.5;
      $('dmScorePreview').textContent = `预计排序分：${s.toFixed(1)}`;
    };
    ['dmUsers', 'dmVotes', 'dmImpact', 'dmEffort'].forEach((id) => $(id).addEventListener('input', calcPreview));
    calcPreview();

    $('newDemandForm').addEventListener('submit', async (e) => {
      e.preventDefault();
      try {
        await apiPost('demands', {
          action: 'create',
          title: $('dmTitle').value.trim(),
          demand_type: $('dmType').value,
          affected_users: Number($('dmUsers').value || 1),
          votes_count: Number($('dmVotes').value || 1),
          commercial_impact: Number($('dmImpact').value || 3),
          effort_score: Number($('dmEffort').value || 3),
        });
        state.showNewDemand = false;
        showToast('已加入产品需求池');
        loadCurrentView();
      } catch (err) { showToast('创建失败：' + err.message); }
    });
    $('dmFilterBtn').addEventListener('click', () => { state.demandStatus = $('dmStatusSel').value; loadCurrentView(); });

    renderDataTable($('fbDemandTable'), {
      columns: [
        { key: 'priority_score', labelHTML: `排序分 ${tip('demand_score')}`, num: true, render: (r) => `<span class="tag tag-accent">${r.priority_score}</span>` },
        { key: 'title', label: '需求标题', render: (r) => `<b>${esc(r.title)}</b><div class="soft" style="font-size:11px">${esc(r.demand_type)} · 来源 ${esc(r.source_kind)} ${esc(r.source_ref)}</div>` },
        { key: 'affected_users', label: '影响 / 票数', render: (r) => `${r.affected_users}人 / ${r.votes_count}票` },
        { key: 'commercial_impact', label: '价值 / 成本', render: (r) => `价值 ${r.commercial_impact}/5 · 成本 ${r.effort_score}/5` },
        {
          key: 'status', label: '状态与快速编辑', sortable: false, render: (r) => `
            <div class="inline-edit">
              <select class="dm-st">
                <option value="pending" ${r.status === 'pending' ? 'selected' : ''}>待评估</option>
                <option value="planned" ${r.status === 'planned' ? 'selected' : ''}>已排期</option>
                <option value="in_progress" ${r.status === 'in_progress' ? 'selected' : ''}>开发中</option>
                <option value="done" ${r.status === 'done' ? 'selected' : ''}>已完成</option>
                <option value="declined" ${r.status === 'declined' ? 'selected' : ''}>暂不做</option>
              </select>
              <input class="dm-u" type="number" min="0" value="${r.affected_users}" title="受影响用户" style="width:54px" />
              <input class="dm-v" type="number" min="0" value="${r.votes_count}" title="票数" style="width:50px" />
              <input class="dm-n" value="${esc(r.admin_notes || '')}" placeholder="备注..." style="width:104px" />
              <button type="button" class="btn btn-xs btn-primary dm-save" data-id="${r.id}" data-impact="${r.commercial_impact}" data-effort="${r.effort_score}">存</button>
              <button type="button" class="btn btn-xs btn-danger dm-del" data-id="${r.id}">删</button>
            </div>`,
        },
      ],
      rows: d.demands || [],
      emptyText: '需求池为空，点击右上角「+ 新增需求」或从用户问卷一键转化',
      onRender: (wrap) => {
        wrap.querySelectorAll('.dm-save').forEach((b) => {
          b.addEventListener('click', async () => {
            const w = b.closest('.inline-edit');
            await apiPost('demands', {
              action: 'update', id: Number(b.dataset.id),
              status: w.querySelector('.dm-st').value,
              affected_users: Number(w.querySelector('.dm-u').value || 0),
              votes_count: Number(w.querySelector('.dm-v').value || 0),
              commercial_impact: Number(b.dataset.impact),
              effort_score: Number(b.dataset.effort),
              admin_notes: w.querySelector('.dm-n').value,
            });
            showToast('需求已更新');
            loadCurrentView();
          });
        });
        wrap.querySelectorAll('.dm-del').forEach((b) => {
          b.addEventListener('click', async () => {
            if (!confirm('确认删除该需求条目？')) return;
            await apiPost('demands', { action: 'delete', id: Number(b.dataset.id) });
            showToast('已删除');
            loadCurrentView();
          });
        });
      },
    });
    return;
  }

  if (state.fbTab === 'surveys') {
    host.innerHTML = `
      <div class="card">
        <div class="card-head">
          <h2 class="card-title">用户问卷反馈明细与处理</h2>
          <div class="inline-edit">
            <select id="svStatusSel">
              <option value="all" ${state.surveyStatus === 'all' ? 'selected' : ''}>全部状态</option>
              <option value="new" ${state.surveyStatus === 'new' ? 'selected' : ''}>未读</option>
              <option value="reviewed" ${state.surveyStatus === 'reviewed' ? 'selected' : ''}>已阅</option>
              <option value="planned" ${state.surveyStatus === 'planned' ? 'selected' : ''}>已排期</option>
              <option value="resolved" ${state.surveyStatus === 'resolved' ? 'selected' : ''}>已解决</option>
              <option value="archived" ${state.surveyStatus === 'archived' ? 'selected' : ''}>归档</option>
            </select>
            <input type="search" id="fbSearchInp" value="${esc(state.feedbackQuery)}" placeholder="搜索建议/板卡/备注..." />
            <button type="button" class="btn btn-xs btn-primary" id="svFilterBtn">搜索</button>
          </div>
        </div>
        <div id="fbSurveyTable"></div>
      </div>
    `;

    $('svFilterBtn').addEventListener('click', () => {
      state.surveyStatus = $('svStatusSel').value;
      state.feedbackQuery = $('fbSearchInp').value.trim();
      loadCurrentView();
    });

    renderDataTable($('fbSurveyTable'), {
      columns: [
        { key: 'id', label: 'ID', num: true },
        { key: 'rating', label: '评分', num: true, render: (r) => `<span class="tag ${r.rating >= 4 ? 'tag-green' : 'tag-amber'}">${r.rating} ★</span>` },
        { key: 'device_type', label: '设备 / 场景', render: (r) => `${esc(r.device_type)} · ${esc(r.os_family)}<div class="soft" style="font-size:11px">${esc(r.use_case || '未填场景')}</div>` },
        { key: 'want_blocks', label: '定制板 / 积木 / 仿真', render: (r) => `板:${esc(r.want_boards || '—')}${r.board_model ? '(' + esc(r.board_model) + ')' : ''}<br>积木:${esc(r.want_blocks)} · 仿真:${esc(r.want_simulator)}` },
        { key: 'suggestion', label: '用户建议', render: (r) => `<div style="max-width:250px;white-space:pre-wrap">${esc(r.suggestion || '—')}</div>` },
        { key: 'created_at', label: '提交时间' },
        {
          key: 'status', label: '处理与删除', sortable: false, render: (r) => `
            <div class="inline-edit">
              <select class="sv-st">
                <option value="new" ${r.status === 'new' ? 'selected' : ''}>未读</option>
                <option value="reviewed" ${r.status === 'reviewed' ? 'selected' : ''}>已阅</option>
                <option value="planned" ${r.status === 'planned' ? 'selected' : ''}>已排期</option>
                <option value="resolved" ${r.status === 'resolved' ? 'selected' : ''}>已解决</option>
                <option value="archived" ${r.status === 'archived' ? 'selected' : ''}>归档</option>
              </select>
              <input class="sv-note" value="${esc(r.admin_notes || '')}" placeholder="备注..." style="width:92px" />
              <button type="button" class="btn btn-xs btn-primary sv-save" data-id="${r.id}">存</button>
              <button type="button" class="btn btn-xs btn-ghost sv-promote" data-id="${r.id}" data-title="${esc((r.board_model || r.suggestion || '问卷反馈需求').slice(0, 80))}">转需求</button>
              <button type="button" class="btn btn-xs btn-danger sv-del" data-id="${r.id}">删</button>
            </div>`,
        },
      ],
      rows: d.surveys || [],
      searchable: false,
      emptyText: '暂无匹配的问卷反馈',
      onRender: (wrap) => {
        wrap.querySelectorAll('.sv-save').forEach((b) => {
          b.addEventListener('click', async () => {
            const w = b.closest('.inline-edit');
            await apiPost('surveys', { action: 'update', id: Number(b.dataset.id), status: w.querySelector('.sv-st').value, admin_notes: w.querySelector('.sv-note').value });
            showToast('问卷备注已保存');
            loadCurrentView();
          });
        });
        wrap.querySelectorAll('.sv-promote').forEach((b) => {
          b.addEventListener('click', async () => {
            await apiPost('surveys', { action: 'promote', id: Number(b.dataset.id), title: b.dataset.title, demand_type: 'feature' });
            showToast('已转化为产品需求池条目');
            loadCurrentView();
          });
        });
        wrap.querySelectorAll('.sv-del').forEach((b) => {
          b.addEventListener('click', async () => {
            if (!confirm('确认永久删除该条用户问卷记录？此操作不可撤销。')) return;
            await apiPost('surveys', { action: 'delete', id: Number(b.dataset.id) });
            showToast('已删除问卷记录');
            loadCurrentView();
          });
        });
      },
    });
    return;
  }

  // Tab 3: Survey distributions & audit logs
  host.innerHTML = `
    <div class="grid-3">
      <div class="card"><div class="card-head"><h2 class="card-title">问卷设备 & 场景分布</h2></div><div id="fbDevice"></div><div style="height:10px"></div><div id="fbUseCase"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">积木编程 & 在线仿真意愿</h2></div><div id="fbBlocks"></div><div style="height:10px"></div><div id="fbSim"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">满意度评分趋势</h2></div><div id="fbRatingChart"></div></div>
    </div>
    <div class="card">
      <div class="card-head"><h2 class="card-title">最近管理操作审计历史</h2><span class="card-sub">包含流量改标、测试令牌签发、需求与问卷处理记录</span></div>
      <div id="fbAuditTable"></div>
    </div>
  `;

  renderHBarList($('fbDevice'), (d.by_device || []).map((x) => ({ label: `设备：${x.key}`, value: x.count, sub: `${x.pct}%` })));
  renderHBarList($('fbUseCase'), (d.by_use_case || []).map((x) => ({ label: `场景：${x.key}`, value: x.count, sub: `${x.pct}%` })));
  renderHBarList($('fbBlocks'), (d.blocks_demand || []).map((x) => ({ label: `积木：${x.key}`, value: x.count, sub: `${x.pct}%` })));
  renderHBarList($('fbSim'), (d.simulator_demand || []).map((x) => ({ label: `仿真：${x.key}`, value: x.count, sub: `${x.pct}%` })));

  const rt = d.rating_trend || [];
  renderLineChart($('fbRatingChart'), {
    labels: rt.map((x) => x.label),
    height: 180,
    series: [{ name: '日均评分', data: rt.map((x) => x.avg_rating), color: PALETTE[2] }],
  });

  renderDataTable($('fbAuditTable'), {
    columns: [
      { key: 'acted_at', label: '操作时间 (北京)' },
      { key: 'actor', label: '管理员' },
      { key: 'action', label: '动作', render: (r) => `<span class="tag">${esc(r.action)}</span>` },
      { key: 'target_type', label: '对象' },
      { key: 'summary', label: '摘要' },
    ],
    rows: d.recent_audit_logs || [],
    searchable: false,
    pageSize: 10,
    emptyText: '暂无管理操作记录',
  });
}

// ==================== Module 10: Commercial Analytics & Modeling ====================
async function renderCommercial(root) {
  const d = await apiGet('commercial');
  updateTopbarMeta(d.range);
  const rd = d.real_data || {};
  const cfg = d.config || {};
  const am = d.assumption_model || {};

  root.innerHTML = `
    <!-- Zone A: Real Observed Data (4-col symmetric) -->
    <div class="kpi-grid">
      <div class="kpi-card card-zone-real">
        <div class="kpi-label"><span class="kpi-label-l">实际已收款收入 ${tip('commercial_sim')}</span><span class="tag tag-green">真实</span></div>
        <div class="kpi-val">¥0.00</div>
        <div class="kpi-sub">尚未接支付，绝不伪造收入 · 30日 MAU ${fmtNum(rd.current_mau)}</div>
      </div>
      <div class="kpi-card card-zone-real">
        <div class="kpi-label"><span class="kpi-label-l">高价值活跃人群</span></div>
        <div class="kpi-val">${fmtNum(rd.frequent_users)} <small>/ ${fmtNum(rd.heavy_users)}</small></div>
        <div class="kpi-sub">高频访客 / 重度编译访客（真实观测）</div>
      </div>
      <div class="kpi-card card-zone-real">
        <div class="kpi-label"><span class="kpi-label-l">算力消耗与缓存节省</span></div>
        <div class="kpi-val">${fmtSec(rd.total_compute_sec)}</div>
        <div class="kpi-sub">缓存省 ${fmtSec(rd.cache_saved_sec)}（折合约 ¥${Number(rd.cache_saved_cost_cny || 0).toFixed(2)}）</div>
      </div>
      <div class="kpi-card card-zone-real">
        <div class="kpi-label"><span class="kpi-label-l">区间分摊服务器成本</span></div>
        <div class="kpi-val">¥${Number(rd.range_server_cost_cny || 0).toFixed(2)}</div>
        <div class="kpi-sub">单次编译 ¥${Number(rd.est_cost_per_build_cny || 0).toFixed(3)} · 单活跃 ¥${Number(rd.est_cost_per_active_cny || 0).toFixed(2)}</div>
      </div>
    </div>

    <!-- Zone B: Strictly Separated Assumption Simulator -->
    <div class="card card-zone-sim">
      <div class="card-head">
        <div class="card-title-wrap">
          <h2 class="card-title">商业化目标测算模拟器（假设推演） ${tip('commercial_sim')}</h2>
          <div class="card-sub">${esc(am.label)}</div>
        </div>
        <span class="tag tag-purple">假设模型 · 非真实收入</span>
      </div>

      <form id="commCfgForm">
        <div class="form-grid">
          <label class="field"><span>服务器月成本 (元)</span><input id="cServer" type="number" step="1" min="0" value="${cfg.monthly_server_cost_cny}" /></label>
          <label class="field"><span>其他月成本 (元)</span><input id="cExtra" type="number" step="1" min="0" value="${cfg.monthly_extra_cost_cny}" /></label>
          <label class="field"><span>Pro 月费定价 (元)</span><input id="cPrice" type="number" step="0.5" min="1" value="${cfg.pro_monthly_price_cny}" /></label>
          <label class="field"><span>预期付费率 (%)</span><input id="cConv" type="number" step="0.1" min="0.1" max="100" value="${cfg.expected_conversion_pct}" /></label>
          <label class="field"><span>目标月净收入 (元)</span><input id="cTarget" type="number" step="100" min="100" value="${cfg.target_monthly_revenue_cny}" /></label>
          <label class="field"><span>重度门槛 (次编译)</span><input id="cHeavy" type="number" min="3" value="${cfg.heavy_user_min_builds}" /></label>
          <label class="field"><span>高频门槛 (活跃天)</span><input id="cFreq" type="number" min="2" value="${cfg.frequent_user_min_days}" /></label>
        </div>
        <div class="form-actions">
          <button type="submit" class="btn btn-sm btn-purple">保存测算参数</button>
          <span class="soft">上次保存：${esc(cfg.updated_at || '默认配置')}</span>
        </div>
      </form>

      <div class="kpi-grid" style="margin-top:14px;margin-bottom:10px" id="commSimCards"></div>
      <div style="display:flex;justify-content:space-between;font-size:12px;margin-bottom:5px">
        <span class="muted">当前 30 日真实 MAU 距离目标所需 MAU 进度</span>
        <b id="commProgressText">0%</b>
      </div>
      <div class="progress-track"><div class="progress-fill" id="commProgressBar" style="width:0%;background:var(--purple)"></div></div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">真实用户分层（按使用强度）</h2></div>
        <div id="commSegments"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">潜在付费需求信号（真实观测）</h2></div>
        <div id="commSignals"></div>
      </div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">每日算力消耗 vs 缓存节省 (秒)</h2></div>
        <div id="commDailyChart"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">各开发板算力消耗与分摊成本</h2></div>
        <div id="commBoardCost"></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">月度运营成本与单位编译经济性趋势</h2></div>
      <div id="commMonthlyTable"></div>
    </div>
  `;

  const recomputeSim = () => {
    const srv = Number($('cServer').value || 0);
    const ext = Number($('cExtra').value || 0);
    const price = Math.max(0.5, Number($('cPrice').value || 19));
    const convPct = Math.max(0.05, Number($('cConv').value || 3));
    const targetNet = Math.max(0, Number($('cTarget').value || 3000));
    const totalCost = srv + ext;
    const targetGross = targetNet + totalCost;
    const reqPay = Math.ceil(targetGross / price);
    const reqMAU = Math.ceil(reqPay / (convPct / 100));
    const bePay = Math.ceil(totalCost / price);
    const beMAU = Math.ceil(bePay / (convPct / 100));
    const curMAU = Number(rd.current_mau || 0);
    const gap = Math.max(0, reqMAU - curMAU);
    const simRev = curMAU * (convPct / 100) * price;
    const pct = reqMAU > 0 ? Math.min(100, (curMAU / reqMAU) * 100) : 0;

    $('commSimCards').innerHTML = `
      <div class="kpi-card" style="box-shadow:none;background:var(--surface-alt)"><div class="kpi-label"><span>目标需总月流水</span></div><div class="kpi-val">¥${fmtNum(targetGross.toFixed(0))}</div><div class="kpi-sub">成本 ¥${totalCost.toFixed(0)} + 净利 ¥${targetNet.toFixed(0)}</div></div>
      <div class="kpi-card" style="box-shadow:none;background:var(--surface-alt)"><div class="kpi-label"><span>所需付费会员</span></div><div class="kpi-val">${fmtNum(reqPay)} <small>人</small></div><div class="kpi-sub">盈亏平衡仅需 ${fmtNum(bePay)} 位会员</div></div>
      <div class="kpi-card" style="box-shadow:none;background:var(--surface-alt)"><div class="kpi-label"><span>所需月活 MAU</span></div><div class="kpi-val">${fmtNum(reqMAU)} <small>人</small></div><div class="kpi-sub">缺口 ${fmtNum(gap)} · 盈亏平衡 MAU ${fmtNum(beMAU)}</div></div>
      <div class="kpi-card" style="box-shadow:none;background:var(--surface-alt)"><div class="kpi-label"><span>当前 MAU 假设模拟</span></div><div class="kpi-val">¥${simRev.toFixed(1)}</div><div class="kpi-sub">仅公式假设推演，非真实收入</div></div>
    `;
    $('commProgressText').textContent = `${pct.toFixed(1)}% (${fmtNum(curMAU)} / ${fmtNum(reqMAU)} MAU)`;
    $('commProgressBar').style.width = `${pct.toFixed(1)}%`;
  };
  ['cServer', 'cExtra', 'cPrice', 'cConv', 'cTarget'].forEach((id) => $(id).addEventListener('input', recomputeSim));
  recomputeSim();

  $('commCfgForm').addEventListener('submit', async (e) => {
    e.preventDefault();
    try {
      await apiPost('commercial/config', {
        monthly_server_cost_cny: Number($('cServer').value),
        monthly_extra_cost_cny: Number($('cExtra').value),
        pro_monthly_price_cny: Number($('cPrice').value),
        expected_conversion_pct: Number($('cConv').value),
        target_monthly_revenue_cny: Number($('cTarget').value),
        heavy_user_min_builds: Number($('cHeavy').value),
        frequent_user_min_days: Number($('cFreq').value),
      });
      showToast('商业测算参数已保存到数据库');
      loadCurrentView();
    } catch (err) { showToast('保存失败：' + err.message); }
  });

  renderDataTable($('commSegments'), {
    columns: [
      { key: 'segment', label: '用户群体' },
      { key: 'rule', label: '划分规则' },
      { key: 'users', label: '访客数', num: true },
      { key: 'builds', label: '编译贡献', num: true },
      { key: 'build_share_pct', label: '算力占比', num: true, render: (r) => `${r.build_share_pct}%` },
      { key: 'avg_builds', label: '人均编译', num: true },
    ],
    rows: rd.segments || [],
    searchable: false,
  });

  $('commSignals').innerHTML = (rd.paid_signals || []).map((s) => `
    <div style="padding:10px 12px;border-radius:8px;background:var(--surface-alt);margin-bottom:8px">
      <div style="display:flex;justify-content:space-between;gap:8px"><strong>${esc(s.signal)}</strong><span class="tag tag-accent">${esc(s.metric_value)}</span></div>
      <div class="muted" style="font-size:12px;margin-top:4px">${esc(s.explanation)}</div>
    </div>
  `).join('');

  const dc = rd.daily_compute || [];
  renderBarChart($('commDailyChart'), {
    labels: dc.map((x) => x.label),
    unit: 's',
    series: [
      { name: '实际消耗(秒)', data: dc.map((x) => x.compute_sec), color: PALETTE[2] },
      { name: '缓存节省(秒)', data: dc.map((x) => x.saved_sec), color: PALETTE[6] },
    ],
  });

  renderDataTable($('commBoardCost'), {
    columns: [
      { key: 'board_name', label: '开发板' },
      { key: 'builds', label: '总编', num: true },
      { key: 'compute_sec', label: '算力(秒)', num: true },
      { key: 'compute_share_pct', label: '占比', num: true, render: (r) => `${r.compute_share_pct}%` },
      { key: 'est_cost_cny', label: '分摊成本', num: true, render: (r) => `¥${Number(r.est_cost_cny).toFixed(2)}` },
      { key: 'avg_cost_cny', label: '单次估算', num: true, render: (r) => `¥${Number(r.avg_cost_cny).toFixed(3)}` },
    ],
    rows: rd.board_costs || [],
    searchable: false,
  });

  renderDataTable($('commMonthlyTable'), {
    columns: [
      { key: 'month', label: '月份' },
      { key: 'active_users', label: '活跃用户', num: true },
      { key: 'total_builds', label: '总编译数', num: true },
      { key: 'compute_sec', label: '总算力(秒)', num: true },
      { key: 'server_cost_cny', label: '月度固定成本', num: true, render: (r) => `¥${Number(r.server_cost_cny).toFixed(2)}` },
      { key: 'cost_per_build_cny', label: '单次编译成本', num: true, render: (r) => `¥${Number(r.cost_per_build_cny).toFixed(3)}` },
    ],
    rows: rd.monthly_cost_trend || [],
    searchable: false,
  });
}

// ==================== Module 11: Durable System Operations Center (Sub-Tabbed) ====================
async function renderSysOps(root) {
  const payload = await apiGet('sysops');
  const h = payload.history || {};
  const live = payload.live || {};
  const lat = h.latency || {};
  const cap = live.capacity || {};
  const latestSample = (h.worker_history && h.worker_history.length) ? h.worker_history[h.worker_history.length - 1] : null;
  updateTopbarMeta(h.range);

  root.innerHTML = `
    <!-- Balanced 4-col KPI Grid -->
    <div class="kpi-grid">
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">实时队列 / 编译槽位 ${tip('slot')}</span><span class="tag tag-green">${live.ready_pools || 0}池就绪</span></div>
        <div class="kpi-val">${fmtNum(live.queue)} <small>/ 运行 ${fmtNum(live.running)}</small></div>
        <div class="kpi-sub">槽位 ${cap.Limit || latestSample?.slot_limit || '—'} / ${cap.Max || latestSample?.slot_max || '—'} · ${esc(cap.Reason || '正常')}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">宿主机资源 ${tip('shm')}</span></div>
        <div class="kpi-val">${latestSample ? `${latestSample.cpu_pct}% CPU` : '采样中'}</div>
        <div class="kpi-sub">内存 ${latestSample ? `${latestSample.mem_pct}% (余 ${latestSample.free_mib}M)` : '—'} · 磁盘 ${latestSample ? `${latestSample.disk_used_pct}%` : '—'} · shm ${latestSample ? `${latestSample.shm_used_mb}M` : '—'}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">PG / NATS & 统计占用 ${tip('gc')}</span></div>
        <div class="kpi-val">${latestSample ? (latestSample.pg_ok && latestSample.nats_ok ? '全部健康' : '存在异常') : '在线'}</div>
        <div class="kpi-sub">统计库占用 ${fmtBytes(h.total_analytics_bytes)} · 丢弃事件 ${fmtNum(h.dropped_events)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span class="kpi-label-l">编译 P50 / P95 / P99 ${tip('p95')}</span></div>
        <div class="kpi-val">${fmtMS(lat.compile_p50_ms)} <small>/ ${fmtMS(lat.compile_p95_ms)}</small></div>
        <div class="kpi-sub">P99 ${fmtMS(lat.compile_p99_ms)} · 排队P95 ${fmtMS(lat.queue_p95_ms)} · 缓存 ${Number(lat.cache_hit_rate || 0).toFixed(0)}%</div>
      </div>
    </div>

    <div class="subtabs-bar">
      <div class="subtabs" id="soSubtabs">
        <button type="button" class="subtab-btn ${state.sysTab === 'perf' ? 'active' : ''}" data-tab="perf">宿主机趋势与编译引擎</button>
        <button type="button" class="subtab-btn ${state.sysTab === 'failures' ? 'active' : ''}" data-tab="failures">编译失败诊断 (${fmtNum((h.recent_failures || []).length)})</button>
        <button type="button" class="subtab-btn ${state.sysTab === 'storage' ? 'active' : ''}" data-tab="storage">磁盘、GC 与异常记录</button>
        <button type="button" class="subtab-btn ${state.sysTab === 'live' ? 'active' : ''}" data-tab="live">Worker 实时流水 (${fmtNum((live.recent_traces || []).length)})</button>
      </div>
      <button type="button" class="btn btn-xs btn-ghost" id="runBackfillBtn">手动同步/回填历史</button>
    </div>

    <div id="soTabHost"></div>

    <div class="footnote">
      <span>持久化保障：宿主机采样、P50/P95/P99、GC 回收与异常均已落盘 PostgreSQL，服务重启与 7 天任务清理后历史数据不归零。</span>
    </div>
  `;

  $('runBackfillBtn')?.addEventListener('click', async () => {
    try {
      const res = await apiPost('backfill', {});
      showToast(`同步完成：扫描 ${res.scanned_jobs} · 新增 ${res.inserted_facts} · 跳过已存在 ${res.skipped_existing}`);
      loadCurrentView();
    } catch (err) { showToast('回填失败：' + err.message); }
  });

  $('soSubtabs').querySelectorAll('.subtab-btn').forEach((b) => {
    b.addEventListener('click', () => {
      if (state.sysTab === b.dataset.tab) return;
      state.sysTab = b.dataset.tab;
      const host = $('soTabHost');
      renderSysOpsTab(host, h, live);
      animateSubtabHost(host);
      $('soSubtabs').querySelectorAll('.subtab-btn').forEach((x) => x.classList.toggle('active', x.dataset.tab === state.sysTab));
      syncSlidingThumb($('soSubtabs'), '.subtab-btn.active', 'subtab-thumb');
    });
  });

  renderSysOpsTab($('soTabHost'), h, live);
}

function renderSysOpsTab(host, h, live) {
  if (state.sysTab === 'perf') {
    host.innerHTML = `
      <div class="card">
        <div class="card-head">
          <h2 class="card-title">宿主机 CPU / 内存 / 磁盘历史趋势</h2>
          <span class="card-sub">每 60 秒持久化采样（跨重启保留）</span>
        </div>
        <div id="soHostChart"></div>
      </div>
      <div class="grid-2">
        <div class="card"><div class="card-head"><h2 class="card-title">链接加速路径性能 ${tip('link_mode')}</h2></div><div id="soLinkTable"></div></div>
        <div class="card"><div class="card-head"><h2 class="card-title">PCH 预编译头命中性能 ${tip('pch')}</h2></div><div id="soPchTable"></div></div>
      </div>
    `;
    const wh = h.worker_history || [];
    renderLineChart($('soHostChart'), {
      labels: wh.map((x) => x.label),
      unit: '%',
      series: [
        { name: 'CPU %', data: wh.map((x) => x.cpu_pct), color: PALETTE[0] },
        { name: '内存 %', data: wh.map((x) => x.mem_pct), color: PALETTE[1] },
        { name: '根磁盘 %', data: wh.map((x) => x.disk_used_pct), color: PALETTE[2] },
      ],
    });
    const perfCols = [
      { key: 'key', label: '模式 / 类别' },
      { key: 'builds', label: '次数', num: true },
      { key: 'share_pct', label: '占比', num: true, render: (r) => `${r.share_pct}%` },
      { key: 'p50_ms', labelHTML: `P50 ${tip('p50')}`, num: true, render: (r) => fmtMS(r.p50_ms) },
      { key: 'p95_ms', labelHTML: `P95 ${tip('p95')}`, num: true, render: (r) => fmtMS(r.p95_ms) },
    ];
    renderDataTable($('soLinkTable'), { columns: perfCols, rows: h.link_mode_stats || [], searchable: false });
    renderDataTable($('soPchTable'), { columns: perfCols, rows: h.pch_stats || [], searchable: false });
    return;
  }

  if (state.sysTab === 'failures') {
    host.innerHTML = `
      <div class="card">
        <div class="card-head"><h2 class="card-title">最近编译失败诊断（含持久化历史）</h2></div>
        <div id="soFailTable"></div>
      </div>
    `;
    renderDataTable($('soFailTable'), {
      columns: [
        { key: 'created_at', label: '时间 (北京)' },
        { key: 'board_name', label: '开发板 / 内核', render: (r) => `${esc(r.board_name)} ${esc(r.core_version)}` },
        { key: 'category_label', label: '归类', render: (r) => `<span class="tag tag-red">${esc(r.category_label)}</span>` },
        { key: 'missing_header', label: '缺失头文件', render: (r) => r.missing_header ? `<span class="mono">${esc(r.missing_header)}</span>` : '—' },
        { key: 'compile_ms', label: '耗时', num: true, render: (r) => fmtMS(r.compile_ms) },
        { key: 'log_excerpt', label: '诊断摘要', render: (r) => diagnosticHTML(r, true) },
      ],
      rows: h.recent_failures || [],
      pageSize: 12,
    });
    return;
  }

  if (state.sysTab === 'storage') {
    host.innerHTML = `
      <div class="card">
        <div class="card-head"><h2 class="card-title">统计数据量与 PostgreSQL 磁盘增长监控 ${tip('gc')}</h2><span class="card-sub">保留策略一览</span></div>
        <div id="soStorageTable"></div>
      </div>
      <div class="grid-2">
        <div class="card"><div class="card-head"><h2 class="card-title">GC 与可重建缓存自动回收记录</h2></div><div id="soGcTable"></div></div>
        <div class="card"><div class="card-head"><h2 class="card-title">系统异常事件记录</h2></div><div id="soEvtTable"></div></div>
      </div>
    `;
    renderDataTable($('soStorageTable'), {
      columns: [
        { key: 'table_name', label: '数据表名', render: (r) => `<span class="mono">${esc(r.table_name)}</span>` },
        { key: 'row_count', label: '估算行数', num: true },
        { key: 'total_bytes', label: '磁盘占用(含索引)', num: true, render: (r) => `<b>${fmtBytes(r.total_bytes)}</b>` },
        { key: 'retention', label: '保留策略' },
      ],
      rows: h.storage_monitor || [],
      searchable: false,
    });
    renderDataTable($('soGcTable'), {
      columns: [
        { key: 'ran_at', label: '执行时间' },
        { key: 'source', label: '来源' },
        { key: 'jobs_deleted', label: '删任务/缓存', render: (r) => `${r.jobs_deleted} / ${r.cache_deleted}` },
        { key: 'events_deleted', label: '删事件/会话', render: (r) => `${r.events_deleted} / ${r.sessions_deleted}` },
        { key: 'bytes_reclaimed', label: '回收空间', num: true, render: (r) => fmtBytes(r.bytes_reclaimed) },
        { key: 'notes', label: '备注' },
      ],
      rows: h.gc_runs || [],
      searchable: false,
      pageSize: 8,
      emptyText: '尚无 GC 记录',
    });
    renderDataTable($('soEvtTable'), {
      columns: [
        { key: 'occurred_at', label: '时间' },
        { key: 'severity', label: '级别', render: (r) => `<span class="tag ${r.severity === 'error' ? 'tag-red' : 'tag-amber'}">${esc(r.severity)}</span>` },
        { key: 'event_code', label: '事件码' },
        { key: 'summary', label: '摘要' },
      ],
      rows: h.system_events || [],
      searchable: false,
      pageSize: 8,
      emptyText: '暂无系统异常事件',
    });
    return;
  }

  // Tab 4: Worker Live Ring Traces
  host.innerHTML = `
    <div class="card">
      <div class="card-head"><h2 class="card-title">当前 Worker 进程实时最近 32 次任务阶段耗时 (ms)</h2></div>
      <div id="soLiveTraces"></div>
    </div>
  `;
  renderDataTable($('soLiveTraces'), {
    columns: [
      { key: 'At', label: '时间' },
      { key: 'ID', label: '任务前缀', render: (r) => `<span class="mono">${esc(r.ID)}</span>` },
      { key: 'Board', label: '板卡' },
      { key: 'Core', label: '内核' },
      { key: 'Queue', label: '排队ms', num: true },
      { key: 'Compile', label: '编译ms', num: true },
      { key: 'Publish', label: '交付ms', num: true },
      { key: 'Reason', label: '路径' },
      { key: 'Status', label: '状态' },
    ],
    rows: live.recent_traces || [],
    searchable: false,
    pageSize: 12,
    emptyText: '当前 Worker 进程重启后尚未处理新任务（持久化历史请查看「编译与 AI 审计」）',
  });
}

// ==================== Router & Shell Wiring ====================
async function loadCurrentView(forceRefresh = false) {
  const root = $('mainContent');
  const seq = ++viewLoadSeq;
  if (viewAbortCtrl) viewAbortCtrl.abort();
  const ctrl = new AbortController();
  viewAbortCtrl = ctrl;
  activeLoadForceRefresh = Boolean(forceRefresh);

  $('pageTitle').textContent = VIEW_TITLES[state.view] || '产品运营中心';
  updateTopbarMeta();
  document.querySelectorAll('.nav-item').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.view === state.view);
  });

  const hasContent = Boolean(root.firstElementChild) && !root.querySelector('.skel-shell, .error-box, .loading-box');
  const sameView = state.renderedView === state.view && hasContent;
  const prevScrollY = sameView ? window.scrollY : 0;
  const prevKpis = sameView ? snapshotKpis(root) : null;

  startLoadIndicator();
  root.classList.remove('anim-view-enter');

  // Delay soft dim by 80ms so instant/cached switches NEVER flicker opacity
  const dimTimer = setTimeout(() => {
    if (seq === viewLoadSeq) root.classList.add('is-updating');
  }, 80);

  // Only show shimmer skeleton on cross-view switch if network takes >220ms; NEVER blank on same-view date switch!
  const skelTimer = (!sameView && hasContent)
    ? setTimeout(() => {
      if (seq === viewLoadSeq) {
        root.classList.remove('is-updating');
        root.innerHTML = skeletonHTML();
      }
    }, 220)
    : null;

  try {
    switch (state.view) {
      case 'overview': await renderOverview(root, forceRefresh); break;
      case 'builds': await renderBuildsAudit(root); break;
      case 'growth': await renderGrowth(root); break;
      case 'sources': await renderSources(root); break;
      case 'devices': await renderDevices(root); break;
      case 'boards': await renderBoards(root); break;
      case 'libraries': await renderLibraries(root); break;
      case 'funnel': await renderFunnel(root); break;
      case 'feedback': await renderFeedback(root); break;
      case 'commercial': await renderCommercial(root); break;
      case 'sysops': await renderSysOps(root); break;
      default: await renderOverview(root, forceRefresh);
    }

    if (seq !== viewLoadSeq) return;
    clearTimeout(dimTimer);
    if (skelTimer) clearTimeout(skelTimer);
    root.classList.remove('is-updating');
    finishLoadIndicator();
    state.renderedView = state.view;

    if (sameView) {
      window.scrollTo({ top: prevScrollY, behavior: 'instant' });
      animateKpis(root, prevKpis, true);
    } else {
      window.scrollTo({ top: 0, behavior: 'instant' });
      if (!prefersReducedMotion()) {
        void root.offsetWidth;
        root.classList.add('anim-view-enter');
      }
      animateKpis(root, null, false);
    }
    syncAllSubtabs(root, true);
  } catch (err) {
    clearTimeout(dimTimer);
    if (skelTimer) clearTimeout(skelTimer);
    if (isAbortError(err) || seq !== viewLoadSeq) return;
    root.classList.remove('is-updating');
    finishLoadIndicator();
    if (sameView) {
      showToast('刷新失败：' + err.message);
    } else {
      state.renderedView = '';
      root.innerHTML = `<div class="error-box">数据加载失败：${esc(err.message)}<div style="margin-top:10px"><button type="button" class="btn btn-sm btn-primary" id="retryBtn">重试</button></div></div>`;
      $('retryBtn')?.addEventListener('click', () => loadCurrentView(true));
    }
  } finally {
    if (seq === viewLoadSeq) activeLoadForceRefresh = false;
  }
}

function initTheme() {
  try {
    const saved = localStorage.getItem('ck_ops_theme');
    if (saved === 'dark' || saved === 'light') {
      document.documentElement.setAttribute('data-theme', saved);
    }
  } catch {}
  let themeTm = null;
  $('themeBtn').addEventListener('click', () => {
    const cur = document.documentElement.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
    if (!prefersReducedMotion()) {
      document.documentElement.classList.add('theme-animating');
      clearTimeout(themeTm);
      themeTm = setTimeout(() => document.documentElement.classList.remove('theme-animating'), 240);
    }
    document.documentElement.setAttribute('data-theme', cur);
    try { localStorage.setItem('ck_ops_theme', cur); } catch {}
  });
}

function closeMobileNav() {
  $('sidebar').classList.remove('open');
  setOverlayOpen($('sidebarBackdrop'), false);
}

async function init() {
  initTheme();
  initTooltips();

  const hashView = window.location.hash.replace(/^#/, '');
  if (VIEW_TITLES[hashView]) state.view = hashView;

  window.addEventListener('hashchange', () => {
    const nextView = window.location.hash.replace(/^#/, '');
    if (VIEW_TITLES[nextView] && nextView !== state.view) {
      state.view = nextView;
      closeMobileNav();
      loadCurrentView();
    }
  });

  $('navMenu').querySelectorAll('.nav-item').forEach((btn) => {
    btn.addEventListener('click', () => {
      state.view = btn.dataset.view;
      window.location.hash = state.view;
      closeMobileNav();
      loadCurrentView();
    });
  });

  $('openSidebarBtn').addEventListener('click', () => {
    $('sidebar').classList.add('open');
    setOverlayOpen($('sidebarBackdrop'), true);
  });
  $('closeSidebarBtn').addEventListener('click', closeMobileNav);
  $('sidebarBackdrop').addEventListener('click', closeMobileNav);
  $('drawerCloseBtn').addEventListener('click', closeDrawer);
  $('drawerBackdrop').addEventListener('click', closeDrawer);
  $('glossaryBtn').addEventListener('click', openGlossary);
  $('refreshBtn').addEventListener('click', () => loadCurrentView(true));

  const selectPreset = (val) => {
    const prevPreset = state.preset;
    const customEl = $('customDates');
    const alreadyOpenCustom = val === 'custom' && prevPreset === 'custom' && customEl?.classList.contains('is-open');
    state.preset = val;
    $('presetSelect').value = val;
    setOverlayOpen(customEl, val === 'custom' && !alreadyOpenCustom);
    updateTopbarMeta();
    if (val !== 'custom' && (val !== prevPreset || !state.renderedView)) {
      loadCurrentView();
    }
  };
  $('presetSelect').addEventListener('change', () => selectPreset($('presetSelect').value));
  document.querySelectorAll('#quickPresetGroup .seg-btn').forEach((btn) => {
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      selectPreset(btn.dataset.preset);
    });
  });
  $('customDates').addEventListener('click', (e) => e.stopPropagation());
  $('applyCustomDateBtn').addEventListener('click', () => {
    state.start = $('startDateInput').value;
    state.end = $('endDateInput').value;
    if (!state.start || !state.end) { showToast('请选择完整起止日期'); return; }
    state.preset = 'custom';
    setOverlayOpen($('customDates'), false);
    loadCurrentView();
  });
  $('compareSelect').addEventListener('change', () => { state.compare = $('compareSelect').value; loadCurrentView(); });
  $('trafficSelect').addEventListener('change', () => { state.traffic = $('trafficSelect').value; loadCurrentView(); });

  $('internalMarkerBtn').addEventListener('click', async () => {
    try {
      const next = !state.internalMarker;
      const res = await apiPost('internal-marker', { enable: next });
      state.internalMarker = Boolean(res.internal_marker_active);
      syncInternalMarkerUI();
      showToast(state.internalMarker ? '已开启：本浏览器访问 IDE 自动归类为管理员内测' : '已关闭内测隔离（当前浏览器将按外部访问统计）');
    } catch (err) { showToast(err.message); }
  });

  $('exportToggleBtn').addEventListener('click', (e) => {
    e.stopPropagation();
    const menu = $('exportMenu');
    setOverlayOpen(menu, !menu.classList.contains('is-open'));
  });
  document.addEventListener('click', (e) => {
    if (!e.target.closest?.('.export-menu-wrap')) setOverlayOpen($('exportMenu'), false);
    if (!e.target.closest?.('#customDates, #presetSelect, #quickPresetGroup')) setOverlayOpen($('customDates'), false);
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      closeDrawer();
      closeMobileNav();
      setOverlayOpen($('exportMenu'), false);
      setOverlayOpen($('customDates'), false);
      setOverlayOpen($('opsTip'), false);
    }
  });
  let resizeRaf = 0;
  window.addEventListener('resize', () => {
    cancelAnimationFrame(resizeRaf);
    resizeRaf = requestAnimationFrame(() => {
      syncSlidingThumb($('quickPresetGroup'), '.seg-btn.active', 'seg-thumb', true);
      syncAllSubtabs($('mainContent'), true);
    });
  });

  $('exportMenu').querySelectorAll('button').forEach((b) => {
    b.addEventListener('click', () => {
      setOverlayOpen($('exportMenu'), false);
      const mode = b.dataset.export;
      const mod = mode === 'xlsx-all' ? 'all' : (state.view === 'feedback' ? 'surveys' : state.view);
      const fmt = mode === 'csv' ? 'csv' : 'xlsx';
      window.location.href = `/ops/export/${fmt}?${buildQuery({ module: mod })}`;
    });
  });

  // Position initial sliding pill without flash
  requestAnimationFrame(() => syncSlidingThumb($('quickPresetGroup'), '.seg-btn.active', 'seg-thumb', true));

  try {
    const boot = await apiGet('bootstrap');
    state.user = boot.user || 'admin';
    state.origin = boot.origin || window.location.origin;
    state.internalMarker = Boolean(boot.internal_marker_active);
    state.definitions = boot.definitions || [];
    $('userLabel').textContent = state.user;
    syncInternalMarkerUI();
  } catch (err) {
    showToast('初始化提示：' + err.message);
  }

  await loadCurrentView();
}

init();
