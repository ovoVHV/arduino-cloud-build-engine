// STM32F103C8 medium-density ROM USART bootloader (ST AN3155, AN2606).
// No mass erase, option-byte operations, protection changes or arbitrary addresses.
export const BLUE_PILL = 'STMicroelectronics:stm32:GenF1';
export const BLUE_PILL_TARGET = BLUE_PILL + ':pnum=BLUEPILL_F103C8,upload_method=serialMethod';

export function bluePillTarget(options) {
  let target = BLUE_PILL_TARGET;
  for (const key of Object.keys(options).sort()) {
    const value = options[key];
    if (!['dbg', 'opt', 'rtlib', 'usb', 'xserial'].includes(key) || typeof value !== 'string' || !/^[a-zA-Z0-9_]+$/.test(value)) {
      throw new Error('STM32 板卡参数无效，请恢复默认配置。');
    }
    target += ',' + key + '=' + value;
  }
  return target;
}
const BASE = 0x08000000;
const CAPACITY = 64 * 1024;
const PAGE = 1024;
const BLOCK = 256;
const ACK = 0x79;
const xor = bytes => bytes.reduce((a, b) => a ^ b, 0);

export function checkBluePillImage(fw) {
  if (fw.baseFqbn !== BLUE_PILL || fw.archPool !== 'stm32' || fw.ext !== '.bin' ||
      fw.flashOffset !== '0x08000000' || fw.fullFqbn !== bluePillTarget(fw.boardOptions)) {
    throw new Error('目标不是 STM32F103C8T6 蓝板或写入地址不匹配。');
  }
  const bytes = fw.bytes;
  if (!(bytes instanceof Uint8Array) || bytes.length < 64 || bytes.length > CAPACITY || bytes.length !== fw.size) {
    throw new Error('STM32 固件长度异常，蓝板最多支持 64 KiB。');
  }
  const vectors = new DataView(bytes.buffer, bytes.byteOffset, bytes.length);
  const sp = vectors.getUint32(0, true);
  const reset = vectors.getUint32(4, true);
  if (sp <= 0x20000000 || sp > 0x20005000 || sp % 8 || !(reset & 1) ||
      reset < BASE + 64 || reset >= BASE + bytes.length) {
    throw new Error('固件向量表不符合 STM32F103C8T6 的 RAM 或 Flash 范围。');
  }
}

async function timed(promise, ms) {
  let timer;
  try {
    return await Promise.race([promise, new Promise((_, reject) => {
      timer = setTimeout(() => reject(new Error('STM32 无响应。检查 TX 接 PA10、RX 接 PA9 和共地，BOOT0=1、BOOT1=0 后按复位键。')), ms);
    })]);
  } finally { clearTimeout(timer); }
}

export async function flashBluePill({ port, fw, beforeWrite, onLog, onProgress }) {
  checkBluePillImage(fw);
  if (!port || port.isWebUSB) throw new Error('STM32 需要支持偶校验的 Web Serial 串口。');
  const image = new Uint8Array(Math.ceil(fw.size / 4) * 4).fill(0xff);
  image.set(fw.bytes);
  const pages = Math.ceil(image.length / PAGE);
  await port.open({ baudRate: 57600, dataBits: 8, parity: 'even', stopBits: 1, flowControl: 'none' });
  let reader, writer;
  try {
    reader = port.readable.getReader();
    writer = port.writable.getWriter();
    let pending = new Uint8Array();
    // Browser stream chunks need not coincide with ACKs or protocol frames.
    async function receive(count, timeout = 2500) {
      const out = new Uint8Array(count);
      const deadline = Date.now() + timeout;
      let offset = 0;
      while (offset < count) {
        if (!pending.length) {
          const remaining = deadline - Date.now();
          if (remaining <= 0) throw new Error('STM32 串口接收超时。');
          const { value, done } = await timed(reader.read(), remaining);
          if (done) throw new Error('STM32 串口连接已断开。');
          pending = value;
        }
        const n = Math.min(count - offset, pending.length);
        out.set(pending.subarray(0, n), offset);
        pending = pending.subarray(n);
        offset += n;
      }
      return out;
    }
    async function ack(timeout) {
      const [status] = await receive(1, timeout);
      if (status !== ACK) throw new Error('STM32 拒绝指令或串口数据异常，请检查启动模式和读写保护。');
    }
    async function send(packet, timeout) {
      await timed(writer.write(Uint8Array.from(packet)), 2500);
      await ack(timeout);
    }
    const command = code => send([code, code ^ 0xff]);
    const frame = (bytes, timeout) => send([...bytes, xor(bytes)], timeout);
    const address = addr => frame([addr >>> 24, addr >>> 16 & 255, addr >>> 8 & 255, addr & 255]);
    async function query(code) {
      await command(code);
      const [n] = await receive(1);
      const bytes = await receive(n + 1);
      await ack();
      return bytes;
    }
    async function read(addr, size) {
      await command(0x11);
      await address(addr);
      await command(size - 1);
      return receive(size);
    }

    await send([0x7f]);
    const commands = (await query(0x00)).subarray(1);
    if (![0x02, 0x11, 0x31].every(op => commands.includes(op)) ||
        !(commands.includes(0x43) || commands.includes(0x44))) {
      throw new Error('引导程序缺少设备识别、读回、写入或按页擦除指令。');
    }
    const id = await query(0x02);
    if (id.length !== 2 || id[0] !== 0x04 || id[1] !== 0x10) {
      throw new Error('芯片不匹配，需要 STM32F1 中容量系列 (0x0410)。');
    }
    const [lo, hi] = await read(0x1ffff7e0, 2);
    if ((lo | hi << 8) !== 64) throw new Error('Flash 容量不匹配或无法识别，需要 64 KiB 蓝板。');
    // Confirm readable flash before the first destructive command, without unlocking it.
    await read(BASE, 4);
    onLog('[STM32] 0x0410 · 64 KiB · USART1 57600 8E1');
    await beforeWrite(pages);
    const indices = Array.from({ length: pages }, (_, i) => i);
    if (commands.includes(0x43)) {
      await command(0x43);
      await frame([pages - 1, ...indices], 15000);
    } else {
      await command(0x44);
      await frame([0, pages - 1, ...indices.flatMap(i => [0, i])], 15000);
    }
    for (let i = 0; i < image.length; i += BLOCK) {
      const block = image.subarray(i, i + BLOCK);
      await command(0x31);
      await address(BASE + i);
      await frame([block.length - 1, ...block]);
      onProgress('写入', i + block.length, image.length);
    }
    for (let i = 0; i < image.length; i += BLOCK) {
      const bytes = await read(BASE + i, Math.min(BLOCK, image.length - i));
      if (bytes.some((b, j) => b !== image[i + j])) throw new Error('STM32 读回校验失败，请保持下载模式并重新烧录。');
      onProgress('校验', i + bytes.length, image.length);
    }
    onLog('[STM32] 已逐字节校验。BOOT0 拨回 0 后按复位键运行。');
  } finally {
    if (reader) {
      await reader.cancel().catch(() => {});
      reader.releaseLock();
    }
    if (writer) writer.releaseLock();
    await port.close().catch(() => {});
  }
}
