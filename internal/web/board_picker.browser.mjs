// Use the CI API without connecting hardware or submitting jobs.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { chromium } from 'playwright-core';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port <= 65535);
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
const page = await browser.newPage({ viewport: { width: 1366, height: 768 } });
const errors = [];
page.on('pageerror', error => errors.push(error.message));
page.setDefaultTimeout(7000);
const picker = page.locator('.bp-trigger');
const search = page.locator('.bp-search');
const grid = page.locator('.bp-section:not(.is-quick) .bp-card');
const current = () => page.inputValue('#boardSelect');
const d1 = 'esp8266:esp8266:d1_mini';
const nano = 'arduino:avr:nano';
const c3 = 'esp32:esp32:esp32c3';
const pico = 'arduino:mbed_rp2040:pico';
const options = () => page.locator('#boardSelect option').evaluateAll(nodes => nodes.map(n => n.value).sort());
const root = 'http://127.0.0.1:' + port + '/';
const unavailable = /当前环境不支持 ESP32 积木模式.*Core 3\.x/;
async function projectSnapshot() {
  await page.click('#projectsBtn');
  const [file] = await Promise.all([page.waitForEvent('download'), page.click('#exportProject')]);
  await page.keyboard.press('Escape');
  return JSON.parse(await readFile(await file.path(), 'utf8'));
}

let step = 'Core 4 only';
try {
  // Keep the same origin and IndexedDB when simulating a change in installed SDKs.
  let dual = false;
  await page.route('**/v1/boards', async route => {
    const response = await route.fetch();
    const json = await response.json();
    for (const b of json.boards.filter(b => b.base_fqbn.startsWith('esp32:'))) {
      b.default_core_version = '4.0.0';
      b.core_versions = [{ version: '4.0.0', label: 'Core 4.0.0' }];
      if (dual) b.core_versions.push({ version: '3.3.13', label: 'Core 3.3.13' });
    }
    await route.fulfill({ response, json });
  });
  await page.goto(root + '?board=' + c3);
  await page.waitForSelector('#boardSelect option', { state: 'attached' });
  const code = 'void setup() {}\nvoid loop() {} // keep me';
  await page.fill('#codeEditor', code);
  assert.equal(await page.inputValue('#codeEditor'), code);
  await page.click('#modeBlocksBtn');
  assert.match(await page.textContent('#toast'), unavailable);
  assert.equal(await page.getAttribute('#modeCodeBtn', 'aria-selected'), 'true');
  assert.equal(await page.inputValue('#coreSelect'), '4.0.0');
  assert.equal(await page.inputValue('#codeEditor'), code);
  await page.goto(root + '?board=' + c3 + '&mode=blocks');
  await page.locator('#toast').filter({ hasText: unavailable }).waitFor();
  assert.equal(await page.inputValue('#codeEditor'), code);
  await page.selectOption('#boardSelect', nano, { force: true });
  await page.click('#modeBlocksBtn');
  await page.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('void setup('));
  assert.deepEqual(await options(), ['arduino:avr:mega', 'arduino:avr:nano', 'arduino:avr:uno']);
  await page.click('#modeCodeBtn');
  assert.equal(await page.inputValue('#codeEditor'), code);

  step = 'Core 4 default with 3.x installed';
  dual = true;
  await page.goto(root + '?board=' + c3);
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  await page.fill('#codeEditor', '');
  await page.click('#modeBlocksBtn');
  await page.locator('#toast').filter({ hasText: '已自动切换至 Core 3.3.13' }).waitFor();
  assert.equal(await page.inputValue('#coreSelect'), '3.3.13');
  await page.waitForSelector('#saveProjectBtn[data-state=saved]', { state: 'attached' });
  const original = await projectSnapshot();
  assert.equal(original.editorMode, 'blocks');
  assert(original.blocksWorkspace?.blocks);

  step = 'restore and reopen blocks after removing 3.x';
  dual = false;
  await page.reload();
  await page.locator('#toast').filter({ hasText: unavailable }).waitFor();
  assert.equal(await page.getAttribute('#modeCodeBtn', 'aria-selected'), 'true');
  assert.equal(await page.inputValue('#codeEditor'), original.files['sketch.ino']);
  await page.click('#projectsBtn');
  await page.click('#newProject');
  await page.click('#projectsBtn');
  await page.locator('.local-project').getByText('打开', { exact: true }).click();
  await page.locator('#toast').filter({ hasText: unavailable }).waitFor();
  const reopened = await projectSnapshot();
  assert.deepEqual(reopened.blocksWorkspace, original.blocksWorkspace);
  assert.deepEqual(reopened.files, original.files);

  step = 'restore the saved blocks project when Core 3.x returns';
  dual = true;
  await page.reload();
  await page.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('void setup('));
  assert.equal(await page.getAttribute('#modeBlocksBtn', 'aria-selected'), 'true');
  assert.equal(await page.inputValue('#coreSelect'), '3.3.13');
  await page.click('#modeCodeBtn');
  await page.waitForSelector('#saveProjectBtn[data-state=saved]', { state: 'attached' });

  step = 'direct link';
  await page.goto(root + '?board=' + nano);
  await page.waitForSelector('#boardSelect option', { state: 'attached' });
  assert.equal(await current(), nano);
  assert.match(await picker.innerText(), /Nano/);
  await picker.click();
  const ids = await grid.evaluateAll(cards => cards.map(card => card.dataset.fqbn));
  assert.equal(new Set(ids).size, 27);
  assert.equal(ids.length, 27);
  step = 'keyboard and favorites';
  await page.locator('.bp-fam-btn', { hasText: 'Arduino AVR' }).press('Enter');
  assert.equal(await grid.count(), 6);
  await search.fill('D1');
  assert.equal(await grid.count(), 1);
  assert.equal(await grid.first().getAttribute('data-fqbn'), d1);
  await page.locator('.bp-pin-btn').press('Enter');
  assert.equal(await current(), nano);
  assert(await search.isVisible());
  await page.locator('.bp-close').press('Enter');
  assert.equal(await current(), nano);
  await picker.click();
  assert.equal(await page.locator('.is-quick .bp-card').first().getAttribute('data-fqbn'), d1);
  await search.fill('D1');
  await search.press('Enter');
  assert.equal(await current(), d1);
  await page.locator('.resource-tabs [data-resource="builtin"]').click();
  assert.match(await page.textContent('#libSource'), /ESP8266/);
  for (const id of ids) {
    step = id;
    await picker.click();
    const card = page.locator('.bp-section:not(.is-quick) .bp-card[data-fqbn="' + id + '"]');
    const badge = await card.locator('.bp-card-tag').innerText();
    await card.click();
    assert.equal(await current(), id);
    assert((await page.textContent('#fqbnPreview')).startsWith(id));
    assert.equal(await page.locator('#flashBtn span').textContent(), badge.startsWith('下载') ? badge : '烧录');
    if (id === pico) assert.match(await page.textContent('#libSource'), /Pico/);
    if (id.includes('renesas_uno')) assert.match(await page.textContent('#libSource'), /UNO R4/);
  }
  step = 'block profile isolation';
  const supported = [
    ...['uno', 'nano', 'mega'].map(id => 'arduino:avr:' + id),
    ...['esp32', 'esp32c3', 'esp32c5', 'esp32c6', 'esp32s2', 'esp32s3'].map(id => 'esp32:esp32:' + id),
  ].sort();
  await page.selectOption('#boardSelect', nano, { force: true });
  await page.click('#modeBlocksBtn');
  await page.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('void setup('));
  await page.click('#blocksAllCategories');
  assert(await page.locator('.blocklyToolboxCategory').count() >= 10);
  assert.doesNotMatch(await page.textContent('#blocklyDiv'), /ESP32 物联网/);
  assert.deepEqual(await options(), supported);
  await picker.click();
  assert.equal(await page.innerText('.bp-count'), '9 款');
  assert.deepEqual(await grid.evaluateAll(nodes => nodes.map(n => n.dataset.fqbn).sort()), supported);
  assert.equal(await page.locator('.bp-card[data-fqbn="' + d1 + '"]').count(), 0);
  assert.equal(await page.locator('.bp-fam-btn').count(), 3);
  for (const q of ['D1', 'XIAO', 'Micro', 'Pico', '蓝丸', 'UNO R4']) {
    await search.fill(q);
    assert.equal(await grid.count(), 0, q);
    await search.press('Enter');
    assert.equal(await current(), nano);
  }
  await search.fill('C3');
  await search.press('Enter');
  assert.equal(await current(), c3);
  assert.match(await picker.innerText(), /ESP32-C3/);
  assert.match(await page.textContent('#blocklyDiv'), /ESP32 物联网/);
  await page.evaluate(id => {
    const select = document.querySelector('#boardSelect');
    select.add(new Option('Pico', id));
    select.value = id;
    select.dispatchEvent(new Event('change'));
  }, pico);
  assert.equal(await current(), c3);
  assert.deepEqual(await options(), supported);
  await page.click('#modeCodeBtn');
  assert.deepEqual(await options(), [...ids].sort());
  const source = await page.inputValue('#codeEditor');
  await page.selectOption('#boardSelect', pico, { force: true });
  assert(await page.isDisabled('#modeBlocksBtn'));
  assert.equal(await page.inputValue('#codeEditor'), source);
  await picker.click();
  assert.equal(await page.locator('.is-quick .bp-card[data-fqbn="' + d1 + '"]').count(), 1);
  await page.click('.bp-close');
  step = 'code-only board link requesting blocks';
  await page.goto('http://127.0.0.1:' + port + '/?board=' + d1 + '&mode=blocks');
  await page.waitForSelector('#boardSelect option', { state: 'attached' });
  assert.equal(await current(), d1);
  assert(await page.isDisabled('#modeBlocksBtn'));
  assert.equal(await page.getAttribute('#modeCodeBtn', 'aria-selected'), 'true');
  assert.deepEqual(await options(), [...ids].sort());
  step = 'keyboard during write lock';
  await page.evaluate(() => { document.querySelector('.top-center').inert = true; });
  await page.keyboard.press('Control+Shift+b');
  assert(!await search.isVisible());
  await page.evaluate(() => {
    document.querySelector('.top-center').inert = false;
    Object.defineProperty(window, 'showDirectoryPicker', { value: undefined });
    Object.defineProperty(navigator, 'serial', { value: undefined });
  });
  step = 'mobile picker and download fallback';
  await page.setViewportSize({ width: 360, height: 760 });
  await picker.click();
  assert(await grid.evaluateAll(cards => cards.every(c => c.scrollWidth <= c.clientWidth + 1)));
  await search.fill('树莓派');
  await page.setViewportSize({ width: 360, height: 340 });
  assert.equal(await grid.locator('.bp-card-tag').innerText(), '下载 UF2');
  await grid.click();
  assert.equal(await current(), pico);
  assert.equal(await page.locator('#flashBtn span').textContent(), '下载 UF2');
  assert.deepEqual(errors, []);
} catch (err) {
  console.error('::error::' + JSON.stringify({ step, errors, message: err.message.slice(0, 700) }));
  throw err;
} finally {
  await browser.close();
}
