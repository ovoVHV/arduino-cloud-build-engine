import test from 'node:test';
import assert from 'node:assert/strict';
import { waitForJob, deliveryTiming, requestParts } from './static/job-delivery.mjs';

class Stream extends EventTarget {
  constructor() { super(); Stream.last = this; }
  close() { this.closed = true; }
  emit(type, payload) { this.dispatchEvent(Object.assign(new Event(type), { data: JSON.stringify(payload) })); }
}
const completed = { status: 'succeeded', firmware_sha256: 'digest', firmware_size: 528320 };
const response = (data) => ({ ok: true, status: 200, json: async () => data });

test('browser intervals never inflate queue time, even when POST contains a complete build', () => {
  const job = { ...completed, created_at: '2026-12-14T02:35:16.673462Z',
    started_at: '2026-12-14T02:35:16.686751Z', finished_at: '2026-12-14T02:35:17.174398Z', compile_ms: 401 };
  const { meta, log } = deliveryTiming(job, 13050, 205, 'SSE', 'submit;dur=9');
  assert.match(meta, /入队等待 0\.01s.*编译 0\.40s.*服务端总计 0\.50s.*端到端 13\.05s/);
  assert.match(log, /API 0\.01s.*提交后等待 12\.85s.*任务计时外 12\.55s/);
  assert.doesNotMatch(deliveryTiming(job, 600, 600, '提交直返').log, /提交后等待/);
  assert.doesNotMatch(deliveryTiming(completed, 500, 100, 'SSE').meta, /NaN|入队等待/);
});

test('silent SSE recovers from a transient read failure without duplicate POSTs', async () => {
  let reads = 0;
  const result = await waitForJob('abc', {}, { EventStream: Stream, idleMs: 3,
    request: async (url, opts) => {
      assert.equal(url, '/v1/jobs/abc');
      assert.equal(opts.cache, 'no-store');
      if (++reads === 1) throw new Error('network');
      return response(reads === 2 ? { status: 'running' } : completed);
    } });
  assert.equal(result.via, '状态查询');
  assert.equal(result.job.firmware_size, 528320);
  assert.equal(reads, 3);
  assert.ok(Stream.last.closed);
});

test('SSE winner aborts the concurrent GET and delivers logs exactly once', async () => {
  let aborted = false, logs = 0;
  const result = waitForJob('abc', { log: () => logs++ }, {
    EventStream: Stream, idleMs: 3, request: (_, { signal }) => new Promise((_, reject) => {
      signal.addEventListener('abort', () => { aborted = true; reject(new Error('aborted')); });
      Stream.last.emit('succeeded', completed);
    }),
  });
  Stream.last.emit('log', {});
  assert.equal((await result).via, 'SSE');
  assert.ok(Stream.last.closed && aborted);
  assert.equal(logs, 1);
});

test('failed SSE terminal fetches diagnostics; missing EventSource can still poll', async () => {
  const outcome = waitForJob('abc', {}, { EventStream: Stream, request: async () => response({ status: 'failed', log_tail: 'bad' }) });
  Stream.last.emit('failed', {});
  assert.equal((await outcome).job.log_tail, 'bad');
  assert.ok(Stream.last.closed);
  const polled = await waitForJob('xyz', {}, { EventStream: null, request: async () => response(completed) });
  assert.equal(polled.job.status, 'succeeded');
  await assert.rejects(waitForJob('xyz', {}, { EventStream: null, request: async () => ({ status: 404 }) }), /404/);
});

test('transport reports TLS only on a handshake and keeps negative / missing times out', () => {
  const entry = { nextHopProtocol: 'h2', connectStart: 15, secureConnectionStart: 20, connectEnd: 35, requestStart: 37, responseStart: 440, responseEnd: 444 };
  assert.deepEqual(requestParts(entry), ['h2', '连接 20ms', '其中 TLS 15ms', '请求至首字节 403ms', '接收 4ms']);
  assert.deepEqual(requestParts({ secureConnectionStart: 0, connectEnd: 5, requestStart: 9, responseStart: 7 }), []);
});
