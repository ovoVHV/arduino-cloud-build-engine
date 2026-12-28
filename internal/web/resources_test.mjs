import test from 'node:test';
import assert from 'node:assert/strict';
import { boardLibraries, includesIn, readSources, missingHeader } from './static/resources.mjs';

test('local and library includes, diagnostics and board families', () => {
  const includes = includesIn('// #include "old.h"\n# include "gif_frames.h"\n/*\n#include <X.h>\n*/\n#include<Wire.h>');
  assert.deepEqual([...includes], [['gif_frames.h','local'],['Wire.h','library']]);
  assert.equal(missingHeader('sketch.ino:1:10: fatal error: gif_frames.h: No such file or directory'), 'gif_frames.h');
  assert.equal(missingHeader('error: ld: No such file or directory'), '');
  assert(!boardLibraries('arduino:avr:uno').some(l => l.header === 'WiFi.h'));
  assert(boardLibraries('esp32:esp32:esp32s3').some(l => l.header === 'WiFi.h'));
});

test('import validates the whole batch and respects concurrent project changes', async () => {
  const file = (name, text = 'abc') => Object.assign(new Blob([text]), {name});
  const state = { files:{'sketch.ino':'main'}, maxSourceFiles:3, maxSourceBytes:10 };
  const batch = [file('user.h'), file('main.cpp')];
  assert.deepEqual(await readSources(batch, state), {'user.h':'abc','main.cpp':'abc'});
  await assert.rejects(readSources([...batch, file('aux.c')],state), /最多/);
  await assert.rejects(readSources([batch[0], file('USER.h')],state), /重名/);
  await assert.rejects(readSources([file('sketch.ino')],state), /重名/);
  await assert.rejects(readSources([file('../file.h')],state), /文件名/);
  await assert.rejects(readSources([file('a.h','你好啊')],state), /超过/);
  await assert.rejects(readSources([file('b.h','\0')],state), /文本/);
  const pending = readSources(batch, state);
  state.files = {'sketch.ino':'new'};
  await assert.rejects(pending, /切换/);
  assert.deepEqual(state.files, {'sketch.ino':'new'});
});
