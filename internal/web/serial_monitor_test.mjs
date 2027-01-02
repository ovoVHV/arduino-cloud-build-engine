import test from 'node:test';
import assert from 'node:assert/strict';
import { encodeSerial, SerialLog, lineText } from './static/serial-monitor.mjs';

const bytes = text => new TextEncoder().encode(text);

test('text sends the selected line ending, including an empty command', () => {
  for (const [name, suffix] of Object.entries({ none: '', lf: '\n', cr: '\r', crlf: '\r\n' })) {
    assert.deepEqual(encodeSerial('温度', 'text', name), bytes('温度' + suffix));
  }
  assert.deepEqual(encodeSerial('', 'text', 'crlf'), Uint8Array.of(13, 10));
});

test('HEX accepts whole bytes only and never appends a text terminator', () => {
  assert.deepEqual(encodeSerial('00 0xFF,aa0d 0A', 'hex', 'crlf'), Uint8Array.of(0,255,170,13,10));
  for (const bad of ['', '0', '0x', 'FF 1', 'a b', '12zz', '-1']) {
    assert.throws(() => encodeSerial(bad, 'hex'), /HEX/);
  }
});

test('split UTF-8 and CRLF survive interleaved writes, both views use original bytes', () => {
  const log = new SerialLog();
  const message = bytes('温度\r\n');
  log.receive(message.slice(0, 2));
  assert.equal(lineText(log.rows[0], false), '');
  log.sent(Uint8Array.of(0, 255), true);
  log.receive(message.slice(2, -1));
  log.receive(bytes('\nok\rnext\n'));
  assert.deepEqual(log.rows.map(r => lineText(r, false)), ['温度', '00 FF', 'ok', 'next']);
  assert.equal(lineText(log.rows[0], true), 'E6 B8 A9 E5 BA A6 0D 0A');
  assert.equal(log.rx, bytes('温度\r\nok\rnext\n').length);
  assert.equal(log.tx, 2);
  log.receive(bytes('a'.repeat(1023) + '好\n'));
  assert.equal(lineText(log.rows.at(-2), false), 'a'.repeat(1023) + '好');
});

test('port boundaries terminate fragments; noisy or unterminated input stays bounded', () => {
  const log = new SerialLog();
  log.receive(bytes('A'));
  log.note('disconnect', true);
  log.receive(bytes('B'));
  assert.deepEqual(log.rows.map(r => r.kind), ['rx', 'error', 'rx']);
  log.receive(new Uint8Array(200000));
  assert(log.dropped && log.size <= 128 * 1024);
  log.receive(bytes('x\n'.repeat(5000)));
  assert.equal(log.rows.length, 1000);
  assert.equal(log.rx, 210002);
  log.clear();
  assert.equal(log.size + log.rows.length + log.rx + log.tx, 0);
  assert.equal(log.dropped, false);
});
