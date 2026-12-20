import {
  PALETTE, esc, fmtNum, fmtBytes, fmtSec, fmtMS,
  renderLineChart, renderBarChart, renderHBarList, renderDonutChart, renderDataTable,
} from './charts.js?v=2';

const VIEW_TITLES = {
  overview: '经营总览',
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

const state = {
  view: 'overview',
  preset: '30d',
  start: '',
  end: '',
  compare: 'previous',
  traffic: 'external',
  user: 'admin',
  origin: window.location.origin,
  internalMarker: false,
  definitions: [],
  reqStatus: 'all',
  reqQuery: '',
  surveyStatus: 'all',
  demandStatus: 'all',
  feedbackQuery: '',
};

const $ = (id) => document.getElementById(id);

function showToast(msg) {
  const el = $('toast');
  if (!el) return;
  el.textContent = msg;
  el.classList.add('show');
  clearTimeout(el._tm);
  el._tm = setTimeout(() => el.classList.remove('show'), 2600);
}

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
  const qs = buildQuery(extra);
  const res = await fetch(`/ops/api/${path}${qs ? '?' + qs : ''}`, { credentials: 'same-origin' });
  if (res.status === 401) {
    window.location.href = '/ops/login';
    throw new Error('登录已失效');
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `请求失败 (${res.status})`);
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
  return data;
}

function renderDelta(delta, suffix = '', invertGood = false) {
  if (!delta) return '';
  if (delta.change_pct === null || delta.change_pct === undefined) {
    if (delta.current > 0 && delta.previous === 0) {
      return `<span class="delta-pill delta-up">基期 0 · 新增</span>`;
    }
    return `<span class="delta-pill delta-flat">基期无数据</span>`;
  }
  const pct = Number(delta.change_pct);
  const up = pct > 0;
  const down = pct < 0;
  let cls = 'delta-flat';
  if (up) cls = invertGood ? 'delta-down' : 'delta-up';
  if (down) cls = invertGood ? 'delta-up' : 'delta-down';
  const sign = pct > 0 ? '+' : '';
  return `<span class="delta-pill ${cls}">${sign}${pct.toFixed(1)}%</span><span class="muted">基期 ${fmtNum(delta.previous)}${esc(suffix)}</span>`;
}

function openDrawer(title, html) {
  $('drawerTitle').textContent = title;
  $('drawerBody').innerHTML = html;
  $('drawerBackdrop').hidden = false;
  $('sideDrawer').hidden = false;
}

function closeDrawer() {
  $('drawerBackdrop').hidden = true;
  $('sideDrawer').hidden = true;
}

async function openDrilldown(dim, val) {
  openDrawer('正在下钻加载...', '<div class="loading-box">加载明细数据...</div>');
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
      status: '状态', cache_hit: '缓存命中', link_mode: '链接方式', compile_ms: '编译(ms)', queue_ms: '排队(ms)',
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
      columns: keys.map((k) => ({ key: k, label: labelMap[k] || k })),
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
    <div class="card" style="margin-bottom:10px;padding:12px 14px">
      <div style="display:flex;justify-content:space-between;gap:8px;margin-bottom:4px">
        <strong>${esc(d.metric)}</strong>
        <span class="tag tag-accent">${esc(d.scope)}</span>
      </div>
      <div class="muted" style="font-size:12.5px;line-height:1.6">${esc(d.definition)}</div>
    </div>
  `).join('');
  openDrawer('核心指标计算口径与数据声明', html || '<div class="empty-box">暂无说明</div>');
}

function syncInternalMarkerUI() {
  const dot = $('internalMarkerDot');
  const txt = $('internalMarkerText');
  if (dot) dot.classList.toggle('is-on', state.internalMarker);
  if (txt) txt.textContent = state.internalMarker ? '已标记内部测试' : '未标记内部';
}

// ==================== Module 1: Overview ====================
async function renderOverview(root, forceRefresh = false) {
  const d = await apiGet('overview', forceRefresh ? { refresh: '1' } : {});

  // Update sidebar pending badges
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

  const histEntry = (d.traffic_breakdown || []).find((x) => x.traffic_class === 'historical_uncertain');
  const showHistPrompt = state.traffic === 'external' && histEntry && histEntry.builds > 0 && d.kpis.builds.current === 0;

  root.innerHTML = `
    ${showHistPrompt ? `
      <div class="banner banner-warn">
        <div>
          <strong>提示：当前仅显示升级后的「外部真实流量」。</strong>
          检测到所选区间内有 <b>${fmtNum(histEntry.builds)}</b> 次升级前回填编译已诚实归类为「历史不确定流量」（避免将 no_cache 误判为测试流量）。
        </div>
        <button type="button" class="btn btn-sm btn-primary" id="switchWithHistBtn">切换查看含历史数据</button>
      </div>
    ` : ''}

    <div class="banner banner-info">
      <div>
        <strong>数据覆盖范围（北京时间）：</strong>
        编译记录起于 <b>${esc(d.coverage.earliest_build_day || '暂无')}</b> ·
        行为埋点起于 <b>${esc(d.coverage.earliest_event_day || '等待首条事件')}</b> ·
        历史回填时间 <b>${esc(d.coverage.historical_backfill_at || '未执行')}</b>。
        <span class="muted">${esc(d.coverage.visitor_disclaimer)}</span>
      </div>
      <span class="tag">${esc(d.range.start_day)} ~ ${esc(d.range.end_day)}</span>
    </div>

    <!-- Real-time Today & All-time Snapshot -->
    <div class="kpi-grid">
      <div class="kpi-card">
        <div class="kpi-label"><span>今日访问人数 UV</span><span class="tag tag-accent">实时</span></div>
        <div class="kpi-val">${fmtNum(d.today_uv)}</div>
        <div class="kpi-sub">今日 PV ${fmtNum(d.today_pv)} · 新增 ${fmtNum(d.today_new_users)} · 回访 ${fmtNum(d.today_returning_users)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>当前活跃访客</span><span class="tag tag-green">近15分钟</span></div>
        <div class="kpi-val">${fmtNum(d.current_active_users)}</div>
        <div class="kpi-sub">累计访客标识 ${fmtNum(d.cumulative_users)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>今日 / 累计编译</span></div>
        <div class="kpi-val">${fmtNum(d.today_builds)} <span class="muted" style="font-size:14px">/ ${fmtNum(d.cumulative_builds)}</span></div>
        <div class="kpi-sub">今日下载 ${fmtNum(d.today_downloads)} · 今日烧录成功 ${fmtNum(d.today_flash_successes)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>待处理事项</span></div>
        <div class="kpi-val">${fmtNum((d.pending_lib_requests || 0) + (d.pending_demands || 0))}</div>
        <div class="kpi-sub">待审库申请 ${fmtNum(d.pending_lib_requests)} · 待办需求 ${fmtNum(d.pending_demands)} · 今日问卷 ${fmtNum(d.today_surveys)}</div>
      </div>
    </div>

    <!-- Selected Period KPIs with YoY/MoM/PoP Comparison -->
    <div class="kpi-grid">
      <div class="kpi-card">
        <div class="kpi-label"><span>区间去重 UV</span></div>
        <div class="kpi-val">${fmtNum(d.kpis.uv.current)}</div>
        <div class="kpi-sub">${renderDelta(d.kpis.uv)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>页面访问量 PV</span></div>
        <div class="kpi-val">${fmtNum(d.kpis.pv.current)}</div>
        <div class="kpi-sub">${renderDelta(d.kpis.pv)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>新增 / 回访访客</span></div>
        <div class="kpi-val">${fmtNum(d.kpis.new_users.current)} <span class="muted" style="font-size:14px">/ ${fmtNum(d.kpis.returning_users.current)}</span></div>
        <div class="kpi-sub">${renderDelta(d.kpis.new_users)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>区间编译次数</span></div>
        <div class="kpi-val">${fmtNum(d.kpis.builds.current)}</div>
        <div class="kpi-sub">${renderDelta(d.kpis.builds)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>编译成功率</span></div>
        <div class="kpi-val">${Number(d.kpis.build_success_rate.current).toFixed(1)}%</div>
        <div class="kpi-sub">${renderDelta(d.kpis.build_success_rate, '%')}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>固件下载次数</span></div>
        <div class="kpi-val">${fmtNum(d.kpis.downloads.current)}</div>
        <div class="kpi-sub">${renderDelta(d.kpis.downloads)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>烧录成功次数</span></div>
        <div class="kpi-val">${fmtNum(d.kpis.flash_successes.current)}</div>
        <div class="kpi-sub">${renderDelta(d.kpis.flash_successes)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>人均编译 / 新增问卷</span></div>
        <div class="kpi-val">${Number(d.kpis.avg_builds_per_user.current).toFixed(1)} <span class="muted" style="font-size:14px">/ ${fmtNum(d.kpis.new_surveys.current)}</span></div>
        <div class="kpi-sub">冷编 P95 ${fmtMS(d.range_p95_compile_ms)} · 缓存命中 ${Number(d.range_cache_hit_rate).toFixed(1)}%</div>
      </div>
    </div>

    <!-- Main Trends -->
    <div class="grid-2">
      <div class="card">
        <div class="card-head">
          <h2 class="card-title">编译与交付趋势（点击节点可下钻当日任务）</h2>
          <span class="card-sub">${d.trend_granularity === 'hour' ? '按小时 (北京时间)' : '按日 (北京时间)'}</span>
        </div>
        <div id="ovBuildChart"></div>
      </div>
      <div class="card">
        <div class="card-head">
          <h2 class="card-title">访问人数 UV 与页面 PV 趋势</h2>
          <span class="card-sub">对比基期 ${esc(d.compare_range.start_day)} ~ ${esc(d.compare_range.end_day)}</span>
        </div>
        <div id="ovTrafficChart"></div>
      </div>
    </div>

    <!-- Rankings & Funnel Snapshot -->
    <div class="grid-3">
      <div class="card">
        <div class="card-head"><h2 class="card-title">热门开发板 Top 8</h2><span class="card-sub">点击下钻配置</span></div>
        <div id="ovTopBoards"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">热门来源渠道</h2><span class="card-sub">点击下钻引荐</span></div>
        <div id="ovTopChannels"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">热门库 Top 8</h2><span class="card-sub">点击下钻板卡</span></div>
        <div id="ovTopLibs"></div>
      </div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">核心转化漏斗速览</h2><span class="card-sub">完整双分支见「产品转化漏斗」</span></div>
        <div id="ovMiniFunnel"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">全站流量分类分布（含隔离测试流量）</h2><span class="card-sub">服务端密码学校验</span></div>
        <div id="ovTrafficSplit"></div>
      </div>
    </div>
  `;

  $('switchWithHistBtn')?.addEventListener('click', () => {
    state.traffic = 'external_historical';
    $('trafficSelect').value = 'external_historical';
    loadCurrentView();
  });

  const trend = d.trend || [];
  renderLineChart($('ovBuildChart'), {
    labels: trend.map((x) => x.label),
    series: [
      { name: '总编译', data: trend.map((x) => x.builds), color: PALETTE[0] },
      { name: '编译成功', data: trend.map((x) => x.build_successes), color: PALETTE[6] },
      { name: '编译失败', data: trend.map((x) => x.build_failures), color: PALETTE[4] },
      { name: '固件下载', data: trend.map((x) => x.downloads), color: PALETTE[1] },
    ],
    onClickIndex: (idx) => { if (trend[idx]?.day) openDrilldown('day', trend[idx].day); },
  });

  renderLineChart($('ovTrafficChart'), {
    labels: trend.map((x) => x.label),
    series: [
      { name: '访问 UV', data: trend.map((x) => x.uv), color: PALETTE[1] },
      { name: '页面 PV', data: trend.map((x) => x.pv), color: PALETTE[3] },
      { name: '新增用户', data: trend.map((x) => x.new_users), color: PALETTE[0] },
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

  renderDonutChart($('ovTrafficSplit'), (d.traffic_breakdown || []).map((t) => ({
    label: `${t.label} (编${t.builds}/访${t.visitors})`, value: Math.max(t.builds, t.visitors),
  })), { centerLabel: '流量总计' });
}

// ==================== Module 2: Growth & Retention ====================
async function renderGrowth(root) {
  const d = await apiGet('growth');
  const fmtRet = (v) => (v === null || v === undefined ? '未满期' : `${Number(v).toFixed(1)}%`);

  root.innerHTML = `
    <div class="banner banner-info">
      <div>${esc(d.disclaimer)}</div>
    </div>

    <div class="kpi-grid">
      <div class="kpi-card"><div class="kpi-label"><span>DAU / WAU / MAU</span></div>
        <div class="kpi-val">${fmtNum(d.dau)} / ${fmtNum(d.wau)} / ${fmtNum(d.mau)}</div>
        <div class="kpi-sub">粘性 DAU÷MAU = ${Number(d.stickiness_pct).toFixed(1)}%</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>访客 → 会话 → 活跃 → 编译</span></div>
        <div class="kpi-val">${fmtNum(d.range_visitors)} <span class="muted" style="font-size:14px">访客</span></div>
        <div class="kpi-sub">会话 ${fmtNum(d.range_sessions)} · 活跃 ${fmtNum(d.range_active_users)} · 编译 ${fmtNum(d.range_build_users)}</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>次日 / 7日 / 30日留存</span></div>
        <div class="kpi-val">${fmtRet(d.d1_retention_pct)} / ${fmtRet(d.d7_retention_pct)} / ${fmtRet(d.d30_retention_pct)}</div>
        <div class="kpi-sub">仅统计已满观察期的首访队列</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>高频 / 重度用户</span></div>
        <div class="kpi-val">${fmtNum(d.frequent_users)} / ${fmtNum(d.heavy_users)}</div>
        <div class="kpi-sub">最长连续使用 ${fmtNum(d.max_streak_days)} 天</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>单次访问停留时长</span></div>
        <div class="kpi-val">${fmtSec(d.p50_session_sec)}</div>
        <div class="kpi-sub">均值 ${fmtSec(d.avg_session_sec)} · P90 ${fmtSec(d.p90_session_sec)}</div></div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">新增与回访每日趋势</h2><span class="card-sub">堆叠柱状图</span></div>
        <div id="grDailyChart"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">7 日滚动未回访流失趋势</h2><span class="card-sub">前 7 天活跃者在近 7 天未回访比例</span></div>
        <div id="grChurnChart"></div>
      </div>
    </div>

    <div class="grid-3">
      <div class="card"><div class="card-head"><h2 class="card-title">使用频率分布（按编译次数）</h2></div><div id="grFreq"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">单次会话停留时长分布</h2></div><div id="grDur"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">用户连续使用天数分布</h2></div><div id="grStreak"></div></div>
    </div>

    <div class="card">
      <div class="card-head">
        <h2 class="card-title">首访日期留存分组分析（Cohort 矩阵）</h2>
        <span class="card-sub">未满观察期严格显示「未满期」，绝不显示为 0%</span>
      </div>
      <div class="table-wrap" id="grCohortTable"></div>
    </div>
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
    const alpha = Math.min(0.45, Math.max(0.06, Number(pct) / 140));
    return `background:rgba(15,118,110,${alpha.toFixed(2)})`;
  };
  const cohorts = d.cohorts || [];
  const renderCell = (mature, users, pct) => {
    if (!mature) return `<td class="cohort-cell cohort-immature">未满期</td>`;
    return `<td class="cohort-cell" style="${heatBg(pct)}">${Number(pct).toFixed(1)}% <small class="muted">(${users})</small></td>`;
  };
  $('grCohortTable').innerHTML = cohorts.length
    ? `<table class="ops-table">
        <thead><tr><th>首访日期 (北京)</th><th class="num">新增队列规模</th><th style="text-align:center">次日留存 (D+1)</th><th style="text-align:center">7日留存 (D+7)</th><th style="text-align:center">30日留存 (D+30)</th></tr></thead>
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

// ==================== Module 3: Traffic Sources & UTM Generator ====================
async function renderSources(root) {
  const d = await apiGet('sources');

  root.innerHTML = `
    <div class="banner banner-info"><div>${esc(d.disclaimer)}</div></div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">渠道访客分布</h2></div>
        <div id="srcDonut"></div>
      </div>
      <div class="card">
        <div class="card-head">
          <h2 class="card-title">推广链接生成器 (UTM)</h2>
          <span class="card-sub">投放闲鱼、微信群、B站、GitHub 追踪真实转化</span>
        </div>
        <div style="display:flex;gap:6px;flex-wrap:wrap;margin-bottom:10px" id="utmPresets">
          <button type="button" class="btn btn-xs btn-ghost" data-p="xianyu|listing|esp32_free">闲鱼商品页</button>
          <button type="button" class="btn btn-xs btn-ghost" data-p="wechat|group|arduino_study">微信技术群</button>
          <button type="button" class="btn btn-xs btn-ghost" data-p="qq|group|maker_club">QQ 交流群</button>
          <button type="button" class="btn btn-xs btn-ghost" data-p="bilibili|video|otg_demo">B站视频简介</button>
          <button type="button" class="btn btn-xs btn-ghost" data-p="github|readme|open_source">GitHub README</button>
        </div>
        <form id="utmForm">
          <div class="form-grid">
            <label class="field"><span>链接备注名称 *</span><input id="utmLabel" placeholder="例如：闲鱼-ESP32免装IDE" required maxlength="80" /></label>
            <label class="field"><span>utm_source (来源) *</span><input id="utmSource" placeholder="xianyu / wechat / bilibili" required maxlength="64" /></label>
            <label class="field"><span>utm_medium (媒介)</span><input id="utmMedium" placeholder="listing / group / video" maxlength="64" /></label>
            <label class="field"><span>utm_campaign (活动)</span><input id="utmCampaign" placeholder="2026_q4_promo" maxlength="80" /></label>
            <label class="field"><span>utm_content (素材标识)</span><input id="utmContent" placeholder="cover_a / comment_top" maxlength="80" /></label>
            <label class="field"><span>落地页路径</span><input id="utmPath" value="/" maxlength="80" /></label>
          </div>
          <div style="margin-top:8px;padding:8px 10px;border-radius:7px;background:var(--surface-alt);font-size:12px;word-break:break-all" class="mono" id="utmPreview">${esc(state.origin)}/</div>
          <div class="form-actions">
            <button type="submit" class="btn btn-sm btn-primary">保存并生成链接</button>
            <button type="button" class="btn btn-sm btn-ghost" id="utmCopyPreviewBtn">复制预览链接</button>
          </div>
        </form>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">各渠道访客与编译转化明细</h2><span class="card-sub">点击渠道名下钻</span></div>
      <div id="srcChannelTable"></div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">外部引荐域名排行</h2></div>
        <div id="srcRefTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">UTM 活动归因效果</h2></div>
        <div id="srcUtmTable"></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">已保存的推广链接库</h2></div>
      <div id="srcSavedLinks"></div>
    </div>
  `;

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
  $('utmCopyPreviewBtn').addEventListener('click', () => {
    navigator.clipboard?.writeText($('utmPreview').textContent).then(() => showToast('已复制推广链接'));
  });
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
      navigator.clipboard?.writeText(res.full_url).catch(() => {});
      showToast('已保存并复制推广链接！');
      loadCurrentView();
    } catch (err) { showToast('保存失败：' + err.message); }
  });

  renderDataTable($('srcChannelTable'), {
    columns: [
      { key: 'label', label: '来源渠道', render: (r) => `<span class="clickable" data-ch="${esc(r.channel)}">${esc(r.label)}</span>` },
      { key: 'visitors', label: '访客 UV', num: true, render: (r) => `<b>${fmtNum(r.visitors)}</b>` },
      { key: 'share_pct', label: '占比', num: true, render: (r) => `${r.share_pct}%` },
      { key: 'sessions', label: '会话', num: true },
      { key: 'builders', label: '编译访客', num: true },
      { key: 'conversion_pct', label: '编译转化率', num: true, render: (r) => `<span class="tag tag-accent">${r.conversion_pct}%</span>` },
      { key: 'builds', label: '编译次数', num: true },
      { key: 'downloads', label: '下载固件', num: true },
      { key: 'flash_successes', label: '烧录成功', num: true },
    ],
    rows: d.channels || [],
    searchable: false,
  });
  $('srcChannelTable').querySelectorAll('[data-ch]').forEach((el) => {
    el.addEventListener('click', () => openDrilldown('channel', el.dataset.ch));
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
          `<button type="button" class="btn btn-xs btn-danger utm-del" data-id="${r.id}">删除</button></div>`,
      },
    ],
    rows: d.saved_links || [],
    emptyText: '尚未创建推广链接',
  });
  $('srcSavedLinks').querySelectorAll('.utm-copy').forEach((b) => {
    b.addEventListener('click', () => navigator.clipboard?.writeText(b.dataset.url).then(() => showToast('已复制链接')));
  });
  $('srcSavedLinks').querySelectorAll('.utm-del').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm('确认删除该推广链接记录？')) return;
      await apiPost('utm-links', { action: 'delete', id: Number(b.dataset.id) });
      showToast('已删除');
      loadCurrentView();
    });
  });
}

// ==================== Module 4: User Device Profile ====================
async function renderDevices(root) {
  const d = await apiGet('devices');
  const cap = d.capabilities || {};

  root.innerHTML = `
    <div class="banner banner-info"><div>${esc(d.disclaimer)}</div></div>

    <div class="kpi-grid">
      <div class="kpi-card">
        <div class="kpi-label"><span>WebSerial 浏览器支持率</span></div>
        <div class="kpi-val">${Number(cap.webserial_pct || 0).toFixed(1)}%</div>
        <div class="kpi-sub">支持 ${fmtNum(cap.webserial_yes)} · 不支持 ${fmtNum(cap.webserial_no)} · 未上报 ${fmtNum(cap.webserial_unknown)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>WebUSB (OTG) 浏览器支持率</span></div>
        <div class="kpi-val">${Number(cap.webusb_pct || 0).toFixed(1)}%</div>
        <div class="kpi-sub">支持 ${fmtNum(cap.webusb_yes)} · 不支持 ${fmtNum(cap.webusb_no)} · 未上报 ${fmtNum(cap.webusb_unknown)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>已捕获设备兼容故障</span></div>
        <div class="kpi-val">${fmtNum((d.compat_issues || []).reduce((a, b) => a + b.events, 0))}</div>
        <div class="kpi-sub">按设备 / 系统 / 浏览器 / 错误码聚类</div>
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
        <div class="card-head"><h2 class="card-title">操作系统分布与编译/烧录成功率</h2></div>
        <div id="devOSTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">浏览器分布与编译/烧录成功率</h2></div>
        <div id="devBrowserTable"></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">设备连接与烧录兼容性问题排行</h2><span class="card-sub">来自真实 device_connect_fail / flash_failed 事件</span></div>
      <div id="devCompatTable"></div>
    </div>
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
    { key: 'visitors', label: '访客 UV', num: true },
    { key: 'share_pct', label: '占比', num: true, render: (r) => `${r.share_pct}%` },
    { key: 'builds', label: '编译数', num: true },
    { key: 'build_success_rate', label: '编译成功%', num: true, render: (r) => `${r.build_success_rate}%` },
    { key: 'flash_successes', label: '烧录成功', num: true },
    { key: 'flash_success_rate', label: '烧录成功%', num: true, render: (r) => (r.flash_starts > 0 ? `${r.flash_success_rate}%` : '—') },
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
      { key: 'events', label: '触发次数', num: true },
    ],
    rows: d.compat_issues || [],
    emptyText: '所选时段内暂无设备连接/烧录报错',
  });
}

// ==================== Module 5: Boards Analysis ====================
async function renderBoards(root) {
  const d = await apiGet('boards');
  root.innerHTML = `
    <div class="kpi-grid">
      <div class="kpi-card"><div class="kpi-label"><span>总编译次数</span></div><div class="kpi-val">${fmtNum(d.total_builds)}</div><div class="kpi-sub">覆盖白名单全 9 款开发板</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>Split-Link 占比</span></div><div class="kpi-val">${Number(d.split_link_pct).toFixed(1)}%</div><div class="kpi-sub">Split-Link ${fmtNum(d.split_link_total)} · 标准链接 ${fmtNum(d.standard_link_total)}</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>成品缓存命中</span></div><div class="kpi-val">${fmtNum(d.cache_hit_total)}</div><div class="kpi-sub">免编译秒出固件</div></div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">开发板综合排行（点击板卡名下钻参数与内核）</h2></div>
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
      <div class="card-head"><h2 class="card-title">各架构冷编耗时 P95 趋势 (ms)</h2></div>
      <div id="bdLatencyChart"></div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">Flash / PSRAM / 分区表等板卡参数热度</h2></div>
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
      { key: 'arch_pool', label: '架构' },
      { key: 'unique_users', label: '独立用户', num: true },
      { key: 'builds', label: '编译数', num: true, render: (r) => `<b>${fmtNum(r.builds)}</b>` },
      { key: 'success_rate', label: '成功率', num: true, render: (r) => `<span class="tag ${r.success_rate >= 85 ? 'tag-green' : 'tag-amber'}">${r.success_rate}%</span>` },
      { key: 'p50_compile_ms', label: 'P50 编译', num: true, render: (r) => fmtMS(r.p50_compile_ms) },
      { key: 'p95_compile_ms', label: 'P95 编译', num: true, render: (r) => fmtMS(r.p95_compile_ms) },
      { key: 'split_link_pct', label: 'Split-Link%', num: true, render: (r) => `${r.split_link_pct}%` },
      { key: 'cache_hit_rate', label: '缓存命中%', num: true, render: (r) => `${r.cache_hit_rate}%` },
      { key: 'flash_success_rate', label: '烧录成功%', num: true, render: (r) => r.flash_starts > 0 ? `${r.flash_success_rate}% (${r.flash_successes}/${r.flash_starts})` : '—' },
    ],
    rows: d.boards || [],
  });
  $('bdMainTable').querySelectorAll('[data-b]').forEach((el) => {
    el.addEventListener('click', () => openDrilldown('board', el.dataset.b));
  });

  renderDonutChart($('bdArchDonut'), (d.arch_share || []).map((a) => ({ label: a.label, value: a.builds })), { centerLabel: '总编译' });

  renderDataTable($('bdCoreTable'), {
    columns: [
      { key: 'core_version', label: 'ESP32 Core 版本', render: (r) => `<span class="tag tag-blue">${esc(r.core_version)}</span>` },
      { key: 'builds', label: '编译数', num: true },
      { key: 'share_pct', label: '占比', num: true, render: (r) => `${r.share_pct}%` },
      { key: 'unique_users', label: '独立用户', num: true },
      { key: 'success_rate', label: '成功率', num: true, render: (r) => `${r.success_rate}%` },
      { key: 'p95_ms', label: '冷编 P95', num: true, render: (r) => fmtMS(r.p95_ms) },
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

// ==================== Module 6: Library Ecosystem & Missing Libraries ====================
async function renderLibraries(root) {
  const d = await apiGet('libraries', { status: state.reqStatus, q: state.reqQuery });

  root.innerHTML = `
    <div class="banner banner-info">
      <div>
        <strong>防误判去重规则：</strong>
        缺失头文件与编译失败均同时展示 <b>总失败次数</b>、<b>独立受影响用户数</b>、<b>独立构建指纹数</b>，优先按受影响用户数排序，避免单个用户反复编译同一份出错代码误导库适配决策。
      </div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">失败原因智能归类</h2><span class="card-sub">区分缺库 / 选错板 / 架构与内核不兼容 / 代码错误</span></div>
        <div id="libFailDonut"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">失败归类三维度对照</h2></div>
        <div id="libFailCatTable"></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head">
        <h2 class="card-title">缺失头文件排行榜（点击头文件下钻受影响板卡与内核）</h2>
        <span class="card-sub">按独立受影响用户降序</span>
      </div>
      <div id="libMissingTable"></div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">热门库排行与环比增长</h2><span class="card-sub">点击库名下钻板卡分布</span></div>
        <div id="libTopTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">不兼容库 / 选错开发板 / Core 版本冲突排行</h2></div>
        <div id="libIncompatTable"></div>
      </div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">库 × 开发板组合矩阵 Top 30</h2></div>
      <div id="libMatrixTable"></div>
    </div>

    <div class="card">
      <div class="card-head">
        <h2 class="card-title">重复库申请聚合与需求热度排行</h2>
        <span class="card-sub">热度分 = 申请次数×4 + 同名缺失头文件受影响用户×3 + 优先级加权</span>
      </div>
      <div id="libGroupTable"></div>
    </div>

    <div class="card">
      <div class="card-head">
        <h2 class="card-title">用户提交的库兼容申请管理（全部 ${fmtNum(d.total_requests)} 份）</h2>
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

  renderDonutChart($('libFailDonut'), (d.failure_categories || []).map((c) => ({ label: c.label, value: c.total_failures })), { centerLabel: '总失败' });

  renderDataTable($('libFailCatTable'), {
    columns: [
      { key: 'label', label: '诊断类别' },
      { key: 'total_failures', label: '总失败次', num: true },
      { key: 'unique_users', label: '独立受影响用户', num: true, render: (r) => `<b>${fmtNum(r.unique_users)}</b>` },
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
      { key: 'unique_users', label: '独立受影响用户', num: true, render: (r) => `<b>${fmtNum(r.unique_users)}</b>` },
      { key: 'unique_builds', label: '独立构建数', num: true },
      { key: 'total_failures', label: '总失败次数', num: true },
      { key: 'affected_boards', label: '涉及开发板', render: (r) => esc((r.affected_boards || []).join(', ')) },
      { key: 'last_seen', label: '最近出现' },
    ],
    rows: d.missing_headers || [],
    emptyText: '区间内未捕获缺失头文件报错',
  });
  $('libMissingTable').querySelectorAll('[data-mh]').forEach((el) => {
    el.addEventListener('click', () => openDrilldown('missing_header', el.dataset.mh));
  });

  renderDataTable($('libTopTable'), {
    columns: [
      { key: 'library', label: '库名称', render: (r) => `<span class="clickable" data-lib="${esc(r.library)}">${esc(r.library)}</span>` },
      { key: 'builds', label: '使用次数', num: true },
      { key: 'unique_users', label: '独立用户', num: true },
      { key: 'growth_pct', label: '环比增长', num: true, render: (r) => r.growth_pct === null ? '<span class="muted">新增</span>' : `<span class="tag ${r.growth_pct >= 0 ? 'tag-green' : 'tag-red'}">${r.growth_pct >= 0 ? '+' : ''}${r.growth_pct}%</span>` },
      { key: 'success_rate', label: '成功率', num: true, render: (r) => `${r.success_rate}%` },
    ],
    rows: d.top_libraries || [],
    pageSize: 10,
  });
  $('libTopTable').querySelectorAll('[data-lib]').forEach((el) => {
    el.addEventListener('click', () => openDrilldown('library', el.dataset.lib));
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

  renderDataTable($('libMatrixTable'), {
    columns: [
      { key: 'library', label: '库名' },
      { key: 'board_name', label: '开发板' },
      { key: 'builds', label: '编译次数', num: true },
      { key: 'unique_users', label: '独立用户', num: true },
      { key: 'success_rate', label: '成功率', num: true, render: (r) => `${r.success_rate}%` },
    ],
    rows: d.lib_board_matrix || [],
    pageSize: 10,
  });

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
            : '<span class="muted">—</span>',
      },
    ],
    rows: d.request_groups || [],
    searchable: false,
    emptyText: '暂无用户提交的库申请',
  });
  $('libGroupTable').querySelectorAll('.lib-merge').forEach((b) => {
    b.addEventListener('click', async () => {
      const res = await apiPost('libraries', { action: 'merge', normalized_key: b.dataset.key, canonical_id: Number(b.dataset.id) });
      showToast(`已合并 ${res.merged || 0} 条重复申请`);
      loadCurrentView();
    });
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
      { key: 'note', label: '用户说明 / 联系', render: (r) => `${esc(r.note || '—')}${r.contact ? `<div class="muted">联系: ${esc(r.contact)}</div>` : ''}` },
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
            <input class="lr-note" data-id="${r.id}" value="${esc(r.admin_notes || '')}" placeholder="备注..." style="width:110px" />
            <button type="button" class="btn btn-xs btn-primary lr-save" data-id="${r.id}">保存</button>
            <button type="button" class="btn btn-xs btn-danger lr-del" data-id="${r.id}">删</button>
          </div>`,
      },
    ],
    rows: d.requests || [],
    searchable: false,
    emptyText: '暂无匹配的库兼容申请',
  });
  $('libReqTable').querySelectorAll('.lr-save').forEach((b) => {
    b.addEventListener('click', async () => {
      const id = Number(b.dataset.id);
      const wrap = b.closest('.inline-edit');
      await apiPost('libraries', {
        action: 'update', id,
        status: wrap.querySelector('.lr-st').value,
        priority: wrap.querySelector('.lr-pr').value,
        admin_notes: wrap.querySelector('.lr-note').value,
      });
      showToast('库申请状态已更新');
      loadCurrentView();
    });
  });
  $('libReqTable').querySelectorAll('.lr-del').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm('确认永久删除该条库申请记录？')) return;
      await apiPost('libraries', { action: 'delete', id: Number(b.dataset.id) });
      showToast('已删除');
      loadCurrentView();
    });
  });
}

// ==================== Module 7: Product Funnel ====================
async function renderFunnel(root) {
  const d = await apiGet('funnel');
  const pc = d.post_compile || {};
  const topUsers = Math.max(1, (d.main_stages && d.main_stages[0]?.users) || 1);

  const stageRows = (list, barClass = '') => list.map((s) => {
    const w = Math.min(100, Math.round((s.users / topUsers) * 100));
    return `<div class="funnel-row">
      <div style="font-weight:600;font-size:12.5px">${esc(s.label)}</div>
      <div class="funnel-track"><div class="funnel-bar ${barClass}" style="width:${w}%"></div></div>
      <div class="funnel-nums"><b>${fmtNum(s.users)} 人</b> · 步转化 ${s.step_conv_pct}% <span class="muted">(流失 ${s.drop_off_pct}%)</span></div>
    </div>`;
  }).join('');

  root.innerHTML = `
    <div class="banner banner-info"><div>${esc(d.disclaimer)}</div></div>

    <div class="kpi-grid">
      <div class="kpi-card"><div class="kpi-label"><span>首次编译成功中位耗时</span></div>
        <div class="kpi-val">${d.first_success_sample > 0 ? fmtSec(d.first_success_p50_sec) : '—'}</div>
        <div class="kpi-sub">均值 ${d.first_success_sample > 0 ? fmtSec(d.first_success_avg_sec) : '—'} · 样本 ${fmtNum(d.first_success_sample)} 人</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>首编失败后重试率</span></div>
        <div class="kpi-val">${Number(d.retry_rate_pct).toFixed(1)}%</div>
        <div class="kpi-sub">首编失败 ${fmtNum(d.first_fail_users)} 人 · 重试 ${fmtNum(d.retried_after_fail)} 人</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>首编失败后最终成功</span></div>
        <div class="kpi-val">${Number(d.recovery_rate_pct).toFixed(1)}%</div>
        <div class="kpi-sub">最终恢复成功 ${fmtNum(d.recovered_after_fail)} 人</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>编译后实际交付率</span></div>
        <div class="kpi-val">${Number(pc.action_adoption_pct || 0).toFixed(1)}%</div>
        <div class="kpi-sub">仅下载 ${fmtNum(pc.download_only_users)} · 仅烧录 ${fmtNum(pc.flash_only_users)} · 两者都用 ${fmtNum(pc.both_paths_users)} · 离开 ${fmtNum(pc.neither_action_users)}</div></div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">核心产品路径与双分支转化漏斗</h2><span class="card-sub">独立去重访客口径</span></div>
      <div class="funnel-flow">${stageRows(d.main_stages || [])}</div>
      <div class="funnel-branches">
        <div>
          <h3 style="margin:0 0 10px;font-size:13.5px;color:var(--blue)">路径 A · 固件下载分支（权威 API 200 验签）</h3>
          <div class="funnel-flow">${stageRows(d.download_branch || [], 'is-dl')}</div>
        </div>
        <div>
          <h3 style="margin:0 0 10px;font-size:13.5px;color:var(--purple)">路径 B · 浏览器在线烧录分支（WebSerial / OTG）</h3>
          <div class="funnel-flow">${stageRows(d.flash_branch || [], 'is-fl')}</div>
        </div>
      </div>
    </div>

    <div class="grid-2">
      <div class="card">
        <div class="card-head"><h2 class="card-title">工程管理与串口工具使用统计</h2></div>
        <div id="fnFeatureTable"></div>
      </div>
      <div class="card">
        <div class="card-head"><h2 class="card-title">示例模板使用排行</h2></div>
        <div id="fnExampleTable"></div>
      </div>
    </div>
  `;

  renderDataTable($('fnFeatureTable'), {
    columns: [
      { key: 'label', label: 'IDE 功能事件' },
      { key: 'events', label: '触发次数', num: true },
      { key: 'unique_users', label: '独立使用访客', num: true },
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

// ==================== Module 8: Surveys & Unified Demand Center ====================
async function renderFeedback(root) {
  const d = await apiGet('feedback', { status: state.surveyStatus, demand_status: state.demandStatus, q: state.feedbackQuery });

  root.innerHTML = `
    <div class="kpi-grid">
      <div class="kpi-card"><div class="kpi-label"><span>累计有效问卷</span></div><div class="kpi-val">${fmtNum(d.total_surveys)}</div><div class="kpi-sub">5★ ${d.rating_dist[4]} · 4★ ${d.rating_dist[3]} · 3★ ${d.rating_dist[2]} · 1-2★ ${d.rating_dist[0] + d.rating_dist[1]}</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>平均满意度评分</span></div><div class="kpi-val">${Number(d.avg_rating || 0).toFixed(2)} / 5</div><div class="kpi-sub">好评率(≥4★) ${Number(d.satisfied_pct || 0).toFixed(1)}%</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>产品需求池条目</span></div><div class="kpi-val">${fmtNum((d.demands || []).length)}</div><div class="kpi-sub">按透明可解释得分自动排序</div></div>
    </div>

    <div class="grid-3">
      <div class="card"><div class="card-head"><h2 class="card-title">问卷设备 & 场景分布</h2></div><div id="fbDevice"></div><div style="height:10px"></div><div id="fbUseCase"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">图形化积木 & 在线仿真需求</h2></div><div id="fbBlocks"></div><div style="height:10px"></div><div id="fbSim"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">评分趋势</h2></div><div id="fbRatingChart"></div></div>
    </div>

    <!-- Unified Product Demand Backlog -->
    <div class="card">
      <div class="card-head">
        <div>
          <h2 class="card-title">产品需求优先级中心（透明可解释决策排序）</h2>
          <div class="card-sub">${esc(d.scoring_formula)}</div>
        </div>
        <div class="inline-edit">
          <select id="dmStatusSel">
            <option value="all" ${state.demandStatus === 'all' ? 'selected' : ''}>全部需求状态</option>
            <option value="pending" ${state.demandStatus === 'pending' ? 'selected' : ''}>待评估</option>
            <option value="planned" ${state.demandStatus === 'planned' ? 'selected' : ''}>已排期</option>
            <option value="in_progress" ${state.demandStatus === 'in_progress' ? 'selected' : ''}>开发中</option>
            <option value="done" ${state.demandStatus === 'done' ? 'selected' : ''}>已完成</option>
            <option value="declined" ${state.demandStatus === 'declined' ? 'selected' : ''}>暂不做</option>
          </select>
          <button type="button" class="btn btn-xs btn-primary" id="dmFilterBtn">筛选</button>
        </div>
      </div>

      <form id="newDemandForm" style="padding:12px;border-radius:8px;background:var(--surface-alt);margin-bottom:14px">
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
          <button type="submit" class="btn btn-sm btn-primary">+ 添加至需求池</button>
          <span class="muted" id="dmScorePreview">预计排序分：32.5</span>
        </div>
      </form>

      <div id="fbDemandTable"></div>
    </div>

    <!-- Survey feedback table -->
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

    <div class="card">
      <div class="card-head"><h2 class="card-title">最近管理操作审计历史</h2></div>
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
    height: 170,
    series: [{ name: '日均评分', data: rt.map((x) => x.avg_rating), color: PALETTE[2] }],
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
      showToast('已加入产品需求池');
      loadCurrentView();
    } catch (err) { showToast('创建失败：' + err.message); }
  });

  $('dmFilterBtn').addEventListener('click', () => { state.demandStatus = $('dmStatusSel').value; loadCurrentView(); });
  $('svFilterBtn').addEventListener('click', () => {
    state.surveyStatus = $('svStatusSel').value;
    state.feedbackQuery = $('fbSearchInp').value.trim();
    loadCurrentView();
  });

  renderDataTable($('fbDemandTable'), {
    columns: [
      { key: 'priority_score', label: '透明排序分', num: true, render: (r) => `<span class="tag tag-accent">${r.priority_score}</span>` },
      { key: 'title', label: '需求标题', render: (r) => `<b>${esc(r.title)}</b><div class="muted">${esc(r.demand_type)} · 来源 ${esc(r.source_kind)} ${esc(r.source_ref)}</div>` },
      { key: 'affected_users', label: '影响用户 / 票数', render: (r) => `${r.affected_users} 人 / ${r.votes_count} 票` },
      { key: 'commercial_impact', label: '商业价值 / 成本', render: (r) => `价值 ${r.commercial_impact}/5 · 成本 ${r.effort_score}/5` },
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
            <input class="dm-u" type="number" min="0" value="${r.affected_users}" title="受影响用户" style="width:58px" />
            <input class="dm-v" type="number" min="0" value="${r.votes_count}" title="票数" style="width:54px" />
            <input class="dm-n" value="${esc(r.admin_notes || '')}" placeholder="备注..." style="width:110px" />
            <button type="button" class="btn btn-xs btn-primary dm-save" data-id="${r.id}" data-impact="${r.commercial_impact}" data-effort="${r.effort_score}">存</button>
            <button type="button" class="btn btn-xs btn-danger dm-del" data-id="${r.id}">删</button>
          </div>`,
      },
    ],
    rows: d.demands || [],
    emptyText: '需求池为空，可在上方新增或从下方问卷一键转化',
  });
  $('fbDemandTable').querySelectorAll('.dm-save').forEach((b) => {
    b.addEventListener('click', async () => {
      const wrap = b.closest('.inline-edit');
      await apiPost('demands', {
        action: 'update', id: Number(b.dataset.id),
        status: wrap.querySelector('.dm-st').value,
        affected_users: Number(wrap.querySelector('.dm-u').value || 0),
        votes_count: Number(wrap.querySelector('.dm-v').value || 0),
        commercial_impact: Number(b.dataset.impact),
        effort_score: Number(b.dataset.effort),
        admin_notes: wrap.querySelector('.dm-n').value,
      });
      showToast('需求已更新');
      loadCurrentView();
    });
  });
  $('fbDemandTable').querySelectorAll('.dm-del').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm('确认删除该需求条目？')) return;
      await apiPost('demands', { action: 'delete', id: Number(b.dataset.id) });
      showToast('已删除');
      loadCurrentView();
    });
  });

  renderDataTable($('fbSurveyTable'), {
    columns: [
      { key: 'id', label: 'ID', num: true },
      { key: 'rating', label: '评分', num: true, render: (r) => `<span class="tag ${r.rating >= 4 ? 'tag-green' : 'tag-amber'}">${r.rating} ★</span>` },
      { key: 'device_type', label: '设备 / 系统 / 场景', render: (r) => `${esc(r.device_type)} · ${esc(r.os_family)}<div class="muted">${esc(r.use_case || '未填场景')}</div>` },
      { key: 'want_blocks', label: '定制板 / 积木 / 仿真', render: (r) => `板:${esc(r.want_boards || '—')}${r.board_model ? '(' + esc(r.board_model) + ')' : ''}<br>积木:${esc(r.want_blocks)} · 仿真:${esc(r.want_simulator)}` },
      { key: 'suggestion', label: '用户建议', render: (r) => `<div style="max-width:260px;white-space:pre-wrap">${esc(r.suggestion || '—')}</div>` },
      { key: 'created_at', label: '提交时间' },
      {
        key: 'status', label: '处理与隐私删除', sortable: false, render: (r) => `
          <div class="inline-edit">
            <select class="sv-st">
              <option value="new" ${r.status === 'new' ? 'selected' : ''}>未读</option>
              <option value="reviewed" ${r.status === 'reviewed' ? 'selected' : ''}>已阅</option>
              <option value="planned" ${r.status === 'planned' ? 'selected' : ''}>已排期</option>
              <option value="resolved" ${r.status === 'resolved' ? 'selected' : ''}>已解决</option>
              <option value="archived" ${r.status === 'archived' ? 'selected' : ''}>归档</option>
            </select>
            <input class="sv-note" value="${esc(r.admin_notes || '')}" placeholder="备注..." style="width:95px" />
            <button type="button" class="btn btn-xs btn-primary sv-save" data-id="${r.id}">存</button>
            <button type="button" class="btn btn-xs btn-ghost sv-promote" data-id="${r.id}" data-title="${esc((r.board_model || r.suggestion || '问卷反馈需求').slice(0, 80))}">转需求</button>
            <button type="button" class="btn btn-xs btn-danger sv-del" data-id="${r.id}">删</button>
          </div>`,
      },
    ],
    rows: d.surveys || [],
    searchable: false,
    emptyText: '暂无匹配的问卷反馈',
  });
  $('fbSurveyTable').querySelectorAll('.sv-save').forEach((b) => {
    b.addEventListener('click', async () => {
      const wrap = b.closest('.inline-edit');
      await apiPost('surveys', { action: 'update', id: Number(b.dataset.id), status: wrap.querySelector('.sv-st').value, admin_notes: wrap.querySelector('.sv-note').value });
      showToast('问卷备注已保存');
      loadCurrentView();
    });
  });
  $('fbSurveyTable').querySelectorAll('.sv-promote').forEach((b) => {
    b.addEventListener('click', async () => {
      await apiPost('surveys', { action: 'promote', id: Number(b.dataset.id), title: b.dataset.title, demand_type: 'feature' });
      showToast('已转化为产品需求池条目');
      loadCurrentView();
    });
  });
  $('fbSurveyTable').querySelectorAll('.sv-del').forEach((b) => {
    b.addEventListener('click', async () => {
      if (!confirm('确认永久删除该条用户问卷记录？此操作不可撤销。')) return;
      await apiPost('surveys', { action: 'delete', id: Number(b.dataset.id) });
      showToast('已删除问卷记录');
      loadCurrentView();
    });
  });

  renderDataTable($('fbAuditTable'), {
    columns: [
      { key: 'acted_at', label: '操作时间 (北京)' },
      { key: 'actor', label: '管理员' },
      { key: 'action', label: '动作' },
      { key: 'target_type', label: '对象' },
      { key: 'summary', label: '摘要' },
    ],
    rows: d.recent_audit_logs || [],
    searchable: false,
    pageSize: 8,
    emptyText: '暂无管理操作记录',
  });
}

// ==================== Module 9: Commercial Analytics & Modeling ====================
async function renderCommercial(root) {
  const d = await apiGet('commercial');
  const rd = d.real_data || {};
  const cfg = d.config || {};
  const am = d.assumption_model || {};

  root.innerHTML = `
    <div class="banner banner-real">
      <div>
        <strong>区域 A · 真实运营与算力成本观测数据：</strong>
        当前尚未接入真实支付系统，<b>实际已收款收入 = ¥0.00</b>（绝不伪造收入）。以下高频/重度用户、算力消耗与缓存节省均来自 PostgreSQL 权威统计。
      </div>
      <span class="tag tag-green">真实数据</span>
    </div>

    <div class="kpi-grid">
      <div class="kpi-card"><div class="kpi-label"><span>实际已收款收入</span><span class="tag">未接支付</span></div><div class="kpi-val">¥0.00</div><div class="kpi-sub">待付费体系上线后接入真实订单</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>当前 30 日 MAU</span></div><div class="kpi-val">${fmtNum(rd.current_mau)}</div><div class="kpi-sub">高频用户 ${fmtNum(rd.frequent_users)} · 重度用户 ${fmtNum(rd.heavy_users)}</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>区间计算资源消耗</span></div><div class="kpi-val">${fmtSec(rd.total_compute_sec)}</div><div class="kpi-sub">冷编 ${fmtNum(rd.cold_builds)} 次 · 缓存命中 ${fmtNum(rd.cache_hits)} 次</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>缓存节省算力与成本</span></div><div class="kpi-val">${fmtSec(rd.cache_saved_sec)}</div><div class="kpi-sub">折合节省约 ¥${Number(rd.cache_saved_cost_cny || 0).toFixed(2)}</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>区间分摊服务器成本</span></div><div class="kpi-val">¥${Number(rd.range_server_cost_cny || 0).toFixed(2)}</div><div class="kpi-sub">单次编译估算 ¥${Number(rd.est_cost_per_build_cny || 0).toFixed(3)} · 单活跃用户 ¥${Number(rd.est_cost_per_active_cny || 0).toFixed(2)}</div></div>
    </div>

    <!-- Zone B: Strictly separated Assumption Simulator -->
    <div class="card" style="border-left:4px solid var(--purple)">
      <div class="card-head">
        <div>
          <h2 class="card-title">区域 B · 商业化目标测算模拟器（假设推演模型）</h2>
          <div class="card-sub">${esc(am.label)}</div>
        </div>
        <span class="tag" style="background:rgba(124,58,237,.14);color:var(--purple)">假设测算 · 非实际收入</span>
      </div>

      <form id="commCfgForm">
        <div class="form-grid">
          <label class="field"><span>服务器月成本 (元)</span><input id="cServer" type="number" step="1" min="0" value="${cfg.monthly_server_cost_cny}" /></label>
          <label class="field"><span>域名/对象存储等其他月成本 (元)</span><input id="cExtra" type="number" step="1" min="0" value="${cfg.monthly_extra_cost_cny}" /></label>
          <label class="field"><span>Pro 会员月费定价 (元)</span><input id="cPrice" type="number" step="0.5" min="1" value="${cfg.pro_monthly_price_cny}" /></label>
          <label class="field"><span>预期付费转化率 (%)</span><input id="cConv" type="number" step="0.1" min="0.1" max="100" value="${cfg.expected_conversion_pct}" /></label>
          <label class="field"><span>目标月净收入 (元)</span><input id="cTarget" type="number" step="100" min="100" value="${cfg.target_monthly_revenue_cny}" /></label>
          <label class="field"><span>重度用户门槛 (次编译)</span><input id="cHeavy" type="number" min="3" value="${cfg.heavy_user_min_builds}" /></label>
          <label class="field"><span>高频用户门槛 (活跃天数)</span><input id="cFreq" type="number" min="2" value="${cfg.frequent_user_min_days}" /></label>
        </div>
        <div class="form-actions">
          <button type="submit" class="btn btn-sm btn-primary">保存测算参数</button>
          <span class="muted">上次保存：${esc(cfg.updated_at || '默认配置')}</span>
        </div>
      </form>

      <div class="kpi-grid" style="margin-top:14px;margin-bottom:10px" id="commSimCards"></div>
      <div style="display:flex;justify-content:space-between;font-size:12px;margin-bottom:5px">
        <span>当前 30 日真实 MAU 距离目标所需 MAU 进度</span>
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
      <div class="kpi-card"><div class="kpi-label"><span>达成目标需总月流水</span></div><div class="kpi-val">¥${fmtNum(targetGross.toFixed(0))}</div><div class="kpi-sub">含月成本 ¥${totalCost.toFixed(0)} + 净利 ¥${targetNet.toFixed(0)}</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>目标所需付费会员数</span></div><div class="kpi-val">${fmtNum(reqPay)} 人</div><div class="kpi-sub">盈亏平衡仅需 ${fmtNum(bePay)} 位付费会员</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>目标所需月活 MAU</span></div><div class="kpi-val">${fmtNum(reqMAU)} 人</div><div class="kpi-sub">距当前真实 MAU 缺口 ${fmtNum(gap)} 人 · 盈亏平衡 MAU ${fmtNum(beMAU)}</div></div>
      <div class="kpi-card"><div class="kpi-label"><span>按当前 MAU 假设模拟流水</span></div><div class="kpi-val">¥${simRev.toFixed(1)}</div><div class="kpi-sub">仅为假设公式推演，非真实收入</div></div>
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
      { name: '实际消耗算力(秒)', data: dc.map((x) => x.compute_sec), color: PALETTE[2] },
      { name: '缓存节省算力(秒)', data: dc.map((x) => x.saved_sec), color: PALETTE[6] },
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

// ==================== Module 10: Durable System Operations Center ====================
async function renderSysOps(root) {
  const payload = await apiGet('sysops');
  const h = payload.history || {};
  const live = payload.live || {};
  const lat = h.latency || {};
  const cap = live.capacity || {};
  const latestSample = (h.worker_history && h.worker_history.length) ? h.worker_history[h.worker_history.length - 1] : null;

  root.innerHTML = `
    <div class="banner banner-info">
      <div>
        <strong>持久化运维历史已启用：</strong>
        编译性能 P50/P95/P99、主机资源采样、GC 回收与异常事件均已持久化至 PostgreSQL，<b>Worker/API 重启与 7 天任务 GC 后历史数据均完整保留</b>。
      </div>
      <div class="inline-edit">
        <button type="button" class="btn btn-xs btn-ghost" id="runBackfillBtn">手动同步/回填历史</button>
      </div>
    </div>

    <div class="kpi-grid">
      <div class="kpi-card">
        <div class="kpi-label"><span>实时队列 / 运行中</span><span class="tag tag-green">${live.ready_pools || 0} 架构池就绪</span></div>
        <div class="kpi-val">${fmtNum(live.queue)} / ${fmtNum(live.running)}</div>
        <div class="kpi-sub">编译槽位 ${cap.Limit || latestSample?.slot_limit || '—'} / ${cap.Max || latestSample?.slot_max || '—'} · ${esc(cap.Reason || '正常')}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>主机实时资源</span></div>
        <div class="kpi-val">${latestSample ? `${latestSample.cpu_pct}% CPU` : '采样中'}</div>
        <div class="kpi-sub">内存 ${latestSample ? `${latestSample.mem_pct}% (余 ${latestSample.free_mib} MiB)` : '—'} · 磁盘 ${latestSample ? `${latestSample.disk_used_pct}%` : '—'} · shm ${latestSample ? `${latestSample.shm_used_mb} MB` : '—'}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>PostgreSQL / NATS</span></div>
        <div class="kpi-val">${latestSample ? (latestSample.pg_ok && latestSample.nats_ok ? '全部健康' : '存在异常') : '在线'}</div>
        <div class="kpi-sub">统计库占用 ${fmtBytes(h.total_analytics_bytes)} · 丢弃事件 ${fmtNum(h.dropped_events)}</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>编译耗时 P50 / P95 / P99</span></div>
        <div class="kpi-val">${fmtMS(lat.compile_p50_ms)} / ${fmtMS(lat.compile_p95_ms)}</div>
        <div class="kpi-sub">P99 ${fmtMS(lat.compile_p99_ms)} · 缓存命中率 ${Number(lat.cache_hit_rate || 0).toFixed(1)}% · Split-Link ${Number(lat.split_link_rate || 0).toFixed(1)}%</div>
      </div>
      <div class="kpi-card">
        <div class="kpi-label"><span>排队 / 端到端 P95</span></div>
        <div class="kpi-val">${fmtMS(lat.queue_p95_ms)} / ${fmtMS(lat.e2e_p95_ms)}</div>
        <div class="kpi-sub">排队 P50 ${fmtMS(lat.queue_p50_ms)} · 端到端 P99 ${fmtMS(lat.e2e_p99_ms)}</div>
      </div>
    </div>

    <div class="card">
      <div class="card-head">
        <h2 class="card-title">Worker 宿主机 CPU / 内存 / 磁盘历史趋势（跨重启持久化）</h2>
        <span class="card-sub">每 60 秒持久化采样</span>
      </div>
      <div id="soHostChart"></div>
    </div>

    <div class="grid-2">
      <div class="card"><div class="card-head"><h2 class="card-title">链接方式性能（持久化统计）</h2></div><div id="soLinkTable"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">PCH 预编译头命中性能</h2></div><div id="soPchTable"></div></div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">最近编译失败诊断（含持久化历史）</h2></div>
      <div id="soFailTable"></div>
    </div>

    <div class="grid-2">
      <div class="card"><div class="card-head"><h2 class="card-title">GC 与可重建缓存自动回收记录</h2></div><div id="soGcTable"></div></div>
      <div class="card"><div class="card-head"><h2 class="card-title">系统异常事件记录</h2></div><div id="soEvtTable"></div></div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">统计数据量与 PostgreSQL 磁盘增长监控</h2><span class="card-sub">保留策略一目了然</span></div>
      <div id="soStorageTable"></div>
    </div>

    <div class="card">
      <div class="card-head"><h2 class="card-title">当前 Worker 进程实时最近 32 次任务阶段耗时 (ms)</h2></div>
      <div id="soLiveTraces"></div>
    </div>
  `;

  $('runBackfillBtn')?.addEventListener('click', async () => {
    try {
      const res = await apiPost('backfill', {});
      showToast(`同步完成：扫描 ${res.scanned_jobs} · 新增 ${res.inserted_facts} · 跳过已存在 ${res.skipped_existing}`);
      loadCurrentView();
    } catch (err) { showToast('回填失败：' + err.message); }
  });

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
    { key: 'p50_ms', label: 'P50', num: true, render: (r) => fmtMS(r.p50_ms) },
    { key: 'p95_ms', label: 'P95', num: true, render: (r) => fmtMS(r.p95_ms) },
  ];
  renderDataTable($('soLinkTable'), { columns: perfCols, rows: h.link_mode_stats || [], searchable: false });
  renderDataTable($('soPchTable'), { columns: perfCols, rows: h.pch_stats || [], searchable: false });

  renderDataTable($('soFailTable'), {
    columns: [
      { key: 'created_at', label: '时间 (北京)' },
      { key: 'board_name', label: '开发板 / 内核', render: (r) => `${esc(r.board_name)} ${esc(r.core_version)}` },
      { key: 'category_label', label: '归类', render: (r) => `<span class="tag tag-red">${esc(r.category_label)}</span>` },
      { key: 'missing_header', label: '缺失头文件', render: (r) => r.missing_header ? `<span class="mono">${esc(r.missing_header)}</span>` : '—' },
      { key: 'compile_ms', label: '耗时', num: true, render: (r) => fmtMS(r.compile_ms) },
      { key: 'log_excerpt', label: '诊断摘要', render: (r) => `<span class="mono" style="white-space:pre-wrap;font-size:11.5px">${esc(r.log_excerpt || '（原始日志已过7天保留期，保留归类统计）')}</span>` },
    ],
    rows: h.recent_failures || [],
    pageSize: 10,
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
    pageSize: 10,
    emptyText: '当前 Worker 进程重启后尚未处理新任务（历史数据见上方持久化统计）',
  });
}

// ==================== Router & Shell Wiring ====================
async function loadCurrentView(forceRefresh = false) {
  const root = $('mainContent');
  $('pageTitle').textContent = VIEW_TITLES[state.view] || '产品运营中心';
  document.querySelectorAll('.nav-item').forEach((btn) => {
    btn.classList.toggle('active', btn.dataset.view === state.view);
  });
  root.innerHTML = '<div class="loading-box">正在加载数据...</div>';
  try {
    switch (state.view) {
      case 'overview': await renderOverview(root, forceRefresh); break;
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
  } catch (err) {
    root.innerHTML = `<div class="error-box">数据加载失败：${esc(err.message)}<div style="margin-top:10px"><button type="button" class="btn btn-sm btn-primary" id="retryBtn">重试</button></div></div>`;
    $('retryBtn')?.addEventListener('click', () => loadCurrentView(true));
  }
}

function initTheme() {
  try {
    const saved = localStorage.getItem('ck_ops_theme');
    if (saved === 'dark' || saved === 'light') {
      document.documentElement.setAttribute('data-theme', saved);
    }
  } catch {}
  $('themeBtn').addEventListener('click', () => {
    const cur = document.documentElement.getAttribute('data-theme') === 'dark' ? 'light' : 'dark';
    document.documentElement.setAttribute('data-theme', cur);
    try { localStorage.setItem('ck_ops_theme', cur); } catch {}
  });
}

function closeMobileNav() {
  $('sidebar').classList.remove('open');
  $('sidebarBackdrop').hidden = true;
}

async function init() {
  initTheme();

  // Hash view restore (e.g. /ops/#boards)
  const hashView = window.location.hash.replace(/^#/, '');
  if (VIEW_TITLES[hashView]) state.view = hashView;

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
    $('sidebarBackdrop').hidden = false;
  });
  $('closeSidebarBtn').addEventListener('click', closeMobileNav);
  $('sidebarBackdrop').addEventListener('click', closeMobileNav);
  $('drawerCloseBtn').addEventListener('click', closeDrawer);
  $('drawerBackdrop').addEventListener('click', closeDrawer);
  $('glossaryBtn').addEventListener('click', openGlossary);
  $('refreshBtn').addEventListener('click', () => loadCurrentView(true));

  $('presetSelect').addEventListener('change', () => {
    state.preset = $('presetSelect').value;
    $('customDates').hidden = state.preset !== 'custom';
    if (state.preset !== 'custom') loadCurrentView();
  });
  $('applyCustomDateBtn').addEventListener('click', () => {
    state.start = $('startDateInput').value;
    state.end = $('endDateInput').value;
    if (!state.start || !state.end) { showToast('请选择完整起止日期'); return; }
    state.preset = 'custom';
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
      showToast(state.internalMarker ? '已开启：本浏览器访问 IDE 自动标记为内部测试' : '已关闭内部测试标记（当前浏览器将按外部访问统计）');
    } catch (err) { showToast(err.message); }
  });

  // Export dropdown
  $('exportToggleBtn').addEventListener('click', (e) => {
    e.stopPropagation();
    $('exportMenu').hidden = !$('exportMenu').hidden;
  });
  document.addEventListener('click', () => { $('exportMenu').hidden = true; });
  $('exportMenu').querySelectorAll('button').forEach((b) => {
    b.addEventListener('click', () => {
      $('exportMenu').hidden = true;
      const mode = b.dataset.export;
      const mod = mode === 'xlsx-all' ? 'all' : (state.view === 'feedback' ? 'surveys' : state.view);
      const fmt = mode === 'csv' ? 'csv' : 'xlsx';
      window.location.href = `/ops/export/${fmt}?${buildQuery({ module: mod })}`;
    });
  });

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
