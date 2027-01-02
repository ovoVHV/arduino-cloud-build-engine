// Run against the isolated CI API with both ESP32 cores. Never enqueue a job.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { chromium } from 'playwright-core';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port <= 65535);
const root = 'http://127.0.0.1:' + port + '/';
const altPort = Number(process.env.STUDIO_TEST_ALT_PORT);
assert(Number.isInteger(altPort) && altPort > 1024 && altPort <= 65535 && altPort !== port);
const altRoot = 'http://127.0.0.1:' + altPort + '/';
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
  const blocks = await page.isVisible('#blocksArea');
  if (blocks) await page.click('#mobileMoreBtn');
  const [req] = await Promise.all([
    page.waitForRequest(r => r.method() === 'POST' && new URL(r.url()).pathname === '/v1/jobs'),
    page.click(blocks ? '#blocksCompileBtn' : '#compileBtn'),
  ]);
  await page.waitForSelector('#compileBtn:enabled', { state: 'attached' });
  await page.waitForSelector('#saveProjectBtn[data-state=saved]', { state: 'attached' });
  return req.postDataJSON();
}

async function openBlocks(page) {
  await page.click('#modeBlocksBtn');
  await page.waitForSelector('#blocksUnsyncedBanner:visible');
  await page.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('void setup('));
}

async function exportBackup(page) {
  await page.click('#projectsBtn');
  const [file] = await Promise.all([page.waitForEvent('download'), page.click('#exportProject')]);
  await page.keyboard.press('Escape');
  assert.match(file.suggestedFilename(), /\.ckproj\.json$/);
  return { name: file.suggestedFilename(), mimeType: 'application/json', buffer: await readFile(await file.path()) };
}

async function importBackup(page, file, reject = false) {
  await page.click('#projectsBtn');
  await page.setInputFiles('#projectInput', file);
  await page.waitForSelector('#projectsDialog:not([open]), #projectMessage.error', { state: 'attached' });
  const message = await page.textContent('#projectMessage');
  assert.equal(await page.isVisible('#projectsDialog'), reject, message || 'unexpected import result');
  if (reject) {
    assert.match(message, /不支持的配置/);
    await page.keyboard.press('Escape');
  }
}

async function checkBackupRoundTrip() {
  const page = await editor();
  await page.goto(root + '?board=' + s3);
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  assert.equal(await page.inputValue('#coreSelect'), '3.3.13');
  await page.click('#projectsBtn');
  await page.click('#newProject');
  await page.fill('#codeEditor', files['sketch.ino']);
  await page.click('#toggleOptsBtn');
  await page.locator('.core-seg-btn', { hasText: '4.0.0' }).click();
  for (const [label, name] of [['Flash 容量', /^16MB/], ['分区方案', /Zigbee ZCZR 16MB with SPIFFS/]]) {
    await page.locator('#optionsGrid .opt-row', { hasText: label }).locator('.csel-trigger').click();
    await page.getByRole('option', { name }).click();
  }
  await page.click('#closeOptsBtn');
  await page.press('#codeEditor', 'Control+s');
  await page.waitForSelector('#saveProjectBtn[data-state=saved]', { state: 'attached' });
  const expected = { fqbn: s3, core_version: '4.0.0', board_options: boardOptions, files, no_cache: false };
  await page.reload();
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  assert.deepEqual(await compile(page), expected);
  const backup = await exportBackup(page);
  await importBackup(page, backup);
  assert.deepEqual(await compile(page), expected, 'import on the original server');

  const other = await editor();
  await other.goto(altRoot + '?board=' + s3);
  await other.waitForSelector('#coreSelect option', { state: 'attached' });
  assert.equal(await other.inputValue('#coreSelect'), '4.0.0');
  await importBackup(other, backup);
  assert.deepEqual(await compile(other), expected, 'migration to a Core 4 default');
  const returned = await exportBackup(other);
  assert.deepEqual(JSON.parse(returned.buffer), JSON.parse(backup.buffer));
  const invalid = { ...JSON.parse(backup.buffer), coreVersion: '3.3.13' };
  await importBackup(other, { ...backup, buffer: Buffer.from(JSON.stringify(invalid)) }, true);
  assert.deepEqual(await compile(other), expected, 'invalid import must leave the open project alone');
  await other.close();

  await page.selectOption('#boardSelect', uno, { force: true });
  await importBackup(page, returned);
  await openBlocks(page);
  await page.click('#modeCodeBtn');
  assert.deepEqual(await compile(page), expected, 'migration back and return from blocks');
  await page.close();
}

async function checkBlockPinRoundTrip() {
  const page = await editor();
  const c3 = 'esp32:esp32:esp32c3';
  page.on('console', msg => {
    if (msg.text().includes("Cannot set the dropdown's value")) errors.push(msg.text());
  });
  await page.addInitScript(() => {
    window.picks = 0;
    Object.defineProperty(navigator, 'serial', { configurable: true, value: Object.assign(new EventTarget(), {
      getPorts: async () => [],
      requestPort: async () => { window.picks++; throw new DOMException('test', 'NotFoundError'); },
    }) });
  });
  const board = fqbn => page.selectOption('#boardSelect', fqbn, { force: true });
  const pins = () => page.evaluate(() => {
    const values = {};
    for (const b of Blockly.getMainWorkspace().getAllBlocks(false)) {
      for (const input of b.inputList) for (const f of input.fieldRow) {
        if (f.pinKind) values[b.id + ':' + f.name] = f.getValue();
      }
    }
    return values;
  });
  const checkConflict = async () => {
    await page.waitForSelector('#flashNotice.pin-conflict');
    assert.match(await page.innerText('#flashNotice'), /17.*重选.*不能烧录/);
    const marked = page.locator('#blocklyDiv .ck-pin-conflict');
    assert.equal(await marked.count(), 1);
    assert.match(await marked.textContent(), /17/);
    assert.equal(await marked.locator('.blocklyFieldRect').evaluate(el => getComputedStyle(el).fill), 'rgb(185, 28, 28)');
    assert.ok(await page.isDisabled('#flashBtn'));
    // Exercise the handler independently of the disabled button, as a retry action would.
    await page.evaluate(() => document.querySelector('#flashBtn').onclick());
    assert.equal(await page.evaluate(() => window.picks), 0);
  };

  await page.goto(root + '?board=' + s3);
  await page.waitForSelector('#coreSelect option', { state: 'attached' });
  await page.click('#projectsBtn');
  await page.click('#newProject');
  await page.click('#modeBlocksBtn');
  await page.waitForFunction(() => document.querySelector('#blocksCodePreview').textContent.includes('digitalWrite(2, LOW)'));
  await page.evaluate(() => {
    const low = Blockly.getMainWorkspace().getBlocksByType('ck_digital_write').find(b => b.getFieldValue('STATE') === 'LOW');
    low.setFieldValue('17', 'PIN');
  });
  const expected = await pins();
  assert.deepEqual(Object.values(expected).sort(), ['17', '2']);
  await board(c3);
  await page.keyboard.press('Control+s');
  await page.waitForSelector('#saveProjectBtn[data-state=saved]', { state: 'attached' });
  const backup = await exportBackup(page);
  const original = await compile(page);
  assert.equal(original.fqbn, c3);
  assert.match(original.files['sketch.ino'], /digitalWrite\(2, HIGH\);[\s\S]*digitalWrite\(17, LOW\);/);
  await checkConflict();
  await page.reload();
  await checkConflict();
  assert.deepEqual(await pins(), expected, 'saved pin fields after refresh');
  assert.deepEqual(await compile(page), original);
  await board(s3);
  await page.waitForSelector('#flashBtn:enabled');
  assert.equal(await page.locator('.ck-pin-conflict').count(), 0);
  await importBackup(page, backup);
  await checkConflict();
  assert.deepEqual(await pins(), expected, 'all pin fields after importing the original backup');
  assert.deepEqual(await compile(page), original);
  await page.click('#blocksFitBtn');
  await page.locator('#blocklyDiv .ck-pin-conflict').click();
  await page.locator('.blocklyMenuItem').filter({ hasText: /^GPIO 4$/ }).click();
  await page.waitForSelector('#flashBtn:enabled');
  assert.equal(await page.locator('.ck-pin-conflict').count(), 0);
  assert.match((await compile(page)).files['sketch.ino'], /digitalWrite\(4, LOW\);/);
  await page.click('#blocksUndoBtn');
  await checkConflict();
  assert.deepEqual(await pins(), expected, 'undo must restore the conflicting pin');
  await page.click('#blocksRedoBtn');
  await page.waitForSelector('#flashBtn:enabled');
  await checkClassicPinModes(page, backup);
  await page.close();
}

async function checkClassicPinModes(page, backup) {
  const project = JSON.parse(backup.buffer);
  project.fqbn = 'esp32:esp32:esp32';
  project.blocksWorkspace.blocks.blocks = [{
    type: 'ck_setup', x: 28, y: 28, inputs: { DO: { block: {
      type: 'ck_pin_mode', fields: { PIN: '34', MODE: 'INPUT' },
      next: { block: { type: 'ck_digital_write', fields: { PIN: '2', STATE: 'LOW' } } },
    } } },
  }];
  await importBackup(page, { ...backup, buffer: Buffer.from(JSON.stringify(project)) });
  const waitForMode = mode => page.waitForFunction(mode =>
    document.querySelector('#blocksCodePreview').textContent.includes('pinMode(34, ' + mode + ');'), mode);
  await waitForMode('INPUT');
  await page.waitForSelector('#flashBtn:enabled');
  const choices = await page.evaluate(() => {
    const pins = type => Blockly.getMainWorkspace().getBlocksByType(type)[0].getField('PIN')
      .getOptions(false).map(([, value]) => value).filter(v => v === '34' || v === '35');
    return [pins('ck_pin_mode'), pins('ck_digital_write')];
  });
  assert.deepEqual(choices, [['34', '35'], []]);
  for (const mode of ['OUTPUT', 'INPUT_PULLUP', 'INPUT']) {
    await page.evaluate(mode => Blockly.getMainWorkspace().getBlocksByType('ck_pin_mode')[0]
      .setFieldValue(mode, 'MODE'), mode);
    await waitForMode(mode);
    if (mode === 'INPUT') {
      await page.waitForSelector('#flashBtn:enabled');
      assert.equal(await page.locator('.ck-pin-conflict').count(), 0);
    } else {
      await page.waitForSelector('#flashBtn:disabled');
      assert.match(await page.innerText('#flashNotice'), /GPIO 34.*仅输入.*无内部上拉/);
      assert.match(await page.locator('.ck-pin-conflict').textContent(), /34.*待重选/);
      await page.evaluate(() => document.querySelector('#flashBtn').onclick());
      assert.equal(await page.evaluate(() => window.picks), 0);
    }
  }
  // A legacy output must remain visible for repair even though new menus omit it.
  await page.evaluate(() => Blockly.getMainWorkspace().getBlocksByType('ck_digital_write')[0].setFieldValue('35', 'PIN'));
  await page.waitForSelector('#flashBtn:disabled');
  await page.keyboard.press('Control+s');
  await page.waitForSelector('#saveProjectBtn[data-state=saved]', { state: 'attached' });
  await page.reload();
  await page.waitForSelector('#flashNotice.pin-conflict');
  assert.match(await page.innerText('#flashNotice'), /GPIO 35.*仅输入/);
  assert.match(await page.textContent('#blocksCodePreview'), /digitalWrite\(35, LOW\);/);
  assert.ok(await page.isDisabled('#flashBtn'));
  await page.evaluate(() => document.querySelector('#flashBtn').onclick());
  assert.equal(await page.evaluate(() => window.picks), 0);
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
  await page.click('#mobileMoreBtn');
  await page.click('#blocksOptionsBtn');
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
  await checkBlockPinRoundTrip();
  await checkBackupRoundTrip();
  const results = await Promise.allSettled([checkShareLink(), checkProtectedTarget()]);
  const failures = results.filter(r => r.status === 'rejected').map(r => r.reason);
  if (failures.length) throw new AggregateError(failures, 'editor target regression');
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
