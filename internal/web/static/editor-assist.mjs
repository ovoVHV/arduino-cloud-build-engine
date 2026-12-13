// Pure, zero-dependency code editor assist for Arduino / C++ (<textarea>).
// Handles auto-closing brackets/quotes, #include <>, selection wrapping,
// skip-over closing chars, smart Enter expansion, auto-dedent '}',
// pair Backspace deletion, multi-line Tab/Shift+Tab, and Ctrl+/ comments.

export const BRACKET_PAIRS = Object.freeze({
  '(': ')',
  '[': ']',
  '{': '}',
});

export const QUOTE_CHARS = new Set(['"', "'"]);

export const CLOSING_TO_OPEN = Object.freeze({
  ')': '(',
  ']': '[',
  '}': '{',
});

export const ALL_PAIRS = Object.freeze({
  '(': ')',
  '[': ']',
  '{': '}',
  '"': '"',
  "'": "'",
  '<': '>',
});

function countPrecedingBackslashes(str, idx) {
  let count = 0;
  for (let i = idx - 1; i >= 0 && str[i] === '\\'; i--) count++;
  return count;
}

function getLineBounds(val, pos) {
  const lineStart = val.lastIndexOf('\n', pos - 1) + 1;
  const nl = val.indexOf('\n', pos);
  const lineEnd = nl === -1 ? val.length : nl;
  return { lineStart, lineEnd };
}

function isIncludeDirectivePrefix(val, pos) {
  const { lineStart } = getLineBounds(val, pos);
  const before = val.slice(lineStart, pos);
  return /^\s*#\s*include\s+$/.test(before);
}

function isInsideIncludeAngle(val, pos) {
  const { lineStart, lineEnd } = getLineBounds(val, pos);
  const before = val.slice(lineStart, pos);
  const after = val.slice(pos, lineEnd);
  return /^\s*#\s*include\s+<[^>]*$/.test(before) && after.startsWith('>');
}

// Count unescaped occurrences of open/close on the current line (ignoring strings)
// to avoid skipping over a closing bracket when the line is actually missing one.
function shouldSkipClosingBracket(val, pos, closeChar) {
  if (val[pos] !== closeChar) return false;
  const openChar = CLOSING_TO_OPEN[closeChar];
  if (!openChar) return false;

  const { lineStart, lineEnd } = getLineBounds(val, pos);
  const line = val.slice(lineStart, lineEnd);
  let opens = 0;
  let closes = 0;
  let inQuote = '';

  for (let i = 0; i < line.length; i++) {
    const ch = line[i];
    if (inQuote) {
      if (ch === '\\') { i++; continue; }
      if (ch === inQuote) inQuote = '';
      continue;
    }
    if (ch === '/' && line[i + 1] === '/') break;
    if (ch === '"' || ch === "'") { inQuote = ch; continue; }
    if (ch === openChar) opens++;
    else if (ch === closeChar) closes++;
  }
  // Skip over only if the line is already balanced or has surplus closings.
  return opens <= closes;
}

/**
 * Compute an editor edit operation for a keydown event.
 * Returns null if the browser should handle the key natively.
 *
 * Result shape:
 *   { replaceStart, replaceEnd, insertText, selStart, selEnd }
 *   or { skipTo } (cursor move only, no text mutation)
 */
export function computeEditorKeyEdit(val, start, end, key, { ctrlKey = false, metaKey = false, altKey = false, shiftKey = false, isComposing = false } = {}) {
  if (isComposing || altKey) return null;

  // Ctrl+/ or Cmd+/ toggle line comment
  if ((ctrlKey || metaKey) && key === '/') {
    const lineStart = val.lastIndexOf('\n', start - 1) + 1;
    const lineEndIdx = val.indexOf('\n', end);
    const lineEnd = lineEndIdx === -1 ? val.length : lineEndIdx;
    const block = val.slice(lineStart, lineEnd);
    const lines = block.split('\n');
    const allCommented = lines.every((l) => /^\s*\/\//.test(l));
    const updated = lines
      .map((l) => (allCommented ? l.replace(/^(\s*)\/\/\s?/, '$1') : '// ' + l))
      .join('\n');
    return {
      replaceStart: lineStart,
      replaceEnd: lineEnd,
      insertText: updated,
      selStart: lineStart,
      selEnd: lineStart + updated.length,
    };
  }

  if (ctrlKey || metaKey) return null;

  // Tab / Shift+Tab (single-line or multi-line block indent)
  if (key === 'Tab') {
    if (start !== end && val.slice(start, end).includes('\n')) {
      const lineStart = val.lastIndexOf('\n', start - 1) + 1;
      const lineEndIdx = val.indexOf('\n', end);
      const lineEnd = lineEndIdx === -1 ? val.length : lineEndIdx;
      const lines = val.slice(lineStart, lineEnd).split('\n');
      const updated = shiftKey
        ? lines.map((l) => (l.startsWith('  ') ? l.slice(2) : l.startsWith('\t') ? l.slice(1) : l)).join('\n')
        : lines.map((l) => '  ' + l).join('\n');
      return {
        replaceStart: lineStart,
        replaceEnd: lineEnd,
        insertText: updated,
        selStart: lineStart,
        selEnd: lineStart + updated.length,
      };
    }
    if (shiftKey) {
      const lineStart = val.lastIndexOf('\n', start - 1) + 1;
      if (val.slice(lineStart, lineStart + 2) === '  ') {
        return {
          replaceStart: lineStart,
          replaceEnd: lineStart + 2,
          insertText: '',
          selStart: Math.max(lineStart, start - 2),
          selEnd: Math.max(lineStart, end - 2),
        };
      }
      if (val[lineStart] === '\t') {
        return {
          replaceStart: lineStart,
          replaceEnd: lineStart + 1,
          insertText: '',
          selStart: Math.max(lineStart, start - 1),
          selEnd: Math.max(lineStart, end - 1),
        };
      }
      return { skipTo: start }; // consume Shift+Tab without leaving editor
    }
    return {
      replaceStart: start,
      replaceEnd: end,
      insertText: '  ',
      selStart: start + 2,
      selEnd: start + 2,
    };
  }

  // Selection wrapping: typing (, [, {, ", ' with text selected wraps it
  if (start !== end && (BRACKET_PAIRS[key] || QUOTE_CHARS.has(key))) {
    const close = BRACKET_PAIRS[key] || key;
    const selected = val.slice(start, end);
    return {
      replaceStart: start,
      replaceEnd: end,
      insertText: key + selected + close,
      selStart: start + 1,
      selEnd: end + 1,
    };
  }

  // Only collapsed-cursor edits below
  if (start !== end) return null;

  const prev = start > 0 ? val[start - 1] : '';
  const next = start < val.length ? val[start] : '';

  // Backspace: delete empty pair in one keystroke
  if (key === 'Backspace') {
    if (prev && ALL_PAIRS[prev] === next) {
      if (prev === '<' && !isIncludeDirectivePrefix(val, start - 1)) {
        return null;
      }
      return {
        replaceStart: start - 1,
        replaceEnd: start + 1,
        insertText: '',
        selStart: start - 1,
        selEnd: start - 1,
      };
    }
    return null;
  }

  // Enter: smart block expansion for {|}, (|), [|], or auto-indent after '{'
  if (key === 'Enter') {
    const { lineStart } = getLineBounds(val, start);
    const beforeCursor = val.slice(lineStart, start);
    const indentMatch = beforeCursor.match(/^(\s*)/);
    const baseIndent = indentMatch ? indentMatch[1] : '';

    if (prev && BRACKET_PAIRS[prev] && BRACKET_PAIRS[prev] === next) {
      const innerIndent = baseIndent + '  ';
      const insertText = `\n${innerIndent}\n${baseIndent}`;
      const cursorPos = start + 1 + innerIndent.length;
      return {
        replaceStart: start,
        replaceEnd: start,
        insertText,
        selStart: cursorPos,
        selEnd: cursorPos,
      };
    }

    let nextIndent = baseIndent;
    if (beforeCursor.trimEnd().endsWith('{')) nextIndent += '  ';
    const insertText = '\n' + nextIndent;
    return {
      replaceStart: start,
      replaceEnd: start,
      insertText,
      selStart: start + insertText.length,
      selEnd: start + insertText.length,
    };
  }

  // Context-aware #include <...> auto-close & skip-over
  if (key === '<' && isIncludeDirectivePrefix(val, start)) {
    return {
      replaceStart: start,
      replaceEnd: start,
      insertText: '<>',
      selStart: start + 1,
      selEnd: start + 1,
    };
  }
  if (key === '>' && isInsideIncludeAngle(val, start)) {
    return { skipTo: start + 1 };
  }

  // Quotes: " and '
  if (QUOTE_CHARS.has(key)) {
    // Escaped quote (odd number of backslashes before cursor) -> insert literally
    if (countPrecedingBackslashes(val, start) % 2 === 1) return null;
    // Skip-over when typing the closing quote that already sits at cursor
    if (next === key) {
      return { skipTo: start + 1 };
    }
    // Don't auto-pair apostrophes inside words/numbers (e.g. don't, 1'000)
    if (key === "'" && /[A-Za-z0-9_]/.test(prev)) return null;
    // Don't auto-pair if immediately before an identifier character
    if (/[A-Za-z0-9_]/.test(next)) return null;

    return {
      replaceStart: start,
      replaceEnd: start,
      insertText: key + key,
      selStart: start + 1,
      selEnd: start + 1,
    };
  }

  // Opening brackets: (, [, {
  if (BRACKET_PAIRS[key]) {
    const close = BRACKET_PAIRS[key];
    // Don't auto-close right before an identifier/number (e.g., adding '(' before 'foo')
    if (/[A-Za-z0-9_]/.test(next)) return null;
    return {
      replaceStart: start,
      replaceEnd: start,
      insertText: key + close,
      selStart: start + 1,
      selEnd: start + 1,
    };
  }

  // Closing brackets: ), ], }
  if (CLOSING_TO_OPEN[key]) {
    // 1. Skip-over if the matching closing char is already right under cursor
    if (shouldSkipClosingBracket(val, start, key)) {
      return { skipTo: start + 1 };
    }
    // 2. Auto-dedent '}' when typed on a whitespace-only indented line
    if (key === '}') {
      const { lineStart } = getLineBounds(val, start);
      const before = val.slice(lineStart, start);
      if (/^[ ]{2,}$/.test(before) && (!next || next === '\n')) {
        return {
          replaceStart: start - 2,
          replaceEnd: start,
          insertText: '}',
          selStart: start - 1,
          selEnd: start - 1,
        };
      }
    }
  }

  return null;
}

/**
 * Find the matching bracket pair for a cursor position in C/C++ code,
 * cleanly skipping strings, char literals, and line/block comments.
 * Returns { openIdx, closeIdx, matched: boolean } or null when cursor is not adjacent to a bracket.
 */
export function findMatchingBracket(code, cursorOffset) {
  if (!code || cursorOffset < 0 || cursorOffset > code.length) return null;

  // Prefer bracket immediately before cursor (like typing `foo()`), else right after cursor
  let targetIdx = -1;
  const isBracket = (ch) => ch === '(' || ch === ')' || ch === '[' || ch === ']' || ch === '{' || ch === '}';
  if (cursorOffset > 0 && isBracket(code[cursorOffset - 1])) {
    targetIdx = cursorOffset - 1;
  } else if (cursorOffset < code.length && isBracket(code[cursorOffset])) {
    targetIdx = cursorOffset;
  }
  if (targetIdx === -1) return null;

  // Tokenize code positions that are actual code brackets (not inside comments or strings)
  const bracketPositions = [];
  let inLineComment = false;
  let inBlockComment = false;
  let inQuote = '';

  for (let i = 0; i < code.length; i++) {
    const ch = code[i];
    const nxt = i + 1 < code.length ? code[i + 1] : '';

    if (inLineComment) {
      if (ch === '\n') inLineComment = false;
      continue;
    }
    if (inBlockComment) {
      if (ch === '*' && nxt === '/') { inBlockComment = false; i++; }
      continue;
    }
    if (inQuote) {
      if (ch === '\\') { i++; continue; }
      if (ch === inQuote || ch === '\n') inQuote = '';
      continue;
    }
    if (ch === '/' && nxt === '/') { inLineComment = true; i++; continue; }
    if (ch === '/' && nxt === '*') { inBlockComment = true; i++; continue; }
    if (ch === '"' || ch === "'") { inQuote = ch; continue; }

    if (isBracket(ch)) {
      bracketPositions.push({ idx: i, ch });
    }
  }

  const posInList = bracketPositions.findIndex((b) => b.idx === targetIdx);
  if (posInList === -1) return null; // target bracket was inside a comment or string

  const target = bracketPositions[posInList];
  if (BRACKET_PAIRS[target.ch]) {
    const expectedClose = BRACKET_PAIRS[target.ch];
    let depth = 0;
    for (let j = posInList; j < bracketPositions.length; j++) {
      const b = bracketPositions[j];
      if (b.ch === target.ch) depth++;
      else if (b.ch === expectedClose) {
        depth--;
        if (depth === 0) {
          return { openIdx: target.idx, closeIdx: b.idx, matched: true };
        }
      }
    }
    return { openIdx: target.idx, closeIdx: -1, matched: false };
  } else {
    const expectedOpen = CLOSING_TO_OPEN[target.ch];
    let depth = 0;
    for (let j = posInList; j >= 0; j--) {
      const b = bracketPositions[j];
      if (b.ch === target.ch) depth++;
      else if (b.ch === expectedOpen) {
        depth--;
        if (depth === 0) {
          return { openIdx: b.idx, closeIdx: target.idx, matched: true };
        }
      }
    }
    return { openIdx: -1, closeIdx: target.idx, matched: false };
  }
}

/**
 * Apply a computed edit to an HTMLTextAreaElement while preserving the browser's
 * native Undo/Redo stack (Ctrl+Z / Ctrl+Y) whenever supported.
 */
export function applyEditorEdit(editor, edit) {
  if (!edit) return false;
  if (typeof edit.skipTo === 'number') {
    editor.setSelectionRange(edit.skipTo, edit.skipTo);
    return true;
  }

  const { replaceStart, replaceEnd, insertText, selStart, selEnd } = edit;
  editor.focus();
  editor.setSelectionRange(replaceStart, replaceEnd);

  let usedExec = false;
  try {
    if (typeof document !== 'undefined' && typeof document.execCommand === 'function') {
      usedExec = document.execCommand('insertText', false, insertText);
    }
  } catch (_) {
    usedExec = false;
  }

  if (!usedExec) {
    if (typeof editor.setRangeText === 'function') {
      editor.setRangeText(insertText, replaceStart, replaceEnd, 'end');
    } else {
      editor.value = editor.value.slice(0, replaceStart) + insertText + editor.value.slice(replaceEnd);
    }
  }
  editor.setSelectionRange(selStart, selEnd);
  return true;
}
