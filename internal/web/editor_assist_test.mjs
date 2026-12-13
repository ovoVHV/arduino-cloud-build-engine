import test from 'node:test';
import assert from 'node:assert/strict';
import { computeEditorKeyEdit, findMatchingBracket } from './static/editor-assist.mjs';

function applySim(val, start, end, key, mods = {}) {
  const edit = computeEditorKeyEdit(val, start, end, key, mods);
  if (!edit) return null;
  if (typeof edit.skipTo === 'number') {
    return { val, start: edit.skipTo, end: edit.skipTo, skipped: true };
  }
  const nextVal = val.slice(0, edit.replaceStart) + edit.insertText + val.slice(edit.replaceEnd);
  return { val: nextVal, start: edit.selStart, end: edit.selEnd, skipped: false };
}

test('auto-closes (), [], {}, "", \'\' and #include <> cleanly', () => {
  assert.deepEqual(applySim('delay', 5, 5, '('), { val: 'delay()', start: 6, end: 6, skipped: false });
  assert.deepEqual(applySim('arr', 3, 3, '['), { val: 'arr[]', start: 4, end: 4, skipped: false });
  assert.deepEqual(applySim('void setup() ', 13, 13, '{'), { val: 'void setup() {}', start: 14, end: 14, skipped: false });
  assert.deepEqual(applySim('Serial.print(', 13, 13, '"'), { val: 'Serial.print(""', start: 14, end: 14, skipped: false });
  assert.deepEqual(applySim('char c = ', 9, 9, "'"), { val: "char c = ''", start: 10, end: 10, skipped: false });
  assert.deepEqual(applySim('#include ', 9, 9, '<'), { val: '#include <>', start: 10, end: 10, skipped: false });
  // Ordinary '<' comparison must NOT auto-close!
  assert.equal(applySim('if (a ', 6, 6, '<'), null);
});

test('does not auto-close in noisy contexts (before identifiers, apostrophes, escaped quotes, IME)', () => {
  assert.equal(applySim('foo', 0, 0, '('), null);
  assert.equal(applySim('// don', 6, 6, "'"), null);
  assert.equal(applySim('1000', 1, 1, "'"), null);
  assert.equal(applySim('"hi\\', 4, 4, '"'), null);
  assert.equal(applySim('delay', 5, 5, '(', { isComposing: true }), null);
});

test('skips over closing brackets/quotes when balanced, inserts when unbalanced', () => {
  assert.deepEqual(applySim('delay(500)', 9, 9, ')'), { val: 'delay(500)', start: 10, end: 10, skipped: true });
  assert.deepEqual(applySim('"hello"', 6, 6, '"'), { val: '"hello"', start: 7, end: 7, skipped: true });
  assert.deepEqual(applySim('#include <Wire.h>', 16, 16, '>'), { val: '#include <Wire.h>', start: 17, end: 17, skipped: true });
  // Missing one ')' on the line: must NOT skip over!
  assert.equal(applySim('foo(bar()', 8, 8, ')'), null);
});

test('wraps selected text when typing opening bracket or quote', () => {
  assert.deepEqual(applySim('digitalWrite(pin, HIGH)', 13, 16, '('), {
    val: 'digitalWrite((pin), HIGH)',
    start: 14,
    end: 17,
    skipped: false,
  });
  assert.deepEqual(applySim('hello', 0, 5, '"'), {
    val: '"hello"',
    start: 1,
    end: 6,
    skipped: false,
  });
});

test('Enter expands {|} into 3 indented lines and Backspace deletes empty pairs', () => {
  const expanded = applySim('  if (ok) {}', 11, 11, 'Enter');
  assert.deepEqual(expanded, {
    val: '  if (ok) {\n    \n  }',
    start: 16,
    end: 16,
    skipped: false,
  });

  assert.deepEqual(applySim('delay()', 6, 6, 'Backspace'), { val: 'delay', start: 5, end: 5, skipped: false });
  assert.deepEqual(applySim('""', 1, 1, 'Backspace'), { val: '', start: 0, end: 0, skipped: false });
  assert.deepEqual(applySim('#include <>', 10, 10, 'Backspace'), { val: '#include ', start: 9, end: 9, skipped: false });
  // Non-include '<>' should not pair-delete
  assert.equal(applySim('a<>b', 2, 2, 'Backspace'), null);
});

test('auto-dedents closing brace on whitespace-only indented line and supports multi-line Tab', () => {
  assert.deepEqual(applySim('void loop() {\n  ', 16, 16, '}'), {
    val: 'void loop() {\n}',
    start: 15,
    end: 15,
    skipped: false,
  });

  const indented = applySim('a();\nb();', 0, 9, 'Tab');
  assert.equal(indented.val, '  a();\n  b();');
  const dedented = applySim('  a();\n  b();', 0, 13, 'Tab', { shiftKey: true });
  assert.equal(dedented.val, 'a();\nb();');
});

test('findMatchingBracket matches nested pairs and ignores comments & strings', () => {
  const code = 'void f() { Serial.print(") }"); /* ( */ if (a[0]) {} }';
  const m1 = findMatchingBracket(code, 10); // right after '{' at index 9
  assert.deepEqual(m1, { openIdx: 9, closeIdx: code.length - 1, matched: true });

  const m2 = findMatchingBracket(code, code.length); // right after final '}'
  assert.deepEqual(m2, { openIdx: 9, closeIdx: code.length - 1, matched: true });

  // Inside string literal: should return null
  const insideStrIdx = code.indexOf(')') + 1;
  assert.equal(findMatchingBracket(code, code.indexOf('") }")') + 1), null);
  assert.ok(insideStrIdx > 0);

  // Unmatched bracket reports matched: false
  const unm = findMatchingBracket('void f( { }', 7);
  assert.deepEqual(unm, { openIdx: 6, closeIdx: -1, matched: false });
});
