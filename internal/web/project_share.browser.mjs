// Disposable loopback API with a dedicated PostgreSQL database. No builds or hardware writes.
import assert from 'node:assert/strict';
import { randomBytes } from 'node:crypto';
import { chromium } from 'playwright-core';
const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port < 65536);
const root = 'http://127.0.0.1:' + port + '/';
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
const errors = [];
const requests = [];
async function editor() {
  const p = await browser.newPage({ viewport: { width: 1440, height: 860 } });
  p.setDefaultTimeout(8000);
  p.on('pageerror', e => errors.push(e.message));
  await p.addInitScript(() => {
    window.picks = 0;
    navigator.serial.getPorts = async () => [];
    navigator.serial.requestPort = async () => {
      window.picks++;
      throw new DOMException('cancel', 'NotFoundError');
    };
  });
  await p.route('**/v1/jobs*', r => {
    requests.push(r.request().postDataJSON());
    return r.fulfill({ status: 400, json: { error: 'captured' } });
  });
  return p;
}
async function compile(p) {
  const n = requests.length;
  const blocks = await p.isVisible('#blocksArea');
  if (blocks) await p.click('#mobileMoreBtn');
  await p.click(blocks ? '#blocksCompileBtn' : '#compileBtn');
  await p.waitForSelector('#compileBtn:enabled', { state: 'attached' });
  assert.equal(requests.length, n + 1);
  return requests.at(-1);
}
async function share(p, days) {
  await p.click('#shareProjectBtn');
  assert(await p.isDisabled('#makeShare'));
  await p.check('[name=shareDays][value="' + days + '"]');
  await p.check('#shareReview');
  const result = p.waitForResponse(root + 'v1/shares');
  await p.click('#makeShare');
  const res = await result;
  assert.equal(res.status(), 201, await res.text());
  const item = await res.json();
  await p.waitForSelector('#shareURL');
  assert(Math.abs(Date.parse(item.expires_at) - Date.now() - days * 86400000) < 30000);
  const url = await p.inputValue('#shareURL');
  assert.equal(url, root + '#share=' + item.id);
  assert(!url.includes(item.revoke));
  await p.click('#closeShare');
  return url;
}
async function visit(p, link) {
  const picks = await p.evaluate(() => window.picks || 0);
  const received = p.waitForResponse(root + 'v1/shares/open');
  await p.goto(link);
  assert.equal((await received).status(), 200);
  await p.waitForFunction(() => !location.hash);
  assert.equal(await p.evaluate(() => window.picks), picks);
}
try {
  const a = await editor(), b = await editor();
  await a.goto(root + '?board=esp32:esp32:esp32s3');
  await a.waitForSelector('#shareProjectBtn');
  const files = { 'sketch.ino': '#include "pins.h"\nvoid setup() { initPins(); }\nvoid loop() {}',
    'pins.h': '#pragma once\nvoid initPins();', 'pins.cpp': '#include <Arduino.h>\nvoid initPins(){pinMode(2, OUTPUT);}' };
  const file = { name: 'sample.ckproj.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify({
    format: 'ck-arduino-project', version: 1, name: '教学 · 多文件', files, fqbn: 'esp32:esp32:esp32s3',
    coreVersion: '4.0.0', boardOptions: { FlashSize: '16M', PartitionScheme: 'zigbee_zczr_16MB' },
    standardLink: true, activeFile: 'pins.cpp',
  })) };
  await a.click('#projectsBtn');
  await a.setInputFiles('#projectInput', file);
  await a.waitForSelector('#projectsDialog', { state: 'hidden' });
  const expected = await compile(a);
  assert.deepEqual(expected.files, files);
  const link = await share(a, 30);
  const project = JSON.parse(file.buffer);
  const post = (path, data) => b.request.post(root + 'v1/shares' + path, { data });
  for (const days of [0, 6, 365]) assert.equal((await post('', { days, project })).status(), 400);
  assert.equal((await post('', { days: 5, project: { ...project, firmware: 'not source' } })).status(), 400);
  const large = { ...project, files: { ...files, 'big.h': randomBytes(160000).toString('base64') } };
  assert.equal((await post('', { days: 5, project: large })).status(), 413);
  const id = link.split('#share=')[1];
  assert.equal((await post('/revoke', { id, revoke: 'wrong' })).status(), 410);
  const snapshot = await post('/open', { id });
  assert.match(snapshot.headers()['cache-control'], /no-store/);
  assert.deepEqual(await snapshot.json(), project);
  console.log('PASS duration, payload, compression and revocation limits');
  const fresh = await editor();
  await visit(fresh, link);
  assert.equal(requests.length, 1);
  assert.deepEqual(await compile(fresh), expected);
  await fresh.close();
  await b.goto(root + '?board=arduino:avr:uno');
  await b.waitForSelector('#shareProjectBtn');
  await b.fill('#codeEditor', '// keep original');
  await b.waitForSelector('#saveProjectBtn[data-state=saved]', { state: 'attached' });
  await visit(b, link);
  assert.equal(requests.length, 2);
  assert.equal(await b.inputValue('#codeEditor'), files['pins.cpp']);
  assert.deepEqual(await compile(b), expected);
  await b.reload();
  await b.waitForSelector('#shareProjectBtn');
  assert.deepEqual(await compile(b), expected);
  await b.click('#flashBtn');
  await b.waitForSelector('#flashBtn:enabled');
  assert.equal(await b.evaluate(() => window.picks), 1);
  await b.fill('#codeEditor', '// separate copy');
  await b.click('#projectsBtn');
  assert.equal(await b.locator('.local-project').count(), 2);
  await b.click('.local-project button:not(.project-delete)');
  assert.equal(await b.inputValue('#codeEditor'), '// keep original');
  assert.equal(await a.inputValue('#codeEditor'), files['pins.cpp']);
  console.log('PASS new copy, refresh, identical build, explicit port picker, no overwrite');

  await a.click('#shareProjectBtn');
  await a.click('#shareHistory summary');
  a.once('dialog', d => d.accept());
  await a.click('#shareList [aria-label="撤销分享"]');
  await a.locator('#shareStatus', { hasText: '此链接已失效' }).waitFor();
  await a.click('#closeShare');
  await b.goto(link);
  await b.locator('#shareTitle', { hasText: '未打开分享项目' }).waitFor();
  assert.match(await b.innerText('#shareStatus'), /已撤销/);
  await b.click('#closeShare');
  assert.equal(await b.inputValue('#codeEditor'), '// keep original');
  console.log('PASS early revocation and invalid-link recovery');

  await a.click('#modeBlocksBtn');
  await a.waitForSelector('#blocksUnsyncedBanner:visible');
  await a.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('void setup('));
  const previewLink = await share(a, 5);
  const previewCopy = await (await post('/open', { id: previewLink.split('#share=')[1] })).json();
  assert.equal(previewCopy.editorMode, 'blocks');
  assert.deepEqual(Object.keys(previewCopy.files), ['sketch.ino']);
  assert(!previewCopy.files['sketch.ino'].includes('initPins'));
  await a.click('#modeCodeBtn');
  assert.equal(await a.inputValue('#codeEditor'), files['pins.cpp']);
  console.log('PASS block preview does not disclose the protected source files');

  await a.click('#projectsBtn');
  await a.click('#newProject');
  await a.click('#modeBlocksBtn');
  const preview = () => document.getElementById('blocksCodePreview').textContent.includes('digitalWrite(2, LOW)');
  await a.waitForFunction(preview);
  const blocks = await share(a, 10);
  await visit(b, blocks);
  await b.waitForFunction(preview);
  assert.deepEqual(await compile(b), await compile(a));
  assert.equal(await b.innerText('#flashBtn'), '上传运行');
  const beforePicks = await b.evaluate(() => window.picks);
  await b.click('#flashBtn');
  await b.waitForSelector('#flashBtn:enabled');
  assert.equal(await b.evaluate(() => window.picks), beforePicks + 1);
  await b.setViewportSize({ width: 375, height: 760 });
  await b.click('#mobileMoreBtn');
  await b.click('#mobProjectsBtn');
  await b.click('#shareProject');
  assert(await b.isChecked('[name=shareDays][value="5"]'));
  assert(await b.locator('#shareDialog').evaluate(el => el.scrollWidth <= el.clientWidth));
  assert.deepEqual(errors, []);
  console.log('PASS Blockly round-trip, mobile share sheet, default duration');
} finally {
  await browser.close();
}
