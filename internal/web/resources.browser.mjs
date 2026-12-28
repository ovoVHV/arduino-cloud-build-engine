// Requires the same disposable loopback API and browser as survey.browser.mjs.
import assert from 'node:assert/strict';
import { chromium } from 'playwright-core';

const port = Number(process.env.STUDIO_TEST_PORT);
assert(Number.isInteger(port) && port > 1024 && port <= 65535);
const browser = await chromium.launch({ executablePath: process.env.CHROME_BIN, headless: true });
const errors = [];
try {
  for (const width of [1366, 768, 360]) {
    const p = await browser.newPage({ viewport: {width, height: 768}, hasTouch: width < 500 });
    p.setDefaultTimeout(5000);
    p.on('pageerror', e => errors.push(e.message));
    await p.route('**/v1/libraries', r => r.fulfill({json:{libraries:[
      {name:'Adafruit NeoPixel', header:'Adafruit_NeoPixel.h', category:'Display'},
    ]}}));
    const header = 'gif_frames.h';
    const content = '#pragma once\nconst int frameCount = 2;';
    const source = '#include "gif_frames.h"\nvoid setup() {}\nvoid loop() {}';
    const file = { name:header, mimeType:'text/plain', buffer:Buffer.from(content) };
    let submitted;
    await p.route('**/v1/jobs*', r => {
      submitted = r.request().postDataJSON().files;
      return r.fulfill({json:{job_id:'fake', status:'failed', error_message:'编译失败',
        log_tail:'sketch.ino:1:10: fatal error: gif_frames.h: No such file or directory\n'}});
    });
    await p.goto('http://127.0.0.1:' + port);
    const editor = p.locator('#codeEditor:enabled');
    await editor.fill(source);
    const toggle = p.locator('#toggleSidebarBtn');
    const sidebar = p.locator('#sidebar');
    const tabs = p.locator('#editorTabs');
    const editorArea = p.locator('.editor-area');
    const assertCollapsed = async () => {
      assert.equal(await toggle.getAttribute('aria-expanded'), 'false');
      assert(await toggle.isVisible());
      assert(!await sidebar.isVisible());
      assert.equal(await p.locator('[data-resource]:visible').count(), 0);
      assert.equal((await editorArea.boundingBox()).width, width);
    };
    const assertSplit = async () => {
      const left = await sidebar.boundingBox();
      const right = await editorArea.boundingBox();
      assert.equal(left.x + left.width, right.x);
      assert.equal(right.x + right.width, width);
      assert(right.width >= width / 2);
      assert.equal(await p.locator('#sidebarBackdrop').count(), 0);
      assert(!await editor.evaluate(el => !!el.closest('[inert]')));
      if (width <= 820) assert.equal((await p.locator('#consolePane').boundingBox()).width, width);
    };
    const open = async name => {
      if (!await sidebar.isVisible()) await toggle.click();
      const btn = p.locator('[data-resource=' + name + ']');
      if (await btn.getAttribute('aria-pressed') !== 'true') await btn.click();
    };
    await open('files');
    assert.equal(await sidebar.locator('[data-resource]:visible').count(), 3);
    assert.equal(await toggle.getAttribute('aria-expanded'), 'true');
    await assertSplit();
    await editor.click();
    await editor.press('Control+End');
    await editor.press('Space');
    assert.equal(await editor.inputValue(), source + ' ');
    await editor.press('Backspace');
    await assertSplit();
    await toggle.click();
    await assertCollapsed();
    if (width > 820) {
      const icon = await toggle.boundingBox();
      assert.equal((await tabs.boundingBox()).x, icon.x + icon.width);
    } else {
      await toggle.click();
      await p.focus('[data-resource=files]');
      await p.keyboard.press('Escape');
      await assertCollapsed();
    }
    assert.equal(await editor.inputValue(), source);
    await open('files');
    await p.locator('#localHeaders .header-needed').waitFor();
    await open('third');
    assert(!await p.isVisible('#filesSection'));
    await p.fill('#libSearch', header);
    await toggle.click();
    await assertCollapsed();
    await toggle.click();
    assert.equal(await p.getAttribute('[data-resource=third]', 'aria-pressed'), 'true');
    assert.equal(await p.inputValue('#libSearch'), header);
    await p.locator('#libList').getByText('申请新库').click();
    assert.equal(await p.inputValue('#libReqName'),header);
    if (width > 820) {
      const sent = p.waitForRequest('**/v1/library-requests');
      await p.click('#submitLibReqBtn');
      const request = (await sent).postDataJSON();
      assert.equal(request.library_name, header);
      assert.equal(request.board_fqbn, 'esp32:esp32:esp32s3');
      await p.locator('#libReqFeedback.is-ok').waitFor();
    }
    await p.click('#cancelLibReqBtn');
    if (width <= 820) await open('files');
    await p.click('#compileBtn');
    const recovery = p.locator('#headerRecovery');
    await recovery.waitFor();
    await assertSplit();
    assert.equal(submitted['sketch.ino'],source);
    const chooser = p.waitForEvent('filechooser');
    await recovery.getByText('导入本地文件').click();
    await (await chooser).setFiles(file);
    await p.locator('.editor-tab.active', { hasText:header }).waitFor();
    assert(!await recovery.isVisible());
    assert.equal(await editor.inputValue(),content);
    await open('files');
    assert.equal(await p.innerText('[data-header="gif_frames.h"]'),'已引入');
    await p.setInputFiles('#sourceInput',{...file,buffer:Buffer.from('duplicate')});
    await p.locator('#toast', { hasText:'重名' }).waitFor();
    assert.equal(await editor.inputValue(),content);
    await p.click('#addHeaderBtn');
    await p.fill('#inlineNewFileInput','pins.h');
    await p.click('#inlineNewFileOk');
    await open('files');
    await p.click('[data-header="pins.h"]');
    assert.equal(await editor.inputValue(), '#include "pins.h"\n' + source);
    await open('builtin');
    await p.fill('#libSearch','Wire.h');
    await p.click('.lib-insert-btn');
    await open('third');
    await p.fill('#libSearch','Pixel');
    await p.click('.lib-insert-btn');
    assert((await editor.inputValue()).startsWith('#include <Adafruit_NeoPixel.h>\n#include <Wire.h>'));
    await assertSplit();
    await p.click('#saveProjectBtn');
    await p.locator('#saveProjectBtn[data-state=saved]').waitFor();
    if (await sidebar.isVisible()) await toggle.click();
    await p.evaluate(() => localStorage.setItem('ck.studio.survey.v1','done'));
    await p.reload();
    await editor.waitFor();
    await assertCollapsed();
    if (width > 820) {
      await p.setViewportSize({width: 768, height: 768});
      await toggle.click();
      assert(await sidebar.isVisible());
      await p.setViewportSize({width, height: 768});
      await sidebar.waitFor({state:'hidden'});
      await assertCollapsed();
    }
    await p.click('#compileBtn');
    await recovery.waitFor();
    assert.equal(submitted[header],content);
    assert.equal(submitted['pins.h'],'#pragma once\n');
    assert.equal(submitted['sketch.ino'].split(header).length,2);
    await p.close();
    console.log('PASS resources, import, collision, include, recovery and save at', width);
  }
  assert.deepEqual(errors,[]);
} finally {
  await browser.close();
}
