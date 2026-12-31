// Times are impact times, not launch times. Mirrored shells share a fuse.
export const YEAR_RISE = 12700;
export const YEAR_FALL = 17700;
export const GREETING_AT = 24900;
export const SHOW_END = 28800;

export function buildShow() {
  const cues = [];
  function shell(at, x, y, from, style, color, scale, flight = 840, whistle = false) {
    cues.push({
      time: at - flight, xRatio: x, yRatio: y, launchXRatio: from,
      style, themeIdx: color, scale, flight, whistle,
    });
  }
  function pair(at, x, y, from, style, left, right, scale, flight) {
    shell(at, x, y, from, style, left, scale, flight);
    shell(at, 1 - x, y, 1 - from, style, right, scale, flight);
  }

  // A single rising whistle, then the two banks answer it.
  shell(920, 0.5, 0.32, 0.5, 'brocade', 0, 1.12, 920, true);
  pair(1490, 0.225, 0.4, 0.42, 'peony3d', 1, 1, 0.78);
  pair(2720, 0.33, 0.255, 0.21, 'saturn', 2, 3, 0.84);
  pair(3280, 0.145, 0.5, 0.26, 'palm', 0, 0, 0.63, 590);

  // A wave travels up and over the bridge, followed by crossed comets.
  for (let i = 0; i < 7; i++) {
    const x = 0.11 + 0.13 * i;
    shell(4750 + 245 * i, x, 0.485 - 0.23 * Math.sin(i * Math.PI / 6),
      x, i === 3 ? 'peony3d' : 'kamuro_spiral', [4, 4, 2, 3, 2, 4, 4][i], i === 3 ? 0.85 : 0.49, 680);
  }
  pair(7860, 0.25, 0.3, 0.67, 'crossette', 2, 3, 0.92, 1190);
  shell(8520, 0.5, 0.34, 0.5, 'saturn', 1, 1.08, 900, true);
  pair(9330, 0.155, 0.48, 0.3, 'palm', 5, 5, 0.64, 640);
  pair(10600, 0.32, 0.31, 0.46, 'willow_glitter', 3, 2, 0.85, 960);
  shell(11300, 0.5, 0.225, 0.5, 'peony3d', 1, 0.79, 980);

  // The middle of the sky belongs to the year until its last spark falls.
  pair(14400, 0.14, 0.535, 0.26, 'palm', 0, 0, 0.49, 670);
  pair(16100, 0.15, 0.165, 0.09, 'peony3d', 1, 1, 0.45, 940);
  pair(18200, 0.19, 0.465, 0.34, 'kamuro_spiral', 0, 0, 0.62, 730);

  // Accelerating fan, ruby double break, then a long gold curtain.
  pair(19700, 0.15, 0.4, 0.49, 'peony3d', 2, 2, 0.65);
  pair(20020, 0.32, 0.255, 0.49, 'peony3d', 3, 3, 0.8);
  shell(20340, 0.5, 0.31, 0.5, 'brocade', 0, 0.98, 1020, true);
  pair(21650, 0.27, 0.31, 0.13, 'crossette', 1, 1, 1.03, 960);
  pair(22300, 0.14, 0.46, 0.35, 'palm', 1, 1, 0.72, 620);
  pair(23000, 0.145, 0.39, 0.43, 'willow_glitter', 5, 5, 0.68);
  pair(23300, 0.313, 0.29, 0.46, 'brocade', 0, 0, 0.91);
  shell(23600, 0.5, 0.315, 0.5, 'brocade', 0, 1.13, 1160, true);
  pair(25400, 0.152, 0.345, 0.26, 'willow_glitter', 0, 0, 0.69, 1050);

  return cues.sort((a, b) => a.time - b.time);
}

const TAU = 2 * Math.PI;
const unit = x => Math.max(0, Math.min(1, x));

// Sample only once per year. Keeping points in glyph coordinates makes a
// rotate/resize mid-flight independent of the original canvas dimensions.
export function yearStars(year) {
  const mask = document.createElement('canvas');
  mask.width = 360;
  mask.height = 112;
  const c = mask.getContext('2d');
  c.font = 'bold 132px Arial, sans-serif';
  c.textAlign = 'center';
  c.fillText(String(year), 180, 101, 348);
  const pixels = c.getImageData(0, 0, mask.width, mask.height).data;
  const stars = [];
  for (let j = 0; j < mask.height; j += 4) {
    for (let i = 2; i < mask.width; i += 4) {
      if (pixels[(j * mask.width + i) * 4 + 3] < 128) continue;
      const x = (i - 180) / 310;
      stars.push({
        x, y: (j - 54) / 310,
        start: Math.round(x * 4) * 0.165, phase: Math.random() * TAU,
        delay: Math.random() * 0.41 + 0.22 * (x + 0.5),
      });
    }
  }
  return stars;
}

export function drawYear(ctx, stars, time, w, h, sprite, white) {
  if (time < YEAR_RISE || time > YEAR_FALL + 2100) return;
  const size = Math.min(w * 0.69, h * 0.69, 660);
  const radius = Math.max(3.8, size * 0.014);
  for (const s of stars) {
    const t = unit(((time - YEAR_RISE) / 1000 - s.delay) / 1.23);
    const drop = unit(((time - YEAR_FALL) / 1000 - s.delay) / 1.38);
    if (!t || drop >= 1) continue;
    const lift = 1 - (1 - t) ** 3;
    const drift = Math.sin(s.phase + time * 0.003);
    const x = w * 0.5 + size * (s.start * (1 - lift) + s.x * lift
      + Math.sin(s.phase) * (0.09 * Math.sin(t * Math.PI) + drop * 0.16)) + drift * 0.68;
    const y = h * (0.777 - 0.44 * lift + 0.31 * drop * drop)
      + size * (s.y * lift + 0.12 * Math.cos(s.phase) * drop);
    const flash = 0.5 + 0.5 * Math.cos(time * 0.006 - 11 * s.x);
    const r = radius * (0.72 + 0.28 * flash + 0.16 * drift);
    ctx.globalAlpha = (0.76 + drift * 0.24) * Math.min(1, t * 1.7) * (1 - drop);
    ctx.drawImage(flash > 0.94 ? white : sprite, x - r, y - r, r * 2, r * 2);
  }
}

export const SHORE = 0.78;

// Build the still scenery once. Only the reflections and the sky above it move.
export function riverfront(w, h, dpr) {
  const sky = document.createElement('canvas');
  sky.width = Math.floor(w * dpr);
  sky.height = Math.ceil(h * SHORE * dpr);
  const c = sky.getContext('2d');
  c.scale(dpr, dpr);
  const shore = h * SHORE;
  // Stable skyline across replays and device rotations.
  let seed = 2027;
  const rand = () => (seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0) / 4294967296;
  const night = c.createLinearGradient(0, 0, 0, shore);
  for (const [pos, color] of [[0, '#020512'], [0.46, '#0a1030'], [0.77, '#222054'], [0.9, '#62315c'], [1, '#f08059']]) {
    night.addColorStop(pos, color);
  }
  c.fillStyle = night;
  c.fillRect(0, 0, w, shore);
  for (let i = 0; i < w * h / 1950; i++) {
    const x = rand() * w, y = rand() * h * 0.65;
    c.globalAlpha = 0.15 + rand() * 0.55;
    c.fillStyle = i % 3 ? '#def5ff' : '#ffe2bf';
    const sz = rand() * 1.35 + 0.35;
    c.fillRect(x, y, sz, sz);
    if (i % 23 === 0) {
      c.globalAlpha = 0.28;
      c.fillRect(x - 2, y, 5, 0.8);
      c.fillRect(x, y - 3, 0.8, 7);
    }
  }
  c.globalAlpha = 1;
  for (let j = 0; j < 2; j++) {
    c.fillStyle = j ? '#211932' : '#382140';
    c.beginPath();
    c.moveTo(0, shore);
    for (let x = 0; x <= w + 6; x += 6) {
      const t = x / w;
      const peak = Math.abs(t - 0.5) * (0.13 + 0.04 * Math.sin(31 * t + j * 5));
      c.lineTo(x, shore - h * (0.071 - j * 0.027 + peak + 0.012 * Math.sin(46 * t + j) + rand() * 0.008));
    }
    c.lineTo(w, shore);
    c.fill();
  }

  const scale = Math.min(h / 790, w / 740);
  const lights = ['#ffdeb0', '#ffa660', '#6ed4ef', '#cabafc'];
  for (let row = 0; row < 2; row++) {
    for (let x = 0; x < w;) {
      const bw = (7 + rand() * 20) * scale;
      const edge = Math.abs(x / w - 0.5);
      const height = (8 + (rand() ** 2) * (16 + edge * 170)) * scale * (row ? 0.68 : 1.15);
      const y = shore - height;
      c.fillStyle = row ? '#08091b' : '#10112a';
      c.fillRect(x, y, bw, height);
      c.fillRect(x + bw * 0.18, y - 3, bw * 0.5, 5);
      const color = lights[Math.floor(rand() * lights.length)];
      if (height > 51 * scale) {
        c.fillRect(x + bw * 0.4, y - 14 * scale, 1, 15 * scale);
        c.fillStyle = '#ff545a';
        c.fillRect(x + bw * 0.4, y - 14 * scale, 1.5, 1.5);
        c.fillStyle = color;
        c.fillRect(x, y, bw, 1);
        c.fillRect(x + 1, y, 0.8, height * 0.5);
      }
      for (let yy = y + 4; yy < shore; yy += 4) {
        for (let xx = x + 2; xx < x + bw - 1; xx += 3.5) {
          if (rand() > 0.44) continue;
          c.fillStyle = rand() > 0.72 ? '#ffde97' : color;
          c.globalAlpha = 0.22 + rand() * 0.65;
          c.fillRect(xx, yy, 1.6, 1.7);
        }
      }
      c.globalAlpha = 1;
      x += bw + rand() * 3;
    }
  }

  // Cable-stayed river crossing, two illuminated pylons and a line of lamps.
  const deck = shore - 22 * scale;
  const span = Math.min(w * 0.185, scale * 244);
  for (const sign of [-1, 1]) {
    const x = w * 0.5 + sign * span;
    c.strokeStyle = '#ffc99999';
    c.lineWidth = 0.85;
    c.beginPath();
    for (let i = 1; i <= 14; i++) {
      for (const side of [-1, 1]) {
        c.moveTo(x, deck - (58 + i * 2) * scale);
        c.lineTo(x + side * i * span / 14, deck);
      }
    }
    c.stroke();
    c.fillStyle = '#16162d';
    c.fillRect(x - 3 * scale, deck - 94 * scale, 6 * scale, 116 * scale);
    c.fillStyle = '#ffcc86';
    c.fillRect(x - 2 * scale, deck - 94 * scale, 1.5 * scale, 91 * scale);
    c.fillStyle = '#fff5d2';
    c.fillRect(x - 1, deck - 94 * scale, 2.3, 2.3);
  }
  c.fillStyle = '#08091b';
  c.fillRect(w * 0.5 - span * 2, deck, 4 * span, 5);
  c.fillStyle = '#ef9366';
  c.fillRect(w * 0.5 - span * 2, deck, 4 * span, 1.5);
  c.shadowColor = '#ff9925';
  c.shadowBlur = 5;
  c.fillStyle = '#ffedb8';
  for (let i = 0; i < 4 * span; i += 7) c.fillRect(w * 0.5 - span * 2 + i, deck - 1, 2, 2);
  for (let i = 0; i < w; i += rand() * 7 + 1) c.fillRect(i, shore - 3, rand() * 4, 1.4);
  return sky;
}

// Chase the big shells with small fans, lighting one bridge station per beat.
// These are bounded, analytical trails, independent of the burst particle pool.
const FANS = [
  { at: 820, sweep: 125, length: 870 },
  { at: 4280, sweep: 200, length: 680, across: true },
  { at: 13900, sweep: 165, length: 1100 },
  { at: 15600, sweep: 160, length: 920, inward: true },
  { at: 21700, sweep: 180, length: 850, inward: true },
  { at: 23100, sweep: 100, length: 1650 },
];

export function drawFans(ctx, time, w, h, sprite) {
  const scale = Math.min(h / 790, w / 740);
  const gap = Math.min(w * 0.082, scale * 109);
  const deck = h * SHORE - 22 * scale;
  for (const cue of FANS) {
    const elapsed = time - cue.at;
    if (elapsed < 0 || elapsed > cue.length + cue.sweep * 8 + 530) continue;
    for (let i = -4; i <= 4; i++) {
      const beat = cue.across ? i + 4 : cue.inward ? 4 - Math.abs(i) : Math.abs(i);
      const age = elapsed - beat * cue.sweep;
      if (age < 0 || age > cue.length + 530) continue;
      const x = w / 2 + i * gap;
      const height = (i % 2 ? 98 : 136) * scale;
      const radius = 33 * scale;
      ctx.globalAlpha = unit(age / 120) * unit((cue.length + 200 - age) / 200);
      ctx.drawImage(sprite, x - radius, deck - radius, 2 * radius, 2 * radius);
      for (let j = 0; j < 35; j++) {
        const phase = j * 137 % 530;
        const t = ((age + phase) % 530) / 530;
        const born = age - t * 530;
        if (born < -0.01 || born > cue.length) continue;
        const side = j % 3 - 1;
        const dx = height * (side * 0.52 + 0.13 * Math.cos(j * 5 + Math.floor(born / 530)));
        const dy = height * (0.68 + 0.14 * Math.cos(j) - Math.abs(side) * 0.1);
        const tail = Math.max(0, t - 0.12 * (1 - t));
        ctx.globalAlpha = (1 - t) ** 0.75;
        ctx.strokeStyle = j % 3 ? '#ffae32' : '#fff4be';
        ctx.lineWidth = 1.25;
        ctx.beginPath();
        ctx.moveTo(x + dx * tail, deck - dy * tail * (2.3 - 1.35 * tail));
        ctx.lineTo(x + dx * t, deck - dy * t * (2.3 - 1.35 * t));
        ctx.stroke();
      }
    }
  }
}

// Downsample the live sky before mirroring it in broken strips. No per-frame
// pixel readback, and the water naturally picks up point launches too.
export function reflectRiver(ctx, mirror, w, h, now) {
  const shore = h * SHORE, depth = h - shore;
  const { width, height } = mirror.canvas;
  mirror.drawImage(ctx.canvas, 0, 0, ctx.canvas.width, ctx.canvas.height * SHORE, 0, 0, width, height);
  ctx.fillStyle = '#040619';
  ctx.fillRect(0, shore, w, depth);
  for (let i = 0; i < height; i++) {
    const f = i / height;
    const wave = Math.sin(i * 41 + now * 0.003) + Math.sin(i * 5 - now * 0.002);
    const shift = wave * (1 + f * 8);
    const sy = Math.max(0, height - 1 - Math.floor(height * f ** 1.6 + wave * f));
    ctx.globalAlpha = (0.72 - 0.32 * f) * (0.75 + wave * 0.12);
    ctx.drawImage(mirror.canvas, 0, sy, width, 1, shift - 16, shore + depth * f, w + 32, depth / height + 0.6);
  }
  ctx.globalAlpha = 1;
}
