import { PICO, MINIMA, R4_WIFI } from './firmware.mjs?v=10';

const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
const view = b => new DataView(b.buffer, b.byteOffset, b.byteLength);

export function validateImage(fw, id) {
  const b = fw.bytes;
  const pico = id === PICO;
  if (fw.baseFqbn !== id || fw.archPool !== 'extended' || fw.fullFqbn !== id ||
      fw.flashOffset !== (pico ? '0x10000000' : '0x4000') || fw.ext !== (pico ? '.uf2' : '.bin') ||
      !(b instanceof Uint8Array) || b.length < 512) throw new Error('烧录目标、地址或固件格式不匹配。');
  const data = view(b);
  if (pico) {
    if (b.length % 512 || b.length > 4194304) throw new Error('UF2 长度无效。');
    for (let i = 0; i < b.length; i += 512) {
      const word = n => data.getUint32(i+n, true);
      if (word(0) !== 0x0a324655 || word(4) !== 0x9e5d5157 || word(508) !== 0x0ab16f30 ||
          word(8) !== 0x2000 || word(28) !== 0xe48bff56 || word(16) !== 256 ||
          word(20) !== i/512 || word(24) !== b.length/512 || word(12) !== 0x10000000+i/2) {
        throw new Error('UF2 目标不是 RP2040 或块地址异常。');
      }
    }
  } else {
    const sp = data.getUint32(0, true), pc = data.getUint32(4, true);
    if (![MINIMA, R4_WIFI].includes(id) || b.length > 240*1024 || sp <= 0x20000000 || sp > 0x20008000 ||
        sp%4 || !(pc & 1) || pc < 0x4001 || pc >= 0x4000 + b.length) throw new Error('UNO R4 固件向量或应用区大小异常。');
  }
}

export async function flashPico({ port, fw, beforeWrite, onProgress }) {
  validateImage(fw, PICO);
  let info;
  try {
    const handle = await port.getFileHandle('INFO_UF2.TXT');
    const file = await handle.getFile();
    if (file.size < 4096) info = await file.text();
  } catch { /* Only the boot volume has the expected marker. */ }
  if (!info || !/^Board-ID:\s*RPI-RP2(?:[\s-]|$)/im.test(info) || !/^Model:\s*Raspberry Pi RP2\b/im.test(info)) {
    throw new Error('请按住 BOOTSEL 接入 Pico，选择 RPI-RP2 盘根目录。未写入文件。');
  }
  beforeWrite();
  const handle = await port.getFileHandle('CKPICO.UF2', { create: true });
  const stream = await handle.createWritable();
  try {
    await stream.write(fw.bytes);
    await stream.close();
  } catch {
    await stream.abort().catch(() => {});
    throw new Error('无法确认 Pico 是否收到文件。请检查重启状态，必要时手动拖入 UF2。');
  }
  onProgress(100);
}

// UNO R4 Minima: the Arduino TinyUSB bootloader maps DFU alternate 0 to 0x4000.
export async function flashMinima({ port, fw, beforeWrite, onProgress }) {
  validateImage(fw, MINIMA);
  if (port.vendorId !== 0x2341 || port.productId !== 0x0369) throw new Error('请选择 UNO R4 Minima 的 DFU 设备。');
  await port.open();
  try {
    if (!port.configuration) await port.selectConfiguration(1);
    const intf = port.configuration.interfaces.find(i => i.interfaceNumber === 0);
    const alt = intf?.alternates.find(a => a.alternateSetting === 0);
    if (alt?.interfaceClass !== 254 || alt.interfaceSubclass !== 1 || alt.interfaceProtocol !== 2) {
      throw new Error('未进入 DFU 模式，请双击 RESET 后重试。');
    }
    await port.claimInterface(0);
    if (intf.alternate?.alternateSetting !== 0) await port.selectAlternateInterface(0, 0);
    const setup = {requestType: 'class', recipient: 'interface', index: 0};
    const poll = async expected => {
      for (let attempt = 0; attempt < 50; attempt++) {
        const {status, data} = await port.controlTransferIn({...setup, request: 3, value: 0}, 6);
        if (status !== 'ok' || data?.byteLength !== 6 || data.getUint8(0)) break;
        const state = data.getUint8(4);
        if (expected.includes(state)) return;
        if (!(expected.includes(5) ? [3,4] : [6,7]).includes(state)) break;
        const ms = data.getUint32(0,true) >>> 8;
        if (ms > 2000) break;
        await pause(Math.max(ms, 1));
      }
      throw new Error('DFU 状态异常，请重新进入引导模式。');
    };
    await poll([2]);
    beforeWrite();
    let block = 0;
    for (let pos = 0; ; pos += 64) {
      const part = fw.bytes.subarray(pos, pos+64);
      const result = await port.controlTransferOut({...setup, request: 1, value: block++}, part);
      if (result.status !== 'ok' || result.bytesWritten !== part.length) throw new Error('DFU 传输不完整。');
      if (!part.length) {
        await poll([2,8]);
        break;
      }
      await poll([5]);
      if (block % 16 === 0) onProgress(Math.floor(100*(pos+part.length)/fw.bytes.length));
    }
  } finally {
    await port.releaseInterface(0).catch(() => {});
    await port.close().catch(() => {});
  }
}

// Arduino's UNO R4 WiFi USB bridge switches the RA4M1 to SAM-BA on a 1200 baud touch.
export async function flashR4WiFi({ port, fw, beforeWrite, onProgress }) {
  validateImage(fw, R4_WIFI);
  const info = port.getInfo();
  if (info.usbVendorId !== 0x2341 || info.usbProductId !== 0x1002) {
    throw new Error('请选择 UNO R4 WiFi 板载 USB 桥接串口 (2341:1002)。');
  }
  await port.open({baudRate: 1200});
  try { await pause(400); } finally { await port.close(); }
  await pause(300);
  await port.open({baudRate: 230400});
  let reader, writer;
  try {
    reader = port.readable.getReader();
    writer = port.writable.getWriter();
    const send = text => writer.write(new TextEncoder().encode(text));
    const hex = n => n.toString(16).padStart(8, '0').toUpperCase();
    const command = async (text, expected) => {
      await send(text);
      let timer;
      const timeout = new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error('UNO R4 WiFi 引导程序响应超时。')), 2500);
      });
      try {
        let reply = '';
        while (reply.length < expected.length) {
          const {value, done} = await Promise.race([reader.read(), timeout]);
          if (done || !value?.length || value.length > 128) throw new Error('串口响应无效。');
          reply += new TextDecoder().decode(value);
          if (!expected.startsWith(reply)) throw new Error('UNO R4 WiFi 引导程序响应不匹配。');
        }
      } finally { clearTimeout(timer); }
    };
    await command('N#', '\n\r');
    await command('V#', 'Arduino Bootloader (SAM-BA extended) 2.0 [Arduino:IKXYZ]\n\r');
    beforeWrite();
    await command('X00000000#', 'X\n\r');
    // Y erases two 2 KiB sectors. Never overlap a previous write or the bootloader.
    for (let pos = 0; pos < fw.bytes.length; pos += 4096) {
      const data = new Uint8Array(4096).fill(255);
      data.set(fw.bytes.subarray(pos, pos+4096));
      await send('S00000000,00001000#');
      await pause(10);
      await writer.write(data);
      await pause(10);
      await command('Y00000000,00000000#', 'Y\n\r');
      await command('Y' + hex(pos) + ',00001000#', 'Y\n\r');
      onProgress(Math.min(100, Math.floor(100*(pos+4096)/fw.bytes.length)));
    }
    await send('K#');
  } finally {
    if (reader) {
      await reader.cancel().catch(() => {});
      reader.releaseLock();
    }
    writer?.releaseLock();
    await port.close().catch(() => {});
  }
}
