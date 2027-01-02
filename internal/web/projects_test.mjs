import { test } from 'node:test';
import assert from 'node:assert/strict';
import { boardMenusForCore, decodeProject, encodeProject, legacyProject, snapshot } from './static/projects.mjs';

const data = {
  name: '实验 1', fqbn: 'esp32:esp32:esp32s3', coreVersion: '3.3.13',
  boardOptions: { CDCOnBoot: 'cdc' }, standardLink: true,
  files: { 'sketch.ino': '', 'config.h': '#define TEST "你好"\n', 'mode.cpp': '' },
  activeFile: 'mode.cpp',
};

test('the saved Core selects its own menus regardless of the deployment default', () => {
  const v3 = [{ key: 'PartitionScheme', choices: [{ value: 'default' }] }];
  const v4 = [{ key: 'PartitionScheme', choices: [{ value: 'zigbee_zczr_16MB' }] }];
  const options_by_core = { '3.3.13': v3, '4.0.0': v4 };
  for (const [default_core_version, options] of Object.entries(options_by_core)) {
    const board = { default_core_version, options, options_by_core };
    assert.deepEqual(boardMenusForCore(board, '3.3.13'), v3);
    assert.deepEqual(boardMenusForCore(board, '4.0.0'), v4);
    assert.deepEqual(boardMenusForCore(board, ''), options);
  }
});

test('an explicit empty menu is distinct from a board without per-Core menus', () => {
  const options = [{ key: 'CPU', choices: [{ value: 'default' }] }];
  assert.deepEqual(boardMenusForCore({ options }, '3.3.13'), options);
  assert.deepEqual(boardMenusForCore({ options, options_by_core: { '3.3.13': [] } }, '3.3.13'), []);
  assert.deepEqual(boardMenusForCore(undefined, ''), []);
});

test('project files preserve empty code, Unicode, options and active tab, excluding ephemeral fields', () => {
  const src = { ...data, id: 48, revision: 9, lastFirmware: { token: 'x' }, serial: { port: {} } };
  const encoded = encodeProject(src);
  assert.deepEqual(decodeProject(encoded), data);
  assert.equal(JSON.parse(encoded).id, undefined);
  assert.equal(encoded.includes('token'), false);
  const copy = snapshot('copy', src);
  copy.files['config.h'] = 'other';
  copy.boardOptions.test = 'new';
  assert.equal(encodeProject(src), encoded);
});

test('legacy migration retains an empty main sketch and an empty selected secondary file', () => {
  const migrated = legacyProject(JSON.stringify(data));
  assert.equal(migrated.activeFile, 'mode.cpp');
  assert.equal(migrated.files['sketch.ino'], '');
  assert.equal(legacyProject(JSON.stringify({ ...data, activeFile: 'gone.h' })).activeFile, 'sketch.ino');
  assert.throws(() => legacyProject('{"files":{}}'));
});

test('invalid imports never become projects', () => {
  const good = JSON.parse(encodeProject(data));
  for (const bad of [
    { version: 88 }, { format: 'something-else' }, { name: '   ' }, { name: 'a'.repeat(65) },
    { activeFile: 'gone.h' }, { boardOptions: { CPU: 123 } }, { fqbn: 'bad board' },
    { files: { 'a.h': '' } }, { files: [] },
    ...['../test.h', '/a.h', 'a..h', 'a.html', 'a\\b.c', 'toString', 'CONFIG.H']
      .map(k => ({ files: { ...data.files, [k]: 'x' } })),
    { files: { ...data.files, 'sketch.ino': null } },
  ]) assert.throws(() => decodeProject(JSON.stringify({ ...good, ...bad })));
  assert.throws(() => decodeProject('{'));
  assert.throws(() => decodeProject(encodeProject(data), { maxSourceFiles: 2 }));
  assert.throws(() => decodeProject(encodeProject(data), { maxSourceBytes: data.files['config.h'].length }));
});

test('block projects persist and validate editorMode and blocksWorkspace cleanly', () => {
  const blkData = {
    ...data,
    editorMode: 'blocks',
    blocksWorkspace: { blocks: { languageVersion: 0, blocks: [{ type: 'ck_setup', x: 20, y: 20 }] } },
  };
  const encoded = encodeProject(blkData);
  const decoded = decodeProject(encoded);
  assert.equal(decoded.editorMode, 'blocks');
  assert.deepEqual(decoded.blocksWorkspace, blkData.blocksWorkspace);

  const bad = JSON.parse(encoded);
  assert.throws(() => decodeProject(JSON.stringify({ ...bad, editorMode: 'unknown' })));
  assert.throws(() => decodeProject(JSON.stringify({ ...bad, blocksWorkspace: 'not-an-object' })));
});
