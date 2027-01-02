// Run against the isolated CI API with both ESP32 cores. Never enqueue a job.
import assert from 'node:assert/strict';
import { chromium } from 'playwright-core';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port <= 65535);
const root = 'http://127.0.0.1:' + port + '/';
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
const s3 = 'esp32:esp32:esp32s3';
const uno = 'arduino:avr:uno';
const files = { 'sketch.ino': 'void setup() { Serial.begin(115200); }\nvoid loop() {}' };
const boardOptions = { FlashSize: '16M', PartitionScheme: 'zigbee_zczr_16MB' };
const errors = [];

async function editor() {
  const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
  page.setDefaultTimeout(8000);
  page.on('pageerror', error => errors.push(error.message));
  await page.route('**/v1/jobs*', route => route.fulfill({ status: 400, json: { error: 'test capture' } }));
  return page;
}

async function compile(page) {
  const [req] = await Promise.all([
    page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname === '/v1/jobs'),
    page.click('#compileBtn'),
  ]);
  await page.waitForSelector('#compileBtn:enabled');
  await page.waitForSelector('#saveProjectBtn[data-state=saved]', { state: 'attached' });
  return req.postDataJSON();
}

async function openBlocks(page) {
  await page.click('#modeBlocksBtn');
  await page.waitForSelector('#blocksUnsyncedBanner:visible');
  await page.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('void setup('));
}

async function checkShareLink() {
  const page = await editor();
  let releaseLibraries;
  const pending = new Promise(resolve => { releaseLibraries = resolve; });
  await page.route('**/v1/libraries', async route => { await pending; await route.continue(); }, { times: 1 });
  await page.goto(root + '?board=' + uno + '&source=class#lesson');
  await page.waitForSelector('#boardSelect option', { state: 'attached' });
  assert.equal(await page.inputValue('#boardSelect'), uno);
  releaseLibraries();
  assert.equal(page.url(), root + '?source=class#lesson');
  await page.selectOption('#boardSelect', s3, { force: true });
  await page.fill('#codeEditor', files['sketch.ino']);
  await page.press('#codeEditor', 'Control+s');
  const saved = await compile(page);
  assert.equal(saved.fqbn, s3);
  await page.reload();
  await page.waitForSelector('#boardSelect option', { state: 'attached' });
  assert.deepEqual(await compile(page), saved, 'a shared board must not override the saved target');
  assert.equal(page.url(), root + '?source=class#lesson');
  await page.close();
}

async function checkProtectedTarget() {
  const page = await editor();
  await page.addInitScript(data => {
    localStorage.setItem('acbe_cloud_ide_v1', JSON.stringify(data));
  }, { fqbn: s3, coreVersion: '4.0.0', boardOptions, files, standardLink: true });
  await page.goto(root);
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  const original = await compile(page);
  assert.deepEqual(original, { fqbn: s3, core_version: '4.0.0', board_options: boardOptions,
    files, standard_link: true, no_cache: false });

  await openBlocks(page);
  await page.click('#blocksUnsyncedBanner');
  await page.click('#blocksKeepCodeBtn');
  assert.deepEqual(await compile(page), original, 'return to original sketch');
  await page.reload();
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  assert.deepEqual(await compile(page), original, 'reload after returning');

  await openBlocks(page);
  await page.click('#modeBlocksBtn');
  const draft = await compile(page);
  assert.equal(draft.core_version, '3.3.13');
  assert.equal(draft.board_options?.PartitionScheme, undefined);
  assert.notDeepEqual(draft.files, original.files);
  await page.selectOption('#boardSelect', uno, { force: true });
  assert.equal((await compile(page)).fqbn, uno);
  await page.click('#modeCodeBtn');
  assert.deepEqual(await compile(page), original, 'temporary board changes');

  await openBlocks(page);
  await page.click('#toggleOptsBtn');
  await page.click('#resetOptsBtn');
  await page.click('#closeOptsBtn');
  await compile(page);
  await page.reload();
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  assert.deepEqual(await compile(page), original, 'reload during a protected blocks draft');

  await openBlocks(page);
  await page.selectOption('#boardSelect', uno, { force: true });
  await page.click('#projectsBtn');
  await page.click('#newProject');
  await page.waitForSelector('#projectsDialog', { state: 'hidden' });
  assert.equal((await compile(page)).fqbn, s3, 'new project must not inherit the temporary board');
  await page.selectOption('#boardSelect', uno, { force: true });
  assert.equal((await compile(page)).fqbn, uno);
  await page.click('#projectsBtn');
  await page.locator('.local-project').getByText('打开', { exact: true }).click();
  await page.waitForSelector('#projectsDialog', { state: 'hidden' });
  assert.deepEqual(await compile(page), original, 'reopening a protected project');

  await page.route('**/static/blocks-studio.mjs*', route => route.abort());
  await page.goto(root + '?mode=blocks');
  await page.waitForSelector('#toast.show');
  assert.equal(await page.getAttribute('#modeCodeBtn', 'aria-selected'), 'true');
  assert.deepEqual(await compile(page), original, 'Blockly failed to load');
  await page.unroute('**/static/blocks-studio.mjs*');
  await page.reload();
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  assert.equal(page.url(), root);

  await openBlocks(page);
  await page.click('#blocksUnsyncedBanner');
  await page.click('#blocksAdoptBtn');
  await page.click('#modeSwitchOverwriteBtn');
  await page.click('#modeCodeBtn');
  const adopted = await compile(page);
  assert.equal(adopted.core_version, '3.3.13');
  assert.equal(adopted.board_options?.PartitionScheme, undefined);
  assert.notDeepEqual(adopted.files, original.files);
  await page.close();
}

try {
  const results = await Promise.allSettled([checkShareLink(), checkProtectedTarget()]);
  const failures = results.filter(r => r.status === 'rejected').map(r => r.reason);
  if (failures.length) throw new AggregateError(failures, 'editor target regression');
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
