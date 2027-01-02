// Disposable loopback API only. No physical device, production jobs or serial permissions.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { chromium } from 'playwright-core';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port <= 65535);
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
try {
  const p = await browser.newPage({ viewport: { width: 1366, height: 768 } });
  p.setDefaultTimeout(6000);
  const errors = [];
  p.on('pageerror', e => errors.push(e.message));
  const transmitted = [];
  p.on('request', req => { if (req.postData()) transmitted.push(req.postData()); });
  await p.addInitScript(() => {
    const sim = window.sim = { picks: 0, device: 0, sessions: [], writes: [], locked: [] };
    const devices = [0, 1].map(id => ({
      getInfo: () => ({ usbVendorId: id ? 0x10c4 : 0x1a86, usbProductId: id ? 0xea60 : 0x7523 }),
      async open({ baudRate }) {
        if (sim.occupied) throw new DOMException('Failed to open', 'NetworkError');
        sim.sessions.push([id, baudRate]);
        this.readable = new ReadableStream({ start(c) { sim.input = c; } });
        this.writable = sim.noWriter ? null : new WritableStream({
          async write(data) {
            if (sim.hold) await new Promise(resolve => { sim.resolve = resolve; });
            if (sim.fail) throw new Error('模拟发送错误');
            sim.writes.push([id, ...data]);
          },
        });
      },
      async setSignals() {},
      async close() { sim.locked.push(this.readable.locked || !!this.writable?.locked); },
    }));
    navigator.serial.getPorts = async () => [];
    navigator.serial.requestPort = async () => {
      sim.picks++;
      if (sim.cancel) throw new DOMException('Cancelled', 'NotFoundError');
      return devices[sim.device];
    };
  });

  const click = selector => p.click(selector);
  const connected = () => p.waitForSelector('#serialSendBtn:enabled');
  const receive = text => p.evaluate(s => sim.input.enqueue(new TextEncoder().encode(s)), text);
  const send = async s => {
    await p.fill('#serialInput', s);
    await p.press('#serialInput', 'Enter');
  };
  await p.goto('http://127.0.0.1:' + port);
  await p.waitForSelector('#boardSelect option', { state: 'attached' });
  await click('#tabSerialBtn');
  await click('#serialConnectBtn');
  await connected();
  assert(await p.locator('.serial-line.sys b').first().evaluate(el =>
    el.clientHeight <= parseFloat(getComputedStyle(el).lineHeight) + 1 && el.scrollWidth <= el.clientWidth));
  await p.evaluate(() => {
    const data = new TextEncoder().encode('串口测试\r\n');
    sim.input.enqueue(data.slice(0, 2));
    sim.input.enqueue(data.slice(2));
  });
  await p.locator('.serial-line.rx', { hasText: '串口测试' }).waitFor();
  assert.equal(await p.innerText('#serialRx'), '14 B');
  await click('[data-view=hex]');
  await p.locator('.serial-line.rx', { hasText: '0D 0A' }).waitFor();
  await click('[data-view=text]');
  await click('#serialPauseBtn');
  await receive('ck-private-receive\n');
  await p.waitForFunction(() => document.querySelector('#serialRx').textContent === '33 B');
  assert.doesNotMatch(await p.innerText('#serialLog'), /ck-private-receive/);
  await click('#serialPauseBtn');
  await p.locator('.serial-line.rx', { hasText: 'ck-private-receive' }).waitFor();
  await click('#serialTimeBtn');
  assert.equal(await p.isVisible('.serial-line time'), false);

  await send('ck-private-send');
  await p.press('#serialInput', 'ArrowUp');
  assert.equal(await p.inputValue('#serialInput'), 'ck-private-send');
  await click('[data-send=hex]');
  assert(await p.isDisabled('#serialEnding'));
  await send('AA 1');
  assert.equal(await p.getAttribute('#serialInput', 'aria-invalid'), 'true');
  await send('00 AA FF');
  await p.locator('.serial-line.tx', { hasText: '00 AA FF' }).waitFor();
  assert.deepEqual(await p.evaluate(() => sim.writes), [
    [0, ...Buffer.from('ck-private-send\r\n')], [0, 0, 170, 255],
  ]);
  assert.equal(await p.innerText('#serialTx'), '20 B');
  const download = p.waitForEvent('download');
  await click('#serialExportBtn');
  const content = await readFile(await (await download).path(), 'utf8');
  assert.match(content, /^RX  ck-private-receive$/m);
  assert.match(content, /^TX  00 AA FF$/m);
  await click('[data-send=text]');
  assert.equal(await p.inputValue('#serialInput'), 'ck-private-send');
  assert.equal(await p.inputValue('#serialEnding'), 'crlf');
  console.log('PASS UTF-8, raw bytes, pause, counters, history, HEX validation, export');

  await click('#selectPortBtn');
  await click('#openUsbDiagBtn');
  await click('#diagScanSerialBtn');
  assert.match(await p.innerText('#usbDiagLog'), /请先断开监视器/);
  await click('#closeUsbDiagBtn');
  await click('#serialBaudPicker .csel-trigger');
  await p.locator('.csel-menu.open .csel-opt', { hasText: /^9600 baud/ }).click();
  await connected();
  assert.deepEqual(await p.evaluate(() => sim.sessions), [[0, 115200], [0, 9600]]);
  assert.equal(await p.evaluate(() => sim.picks), 1);
  await p.evaluate(() => { sim.cancel = true; });
  await click('#serialSwitchPortBtn');
  await connected();
  assert.equal(await p.evaluate(() => sim.locked.length), 1);
  await p.evaluate(() => { sim.cancel = false; sim.device = 1; });
  await click('#serialSwitchPortBtn');
  await connected();
  assert.deepEqual(await p.evaluate(() => sim.sessions.at(-1)), [1, 9600]);

  await p.selectOption('#serialEnding', 'none');
  await p.evaluate(() => { sim.hold = true; });
  await send('A');
  await p.waitForFunction(() => sim.resolve);
  for (const id of ['serialResetBtn', 'serialSwitchPortBtn', 'serialSendBtn', 'serialBaudSelect']) {
    assert(await p.isDisabled('#' + id));
  }
  await p.fill('#serialInput', 'draft');
  await p.evaluate(() => { sim.hold = false; sim.resolve(); });
  await connected();
  assert.deepEqual(await p.evaluate(() => sim.writes.at(-1)), [1, 65]);
  assert.equal(await p.inputValue('#serialInput'), 'draft');
  await p.evaluate(() => { sim.fail = true; });
  await send('keep');
  await p.locator('.serial-line.error', { hasText: '发送失败' }).waitFor();
  assert.equal(await p.inputValue('#serialInput'), 'keep');
  assert(await p.isDisabled('#serialSendBtn'));
  await p.evaluate(() => { sim.fail = false; sim.occupied = true; });
  await click('#serialConnectBtn');
  await p.locator('.serial-line.error', { hasText: '无法打开串口' }).waitFor();
  await p.evaluate(() => { sim.occupied = false; sim.noWriter = true; });
  await click('#serialConnectBtn');
  await p.waitForFunction(() => sim.locked.length === 4);
  assert(await p.isDisabled('#serialSendBtn'));
  await p.evaluate(() => { sim.noWriter = false; });
  await click('#serialConnectBtn');
  await connected();
  assert.deepEqual(await p.evaluate(() => sim.locked), [false, false, false, false]);
  console.log('PASS device switch, baud, USB diagnostic exclusion, failed open/write and release');

  await click('#serialClearBtn');
  await receive('1234567890\n'.repeat(1200));
  await p.waitForFunction(() => document.querySelector('#serialLog').childElementCount === 1000);
  await p.locator('#serialLog').evaluate(el => { el.scrollTop = 0; });
  await p.waitForSelector('#serialFollowBtn[aria-pressed=false]');
  await receive('another line\n');
  await click('#serialFollowBtn');
  await p.waitForFunction(() => {
    const el = document.querySelector('#serialLog');
    return el.scrollHeight - el.scrollTop - el.clientHeight < 4;
  });
  await click('#serialClearBtn');
  await p.waitForFunction(() => document.querySelector('#serialRx').textContent === '0 B');
  await receive('<b>raw</b>\n');
  assert.equal(await p.innerText('.serial-line.rx span'), '<b>raw</b>');
  await p.evaluate(() => { sim.hold = true; sim.resolve = null; });
  await send('unfinished');
  await p.waitForFunction(() => sim.resolve);
  await p.evaluate(() => sim.input.error(new Error('disconnected')));
  await p.waitForSelector('#serialConnectBtn:enabled');
  assert(await p.isDisabled('#serialSendBtn'));
  assert.equal(await p.innerText('#serialStatePill'), '未连接');
  await p.evaluate(() => { sim.hold = false; sim.device = 0; });
  await click('#serialConnectBtn');
  await connected();
  await p.evaluate(() => sim.resolve());
  await receive('new device\n');
  await p.locator('.serial-line.rx', { hasText: 'new device' }).waitFor();
  assert.equal(await p.inputValue('#serialInput'), 'unfinished');
  assert.equal(await p.innerText('#serialTx'), '0 B');
  await click('#serialConnectBtn');
  await p.waitForSelector('#serialConnectBtn:enabled');
  assert(!transmitted.some(s => s.includes('ck-private-')));
  assert(!await p.evaluate(() => JSON.stringify(localStorage).includes('ck-private-')));

  for (const width of [820, 390, 320]) {
    await p.setViewportSize({ width, height: 747 });
    if (await p.isVisible('#mobileConsoleBtn') && !await p.locator('#consolePane.is-mobile-open').count()) {
      await click('#mobileConsoleBtn');
    }
    await click('#tabSerialBtn');
    assert(await p.evaluate(() => {
      const ids = ['.serial-device', '.serial-tools', '.serial-send-row', '#serialLog', '#serialBaudPicker .csel-label'];
      return ids.every(id => {
        const el = document.querySelector(id);
        const r = el.getBoundingClientRect();
        return r.height > 0 && r.left >= 0 && r.right <= innerWidth && el.scrollWidth <= el.clientWidth + 1;
      });
    }), 'serial layout at ' + width);
  }
  assert.deepEqual(errors, []);
  console.log('PASS bounded log, follow, clear, unplug, privacy and compact layouts');
} finally {
  await browser.close();
}
