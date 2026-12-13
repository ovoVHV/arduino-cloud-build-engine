// Run only on a freshly generated, trusted kit. This executes the embedded JS.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { decodeProject } from '../../internal/web/static/projects.mjs';

const root = process.argv[2];
const dir = path.join(root, 'projects');
const html = fs.readFileSync(path.join(root, 'index.html'), 'utf8');
const script = html.split('<script>')[1].split('</script>')[0];
const widgets = new Map();
function el(id) {
  if (!widgets.has(id)) widgets.set(id, { value: '', add() {} });
  return widgets.get(id);
}
el('case').value = '0';
const sandbox = { document: { getElementById: el }, Option: class {}, TextEncoder, TextDecoder };
vm.runInNewContext(script + '\nthis.state = {cases, verdict, records};', sandbox);
const { cases, verdict, records } = sandbox.state;
assert.equal(cases.length, 28);
assert.equal(fs.readdirSync(dir).length, cases.length);
for (const [i, c] of cases.entries()) {
  const file = path.join(dir, c.project.name + '.ckproj.json');
  const project = decodeProject(fs.readFileSync(file, 'utf8'));
  for (const key of ['files', 'boardOptions', 'fqbn', 'coreVersion', 'standardLink']) {
    assert.equal(JSON.stringify(project[key]), JSON.stringify(c.project[key]));
  }
  const data = { flashed: true, device: 'synthetic', mode: c.mode, sha256: 'b'.repeat(64),
    raw: c.expected.join('\r\n') };
  assert.equal(verdict(c, data), '');
  for (const bad of [{ mode: 'unknown' }, { device: '' }, { flashed: false }, { raw: '' },
    { sha256: '1' }, { raw: data.raw + '\nabort()' }, { raw: data.raw + '\nrst:0x1' },
    { raw: cases[(i + 1) % cases.length].expected.join('\n') }]) {
    assert.ok(verdict(c, { ...data, ...bad }));
  }
  el('case').value = String(i);
  el('case').onchange();
  el('hash').value = data.sha256;
  el('device').value = data.device;
  el('mode').value = data.mode;
  el('flash').checked = true;
  el('log').value = data.raw;
  el('check').onclick();
  assert.equal(records.get(c.project.name).status, 'PROBE_PASS');
}
assert.equal(records.size, 28);
console.log('PASS 28 project imports and offline verdicts (synthetic logs only)');
