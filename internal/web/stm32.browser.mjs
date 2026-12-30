// Run only against a disposable loopback API with an STM32 worker.
import { chromium } from 'playwright-core';
import { simulatedBluePill } from './stm32-device.fixture.mjs';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port < 65536);
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
try {
  const page = await browser.newPage({ viewport:{width:1366,height:768} });
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', e => errors.push(e.message));
  await page.addInitScript({ content: 'window.simulate = ' + simulatedBluePill.toString() + ';' + `
    window.device = window.simulate();
    Object.defineProperty(navigator, 'serial', { value:{
      requestPort: async () => window.device, getPorts: async () => [], addEventListener() {},
    }});
  ` });
  await page.goto('http://127.0.0.1:' + port);
  await page.waitForSelector('#templateSelect option[value=bluepill_blink]',{state:'attached'});
  await page.selectOption('#templateSelect', 'bluepill_blink', {force:true});
  await page.waitForFunction(() => document.querySelector('#codeEditor').value.includes('PC13'));
  assert.match(await page.innerText('#flashNotice'), /PA10/);
  assert.match(await page.innerText('#flashNotice'), /测试中/);
  assert.match(await page.textContent('#boardSelect option:checked'), /测试中/);
  assert.match(await page.textContent('#templateSelect option[value=bluepill_blink]'), /测试中/);
  assert.equal(await page.inputValue('#boardSelect'), 'STMicroelectronics:stm32:GenF1');
  assert(await page.isHidden('#espFlashSection'));
  assert(await page.isEnabled('#toggleOptsBtn'));
  await page.click('#toggleOptsBtn');
  assert.equal(await page.locator('#optionsGrid .opt-row').count(),5);
  assert.match(await page.innerText('#coreSegSection'), /USART1/);
  await page.getByRole('button',{name:'调试', exact:true}).click();
  assert.match(await page.textContent('#fqbnPreview'), /serialMethod,dbg=enable_sym,opt=ogstd$/);
  assert.equal(await page.textContent('#optsCountBadge'), '2');
  if (process.env.STUDIO_TEST_SCREEN) await page.screenshot({path:process.env.STUDIO_TEST_SCREEN + '.config.png'});
  await page.click('#resetOptsBtn');
  assert(await page.isHidden('#optsCountBadge'));
  await page.click('#closeOptsBtn');
  const nextJob = page.waitForResponse(r => r.url().includes('/v1/jobs?') && r.request().method() === 'POST');
  await page.click('#compileBtn');
  const job = await (await nextJob).json();
  assert.equal(job.arch_pool, 'stm32');
  assert.equal(job.full_fqbn, 'STMicroelectronics:stm32:GenF1:pnum=BLUEPILL_F103C8,upload_method=serialMethod');
  await page.waitForSelector('#compileBtn:enabled',{timeout:190000});
  assert(await page.isEnabled('#downloadBtn'), await page.innerText('#buildLog'));
  const download = page.waitForEvent('download');
  await page.click('#downloadBtn');
  const file = await download;
  assert.match(file.suggestedFilename(), /STM32F103C8T6[.]bin$/);
  const bin = await readFile(await file.path());
  let confirmation = '';
  page.on('dialog', async d => { confirmation = d.message(); await d.accept(); });
  await page.click('#flashBtn');
  await page.waitForSelector('#compileBtn:enabled');
  assert.match(confirmation, /0x08000000/, await page.innerText('#buildLog'));
  assert.match(await page.innerText('#headerRecovery'), /BOOT0/);
  const state = await page.evaluate(() => ({ written:device.written, closed:device.closed,
    pages:device.erased.length, bytes:Array.from(device.memory.slice(0, device.written)) }));
  assert.equal(state.closed, true);
  assert.equal(state.pages, Math.ceil(bin.length/1024));
  assert.deepEqual(Buffer.from(state.bytes).subarray(0, bin.length), bin);
  assert.deepEqual(errors, []);
  console.log('Blue Pill UI: verified', bin.length, 'bytes;', state.pages, 'simulated pages');
  await page.click('#toggleOptsBtn');
  await page.getByRole('button',{name:'速度优先',exact:true}).click();
  await page.click('#closeOptsBtn');
  assert(await page.isDisabled('#downloadBtn'));
  await page.waitForFunction(() => document.querySelector('#fqbnPreview').textContent.endsWith(',opt=o2std'));
  if (process.env.STUDIO_TEST_SCREEN) await page.screenshot({path:process.env.STUDIO_TEST_SCREEN});
  await page.route('**/v1/boards', async route => {
    const res = await route.fetch();
    const data = await res.json();
    data.boards = data.boards.filter(b => b.arch_pool !== 'stm32');
    await route.fulfill({ json:data });
  });
  await page.reload();
  await page.locator('#flashNotice', {hasText:'暂未启用'}).waitFor();
  assert.equal(await page.inputValue('#boardSelect'), '');
  assert.match(await page.inputValue('#codeEditor'), /PC13/);
  assert(await page.isDisabled('#compileBtn'));
  assert(await page.isDisabled('#flashBtn'));
  assert.equal(await page.locator('#templateSelect option[value=bluepill_blink]').count(), 0);
  await page.unroute('**/v1/boards');
  await page.reload();
  await page.waitForSelector('#boardSelect option:checked[value="STMicroelectronics:stm32:GenF1"]',{state:'attached'});
  assert(await page.isEnabled('#compileBtn'));
  assert.match(await page.textContent('#fqbnPreview'), /,opt=o2std$/);
  console.log('Blue Pill saved project: no silent board change when service disabled');
  const phone = await browser.newPage({ viewport:{width:390,height:844}, isMobile:true, hasTouch:true,
    userAgent:'Mozilla/5.0 (Linux; Android 14) AppleWebKit/537.36 Chrome/131.0 Mobile Safari/537.36' });
  phone.on('pageerror', e => errors.push(e.message));
  await phone.goto('http://127.0.0.1:' + port);
  await phone.waitForSelector('#boardSelect option[value="STMicroelectronics:stm32:GenF1"]', {state:'attached'});
  await phone.selectOption('#boardSelect', 'STMicroelectronics:stm32:GenF1', {force:true});
  assert.match(await phone.textContent('#flashBtn'), /BIN/);
  assert.match(await phone.textContent('#flashNotice'), /0x08000000/);
  assert(await phone.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
  assert.deepEqual(errors, []);
  if (process.env.STUDIO_TEST_SCREEN) await phone.screenshot({path:process.env.STUDIO_TEST_SCREEN + '.phone.png'});
  console.log('Blue Pill mobile: BIN download fallback verified');
} finally { await browser.close(); }
