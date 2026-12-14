const terminal = (status) => ['succeeded', 'failed', 'cancelled'].includes(status);

// SSE is the low-latency path. A silent connection (including one stuck opening)
// must not prevent delivery. Keep at most one read in flight and never resubmit.
export function waitForJob(jobId, handlers, {
  EventStream = globalThis.EventSource, request = globalThis.fetch, trace = {},
  idleMs = 1500, readMs = 5000, retryMs = 300,
} = {}) {
  return new Promise((resolve, reject) => {
    const url = '/v1/jobs/' + encodeURIComponent(jobId);
    const watchStart = performance.now();
    trace.reads = 0;
    let stream, timer, controller, done = false, failures = 0, interval = idleMs;
    const finish = (fn, value) => {
      if (done) return;
      done = true;
      clearTimeout(timer);
      stream?.close();
      controller?.abort();
      fn(value);
    };
    const schedule = (delay) => {
      if (done || controller) return;
      clearTimeout(timer);
      timer = setTimeout(read, delay);
    };
    async function read() {
      if (done || controller) return;
      trace.reads++;
      controller = new AbortController();
      const deadline = setTimeout(() => controller?.abort(), readMs);
      try {
        const res = await request(url, { signal: controller.signal, cache: 'no-store' });
        if ([401, 403, 404].includes(res.status)) {
          finish(reject, new Error(`任务 ` + jobId + ` 不可访问 (HTTP ` + res.status + ')'));
          return;
        }
        if (!res.ok) throw new Error('HTTP ' + res.status);
        const job = await res.json();
        failures = 0;
        if (terminal(job.status)) {
          finish(resolve, { job, via: '状态查询' });
          return;
        }
      } catch (_) {
        if (!done && ++failures >= 8) {
          finish(reject, new Error('暂时无法读取任务 ' + jobId + ' 的结果，请检查连接。'));
        }
      } finally {
        clearTimeout(deadline);
        controller = null;
      }
      interval = Math.min(5000, interval * 2);
      schedule(interval);
    }
    const activity = () => {
      failures = 0;
      interval = idleMs;
      schedule(interval);
    };
    const needRecord = () => {
      stream?.close();
      schedule(0);
    };
    try {
      stream = new EventStream(url + '/events?queue_progress=1');
      stream.addEventListener('open', () => { trace.openMs ??= performance.now() - watchStart; });
      for (const [name, handler] of Object.entries(handlers)) {
        stream.addEventListener(name, (event) => {
          if (done) return;
          activity();
          handler(event);
        });
      }
      stream.addEventListener('succeeded', (e) => {
        let payload;
        try { payload = JSON.parse(e.data); } catch (_) {}
        if (payload?.firmware_sha256 && payload.firmware_size > 0) {
          finish(resolve, { job: { ...payload, status: 'succeeded' }, via: 'SSE' });
        } else needRecord();
      });
      stream.addEventListener('failed', needRecord);
      stream.addEventListener('cancelled', needRecord);
      stream.onerror = () => { trace.errors = (trace.errors || 0) + 1; schedule(retryMs); };
      schedule(idleMs);
    } catch (_) {
      needRecord();
    }
  });
}

const seconds = (ms) => (ms / 1000).toFixed(2) + 's';

// Subtract timestamps only within the same clock. The POST can include most
// or all server work, so browser and job intervals are reported separately.
export function deliveryTiming(job, totalMs, submitMs, via, serverTiming) {
  const created = Date.parse(job.created_at);
  const started = Date.parse(job.started_at);
  const finished = Date.parse(job.finished_at);
  const server = finished - created;
  const parts = [];
  if (created <= started && started <= finished) parts.push('入队等待 ' + seconds(started - created));
  parts.push(job.cache_hit ? '缓存命中' : '编译 ' + (job.compile_ms == null ? '未知' : seconds(job.compile_ms)));
  if (server >= 0) parts.push('服务端总计 ' + seconds(server));
  parts.push('端到端 ' + seconds(totalMs));
  const detail = ['提交往返 ' + seconds(submitMs)];
  const api = /(?:^|,\s*)submit;dur=(\d+)/.exec(serverTiming || '');
  if (api) detail.push('其中 API ' + seconds(Number(api[1])));
  if (via !== '提交直返') detail.push('提交后等待 ' + seconds(Math.max(0, totalMs - submitMs)));
  if (server >= 0 && server <= totalMs) detail.push('任务计时外 ' + seconds(totalMs - server));
  return { meta: parts.join(' · '), log: '[耗时] ' + via + ' · ' + detail.join(' · ') };
}

// Use the same-origin Resource Timing record, never wall-clock subtraction.
// TTFB includes API service time. TLS is part of connect, not additive.
export function transportDetail(path, start, trace = {}) {
  const parts = [];
  try {
    const url = new URL(path, location.href).href;
    const records = performance.getEntriesByName(url, 'resource');
    const entry = records.filter(e => e.initiatorType === 'fetch' && e.startTime >= start && e.responseEnd > 0).pop();
    if (entry) parts.push(...requestParts(entry));
  } catch (_) { /* Resource Timing can be unavailable or evicted. */ }
  if (trace.openMs != null) parts.push('SSE 建连 ' + seconds(trace.openMs));
  if (trace.errors) parts.push('通知错误 ' + trace.errors + ' 次');
  if (trace.reads) parts.push('状态查询 ' + trace.reads + ' 次');
  return parts.join(' · ');
}

export function requestParts(e) {
  const parts = [];
  const ms = (label, from, to) => {
    if (from > 0 && to >= from) parts.push(label + ' ' + Math.round(to - from) + 'ms');
  };
  if (e.nextHopProtocol) parts.push(e.nextHopProtocol);
  ms('DNS', e.domainLookupStart, e.domainLookupEnd);
  ms('连接', e.connectStart, e.connectEnd);
  ms('其中 TLS', e.secureConnectionStart, e.connectEnd);
  ms('请求至首字节', e.requestStart, e.responseStart);
  ms('接收', e.responseStart, e.responseEnd);
  return parts;
}
