// Pure-JS WebSerial STK500v1 (Optiboot) Flasher for Arduino Uno (ATmega328P)
// Zero external dependencies — parses Intel HEX (.hex) and flashes 128-byte pages at 115200 baud.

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
  const lines = hexText.split(/\r?\n/);
  const chunks = [];
  let extLinear = 0;
  let extSeg = 0;
  let maxEnd = 0;

  for (const raw of lines) {
    const line = raw.trim();
    if (!line) continue;
    if (!line.startsWith(':')) throw new Error('Invalid Intel HEX line (missing :)');
    const byteCount = parseInt(line.slice(1, 3), 16);
    const addr = parseInt(line.slice(3, 7), 16);
    const recType = parseInt(line.slice(7, 9), 16);
    const dataHex = line.slice(9, 9 + byteCount * 2);
    const checksum = parseInt(line.slice(9 + byteCount * 2, 11 + byteCount * 2), 16);

    let sum = byteCount + ((addr >> 8) & 0xff) + (addr & 0xff) + recType;
    const data = new Uint8Array(byteCount);
    for (let i = 0; i < byteCount; i++) {
      const b = parseInt(dataHex.slice(i * 2, i * 2 + 2), 16);
      data[i] = b;
      sum += b;
    }
    if (((sum + checksum) & 0xff) !== 0) {
      throw new Error('Intel HEX checksum mismatch');
    }

    if (recType === 0x00) {
      const fullAddr = extLinear + extSeg + addr;
      if (fullAddr < 0 || fullAddr + byteCount > capacity) throw new Error('固件超出目标芯片的 Flash 容量');
      chunks.push({ addr: fullAddr, data });
      if (fullAddr + byteCount > maxEnd) maxEnd = fullAddr + byteCount;
    } else if (recType === 0x01) {
      break;
    } else if (recType === 0x02) {
      extSeg = ((data[0] << 8) | data[1]) << 4;
    } else if (recType === 0x04) {
      extLinear = ((data[0] << 8) | data[1]) << 16;
    }
  }

  if (maxEnd === 0) throw new Error('Intel HEX contains no flash data');
  const paddedLen = Math.ceil(maxEnd / pageSize) * pageSize;
  const image = new Uint8Array(paddedLen);
  image.fill(0xff);
  for (const ch of chunks) {
    image.set(ch.data, ch.addr);
  }
  return { image, actualBytes: maxEnd, pageSize };
}

class BufferedReader {
  constructor(port) {
    this.reader = port.readable.getReader();
    this.buf = [];
    this.closed = false;
  }

  async readExact(count, timeoutMs = 1000) {
    const deadline = Date.now() + timeoutMs;
    while (this.buf.length < count) {
      const remaining = deadline - Date.now();
      if (remaining <= 0) {
        throw new Error(`STK500 read timeout (want ${count}B, got ${this.buf.length}B)`);
      }
      const res = await Promise.race([
        this.reader.read(),
        sleep(remaining).then(() => ({ timeout: true })),
      ]);
      if (res.timeout) {
        throw new Error(`STK500 read timeout (want ${count}B, got ${this.buf.length}B)`);
      }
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

  async release() {
    try {
      await this.reader.cancel();
    } catch (_) {}
    try {
      this.reader.releaseLock();
    } catch (_) {}
  }
}

export async function flashAvrUno({ port, hexBytes, cpu = 'atmega328', baudRate = 115200, boardName = 'Arduino AVR',
  beforeWrite, onLog = () => {}, onProgress = () => {} }) {
  const target = cpus[cpu === 'atmega328old' ? 'atmega328' : cpu];
  if (!target?.signature) throw new Error('无法确认目标 AVR 芯片，已停止烧录。');
  const hexText = new TextDecoder('utf-8').decode(hexBytes);
  const { image, actualBytes, pageSize } = parseIntelHex(hexText, target.pageSize, target.capacity);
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
    br.clearBuffer();

    // Sync with Optiboot
    let synced = false;
    for (let attempt = 1; attempt <= 10; attempt++) {
      try {
        br.clearBuffer();
        await send([STK_GET_SYNC, CRC_EOP]);
        const resp = await br.readExact(2, 350);
        if (resp[0] === STK_INSYNC && resp[1] === STK_OK) {
          synced = true;
          break;
        }
      } catch (_) {
        await sleep(60);
      }
    }
    if (!synced) {
      throw new Error(`无法与 ${boardName} Bootloader 同步（请确认选择正确串口且波特率为 ${baudRate}）`);
    }
    onLog('[AVR] Optiboot 同步成功！');

    // Fail closed before entering programming mode, even on a short or missing reply.
    let sig;
    try {
      await send([STK_READ_SIGN, CRC_EOP]);
      sig = await br.readExact(5, 600);
    } catch {
      throw new Error('无法读取 AVR 芯片签名，已停止烧录。请检查串口和引导程序。');
    }
    if (sig[0] !== STK_INSYNC || sig[4] !== STK_OK) throw new Error('芯片签名响应无效，已停止烧录。');
    const hexSig = Array.from(sig.slice(1, 4), b => b.toString(16).padStart(2, '0')).join(' ');
    onLog('[AVR] 芯片签名: ' + hexSig);
    if (hexSig !== target.signature) {
      throw new Error('芯片不匹配：预期 ' + cpu + ' (' + target.signature + ')，实际 ' + hexSig + '。请核对板型及处理器。');
    }
    beforeWrite();

    // Enter programming mode
    await send([STK_ENTER_PROGMODE, CRC_EOP]);
    const enterResp = await br.readExact(2, 800);
    if (enterResp[0] !== STK_INSYNC || enterResp[1] !== STK_OK) {
      throw new Error('进入 AVR 编程模式失败');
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
