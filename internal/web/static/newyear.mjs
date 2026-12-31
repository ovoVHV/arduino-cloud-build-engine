// Non-intrusive New Year countdown pill + auto-triggered 60fps Canvas fireworks.
// Uses Beijing Time (UTC+8) and activates automatically from Dec 25 through Jan 3.

const CST_OFFSET_MS = 8 * 3600 * 1000;
const CELEBRATE_DAYS = 3; // Jan 1, Jan 2, Jan 3 (inclusive)
const PREVIEW_WINDOW_DAY = 25; // Dec 25 .. Dec 31

// Pure date/phase resolver (exported for unit tests).
// Returns { active, phase: 'inactive'|'countdown'|'celebrate', targetYear, remainingMs }.
export function getNewYearPhase(nowMs = Date.now()) {
  const bj = new Date(nowMs + CST_OFFSET_MS);
  const year = bj.getUTCFullYear();
  const month = bj.getUTCMonth(); // 0 = Jan, 11 = Dec
  const day = bj.getUTCDate();

  if (month === 11 && day >= PREVIEW_WINDOW_DAY) {
    const targetYear = year + 1;
    const targetUtcMs = Date.UTC(year, 11, 31, 16, 0, 0); // targetYear-01-01 00:00:00+08:00
    const remainingMs = Math.max(0, targetUtcMs - nowMs);
    return {
      active: true,
      phase: remainingMs === 0 ? 'celebrate' : 'countdown',
      targetYear,
      remainingMs,
    };
  }
  if (month === 0 && day <= CELEBRATE_DAYS) {
    return {
      active: true,
      phase: 'celebrate',
      targetYear: year,
      remainingMs: 0,
    };
  }
  return { active: false, phase: 'inactive', targetYear: year + 1, remainingMs: 0 };
}

export function formatCountdown(remainingMs, compact = false) {
  const totalSec = Math.max(0, Math.ceil(remainingMs / 1000));
  const days = Math.floor(totalSec / 86400);
  const hours = Math.floor((totalSec % 86400) / 3600);
  const mins = Math.floor((totalSec % 3600) / 60);
  const secs = totalSec % 60;
  const pad = (n) => String(n).padStart(2, '0');
  const hms = `${pad(hours)}:${pad(mins)}:${pad(secs)}`;
  if (days > 0) {
    return compact ? `${days}天 ${pad(hours)}:${pad(mins)}` : `${days}天 ${hms}`;
  }
  return hms;
}

// ---------------------------------------------------------------------------
// 60fps HTML5 Canvas Physics Fireworks Engine (zero-dependency, auto-cleanup)
// ---------------------------------------------------------------------------
const PALETTES_DARK = [
  ['#ff5e7e', '#ff9a8b', '#ffd166', '#fff3c4'],
  ['#38bdf8', '#22d3ee', '#5eead4', '#e0f2fe'],
  ['#fbbf24', '#f59e0b', '#fde68a', '#ffffff'],
  ['#c084fc', '#f472b6', '#818cf8', '#fdf2f8'],
  ['#34d399', '#2dd4bf', '#a7f3d0', '#fef08a'],
  ['#fb7185', '#f43f5e', '#fbbf24', '#ffe4e6'],
];

const PALETTES_LIGHT = [
  ['#e11d48', '#f97316', '#d97706', '#fb7185'],
  ['#0284c7', '#0891b2', '#2563eb', '#0d9488'],
  ['#d97706', '#ea580c', '#ca8a04', '#f59e0b'],
  ['#7c3aed', '#db2777', '#4f46e5', '#9333ea'],
  ['#059669', '#0d9488', '#16a34a', '#d97706'],
  ['#dc2626', '#e11d48', '#ea580c', '#f59e0b'],
];

function isLightTheme() {
  return typeof document !== 'undefined' && document.documentElement.getAttribute('data-theme') === 'light';
}

class FireworksShow {
  constructor() {
    this.canvas = null;
    this.ctx = null;
    this.rafId = 0;
    this.launchTimer = 0;
    this.running = false;
    this.stopAt = 0;
    this.rockets = [];
    this.particles = [];
    this.dpr = 1;
    this.w = 0;
    this.h = 0;
    this._onResize = () => this.resize();
  }

  mount() {
    if (this.canvas) return;
    const c = document.createElement('canvas');
    c.className = 'ny-canvas';
    c.setAttribute('aria-hidden', 'true');
    document.body.appendChild(c);
    this.canvas = c;
    this.ctx = c.getContext('2d');
    this.resize();
    window.addEventListener('resize', this._onResize);
  }

  resize() {
    if (!this.canvas || !this.ctx) return;
    this.dpr = Math.min(window.devicePixelRatio || 1, 2);
    this.w = window.innerWidth;
    this.h = window.innerHeight;
    this.canvas.width = Math.floor(this.w * this.dpr);
    this.canvas.height = Math.floor(this.h * this.dpr);
    this.ctx.setTransform(this.dpr, 0, 0, this.dpr, 0, 0);
  }

  unmount() {
    if (this.rafId) cancelAnimationFrame(this.rafId);
    if (this.launchTimer) clearInterval(this.launchTimer);
    this.rafId = 0;
    this.launchTimer = 0;
    this.running = false;
    this.rockets.length = 0;
    this.particles.length = 0;
    window.removeEventListener('resize', this._onResize);
    if (this.canvas) {
      this.canvas.remove();
      this.canvas = null;
      this.ctx = null;
    }
  }

  spawnRocket(xRatio) {
    const x = (xRatio != null ? xRatio : (0.14 + Math.random() * 0.72)) * this.w;
    const targetY = (0.14 + Math.random() * 0.34) * this.h;
    const startY = this.h + 8;
    const travel = Math.max(120, startY - targetY);
    const vy = -Math.sqrt(2 * 0.16 * travel) * (0.96 + Math.random() * 0.08);
    const vx = (Math.random() - 0.5) * 1.9;
    const palettes = isLightTheme() ? PALETTES_LIGHT : PALETTES_DARK;
    const palette = palettes[Math.floor(Math.random() * palettes.length)];
    const styles = ['chrysanthemum', 'willow', 'ring', 'double', 'sparkle'];
    const style = styles[Math.floor(Math.random() * styles.length)];
    this.rockets.push({ x, y: startY, vx, vy, targetY, palette, style, trail: [] });
  }

  burst(r) {
    const { x, y, palette, style } = r;
    const mobile = this.w < 640;
    const baseCount = mobile ? 44 : 74;

    // Subtle flash glow
    this.particles.push({
      x, y, vx: 0, vy: 0, life: 1, decay: 0.11,
      size: mobile ? 26 : 38, color: palette[palette.length - 1],
      gravity: 0, drag: 1, glow: true,
    });

    if (style === 'ring') {
      const n = mobile ? 36 : 56;
      const spd = mobile ? 4.4 : 5.8;
      for (let i = 0; i < n; i++) {
        const a = (Math.PI * 2 * i) / n;
        this.particles.push({
          x, y, vx: Math.cos(a) * spd, vy: Math.sin(a) * spd,
          life: 1, decay: 0.015 + Math.random() * 0.006,
          size: 2.3, color: palette[i % palette.length],
          gravity: 0.045, drag: 0.965, sparkle: i % 3 === 0,
        });
      }
      return;
    }

    if (style === 'willow') {
      const n = mobile ? 42 : 68;
      for (let i = 0; i < n; i++) {
        const a = Math.random() * Math.PI * 2;
        const spd = (1.6 + Math.random() * 3.8) * (mobile ? 0.85 : 1);
        this.particles.push({
          x, y, vx: Math.cos(a) * spd, vy: Math.sin(a) * spd - 0.6,
          life: 1, decay: 0.009 + Math.random() * 0.006,
          size: 2.1, color: i % 4 === 0 ? (isLightTheme() ? '#ea580c' : '#ffffff') : (isLightTheme() ? '#d97706' : '#fcd34d'),
          gravity: 0.085, drag: 0.972, trail: [], sparkle: true,
        });
      }
      return;
    }

    const rings = style === 'double' ? 2 : 1;
    for (let ring = 0; ring < rings; ring++) {
      const n = ring === 0 ? baseCount : Math.floor(baseCount * 0.55);
      const maxSpd = (ring === 0 ? 5.9 : 3.2) * (mobile ? 0.82 : 1);
      for (let i = 0; i < n; i++) {
        const a = Math.random() * Math.PI * 2;
        const spd = (0.35 + Math.random() * 0.65) * maxSpd;
        this.particles.push({
          x, y, vx: Math.cos(a) * spd, vy: Math.sin(a) * spd,
          life: 1, decay: 0.012 + Math.random() * 0.011,
          size: 1.8 + Math.random() * 1.4,
          color: palette[Math.floor(Math.random() * palette.length)],
          gravity: 0.055, drag: 0.962,
          trail: style === 'chrysanthemum' ? [] : null,
          sparkle: style === 'sparkle' || Math.random() < 0.25,
        });
      }
    }
  }

  start(durationMs = 12000) {
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
      return;
    }
    this.mount();
    const now = performance.now();
    this.stopAt = Math.max(this.stopAt, now + durationMs);

    // Immediate opening salvo (3 rockets left-center-right)
    this.spawnRocket(0.24);
    setTimeout(() => this.running && this.spawnRocket(0.5), 180);
    setTimeout(() => this.running && this.spawnRocket(0.76), 360);

    if (this.running) return;
    this.running = true;

    this.launchTimer = setInterval(() => {
      if (performance.now() >= this.stopAt) {
        clearInterval(this.launchTimer);
        this.launchTimer = 0;
        return;
      }
      this.spawnRocket();
      if (Math.random() < 0.45) {
        setTimeout(() => {
          if (this.running && performance.now() < this.stopAt) this.spawnRocket();
        }, 220);
      }
    }, 620);

    const frame = () => {
      if (!this.ctx) return;
      const ctx = this.ctx;
      const light = isLightTheme();
      // Clear cleanly using destination-out so the underlying IDE stays 100% transparent & crisp!
      ctx.globalCompositeOperation = 'destination-out';
      ctx.fillStyle = 'rgba(0, 0, 0, 0.22)';
      ctx.fillRect(0, 0, this.w, this.h);
      ctx.globalCompositeOperation = light ? 'source-over' : 'lighter';

      // Update rockets
      for (let i = this.rockets.length - 1; i >= 0; i--) {
        const r = this.rockets[i];
        r.trail.push([r.x, r.y]);
        if (r.trail.length > 7) r.trail.shift();
        r.x += r.vx;
        r.y += r.vy;
        r.vy += 0.16;

        ctx.beginPath();
        for (let t = 0; t < r.trail.length; t++) {
          const [tx, ty] = r.trail[t];
          if (t === 0) ctx.moveTo(tx, ty);
          else ctx.lineTo(tx, ty);
        }
        ctx.strokeStyle = light ? 'rgba(217, 119, 6, 0.85)' : 'rgba(253, 224, 71, 0.72)';
        ctx.lineWidth = 2;
        ctx.stroke();

        ctx.beginPath();
        ctx.arc(r.x, r.y, 2.6, 0, Math.PI * 2);
        ctx.fillStyle = light ? '#dc2626' : '#fffbeb';
        ctx.fill();

        if (r.vy >= -0.8 || r.y <= r.targetY) {
          this.burst(r);
          this.rockets.splice(i, 1);
        }
      }

      // Update burst particles
      for (let i = this.particles.length - 1; i >= 0; i--) {
        const p = this.particles[i];
        if (p.trail) {
          p.trail.push([p.x, p.y]);
          if (p.trail.length > 5) p.trail.shift();
        }
        p.vx *= p.drag;
        p.vy *= p.drag;
        p.vy += p.gravity;
        p.x += p.vx;
        p.y += p.vy;
        p.life -= p.decay;

        if (p.life <= 0) {
          this.particles.splice(i, 1);
          continue;
        }
        if (p.sparkle && Math.random() < 0.35) continue;

        ctx.globalAlpha = Math.max(0, Math.min(1, p.life));
        if (p.glow) {
          const grad = ctx.createRadialGradient(p.x, p.y, 0, p.x, p.y, p.size);
          grad.addColorStop(0, p.color);
          grad.addColorStop(1, 'rgba(0,0,0,0)');
          ctx.fillStyle = grad;
          ctx.beginPath();
          ctx.arc(p.x, p.y, p.size, 0, Math.PI * 2);
          ctx.fill();
          continue;
        }

        if (p.trail && p.trail.length > 1) {
          ctx.beginPath();
          ctx.moveTo(p.trail[0][0], p.trail[0][1]);
          ctx.lineTo(p.x, p.y);
          ctx.strokeStyle = p.color;
          ctx.lineWidth = Math.max(1, p.size * 0.75);
          ctx.stroke();
        }

        ctx.beginPath();
        ctx.arc(p.x, p.y, p.size * (0.55 + p.life * 0.45), 0, Math.PI * 2);
        ctx.fillStyle = p.color;
        ctx.fill();
      }
      ctx.globalAlpha = 1;

      if (performance.now() >= this.stopAt && this.rockets.length === 0 && this.particles.length === 0) {
        this.unmount();
        return;
      }
      this.rafId = requestAnimationFrame(frame);
    };
    this.rafId = requestAnimationFrame(frame);
  }
}

// ---------------------------------------------------------------------------
// UI Integration: Statusbar Pill + Mini Popover + Final-10s HUD + Banner
// ---------------------------------------------------------------------------
function initNewYearUI() {
  const pill = document.getElementById('nyCountdownPill');
  if (!pill) return;
  const mobileRow = document.getElementById('nyMobileRow');
  const mobileTitle = document.getElementById('nyMobileTitle');

  const params = new URLSearchParams(window.location.search);
  const demoQuery = params.get('newyear') === 'demo';
  const initial = getNewYearPhase(Date.now());
  if (!initial.active && !demoQuery) return;

  const targetYear = initial.active ? initial.targetYear : (new Date(Date.now() + CST_OFFSET_MS).getUTCFullYear() + 1);
  const hideKey = `ck_ny_hidden_${targetYear}`;
  const firedKey = `ck_ny_fired_${targetYear}`;

  try {
    if (!demoQuery && sessionStorage.getItem(hideKey) === '1') return;
  } catch {}

  const fireworks = new FireworksShow();
  let simDeadlineMs = 0;
  let lastPhase = initial.phase;
  let bannerEl = null;
  let bannerTimer = 0;
  let hudEl = null;
  let popoverEl = null;

  const isCompactViewport = () => window.innerWidth <= 720;

  function showCelebrationBanner(year, durationMs = 13500) {
    if (bannerEl) bannerEl.remove();
    if (bannerTimer) clearTimeout(bannerTimer);
    const el = document.createElement('div');
    el.className = 'ny-banner';
    el.setAttribute('role', 'status');
    el.innerHTML = `
      <span class="ny-banner-ico" aria-hidden="true">🎆</span>
      <div class="ny-banner-txt">
        <strong>${year} 元旦快乐 · Happy New Year!</strong>
        <span>祝你新的一年编译 0 报错，烧录一把过！</span>
      </div>
      <button type="button" class="ny-banner-close" aria-label="关闭祝福横幅">×</button>
    `;
    el.querySelector('.ny-banner-close').onclick = () => {
      el.classList.add('ny-out');
      setTimeout(() => el.remove(), 260);
    };
    document.body.appendChild(el);
    bannerEl = el;
    bannerTimer = setTimeout(() => {
      if (bannerEl === el) {
        el.classList.add('ny-out');
        setTimeout(() => el.remove(), 260);
        bannerEl = null;
      }
    }, durationMs);
  }

  function triggerNewYearShow(year, { durationMs = 14000, markFired = false } = {}) {
    if (hudEl) { hudEl.remove(); hudEl = null; }
    fireworks.start(durationMs);
    showCelebrationBanner(year, durationMs);
    if (markFired) {
      try { localStorage.setItem(firedKey, '1'); } catch {}
    }
  }

  function updateFinalCountdownHud(secLeft, year) {
    if (secLeft <= 0 || secLeft > 10) {
      if (hudEl) { hudEl.remove(); hudEl = null; }
      return;
    }
    if (!hudEl) {
      hudEl = document.createElement('div');
      hudEl.className = 'ny-hud';
      hudEl.setAttribute('aria-hidden', 'true');
      document.body.appendChild(hudEl);
    }
    if (hudEl.dataset.sec !== String(secLeft)) {
      hudEl.dataset.sec = String(secLeft);
      hudEl.innerHTML = `<span class="ny-hud-lbl">迎接 ${year} 元旦</span><span class="ny-hud-num">${secLeft}</span>`;
      hudEl.classList.remove('ny-hud-pop');
      void hudEl.offsetWidth;
      hudEl.classList.add('ny-hud-pop');
    }
  }

  function closePopover() {
    if (popoverEl) {
      popoverEl.remove();
      popoverEl = null;
    }
  }

  function togglePopover(e) {
    e.stopPropagation();
    if (popoverEl) {
      closePopover();
      return;
    }
    const pop = document.createElement('div');
    pop.className = 'ny-popover';
    pop.setAttribute('role', 'dialog');
    pop.setAttribute('aria-label', `${targetYear} 元旦倒计时与烟花`);
    pop.innerHTML = `
      <div class="ny-pop-head">
        <strong>🎆 ${targetYear} 元旦倒计时</strong>
        <button type="button" class="ny-pop-x" aria-label="关闭">×</button>
      </div>
      <div class="ny-pop-time" id="nyPopClock">--:--:--</div>
      <div class="ny-pop-sub">北京时间 ${targetYear}-01-01 00:00:00 自动燃放烟花</div>
      <div class="ny-pop-actions">
        <button type="button" class="ny-pop-btn ny-pop-pri" id="nyPreviewFireBtn">🎆 试放烟花</button>
        <button type="button" class="ny-pop-btn" id="nySim5sBtn">⏱ 模拟最后 5 秒</button>
      </div>
      <button type="button" class="ny-pop-hide" id="nyHidePillBtn">本次会话隐藏倒计时</button>
    `;
    pop.onclick = (ev) => ev.stopPropagation();
    pop.querySelector('.ny-pop-x').onclick = closePopover;
    pop.querySelector('#nyPreviewFireBtn').onclick = () => {
      closePopover();
      triggerNewYearShow(targetYear, { durationMs: 11000, markFired: false });
    };
    pop.querySelector('#nySim5sBtn').onclick = () => {
      closePopover();
      simDeadlineMs = Date.now() + 5400;
      tick();
    };
    pop.querySelector('#nyHidePillBtn').onclick = () => {
      closePopover();
      pill.classList.add('hidden');
      if (mobileRow) mobileRow.classList.add('hidden');
      if (hudEl) { hudEl.remove(); hudEl = null; }
      try { sessionStorage.setItem(hideKey, '1'); } catch {}
    };
    document.body.appendChild(pop);
    popoverEl = pop;
    updatePopoverClock();
  }

  function currentSnapshot() {
    if (simDeadlineMs > 0) {
      const rem = simDeadlineMs - Date.now();
      if (rem <= 0) {
        simDeadlineMs = 0;
        return { active: true, phase: 'sim_done', targetYear, remainingMs: 0 };
      }
      return { active: true, phase: 'countdown', targetYear, remainingMs: rem, simulated: true };
    }
    const p = getNewYearPhase(Date.now());
    if (!p.active && demoQuery) {
      return { active: true, phase: 'celebrate', targetYear, remainingMs: 0 };
    }
    return p;
  }

  function updatePopoverClock() {
    const el = popoverEl?.querySelector('#nyPopClock');
    if (!el) return;
    const snap = currentSnapshot();
    el.textContent = snap.phase === 'countdown' ? formatCountdown(snap.remainingMs, false) : `${snap.targetYear} 元旦快乐！`;
  }

  function tick() {
    const snap = currentSnapshot();
    if (snap.phase === 'sim_done') {
      updateFinalCountdownHud(0, snap.targetYear);
      triggerNewYearShow(snap.targetYear, { durationMs: 12000, markFired: false });
      tick();
      return;
    }
    if (!snap.active) {
      pill.classList.add('hidden');
      if (mobileRow) mobileRow.classList.add('hidden');
      closePopover();
      return;
    }

    pill.classList.remove('hidden');
    if (mobileRow) mobileRow.classList.remove('hidden');
    const compact = isCompactViewport();

    if (snap.phase === 'countdown') {
      const secLeft = Math.ceil(snap.remainingMs / 1000);
      const txt = formatCountdown(snap.remainingMs, compact);
      const fullTxt = formatCountdown(snap.remainingMs, false);
      pill.textContent = compact ? `🎆 ${txt}` : `🎆 距 ${snap.targetYear} 元旦 ${txt}`;
      if (mobileTitle) mobileTitle.textContent = `🎆 距 ${snap.targetYear} 元旦 ${fullTxt}`;
      pill.classList.toggle('is-final', secLeft <= 10);
      pill.classList.remove('is-celebrate');
      pill.title = `距 ${snap.targetYear} 年元旦还有 ${fullTxt} · 到点自动放烟花（点击预览或隐藏）`;
      updateFinalCountdownHud(secLeft, snap.targetYear);
    } else if (snap.phase === 'celebrate') {
      pill.textContent = compact ? `🎉 ${snap.targetYear}` : `🎉 ${snap.targetYear} 元旦快乐`;
      if (mobileTitle) mobileTitle.textContent = `🎉 ${snap.targetYear} 元旦快乐`;
      pill.classList.remove('is-final');
      pill.classList.add('is-celebrate');
      pill.title = `${snap.targetYear} 元旦快乐！点击再放一场烟花`;
      updateFinalCountdownHud(0, snap.targetYear);

      // Auto-fire immediately on midnight transition OR once on first Jan 1-3 visit
      let alreadyFired = false;
      try { alreadyFired = localStorage.getItem(firedKey) === '1'; } catch {}
      if (lastPhase === 'countdown' || !alreadyFired) {
        triggerNewYearShow(snap.targetYear, { durationMs: 15000, markFired: true });
      }
    }

    if (!snap.simulated) lastPhase = snap.phase;
    updatePopoverClock();
  }

  pill.addEventListener('click', togglePopover);
  if (mobileRow) {
    mobileRow.addEventListener('click', (e) => {
      document.getElementById('mobileMorePopover')?.classList.add('hidden');
      togglePopover(e);
    });
  }
  document.addEventListener('click', closePopover);
  window.addEventListener('resize', () => tick());
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) tick();
  });

  tick();
  setInterval(tick, 250);
}

if (typeof document !== 'undefined') {
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', initNewYearUI);
  } else {
    initNewYearUI();
  }
}
