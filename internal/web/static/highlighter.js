// Zero-dependency, pixel-accurate C/C++/Arduino/ESP32 syntax highlighter & GCC error parser.

const CPP_KEYWORDS = new Set([
  'alignas', 'alignof', 'auto', 'bool', 'break', 'case', 'catch', 'char', 'class',
  'const', 'constexpr', 'continue', 'default', 'delete', 'do', 'double', 'else',
  'enum', 'explicit', 'extern', 'false', 'float', 'for', 'friend', 'goto', 'if',
  'inline', 'int', 'long', 'mutable', 'namespace', 'new', 'noexcept', 'nullptr',
  'operator', 'private', 'protected', 'public', 'register', 'return', 'short',
  'signed', 'sizeof', 'static', 'static_cast', 'struct', 'switch', 'template',
  'this', 'throw', 'true', 'try', 'typedef', 'typename', 'union', 'unsigned',
  'using', 'virtual', 'void', 'volatile', 'while',
  'int8_t', 'int16_t', 'int32_t', 'int64_t', 'uint8_t', 'uint16_t', 'uint32_t',
  'uint64_t', 'size_t', 'byte', 'word', 'boolean', 'String', 'PROGMEM', 'IRAM_ATTR',
]);

const ARDUINO_API = new Set([
  'setup', 'loop', 'Serial', 'Serial0', 'Serial1', 'Serial2', 'Wire', 'SPI',
  'WiFi', 'WiFiClient', 'WiFiServer', 'HTTPClient', 'WebServer', 'ESP', 'Preferences',
  'LittleFS', 'SPIFFS', 'FS', 'File', 'SD', 'Servo', 'JsonDocument', 'PubSubClient',
  'Adafruit_NeoPixel', 'Adafruit_SSD1306', 'Adafruit_GFX', 'DHT', 'OneWire',
  'DallasTemperature', 'LiquidCrystal_I2C',
  'pinMode', 'digitalWrite', 'digitalRead', 'analogRead', 'analogWrite', 'tone', 'noTone',
  'delay', 'delayMicroseconds', 'millis', 'micros', 'attachInterrupt', 'detachInterrupt',
  'map', 'constrain', 'min', 'max', 'abs', 'random', 'randomSeed', 'F',
  'serializeJson', 'deserializeJson',
]);

const ARDUINO_CONSTS = new Set([
  'HIGH', 'LOW', 'INPUT', 'OUTPUT', 'INPUT_PULLUP', 'INPUT_PULLDOWN',
  'LED_BUILTIN', 'WIFI_STA', 'WIFI_AP', 'WIFI_AP_STA', 'WL_CONNECTED',
  'NEO_GRB', 'NEO_RGB', 'NEO_KHZ800', 'DHT11', 'DHT22', 'SSD1306_SWITCHCAPVCC',
  'SSD1306_WHITE', 'SSD1306_BLACK', 'DEC', 'HEX', 'OCT', 'BIN', 'PI',
  'A0', 'A1', 'A2', 'A3', 'A4', 'A5', 'NULL', 'RISING', 'FALLING', 'CHANGE',
]);

function escHtml(s) {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;');
}

// Tokenize a single line while carrying block-comment state cleanly across lines.
function highlightLine(line, inBlockComment, lineOffset = 0, matchBrackets = null) {
  let out = '';
  let i = 0;
  const n = line.length;

  // Handle preprocessor directive lines cleanly when not inside a block comment
  if (!inBlockComment) {
    const ppMatch = line.match(/^(\s*)(#\s*[a-zA-Z_]\w*)(.*)$/);
    if (ppMatch) {
      const [, indent, dir, rest] = ppMatch;
      const restOffset = lineOffset + indent.length + dir.length;
      out += escHtml(indent);
      out += `<span class="tok-pp">${escHtml(dir)}</span>`;
      if (/^#\s*include\b/.test(dir)) {
        const incMatch = rest.match(/^(\s*)(<[^>]+>|"[^"]+")(.*)$/);
        if (incMatch) {
          out += escHtml(incMatch[1]);
          out += `<span class="tok-hdr">${escHtml(incMatch[2])}</span>`;
          const tailOffset = restOffset + incMatch[1].length + incMatch[2].length;
          const tail = highlightLine(incMatch[3], false, tailOffset, matchBrackets);
          return { html: out + tail.html, inBlockComment: tail.inBlockComment };
        }
      }
      const tail = highlightLine(rest, false, restOffset, matchBrackets);
      return { html: out + tail.html, inBlockComment: tail.inBlockComment };
    }
  }

  while (i < n) {
    if (inBlockComment) {
      const end = line.indexOf('*/', i);
      if (end === -1) {
        out += `<span class="tok-cmt">${escHtml(line.slice(i))}</span>`;
        return { html: out, inBlockComment: true };
      }
      out += `<span class="tok-cmt">${escHtml(line.slice(i, end + 2))}</span>`;
      i = end + 2;
      inBlockComment = false;
      continue;
    }

    const ch = line[i];
    const next = i + 1 < n ? line[i + 1] : '';

    // Line comment
    if (ch === '/' && next === '/') {
      out += `<span class="tok-cmt">${escHtml(line.slice(i))}</span>`;
      break;
    }

    // Block comment start
    if (ch === '/' && next === '*') {
      const end = line.indexOf('*/', i + 2);
      if (end === -1) {
        out += `<span class="tok-cmt">${escHtml(line.slice(i))}</span>`;
        return { html: out, inBlockComment: true };
      }
      out += `<span class="tok-cmt">${escHtml(line.slice(i, end + 2))}</span>`;
      i = end + 2;
      continue;
    }

    // String or char literal
    if (ch === '"' || ch === "'") {
      let j = i + 1;
      while (j < n) {
        if (line[j] === '\\' && j + 1 < n) {
          j += 2;
          continue;
        }
        if (line[j] === ch) {
          j++;
          break;
        }
        j++;
      }
      out += `<span class="tok-str">${escHtml(line.slice(i, j))}</span>`;
      i = j;
      continue;
    }

    // Number literal (hex / binary / float / int with suffix)
    if ((ch >= '0' && ch <= '9') || (ch === '.' && next >= '0' && next <= '9')) {
      const m = line.slice(i).match(/^(?:0[xX][0-9a-fA-F_]+|0[bB][01_]+|\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)[uUlLfF]*/);
      if (m) {
        out += `<span class="tok-num">${escHtml(m[0])}</span>`;
        i += m[0].length;
        continue;
      }
    }

    // Identifier
    if ((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || ch === '_') {
      let j = i + 1;
      while (j < n && /[A-Za-z0-9_]/.test(line[j])) j++;
      const word = line.slice(i, j);

      // Peek for function call '('
      let k = j;
      while (k < n && line[k] === ' ') k++;
      const isCall = line[k] === '(';

      if (CPP_KEYWORDS.has(word)) {
        out += `<span class="tok-kw">${escHtml(word)}</span>`;
      } else if (ARDUINO_CONSTS.has(word)) {
        out += `<span class="tok-const">${escHtml(word)}</span>`;
      } else if (ARDUINO_API.has(word)) {
        out += `<span class="tok-api">${escHtml(word)}</span>`;
      } else if (isCall) {
        out += `<span class="tok-fn">${escHtml(word)}</span>`;
      } else if (/^[A-Z][A-Z0-9_]{2,}$/.test(word)) {
        out += `<span class="tok-const">${escHtml(word)}</span>`;
      } else {
        out += escHtml(word);
      }
      i = j;
      continue;
    }

    // Operators & punctuation
    if ('{}()[]'.includes(ch)) {
      const absIdx = lineOffset + i;
      let cls = 'tok-br';
      if (matchBrackets && (absIdx === matchBrackets.openIdx || absIdx === matchBrackets.closeIdx)) {
        cls += matchBrackets.matched ? ' tok-br-match' : ' tok-br-unmatched';
      }
      out += `<span class="${cls}">${escHtml(ch)}</span>`;
      i++;
      continue;
    }
    if ('=+-*/%&|^!<>?:~'.includes(ch)) {
      out += `<span class="tok-op">${escHtml(ch)}</span>`;
      i++;
      continue;
    }

    out += escHtml(ch);
    i++;
  }

  return { html: out, inBlockComment };
}

export function highlightCpp(code, { activeLine = -1, errorLines = null, matchBrackets = null } = {}) {
  const lines = code.split('\n');
  let inBlock = false;
  let lineOffset = 0;
  const rendered = new Array(lines.length);
  for (let idx = 0; idx < lines.length; idx++) {
    const lineNo = idx + 1;
    const res = highlightLine(lines[idx], inBlock, lineOffset, matchBrackets);
    inBlock = res.inBlockComment;
    lineOffset += lines[idx].length + 1;
    let cls = 'hl-line';
    if (errorLines && errorLines.has(lineNo)) cls += ' is-err';
    else if (lineNo === activeLine) cls += ' is-active';
    rendered[idx] = `<span class="${cls}">${res.html || '&#8203;'}</span>`;
  }
  return rendered.join('');
}

// Parse GCC diagnostics like "/work/sketch/sketch.ino:14:5: error: ..." or "math_helper.cpp:3:12: error:"
export function parseGccDiagnostic(line) {
  const m = line.match(/(?:^|[/\\])([A-Za-z0-9._-]+\.(?:ino|cpp|c|h|hpp)):(\d+):(\d+):\s*(fatal error|error|warning):/i);
  if (!m) return null;
  return {
    file: m[1],
    line: parseInt(m[2], 10),
    col: parseInt(m[3], 10),
    severity: m[4].toLowerCase().includes('error') ? 'error' : 'warning',
  };
}
