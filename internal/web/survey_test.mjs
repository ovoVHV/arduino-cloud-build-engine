import test from 'node:test';
import assert from 'node:assert/strict';
import { shouldInvite } from './static/survey.mjs';

test('invite only on return or reload, and respect dismissal and completion', () => {
  for (const state of [null, undefined, 'done', 'invalid', '10001']) {
    assert.equal(shouldInvite(state, 'reload', 10000), false);
  }
  assert.equal(shouldInvite('seen', 'navigate', 10000), true);
  assert.equal(shouldInvite('seen', 'back_forward', 10000), false);
  assert.equal(shouldInvite('10000', 'reload', 10000), true);
  assert.equal(shouldInvite('10000', 'navigate', 10001), true);
});
