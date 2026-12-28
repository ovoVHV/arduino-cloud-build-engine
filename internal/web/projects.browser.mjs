// Optional standalone regression suite. Requires playwright-core and CHROME_BIN.
// A private browser context serves the actual frontend with mock HTTP responses.
// No account, live builds, serial hardware or production storage are used.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { chromium } from 'playwright-core';

const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
const errors = [];
const context = await browser.newContext({ acceptDownloads: true });
const url = 'https://studio.test/';
const boards = { boards: [
  { base_fqbn: 'arduino:avr:uno', display_name: 'Uno', arch_pool: 'avr' },
  { base_fqbn: 'esp32:esp32:esp32s3', display_name: 'ESP32-S3', arch_pool: 'esp32_xtensa',
    default_core_version: '3.3.13', core_versions: [{ version: '3.3.13', label: '3.3.13' },
      { version: '4.0.0', label: '4.0.0' }],
    options: [{ key: 'CDCOnBoot', label: 'CDC', default: 'default', choices: [
      { value: 'default', label: 'Default' }, { value: 'cdc', label: 'Enabled' }] }] },
] };
await context.route('**/*', async r => {
  const { origin, pathname } = new URL(r.request().url());
  // The editor sends a separate analytics beacon on page close. Never let it
  // leave the test context, and ensure it doesn't contain project sources.
  if (origin === 'https://studio.test' && pathname === '/v1/telemetry' && r.request().method() === 'POST') {
    if (/"(files|source_code|sketch\.ino)"\s*:/.test(r.request().postData() || '')) errors.push('project data in telemetry');
    return r.fulfill({status:204});
  }
  if (origin !== 'https://studio.test' || r.request().method() !== 'GET') {
    errors.push('Unexpected request ' + pathname);
    return r.abort();
  }
  if (pathname === '/v1/boards') return r.fulfill({ json: boards });
  if (pathname.startsWith('/v1/')) return r.fulfill({ status: 204 });
  const file = pathname === '/' ? 'index.html' : pathname.substring('/static/'.length);
  if (!/^[\w.-]+$/.test(file)) return r.abort();
  const contentType = file.endsWith('.css') ? 'text/css' : file.endsWith('.html') ? 'text/html' : 'text/javascript';
  return r.fulfill({ body: await readFile(new URL('./static/' + file, import.meta.url)), contentType });
});
context.setDefaultTimeout(5500);
context.on('page', p => p.on('pageerror', e => { errors.push(e.message); console.error(e.stack); }));

const ready = async page => {
  await page.waitForSelector('#codeEditor:enabled');
  await page.waitForSelector('#boardSelect option', { state: 'attached' });
};
const committed = page => page.waitForSelector('#saveProjectBtn[data-state=saved]');
async function exportFile(page, selector) {
  const [download] = await Promise.all([page.waitForEvent('download'), page.click(selector)]);
  return readFile(await download.path(), 'utf8');
}
const modal = page => page.click('#projectsBtn');
const closed = page => page.waitForSelector('#projectsDialog', { state: 'hidden' });
const fixture = { files: { 'sketch.ino': '', 'pins.h': '' }, activeFile: 'pins.h',
  boardOptions: { CDCOnBoot: 'cdc' }, coreVersion: '4.0.0', fqbn: 'esp32:esp32:esp32s3' };
const ino = 'void setup() {}\nvoid loop() {}\n';
const header = '#define LED 13 // 板载指示灯';
try {
  const p = await context.newPage();
  await p.addInitScript(data => {
    if (!localStorage.getItem('acbe_cloud_ide_v1')) localStorage.setItem('acbe_cloud_ide_v1', JSON.stringify(data));
  }, fixture);
  await p.goto(url);
  await ready(p);
  assert.equal(await p.textContent('#projectName'), '原有草稿');
  assert.equal(await p.textContent('.editor-tab.active .editor-tab-name'), 'pins.h');
  assert.equal(await p.inputValue('#codeEditor'), '');
  await p.fill('#codeEditor', header);
  await p.locator('.editor-tab', { hasText: 'sketch.ino' }).click();
  await p.fill('#codeEditor', ino);
  await p.press('#codeEditor', 'Control+s');
  await committed(p);
  await p.reload();
  await ready(p);
  assert.equal(await p.inputValue('#codeEditor'), ino);
  await modal(p);
  await p.fill('#projectTitle', '第一个项目');
  await p.click('#renameProject');
  await p.getByText('已保存到本机浏览器', { exact: true }).waitFor();
  const text = await exportFile(p, '#exportProject');
  const saved = JSON.parse(text);
  assert.deepEqual(saved.files, { 'sketch.ino': ino, 'pins.h': header });
  assert.equal(saved.name, '第一个项目');
  assert.equal(saved.coreVersion, fixture.coreVersion);
  assert.deepEqual(saved.boardOptions, fixture.boardOptions);
  assert.equal(await exportFile(p, '#exportSource'), ino);
  console.log('PASS legacy, editing, Ctrl+S, reload, multi-file settings and source export');

  await p.click('#newProject');
  await closed(p);
  await p.fill('#codeEditor', 'second draft');
  await p.selectOption('#templateSelect', { label: 'Arduino Uno 闪灯 + 串口监控' }, { force: true });
  await p.waitForFunction(() => document.querySelector('#boardSelect').value === 'arduino:avr:uno');
  await modal(p);
  await p.locator('.local-project').nth(2).waitFor();
  assert.equal(await p.locator('.local-project').count(), 3);
  await p.locator('.local-project', { hasText: '未命名项目' }).getByText('打开').click();
  await closed(p);
  assert.equal(await p.inputValue('#codeEditor'), 'second draft');
  await modal(p);
  const upload = (name, input) => p.setInputFiles('#projectInput', {
    name, mimeType: 'application/octet-stream', buffer: Buffer.from(input),
  });
  await upload('broken.ckproj.json', '{"files":null}');
  await p.locator('#projectMessage.error').waitFor();
  assert.equal(await p.inputValue('#codeEditor'), 'second draft');
  await upload('good.ckproj.json', text);
  await closed(p);
  assert.equal(await p.inputValue('#codeEditor'), ino);
  await modal(p);
  assert.deepEqual(JSON.parse(await exportFile(p, '#exportProject')), saved);
  await p.fill('#projectTitle', 'copy');
  await p.click('#copyProject');
  await closed(p);
  assert.equal(await p.textContent('#projectName'), 'copy');
  await modal(p);
  await upload('blink.ino', ino + '// imported');
  await closed(p);
  assert.equal(await p.inputValue('#codeEditor'), ino + '// imported');
  assert.equal(await p.locator('.editor-tab').count(), 1);
  console.log('PASS new, template isolation, switch, invalid import, roundtrip, save as and .ino');

  const q = await context.newPage();
  await q.goto(url);
  await ready(q);
  await p.fill('#codeEditor', 'first tab');
  await committed(p);
  await q.fill('#codeEditor', 'second tab');
  await committed(q);
  assert.match(await q.textContent('#projectName'), /冲突副本/);
  await modal(q);
  await q.locator('.local-project').filter({ has: q.getByText('blink', { exact: true }) }).getByText('打开').click();
  await closed(q);
  assert.equal(await q.inputValue('#codeEditor'), 'first tab');
  await q.close();
  console.log('PASS concurrent edits preserved as separate projects');

  // Simulate a tab that closed while its browser transaction was still in flight.
  await p.evaluate(row => localStorage.setItem('ck-project-pending:recovery-test', JSON.stringify(row)),
    { ...saved, name: 'crash', files: { ...saved.files, 'sketch.ino': 'recovered' } });
  await p.reload();
  await ready(p);
  assert.equal(await p.inputValue('#codeEditor'), 'recovered');
  assert.match(await p.textContent('#projectName'), /恢复/);
  assert.equal(await p.evaluate(() => localStorage.getItem('ck-project-pending:recovery-test')), null);
  await modal(p);
  const copy = p.locator('.local-project').filter({ has: p.getByText('copy', { exact: true }) });
  p.once('dialog', d => d.dismiss());
  await copy.getByText('删除').click();
  assert.equal(await copy.count(), 1);
  p.once('dialog', d => d.accept());
  await copy.getByText('删除').click();
  await copy.waitFor({ state: 'detached' });
  await p.click('#closeProjects');
  await p.reload();
  await ready(p);
  assert.equal(await p.inputValue('#codeEditor'), 'recovered');
  console.log('PASS interrupted edit recovery, cancellation and explicit deletion');

  for (const width of [360, 768, 1366]) {
    await p.setViewportSize({ width, height: 730 });
    await modal(p);
    await p.locator('.local-project').first().waitFor();
    assert.ok(await p.locator('#projectsDialog').evaluate(d => d.scrollWidth <= d.clientWidth + 1));
    assert.ok(await p.locator('#saveProjectBtn').evaluate(b => b.getBoundingClientRect().right <= innerWidth));
    await p.click('#closeProjects');
  }
  await p.addInitScript(() => {
    const orig = IDBObjectStore.prototype.put;
    IDBObjectStore.prototype.put = function (...args) {
      if (this.name === 'projects') throw new DOMException('Storage full', 'QuotaExceededError');
      return orig.apply(this, args);
    };
  });
  await p.reload();
  await ready(p);
  await p.fill('#codeEditor', 'unsaved changes');
  await p.waitForSelector('#saveProjectBtn[data-state=failed]');
  await modal(p);
  await p.click('#newProject');
  assert.equal(await p.inputValue('#codeEditor'), 'unsaved changes');
  assert.equal(JSON.parse(await exportFile(p, '#exportProject')).files['sketch.ino'], 'unsaved changes');
  console.log('PASS narrow layouts and quota failure blocks replacement but still exports');
  const restricted = await context.newPage();
  await restricted.addInitScript(() => {
    Object.defineProperty(window, 'indexedDB', { get() { throw new DOMException('blocked', 'SecurityError'); } });
  });
  await restricted.goto(url);
  await ready(restricted);
  await restricted.fill('#codeEditor', 'portable even when offline');
  await restricted.waitForSelector('#saveProjectBtn[data-state=failed]');
  await modal(restricted);
  const backup = JSON.parse(await exportFile(restricted, '#exportProject'));
  assert.equal(backup.activeFile, 'pins.h');
  assert.equal(backup.files[backup.activeFile], 'portable even when offline');
  assert.equal(backup.files['sketch.ino'], '');
  console.log('PASS disabled storage still permits source backup');
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
