// Zero-CDN Local SVG Visualization, Smooth Monotone Spline, Sparkline & DataTable Engine.

export const PALETTE = ['#0d9488', '#2563eb', '#7c3aed', '#d97706', '#dc2626', '#0891b2', '#16a34a', '#db2777'];

export const TRAFFIC_COLORS = {
  external: '#0d9488',
  ai_test: '#7c3aed',
  automated_test: '#2563eb',
  admin_internal: '#d97706',
  warmup: '#0891b2',
  bot: '#dc2626',
  health_check: '#64748b',
  historical_uncertain: '#94a3b8',
};

let gradSeq = 0;

export function esc(v) {
  return String(v ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

export function fmtNum(n) {
  const num = Number(n || 0);
  return Number.isFinite(num) ? num.toLocaleString('zh-CN') : '0';
}

export function fmtBytes(b) {
  const n = Number(b || 0);
  if (n >= 1024 ** 3) return (n / 1024 ** 3).toFixed(2) + ' GB';
  if (n >= 1024 ** 2) return (n / 1024 ** 2).toFixed(1) + ' MB';
  if (n >= 1024) return (n / 1024).toFixed(1) + ' KB';
  return n + ' B';
}

export function fmtSec(sec) {
  const s = Number(sec || 0);
  if (s >= 3600) return (s / 3600).toFixed(1) + ' 小时';
  if (s >= 60) return (s / 60).toFixed(1) + ' 分钟';
  return s.toFixed(0) + ' 秒';
}

export function fmtMS(ms) {
  const n = Number(ms || 0);
  if (n <= 0) return '—';
  if (n >= 1000) return (n / 1000).toFixed(2) + 's';
  return n + 'ms';
}

// Fritsch-Carlson monotone cubic interpolation: smooth curves that NEVER dip below 0 or overshoot peaks
function monotonePath(pts) {
  const n = pts.length;
  if (n === 0) return '';
  if (n === 1) return `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)}`;
  if (n === 2) return `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)} L${pts[1][0].toFixed(1)},${pts[1][1].toFixed(1)}`;

  const dx = new Array(n - 1);
  const dy = new Array(n - 1);
  const m = new Array(n - 1);
  for (let i = 0; i < n - 1; i++) {
    dx[i] = pts[i + 1][0] - pts[i][0] || 1;
    dy[i] = pts[i + 1][1] - pts[i][1];
    m[i] = dy[i] / dx[i];
  }
  const t = new Array(n);
  t[0] = m[0];
  t[n - 1] = m[n - 2];
  for (let i = 1; i < n - 1; i++) {
    if (m[i - 1] * m[i] <= 0) {
      t[i] = 0;
    } else {
      t[i] = (m[i - 1] + m[i]) * 0.5;
    }
  }
  for (let i = 0; i < n - 1; i++) {
    if (Math.abs(m[i]) < 1e-6) {
      t[i] = 0;
      t[i + 1] = 0;
    } else {
      const a = t[i] / m[i];
      const b = t[i + 1] / m[i];
      const h = Math.hypot(a, b);
      if (h > 3) {
        const s = 3 / h;
        t[i] = s * a * m[i];
        t[i + 1] = s * b * m[i];
      }
    }
  }

  let d = `M${pts[0][0].toFixed(1)},${pts[0][1].toFixed(1)}`;
  for (let i = 0; i < n - 1; i++) {
    const h = dx[i] / 3;
    const c1x = pts[i][0] + h;
    const c1y = pts[i][1] + t[i] * h;
    const c2x = pts[i + 1][0] - h;
    const c2y = pts[i + 1][1] - t[i + 1] * h;
    d += ` C${c1x.toFixed(1)},${c1y.toFixed(1)} ${c2x.toFixed(1)},${c2y.toFixed(1)} ${pts[i + 1][0].toFixed(1)},${pts[i + 1][1].toFixed(1)}`;
  }
  return d;
}

// Crisp inline SVG sparkline for Hero KPI Bento cards (strictly from real series data)
export function sparklineHTML(values = [], color = '#0d9488') {
  const nums = (values || []).map((v) => Number(v || 0));
  if (nums.length < 2) return '';
  const maxV = Math.max(...nums);
  if (maxV <= 0) return '';
  const W = 66, H = 24, pad = 2.5;
  const pts = nums.map((v, i) => [
    pad + (i / (nums.length - 1)) * (W - pad * 2),
    H - pad - (v / maxV) * (H - pad * 2),
  ]);
  const lineD = monotonePath(pts);
  const areaD = `${lineD} L${pts[pts.length - 1][0].toFixed(1)},${H} L${pts[0][0].toFixed(1)},${H} Z`;
  const gid = `sp_${++gradSeq}`;
  const last = pts[pts.length - 1];
  return `<svg class="kpi-spark" viewBox="0 0 ${W} ${H}" aria-hidden="true">
    <defs><linearGradient id="${gid}" x1="0" y1="0" x2="0" y2="1">
      <stop offset="0%" stop-color="${color}" stop-opacity="0.26"/>
      <stop offset="100%" stop-color="${color}" stop-opacity="0.01"/>
    </linearGradient></defs>
    <path class="spark-area" d="${areaD}" fill="url(#${gid})"/>
    <path class="spark-line" pathLength="1" d="${lineD}" fill="none" stroke="${color}" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"/>
    <circle class="spark-dot" cx="${last[0].toFixed(1)}" cy="${last[1].toFixed(1)}" r="2.2" fill="${color}"/>
  </svg>`;
}

// Smooth Multi-Series Line Chart (1:1 aspect ratio, zero distortion, interactive legend toggle)
export function renderLineChart(container, { labels = [], series = [], height = 215, unit = '', onClickIndex = null }) {
  if (!container) return;
  if (!labels.length || !series.length) {
    container.innerHTML = '<div class="empty-box">所选时间段暂无趋势数据</div>';
    return;
  }

  const hidden = new Set();

  const draw = () => {
    const activeSeries = series.map((s, idx) => ({ ...s, _idx: idx, _hidden: hidden.has(idx) }));
    const visible = activeSeries.filter((s) => !s._hidden);
    const measuredW = Math.round(container.clientWidth || 620);
    const W = Math.max(300, Math.min(920, measuredW));
    const isNarrow = W < 440;
    const H = isNarrow ? Math.min(185, height) : height;
    const padL = isNarrow ? 34 : 42;
    const padR = 12, padT = 12, padB = 26;
    const plotW = W - padL - padR;
    const plotH = H - padT - padB;

    let maxVal = 0;
    for (const s of (visible.length ? visible : activeSeries)) {
      for (const v of s.data) {
        if (Number(v) > maxVal) maxVal = Number(v);
      }
    }
    maxVal = maxVal <= 0 ? 4 : Math.ceil(maxVal * 1.15);

    const xAt = (i) => labels.length === 1 ? padL + plotW / 2 : padL + (i / (labels.length - 1)) * plotW;
    const yAt = (v) => padT + plotH - (Number(v || 0) / maxVal) * plotH;

    let gridSVG = '';
    for (let i = 0; i <= 4; i++) {
      const val = Math.round((maxVal / 4) * i);
      const y = yAt(val);
      gridSVG += `<line x1="${padL}" y1="${y.toFixed(1)}" x2="${W - padR}" y2="${y.toFixed(1)}" stroke="var(--border)" stroke-dasharray="${i === 0 ? '0' : '3 4'}"/>`;
      gridSVG += `<text x="${padL - 7}" y="${(y + 3.5).toFixed(1)}" text-anchor="end" font-size="10.5" fill="var(--text-soft)">${val}${esc(unit)}</text>`;
    }

    const maxTicks = isNarrow ? 5 : 8;
    const labelStep = Math.max(1, Math.ceil(labels.length / maxTicks));
    let xLabelsSVG = '';
    let lastTickIdx = -999;
    for (let i = 0; i < labels.length; i += labelStep) {
      xLabelsSVG += `<text x="${xAt(i).toFixed(1)}" y="${H - 6}" text-anchor="middle" font-size="10.5" fill="var(--text-soft)">${esc(labels[i])}</text>`;
      lastTickIdx = i;
    }
    if (labels.length > 1 && (labels.length - 1 - lastTickIdx) >= Math.max(2, Math.ceil(labelStep * 0.6))) {
      xLabelsSVG += `<text x="${xAt(labels.length - 1).toFixed(1)}" y="${H - 6}" text-anchor="end" font-size="10.5" fill="var(--text-soft)">${esc(labels[labels.length - 1])}</text>`;
    }

    let defsSVG = '';
    let linesSVG = '';
    const firstVisIdx = visible.length ? visible[0]._idx : -1;

    let visOrder = 0;
    activeSeries.forEach((s) => {
      if (s._hidden) return;
      const color = s.color || PALETTE[s._idx % PALETTE.length];
      const pts = s.data.map((v, i) => [xAt(i), yAt(v)]);
      const delay = Math.min(visOrder * 75, 225);
      visOrder++;
      if (labels.length > 1) {
        const lineD = monotonePath(pts);
        if (s._idx === firstVisIdx) {
          const gid = `lg_${++gradSeq}`;
          defsSVG += `<linearGradient id="${gid}" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stop-color="${color}" stop-opacity="0.22"/>
            <stop offset="85%" stop-color="${color}" stop-opacity="0.02"/>
            <stop offset="100%" stop-color="${color}" stop-opacity="0"/>
          </linearGradient>`;
          const areaD = `${lineD} L${pts[pts.length - 1][0].toFixed(1)},${(padT + plotH).toFixed(1)} L${pts[0][0].toFixed(1)},${(padT + plotH).toFixed(1)} Z`;
          linesSVG += `<path class="lc-area" d="${areaD}" fill="url(#${gid})"/>`;
        }
        linesSVG += `<path class="lc-line" pathLength="1" style="--lc-delay:${delay}ms" d="${lineD}" fill="none" stroke="${color}" stroke-width="2" stroke-linejoin="round" stroke-linecap="round"/>`;
      } else {
        linesSVG += `<circle class="lc-single-dot" cx="${pts[0][0].toFixed(1)}" cy="${pts[0][1].toFixed(1)}" r="4" fill="${color}"/>`;
      }
    });

    const hoverDotsSVG = activeSeries.map((s) => {
      if (s._hidden) return '';
      const color = s.color || PALETTE[s._idx % PALETTE.length];
      return `<circle class="lc-dot" data-si="${s._idx}" cx="0" cy="0" r="4.2" fill="${color}" stroke="var(--surface)" stroke-width="2"/>`;
    }).join('');

    const bandW = labels.length > 1 ? plotW / (labels.length - 1) : plotW;
    let hitsSVG = '';
    for (let i = 0; i < labels.length; i++) {
      const hx = Math.max(padL, xAt(i) - bandW / 2);
      const hw = Math.min(W - padR - hx, bandW);
      hitsSVG += `<rect class="lc-hit" data-idx="${i}" x="${hx.toFixed(1)}" y="${padT}" width="${Math.max(4, hw).toFixed(1)}" height="${plotH}" fill="transparent" style="cursor:${onClickIndex ? 'pointer' : 'crosshair'}"/>`;
    }

    const legendHTML = `<div class="chart-legend">${activeSeries.map((s) => {
      const c = s.color || PALETTE[s._idx % PALETTE.length];
      return `<button type="button" class="legend-btn ${s._hidden ? 'is-off' : ''}" data-si="${s._idx}"><span class="legend-swatch" style="background:${c}"></span>${esc(s.name)}</button>`;
    }).join('')}</div>`;

    container.innerHTML = `${legendHTML}<div class="chart-box">
      <svg class="chart-svg" viewBox="0 0 ${W} ${H}" style="height:${H}px">
        <defs>${defsSVG}</defs>
        ${gridSVG}${xLabelsSVG}${linesSVG}
        <line class="lc-guide" x1="0" y1="${padT}" x2="0" y2="${padT + plotH}" stroke="var(--text-soft)" stroke-width="1" stroke-dasharray="3 3"/>
        ${hoverDotsSVG}
        ${hitsSVG}
      </svg>
      <div class="chart-tooltip"></div>
    </div>`;

    container.querySelectorAll('.legend-btn').forEach((btn) => {
      btn.addEventListener('click', () => {
        const si = Number(btn.dataset.si);
        if (hidden.has(si)) hidden.delete(si);
        else if (hidden.size < series.length - 1) hidden.add(si);
        draw();
      });
    });

    const box = container.querySelector('.chart-box');
    const tip = container.querySelector('.chart-tooltip');
    const guide = container.querySelector('.lc-guide');
    const dots = Array.from(box.querySelectorAll('.lc-dot'));

    box.querySelectorAll('.lc-hit').forEach((el) => {
      const idx = Number(el.dataset.idx);
      el.addEventListener('mouseenter', (ev) => {
        const gx = xAt(idx);
        guide.setAttribute('x1', gx.toFixed(1));
        guide.setAttribute('x2', gx.toFixed(1));
        guide.classList.add('is-on');
        dots.forEach((d) => {
          const si = Number(d.dataset.si);
          d.setAttribute('cx', gx.toFixed(1));
          d.setAttribute('cy', yAt(series[si].data[idx]).toFixed(1));
          d.classList.add('is-on');
        });
        tip.innerHTML = `<div style="font-weight:700;margin-bottom:5px;font-size:12px">${esc(labels[idx])}</div>` +
          activeSeries.filter((s) => !s._hidden).map((s) => {
            const c = s.color || PALETTE[s._idx % PALETTE.length];
            return `<div style="display:flex;justify-content:space-between;gap:14px;margin-bottom:2px"><span><span class="legend-swatch" style="background:${c};margin-right:6px"></span>${esc(s.name)}</span><b>${fmtNum(s.data[idx])}${esc(unit)}</b></div>`;
          }).join('') + (onClickIndex ? `<div style="font-size:11px;color:var(--accent);margin-top:5px;padding-top:4px;border-top:1px solid var(--border)">点击下钻当日编译明细 →</div>` : '');
        const rect = box.getBoundingClientRect();
        const left = Math.min(rect.width - 180, Math.max(8, ev.clientX - rect.left + 12));
        tip.style.left = left + 'px';
        tip.style.top = '8px';
        tip.classList.add('is-visible');
      });
      if (onClickIndex) {
        el.addEventListener('click', () => onClickIndex(idx));
      }
    });
    box.addEventListener('mouseleave', () => {
      guide.classList.remove('is-on');
      dots.forEach((d) => { d.classList.remove('is-on'); });
      tip.classList.remove('is-visible');
    });
  };

  draw();
}

// Multi-series / Stacked Bar Chart (1:1 crisp SVG coordinates)
export function renderBarChart(container, { labels = [], series = [], stacked = false, height = 205, unit = '', onClickIndex = null }) {
  if (!container) return;
  if (!labels.length || !series.length) {
    container.innerHTML = '<div class="empty-box">暂无柱状图数据</div>';
    return;
  }
  const measuredW = Math.round(container.clientWidth || 620);
  const W = Math.max(300, Math.min(920, measuredW));
  const isNarrow = W < 440;
  const H = isNarrow ? Math.min(180, height) : height;
  const padL = isNarrow ? 34 : 42;
  const padR = 12, padT = 12, padB = 26;
  const plotW = W - padL - padR;
  const plotH = H - padT - padB;

  let maxVal = 0;
  for (let i = 0; i < labels.length; i++) {
    if (stacked) {
      const sum = series.reduce((a, s) => a + Number(s.data[i] || 0), 0);
      if (sum > maxVal) maxVal = sum;
    } else {
      for (const s of series) {
        if (Number(s.data[i] || 0) > maxVal) maxVal = Number(s.data[i] || 0);
      }
    }
  }
  maxVal = maxVal <= 0 ? 4 : Math.ceil(maxVal * 1.15);

  const yAt = (v) => padT + plotH - (Number(v || 0) / maxVal) * plotH;
  const slotW = plotW / labels.length;
  const barGroupW = Math.min(32, slotW * 0.68);

  let gridSVG = '';
  for (let i = 0; i <= 4; i++) {
    const val = Math.round((maxVal / 4) * i);
    const y = yAt(val);
    gridSVG += `<line x1="${padL}" y1="${y.toFixed(1)}" x2="${W - padR}" y2="${y.toFixed(1)}" stroke="var(--border)" stroke-dasharray="${i === 0 ? '0' : '3 4'}"/>`;
    gridSVG += `<text x="${padL - 7}" y="${(y + 3.5).toFixed(1)}" text-anchor="end" font-size="10.5" fill="var(--text-soft)">${val}${esc(unit)}</text>`;
  }

  const labelStep = Math.max(1, Math.ceil(labels.length / (isNarrow ? 5 : 8)));
  let barsSVG = '';
  let xLabelsSVG = '';
  for (let i = 0; i < labels.length; i++) {
    const cx = padL + i * slotW + slotW / 2;
    if (i % labelStep === 0) {
      xLabelsSVG += `<text x="${cx.toFixed(1)}" y="${H - 6}" text-anchor="middle" font-size="10.5" fill="var(--text-soft)">${esc(labels[i])}</text>`;
    }
    const barDelay = Math.min(i * 18, 220);
    if (stacked) {
      let acc = 0;
      series.forEach((s, si) => {
        const v = Number(s.data[i] || 0);
        if (v <= 0) return;
        const yTop = yAt(acc + v);
        const yBot = yAt(acc);
        acc += v;
        barsSVG += `<rect class="bc-bar" data-col="${i}" style="--bar-delay:${barDelay}ms" x="${(cx - barGroupW / 2).toFixed(1)}" y="${yTop.toFixed(1)}" width="${barGroupW.toFixed(1)}" height="${Math.max(1, yBot - yTop).toFixed(1)}" rx="3" fill="${s.color || PALETTE[si % PALETTE.length]}"/>`;
      });
    } else {
      const bw = Math.max(3, barGroupW / series.length - 1.5);
      series.forEach((s, si) => {
        const v = Number(s.data[i] || 0);
        const yTop = yAt(v);
        const bh = Math.max(0, padT + plotH - yTop);
        const bx = cx - barGroupW / 2 + si * (bw + 1.5);
        barsSVG += `<rect class="bc-bar" data-col="${i}" style="--bar-delay:${barDelay}ms" x="${bx.toFixed(1)}" y="${yTop.toFixed(1)}" width="${bw.toFixed(1)}" height="${bh.toFixed(1)}" rx="3" fill="${s.color || PALETTE[si % PALETTE.length]}"/>`;
      });
    }
    barsSVG += `<rect class="bc-hit" data-idx="${i}" x="${(padL + i * slotW).toFixed(1)}" y="${padT}" width="${slotW.toFixed(1)}" height="${plotH}" fill="transparent" style="cursor:${onClickIndex ? 'pointer' : 'crosshair'}"/>`;
  }

  const legendHTML = `<div class="chart-legend">${series.map((s, si) =>
    `<span class="legend-item"><span class="legend-swatch" style="background:${s.color || PALETTE[si % PALETTE.length]}"></span>${esc(s.name)}</span>`
  ).join('')}</div>`;

  container.innerHTML = `${legendHTML}<div class="chart-box">
    <svg class="chart-svg" viewBox="0 0 ${W} ${H}" style="height:${H}px">${gridSVG}${xLabelsSVG}${barsSVG}</svg>
    <div class="chart-tooltip"></div>
  </div>`;

  const box = container.querySelector('.chart-box');
  const tip = container.querySelector('.chart-tooltip');
  const allBars = Array.from(box.querySelectorAll('.bc-bar'));
  box.querySelectorAll('.bc-hit').forEach((el) => {
    const idx = Number(el.dataset.idx);
    el.addEventListener('mouseenter', (ev) => {
      allBars.forEach((b) => {
        const hit = Number(b.dataset.col) === idx;
        b.classList.toggle('is-hl', hit);
        b.classList.toggle('is-dim', !hit);
      });
      tip.innerHTML = `<div style="font-weight:700;margin-bottom:4px">${esc(labels[idx])}</div>` +
        series.map((s, si) => `<div style="display:flex;justify-content:space-between;gap:14px"><span><span class="legend-swatch" style="background:${s.color || PALETTE[si % PALETTE.length]};margin-right:5px"></span>${esc(s.name)}</span><b>${fmtNum(s.data[idx])}${esc(unit)}</b></div>`).join('');
      const rect = box.getBoundingClientRect();
      tip.style.left = Math.min(rect.width - 175, Math.max(8, ev.clientX - rect.left + 12)) + 'px';
      tip.style.top = '8px';
      tip.classList.add('is-visible');
    });
    if (onClickIndex) el.addEventListener('click', () => onClickIndex(idx));
  });
  box.addEventListener('mouseleave', () => {
    allBars.forEach((b) => b.classList.remove('is-hl', 'is-dim'));
    tip.classList.remove('is-visible');
  });
}

// Horizontal Stacked Proportion Bar (for Traffic Split: Real vs AI vs Automated vs Internal)
export function renderProportionBar(container, items = [], { onClick = null, emptyText = '暂无分布数据' } = {}) {
  if (!container) return;
  const valid = items.filter((x) => Number(x.value || 0) > 0);
  const total = valid.reduce((a, b) => a + Number(b.value || 0), 0);
  if (!valid.length || total <= 0) {
    container.innerHTML = `<div class="empty-box">${esc(emptyText)}</div>`;
    return;
  }
  const segs = valid.map((it, idx) => {
    const pct = (Number(it.value) / total) * 100;
    const col = it.color || PALETTE[idx % PALETTE.length];
    return `<div class="prop-seg" data-idx="${idx}" style="width:${pct.toFixed(2)}%;background:${col}" title="${esc(it.label)}：${fmtNum(it.value)} (${pct.toFixed(1)}%)"></div>`;
  }).join('');

  const legend = valid.map((it, idx) => {
    const pct = ((Number(it.value) / total) * 100).toFixed(1);
    const col = it.color || PALETTE[idx % PALETTE.length];
    return `<div class="prop-item" data-idx="${idx}" title="${esc(it.title || it.label)}">
      <div class="prop-item-l">
        <span class="prop-swatch" style="background:${col}"></span>
        <span class="prop-name">${esc(it.label)}</span>
      </div>
      <span class="prop-num"><b>${esc(it.valueText ?? fmtNum(it.value))}</b> <span class="soft">${pct}%</span></span>
    </div>`;
  }).join('');

  container.innerHTML = `<div class="prop-bar">${segs}</div><div class="prop-legend">${legend}</div>`;
  const segEls = Array.from(container.querySelectorAll('.prop-seg'));
  const itemEls = Array.from(container.querySelectorAll('.prop-item'));
  const setHover = (activeIdx) => {
    segEls.forEach((el) => {
      const i = Number(el.dataset.idx);
      el.classList.toggle('is-hl', activeIdx !== null && i === activeIdx);
      el.classList.toggle('is-dim', activeIdx !== null && i !== activeIdx);
    });
    itemEls.forEach((el) => {
      el.classList.toggle('is-hl', activeIdx !== null && Number(el.dataset.idx) === activeIdx);
    });
  };
  container.querySelectorAll('[data-idx]').forEach((el) => {
    const idx = Number(el.dataset.idx);
    el.addEventListener('mouseenter', () => setHover(idx));
    el.addEventListener('mouseleave', () => setHover(null));
    if (onClick) {
      el.addEventListener('click', () => onClick(valid[idx]));
    }
  });
}

// Plausible-style horizontal ranked bar list
export function renderHBarList(container, items = [], { onClick = null, emptyText = '暂无数据' } = {}) {
  if (!container) return;
  if (!items.length) {
    container.innerHTML = `<div class="empty-box">${esc(emptyText)}</div>`;
    return;
  }
  const maxV = Math.max(1, ...items.map((x) => Number(x.value || 0)));
  container.innerHTML = `<div class="hbar-list">${items.map((x, idx) => {
    const pct = Math.min(100, (Number(x.value || 0) / maxV) * 100);
    const delay = Math.min(idx * 32, 220);
    return `<div class="hbar-item" data-idx="${idx}" style="${onClick ? '' : 'cursor:default'}">
      <div class="hbar-fill" style="width:${pct.toFixed(1)}%;--hbar-delay:${delay}ms"></div>
      <span class="hbar-label" title="${esc(x.label)}">${esc(x.label)}</span>
      <span class="hbar-meta">
        ${x.sub ? `<span class="muted">${esc(x.sub)}</span>` : ''}
        <b>${esc(x.valueText ?? fmtNum(x.value))}</b>
      </span>
    </div>`;
  }).join('')}</div>`;
  if (onClick) {
    container.querySelectorAll('.hbar-item').forEach((el) => {
      el.addEventListener('click', () => onClick(items[Number(el.dataset.idx)]));
    });
  }
}

// Crisp SVG Donut chart with smooth ring sweep & interactive hover highlight
export function renderDonutChart(container, items = [], { centerLabel = '总计', emptyText = '暂无分布数据' } = {}) {
  if (!container) return;
  const valid = items.filter((x) => Number(x.value || 0) > 0);
  const total = valid.reduce((a, b) => a + Number(b.value || 0), 0);
  if (!valid.length || total <= 0) {
    container.innerHTML = `<div class="empty-box">${esc(emptyText)}</div>`;
    return;
  }
  const R = 50, C = 2 * Math.PI * R;
  let offset = 0;
  const segMeta = valid.map((it, idx) => {
    const frac = Number(it.value) / total;
    const len = frac * C;
    const col = it.color || PALETTE[idx % PALETTE.length];
    const m = { idx, len, gap: C - len, offset, col, it };
    offset += len;
    return m;
  });

  const circles = segMeta.map((m) =>
    `<circle class="donut-seg" data-idx="${m.idx}" data-target="${m.len.toFixed(2)} ${m.gap.toFixed(2)}" cx="68" cy="68" r="${R}" fill="none" stroke="${m.col}" stroke-width="16" stroke-dasharray="0 ${C.toFixed(2)}" stroke-dashoffset="${(-m.offset).toFixed(2)}" style="--d-delay:${Math.min(m.idx * 55, 220)}ms" transform="rotate(-90 68 68)"/>`
  ).join('');

  const legend = valid.map((it, idx) => {
    const col = it.color || PALETTE[idx % PALETTE.length];
    const pct = ((Number(it.value) / total) * 100).toFixed(1);
    return `<div class="donut-row" data-idx="${idx}">
      <span class="donut-row-l"><span class="legend-swatch" style="background:${col}"></span><span>${esc(it.label)}</span></span>
      <span><b>${fmtNum(it.value)}</b> <span class="soft">(${pct}%)</span></span>
    </div>`;
  }).join('');

  container.innerHTML = `<div class="donut-wrap">
    <svg width="136" height="136" viewBox="0 0 136 136" style="flex-shrink:0;overflow:visible">
      <circle cx="68" cy="68" r="${R}" fill="none" stroke="var(--surface-alt)" stroke-width="16"/>
      ${circles}
      <text class="donut-center-val" x="68" y="65" text-anchor="middle" font-size="18" font-weight="750" fill="var(--text)">${fmtNum(total)}</text>
      <text class="donut-center-lbl" x="68" y="81" text-anchor="middle" font-size="10.5" fill="var(--text-soft)">${esc(centerLabel)}</text>
    </svg>
    <div class="donut-legend">${legend}</div>
  </div>`;

  const segEls = Array.from(container.querySelectorAll('.donut-seg'));
  const rowEls = Array.from(container.querySelectorAll('.donut-row'));
  const valTxt = container.querySelector('.donut-center-val');
  const lblTxt = container.querySelector('.donut-center-lbl');

  const reduced = window.matchMedia?.('(prefers-reduced-motion: reduce)').matches;
  const applyTarget = () => {
    segEls.forEach((c) => {
      if (c.dataset.target) c.setAttribute('stroke-dasharray', c.dataset.target);
    });
  };
  if (reduced) {
    applyTarget();
  } else {
    requestAnimationFrame(() => requestAnimationFrame(applyTarget));
  }

  const setActive = (idx) => {
    segEls.forEach((c) => {
      const i = Number(c.dataset.idx);
      c.classList.toggle('is-hl', idx !== null && i === idx);
      c.classList.toggle('is-dim', idx !== null && i !== idx);
    });
    rowEls.forEach((r) => {
      r.classList.toggle('is-hl', idx !== null && Number(r.dataset.idx) === idx);
    });
    if (idx !== null && valid[idx]) {
      valTxt.textContent = fmtNum(valid[idx].value);
      const rawLbl = String(valid[idx].label || '');
      lblTxt.textContent = rawLbl.length > 7 ? rawLbl.slice(0, 7) + '…' : rawLbl;
    } else {
      valTxt.textContent = fmtNum(total);
      lblTxt.textContent = centerLabel;
    }
  };
  [...segEls, ...rowEls].forEach((el) => {
    const idx = Number(el.dataset.idx);
    el.addEventListener('mouseenter', () => setActive(idx));
    el.addEventListener('mouseleave', () => setActive(null));
  });
}

// Reusable Sortable + Searchable + Paginated Data Table
export function renderDataTable(container, { columns = [], rows = [], pageSize = 12, searchable = true, emptyText = '暂无记录', onRender = null }) {
  if (!container) return;
  let sortCol = null;
  let sortDir = 'desc';
  let query = '';
  let page = 1;

  const draw = () => {
    const q = query.trim().toLowerCase();
    let filtered = rows;
    if (q) {
      filtered = rows.filter((r) =>
        columns.some((c) => {
          const val = c.searchValue ? c.searchValue(r) : r[c.key];
          return String(val ?? '').toLowerCase().includes(q);
        })
      );
    }
    if (sortCol) {
      const colDef = columns.find((c) => c.key === sortCol);
      filtered = [...filtered].sort((a, b) => {
        const av = colDef?.sortValue ? colDef.sortValue(a) : a[sortCol];
        const bv = colDef?.sortValue ? colDef.sortValue(b) : b[sortCol];
        const an = Number(av), bn = Number(bv);
        let cmp = 0;
        if (!Number.isNaN(an) && !Number.isNaN(bn) && av !== '' && bv !== '' && av !== null && bv !== null) {
          cmp = an - bn;
        } else {
          cmp = String(av ?? '').localeCompare(String(bv ?? ''), 'zh-CN');
        }
        return sortDir === 'asc' ? cmp : -cmp;
      });
    }
    const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize));
    if (page > totalPages) page = totalPages;
    const slice = filtered.slice((page - 1) * pageSize, page * pageSize);

    const searchHTML = searchable
      ? `<div class="table-tools">
          <input type="search" class="table-search" value="${esc(query)}" placeholder="搜索当前表格..." />
          <span class="soft" style="font-size:12px">共 ${fmtNum(filtered.length)} 条</span>
        </div>`
      : '';

    const headHTML = columns.map((c) => {
      const arrow = sortCol === c.key ? (sortDir === 'asc' ? ' ▲' : ' ▼') : '';
      const labelContent = c.labelHTML ? c.labelHTML : esc(c.label);
      return `<th class="${c.num ? 'num ' : ''}${c.sortable !== false ? 'sortable' : ''}" data-key="${esc(c.key)}">${labelContent}${arrow}</th>`;
    }).join('');

    const bodyHTML = slice.length
      ? slice.map((r) => `<tr>${columns.map((c) => `<td class="${c.num ? 'num' : ''}">${c.render ? c.render(r) : esc(r[c.key] ?? '—')}</td>`).join('')}</tr>`).join('')
      : `<tr><td colspan="${columns.length}" style="text-align:center;padding:28px;color:var(--text-soft)">${esc(emptyText)}</td></tr>`;

    const pagerHTML = filtered.length > pageSize
      ? `<div class="table-pager">
          <span>第 ${page} / ${totalPages} 页 · 共 ${fmtNum(filtered.length)} 条</span>
          <div class="pager-btns">
            <button type="button" class="btn btn-xs btn-ghost dt-prev" ${page <= 1 ? 'disabled' : ''}>上一页</button>
            <button type="button" class="btn btn-xs btn-ghost dt-next" ${page >= totalPages ? 'disabled' : ''}>下一页</button>
          </div>
        </div>`
      : '';

    container.innerHTML = `${searchHTML}<div class="table-wrap"><table class="ops-table"><thead><tr>${headHTML}</tr></thead><tbody>${bodyHTML}</tbody></table></div>${pagerHTML}`;

    const inp = container.querySelector('.table-search');
    if (inp) {
      inp.addEventListener('input', (e) => {
        query = e.target.value;
        page = 1;
        draw();
        const nextInp = container.querySelector('.table-search');
        if (nextInp) {
          nextInp.focus();
          nextInp.setSelectionRange(query.length, query.length);
        }
      });
    }
    container.querySelectorAll('th.sortable').forEach((th) => {
      th.addEventListener('click', (ev) => {
        if (ev.target.closest('.tip-trigger')) return;
        const k = th.dataset.key;
        if (sortCol === k) sortDir = sortDir === 'desc' ? 'asc' : 'desc';
        else { sortCol = k; sortDir = 'desc'; }
        draw();
      });
    });
    container.querySelector('.dt-prev')?.addEventListener('click', () => { if (page > 1) { page--; draw(); } });
    container.querySelector('.dt-next')?.addEventListener('click', () => { if (page < totalPages) { page++; draw(); } });
    if (onRender) onRender(container);
  };

  draw();
}
