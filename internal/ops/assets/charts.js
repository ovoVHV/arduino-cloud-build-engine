// Zero-CDN Local SVG Visualization, Proportion Bar & DataTable Engine for CK Studio Ops Center.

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

// Smooth Multi-Series Line Chart with vertical linear gradient & clean hover markers
export function renderLineChart(container, { labels = [], series = [], height = 220, unit = '', onClickIndex = null }) {
  if (!container) return;
  if (!labels.length || !series.length) {
    container.innerHTML = '<div class="empty-box">所选时间段暂无趋势数据</div>';
    return;
  }
  const W = 720, H = height;
  const padL = 44, padR = 14, padT = 14, padB = 28;
  const plotW = W - padL - padR;
  const plotH = H - padT - padB;

  let maxVal = 0;
  for (const s of series) {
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
    gridSVG += `<line x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}" stroke="var(--border)" stroke-dasharray="${i === 0 ? '0' : '3 4'}"/>`;
    gridSVG += `<text x="${padL - 8}" y="${y + 4}" text-anchor="end" font-size="10.5" fill="var(--text-soft)">${val}${esc(unit)}</text>`;
  }

  const labelStep = Math.max(1, Math.ceil(labels.length / 8));
  let xLabelsSVG = '';
  let lastTickIdx = -999;
  for (let i = 0; i < labels.length; i += labelStep) {
    xLabelsSVG += `<text x="${xAt(i)}" y="${H - 6}" text-anchor="middle" font-size="10.5" fill="var(--text-soft)">${esc(labels[i])}</text>`;
    lastTickIdx = i;
  }
  if (labels.length > 1 && (labels.length - 1 - lastTickIdx) >= Math.max(2, Math.ceil(labelStep * 0.6))) {
    xLabelsSVG += `<text x="${xAt(labels.length - 1)}" y="${H - 6}" text-anchor="end" font-size="10.5" fill="var(--text-soft)">${esc(labels[labels.length - 1])}</text>`;
  }

  let defsSVG = '';
  let linesSVG = '';
  series.forEach((s, si) => {
    const color = s.color || PALETTE[si % PALETTE.length];
    const pts = s.data.map((v, i) => `${xAt(i).toFixed(1)},${yAt(v).toFixed(1)}`);
    if (si === 0 && labels.length > 1) {
      const gid = `lg_${++gradSeq}`;
      defsSVG += `<linearGradient id="${gid}" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0%" stop-color="${color}" stop-opacity="0.22"/>
        <stop offset="100%" stop-color="${color}" stop-opacity="0.01"/>
      </linearGradient>`;
      const areaPts = `${xAt(0).toFixed(1)},${(padT + plotH).toFixed(1)} ${pts.join(' ')} ${xAt(labels.length - 1).toFixed(1)},${(padT + plotH).toFixed(1)}`;
      linesSVG += `<polygon points="${areaPts}" fill="url(#${gid})"/>`;
    }
    if (labels.length > 1) {
      linesSVG += `<polyline fill="none" stroke="${color}" stroke-width="2.1" stroke-linejoin="round" stroke-linecap="round" points="${pts.join(' ')}"/>`;
    } else if (labels.length === 1) {
      linesSVG += `<circle cx="${xAt(0).toFixed(1)}" cy="${yAt(s.data[0]).toFixed(1)}" r="4" fill="${color}"/>`;
    }
  });

  // Hover highlight circles (1 per series, hidden until hover)
  const hoverDotsSVG = series.map((s, si) => {
    const color = s.color || PALETTE[si % PALETTE.length];
    return `<circle class="lc-dot" data-si="${si}" cx="0" cy="0" r="4.2" fill="${color}" stroke="var(--surface)" stroke-width="2" style="display:none"/>`;
  }).join('');

  const bandW = labels.length > 1 ? plotW / (labels.length - 1) : plotW;
  let hitsSVG = '';
  for (let i = 0; i < labels.length; i++) {
    const hx = Math.max(padL, xAt(i) - bandW / 2);
    const hw = Math.min(W - padR - hx, bandW);
    hitsSVG += `<rect class="lc-hit" data-idx="${i}" x="${hx.toFixed(1)}" y="${padT}" width="${Math.max(4, hw).toFixed(1)}" height="${plotH}" fill="transparent" style="cursor:${onClickIndex ? 'pointer' : 'crosshair'}"/>`;
  }

  const legendHTML = `<div class="chart-legend">${series.map((s, si) =>
    `<span class="legend-item"><span class="legend-swatch" style="background:${s.color || PALETTE[si % PALETTE.length]}"></span>${esc(s.name)}</span>`
  ).join('')}</div>`;

  container.innerHTML = `${legendHTML}<div class="chart-box">
    <svg class="chart-svg" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="height:${H}px">
      <defs>${defsSVG}</defs>
      ${gridSVG}${xLabelsSVG}${linesSVG}
      <line class="lc-guide" x1="0" y1="${padT}" x2="0" y2="${padT + plotH}" stroke="var(--text-soft)" stroke-width="1" stroke-dasharray="3 3" style="display:none"/>
      ${hoverDotsSVG}
      ${hitsSVG}
    </svg>
    <div class="chart-tooltip"></div>
  </div>`;

  const box = container.querySelector('.chart-box');
  const tip = container.querySelector('.chart-tooltip');
  const guide = container.querySelector('.lc-guide');
  const dots = Array.from(box.querySelectorAll('.lc-dot'));

  box.querySelectorAll('.lc-hit').forEach((el) => {
    const idx = Number(el.dataset.idx);
    el.addEventListener('mouseenter', (ev) => {
      const gx = xAt(idx);
      guide.setAttribute('x1', gx);
      guide.setAttribute('x2', gx);
      guide.style.display = '';
      dots.forEach((d, si) => {
        d.setAttribute('cx', gx.toFixed(1));
        d.setAttribute('cy', yAt(series[si].data[idx]).toFixed(1));
        d.style.display = '';
      });
      tip.innerHTML = `<div style="font-weight:700;margin-bottom:4px">${esc(labels[idx])}</div>` +
        series.map((s, si) => {
          const c = s.color || PALETTE[si % PALETTE.length];
          return `<div style="display:flex;justify-content:space-between;gap:14px"><span><span class="legend-swatch" style="background:${c};margin-right:5px"></span>${esc(s.name)}</span><b>${fmtNum(s.data[idx])}${esc(unit)}</b></div>`;
        }).join('') + (onClickIndex ? `<div style="font-size:11px;color:var(--accent);margin-top:5px">点击查看当日编译明细 →</div>` : '');
      tip.style.display = 'block';
      const rect = box.getBoundingClientRect();
      const left = Math.min(rect.width - 185, Math.max(8, ev.clientX - rect.left + 12));
      tip.style.left = left + 'px';
      tip.style.top = '10px';
    });
    if (onClickIndex) {
      el.addEventListener('click', () => onClickIndex(idx));
    }
  });
  box.addEventListener('mouseleave', () => {
    guide.style.display = 'none';
    dots.forEach((d) => { d.style.display = 'none'; });
    tip.style.display = 'none';
  });
}

// Multi-series / Stacked Bar Chart
export function renderBarChart(container, { labels = [], series = [], stacked = false, height = 210, unit = '', onClickIndex = null }) {
  if (!container) return;
  if (!labels.length || !series.length) {
    container.innerHTML = '<div class="empty-box">暂无柱状图数据</div>';
    return;
  }
  const W = 720, H = height;
  const padL = 44, padR = 14, padT = 14, padB = 28;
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
  const barGroupW = Math.min(34, slotW * 0.7);

  let gridSVG = '';
  for (let i = 0; i <= 4; i++) {
    const val = Math.round((maxVal / 4) * i);
    const y = yAt(val);
    gridSVG += `<line x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}" stroke="var(--border)" stroke-dasharray="${i === 0 ? '0' : '3 4'}"/>`;
    gridSVG += `<text x="${padL - 8}" y="${y + 4}" text-anchor="end" font-size="10.5" fill="var(--text-soft)">${val}${esc(unit)}</text>`;
  }

  const labelStep = Math.max(1, Math.ceil(labels.length / 8));
  let barsSVG = '';
  let xLabelsSVG = '';
  for (let i = 0; i < labels.length; i++) {
    const cx = padL + i * slotW + slotW / 2;
    if (i % labelStep === 0) {
      xLabelsSVG += `<text x="${cx}" y="${H - 6}" text-anchor="middle" font-size="10.5" fill="var(--text-soft)">${esc(labels[i])}</text>`;
    }
    if (stacked) {
      let acc = 0;
      series.forEach((s, si) => {
        const v = Number(s.data[i] || 0);
        if (v <= 0) return;
        const yTop = yAt(acc + v);
        const yBot = yAt(acc);
        acc += v;
        barsSVG += `<rect x="${(cx - barGroupW / 2).toFixed(1)}" y="${yTop.toFixed(1)}" width="${barGroupW.toFixed(1)}" height="${Math.max(1, yBot - yTop).toFixed(1)}" rx="2.5" fill="${s.color || PALETTE[si % PALETTE.length]}"/>`;
      });
    } else {
      const bw = Math.max(3, barGroupW / series.length - 1);
      series.forEach((s, si) => {
        const v = Number(s.data[i] || 0);
        const yTop = yAt(v);
        const bh = Math.max(0, padT + plotH - yTop);
        const bx = cx - barGroupW / 2 + si * (bw + 1);
        barsSVG += `<rect x="${bx.toFixed(1)}" y="${yTop.toFixed(1)}" width="${bw.toFixed(1)}" height="${bh.toFixed(1)}" rx="2.5" fill="${s.color || PALETTE[si % PALETTE.length]}"/>`;
      });
    }
    barsSVG += `<rect class="bc-hit" data-idx="${i}" x="${(padL + i * slotW).toFixed(1)}" y="${padT}" width="${slotW.toFixed(1)}" height="${plotH}" fill="transparent" style="cursor:${onClickIndex ? 'pointer' : 'crosshair'}"/>`;
  }

  const legendHTML = `<div class="chart-legend">${series.map((s, si) =>
    `<span class="legend-item"><span class="legend-swatch" style="background:${s.color || PALETTE[si % PALETTE.length]}"></span>${esc(s.name)}</span>`
  ).join('')}</div>`;

  container.innerHTML = `${legendHTML}<div class="chart-box">
    <svg class="chart-svg" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="height:${H}px">${gridSVG}${xLabelsSVG}${barsSVG}</svg>
    <div class="chart-tooltip"></div>
  </div>`;

  const box = container.querySelector('.chart-box');
  const tip = container.querySelector('.chart-tooltip');
  box.querySelectorAll('.bc-hit').forEach((el) => {
    const idx = Number(el.dataset.idx);
    el.addEventListener('mouseenter', (ev) => {
      tip.innerHTML = `<div style="font-weight:700;margin-bottom:4px">${esc(labels[idx])}</div>` +
        series.map((s, si) => `<div style="display:flex;justify-content:space-between;gap:14px"><span><span class="legend-swatch" style="background:${s.color || PALETTE[si % PALETTE.length]};margin-right:5px"></span>${esc(s.name)}</span><b>${fmtNum(s.data[idx])}${esc(unit)}</b></div>`).join('');
      tip.style.display = 'block';
      const rect = box.getBoundingClientRect();
      tip.style.left = Math.min(rect.width - 175, Math.max(8, ev.clientX - rect.left + 12)) + 'px';
      tip.style.top = '10px';
    });
    if (onClickIndex) el.addEventListener('click', () => onClickIndex(idx));
  });
  box.addEventListener('mouseleave', () => { tip.style.display = 'none'; });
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
  if (onClick) {
    container.querySelectorAll('[data-idx]').forEach((el) => {
      el.addEventListener('click', () => onClick(valid[Number(el.dataset.idx)]));
    });
  }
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
    return `<div class="hbar-item" data-idx="${idx}" style="${onClick ? '' : 'cursor:default'}">
      <div class="hbar-fill" style="width:${pct.toFixed(1)}%"></div>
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

// Crisp SVG Donut chart
export function renderDonutChart(container, items = [], { centerLabel = '总计', emptyText = '暂无分布数据' } = {}) {
  if (!container) return;
  const valid = items.filter((x) => Number(x.value || 0) > 0);
  const total = valid.reduce((a, b) => a + Number(b.value || 0), 0);
  if (!valid.length || total <= 0) {
    container.innerHTML = `<div class="empty-box">${esc(emptyText)}</div>`;
    return;
  }
  const R = 52, C = 2 * Math.PI * R;
  let offset = 0;
  const circles = valid.map((it, idx) => {
    const frac = Number(it.value) / total;
    const len = frac * C;
    const col = it.color || PALETTE[idx % PALETTE.length];
    const seg = `<circle cx="70" cy="70" r="${R}" fill="none" stroke="${col}" stroke-width="18" stroke-dasharray="${len.toFixed(2)} ${(C - len).toFixed(2)}" stroke-dashoffset="${(-offset).toFixed(2)}" transform="rotate(-90 70 70)"/>`;
    offset += len;
    return seg;
  }).join('');

  const legend = valid.map((it, idx) => {
    const col = it.color || PALETTE[idx % PALETTE.length];
    const pct = ((Number(it.value) / total) * 100).toFixed(1);
    return `<div class="donut-row">
      <span class="donut-row-l"><span class="legend-swatch" style="background:${col}"></span><span>${esc(it.label)}</span></span>
      <span><b>${fmtNum(it.value)}</b> <span class="soft">(${pct}%)</span></span>
    </div>`;
  }).join('');

  container.innerHTML = `<div class="donut-wrap">
    <svg width="140" height="140" viewBox="0 0 140 140" style="flex-shrink:0">
      <circle cx="70" cy="70" r="${R}" fill="none" stroke="var(--surface-alt)" stroke-width="18"/>
      ${circles}
      <text x="70" y="67" text-anchor="middle" font-size="18" font-weight="700" fill="var(--text)">${fmtNum(total)}</text>
      <text x="70" y="83" text-anchor="middle" font-size="11" fill="var(--text-soft)">${esc(centerLabel)}</text>
    </svg>
    <div class="donut-legend">${legend}</div>
  </div>`;
}

// Reusable Sortable + Searchable + Paginated Data Table (supports HTML column header tooltips via labelHTML)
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
