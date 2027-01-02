// Exercise the actual Blockly UI. Capture compile requests without queuing a build.
import assert from 'node:assert/strict';
import { chromium } from 'playwright-core';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port <= 65535);
const root = 'http://127.0.0.1:' + port + '/';
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN });
const errors = [];
const s3 = 'esp32:esp32:esp32s3', uno = 'arduino:avr:uno';

async function editor(width, height) {
  const page = await browser.newPage({ viewport: { width, height } });
  page.setDefaultTimeout(8000);
  page.on('pageerror', error => errors.push(error.message));
  page.on('console', msg => {
    if (/Cannot set the dropdown/.test(msg.text())) errors.push(msg.text());
  });
  await page.route('**/v1/jobs*', route => route.fulfill({ status: 400, json: { error: 'capture' } }));
  return page;
}

async function compile(page) {
  const blocks = await page.isVisible('#blocksArea');
  if (blocks) await page.click('#mobileMoreBtn');
  const [req] = await Promise.all([
    page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname === '/v1/jobs'),
    page.click(blocks ? '#blocksCompileBtn' : '#compileBtn'),
  ]);
  await page.waitForSelector('#compileBtn:enabled', { state: 'attached' });
  return req.postDataJSON();
}

async function checkRail(page) {
  await page.waitForSelector('.blocklyToolboxCategoryIcon svg');
  const icons = await page.locator('.blocklyToolboxCategory').evaluateAll(rows => rows.map(row => {
    const icon = row.querySelector('svg');
    return !!icon && getComputedStyle(icon).visibility === 'visible' && icon.getBoundingClientRect().width >= 16;
  }));
  assert(icons.length >= 6 && icons.every(Boolean));
  for (const id of ['blocksCanvasBar', 'boardPicker', 'flashBtn', 'mobileMoreBtn', 'blockLibraryBtn']) {
    const bounds = await page.locator('#' + id).boundingBox();
    assert(bounds && bounds.x >= -1 && bounds.x + bounds.width <= page.viewportSize().width + 1, id);
  }
}

async function open(page, query) {
  await page.click('#blockLibraryBtn');
  await page.waitForSelector('#blockLibrary[open]');
  await page.fill('#blQuery', query);
}

async function desktop() {
  const page = await editor(1440, 900);
  await page.goto(root + '?board=' + s3);
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  await page.fill('#codeEditor', 'void setup(){Serial.begin(9600);}\nvoid loop(){}');
  await page.press('#codeEditor', 'Control+s');
  const original = await compile(page);
  await page.click('#modeBlocksBtn');
  await page.waitForSelector('#blocksUnsyncedBanner');
  await checkRail(page);
  assert.equal(await page.locator('.blocklyToolboxCategory').count(), 6);
  await page.click('#blocksAllCategories');
  assert(await page.locator('.blocklyToolboxCategory').count() >= 10);
  await page.click('#blocksAllCategories');
  assert.equal(await page.locator('.blocklyToolboxCategory').count(), 6);
  await page.click('#mobileMoreBtn');
  await page.click('#mobThemeBtn');
  await checkRail(page);
  await open(page, 'Adafruit_INA219.h');
  assert.equal(await page.locator('.bl-item').count(), 1);
  await page.click('.bl-star');
  await page.press('#blQuery', 'Enter');
  await page.waitForSelector('#blockLibrary', { state: 'hidden' });
  assert.equal(await page.inputValue('#blocksSearchInput'), 'INA219');
  await page.waitForSelector('.blocklyFlyout .blocklyDraggable');
  await page.waitForSelector('.blocklyToolboxCategory[title="INA219"]');
  await page.click('.blocklyToolboxCategory[title="控制"]');
  await page.waitForFunction(() => !document.querySelector('#blocksSearchInput').value);
  const search = page.locator('#blocksSearchInput');
  await search.evaluate(el => {
    el.dispatchEvent(new CompositionEvent('compositionstart', { bubbles: true }));
    el.value = '没有这种模块1234';
    el.dispatchEvent(new InputEvent('input', { bubbles: true, isComposing: true }));
  });
  await search.dispatchEvent('compositionend');
  await page.locator('.blocklyFlyout:visible', { hasText: '没有匹配' }).waitFor();
  await page.press('#blocksSearchInput', 'Escape');
  await page.locator('.blocklyFlyout:visible').waitFor({ state: 'hidden' });
  await page.fill('#blocksSearchInput', 'Adafruit_ADS1X15.h');
  await page.waitForSelector('.blocklyFlyout .blocklyDraggable');
  await page.click('#blocksSearchClear');
  await open(page, 'PubSubClient.h');
  assert.equal(await page.locator('.bl-item').count(), 1);
  await page.click('#blClose');
  await page.selectOption('#boardSelect', uno, { force: true });
  await open(page, 'PubSubClient.h');
  assert.equal(await page.locator('.bl-item').count(), 0);
  assert.match(await page.innerText('#blBoard'), /Uno/);
  await page.fill('#blQuery', 'Adafruit_SH110X.h');
  await page.click('.bl-example');
  await page.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('Adafruit_SH110X.h'));
  const sample = await compile(page);
  assert.equal(sample.fqbn, uno);
  assert.match(sample.files['sketch.ino'], /Adafruit_SH1106G/);
  await page.click('#blockCheck');
  assert.equal(await page.locator('#blockDevices .wire-row').count(), 1);
  assert.match(await page.innerText('#blockDevices'), /SDA=A4/);
  assert.match(await page.innerText('#blockDevices'), /Adafruit_SH110X.h/);
  await page.click('#blockDevices .wire-row');
  await page.waitForSelector('.blocklySelected');
  await page.click('#panelCode');
  assert(await page.isVisible('#blocksCodePreview'));
  await page.reload();
  await checkRail(page);
  await page.waitForSelector('.blocklyToolboxCategory[title="OLED 图形屏"]');
  assert.deepEqual(await compile(page), sample);
  await open(page, '');
  await page.getByRole('button', { name: '收藏', exact: true }).click();
  assert.equal(await page.locator('.bl-item').count(), 1);
  assert.match(await page.innerText('.bl-item'), /INA219/);
  await page.click('#blClose');
  await page.click('#projectsBtn');
  await page.locator('.local-project').getByText('打开', { exact: true }).click();
  await page.waitForSelector('#projectsDialog', { state: 'hidden' });
  assert.deepEqual(await compile(page), original);
  await page.click('#modeBlocksBtn');
  await open(page, 'FastLED');
  await page.click('.bl-example');
  await page.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('FastLED.h'));
  await page.selectOption('#boardSelect', uno, { force: true });
  await page.waitForSelector('#blockCheck.invalid');
  assert(await page.isDisabled('#flashBtn'));
  await page.click('#blockCheck');
  assert.match(await page.innerText('.wire-row.invalid'), /48/);
  await page.selectOption('#boardSelect', s3, { force: true });
  await page.waitForSelector('#flashBtn:enabled');
  assert.equal(await page.locator('#blockCheck.invalid').count(), 0);
  await page.close();
}

async function smallScreen(width, height) {
  const page = await editor(width, height);
  await page.goto(root + '?mode=blocks');
  await checkRail(page);
  assert.equal(await page.isVisible('#blocksUnsyncedBanner'), false);
  assert.equal(await page.isVisible('#blocksCodePane'), false);
  assert.equal(await page.isVisible('#buildPane'), false);
  assert.equal(await page.isVisible('#compileBtn'), false);
  assert.equal(await page.innerText('#flashBtn'), '上传运行');
  assert.equal(await page.innerText('#portBtnText'), '连接设备');
  await page.click('#blocksCodeToggleBtn');
  assert(await page.isVisible('#blocksCodePreview'));
  await page.click('#blocksCloseCodeBtn');
  await open(page, 'FastLED.h');
  const dialog = await page.locator('#blockLibrary').boundingBox();
  assert(dialog.x >= 0 && dialog.y >= 0 && dialog.x + dialog.width <= width && dialog.y + dialog.height <= height);
  assert(await page.locator('#blocksCanvasBar').evaluate(bar => bar.scrollWidth <= bar.clientWidth));
  await page.click('.bl-pick');
  await page.waitForSelector('.blocklyFlyout .blocklyDraggable');
  await page.click('#blocksSearchClear');
  await page.click('#blockCheck');
  const canvas = await page.locator('#blocklyDiv').boundingBox();
  const panel = await page.locator('#blocksCodePane').boundingBox();
  assert(canvas.y + canvas.height <= panel.y + 1);
  await page.click('#blocksCloseCodeBtn');
  await page.waitForSelector('#blocksCodePane', { state: 'hidden' });
  await page.close();
}

try {
  await desktop();
  const page = await editor(1366, 768);
  await page.goto(root + '?board=' + s3 + '&mode=blocks');
  await checkRail(page);
  assert.equal(await page.isVisible('#blocksCodePane'), false);
  assert.equal(await page.isVisible('#buildPane'), false);
  assert.equal(await page.isVisible('#blocksUnsyncedBanner'), false);
  await page.click('#mobileMoreBtn');
  await page.click('#blocksOptionsBtn');
  await page.waitForSelector('#optionsDrawer.open');
  await page.click('#closeOptsBtn');
  await page.click('#projectsBtn');
  await page.click('#newProject');
  await page.waitForSelector('#projectsDialog', { state: 'hidden' });
  await checkRail(page);
  await page.waitForSelector('#blocksSaved[data-state=saved]');
  const input = await compile(page);
  await page.waitForSelector('#buildPane');
  await page.click('#blocksOutput');
  assert.equal(await page.isVisible('#buildPane'), false);
  assert.doesNotMatch(input.files['sketch.ino'], /Serial/);
  assert.match(input.files['sketch.ino'], /delay\(500\);/);
  await page.reload();
  await checkRail(page);
  assert.deepEqual(await compile(page), input);
  await page.close();
  await smallScreen(390, 844);
  await smallScreen(320, 740);
  await smallScreen(844, 390);
  assert.deepEqual(errors, []);
  console.log('Block modules, keyboard, saved projects, board changes, conflict checks and mobile layout passed.');
} finally {
  await browser.close();
}
