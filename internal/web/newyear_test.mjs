import test from 'node:test';
import assert from 'node:assert/strict';
import { formatCountdown, getNewYearPhase } from './static/newyear.mjs';

test('getNewYearPhase accurately resolves Beijing UTC+8 seasonal window and midnight transition', () => {
  // Dec 24 23:59:59 CST -> inactive
  assert.equal(getNewYearPhase(Date.parse('2026-12-24T23:59:59+08:00')).active, false);

  // Dec 25 00:00:00 CST -> countdown to 2027
  const dec25 = getNewYearPhase(Date.parse('2026-12-25T00:00:00+08:00'));
  assert.equal(dec25.active, true);
  assert.equal(dec25.phase, 'countdown');
  assert.equal(dec25.targetYear, 2027);
  assert.equal(dec25.remainingMs, 7 * 86400 * 1000);

  // Dec 31 21:41:44 CST -> 02:18:16 remaining
  const eve = getNewYearPhase(Date.parse('2026-12-31T21:41:44+08:00'));
  assert.equal(eve.phase, 'countdown');
  assert.equal(eve.targetYear, 2027);
  assert.equal(formatCountdown(eve.remainingMs, false), '02:18:16');
  assert.equal(formatCountdown(eve.remainingMs, true), '02:18:16');

  // Dec 31 23:59:55 CST -> 5s left
  const final5 = getNewYearPhase(Date.parse('2026-12-31T23:59:55+08:00'));
  assert.equal(final5.phase, 'countdown');
  assert.equal(final5.remainingMs, 5000);
  assert.equal(formatCountdown(final5.remainingMs), '00:00:05');

  // Jan 1 00:00:00 CST -> celebrate 2027!
  const midnight = getNewYearPhase(Date.parse('2027-01-01T00:00:00+08:00'));
  assert.equal(midnight.active, true);
  assert.equal(midnight.phase, 'celebrate');
  assert.equal(midnight.targetYear, 2027);
  assert.equal(midnight.remainingMs, 0);

  // Jan 3 23:59:59 CST -> still celebrating 2027
  const jan3 = getNewYearPhase(Date.parse('2027-01-03T23:59:59+08:00'));
  assert.equal(jan3.active, true);
  assert.equal(jan3.phase, 'celebrate');

  // Jan 4 00:00:00 CST -> automatically hidden (inactive)
  assert.equal(getNewYearPhase(Date.parse('2027-01-04T00:00:00+08:00')).active, false);
});

test('formatCountdown formats multi-day and sub-day values cleanly', () => {
  assert.equal(formatCountdown(2 * 86400_000 + 3 * 3600_000 + 4 * 60_000 + 5_000, false), '2天 03:04:05');
  assert.equal(formatCountdown(2 * 86400_000 + 3 * 3600_000 + 4 * 60_000 + 5_000, true), '2天 03:04');
  assert.equal(formatCountdown(0), '00:00:00');
});
