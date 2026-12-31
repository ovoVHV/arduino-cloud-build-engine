// Non-intrusive New Year countdown pill + cinema-grade 3D physics Canvas fireworks
// + frameless luxury "2027 元旦快乐" Hero stage + studio Web Audio SFX (stereo sky reverb).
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
// Studio Procedural Web Audio API SFX Engine
// Features:
//  - Synthesized 2.3s stereo outdoor night-sky Convolver Reverb
//  - Master DynamicsCompressor + soft-saturation waveshaper (punchy, zero clipping)
//  - Mortar tube kick + airy rocket whoosh / subtle whistle
//  - Style-aware pyrotechnic detonations (chest sub-boom, transient crack,
//    rolling sky thunder, brocade golden sizzle rain, synced Crossette crackle pops)
//  - Resonant countdown heartbeat tick & orchestral champagne midnight bell fanfare
// ---------------------------------------------------------------------------
class NewYearAudio {
  constructor() {
    this.ctx = null;
    this.master = null;
    this.dryBus = null;
    this.wetBus = null;
    this.reverb = null;
    this.noiseBuf = null;
    this.softCurve = null;
    this.enabled = true;
    this.lastCrackleMs = 0;
  }

  ensure() {
    if (!this.enabled || typeof window === 'undefined') return null;
    const Ctx = window.AudioContext || window.webkitAudioContext;
    if (!Ctx) return null;
    try {
      if (!this.ctx) {
        const ctx = new Ctx();
        this.ctx = ctx;

        // Master bus with gentle cinema compressor so 7-shell finales hit warm & clean
        const comp = ctx.createDynamicsCompressor();
        comp.threshold.value = -14;
        comp.knee.value = 18;
        comp.ratio.value = 4.5;
        comp.attack.value = 0.004;
        comp.release.value = 0.22;

        const master = ctx.createGain();
        master.gain.value = 0.72;
        comp.connect(master).connect(ctx.destination);
        this.master = comp;

        // Dry & stereo outdoor night-sky reverb send buses
        this.dryBus = ctx.createGain();
        this.dryBus.gain.value = 0.88;
        this.dryBus.connect(comp);

        this.wetBus = ctx.createGain();
        this.wetBus.gain.value = 0.42;

        const revFilter = ctx.createBiquadFilter();
        revFilter.type = 'lowpass';
        revFilter.frequency.value = 2600;

        this.reverb = ctx.createConvolver();
        this.reverb.buffer = this._buildSkyImpulse(ctx, 2.35);
        this.wetBus.connect(this.reverb).connect(revFilter).connect(comp);

        // Shared 1.8s white/pink hybrid noise buffer
        const sr = ctx.sampleRate;
        const nLen = Math.floor(sr * 1.8);
        const buf = ctx.createBuffer(1, nLen, sr);
        const ch = buf.getChannelData(0);
        for (let i = 0; i < nLen; i++) ch[i] = Math.random() * 2 - 1;
        this.noiseBuf = buf;

        // Warm analog soft-clipping curve for sub-bass detonation weight
        const curve = new Float32Array(256);
        for (let i = 0; i < 256; i++) {
          const x = (i * 2) / 255 - 1;
          curve[i] = Math.tanh(x * 2.1);
        }
        this.softCurve = curve;
      }
      if (this.ctx.state === 'suspended') {
        this.ctx.resume().catch(() => {});
      }
      return this.ctx.state === 'running' ? this.ctx : null;
    } catch {
      return null;
    }
  }

  _buildSkyImpulse(ctx, durationSec) {
    const sr = ctx.sampleRate;
    const len = Math.floor(sr * durationSec);
    const ir = ctx.createBuffer(2, len, sr);
    for (let ch = 0; ch < 2; ch++) {
      const data = ir.getChannelData(ch);
      let prev = 0;
      for (let i = 0; i < len; i++) {
        const t = i / len;
        // Pre-delay + rolling distant outdoor sky echo decay
        const env = t < 0.015 ? (t / 0.015) : Math.pow(1 - t, 2.65);
        const white = Math.random() * 2 - 1;
        // Gentle low-pass smoothing increases with tail time (air absorption)
        const smooth = 0.25 + t * 0.65;
        prev = prev * smooth + white * (1 - smooth);
        data[i] = prev * env * 0.65;
      }
    }
    return ir;
  }

  unlock() {
    if (!this.enabled) return;
    this.ensure();
  }

  // Resonant luxury countdown tick (warm heartbeat sub + rising crystal chime)
  playTick(secLeft = 5) {
    const ctx = this.ensure();
    if (!ctx) return;
    const t = ctx.currentTime;
    const urgent = secLeft <= 3;

    // 1. Deep heartbeat sub-pulse
    const sub = ctx.createOscillator();
    const subG = ctx.createGain();
    sub.type = 'sine';
    sub.frequency.setValueAtTime(urgent ? 86 : 68, t);
    sub.frequency.exponentialRampToValueAtTime(36, t + 0.16);
    subG.gain.setValueAtTime(0.0001, t);
    subG.gain.linearRampToValueAtTime(urgent ? 0.18 : 0.12, t + 0.008);
    subG.gain.exponentialRampToValueAtTime(0.0001, t + 0.2);
    this._send(ctx, sub, [subG], 0, 0.25);
    sub.start(t);
    sub.stop(t + 0.22);

    // 2. Crystalline harmonic clock tick (rises slightly on 3, 2, 1)
    const freqs = { 5: 587.33, 4: 659.25, 3: 783.99, 2: 880.0, 1: 1046.5 };
    const f = freqs[secLeft] || 523.25;
    const bell = ctx.createOscillator();
    const bell2 = ctx.createOscillator();
    const bg = ctx.createGain();
    bell.type = 'sine';
    bell2.type = 'triangle';
    bell.frequency.setValueAtTime(f, t);
    bell2.frequency.setValueAtTime(f * 2.005, t);
    const b2g = ctx.createGain();
    b2g.gain.value = 0.16;
    bg.gain.setValueAtTime(0.0001, t);
    bg.gain.linearRampToValueAtTime(urgent ? 0.11 : 0.075, t + 0.006);
    bg.gain.exponentialRampToValueAtTime(0.0001, t + 0.34);
    bell.connect(bg);
    bell2.connect(b2g).connect(bg);
    this._send(ctx, bg, [], 0, 0.55);
    bell.start(t);
    bell2.start(t);
    bell.stop(t + 0.36);
    bell2.stop(t + 0.36);
  }

  // Authentic mortar tube kick ("THOOMP") + rising rocket air whoosh (+ rare whistle)
  playLaunch(pan = 0, whistle = false) {
    const ctx = this.ensure();
    if (!ctx || !this.noiseBuf) return;
    const t = ctx.currentTime;

    // 1. Hollow mortar tube ignition thump
    const kick = ctx.createOscillator();
    const kg = ctx.createGain();
    kick.type = 'sine';
    kick.frequency.setValueAtTime(145 + Math.random() * 25, t);
    kick.frequency.exponentialRampToValueAtTime(48, t + 0.095);
    kg.gain.setValueAtTime(0.0001, t);
    kg.gain.linearRampToValueAtTime(0.085, t + 0.006);
    kg.gain.exponentialRampToValueAtTime(0.0001, t + 0.12);
    this._send(ctx, kick, [kg], pan, 0.25);
    kick.start(t);
    kick.stop(t + 0.14);

    // 2. Rising pressurized air whoosh
    const src = ctx.createBufferSource();
    src.buffer = this.noiseBuf;
    const bp = ctx.createBiquadFilter();
    bp.type = 'bandpass';
    bp.Q.value = 2.4;
    bp.frequency.setValueAtTime(380, t);
    bp.frequency.exponentialRampToValueAtTime(1750, t + 0.46);
    const ng = ctx.createGain();
    ng.gain.setValueAtTime(0.0001, t);
    ng.gain.linearRampToValueAtTime(0.042, t + 0.07);
    ng.gain.exponentialRampToValueAtTime(0.0001, t + 0.52);
    this._send(ctx, src, [bp, ng], pan, 0.4);
    src.start(t);
    src.stop(t + 0.55);

    // 3. Occasional subtle ascending pyrotechnic whistle
    if (whistle) {
      const wOsc = ctx.createOscillator();
      const wg = ctx.createGain();
      wOsc.type = 'sine';
      wOsc.frequency.setValueAtTime(920 + Math.random() * 220, t + 0.03);
      wOsc.frequency.exponentialRampToValueAtTime(2250 + Math.random() * 350, t + 0.44);
      wg.gain.setValueAtTime(0.0001, t + 0.03);
      wg.gain.linearRampToValueAtTime(0.018, t + 0.12);
      wg.gain.exponentialRampToValueAtTime(0.0001, t + 0.46);
      this._send(ctx, wOsc, [wg], pan, 0.65);
      wOsc.start(t + 0.03);
      wOsc.stop(t + 0.48);
    }
  }

  // Multi-layered pyrotechnic aerial detonation with style-specific acoustic tail
  playBurst(pan = 0, intensity = 1, style = 'peony3d') {
    const ctx = this.ensure();
    if (!ctx || !this.noiseBuf) return;
    const t = ctx.currentTime;
    const power = Math.min(1.35, Math.max(0.75, intensity));

    // Layer A: Sharp pyrotechnic crack transient (18ms gunpowder snap)
    const snap = ctx.createBufferSource();
    snap.buffer = this.noiseBuf;
    const snapBP = ctx.createBiquadFilter();
    snapBP.type = 'bandpass';
    snapBP.Q.value = 1.2;
    snapBP.frequency.setValueAtTime(1950 + Math.random() * 500, t);
    const snapG = ctx.createGain();
    snapG.gain.setValueAtTime(0.0001, t);
    snapG.gain.linearRampToValueAtTime(0.18 * power, t + 0.003);
    snapG.gain.exponentialRampToValueAtTime(0.0001, t + 0.048);
    this._send(ctx, snap, [snapBP, snapG], pan, 0.6);
    snap.start(t);
    snap.stop(t + 0.06);

    // Layer B: Warm saturated chest-thumping aerial bass boom
    const boom = ctx.createOscillator();
    const shaper = ctx.createWaveShaper();
    shaper.curve = this.softCurve;
    const boomLP = ctx.createBiquadFilter();
    boomLP.type = 'lowpass';
    boomLP.frequency.value = 220;
    const boomG = ctx.createGain();
    const baseHz = style === 'brocade' ? 118 : 132;
    boom.type = 'sine';
    boom.frequency.setValueAtTime(baseHz * (0.92 + Math.random() * 0.16), t);
    boom.frequency.exponentialRampToValueAtTime(42, t + 0.11);
    boom.frequency.exponentialRampToValueAtTime(24, t + 0.44);
    boomG.gain.setValueAtTime(0.0001, t);
    boomG.gain.linearRampToValueAtTime(0.26 * power, t + 0.01);
    boomG.gain.exponentialRampToValueAtTime(0.0001, t + 0.52);
    this._send(ctx, boom, [shaper, boomLP, boomG], pan, 0.45);
    boom.start(t);
    boom.stop(t + 0.55);

    // Layer C: Rolling outdoor thunder rumble tail
    const rumble = ctx.createBufferSource();
    rumble.buffer = this.noiseBuf;
    const rLP = ctx.createBiquadFilter();
    rLP.type = 'lowpass';
    rLP.frequency.setValueAtTime(1400, t);
    rLP.frequency.exponentialRampToValueAtTime(150, t + 0.92);
    const rG = ctx.createGain();
    rG.gain.setValueAtTime(0.0001, t);
    rG.gain.linearRampToValueAtTime(0.15 * power, t + 0.016);
    rG.gain.exponentialRampToValueAtTime(0.0001, t + 1.05);
    this._send(ctx, rumble, [rLP, rG], pan, 0.9);
    rumble.start(t);
    rumble.stop(t + 1.1);

    // Layer D: Style-specific shimmering golden rain / sparkling sizzle tail!
    if (style === 'brocade' || style === 'willow_glitter' || style === 'kamuro_spiral' || style === 'palm') {
      const sizzle = ctx.createBufferSource();
      sizzle.buffer = this.noiseBuf;
      const sHP = ctx.createBiquadFilter();
      sHP.type = 'bandpass';
      sHP.Q.value = 0.9;
      sHP.frequency.setValueAtTime(5800, t + 0.08);
      sHP.frequency.exponentialRampToValueAtTime(2900, t + 1.45);
      const sG = ctx.createGain();
      sG.gain.setValueAtTime(0.0001, t + 0.08);
      sG.gain.linearRampToValueAtTime(0.048 * power, t + 0.24);
      sG.gain.exponentialRampToValueAtTime(0.0001, t + 1.52);
      this._send(ctx, sizzle, [sHP, sG], pan, 0.75);
      sizzle.start(t + 0.08);
      sizzle.stop(t + 1.58);

      // Gentle sparkling gold-dust micro-crackles drifting down
      const sparks = style === 'brocade' ? 6 : 4;
      for (let i = 0; i < sparks; i++) {
        const delay = 0.35 + i * 0.14 + Math.random() * 0.12;
        this._scheduleCrackle(ctx, t + delay, pan + (Math.random() - 0.5) * 0.5, 0.032);
      }
    }
  }

  // Real-time frame-synced secondary pop for Crossette mid-air sub-bursts!
  playCracklePop(pan = 0) {
    const now = performance.now();
    // Rate-limit lightly so 20 simultaneous pods sound like lush crisp stereo popcorn
    if (now - this.lastCrackleMs < 24) return;
    this.lastCrackleMs = now;
    const ctx = this.ensure();
    if (!ctx || !this.noiseBuf) return;
    this._scheduleCrackle(ctx, ctx.currentTime, pan, 0.068);
  }

  _scheduleCrackle(ctx, startAt, pan, vol) {
    const src = ctx.createBufferSource();
    src.buffer = this.noiseBuf;
    const bp = ctx.createBiquadFilter();
    bp.type = 'bandpass';
    bp.Q.value = 1.8;
    bp.frequency.value = 2600 + Math.random() * 2800;
    const g = ctx.createGain();
    g.gain.setValueAtTime(0.0001, startAt);
    g.gain.linearRampToValueAtTime(vol, startAt + 0.004);
    g.gain.exponentialRampToValueAtTime(0.0001, startAt + 0.062);
    this._send(ctx, src, [bp, g], pan, 0.55);
    src.start(startAt);
    src.stop(startAt + 0.075);
  }

  // Orchestral midnight warmth swell + shimmering champagne crystal bell arpeggio
  playMidnightChime() {
    const ctx = this.ensure();
    if (!ctx) return;
    const t = ctx.currentTime;

    // 1. Warm cinematic C-major-9th velvet pad swell (C3 + G3 + D4)
    const padNotes = [130.81, 196.0, 293.66];
    for (const freq of padNotes) {
      const osc = ctx.createOscillator();
      const lp = ctx.createBiquadFilter();
      const g = ctx.createGain();
      osc.type = 'sawtooth';
      osc.frequency.setValueAtTime(freq, t);
      lp.type = 'lowpass';
      lp.frequency.setValueAtTime(240, t);
      lp.frequency.exponentialRampToValueAtTime(1100, t + 0.85);
      lp.frequency.exponentialRampToValueAtTime(320, t + 3.4);
      g.gain.setValueAtTime(0.0001, t);
      g.gain.linearRampToValueAtTime(0.036, t + 0.55);
      g.gain.exponentialRampToValueAtTime(0.0001, t + 3.6);
      this._send(ctx, osc, [lp, g], 0, 0.95);
      osc.start(t);
      osc.stop(t + 3.7);
    }

    // 2. Shimmering stereo champagne bell arpeggio (C5 G5 B5 D6 E6 G6 C7)
    const bells = [
      { f: 523.25, pan: -0.35 },
      { f: 783.99, pan: 0.25 },
      { f: 987.77, pan: -0.2 },
      { f: 1174.66, pan: 0.35 },
      { f: 1318.51, pan: -0.15 },
      { f: 1567.98, pan: 0.25 },
      { f: 2093.0, pan: 0 },
    ];
    bells.forEach(({ f, pan }, idx) => {
      const start = t + idx * 0.092;
      const osc1 = ctx.createOscillator();
      const osc2 = ctx.createOscillator();
      const osc3 = ctx.createOscillator();
      const g = ctx.createGain();
      const g2 = ctx.createGain();
      const g3 = ctx.createGain();
      osc1.type = 'sine';
      osc2.type = 'triangle';
      osc3.type = 'sine';
      osc1.frequency.setValueAtTime(f, start);
      // Slight realistic bronze-bell overtone inharmonicity
      osc2.frequency.setValueAtTime(f * 2.004, start);
      osc3.frequency.setValueAtTime(f * 3.012, start);
      g2.gain.value = 0.14;
      g3.gain.value = 0.045;
      const peak = 0.078 / (1 + idx * 0.12);
      g.gain.setValueAtTime(0.0001, start);
      g.gain.linearRampToValueAtTime(peak, start + 0.015);
      g.gain.exponentialRampToValueAtTime(0.0001, start + 2.75);
      osc1.connect(g);
      osc2.connect(g2).connect(g);
      osc3.connect(g3).connect(g);
      this._send(ctx, g, [], pan, 1.0);
      osc1.start(start);
      osc2.start(start);
      osc3.start(start);
      osc1.stop(start + 2.85);
      osc2.stop(start + 2.85);
      osc3.stop(start + 2.85);
    });
  }

  _send(ctx, source, chain, pan, wetAmount = 0.5) {
    let cur = source;
    for (const node of chain) {
      cur.connect(node);
      cur = node;
    }
    let out = cur;
    if (ctx.createStereoPanner) {
      const panner = ctx.createStereoPanner();
      panner.pan.value = Math.max(-0.88, Math.min(0.88, pan));
      cur.connect(panner);
      out = panner;
    }
    out.connect(this.dryBus);
    if (wetAmount > 0 && this.wetBus) {
      const send = ctx.createGain();
      send.gain.value = wetAmount;
      out.connect(send).connect(this.wetBus);
    }
  }
}

// ---------------------------------------------------------------------------
// Cinema-Grade 3D-Projected HDR Fireworks Engine (7 Master Hanabi Shell Types)
// ---------------------------------------------------------------------------
const SHOW_THEMES = [
  // 0: Imperial Champagne Gold & Ivory (Brocade Crown signature)
  { primary: '#ffd166', secondary: '#ff9f1c', morph: '#fde68a', core: '#fffbeb', glow: '#f59e0b', trail: '#f59e0b' },
  // 1: Royal Ruby Crimson -> Morphs to Rose Gold
  { primary: '#ff3b6b', secondary: '#ff85a1', morph: '#ffd166', core: '#fff0f3', glow: '#e11d48', trail: '#fbbf24' },
  // 2: Electric Sapphire & Cyan -> Morphs to Orchid Violet
  { primary: '#38bdf8', secondary: '#22d3ee', morph: '#c084fc', core: '#f0f9ff', glow: '#0284c7', trail: '#7dd3fc' },
  // 3: Imperial Orchid Violet -> Morphs to Champagne Gold
  { primary: '#c084fc', secondary: '#f472b6', morph: '#fde68a', core: '#fdf4ff', glow: '#9333ea', trail: '#f472b6' },
  // 4: Emerald Jade -> Morphs to Liquid Gold
  { primary: '#34d399', secondary: '#2dd4bf', morph: '#fcd34d', core: '#ecfdf5', glow: '#059669', trail: '#5eead4' },
  // 5: Sunset Coral -> Morphs to Molten Amber
  { primary: '#fb7185', secondary: '#fbbf24', morph: '#fffbeb', core: '#fffbeb', glow: '#f97316', trail: '#fdba74' },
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
    this.horizonGlows = [];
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
    const count = this.w < 640 ? 24 : 46;
    this.embers = [];
    for (let i = 0; i < count; i++) {
      this.embers.push({
        x: Math.random() * this.w,
        y: Math.random() * this.h,
        vy: -(0.16 + Math.random() * 0.44),
        vx: (Math.random() - 0.5) * 0.24,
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
    this.horizonGlows.length = 0;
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
    whistle = false,
  } = {}) {
    const tx = xRatio * this.w;
    const ty = yRatio * this.h;
    const sx = (launchXRatio != null ? launchXRatio : xRatio + (Math.random() - 0.5) * 0.11) * this.w;
    const sy = this.h + 14;

    const flightFrames = 36 + Math.random() * 13;
    const gravity = 0.18;
    const vx = (tx - sx) / flightFrames;
    const vy = (ty - sy - 0.5 * gravity * flightFrames * flightFrames) / flightFrames;

    const styles = ['brocade', 'peony3d', 'crossette', 'saturn', 'willow_glitter', 'palm', 'kamuro_spiral'];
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
      this.audio?.playLaunch((sx / Math.max(1, this.w)) * 2 - 1, whistle);
    }
  }

  // Launch a custom shell straight to user-clicked sky coordinates (x, y)
  launchAtPoint(clientX, clientY) {
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return;
    this.mount();
    this.stopAt = Math.max(this.stopAt, performance.now() + 5200);
    this._ensureLoop();
    const xRatio = Math.max(0.08, Math.min(0.92, clientX / Math.max(1, this.w)));
    const yRatio = Math.max(0.1, Math.min(0.62, clientY / Math.max(1, this.h)));
    const styles = ['brocade', 'peony3d', 'crossette', 'saturn', 'kamuro_spiral', 'palm'];
    const style = styles[Math.floor(Math.random() * styles.length)];
    this.launchShell({
      xRatio,
      yRatio,
      style,
      scale: 1.12,
      whistle: Math.random() < 0.35,
    });
  }

  _addParticle(p) {
    const maxPool = this.w < 640 ? 1150 : 2400;
    if (this.particles.length >= maxPool) return;
    this.particles.push(p);
  }

  detonate(r) {
    const { x, y, style, theme, scale } = r;
    const mobile = this.w < 640;
    const pan = (x / Math.max(1, this.w)) * 2 - 1;

    // 1. Organic atmospheric sky bloom + bottom horizon light reflection
    this.flashes.push({
      x,
      y,
      radius: (mobile ? 210 : 370) * scale,
      color: theme.glow,
      core: theme.primary,
      life: 1,
      decay: 0.046,
    });
    this.horizonGlows.push({
      x,
      color: theme.glow,
      radius: (mobile ? 240 : 460) * scale,
      life: 1,
      decay: 0.032,
    });

    this.audio?.playBurst(pan, scale, style);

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
        const ty = y3 * cosX - z3 * sinX;
        const tz1 = y3 * sinX + z3 * cosX;
        const tx = x3 * cosY + tz1 * sinY;
        const tz = -x3 * sinY + tz1 * cosY;

        const depth = 0.72 + (tz + 1) * 0.24;
        const jitter = 0.86 + Math.random() * 0.28;
        const spd = speed * scale * jitter;
        const color = typeof opts.color === 'function' ? opts.color(i, tz) : opts.color;
        const startOffset = 2.6 * scale;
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
          morphColor: opts.morphColor || null,
          trailColor: opts.trailColor || color,
          trailLen: opts.trailLen,
          hx: [x, px],
          hy: [y, py],
          strobe: opts.strobe || false,
          strobeRate: 0.25 + Math.random() * 0.45,
          glitter: opts.glitter || false,
          spiral: opts.spiral || 0,
          spiralPhase: Math.random() * Math.PI * 2,
          splitAt: opts.splitAt || 0,
          splitTheme: opts.splitTheme || null,
          glowScale: opts.glowScale || 3.9,
          depth,
        });
      }
    };

    if (style === 'brocade') {
      // Imperial Brocade Crown / Kamuro: lush drooping liquid-gold ribbons + silver diamond tips
      const n = mobile ? 108 : 182;
      fibSphere(n, 8.9, {
        drag: 0.968,
        gravity: 0.098,
        decayMin: 0.0074,
        decayVar: 0.0046,
        size: 2.35,
        color: (i) => (i % 7 === 0 ? '#fffbeb' : i % 2 === 0 ? '#ffd166' : '#f59e0b'),
        morphColor: '#fffbeb',
        trailColor: '#f59e0b',
        trailLen: mobile ? 14 : 22,
        glitter: true,
        strobe: true,
        glowScale: 4.3,
      });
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

    if (style === 'kamuro_spiral') {
      // Spiraling Golden Tourbillon / Swirl Comets + Radiant Core
      const n = mobile ? 66 : 112;
      fibSphere(n, 7.6, {
        drag: 0.97,
        gravity: 0.064,
        decayMin: 0.0088,
        decayVar: 0.0045,
        size: 2.3,
        color: (i) => (i % 3 === 0 ? '#fffbeb' : theme.primary),
        morphColor: '#ffd166',
        trailColor: theme.secondary,
        trailLen: mobile ? 14 : 21,
        spiral: 0.34,
        glitter: true,
        strobe: true,
        glowScale: 4.2,
      });
      return;
    }

    if (style === 'crossette') {
      // Multi-break Crossette: bright comet pods that burst mid-air with synced stereo crackles!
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
      const ringN = mobile ? 48 : 78;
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
          morphColor: null,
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
        morphColor: theme.morph,
        trailColor: theme.secondary,
        trailLen: 11,
        glowScale: 4.0,
      });
      return;
    }

    if (style === 'palm') {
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
          morphColor: '#fbbf24',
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
        morphColor: theme.morph,
        trailColor: theme.secondary,
        trailLen: 10,
        strobe: true,
        glowScale: 3.9,
      });
      return;
    }

    if (style === 'willow_glitter') {
      const n = mobile ? 88 : 148;
      fibSphere(n, 7.9, {
        drag: 0.971,
        gravity: 0.098,
        decayMin: 0.0074,
        decayVar: 0.0045,
        size: 2.15,
        color: (i) => (i % 3 === 0 ? '#ffffff' : i % 3 === 1 ? theme.primary : '#fde68a'),
        morphColor: '#fde68a',
        trailColor: theme.secondary,
        trailLen: mobile ? 15 : 22,
        glitter: true,
        strobe: true,
        glowScale: 4.1,
      });
      return;
    }

    // Default: Color-Morphing Dual-Pistil 3D Peony / Chrysanthemum
    const outerN = mobile ? 98 : 168;
    fibSphere(outerN, 8.6, {
      drag: 0.965,
      gravity: 0.058,
      decayMin: 0.01,
      decayVar: 0.0062,
      size: 2.3,
      color: (i) => (i % 6 === 0 ? theme.core : i % 2 === 0 ? theme.primary : theme.secondary),
      morphColor: theme.morph,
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
      morphColor: innerTheme.morph,
      trailColor: innerTheme.primary,
      trailLen: 10,
      glowScale: 3.9,
    });
  }

  _spawnSubBurst(p) {
    const n = this.w < 640 ? 12 : 18;
    const theme = p.splitTheme || SHOW_THEMES[0];
    const pan = (p.x / Math.max(1, this.w)) * 2 - 1;
    this.audio?.playCracklePop(pan);

    for (let i = 0; i < n; i++) {
      const a = (Math.PI * 2 * i) / n + Math.random() * 0.2;
      const spd = 2.0 + Math.random() * 2.2;
      this._addParticle({
        x: p.x,
        y: p.y,
        vx: Math.cos(a) * spd,
        vy: Math.sin(a) * spd,
        drag: 0.945,
        gravity: 0.055,
        life: 0.95,
        decay: 0.022 + Math.random() * 0.012,
        size: 1.85,
        color: i % 2 === 0 ? '#ffffff' : theme.primary,
        morphColor: theme.morph,
        trailColor: theme.secondary,
        trailLen: 7,
        hx: [p.x],
        hy: [p.y],
        strobe: true,
        strobeRate: 0.5,
        glowScale: 4.0,
        depth: 0.95,
      });
    }
    this.flashes.push({
      x: p.x,
      y: p.y,
      radius: 62,
      color: theme.glow,
      core: '#ffffff',
      life: 0.78,
      decay: 0.14,
    });
  }

  launchExtraSalvo() {
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) return;
    this.mount();
    this.stopAt = Math.max(this.stopAt, performance.now() + 6400);
    this._ensureLoop();
    const styles = ['brocade', 'crossette', 'saturn', 'kamuro_spiral', 'palm', 'peony3d'];
    const s1 = styles[Math.floor(Math.random() * styles.length)];
    const s2 = styles[(Math.floor(Math.random() * styles.length) + 2) % styles.length];
    this.launchShell({ xRatio: 0.2 + Math.random() * 0.12, yRatio: 0.18 + Math.random() * 0.14, style: s1, scale: 1.1, whistle: true });
    this.schedule(180, () => this.launchShell({ xRatio: 0.68 + Math.random() * 0.12, yRatio: 0.16 + Math.random() * 0.14, style: s2, scale: 1.1 }));
    this.schedule(360, () => this.launchShell({ xRatio: 0.44 + Math.random() * 0.12, yRatio: 0.14 + Math.random() * 0.1, style: 'brocade', themeIdx: 0, scale: 1.22 }));
  }

  startShow({ onDone = null } = {}) {
    if (window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
      onDone?.();
      return;
    }
    this.onDone = onDone;
    this.clearScheduled();
    this.mount();
    this.stopAt = performance.now() + 15400;
    this._ensureLoop();

    // Wave 1 (0.0s): Grand Opening 5-Shell Symmetrical Fan Volley
    const opening = [
      { d: 0, x: 0.14, y: 0.34, lx: 0.32, style: 'peony3d', t: 1, sc: 1.08, w: false },
      { d: 90, x: 0.28, y: 0.20, lx: 0.40, style: 'brocade', t: 0, sc: 1.15, w: false },
      { d: 180, x: 0.50, y: 0.14, lx: 0.50, style: 'brocade', t: 0, sc: 1.30, w: true },
      { d: 270, x: 0.72, y: 0.20, lx: 0.60, style: 'brocade', t: 0, sc: 1.15, w: false },
      { d: 360, x: 0.86, y: 0.34, lx: 0.68, style: 'peony3d', t: 2, sc: 1.08, w: false },
    ];
    for (const s of opening) {
      this.schedule(s.d, () => this.launchShell({
        xRatio: s.x, yRatio: s.y, launchXRatio: s.lx, style: s.style, themeIdx: s.t, scale: s.sc, whistle: s.w,
      }));
    }

    // Wave 2 (2.2s): Twin Framing Crossettes + Tilted Saturn
    this.schedule(2200, () => this.launchShell({ xRatio: 0.18, yRatio: 0.24, style: 'crossette', themeIdx: 3, scale: 1.12 }));
    this.schedule(2420, () => this.launchShell({ xRatio: 0.82, yRatio: 0.24, style: 'crossette', themeIdx: 2, scale: 1.12 }));
    this.schedule(2750, () => this.launchShell({ xRatio: 0.50, yRatio: 0.16, style: 'saturn', themeIdx: 1, scale: 1.18, whistle: true }));

    // Wave 3 (4.6s): Golden Tourbillon Spirals + Golden Palms
    this.schedule(4600, () => this.launchShell({ xRatio: 0.25, yRatio: 0.20, style: 'kamuro_spiral', themeIdx: 0, scale: 1.16 }));
    this.schedule(4860, () => this.launchShell({ xRatio: 0.75, yRatio: 0.20, style: 'kamuro_spiral', themeIdx: 5, scale: 1.16 }));
    this.schedule(5250, () => this.launchShell({ xRatio: 0.13, yRatio: 0.34, style: 'palm', themeIdx: 0, scale: 1.04 }));
    this.schedule(5420, () => this.launchShell({ xRatio: 0.87, yRatio: 0.34, style: 'palm', themeIdx: 4, scale: 1.04 }));

    // Wave 4 (7.2s): Color-Morphing Jewel Peonies + High Crossette Crown
    this.schedule(7200, () => this.launchShell({ xRatio: 0.20, yRatio: 0.19, style: 'peony3d', themeIdx: 4, scale: 1.16 }));
    this.schedule(7440, () => this.launchShell({ xRatio: 0.80, yRatio: 0.19, style: 'peony3d', themeIdx: 2, scale: 1.16 }));
    this.schedule(7780, () => this.launchShell({ xRatio: 0.50, yRatio: 0.15, style: 'crossette', themeIdx: 0, scale: 1.24, whistle: true }));

    // Wave 5 (10.1s): Grand Finale Sweeping Volley + 3-Shell Imperial Gold Kamuro Sky
    const finale = [
      { d: 10100, x: 0.14, y: 0.30, style: 'peony3d', t: 1, sc: 1.08, w: false },
      { d: 10280, x: 0.28, y: 0.21, style: 'saturn', t: 3, sc: 1.10, w: false },
      { d: 10460, x: 0.72, y: 0.21, style: 'saturn', t: 2, sc: 1.10, w: false },
      { d: 10640, x: 0.86, y: 0.30, style: 'willow_glitter', t: 4, sc: 1.08, w: false },
      { d: 11150, x: 0.23, y: 0.17, style: 'brocade', t: 0, sc: 1.28, w: false },
      { d: 11320, x: 0.77, y: 0.17, style: 'brocade', t: 0, sc: 1.28, w: false },
      { d: 11520, x: 0.50, y: 0.14, style: 'brocade', t: 0, sc: 1.40, w: true },
    ];
    for (const s of finale) {
      this.schedule(s.d, () => this.launchShell({
        xRatio: s.x, yRatio: s.y, style: s.style, themeIdx: s.t, scale: s.sc, whistle: s.w,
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
      ctx.clearRect(0, 0, this.w, this.h);
      ctx.globalCompositeOperation = 'lighter';

      // 0. Ambient colored horizon reflections at bottom edge
      for (let i = this.horizonGlows.length - 1; i >= 0; i--) {
        const hg = this.horizonGlows[i];
        hg.life -= hg.decay * dt;
        if (hg.life <= 0) {
          this.horizonGlows.splice(i, 1);
          continue;
        }
        ctx.globalAlpha = hg.life * hg.life * 0.14;
        const grad = ctx.createRadialGradient(hg.x, this.h, 0, hg.x, this.h, hg.radius);
        grad.addColorStop(0, hg.color);
        grad.addColorStop(1, 'rgba(0,0,0,0)');
        ctx.fillStyle = grad;
        ctx.fillRect(hg.x - hg.radius, this.h - hg.radius, hg.radius * 2, hg.radius);
      }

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
          ctx.globalAlpha = tw * 0.58 * emberFade;
          const spr = this.getGlowSprite(e.color);
          const sz = e.r * 6.2;
          ctx.drawImage(spr, e.x - sz / 2, e.y - sz / 2, sz, sz);
        }
      }

      // 2. Soft atmospheric sky illumination flashes
      for (let i = this.flashes.length - 1; i >= 0; i--) {
        const f = this.flashes[i];
        f.life -= f.decay * dt;
        if (f.life <= 0) {
          this.flashes.splice(i, 1);
          continue;
        }
        const alpha = f.life * f.life;
        ctx.globalAlpha = alpha * 0.23;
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
              morphColor: null,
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

        ctx.globalAlpha = 0.92;
        const spr = this.getGlowSprite('#ffd166');
        ctx.drawImage(spr, r.x - 10, r.y - 10, 20, 20);

        if (r.age >= r.fuse || r.vy >= -0.4) {
          this.detonate(r);
          this.rockets.splice(i, 1);
        }
      }

      // 4. Burst stars: silky tapered luminous ribbons + color-morphing + spiral + HDR glow sprites
      for (let i = this.particles.length - 1; i >= 0; i--) {
        const p = this.particles[i];
        const dragPow = Math.pow(p.drag, dt);
        p.vx = p.vx * dragPow + this.wind * dt;
        p.vy = p.vy * dragPow + p.gravity * dt;

        if (p.spiral) {
          p.spiralPhase += 0.32 * dt;
          p.x += (p.vx + Math.cos(p.spiralPhase) * p.spiral * 3.1) * dt;
          p.y += (p.vy + Math.sin(p.spiralPhase) * p.spiral * 3.1) * dt;
        } else {
          p.x += p.vx * dt;
          p.y += p.vy * dt;
        }
        p.life -= p.decay * dt;

        if (p.splitAt > 0 && p.life <= p.splitAt) {
          p.splitAt = 0;
          this._spawnSubBurst(p);
          this.particles.splice(i, 1);
          continue;
        }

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
            morphColor: null,
            trailColor: '#f59e0b',
            trailLen: 3,
            hx: [p.x],
            hy: [p.y],
            strobe: true,
            strobeRate: 0.55,
            glowScale: 3.4,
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

        let twinkle = 1;
        if (p.strobe && p.life < 0.65) {
          if (Math.random() < p.strobeRate) twinkle = 0.16;
          else if (p.glitter && Math.random() < 0.36) twinkle = 1.38;
        }

        const alpha = Math.min(1, Math.pow(p.life, 0.78) * twinkle);
        if (alpha <= 0.02) continue;

        // Authentic Hanabi mid-flight color morph!
        const activeColor = (p.morphColor && p.life < 0.48) ? p.morphColor : p.color;

        const hLen = p.hx.length;
        if (hLen > 1) {
          ctx.lineCap = 'round';
          for (let k = 1; k < hLen; k++) {
            const frac = k / hLen;
            ctx.globalAlpha = alpha * frac * frac * 0.74;
            ctx.strokeStyle = frac > 0.75 ? activeColor : p.trailColor;
            ctx.lineWidth = Math.max(0.45, p.size * frac * 0.92);
            ctx.beginPath();
            ctx.moveTo(p.hx[k - 1], p.hy[k - 1]);
            ctx.lineTo(p.hx[k], p.hy[k]);
            ctx.stroke();
          }
        }

        const sprColor = (p.glitter && twinkle > 1.1) ? '#ffffff' : activeColor;
        const spr = this.getGlowSprite(sprColor);
        const sz = p.size * p.glowScale * (0.55 + p.life * 0.45);
        ctx.globalAlpha = Math.min(1, alpha * 0.95);
        ctx.drawImage(spr, p.x - sz / 2, p.y - sz / 2, sz, sz);
      }

      ctx.globalAlpha = 1;
      ctx.globalCompositeOperation = 'source-over';

      const doneSpawning = now >= this.stopAt && this.rockets.length === 0;
      const doneParticles = this.particles.length === 0 && this.flashes.length === 0 && this.horizonGlows.length === 0;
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

  function ensureBackdrop(interactiveSky = false) {
    if (backdropEl) {
      backdropEl.classList.remove('ny-fade-out');
      backdropEl.classList.toggle('ny-sky-click', interactiveSky);
      return backdropEl;
    }
    const el = document.createElement('div');
    el.className = interactiveSky ? 'ny-backdrop ny-sky-click' : 'ny-backdrop';
    el.setAttribute('aria-hidden', 'true');
    el.addEventListener('pointerdown', (ev) => {
      if (!el.classList.contains('ny-sky-click')) return;
      ev.stopPropagation();
      audio.unlock();
      fireworks.launchAtPoint(ev.clientX, ev.clientY);
      scheduleAutoDismiss(14000);
    });
    document.body.appendChild(el);
    void el.offsetWidth;
    el.classList.add('ny-in');
    backdropEl = el;
    return el;
  }

  function removeBackdrop() {
    if (!backdropEl) return;
    const el = backdropEl;
    backdropEl = null;
    el.classList.remove('ny-sky-click');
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

    ensureBackdrop(true);

    const stage = document.createElement('div');
    stage.className = 'ny-hero-stage';
    stage.setAttribute('role', 'status');
    stage.setAttribute('aria-live', 'polite');

    const cnChars = ['元', '旦', '快', '乐']
      .map((ch, i) => `<span class="ny-cn-char" style="--i:${i}">${ch}</span>`)
      .join('');

    stage.innerHTML = `
      <div class="ny-hero-aura" aria-hidden="true">
        <svg class="ny-orbital-svg" viewBox="0 0 460 460" fill="none">
          <defs>
            <linearGradient id="nyRingGrad" x1="0%" y1="0%" x2="100%" y2="100%">
              <stop offset="0%" stop-color="#fffbeb" stop-opacity="0.8"/>
              <stop offset="45%" stop-color="#fbbf24" stop-opacity="0.18"/>
              <stop offset="100%" stop-color="#f43f5e" stop-opacity="0.58"/>
            </linearGradient>
          </defs>
          <circle cx="230" cy="230" r="196" stroke="url(#nyRingGrad)" stroke-width="1" stroke-dasharray="3 10"/>
          <circle cx="230" cy="230" r="158" stroke="url(#nyRingGrad)" stroke-width="0.7" opacity="0.48"/>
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
          <span class="ny-glint ny-glint-1" aria-hidden="true"></span>
          <span class="ny-glint ny-glint-2" aria-hidden="true"></span>
          <span class="ny-glint ny-glint-3" aria-hidden="true"></span>
        </div>

        <h2 class="ny-cn-title">${cnChars}</h2>

        <div class="ny-wish-pill">
          <span class="ny-wish-dot"></span>
          <span>愿 ${year} 每一次编译 0 Error · 每一次烧录一把过</span>
        </div>
        <div class="ny-sky-hint">点击夜空任意处可定点放烟花 · 按 Esc 随时返回代码</div>
      </div>
    `;
    document.body.appendChild(stage);
    heroEl = stage;

    const dock = document.createElement('div');
    dock.className = 'ny-dock';
    dock.innerHTML = `
      <button type="button" class="ny-dock-btn ny-dock-gold" id="nyDockReplay">🎆 再放一轮</button>
      <button type="button" class="ny-dock-btn" id="nyDockBurst">✨ 齐射三发</button>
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

  function scheduleAutoDismiss(ms = 19500) {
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
        scheduleAutoDismiss(2600);
      },
    });
    scheduleAutoDismiss(21000);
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

    ensureBackdrop(false);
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
      audio.playTick(secLeft);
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
