// Run against the disposable loopback API used by resources.browser.mjs.
// No real jobs, serial ports, USB devices or firmware writes.
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { chromium } from 'playwright-core';
import { sdkImage, partitionSHA256 } from './esp_fixture.mjs';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port <= 65535);
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
const hex = Buffer.from(':020000000000FE\n:00000001FF\n');
const sha = createHash('sha256').update(hex).digest('hex');
const esp = Buffer.from(sdkImage(9, 0, 0x20));
const tableMD5 = createHash('md5').update(esp.subarray(0x8000,0x8c00)).digest('hex');
const errors = [];
try {
  const p = await browser.newPage({ viewport: {width:1366,height:768} });
  p.on('pageerror', e => errors.push(e.message));
  p.setDefaultTimeout(6000);
  await p.addInitScript(() => {
    let input;
    const sim = window.sim = { writes: [], sessions: [], picks: 0, signature: [30,148,6], espWrites: [], chip: 'ESP32-C3',
      unplug: () => input.error(new DOMException('The device has been lost.', 'NetworkError')) };
    const fake = {
      getInfo: () => ({usbVendorId:0x1a86, usbProductId:0x7523}),
      async open({baudRate}) {
        sim.sessions.push(['open', baudRate]);
        this.readable = new ReadableStream({ start(c) { input = c; } });
        this.writable = new WritableStream({ write(pkt) {
          sim.writes.push(pkt[0]);
          if (pkt[0] === 27) {
            const cmd = pkt[5];
            const body = [cmd,0];
            if (cmd === 1) body.push(8, ...new TextEncoder().encode('AVRISP_2'));
            if (cmd === 27) body.push([30,152,1][pkt[9]],0);
            if (cmd === 19) {
              sim.mega = pkt.slice(15,-1);
              sim.locked = document.querySelector('.editor-area').inert;
            }
            if (cmd === 20) body.push(...sim.mega,0);
            const reply = [27,pkt[1],body.length >> 8,body.length & 255,14,...body];
            input.enqueue(Uint8Array.of(...reply,reply.reduce((a,b)=>a^b)));
            return;
          }
          if (pkt[0] === 117 && sim.signature === null) return;
          input.enqueue(Uint8Array.from(pkt[0] === 117 ? [20,...sim.signature,16] : [20,16]));
        } });
      },
      async setSignals() {},
      async close() { sim.sessions.push(['close', this.readable.locked, this.writable.locked]); },
    };
    navigator.serial.requestPort = async () => {
      sim.picks++;
      if (sim.cancel) throw new DOMException('Cancelled', 'NotFoundError');
      return fake;
    };
    navigator.serial.getPorts = async () => [];
  });
  await p.route('**/static/esptool.bundle.js', r => r.fulfill({contentType:'text/javascript', body:`
    export class Transport { async disconnect() {} }
    export class ESPLoader {
      IS_STUB = true;
      async detectFlashSize() { return '4MB'; }
      async flashMd5sum() { return '${tableMD5}'; }
      async main() { this.chip = { CHIP_NAME: window.sim.chip }; return this.chip.CHIP_NAME; }
      async writeFlash(opts) {
        window.dispatchEvent(new Event('resize'));
        if (opts.fileArray.map(f=>f.address).join() !== '0,32768,57344,65536') throw Error('unsafe flash segments');
        window.sim.espWrites.push({ erase: opts.eraseAll,
          locked: ['.editor-area','#sidebar','#coreStatusPill'].every(s => document.querySelector(s).inert) });
      }
    }
  `}));
  await p.route('**/v1/libraries', r => r.fulfill({json:{libraries:[
    {name:'Adafruit NeoPixel', header:'Adafruit_NeoPixel.h', category:'Display'},
    {name:'ESP32Servo', header:'ESP32Servo.h', architectures:['esp32']},
  ]}}));
  let builds = 0, hold, offline = false, wrongCPU = false;
  await p.route(/\/v1\/jobs(?:[/?]|$)/, async r => {
    if (r.request().url().endsWith('/firmware')) {
      const segmented = r.request().headers()['x-acbe-esp-flash'] === 'segments-v1';
      return r.fulfill({body:segmented ? esp : hex});
    }
    if (offline) return r.fulfill({status:502,body:'<html>Bad Gateway</html>'});
    builds++;
    if (hold) await hold;
    const { fqbn, board_options, core_version } = r.request().postDataJSON();
    if (fqbn === 'esp32:esp32:esp32s3') {
      return r.fulfill({json:{job_id:'fixture',status:'succeeded',firmware_size:esp.length,
        base_fqbn:fqbn,full_fqbn:fqbn,arch_pool:'esp32_xtensa',core_version,partition_sha256:partitionSHA256(esp),
        firmware_sha256:createHash('sha256').update(esp).digest('hex'),firmware_name:'firmware.merged.bin',compile_ms:50}});
    }
    const cpu = wrongCPU ? 'atmega1280' : board_options?.cpu;
    return r.fulfill({json:{job_id:'fixture',status:'succeeded',firmware_size:hex.length,
      base_fqbn:fqbn, full_fqbn:fqbn + (cpu ? ':cpu=' + cpu : ''), arch_pool:fqbn.split(':')[1],
      firmware_sha256:sha,firmware_name:'firmware.hex',compile_ms:50}});
  });
  const click = s => p.click(s);
  const editor = p.locator('#codeEditor:enabled');
  const board = name => p.selectOption('#boardSelect',name,{force:true});
  const idle = () => p.waitForSelector('#compileBtn:enabled');
  const flash = async () => { await click('#flashBtn'); await idle(); };
  const file = (name,source) => ({name, mimeType:'text/plain', buffer:Buffer.from(source)});
  const erase = async () => {
    await click('#toggleOptsBtn');
    await p.check('#eraseAllChk',{force:true});
    await click('#closeOptsBtn');
  };
  await p.goto('http://127.0.0.1:' + port);
  await editor.waitFor();
  await p.waitForSelector('#boardSelect option',{state:'attached'});
  assert.match(await editor.inputValue(), /Serial\.println/);
  assert.doesNotMatch(await editor.inputValue(), /WiFi/);
  await erase();
  await click('#projectsBtn');
  await click('#newProject');
  await p.waitForSelector('#projectsDialog',{state:'hidden'});
  assert(!await p.isChecked('#eraseAllChk'));
  await erase();
  p.once('dialog', d => d.dismiss());
  await flash();
  assert(!await p.isChecked('#eraseAllChk'));
  assert.equal(builds,0);
  await erase();
  await board('arduino:avr:uno');
  assert(!await p.isChecked('#eraseAllChk'));
  const sketch = '#include "pins.h"\nvoid setup() {}\nvoid loop() {}';
  await p.setInputFiles('#sourceInput',[file('Blink.ino',sketch),file('PINS.h','#pragma once\n')]);
  await click('#importChoice button[value=new]');
  await p.locator('.editor-tab',{hasText:'PINS.h'}).waitFor();
  assert.equal(await editor.inputValue(),sketch);
  assert.equal(await p.innerText('button[data-header="PINS.h"]'), '修正引用');
  await click('#localHeaders button');
  assert.match(await editor.inputValue(), /"PINS.h"/);
  await p.locator('.editor-tab',{hasText:'PINS.h'}).click();
  await click('[data-resource=third]');
  await p.fill('#libSearch','ESP32Servo');
  assert(await p.isDisabled('.lib-insert-btn'));
  await p.fill('#libSearch','WS2812');
  await click('.lib-insert-btn');
  assert.equal(await editor.inputValue(), '#pragma once\n#include <Adafruit_NeoPixel.h>\n');
  await editor.press('Control+z');
  assert.equal(await editor.inputValue(),'#pragma once\n');
  console.log('PASS erase isolation/cancel, standalone import, case repair, compatibility, active tab and undo');

  await click('#compileBtn');
  await p.locator('#stagePill',{hasText:'固件已就绪'}).waitFor();
  const download = p.waitForEvent('download');
  await click('#downloadBtn');
  assert.equal((await download).suggestedFilename(),'Blink-uno.hex');
  await flash();
  assert.equal(builds,1);
  // Optiboot requires sync, a clean confirmation sync, then the signature check.
  assert.deepEqual(await p.evaluate(()=>sim.writes),[48,48,117]);
  assert.match(await p.innerText('#headerRecovery'),/芯片不匹配/);
  await p.evaluate(()=>{ sim.signature = null; sim.writes = []; });
  await flash();
  assert.deepEqual(await p.evaluate(()=>sim.writes),[48,48,117]);
  await p.evaluate(()=>{ sim.signature = [30,149,15]; sim.writes = []; });
  await flash();
  assert.deepEqual(await p.evaluate(()=>sim.writes),[48,48,117,80,85,100,81]);
  await click('#headerRecovery button');
  await p.waitForSelector('#serialSendBtn:enabled');
  await p.selectOption('#serialBaudSelect','9600',{force:true});
  await p.waitForFunction(()=>sim.sessions.at(-1)[1] === 9600);
  const picksBeforeFlash = await p.evaluate(()=>{ sim.sessions = []; return sim.picks; });
  await flash();
  await p.waitForFunction(()=>sim.sessions.at(-1)?.[1] === 9600);
  assert.deepEqual(await p.evaluate(()=>sim.sessions), [
    ['close',false,false], ['open',115200], ['close',false,false], ['open',9600],
  ]);
  assert.equal(await p.evaluate(()=>sim.picks),picksBeforeFlash);
  await click('#tabSerialBtn');
  await p.evaluate(()=>sim.unplug());
  await p.waitForSelector('#serialSendBtn:disabled');
  assert.equal(await p.innerText('#serialStatePill'),'未连接');
  assert.doesNotMatch(await p.innerText('#serialLog'), /无法打开/);
  await editor.fill('#pragma once\n#define PIN 8');
  assert(await p.isDisabled('#downloadBtn'));
  await p.evaluate(()=>{ sim.cancel = true; sim.writes = []; });
  await flash();
  assert.equal(builds,1);
  await p.evaluate(()=>{ sim.cancel = false; });
  let release;
  hold = new Promise(resolve => { release = resolve; });
  const sent = p.waitForRequest('**/v1/jobs?*');
  await click('#flashBtn');
  await sent;
  await board('esp32:esp32:esp32s3');
  release();
  await idle();
  assert(await p.isDisabled('#downloadBtn'));
  assert.deepEqual(await p.evaluate(()=>sim.writes),[]);
  console.log('PASS verified reuse, mismatch, unreadable signature, matching device, stream loss, stale source/board');

  await board('arduino:avr:mega');
  assert.match(await p.innerText('#flashBtn'), /烧录/);
  assert.match(await p.innerText('#flashNotice'), /Mega 2560.*测试中/);
  wrongCPU = true;
  await flash();
  assert.match(await p.innerText('#buildLog'), /编译任务与所选板型或内核不匹配/);
  assert.deepEqual(await p.evaluate(()=>sim.writes),[]);
  wrongCPU = false;
  p.once('dialog', d => d.dismiss());
  await flash();
  assert.deepEqual(await p.evaluate(()=>sim.writes),[]);
  p.once('dialog', d => d.accept());
  await flash();
  assert(await p.evaluate(()=>sim.locked && sim.mega.length === 256 && !document.querySelector('.editor-area').inert));
  assert.match(await p.innerText('#headerRecovery'), /读回校验/);
  await p.evaluate(()=>Object.defineProperty(navigator,'serial',{value:undefined,configurable:true}));
  await board('arduino:avr:uno');
  await board('arduino:avr:mega');
  assert.match(await p.innerText('#flashBtn'), /HEX/);
  const picks = await p.evaluate(()=>sim.picks);
  const fallback = p.waitForEvent('download');
  await flash();
  assert.equal((await fallback).suggestedFilename(),'Blink-mega.hex');
  assert.equal(await p.evaluate(()=>sim.picks),picks);
  await board('arduino:avr:uno');
  assert(await p.isDisabled('#downloadBtn'));
  offline = true;
  await click('#compileBtn');
  await idle();
  assert.match(await p.innerText('#headerRecovery'), /重试编译/);
  assert.doesNotMatch(await p.innerText('#buildLog'), /JSON/);
  await p.reload();
  await editor.waitFor();
  assert(!await p.isVisible('#surveyDialog'));
  assert.match(await editor.inputValue(), /PIN 8/);
  console.log('PASS Mega target check, cancel, write lock, verify, HEX fallback, gateway outage and reload');

  offline = false;
  await board('esp32:esp32:esp32s3');
  hold = new Promise(resolve => { release = resolve; });
  const pending = p.waitForRequest('**/v1/jobs?*');
  await erase();
  p.once('dialog', d => d.accept());
  await click('#flashBtn');
  await pending;
  await board('arduino:avr:uno');
  await board('esp32:esp32:esp32s3');
  release();
  await idle();
  assert(!await p.isChecked('#eraseAllChk'));
  assert.match(await p.innerText('#headerRecovery'), /擦除确认已失效/);
  assert.deepEqual(await p.evaluate(()=>sim.espWrites), []);
  await erase();
  p.once('dialog', d => d.accept());
  await flash();
  assert.match(await p.innerText('#headerRecovery'), /芯片不匹配/);
  assert.deepEqual(await p.evaluate(()=>sim.espWrites), []);
  assert(!await p.isChecked('#eraseAllChk'));
  await p.evaluate(()=>{ sim.chip = 'ESP32-S3'; });
  await erase();
  p.once('dialog', d => d.accept());
  await flash();
  assert(!await p.isChecked('#eraseAllChk'));
  await flash();
  assert.deepEqual(await p.evaluate(()=>sim.espWrites), [{erase:true,locked:true},{erase:false,locked:true}]);
  assert(!await p.locator('.editor-area').evaluate(el => el.inert));
  assert.deepEqual(errors,[]);
  console.log('PASS ESP mismatch blocks erase/write, confirmed erase is one-shot, write lock survives resize');
} finally {
  await browser.close();
}
