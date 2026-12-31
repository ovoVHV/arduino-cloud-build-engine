// Non-intrusive New Year countdown pill + cinema-grade 3D physics Canvas fireworks
// + luxury "2027 元旦快乐" Hero celebration stage + procedural Web Audio SFX.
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
// Optional Procedural Web Audio API SFX (zero audio files, graceful fallback)
// ---------------------------------------------------------------------------
class NewYearAudio {
  constructor() {
    this.ctx = null;
    this.noiseBuf = null;
    this.enabled = true;
  }

  ensure() {
    if (!this.enabled || typeof window === 'undefined') return null;
    const Ctx = window.AudioContext || window.webkitAudioContext;
    if (!Ctx) return null;
    try {
      if (!this.ctx) {
        this.ctx = new Ctx();
        const sr = this.ctx.sampleRate;
        const len = Math.floor(sr * 1.4);
        const buf = this.ctx.createBuffer(1, len, sr);
        const ch = buf.getChannelData(0);
        for (let i = 0; i < len; i++) ch[i] = Math.random() * 2 - 1;
        this.noiseBuf = buf;
      }
      if (this.ctx.state === 'suspended') {
        this.ctx.resume().catch(() => {});
      }
      return this.ctx.state === 'running' ? this.ctx : null;
    } catch {
      return null;
    }
  }

  unlock() {
    if (!this.enabled) return;
    this.ensure();
  }

  playTick(urgent = false) {
    const ctx = this.ensure();
    if (!ctx) return;
    const t = ctx.currentTime;
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();
    osc.type = 'triangle';
    osc.frequency.setValueAtTime(urgent ? 880 : 660, t);
    osc.frequency.exponentialRampToValueAtTime(urgent ? 440 : 330, t + 0.09);
    gain.gain.setValueAtTime(0.0001, t);
    gain.gain.linearRampToValueAtTime(0.11, t + 0.008);
    gain.gain.exponentialRampToValueAtTime(0.0001, t + 0.14);
    osc.connect(gain).connect(ctx.destination);
    osc.start(t);
    osc.stop(t + 0.16);
  }

  playLaunch(pan = 0) {
    const ctx = this.ensure();
    if (!ctx || !this.noiseBuf) return;
    const t = ctx.currentTime;
    const src = ctx.createBufferSource();
    src.buffer = this.noiseBuf;
    const bp = ctx.createBiquadFilter();
    bp.type = 'bandpass';
    bp.Q.value = 3.2;
    bp.frequency.setValueAtTime(420, t);
    bp.frequency.exponentialRampToValueAtTime(1450, t + 0.42);
    const gain = ctx.createGain();
    gain.gain.setValueAtTime(0.0001, t);
    gain.gain.linearRampToValueAtTime(0.032, t + 0.08);
    gain.gain.exponentialRampToValueAtTime(0.0001, t + 0.46);
    this._route(ctx, src, [bp, gain], pan);
    src.start(t);
    src.stop(t + 0.48);
  }

  playBurst(pan = 0, intensity = 1, crackle = false) {
    const ctx = this.ensure();
    if (!ctx || !this.noiseBuf) return;
    const t = ctx.currentTime;

    // Warm sub-bass shell thump
    const osc = ctx.createOscillator();
    const oscGain = ctx.createGain();
    osc.type = 'sine';
    osc.frequency.setValueAtTime(108 * (0.9 + Math.random() * 0.2), t);
    osc.frequency.exponentialRampToValueAtTime(30, t + 0.34);
    oscGain.gain.setValueAtTime(0.0001, t);
    oscGain.gain.linearRampToValueAtTime(Math.min(0.22, 0.16 * intensity), t + 0.012);
    oscGain.gain.exponentialRampToValueAtTime(0.0001, t + 0.42);
    this._route(ctx, osc, [oscGain], pan);
    osc.start(t);
    osc.stop(t + 0.45);

    // Pyrotechnic air burst + bloom sizzle
    const src = ctx.createBufferSource();
    src.buffer = this.noiseBuf;
    const lp = ctx.createBiquadFilter();
    lp.type = 'lowpass';
    lp.frequency.setValueAtTime(2200, t);
    lp.frequency.exponentialRampToValueAtTime(280, t + 0.65);
    const nGain = ctx.createGain();
    nGain.gain.setValueAtTime(0.0001, t);
    nGain.gain.linearRampToValueAtTime(Math.min(0.16, 0.11 * intensity), t + 0.014);
    nGain.gain.exponentialRampToValueAtTime(0.0001, t + 0.72);
    this._route(ctx, src, [lp, nGain], pan);
    src.start(t);
    src.stop(t + 0.75);

    if (crackle) {
      // Sparkling high-frequency crackle pops
      for (let i = 0; i < 4; i++) {
        const dt = 0.24 + i * 0.075 + Math.random() * 0.06;
        const cSrc = ctx.createBufferSource();
        cSrc.buffer = this.noiseBuf;
        const hp = ctx.createBiquadFilter();
        hp.type = 'highpass';
        hp.frequency.value = 3400;
        const cg = ctx.createGain();
        cg.gain.setValueAtTime(0.0001, t + dt);
        cg.gain.linearRampToValueAtTime(0.045, t + dt + 0.005);
        cg.gain.exponentialRampToValueAtTime(0.0001, t + dt + 0.055);
        this._route(ctx, cSrc, [hp, cg], pan + (Math.random() - 0.5) * 0.4);
        cSrc.start(t + dt);
        cSrc.stop(t + dt + 0.07);
      }
    }
  }

  playMidnightChime() {
    const ctx = this.ensure();
    if (!ctx) return;
    const t = ctx.currentTime;
    // Luminous Champagne Major-9th harp/bell arpeggio (C5, G5, D6, E6, B6)
    const notes = [523.25, 783.99, 1174.66, 1318.51, 1975.53];
    notes.forEach((freq, idx) => {
      const start = t + idx * 0.085;
      const osc = ctx.createOscillator();
      const osc2 = ctx.createOscillator();
      const g = ctx.createGain();
      osc.type = 'sine';
      osc2.type = 'triangle';
      osc.frequency.setValueAtTime(freq, start);
      osc2.frequency.setValueAtTime(freq * 2, start);
      const g2 = ctx.createGain();
      g2.gain.value = 0.12;
      g.gain.setValueAtTime(0.0001, start);
      g.gain.linearRampToValueAtTime(0.072 / (1 + idx * 0.16), start + 0.02);
      g.gain.exponentialRampToValueAtTime(0.0001, start + 2.3);
      osc.connect(g);
      osc2.connect(g2).connect(g);
      g.connect(ctx.destination);
      osc.start(start);
      osc2.start(start);
      osc.stop(start + 2.4);
      osc2.stop(start + 2.4);
    });
  }

  _route(ctx, source, nodes, pan) {
    let cur = source;
    for (const n of nodes) {
      cur.connect(n);
      cur = n;
    }
    if (ctx.createStereoPanner) {
      const panner = ctx.createStereoPanner();
      panner.pan.value = Math.max(-0.85, Math.min(0.85, pan));
      cur.connect(panner).connect(ctx.destination);
    } else {
      cur.connect(ctx.destination);
    }
  }
}

// ---------------------------------------------------------------------------
// Cinema-Grade 3D-Projected HDR Fireworks Engine (Hanabi / Gala Pyrotechnics)
// ---------------------------------------------------------------------------
const SHOW_THEMES = [
  // Imperial Champagne Gold & Ivory (Brocade Crown signature)
  { primary: '#ffd166', secondary: '#ff9f1c', core: '#fffbeb', glow: '#f59e0b', trail: '#f59e0b' },
  // Royal Ruby Crimson & Rose Gold
  { primary: '#ff3b6b', secondary: '#ff85a1', core: '#fff0f3', glow: '#e11d48', trail: '#fbbf24' },
  // Electric Sapphire & Cyan Aurora
  { primary: '#38bdf8', secondary: '#22d3ee', core: '#f0f9ff', glow: '#0284c7', trail: '#7dd3fc' },
  // Imperial Orchid Violet & Champagne
  { primary: '#c084fc', secondary: '#f472b6', core: '#fdf4ff', glow: '#9333ea', trail: '#fde68a' },
  // Emerald Jade & Liquid Gold
  { primary: '#34d399', secondary: '#2dd4bf', core: '#ecfdf5', glow: '#059669', trail: '#fcd34d' },
  // Sunset Coral & Molten Amber
  { primary: '#fb7185', secondary: '#fbbf24', core: '#fffbeb', glow: '#f97316', trail: '#fdba74' },
];

class CinemaFireworks {
  constructor(audio) {
    this.audio = audio;
    this.canvas = null;
    this.ctx = null;
    this.rafId = 0;
    this.running = false;
    this.stopAt = 0;
    this.scheduledTimers = [];
    this.rockets = [];
    this.particles = [];
    this.flashes = [];
    this.rings = [];
    this.embers = [];
    this.spriteCache = new Map();
    this.dpr = 1;
    this.w = 0;
    this.h = 0;
    this.wind = 0;
    this.lastFrameMs = 0;
    this.onDone = null;
    this._onResize = () => this.resize();
  }

  getGlowSprite(color) {
    let spr = this.spriteCache.get(color);
    if (spr) return spr;
    const size = 64;
    const c = document.createElement('canvas');
    c.width = size;
    c.height = size;
    const gctx = c.getContext('2d');
    const half = size / 2;
    const grad = gctx.createRadialGradient(half, half, 0, half, half, half);
    grad.addColorStop(0, '#ffffff');
    grad.addColorStop(0.11, color + 'ee');
    grad.addColorStop(0.32, color + '55');
    grad.addColorStop(0.65, color + '18');
    grad.addColorStop(1, color + '00');
    gctx.fillStyle = grad;
    gctx.fillRect(0, 0, size, size);
    this.spriteCache.set(color, c);
    return c;
  }

  mount() {
    if (this.canvas) return;
    const c = document.createElement('canvas');
    c.className = 'ny-canvas';
    c.setAttribute('aria-hidden', 'true');
    document.body.appendChild(c);
    this.canvas = c;
    this.ctx = c.getContext('2d', { alpha: true });
    this.resize();
    this._seedAmbientEmbers();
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

  _seedAmbientEmbers() {
    const count = this.w < 640 ? 22 : 42;
    this.embers = [];
    for (let i = 0; i < count; i++) {
      this.embers.push({
        x: Math.random() * this.w,
        y: Math.random() * this.h,
        vy: -(0.18 + Math.random() * 0.45),
        vx: (Math.random() - 0.5) * 0.25,
        r: 0.9 + Math.random() * 1.9,
        phase: Math.random() * Math.PI * 2,
        color: i % 3 === 0 ? '#fffbeb' : '#fde68a',
      });
    }
  }

  clearScheduled() {
    for (const id of this.scheduledTimers) clearTimeout(id);
    this.scheduledTimers.length = 0;
  }

  unmount() {
    this.clearScheduled();
    if (this.rafId) cancelAnimationFrame(this.rafId);
    this.rafId = 0;
    this.running = false;
    this.rockets.length = 0;
    this.particles.length = 0;
    this.flashes.length = 0;
    this.rings.length = 0;
    this.embers.length = 0;
    window.removeEventListener('resize', this._onResize);
    if (this.canvas) {
      this.canvas.remove();
      this.canvas = null;
      this.ctx = null;
    }
  }

  schedule(delayMs, fn) {
    const id = setTimeout(() => {
      if (this.running) fn();
    }, delayMs);
    this.scheduledTimers.push(id);
  }

  // Launch an angled mortar shell from bottom to (targetXRatio, targetYRatio)
  launchShell({
    xRatio = 0.16 + Math.random() * 0.68,
    yRatio = 0.14 + Math.random() * 0.26,
    launchXRatio = null,
    style = null,
    themeIdx = null,
    scale = 1,
    silent = false,
  } = {}) {
    const tx = xRatio * this.w;
    const ty = yRatio * this.h;
    const sx = (launchXRatio != null ? launchXRatio : xRatio + (Math.random() - 0.5) * 0.1) * this.w;
    const sy = this.h + 14;

    const flightFrames = 38 + Math.random() * 14;
    const gravity = 0.175;
    const vx = (tx - sx) / flightFrames;
    const vy = (ty - sy - 0.5 * gravity * flightFrames * flightFrames) / flightFrames;

    const styles = ['brocade', 'peony3d', 'crossette', 'saturn', 'willow_glitter', 'palm'];
    const chosenStyle = style || styles[Math.floor(Math.random() * styles.length)];
    const theme = SHOW_THEMES[themeIdx != null ? themeIdx % SHOW_THEMES.length : Math.floor(Math.random() * SHOW_THEMES.length)];

    const vpScale = Math.max(0.78, Math.min(1.55, Math.min(this.w, this.h) / 640));
    this.rockets.push({
      x: sx,
      y: sy,
      vx,
      vy,
      gravity,
      age: 0,
      fuse: flightFrames,
      wobblePhase: Math.random() * Math.PI * 2,
      style: chosenStyle,
      theme,
      scale: scale * vpScale,
      hx: [sx],
      hy: [sy],
    });

    if (!silent) {
      this.audio?.playLaunch((sx / Math.max(1, this.w)) * 2 - 1);
    }
  }

  _addParticle(p) {
    // Cap particle pool gently for locked 60fps even during 7-shell finale
    const maxPool = this.w < 640 ? 1100 : 2200;
    if (this.particles.length >= maxPool) return;
    this.particles.push(p);
  }

  detonate(r) {
    const { x, y, style, theme, scale } = r;
    const mobile = this.w < 640;
    const pan = (x / Math.max(1, this.w)) * 2 - 1;

    // 1. Soft atmospheric sky illumination bloom (organic glow only, no hard crosshair/wireframe!)
    this.flashes.push({
      x,
      y,
      radius: (mobile ? 210 : 360) * scale,
      color: theme.glow,
      core: theme.primary,
      life: 1,
      decay: 0.048,
    });

    this.audio?.playBurst(pan, scale, style === 'crossette' || style === 'brocade');

    // Helper: Fibonacci 3D sphere directions projected onto 2D with z-depth brightness/size
    const fibSphere = (count, speed, opts) => {
      const goldenAngle = Math.PI * (3 - Math.sqrt(5));
      const rotX = Math.random() * Math.PI * 2;
      const rotY = Math.random() * Math.PI * 2;
      const cosX = Math.cos(rotX);
      const sinX = Math.sin(rotX);
      const cosY = Math.cos(rotY);
      const sinY = Math.sin(rotY);

      for (let i = 0; i < count; i++) {
        const y3 = 1 - (i / Math.max(1, count - 1)) * 2;
        const rad = Math.sqrt(Math.max(0, 1 - y3 * y3));
        const theta = goldenAngle * i;
        let x3 = Math.cos(theta) * rad;
        let z3 = Math.sin(theta) * rad;
        // 3D rotation
        const ty = y3 * cosX - z3 * sinX;
        const tz1 = y3 * sinX + z3 * cosX;
        const tx = x3 * cosY + tz1 * sinY;
        const tz = -x3 * sinY + tz1 * cosY;

        const depth = 0.72 + (tz + 1) * 0.24; // perspective scale 0.72 .. 1.20
        const jitter = 0.86 + Math.random() * 0.28;
        const spd = speed * scale * jitter;
        const color = typeof opts.color === 'function' ? opts.color(i, tz) : opts.color;
        // Start slightly offset along ray so opening frames radiate clean petals instead of a white blob
        const startOffset = 2.4 * scale;
        const px = x + tx * startOffset;
        const py = y + ty * startOffset;

        this._addParticle({
          x: px,
          y: py,
          vx: tx * spd,
          vy: ty * spd,
          drag: opts.drag,
          gravity: opts.gravity,
          life: 1,
          decay: opts.decayMin + Math.random() * opts.decayVar,
          size: opts.size * depth,
          color,
          trailColor: opts.trailColor || color,
          trailLen: opts.trailLen,
          hx: [x, px],
          hy: [y, py],
          strobe: opts.strobe || false,
          strobeRate: 0.25 + Math.random() * 0.45,
          glitter: opts.glitter || false,
          splitAt: opts.splitAt || 0,
          splitTheme: opts.splitTheme || null,
          glowScale: opts.glowScale || 3.8,
          depth,
        });
      }
    };

    if (style === 'brocade') {
      // Imperial Brocade Crown / Kamuro: lush drooping liquid-gold ribbons + silver diamond tips
      const n = mobile ? 104 : 175;
      fibSphere(n, 8.8, {
        drag: 0.968,
        gravity: 0.098,
        decayMin: 0.0076,
        decayVar: 0.0046,
        size: 2.35,
        color: (i) => (i % 7 === 0 ? '#fffbeb' : i % 2 === 0 ? '#ffd166' : '#f59e0b'),
        trailColor: '#f59e0b',
        trailLen: mobile ? 14 : 22,
        glitter: true,
        strobe: true,
        glowScale: 4.3,
      });
      // Delicate inner champagne pistil
      fibSphere(mobile ? 28 : 48, 3.8, {
        drag: 0.958,
        gravity: 0.05,
        decayMin: 0.016,
        decayVar: 0.008,
        size: 1.9,
        color: '#fde68a',
        trailColor: '#f59e0b',
        trailLen: 9,
        glowScale: 3.8,
      });
      return;
    }

    if (style === 'crossette') {
      // Multi-break Crossette: bright golden comet pods that burst mid-air into mini flowers!
      const pods = mobile ? 14 : 20;
      fibSphere(pods, 7.6, {
        drag: 0.968,
        gravity: 0.044,
        decayMin: 0.015,
        decayVar: 0.005,
        size: 3.1,
        color: theme.core,
        trailColor: theme.primary,
        trailLen: 15,
        splitAt: 0.56,
        splitTheme: theme,
        glowScale: 5.2,
      });
      fibSphere(mobile ? 24 : 38, 2.9, {
        drag: 0.955,
        gravity: 0.042,
        decayMin: 0.019,
        decayVar: 0.01,
        size: 1.75,
        color: theme.secondary,
        trailLen: 7,
        strobe: true,
        glowScale: 3.6,
      });
      return;
    }

    if (style === 'saturn') {
      // 3D Tilted Saturn Equatorial Ring + Vivid Core
      const ringN = mobile ? 48 : 76;
      const tilt = (Math.random() - 0.5) * 0.9;
      const squash = 0.32 + Math.random() * 0.24;
      const cosT = Math.cos(tilt);
      const sinT = Math.sin(tilt);
      const spd = 8.4 * scale;
      for (let i = 0; i < ringN; i++) {
        const a = (Math.PI * 2 * i) / ringN;
        const rx = Math.cos(a) * spd;
        const ry = Math.sin(a) * spd * squash;
        const vx = rx * cosT - ry * sinT;
        const vy = rx * sinT + ry * cosT;
        this._addParticle({
          x: x + vx * 0.4,
          y: y + vy * 0.4,
          vx,
          vy,
          drag: 0.965,
          gravity: 0.038,
          life: 1,
          decay: 0.0115 + Math.random() * 0.005,
          size: 2.35,
          color: i % 2 === 0 ? '#ffd166' : '#fffbeb',
          trailColor: '#f59e0b',
          trailLen: 14,
          hx: [x],
          hy: [y],
          strobe: i % 3 === 0,
          strobeRate: 0.35,
          glowScale: 4.2,
          depth: 1,
        });
      }
      fibSphere(mobile ? 48 : 82, 4.5, {
        drag: 0.96,
        gravity: 0.048,
        decayMin: 0.0125,
        decayVar: 0.007,
        size: 2.05,
        color: (i) => (i % 3 === 0 ? theme.core : theme.primary),
        trailColor: theme.secondary,
        trailLen: 11,
        glowScale: 4.0,
      });
      return;
    }

    if (style === 'palm') {
      // Golden Palm Tree: blazing thick arching fronds shedding continuous sparks
      const fronds = mobile ? 10 : 14;
      for (let i = 0; i < fronds; i++) {
        const angle = -Math.PI * 0.95 + (Math.PI * 0.9 * i) / (fronds - 1) + (Math.random() - 0.5) * 0.14;
        const spd = (7.0 + Math.random() * 2.5) * scale;
        this._addParticle({
          x,
          y,
          vx: Math.cos(angle) * spd,
          vy: Math.sin(angle) * spd - 0.9,
          drag: 0.967,
          gravity: 0.098,
          life: 1,
          decay: 0.01 + Math.random() * 0.004,
          size: 3.3,
          color: '#fffbeb',
          trailColor: '#fbbf24',
          trailLen: mobile ? 16 : 22,
          hx: [x],
          hy: [y],
          shedSparks: true,
          glowScale: 5.0,
          depth: 1.1,
        });
      }
      fibSphere(mobile ? 38 : 64, 5.1, {
        drag: 0.962,
        gravity: 0.056,
        decayMin: 0.0135,
        decayVar: 0.008,
        size: 1.95,
        color: theme.primary,
        trailColor: theme.secondary,
        trailLen: 10,
        strobe: true,
        glowScale: 3.9,
      });
      return;
    }

    if (style === 'willow_glitter') {
      // Platinum & Aurora Willow Cascade: long weeping silver-cyan-gold trails that twinkle
      const n = mobile ? 88 : 145;
      fibSphere(n, 7.9, {
        drag: 0.971,
        gravity: 0.098,
        decayMin: 0.0075,
        decayVar: 0.0045,
        size: 2.15,
        color: (i) => (i % 3 === 0 ? '#ffffff' : i % 3 === 1 ? theme.primary : '#fde68a'),
        trailColor: theme.secondary,
        trailLen: mobile ? 15 : 22,
        glitter: true,
        strobe: true,
        glowScale: 4.1,
      });
      return;
    }

    // Default: Dual-Pistil 3D Peony / Chrysanthemum
    const outerN = mobile ? 98 : 165;
    fibSphere(outerN, 8.5, {
      drag: 0.965,
      gravity: 0.058,
      decayMin: 0.0102,
      decayVar: 0.0062,
      size: 2.3,
      color: (i) => (i % 6 === 0 ? theme.core : i % 2 === 0 ? theme.primary : theme.secondary),
      trailColor: theme.primary,
      trailLen: mobile ? 13 : 19,
      strobe: true,
      glowScale: 4.1,
    });
    const innerTheme = SHOW_THEMES[(SHOW_THEMES.indexOf(theme) + 2) % SHOW_THEMES.length];
    fibSphere(mobile ? 38 : 66, 4.1, {
      drag: 0.958,
      gravity: 0.046,
      decayMin: 0.0135,
      decayVar: 0.007,
      size: 1.95,
      color: innerTheme.core,
      trailColor: innerTheme.primary,
      trailLen: 10,
      glowScale: 3.9,
    });
  }

  _spawnSubBurst(p) {
    const n = this.w < 640 ? 12 : 18;
    const theme = p.splitTheme || SHOW_THEMES[0];
    for (let i = 0; i < n; i++) {
      const a = (Math.PI * 2 * i) / n + Math.random() * 0.2;
      const spd = 1.9 + Math.random() * 2.1;
      this._addParticle({
        x: p.x,
        y: p.y,
        vx: Math.cos(a) * spd,
        vy: Math.sin(a) * spd,
        drag: 0.945,
        gravity: 0.055,
        life: 0.95,
        decay: 0.022 + Math.random() * 0.012,
        size: 1.9,
        color: i % 2 === 0 ? '#ffffff' : theme.primary,
        trailColor: theme.secondary,
        trailLen: 6,
        hx: [p.x],
        hy: [p.y],
        strobe: true,
        strobeRate: 0.5,
        glowScale: 4.8,
        depth: 0.95,
      });
    }
    this.flashes.push({
      x: p.x,
      y: p.y,
      radius: 56,
      color: theme.glow,
      core: '#ffffff',
      life: 0.8,
      decay: 0.14,
      starSize: 18,
    });
  }

  // Launch a single quick luxury salvo (for "补发烟花" button)
  launchExtraSalvo() {
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return;
    this.mount();
    this.stopAt = Math.max(this.stopAt, performance.now() + 6200);
    this._ensureLoop();
    const styles = ['brocade', 'crossette', 'saturn', 'palm', 'peony3d'];
    const s1 = styles[Math.floor(Math.random() * styles.length)];
    const s2 = styles[(Math.floor(Math.random() * styles.length) + 1) % styles.length];
    this.launchShell({ xRatio: 0.22 + Math.random() * 0.12, yRatio: 0.18 + Math.random() * 0.14, style: s1, scale: 1.08 });
    this.schedule(180, () => this.launchShell({ xRatio: 0.66 + Math.random() * 0.14, yRatio: 0.16 + Math.random() * 0.14, style: s2, scale: 1.08 }));
    this.schedule(360, () => this.launchShell({ xRatio: 0.44 + Math.random() * 0.12, yRatio: 0.14 + Math.random() * 0.1, style: 'brocade', themeIdx: 0, scale: 1.18 }));
  }

  // Full choreographed Gala Show (~15.5s of waves + smooth gold rain fadeout)
  startShow({ onDone = null } = {}) {
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
      onDone?.();
      return;
    }
    this.onDone = onDone;
    this.clearScheduled();
    this.mount();
    this.stopAt = performance.now() + 14800;
    this._ensureLoop();

    // Wave 1 (0.0s): Grand Opening 5-Shell Symmetrical Fan Volley + Side Framing Peonies
    const opening = [
      { d: 0, x: 0.14, y: 0.34, lx: 0.32, style: 'peony3d', t: 1, sc: 1.08 },
      { d: 90, x: 0.28, y: 0.20, lx: 0.40, style: 'brocade', t: 0, sc: 1.15 },
      { d: 180, x: 0.50, y: 0.14, lx: 0.50, style: 'brocade', t: 0, sc: 1.28 },
      { d: 270, x: 0.72, y: 0.20, lx: 0.60, style: 'brocade', t: 0, sc: 1.15 },
      { d: 360, x: 0.86, y: 0.34, lx: 0.68, style: 'peony3d', t: 2, sc: 1.08 },
    ];
    for (const s of opening) {
      this.schedule(s.d, () => this.launchShell({
        xRatio: s.x, yRatio: s.y, launchXRatio: s.lx, style: s.style, themeIdx: s.t, scale: s.sc,
      }));
    }

    // Wave 2 (2.2s): Twin Framing Crossettes (left & right around Hero "2027")
    this.schedule(2200, () => this.launchShell({ xRatio: 0.20, yRatio: 0.22, style: 'crossette', themeIdx: 3, scale: 1.12 }));
    this.schedule(2420, () => this.launchShell({ xRatio: 0.80, yRatio: 0.22, style: 'crossette', themeIdx: 2, scale: 1.12 }));
    this.schedule(2750, () => this.launchShell({ xRatio: 0.50, yRatio: 0.16, style: 'saturn', themeIdx: 1, scale: 1.16 }));

    // Wave 3 (4.5s): Golden Palm + Sapphire Willow Cascade
    this.schedule(4500, () => this.launchShell({ xRatio: 0.26, yRatio: 0.20, style: 'palm', themeIdx: 0, scale: 1.15 }));
    this.schedule(4760, () => this.launchShell({ xRatio: 0.74, yRatio: 0.20, style: 'palm', themeIdx: 5, scale: 1.15 }));
    this.schedule(5200, () => this.launchShell({ xRatio: 0.14, yRatio: 0.30, style: 'willow_glitter', themeIdx: 2, scale: 1.0 }));
    this.schedule(5350, () => this.launchShell({ xRatio: 0.86, yRatio: 0.30, style: 'willow_glitter', themeIdx: 4, scale: 1.0 }));

    // Wave 4 (7.0s): Jewel-Tone Peony & Crossette Crown
    this.schedule(7000, () => this.launchShell({ xRatio: 0.22, yRatio: 0.18, style: 'peony3d', themeIdx: 4, scale: 1.14 }));
    this.schedule(7250, () => this.launchShell({ xRatio: 0.78, yRatio: 0.18, style: 'peony3d', themeIdx: 1, scale: 1.14 }));
    this.schedule(7600, () => this.launchShell({ xRatio: 0.50, yRatio: 0.15, style: 'crossette', themeIdx: 0, scale: 1.22 }));

    // Wave 5 (9.8s): Rapid Grand Finale Sweeping Crescendo + Imperial Gold Kamuro Sky
    const finale = [
      { d: 9800, x: 0.14, y: 0.28, style: 'peony3d', t: 1, sc: 1.05 },
      { d: 9980, x: 0.28, y: 0.21, style: 'saturn', t: 3, sc: 1.08 },
      { d: 10160, x: 0.72, y: 0.21, style: 'saturn', t: 2, sc: 1.08 },
      { d: 10340, x: 0.86, y: 0.28, style: 'peony3d', t: 4, sc: 1.05 },
      { d: 10850, x: 0.24, y: 0.17, style: 'brocade', t: 0, sc: 1.25 },
      { d: 11020, x: 0.76, y: 0.17, style: 'brocade', t: 0, sc: 1.25 },
      { d: 11220, x: 0.50, y: 0.14, style: 'brocade', t: 0, sc: 1.36 },
    ];
    for (const s of finale) {
      this.schedule(s.d, () => this.launchShell({
        xRatio: s.x, yRatio: s.y, style: s.style, themeIdx: s.t, scale: s.sc,
      }));
    }
  }

  _ensureLoop() {
    if (this.running) return;
    this.running = true;
    this.lastFrameMs = performance.now();

    const frame = (now) => {
      if (!this.ctx || !this.running) return;
      const dt = Math.min(2.0, Math.max(0.4, (now - this.lastFrameMs) / 16.667));
      this.lastFrameMs = now;
      this.wind = Math.sin(now * 0.00055) * 0.022;

      const ctx = this.ctx;
      // Clean full clear every frame -> razor-sharp trails, zero muddy gray ghosting!
      ctx.clearRect(0, 0, this.w, this.h);
      ctx.globalCompositeOperation = 'lighter';

      // 1. Subtle floating champagne stardust embers
      const emberFade = now > this.stopAt ? Math.max(0, 1 - (now - this.stopAt) / 2600) : 1;
      if (emberFade > 0.01) {
        for (const e of this.embers) {
          e.x += e.vx * dt + this.wind * 2.2;
          e.y += e.vy * dt;
          e.phase += 0.04 * dt;
          if (e.y < -12) { e.y = this.h + 10; e.x = Math.random() * this.w; }
          if (e.x < -12) e.x = this.w + 10;
          if (e.x > this.w + 12) e.x = -10;
          const tw = 0.25 + 0.55 * (0.5 + 0.5 * Math.sin(e.phase));
          ctx.globalAlpha = tw * 0.62 * emberFade;
          const spr = this.getGlowSprite(e.color);
          const sz = e.r * 6.5;
          ctx.drawImage(spr, e.x - sz / 2, e.y - sz / 2, sz, sz);
        }
      }

      // 2. Soft atmospheric sky illumination flashes (organic bloom only)
      for (let i = this.flashes.length - 1; i >= 0; i--) {
        const f = this.flashes[i];
        f.life -= f.decay * dt;
        if (f.life <= 0) {
          this.flashes.splice(i, 1);
          continue;
        }
        const alpha = f.life * f.life;
        ctx.globalAlpha = alpha * 0.24;
        const grad = ctx.createRadialGradient(f.x, f.y, 0, f.x, f.y, f.radius);
        grad.addColorStop(0, f.core);
        grad.addColorStop(0.32, f.color);
        grad.addColorStop(1, 'rgba(0,0,0,0)');
        ctx.fillStyle = grad;
        ctx.beginPath();
        ctx.arc(f.x, f.y, f.radius, 0, Math.PI * 2);
        ctx.fill();
      }

      // 3. Ascending mortar shells with lush sparkling amber comet plume
      for (let i = this.rockets.length - 1; i >= 0; i--) {
        const r = this.rockets[i];
        r.age += dt;
        r.x += (r.vx + Math.sin(r.age * 0.45 + r.wobblePhase) * 0.34) * dt;
        r.y += r.vy * dt;
        r.vy += r.gravity * dt;
        r.hx.push(r.x);
        r.hy.push(r.y);
        if (r.hx.length > 10) { r.hx.shift(); r.hy.shift(); }

        // Soft glowing short comet tail (not a stiff full-screen stick)
        ctx.lineCap = 'round';
        for (let k = 1; k < r.hx.length; k++) {
          const frac = k / r.hx.length;
          ctx.globalAlpha = frac * frac * 0.65;
          ctx.strokeStyle = frac > 0.72 ? '#fffbeb' : '#f59e0b';
          ctx.lineWidth = 0.6 + frac * 2.2;
          ctx.beginPath();
          ctx.moveTo(r.hx[k - 1], r.hy[k - 1]);
          ctx.lineTo(r.hx[k], r.hy[k]);
          ctx.stroke();
        }

        // Rich ember fountain sparks streaming behind the rising shell
        for (let s = 0; s < 2; s++) {
          if (Math.random() < 0.78) {
            this._addParticle({
              x: r.x + (Math.random() - 0.5) * 3,
              y: r.y + (Math.random() - 0.5) * 3,
              vx: (Math.random() - 0.5) * 1.6 - r.vx * 0.12,
              vy: 0.6 + Math.random() * 1.8,
              drag: 0.91,
              gravity: 0.095,
              life: 0.55 + Math.random() * 0.2,
              decay: 0.042,
              size: 1.15 + Math.random() * 0.6,
              color: s === 0 ? '#fde68a' : '#f59e0b',
              trailColor: '#d97706',
              trailLen: 3,
              hx: [r.x],
              hy: [r.y],
              strobe: true,
              strobeRate: 0.4,
              glowScale: 2.8,
              depth: 0.8,
            });
          }
        }

        // Glowing shell head
        ctx.globalAlpha = 0.92;
        const spr = this.getGlowSprite('#ffd166');
        ctx.drawImage(spr, r.x - 10, r.y - 10, 20, 20);

        if (r.age >= r.fuse || r.vy >= -0.4) {
          this.detonate(r);
          this.rockets.splice(i, 1);
        }
      }

      // 5. Burst stars: silky tapered luminous ribbons + HDR glow sprites + secondary splits
      for (let i = this.particles.length - 1; i >= 0; i--) {
        const p = this.particles[i];
        const dragPow = Math.pow(p.drag, dt);
        p.vx = p.vx * dragPow + this.wind * dt;
        p.vy = p.vy * dragPow + p.gravity * dt;
        p.x += p.vx * dt;
        p.y += p.vy * dt;
        p.life -= p.decay * dt;

        // Secondary Crossette mid-air split!
        if (p.splitAt > 0 && p.life <= p.splitAt) {
          p.splitAt = 0;
          this._spawnSubBurst(p);
          this.particles.splice(i, 1);
          continue;
        }

        // Golden palm frond continuous spark shedding
        if (p.shedSparks && p.life > 0.25 && Math.random() < 0.45) {
          this._addParticle({
            x: p.x,
            y: p.y,
            vx: p.vx * 0.25 + (Math.random() - 0.5) * 1.4,
            vy: p.vy * 0.25 + (Math.random() - 0.5) * 1.1,
            drag: 0.92,
            gravity: 0.08,
            life: 0.55,
            decay: 0.036,
            size: 1.3,
            color: '#fde68a',
            trailColor: '#f59e0b',
            trailLen: 3,
            hx: [p.x],
            hy: [p.y],
            strobe: true,
            strobeRate: 0.55,
            glowScale: 3.6,
            depth: 0.85,
          });
        }

        if (p.life <= 0) {
          this.particles.splice(i, 1);
          continue;
        }

        p.hx.push(p.x);
        p.hy.push(p.y);
        if (p.hx.length > p.trailLen) {
          p.hx.shift();
          p.hy.shift();
        }

        // Shimmer / strobe twinkle near second half of life
        let twinkle = 1;
        if (p.strobe && p.life < 0.65) {
          if (Math.random() < p.strobeRate) twinkle = 0.16;
          else if (p.glitter && Math.random() < 0.35) twinkle = 1.35;
        }

        const alpha = Math.min(1, Math.pow(p.life, 0.78) * twinkle);
        if (alpha <= 0.02) continue;

        // Draw multi-segment tapered luminous ribbon trail
        const hLen = p.hx.length;
        if (hLen > 1) {
          ctx.lineCap = 'round';
          for (let k = 1; k < hLen; k++) {
            const frac = k / hLen;
            ctx.globalAlpha = alpha * frac * frac * 0.72;
            ctx.strokeStyle = frac > 0.78 ? p.color : p.trailColor;
            ctx.lineWidth = Math.max(0.45, p.size * frac * 0.92);
            ctx.beginPath();
            ctx.moveTo(p.hx[k - 1], p.hy[k - 1]);
            ctx.lineTo(p.hx[k], p.hy[k]);
            ctx.stroke();
          }
        }

        // Draw HDR pre-rendered bloom sprite at particle head
        const sprColor = (p.glitter && twinkle > 1.1) ? '#ffffff' : p.color;
        const spr = this.getGlowSprite(sprColor);
        const sz = p.size * p.glowScale * (0.55 + p.life * 0.45);
        ctx.globalAlpha = Math.min(1, alpha * 0.95);
        ctx.drawImage(spr, p.x - sz / 2, p.y - sz / 2, sz, sz);
      }

      ctx.globalAlpha = 1;
      ctx.globalCompositeOperation = 'source-over';

      const doneSpawning = now >= this.stopAt && this.rockets.length === 0;
      const doneParticles = this.particles.length === 0 && this.flashes.length === 0 && this.rings.length === 0;
      if (doneSpawning && doneParticles) {
        const cb = this.onDone;
        this.onDone = null;
        this.unmount();
        cb?.();
        return;
      }
      this.rafId = requestAnimationFrame(frame);
    };
    this.rafId = requestAnimationFrame(frame);
  }
}

// ---------------------------------------------------------------------------
// UI Integration: Statusbar Pill + Mobile Entry + Luxury Countdown + Hero Stage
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

  const targetYear = initial.active
    ? initial.targetYear
    : (new Date(Date.now() + CST_OFFSET_MS).getUTCFullYear() + 1);
  const hideKey = `ck_ny_hidden_${targetYear}`;
  const firedKey = `ck_ny_fired_${targetYear}`;

  try {
    if (!demoQuery && sessionStorage.getItem(hideKey) === '1') return;
  } catch {}

  const audio = new NewYearAudio();
  const fireworks = new CinemaFireworks(audio);

  let simDeadlineMs = 0;
  let lastPhase = initial.phase;
  let backdropEl = null;
  let countdownEl = null;
  let heroEl = null;
  let dockEl = null;
  let popoverEl = null;
  let autoDismissTimer = 0;
  let lastHudSec = -1;

  const isCompactViewport = () => window.innerWidth <= 720;

  function ensureBackdrop() {
    if (backdropEl) {
      backdropEl.classList.remove('ny-fade-out');
      return backdropEl;
    }
    const el = document.createElement('div');
    el.className = 'ny-backdrop';
    el.setAttribute('aria-hidden', 'true');
    document.body.appendChild(el);
    // Force layout for silky opacity transition
    void el.offsetWidth;
    el.classList.add('ny-in');
    backdropEl = el;
    return el;
  }

  function removeBackdrop() {
    if (!backdropEl) return;
    const el = backdropEl;
    backdropEl = null;
    el.classList.add('ny-fade-out');
    el.classList.remove('ny-in');
    setTimeout(() => el.remove(), 550);
  }

  function dismissCelebration() {
    if (autoDismissTimer) { clearTimeout(autoDismissTimer); autoDismissTimer = 0; }
    simDeadlineMs = 0;
    lastHudSec = -1;
    if (countdownEl) { countdownEl.remove(); countdownEl = null; }
    if (heroEl) {
      const h = heroEl;
      heroEl = null;
      h.classList.add('ny-stage-out');
      setTimeout(() => h.remove(), 480);
    }
    if (dockEl) {
      const d = dockEl;
      dockEl = null;
      d.classList.add('ny-dock-out');
      setTimeout(() => d.remove(), 360);
    }
    fireworks.unmount();
    removeBackdrop();
  }

  function showLuxuryHero(year) {
    if (countdownEl) { countdownEl.remove(); countdownEl = null; }
    if (heroEl) heroEl.remove();
    if (dockEl) dockEl.remove();

    ensureBackdrop();

    const stage = document.createElement('div');
    stage.className = 'ny-hero-stage';
    stage.setAttribute('role', 'status');
    stage.setAttribute('aria-live', 'polite');

    const cnChars = ['元', '旦', '快', '乐']
      .map((ch, i) => `<span class="ny-cn-char" style="--i:${i}">${ch}</span>`)
      .join('');

    stage.innerHTML = `
      <div class="ny-hero-aura" aria-hidden="true">
        <svg class="ny-orbital-svg" viewBox="0 0 420 420" fill="none">
          <defs>
            <linearGradient id="nyRingGrad" x1="0%" y1="0%" x2="100%" y2="100%">
              <stop offset="0%" stop-color="#fffbeb" stop-opacity="0.85"/>
              <stop offset="45%" stop-color="#fbbf24" stop-opacity="0.22"/>
              <stop offset="100%" stop-color="#f43f5e" stop-opacity="0.65"/>
            </linearGradient>
          </defs>
          <circle cx="210" cy="210" r="176" stroke="url(#nyRingGrad)" stroke-width="1" stroke-dasharray="3 9"/>
          <circle cx="210" cy="210" r="142" stroke="url(#nyRingGrad)" stroke-width="0.75" opacity="0.55"/>
        </svg>
        <div class="ny-light-sweep"></div>
      </div>

      <div class="ny-hero-card">
        <div class="ny-eyebrow">
          <span class="ny-rule"></span>
          <span class="ny-eyebrow-txt">HAPPY NEW YEAR</span>
          <span class="ny-rule"></span>
        </div>

        <div class="ny-year-wrap">
          <span class="ny-year-num" data-year="${year}">${year}</span>
        </div>

        <h2 class="ny-cn-title">${cnChars}</h2>

        <div class="ny-wish-pill">
          <span class="ny-wish-dot"></span>
          <span>愿 ${year} 每一次编译 0 Error · 每一次烧录一把过</span>
        </div>
      </div>
    `;
    document.body.appendChild(stage);
    heroEl = stage;

    // Sleek floating interactive glass control dock at bottom
    const dock = document.createElement('div');
    dock.className = 'ny-dock';
    dock.innerHTML = `
      <button type="button" class="ny-dock-btn ny-dock-gold" id="nyDockReplay">🎆 再放一轮</button>
      <button type="button" class="ny-dock-btn" id="nyDockBurst">✨ 补发烟花</button>
      <button type="button" class="ny-dock-btn" id="nyDockSound" aria-pressed="${audio.enabled ? 'true' : 'false'}">${audio.enabled ? '🔊 音效开' : '🔇 静音'}</button>
      <button type="button" class="ny-dock-btn ny-dock-close" id="nyDockClose" title="收起特效 (Esc)">收起 ✕</button>
    `;
    dock.onclick = (ev) => ev.stopPropagation();
    dock.querySelector('#nyDockReplay').onclick = () => {
      audio.unlock();
      triggerNewYearShow(year, { markFired: false, userGesture: true });
    };
    dock.querySelector('#nyDockBurst').onclick = () => {
      audio.unlock();
      fireworks.launchExtraSalvo();
      scheduleAutoDismiss();
    };
    dock.querySelector('#nyDockSound').onclick = (ev) => {
      audio.enabled = !audio.enabled;
      if (audio.enabled) audio.unlock();
      const btn = ev.currentTarget;
      btn.textContent = audio.enabled ? '🔊 音效开' : '🔇 静音';
      btn.setAttribute('aria-pressed', audio.enabled ? 'true' : 'false');
    };
    dock.querySelector('#nyDockClose').onclick = dismissCelebration;
    document.body.appendChild(dock);
    dockEl = dock;
  }

  function scheduleAutoDismiss(ms = 18500) {
    if (autoDismissTimer) clearTimeout(autoDismissTimer);
    autoDismissTimer = setTimeout(() => {
      dismissCelebration();
    }, ms);
  }

  function triggerNewYearShow(year, { markFired = false, userGesture = false } = {}) {
    if (userGesture) audio.unlock();
    if (markFired) {
      try { localStorage.setItem(firedKey, '1'); } catch {}
    }
    showLuxuryHero(year);
    audio.playMidnightChime();
    fireworks.startShow({
      onDone: () => {
        // After all golden rain settles, gently dissolve stage a moment later
        scheduleAutoDismiss(2400);
      },
    });
    // Safety fallback auto-dismiss
    scheduleAutoDismiss(20000);
  }

  function updateFinalCountdownHud(secLeft, year) {
    if (secLeft <= 0 || secLeft > 10) {
      if (countdownEl) {
        countdownEl.remove();
        countdownEl = null;
        lastHudSec = -1;
        if (!heroEl) removeBackdrop();
      }
      return;
    }

    ensureBackdrop();
    if (!countdownEl) {
      const el = document.createElement('div');
      el.className = 'ny-cd-stage';
      el.setAttribute('aria-hidden', 'true');
      el.innerHTML = `
        <div class="ny-cd-ring-wrap">
          <svg class="ny-cd-svg" viewBox="0 0 180 180">
            <circle class="ny-cd-track" cx="90" cy="90" r="80"/>
            <circle class="ny-cd-arc" cx="90" cy="90" r="80"/>
          </svg>
          <div class="ny-cd-pulse"></div>
          <div class="ny-cd-num"></div>
        </div>
        <div class="ny-cd-sub">倒数迎接 ${year} 元旦 · 北京时间</div>
      `;
      document.body.appendChild(el);
      countdownEl = el;
    }

    if (lastHudSec !== secLeft) {
      lastHudSec = secLeft;
      audio.playTick(secLeft <= 3);
      const numEl = countdownEl.querySelector('.ny-cd-num');
      const pulseEl = countdownEl.querySelector('.ny-cd-pulse');
      const arcEl = countdownEl.querySelector('.ny-cd-arc');
      if (numEl) {
        numEl.textContent = String(secLeft);
        numEl.classList.remove('ny-cd-pop');
        void numEl.offsetWidth;
        numEl.classList.add('ny-cd-pop');
      }
      if (pulseEl) {
        pulseEl.classList.remove('ny-cd-wave');
        void pulseEl.offsetWidth;
        pulseEl.classList.add('ny-cd-wave');
      }
      if (arcEl) {
        const circumference = 2 * Math.PI * 80;
        const progress = Math.max(0, Math.min(1, secLeft / 10));
        arcEl.style.strokeDasharray = String(circumference);
        arcEl.style.strokeDashoffset = String(circumference * (1 - progress));
      }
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
        <strong>🎆 ${targetYear} 元旦盛典</strong>
        <button type="button" class="ny-pop-x" aria-label="关闭">×</button>
      </div>
      <div class="ny-pop-time" id="nyPopClock">--:--:--</div>
      <div class="ny-pop-sub">北京时间 ${targetYear}-01-01 00:00:00 自动开启烟花盛典</div>
      <div class="ny-pop-actions">
        <button type="button" class="ny-pop-btn ny-pop-pri" id="nyPreviewFireBtn">🎆 预览烟花盛典</button>
        <button type="button" class="ny-pop-btn" id="nySim5sBtn">⏱ 模拟 5 秒倒数</button>
      </div>
      <button type="button" class="ny-pop-hide" id="nyHidePillBtn">本次会话隐藏倒计时</button>
    `;
    pop.onclick = (ev) => ev.stopPropagation();
    pop.querySelector('.ny-pop-x').onclick = closePopover;
    pop.querySelector('#nyPreviewFireBtn').onclick = () => {
      closePopover();
      triggerNewYearShow(targetYear, { markFired: false, userGesture: true });
    };
    pop.querySelector('#nySim5sBtn').onclick = () => {
      closePopover();
      audio.unlock();
      simDeadlineMs = Date.now() + 5200;
      tick();
    };
    pop.querySelector('#nyHidePillBtn').onclick = () => {
      closePopover();
      dismissCelebration();
      pill.classList.add('hidden');
      if (mobileRow) mobileRow.classList.add('hidden');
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
      triggerNewYearShow(snap.targetYear, { markFired: false, userGesture: true });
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
      pill.title = `${snap.targetYear} 元旦快乐！点击再看一场烟花盛典`;
      updateFinalCountdownHud(0, snap.targetYear);

      // Auto-fire immediately on midnight transition OR once on first Jan 1-3 visit
      let alreadyFired = false;
      try { alreadyFired = localStorage.getItem(firedKey) === '1'; } catch {}
      if (lastPhase === 'countdown' || !alreadyFired) {
        triggerNewYearShow(snap.targetYear, { markFired: true, userGesture: false });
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
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && (heroEl || countdownEl || popoverEl)) {
      closePopover();
      dismissCelebration();
    }
  });
  window.addEventListener('resize', () => tick());
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) tick();
  });

  tick();
  setInterval(tick, 200);
}

if (typeof document !== 'undefined') {
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', initNewYearUI);
  } else {
    initNewYearUI();
  }
}
