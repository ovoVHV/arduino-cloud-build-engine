// Disposable loopback API with -avr-32u4. Never opens a real serial port.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { chromium } from 'playwright-core';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port <= 65535);
const browser = await chromium.launch({executablePath:process.env.CHROME_BIN,headless:true});
const hex = Buffer.from(':040000000C9400015B\n:00000001FF\n');
const sha = createHash('sha256').update(hex).digest('hex');
const page = await browser.newPage();
const errors = [];
page.on('pageerror', e => errors.push(e.message));
page.setDefaultTimeout(8000);
try {
  await page.addInitScript(() => {
    const sim = window.sim = {pid:0x36, grants:[], writes:0, picks:0, opens:[], verified:false};
    const sketch = {
      getInfo: () => ({usbVendorId:0x2341,usbProductId:sim.pid | 0x8000}),
      async open(opts) { sim.opens.push(opts.baudRate); },
      async setSignals() {},
      async close() {
        sim.grants = sim.auto ? [boot] : [];
        const unplug = new Event('disconnect');
        Object.defineProperty(unplug,'target',{value:this});
        navigator.serial.dispatchEvent(unplug);
      },
    };
    const boot = {
      getInfo: () => ({usbVendorId:0x2341,usbProductId:sim.pid}),
      async open(opts) {
        sim.opens.push(opts.baudRate);
        let input, saved;
        this.readable = new ReadableStream({start(c) { input = c; }});
        this.writable = new WritableStream({write(packet) {
          let reply = [13];
          switch (String.fromCharCode(packet[0])) {
            case 'S': reply = new TextEncoder().encode('CATERIN'); break;
            case 'b': reply = [89,0,128]; break;
            case 's': reply = [135,149,30]; break;
            case 'B':
              sim.locked = document.querySelector('.editor-area').inert;
              saved = packet.slice(4);
              sim.writes++;
              break;
            case 'g': reply = saved; sim.verified = true; break;
            case 'E': sim.exit = true; break;
          }
          input.enqueue(Uint8Array.from(reply));
        }});
      },
      async close() { sim.grants = []; },
    };
    Object.defineProperty(navigator, 'serial', {configurable:true,value:Object.assign(new EventTarget(), {
      getPorts: async () => sim.grants,
      async requestPort({filters}) {
        if (!navigator.userActivation.isActive) throw new Error('missing user activation');
        sim.picks++;
        const device = filters.some(f => f.usbProductId & 0x8000) ? sketch : boot;
        if (!filters.some(f => f.usbProductId === device.getInfo().usbProductId)) throw new Error('wrong filter');
        sim.grants = [device];
        return device;
      },
    })});
  });
  let builds = 0;
  await page.route(/\/v1\/jobs(?:[/?]|$)/, async route => {
    if (route.request().url().endsWith('/firmware')) {
      return route.fulfill({headers:{'X-Firmware-Ext':'.hex','X-Firmware-SHA256':sha},body:hex});
    }
    const {fqbn} = route.request().postDataJSON();
    builds++;
    return route.fulfill({json:{job_id:'fixture',status:'succeeded',firmware_size:hex.length,
      base_fqbn:fqbn,full_fqbn:fqbn,arch_pool:'avr',firmware_sha256:sha,firmware_name:'firmware.hex',compile_ms:50}});
  });
  await page.goto('http://127.0.0.1:' + port);
  // On Jan 1-3 the full-screen holiday show opens on the first visit.
  if (await page.locator('#nyDockClose').isVisible()) await page.click('#nyDockClose');
  const idle = () => page.waitForSelector('#flashBtn:enabled');
  const board = id => page.selectOption('#boardSelect','arduino:avr:' + id,{force:true});
  await board('leonardo');
  assert.match(await page.innerText('#flashNotice'),/Caterina/);
  await page.click('#flashBtn');
  await page.click('#caterinaCancel');
  await idle();
  assert.equal(await page.evaluate(() => sim.picks),0);
  await page.click('#flashBtn');
  await page.click('#caterinaContinue');
  await page.locator('#caterinaContinue',{hasText:'选择启动串口'}).click();
  await idle();
  assert.match(await page.innerText('#headerRecovery'),/读回校验/);
  assert.equal(builds,1);
  assert.deepEqual(await page.evaluate(() => sim.opens),[1200,57600]);
  assert(await page.evaluate(() => sim.locked && sim.verified && sim.exit && !document.querySelector('.editor-area').inert));
  await page.evaluate(() => { sim.auto = true; sim.pid = 0x37; });
  await board('micro');
  await page.click('#flashBtn');
  await page.click('#caterinaContinue');
  await idle();
  assert.match(await page.innerText('#headerRecovery'),/读回校验/);
  assert.deepEqual(await page.evaluate(() => [sim.writes,sim.picks]),[2,3]);
  await page.evaluate(() => { delete navigator.serial; Object.defineProperty(navigator,'serial',{value:undefined}); });
  await board('leonardo');
  assert.match(await page.innerText('#flashBtn'),/HEX/);
  assert.deepEqual(errors,[]);
} catch (err) {
  const context = await page.locator('#stagePill,#headerRecovery,#buildLog,#caterinaTitle').allTextContents();
  console.error('::error::' + JSON.stringify([err.message.slice(0,650),errors,context]).slice(0,1850));
  throw err;
} finally {
  await browser.close();
}
