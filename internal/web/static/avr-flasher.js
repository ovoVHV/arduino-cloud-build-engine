// AVR serial bootloaders: STK500v1 (Uno/Nano/Mega 1280), STK500v2 (Mega 2560), AVR109 (32U4).
const STK_OK = 0x10;
const STK_INSYNC = 0x14;
const CRC_EOP = 0x20;
const STK_GET_SYNC = 0x30;
const STK_ENTER_PROGMODE = 0x50;
const STK_LEAVE_PROGMODE = 0x51;
const STK_LOAD_ADDRESS = 0x55;
const STK_PROG_PAGE = 0x64;
const STK_READ_SIGN = 0x75;

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

const cpus = {
  atmega328: { signature: '1e 95 0f', pageSize: 128, capacity: 32768 },
  atmega168: { signature: '1e 94 06', pageSize: 128, capacity: 16384 },
  atmega1280: { signature: '1e 97 03', pageSize: 256, capacity: 131072 },
};

export function parseIntelHex(hexText, pageSize = 128, capacity = 131072) {
  const flash = new Uint8Array(capacity).fill(0xff);
  const used = new Uint8Array(capacity);
  let base = 0, maxEnd = 0, eof = false;
  for (const raw of hexText.split(/\r?\n/)) {
    const line = raw.trim();
    if (!line) continue;
    if (eof || !/^:[0-9a-f]{10,520}$/i.test(line) || line.length !== 11 + 2 * parseInt(line.slice(1, 3), 16)) {
      throw new Error('Intel HEX 行格式或长度错误');
    }
    const record = Uint8Array.from(line.slice(1).match(/../g), pair => parseInt(pair, 16));
    if (record.reduce((sum, b) => sum + b, 0) & 255) throw new Error('Intel HEX 校验和错误');
    const [length, hi, lo, type] = record;
    const addr = hi * 256 + lo;
    const data = record.subarray(4, -1);
    if (type === 0) {
      const start = base + addr;
      if (!length || start + length > capacity) throw new Error('固件超出目标芯片的 Flash 应用区');
      if (used.subarray(start, start + length).includes(1)) throw new Error('Intel HEX 数据重叠');
      used.fill(1, start, start + length);
      flash.set(data, start);
      maxEnd = Math.max(maxEnd, start + length);
    } else if (addr || length !== [0, 0, 2, 4, 2, 4][type]) {
      throw new Error('Intel HEX 记录类型或参数无效');
    } else if (type === 1) {
      eof = true;
    } else if (type === 2 || type === 4) {
      base = (data[0] * 256 + data[1]) * (type === 2 ? 16 : 65536);
    }
  }
  if (!eof || !used[0] || !used[1] || (flash[0] === 255 && flash[1] === 255)) {
    throw new Error('Intel HEX 缺少结束标记或有效复位向量');
  }
  const image = flash.subarray(0, Math.ceil(maxEnd / pageSize) * pageSize);
  return { image, actualBytes: maxEnd, pageSize };
}

class BufferedReader {
  constructor(port, protocol = 'STK500') {
    this.protocol = protocol;
    this.reader = port.readable.getReader();
    this.buf = [];
    this.closed = false;
  }

  async readExact(count, timeoutMs = 1000) {
    const deadline = Date.now() + timeoutMs;
    while (this.buf.length < count) {
      const remaining = deadline - Date.now();
      if (remaining <= 0) {
        throw new Error(`${this.protocol} read timeout (want ${count}B, got ${this.buf.length}B)`);
      }
      this.pending ??= this.reader.read();
      let timer;
      const timeout = new Promise(resolve => {
        timer = setTimeout(() => resolve({ timeout: true }), remaining);
      });
      const res = await Promise.race([this.pending, timeout]).finally(() => clearTimeout(timer));
      if (res.timeout) {
        throw new Error(`${this.protocol} read timeout (want ${count}B, got ${this.buf.length}B)`);
      }
      this.pending = null;
      if (res.done) {
        this.closed = true;
        throw new Error('Serial stream closed unexpectedly');
      }
      if (res.value) {
        for (let i = 0; i < res.value.length; i++) this.buf.push(res.value[i]);
      }
    }
    return new Uint8Array(this.buf.splice(0, count));
  }

  clearBuffer() {
    this.buf.length = 0;
  }

  // Actively discard both buffered bytes and any already-in-flight/OS-queued RX bytes
  // until the serial stream stays quiet for quietMs (bounded by maxMs), preserving the
  // single pending reader promise so no subsequent reply bytes are lost or leaked.
  async drain(quietMs = 45, maxMs = 180) {
    this.buf.length = 0;
    const hardDeadline = Date.now() + maxMs;
    while (Date.now() < hardDeadline) {
      const waitMs = Math.min(quietMs, hardDeadline - Date.now());
      if (waitMs <= 0) break;
      this.pending ??= this.reader.read();
      let timer;
      const timeout = new Promise(resolve => {
        timer = setTimeout(() => resolve({ timeout: true }), waitMs);
      });
      const res = await Promise.race([this.pending, timeout]).finally(() => clearTimeout(timer));
      if (res.timeout) break;
      this.pending = null;
      if (res.done) {
        this.closed = true;
        break;
      }
    }
    this.buf.length = 0;
  }

  async release() {
    try {
      await this.reader.cancel();
    } catch (_) {}
    try {
      this.reader.releaseLock();
    } catch (_) {}
  }
}

// ArduinoCore-avr boards.txt: the sketch and Caterina enumerate separately.
function bootIds(fqbn) {
  if (fqbn === 'arduino:avr:leonardo') return [[0x2341, 0x36], [0x2a03, 0x36]];
  if (fqbn === 'arduino:avr:micro') return [[0x2341, 0x37], [0x2a03, 0x37], [0x2341, 0x237]];
  throw new Error('不支持的 Caterina 板型。');
}

export function caterinaFilters(fqbn, bootOnly = false) {
  return bootIds(fqbn).flatMap(([usbVendorId, pid]) =>
    (bootOnly ? [pid] : [pid, pid | 0x8000]).map(usbProductId => ({ usbVendorId, usbProductId })));
}

export function caterinaMode(port, fqbn) {
  if (!port?.getInfo || port.isWebUSB) return null;
  const { usbVendorId: vid, usbProductId: pid } = port.getInfo();
  for (const [vendor, boot] of bootIds(fqbn)) {
    if (vid !== vendor) continue;
    if (pid === boot) return 'boot';
    if (pid === (boot | 0x8000)) return 'sketch';
  }
  return null;
}

export async function caterinaBootPort({ port, fqbn, serial, authorize, checkTarget }) {
  const mode = caterinaMode(port, fqbn);
  if (!mode) throw new Error('串口与所选板型不匹配，请连接官方 Leonardo 或 Micro。');
  if (mode === 'boot') return port;
  const before = await serial.getPorts();
  if (!before.includes(port)) throw new Error('原串口已断开，请重新选口。');
  const known = before.filter(p => caterinaMode(p, fqbn));
  checkTarget();
  await port.open({ baudRate: 1200 });
  try {
    await port.setSignals({ dataTerminalReady: true });
    await port.setSignals({ dataTerminalReady: false });
  } finally {
    // The sketch can detach before the host finishes closing the port.
    try { await port.close(); } catch (_) {}
  }

  // Only auto-follow an unambiguous, newly enumerated, already granted port.
  // A first visit needs a fresh user gesture to grant the bootloader port.
  const deadline = Date.now() + 1600;
  while (known.length === 1 && Date.now() < deadline) {
    const ports = (await serial.getPorts()).filter(p => caterinaMode(p, fqbn));
    if (ports.length > 1) break;
    if (ports.length === 1 && ports[0] !== port && caterinaMode(ports[0], fqbn) === 'boot') {
      checkTarget();
      return ports[0];
    }
    await sleep(80);
  }
  checkTarget();
  const boot = await authorize(caterinaFilters(fqbn, true));
  if (before.includes(boot) || caterinaMode(boot, fqbn) !== 'boot') {
    throw new Error('不是本次复位后的启动串口。请只连接目标板，再按 RESET 重试。');
  }
  return boot;
}

export async function flashCaterina({ port, fw, beforeWrite, onLog = () => {}, onProgress = () => {} }) {
  if (caterinaMode(port, fw.baseFqbn) !== 'boot' || fw.archPool !== 'avr' || fw.ext !== '.hex' ||
      fw.fullFqbn !== fw.baseFqbn) throw new Error('启动串口或固件与目标板型不匹配。');
  // The top 4 KiB of the 32U4 are reserved for the bootloader.
  const { image, pageSize } = parseIntelHex(new TextDecoder().decode(fw.bytes), 128, 0x7000);
  await port.open({ baudRate: 57600 });
  let reader, writer;
  try {
    reader = new BufferedReader(port, 'AVR109');
    writer = port.writable.getWriter();
    const command = async (cmd, args = [], count = 1) => {
      const packet = Uint8Array.of(cmd.charCodeAt(0), ...args);
      let timer;
      const timeout = new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error('AVR109 串口发送超时')), 2000);
      });
      await Promise.race([writer.write(packet), timeout]).finally(() => clearTimeout(timer));
      const data = await reader.readExact(count, 1500);
      if (reader.buf.length || (count === 1 && data[0] !== 13)) {
        throw new Error('AVR109 响应无效：' + cmd);
      }
      return data;
    };
    // Caterina transmits only seven characters of its eight-character name.
    if (String.fromCharCode(...await command('S', [], 7)) !== 'CATERIN') {
      throw new Error('未识别到 Caterina 引导程序，请按 RESET 重试。');
    }
    const [block, high, low] = await command('b', [], 3);
    if (block !== 0x59 || high !== 0 || low !== pageSize) throw new Error('AVR109 不支持 128 字节页。');
    await command('P');
    const [sig3, sig2, sig1] = await command('s', [], 3);
    if (sig1 !== 0x1e || sig2 !== 0x95 || sig3 !== 0x87) {
      throw new Error('芯片不匹配：需要 ATmega32U4 (1E 95 87)，未写入。');
    }
    onLog('[AVR] Caterina · AVR109 · ATmega32U4 · 57600 baud');
    const address = offset => command('A', [offset >> 9, (offset >> 1) & 255]);
    // Caterina erases just the addressed page on B. Never issue chip erase.
    for (let offset = 0; offset < image.length; offset += pageSize) {
      await address(offset);
      if (!offset) beforeWrite();
      await command('B', [0, pageSize, 0x46, ...image.subarray(offset, offset + pageSize)]);
      onProgress('写入', offset + pageSize, image.length);
    }
    for (let offset = 0; offset < image.length; offset += pageSize) {
      await address(offset);
      const page = await command('g', [0, pageSize, 0x46], pageSize);
      const bad = page.findIndex((v, i) => v !== image[offset + i]);
      if (bad !== -1) throw new Error('AVR109 读回校验失败：0x' + (offset + bad).toString(16) + '，请重新烧录。');
      onProgress('校验', offset + pageSize, image.length);
    }
    await command('L');
    await command('E');
    onLog('[AVR] 已读回校验 ' + image.length + ' 字节，正在重启。');
  } finally {
    if (reader) await reader.release();
    writer?.releaseLock();
    try { await port.close(); } catch (_) {}
  }
}

const xor = bytes => bytes.reduce((a, b) => a ^ b, 0);

function stk500v2(reader, writer) {
  let sequence = 1;
  return async (body, expected = 2) => {
    const packet = Uint8Array.of(0x1b, sequence, body.length >> 8, body.length & 255, 0x0e, ...body, 0);
    packet[packet.length - 1] = xor(packet);
    let timer;
    const timeout = new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error('STK500v2 串口发送超时')), 2000);
    });
    await Promise.race([writer.write(packet), timeout]).finally(() => clearTimeout(timer));
    // Only the first sign-on can be preceded by output from the old sketch.
    let start = (await reader.readExact(1, 1500))[0];
    if (body[0] === 1) {
      const deadline = Date.now() + 1000;
      for (let n = 0; start !== 0x1b && n < 4096; n++) {
        start = (await reader.readExact(1, deadline - Date.now()))[0];
      }
    }
    const header = await reader.readExact(4);
    const [seq, hi, lo, token] = header;
    if (start !== 0x1b || seq !== sequence || token !== 0x0e || hi * 256 + lo !== expected) {
      throw new Error('STK500v2 响应帧不匹配，请核对开发板和引导程序。');
    }
    const reply = await reader.readExact(expected + 1);
    if ((start ^ xor(header) ^ xor(reply)) || reply[0] !== body[0] || reply[1] !== 0 ||
        ((body[0] === 0x1b || body[0] === 0x14) && reply[expected - 1] !== 0)) {
      throw new Error('STK500v2 响应校验失败或指令被拒绝。');
    }
    sequence = (sequence + 1) & 255;
    return reply.subarray(0, expected);
  };
}

export async function flashMega2560({ port, hexBytes, beforeWrite, onLog = () => {}, onProgress = () => {} }) {
  if (!port || port.isWebUSB) throw new Error('Mega 2560 测试中，请使用电脑 Web Serial。');
  // The last 8 KiB belong to the bootloader, outside the application area.
  const { image, pageSize } = parseIntelHex(new TextDecoder().decode(hexBytes), 256, 0x3e000);
  await port.open({ baudRate: 115200, dataBits: 8, parity: 'none', stopBits: 1 });
  let writer, reader;
  try {
    writer = port.writable.getWriter();
    reader = new BufferedReader(port);
    const command = stk500v2(reader, writer);
    const load = offset => {
      const word = offset / 2;
      return command([6, 0x80, word >>> 16, (word >>> 8) & 255, word & 255]);
    };
    const readPage = async offset => {
      await load(offset);
      const reply = await command([0x14, 1, 0, 0x20], pageSize + 3);
      return reply.subarray(2, -1);
    };
    await port.setSignals({ dataTerminalReady: false, requestToSend: false });
    await sleep(120);
    await port.setSignals({ dataTerminalReady: true, requestToSend: true });
    await sleep(180);
    const signOn = await command([1], 11);
    if (signOn[2] !== 8 || String.fromCharCode(...signOn.subarray(3)) !== 'AVRISP_2') {
      throw new Error('未识别到 Mega 2560 的 STK500v2 引导程序。');
    }
    await command([0x10, 200, 100, 25, 32, 0, 0x53, 3, 0xac, 0x53, 0, 0]);
    const signature = [];
    for (let i = 0; i < 3; i++) signature.push((await command([0x1b, 4, 0x30, 0, i, 0], 4))[2]);
    if (signature.join() !== '30,152,1') throw new Error('芯片不匹配：需要 ATmega2560 (1E 98 01)，未写入。');
    onLog('[AVR] Mega 2560 · STK500v2 · 1E 98 01 · 115200 baud');
    // Some stock builds stop erasing at 240 KiB. Never start a write if
    // any bit in the remaining application pages would need to be set.
    for (let offset = 0x3c000; offset < image.length; offset += pageSize) {
      const old = await readPage(offset);
      if (old.some((b, i) => (~b & image[offset + i]) !== 0)) {
        throw new Error('Mega 高地址区需要额外擦除，已停止。请下载 HEX 并使用 ISP 编程器。');
      }
    }
    // The bootloader maintains a separate sequential erase cursor. No skipped
    // pages or retries of writes with lost acknowledgements are safe here.
    for (let offset = 0; offset < image.length; offset += pageSize) {
      await load(offset);
      if (offset === 0) beforeWrite();
      const page = image.subarray(offset, offset + pageSize);
      await command([0x13, 1, 0, 0xc1, 10, 0x40, 0x4c, 0x20, 0, 0, ...page]);
      onProgress('写入', offset + pageSize, image.length);
    }
    // Verify after *all* writes so a wrapped high address cannot pass.
    for (let offset = 0; offset < image.length; offset += pageSize) {
      const page = await readPage(offset);
      const bad = page.findIndex((b, i) => b !== image[offset + i]);
      if (bad !== -1) throw new Error('Mega 2560 读回校验失败，地址 0x' + (offset + bad).toString(16) + '，请重新烧录。');
      onProgress('校验', offset + pageSize, image.length);
    }
    await command([0x11, 1, 1]);
    onLog('[AVR] 已逐字节读回校验 ' + image.length + ' 字节。');
  } finally {
    if (reader) await reader.release();
    writer?.releaseLock();
    try { await port.close(); } catch (_) {}
  }
}

export async function flashAvrUno({ port, hexBytes, cpu = 'atmega328', baudRate = 115200, boardName = 'Arduino AVR',
  capacity, verify = false, beforeWrite, onLog = () => {}, onProgress = () => {} }) {
  const target = cpus[cpu === 'atmega328old' ? 'atmega328' : cpu];
  if (!target?.signature) throw new Error('无法确认目标 AVR 芯片，已停止烧录。');
  const hexText = new TextDecoder('utf-8').decode(hexBytes);
  const { image, actualBytes, pageSize } = parseIntelHex(hexText, target.pageSize, Math.min(capacity ?? target.capacity, target.capacity));
  onLog(`[AVR] 解析 Intel HEX 成功：有效代码 ${actualBytes} 字节，对齐 ${image.length / pageSize} 页 (${image.length} B)`);

  await port.open({ baudRate });
  let writer = null;
  let br = null;

  const send = async (arr) => {
    await writer.write(arr instanceof Uint8Array ? arr : new Uint8Array(arr));
  };

  try {
    writer = port.writable.getWriter();
    br = new BufferedReader(port);

    // Pulse DTR/RTS to reset board into STK500v1 bootloader
    onLog(`[AVR] 正在通过 DTR/RTS 复位 ${boardName} 进入 Bootloader (${baudRate} baud)...`);
    await port.setSignals({ dataTerminalReady: false, requestToSend: false });
    await sleep(120);
    await port.setSignals({ dataTerminalReady: true, requestToSend: true });
    await sleep(180);
    await br.drain(40, 140);

    // Sync with Optiboot / STK500v1 bootloader
    let synced = false;
    for (let attempt = 1; attempt <= 12; attempt++) {
      try {
        if (attempt > 1) await br.drain(25, 80);
        await send([STK_GET_SYNC, CRC_EOP]);
        const resp = await br.readExact(2, 320);
        if (resp[0] === STK_INSYNC && resp[1] === STK_OK) {
          synced = true;
          break;
        }
      } catch (_) {
        await sleep(50);
      }
    }
    if (!synced) {
      throw new Error(`无法与 ${boardName} Bootloader 同步（请确认选择正确串口且波特率为 ${baudRate}）`);
    }

    // Drain any delayed duplicate [0x14, 0x10] replies from earlier sync retries so they
    // cannot shift the subsequent STK_READ_SIGN 5-byte frame, then confirm one clean sync.
    for (let v = 0; v < 2; v++) {
      await br.drain(45, 160);
      await send([STK_GET_SYNC, CRC_EOP]);
      const verify = await br.readExact(2, 400);
      if (verify[0] === STK_INSYNC && verify[1] === STK_OK && br.buf.length === 0) break;
    }
    onLog('[AVR] Optiboot 同步成功！');

    // Fail closed before writing, even on a short, misaligned, or missing signature reply.
    const readSignature = async () => {
      await send([STK_READ_SIGN, CRC_EOP]);
      return br.readExact(5, 650);
    };
    const isValidSigFrame = (buf) => buf && buf.length === 5 && buf[0] === STK_INSYNC && buf[4] === STK_OK;
    const leaveProgQuietly = async () => {
      try { await send([STK_LEAVE_PROGMODE, CRC_EOP]); } catch (_) {}
    };
    let enteredProgMode = false;
    let sig;
    try {
      sig = await readSignature();
      if (!isValidSigFrame(sig)) {
        // Retry once after draining + clean re-sync in case a stray byte or late sync reply arrived.
        await br.drain(45, 160);
        await send([STK_GET_SYNC, CRC_EOP]);
        await br.readExact(2, 400);
        sig = await readSignature();
      }
      if (!isValidSigFrame(sig)) {
        // Strict STK500v1 bootloaders require STK_ENTER_PROGMODE (no flash write) before STK_READ_SIGN.
        await br.drain(45, 160);
        await send([STK_ENTER_PROGMODE, CRC_EOP]);
        const enter = await br.readExact(2, 600);
        if (enter[0] === STK_INSYNC && enter[1] === STK_OK) {
          enteredProgMode = true;
          sig = await readSignature();
        }
      }
    } catch {
      if (enteredProgMode) await leaveProgQuietly();
      throw new Error('无法读取 AVR 芯片签名，已停止烧录。请检查串口、波特率及 D0/D1 外设连线。');
    }
    if (!isValidSigFrame(sig)) {
      if (enteredProgMode) await leaveProgQuietly();
      const rawHex = Array.from(sig, b => b.toString(16).padStart(2, '0')).join(' ');
      throw new Error(`芯片签名响应无效（收到: ${rawHex}），已停止烧录。如 D0/D1 接有串口外设模块请先拔掉，并核对处理器/引导程序。`);
    }
    const hexSig = Array.from(sig.slice(1, 4), b => b.toString(16).padStart(2, '0')).join(' ');
    onLog('[AVR] 芯片签名: ' + hexSig);
    if (hexSig !== target.signature) {
      if (enteredProgMode) await leaveProgQuietly();
      throw new Error('芯片不匹配：预期 ' + cpu + ' (' + target.signature + ')，实际 ' + hexSig + '。请核对板型及处理器。');
    }
    try {
      beforeWrite();
    } catch (err) {
      if (enteredProgMode) await leaveProgQuietly();
      throw err;
    }

    // Enter programming mode (if not already entered during strict-STK500v1 fallback)
    if (!enteredProgMode) {
      await send([STK_ENTER_PROGMODE, CRC_EOP]);
      const enterResp = await br.readExact(2, 800);
      if (enterResp[0] !== STK_INSYNC || enterResp[1] !== STK_OK) {
        throw new Error('进入 AVR 编程模式失败');
      }
    }

    onLog(`[AVR] 开始写入 Flash (${image.length} 字节)...`);
    const total = image.length;
    for (let offset = 0; offset < total; offset += pageSize) {
      const wordAddr = offset >> 1;
      await send([STK_LOAD_ADDRESS, wordAddr & 0xff, (wordAddr >> 8) & 0xff, CRC_EOP]);
      const addrResp = await br.readExact(2, 800);
      if (addrResp[0] !== STK_INSYNC || addrResp[1] !== STK_OK) {
        throw new Error(`加载地址 0x${offset.toString(16)} 失败`);
      }

      const page = image.subarray(offset, offset + pageSize);
      const pkt = new Uint8Array(5 + page.length);
      pkt[0] = STK_PROG_PAGE;
      pkt[1] = (page.length >> 8) & 0xff;
      pkt[2] = page.length & 0xff;
      pkt[3] = 0x46; // 'F' = Flash
      pkt.set(page, 4);
      pkt[4 + page.length] = CRC_EOP;
      await send(pkt);

      const progResp = await br.readExact(2, 1500);
      if (progResp[0] !== STK_INSYNC || progResp[1] !== STK_OK) {
        throw new Error(`写入页 0x${offset.toString(16)} 失败`);
      }
      if (verify) {
        await send([STK_LOAD_ADDRESS, wordAddr & 0xff, wordAddr >> 8, CRC_EOP]);
        const ack = await br.readExact(2, 800);
        if (ack[0] !== STK_INSYNC || ack[1] !== STK_OK) throw new Error('AVR 读回地址无效。');
        await send([0x74, pageSize >> 8, pageSize & 255, 0x46, CRC_EOP]);
        const read = await br.readExact(pageSize + 2, 1500);
        if (read[0] !== STK_INSYNC || read[pageSize+1] !== STK_OK || page.some((v,i) => v !== read[i+1])) {
          throw new Error('Pro Mini 读回校验失败：0x' + offset.toString(16));
        }
      }
      onProgress(Math.min(offset + pageSize, total), total);
    }

    // Leave programming mode -> starts sketch immediately
    await send([STK_LEAVE_PROGMODE, CRC_EOP]);
    try {
      await br.readExact(2, 600);
    } catch (_) {}
    onLog('[AVR] 写入完成，已请求退出编程模式。');
  } finally {
    if (br) await br.release();
    if (writer) {
      try {
        writer.releaseLock();
      } catch (_) {}
    }
    try {
      await port.close();
    } catch (_) {}
  }
}
