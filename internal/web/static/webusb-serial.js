// Pure-JS WebUSB -> WebSerial Compatibility Layer for Android OTG (Phones & Tablets)
// Supports 5 major Arduino / ESP32 USB-UART chip families with zero external dependencies:
//   1. USB CDC-ACM (Espressif native USB-Serial/JTAG, ESP32-S2/S3, Arduino Uno/Mega ATmega16U2, CH343/CH9102, RP2040)
//   2. WCH CH340 / CH341 (0x1A86:0x7523 / 0x5523 / 0x7522)
//   3. Silicon Labs CP2102 / CP2104 / CP2105 / CP2108 (0x10C4:0xEA60 / 0xEA70 / 0xEA71)
//   4. FTDI FT232R / FT231X / FT2232 / FT4232 (0x0403:0x6001 / 0x6010 / 0x6011 / 0x6014 / 0x6015)
//   5. Prolific PL2303 (0x067B:0x2303 / 0x23A3) basic fallback
//
// Exposes a standard WebSerial-compatible port object (open, close, setSignals, setBaudRate,
// getInfo, readable, writable) so esptool-js, avr-flasher.js, hardware reset, and Serial Monitor
// work transparently over Android OTG WebUSB.

export const WEBUSB_FILTERS = [
  { vendorId: 0x1a86 }, // WCH: CH340 / CH341 / CH343 / CH9102
  { vendorId: 0x10c4 }, // Silicon Labs: CP2102 / CP2104 / CP2105
  { vendorId: 0x303a }, // Espressif: ESP32-S2 / S3 / C3 / C5 / C6 native USB
  { vendorId: 0x0403 }, // FTDI: FT232R / FT231X / FT2232
  { vendorId: 0x2341 }, // Arduino SA (Uno R3 ATmega16U2 / Mega / Leonardo)
  { vendorId: 0x2a03 }, // Arduino.org (Uno R3 / Mega)
  { vendorId: 0x2e8a }, // Raspberry Pi (RP2040)
  { vendorId: 0x067b }, // Prolific (PL2303)
  { classCode: 0x02 },  // Generic USB CDC-ACM serial device
];

// Linux kernel drivers/usb/serial/ch341.c exact ch341_get_divisor() calculation.
// Base clock 48 MHz, accurate within ~0.16% across 9600..921600 (incl. 57600, 74880, 115200, 460800).
export function ch341GetDivisor(baudRate) {
  const CH341_CLKRATE = 48000000;
  let baud = Math.round(Number(baudRate) || 115200);
  if (baud < 46) baud = 46;
  if (baud > 3000000) baud = 3000000;

  let fact = 1;
  let ps = 3;
  // Minimum baud for prescaler ps with fact=0: CLKRATE / (256 * (1 << (12 - 3*ps)))
  for (ps = 3; ps >= 0; ps--) {
    const minRate = CH341_CLKRATE / (256 * (1 << (12 - 3 * ps)));
    if (baud > minRate) break;
  }
  if (ps < 0) ps = 0;

  let clkDiv = 1 << (12 - 3 * ps - fact);
  let div = Math.floor(CH341_CLKRATE / (clkDiv * baud));

  if (div < 9 || div > 255) {
    div = Math.floor(div / 2);
    clkDiv *= 2;
    fact = 0;
  }
  if (div < 2) div = 2;
  if (div > 255) div = 255;

  const actual1 = CH341_CLKRATE / (clkDiv * div);
  const actual2 = div < 255 ? CH341_CLKRATE / (clkDiv * (div + 1)) : actual1;
  if (div < 255 && Math.abs(baud - actual2) < Math.abs(baud - actual1)) {
    div += 1;
  }

  // Register 0x13 (high byte) = 0x100 - div; Register 0x12 (low byte) = 0x80 | (fact << 2) | ps
  return (((0x100 - div) & 0xff) << 8) | 0x80 | (fact << 2) | (ps & 0x03);
}

// FTDI FT232R/FT231X/FT2232 3 MHz base clock divisor encoder (matches Linux ftdi_sio.c).
export function ftdiEncodeBaudRate(baudRate, channelIdx = 1, isMultiChannel = false) {
  const baud = Math.max(300, Math.round(Number(baudRate) || 115200));
  if (baud >= 3000000) {
    return { value: 0x0000, index: isMultiChannel ? channelIdx : 0 };
  }
  const fracTable = [0, 3, 2, 4, 1, 5, 6, 7];
  let divisor8 = Math.round(24000000 / baud);
  if (divisor8 < 8) divisor8 = 8;
  // Sub-integer 1.0..1.875 special cases
  let intDiv = divisor8 >> 3;
  let frac = fracTable[divisor8 & 7];
  if (intDiv === 1 && frac === 0) {
    intDiv = 0;
  } else if (intDiv === 1 && frac === 4) {
    intDiv = 1;
    frac = 0;
  }
  const value = (intDiv & 0x3fff) | ((frac & 0x03) << 14);
  const fracHi = (frac >> 2) & 0x01;
  const index = isMultiChannel ? ((fracHi << 8) | (channelIdx & 0xff)) : fracHi;
  return { value, index };
}

function findInterfacesAndDriver(usbDevice) {
  const cfg = usbDevice.configuration || (usbDevice.configurations && usbDevice.configurations[0]);
  if (!cfg || !cfg.interfaces) {
    throw new Error('USB 设备未暴露可用配置描述符');
  }

  const vid = usbDevice.vendorId || 0;
  const pid = usbDevice.productId || 0;

  let cdcCtrlIface = null;
  let cdcDataIface = null;
  let cdcEpIn = null;
  let cdcEpOut = null;

  let vendorIface = null;
  let vendorEpIn = null;
  let vendorEpOut = null;

  for (const iface of cfg.interfaces) {
    for (const alt of iface.alternates) {
      let epIn = null;
      let epOut = null;
      for (const ep of alt.endpoints) {
        if (ep.type === 'bulk') {
          if (ep.direction === 'in' && !epIn) epIn = ep;
          if (ep.direction === 'out' && !epOut) epOut = ep;
        }
      }

      if (alt.interfaceClass === 0x02 && cdcCtrlIface === null) {
        cdcCtrlIface = { num: iface.interfaceNumber, alt: alt.alternateSetting };
      }
      if (alt.interfaceClass === 0x0a && epIn && epOut && cdcDataIface === null) {
        cdcDataIface = { num: iface.interfaceNumber, alt: alt.alternateSetting };
        cdcEpIn = epIn;
        cdcEpOut = epOut;
      }
      if (epIn && epOut && vendorIface === null && alt.interfaceClass !== 0x08 && alt.interfaceClass !== 0x03) {
        vendorIface = { num: iface.interfaceNumber, alt: alt.alternateSetting };
        vendorEpIn = epIn;
        vendorEpOut = epOut;
      }
    }
  }

  // 1. Prefer standard CDC-ACM whenever exposed (Espressif native USB, Arduino ATmega16U2, CH343/CH9102 CDC mode, RP2040)
  if (cdcCtrlIface !== null && cdcDataIface !== null && cdcEpIn && cdcEpOut) {
    return {
      driver: 'cdc',
      ctrlIface: cdcCtrlIface.num,
      dataIface: cdcDataIface.num,
      ctrlAlt: cdcCtrlIface.alt,
      dataAlt: cdcDataIface.alt,
      epIn: cdcEpIn,
      epOut: cdcEpOut,
      ifaceCount: cfg.interfaces.length,
    };
  }

  // 2. Vendor-specific USB-to-UART chips
  if (vendorIface && vendorEpIn && vendorEpOut) {
    let driver = null;
    if (vid === 0x1a86) {
      // CH340 / CH341 (0x7523, 0x5523, 0x7522, 0x7584) or vendor-mode CH34x
      driver = 'ch34x';
    } else if (vid === 0x10c4) {
      driver = 'cp210x';
    } else if (vid === 0x0403) {
      driver = 'ftdi';
    } else if (vid === 0x067b) {
      driver = 'pl2303';
    } else if (vid === 0x303a || vid === 0x2341 || vid === 0x2a03 || vid === 0x2e8a) {
      driver = 'cdc';
    }
    if (driver) {
      return {
        driver,
        ctrlIface: vendorIface.num,
        dataIface: vendorIface.num,
        ctrlAlt: vendorIface.alt,
        dataAlt: vendorIface.alt,
        epIn: vendorEpIn,
        epOut: vendorEpOut,
        ifaceCount: cfg.interfaces.length,
      };
    }
  }

  throw new Error(
    `暂不支持该 USB 串口芯片 (VID=0x${vid.toString(16).padStart(4, '0')} PID=0x${pid.toString(16).padStart(4, '0')})`
  );
}

// Strip FTDI's 2-byte modem/line status prefix from every USB packet inside a bulk IN transfer.
export function stripFtdiStatusBytes(rawBytes, maxPacketSize = 64) {
  const pktSize = maxPacketSize > 2 ? maxPacketSize : 64;
  if (rawBytes.length <= 2) return new Uint8Array(0);
  if (rawBytes.length <= pktSize) {
    return rawBytes.slice(2);
  }
  const chunks = [];
  let total = 0;
  for (let off = 0; off < rawBytes.length; off += pktSize) {
    const end = Math.min(off + pktSize, rawBytes.length);
    if (end - off > 2) {
      const part = rawBytes.subarray(off + 2, end);
      chunks.push(part);
      total += part.length;
    }
  }
  const out = new Uint8Array(total);
  let pos = 0;
  for (const c of chunks) {
    out.set(c, pos);
    pos += c.length;
  }
  return out;
}

export class WebUSBSerialPort {
  constructor(usbDevice) {
    this.usbDevice = usbDevice;
    this.isWebUSB = true;
    this.driverName = '';
    this._meta = null;
    this._open = false;
    this._closing = false;
    this._baudRate = 115200;
    this._dtr = false;
    this._rts = false;
    this._claimedIfaces = [];
    this.readable = null;
    this.writable = null;
  }

  getInfo() {
    return {
      usbVendorId: this.usbDevice.vendorId,
      usbProductId: this.usbDevice.productId,
    };
  }

  async open(options = {}) {
    if (this._open) return;
    const baudRate = Number(options.baudRate) || 115200;
    this._baudRate = baudRate;
    this._closing = false;
    this._dtr = false;
    this._rts = false;

    try {
      if (!this.usbDevice.opened) {
        await this.usbDevice.open();
      }
      if (this.usbDevice.configuration === null) {
        await this.usbDevice.selectConfiguration(1);
      }
      const meta = findInterfacesAndDriver(this.usbDevice);
      this._meta = meta;
      this.driverName = meta.driver;

      // Claim control and data interfaces cleanly
      const toClaim = [meta.ctrlIface];
      if (meta.dataIface !== meta.ctrlIface) toClaim.push(meta.dataIface);
      this._claimedIfaces = [];
      for (const ifaceNum of toClaim) {
        await this.usbDevice.claimInterface(ifaceNum);
        this._claimedIfaces.push(ifaceNum);
      }
      if (meta.ctrlAlt > 0) {
        try { await this.usbDevice.selectAlternateInterface(meta.ctrlIface, meta.ctrlAlt); } catch (_) {}
      }
      if (meta.dataIface !== meta.ctrlIface && meta.dataAlt > 0) {
        try { await this.usbDevice.selectAlternateInterface(meta.dataIface, meta.dataAlt); } catch (_) {}
      }

      await this._initChip(baudRate);
      this._open = true;
      this._buildStreams();
    } catch (err) {
      await this._cleanupHardware();
      if (err && /claimInterface|Access denied|busy|SecurityError/i.test(String(err.message || err))) {
        throw new Error(
          `无法独占 USB 接口（${err.message}）。请确认没有其他串口软件占用该设备，或重新拔插 OTG 数据线后重试。`
        );
      }
      throw err;
    }
  }

  async _initChip(baudRate) {
    const { driver, ctrlIface } = this._meta;
    if (driver === 'cdc') {
      await this.setBaudRate(baudRate);
      await this._applyModemSignals();
      return;
    }
    if (driver === 'ch34x') {
      // CH341_REQ_SERIAL_INIT (0xA1)
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0xa1,
        value: 0x0000,
        index: 0x0000,
      });
      // CH341_REQ_WRITE_REG (0x9A) LCR 0x2518 = 0x00C3 (8N1, RX+TX enable)
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x9a,
        value: 0x2518,
        index: 0x00c3,
      });
      await this.setBaudRate(baudRate);
      await this._applyModemSignals();
      return;
    }
    if (driver === 'cp210x') {
      // CP210X_IFC_ENABLE = 0x00, value = 1 (enable UART)
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'interface',
        request: 0x00,
        value: 0x0001,
        index: ctrlIface,
      });
      // CP210X_SET_LINE_CTL = 0x03, value = 0x0800 (8 data bits, no parity, 1 stop bit)
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'interface',
        request: 0x03,
        value: 0x0800,
        index: ctrlIface,
      });
      await this.setBaudRate(baudRate);
      await this._applyModemSignals();
      return;
    }
    if (driver === 'ftdi') {
      const ch = ctrlIface + 1;
      // SIO_RESET (0x00), purge RX (1), purge TX (2)
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x00,
        value: 0x0000,
        index: ch,
      });
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x00,
        value: 0x0001,
        index: ch,
      });
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x00,
        value: 0x0002,
        index: ch,
      });
      // SIO_SET_DATA (0x04): 8N1
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x04,
        value: 0x0008,
        index: ch,
      });
      // SIO_SET_FLOW_CTRL (0x02): none
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x02,
        value: 0x0000,
        index: ch,
      });
      await this.setBaudRate(baudRate);
      await this._applyModemSignals();
      return;
    }
    if (driver === 'pl2303') {
      // PL2303 accepts standard CDC SET_LINE_CODING (0x20) & SET_CONTROL_LINE_STATE (0x22)
      await this.setBaudRate(baudRate);
      await this._applyModemSignals();
    }
  }

  // In-place baud rate switching — used directly by esptool-js Transport.changeBaudrate()
  // without closing/reclaiming USB interfaces!
  async setBaudRate(baudRate) {
    const baud = Math.round(Number(baudRate) || 115200);
    this._baudRate = baud;
    const { driver, ctrlIface, ifaceCount } = this._meta;

    if (driver === 'cdc' || driver === 'pl2303') {
      const buf = new ArrayBuffer(7);
      const dv = new DataView(buf);
      dv.setUint32(0, baud, true);
      dv.setUint8(4, 0); // 1 stop bit
      dv.setUint8(5, 0); // no parity
      dv.setUint8(6, 8); // 8 data bits
      await this.usbDevice.controlTransferOut({
        requestType: 'class',
        recipient: 'interface',
        request: 0x20, // SET_LINE_CODING
        value: 0x0000,
        index: ctrlIface,
      }, buf);
      return;
    }

    if (driver === 'ch34x') {
      const divVal = ch341GetDivisor(baud);
      // Write divisor (reg 0x13) and prescaler (reg 0x12)
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x9a,
        value: 0x1312,
        index: divVal,
      });
      // Re-assert LCR 8N1 for CH340G/CH340C/CH341 compatibility
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x9a,
        value: 0x2518,
        index: 0x00c3,
      });
      return;
    }

    if (driver === 'cp210x') {
      const buf = new ArrayBuffer(4);
      new DataView(buf).setUint32(0, baud, true);
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'interface',
        request: 0x1e, // CP210X_SET_BAUDRATE
        value: 0x0000,
        index: ctrlIface,
      }, buf);
      return;
    }

    if (driver === 'ftdi') {
      const ch = ctrlIface + 1;
      const { value, index } = ftdiEncodeBaudRate(baud, ch, ifaceCount > 1);
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x03, // SIO_SET_BAUD_RATE
        value,
        index,
      });
    }
  }

  async setSignals(signals = {}) {
    if (!this._meta) return;
    if (signals.dataTerminalReady !== undefined) {
      this._dtr = Boolean(signals.dataTerminalReady);
    }
    if (signals.requestToSend !== undefined) {
      this._rts = Boolean(signals.requestToSend);
    }
    await this._applyModemSignals();
  }

  async _applyModemSignals() {
    const { driver, ctrlIface } = this._meta;
    const dtr = this._dtr;
    const rts = this._rts;

    if (driver === 'cdc' || driver === 'pl2303') {
      const val = (dtr ? 0x01 : 0x00) | (rts ? 0x02 : 0x00);
      await this.usbDevice.controlTransferOut({
        requestType: 'class',
        recipient: 'interface',
        request: 0x22, // SET_CONTROL_LINE_STATE
        value: val,
        index: ctrlIface,
      });
      return;
    }

    if (driver === 'ch34x') {
      // Active-low modem control: bit 5 = DTR (0x20), bit 6 = RTS (0x40)
      let ctrl = 0;
      if (dtr) ctrl |= 0x20;
      if (rts) ctrl |= 0x40;
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0xa4, // CH341_REQ_MODEM_CTRL
        value: (~ctrl) & 0xff,
        index: 0x0000,
      });
      return;
    }

    if (driver === 'cp210x') {
      // CP210X_SET_MHS (0x07): upper byte 0x03 enables writing DTR (bit 0) and RTS (bit 1)
      const val = 0x0300 | (dtr ? 0x01 : 0x00) | (rts ? 0x02 : 0x00);
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'interface',
        request: 0x07,
        value: val,
        index: ctrlIface,
      });
      return;
    }

    if (driver === 'ftdi') {
      // SIO_MODEM_CTRL (0x01): upper byte 0x03 enables writing DTR (bit 0) and RTS (bit 1)
      const val = 0x0300 | (dtr ? 0x01 : 0x00) | (rts ? 0x02 : 0x00);
      await this.usbDevice.controlTransferOut({
        requestType: 'vendor',
        recipient: 'device',
        request: 0x01,
        value: val,
        index: ctrlIface + 1,
      });
    }
  }

  _buildStreams() {
    const self = this;
    const epIn = this._meta.epIn;
    const epOut = this._meta.epOut;
    const isFtdi = this._meta.driver === 'ftdi';
    const inPktSize = epIn.packetSize || 64;
    // Use moderate transferIn buffer (multiple of packetSize) for low latency + high throughput
    const readSize = Math.max(inPktSize, Math.min(4096, inPktSize * 16));
    const maxWriteChunk = 4096;

    this.readable = new ReadableStream({
      async pull(controller) {
        while (self._open && !self._closing) {
          let res;
          try {
            res = await self.usbDevice.transferIn(epIn.endpointNumber, readSize);
          } catch (err) {
            if (self._closing || !self._open) {
              try { controller.close(); } catch (_) {}
              return;
            }
            controller.error(err);
            return;
          }
          if (self._closing || !self._open) {
            try { controller.close(); } catch (_) {}
            return;
          }
          if (res.status === 'stall') {
            try { await self.usbDevice.clearHalt('in', epIn.endpointNumber); } catch (_) {}
            continue;
          }
          if (res.status === 'ok' && res.data && res.data.byteLength > 0) {
            let bytes = new Uint8Array(res.data.buffer, res.data.byteOffset, res.data.byteLength);
            if (isFtdi) {
              bytes = stripFtdiStatusBytes(bytes, inPktSize);
            } else {
              bytes = bytes.slice();
            }
            if (bytes.length > 0) {
              controller.enqueue(bytes);
              return;
            }
          }
        }
        try { controller.close(); } catch (_) {}
      },
      cancel() {
        self._closing = true;
      },
    });

    this.writable = new WritableStream({
      async write(chunk) {
        if (!self._open || self._closing) {
          throw new Error('WebUSB serial port is closed');
        }
        const bytes = chunk instanceof Uint8Array
          ? chunk
          : (ArrayBuffer.isView(chunk)
            ? new Uint8Array(chunk.buffer, chunk.byteOffset, chunk.byteLength)
            : new Uint8Array(chunk));
        for (let off = 0; off < bytes.length; off += maxWriteChunk) {
          const slice = bytes.subarray(off, Math.min(off + maxWriteChunk, bytes.length));
          const res = await self.usbDevice.transferOut(epOut.endpointNumber, slice);
          if (res.status === 'stall') {
            try { await self.usbDevice.clearHalt('out', epOut.endpointNumber); } catch (_) {}
            throw new Error('USB OUT endpoint stalled');
          }
        }
      },
    });
  }

  async _cleanupHardware() {
    if (this._meta && this._meta.driver === 'cp210x' && this.usbDevice.opened) {
      try {
        await this.usbDevice.controlTransferOut({
          requestType: 'vendor',
          recipient: 'interface',
          request: 0x00,
          value: 0x0000,
          index: this._meta.ctrlIface,
        });
      } catch (_) {}
    }
    for (const ifaceNum of this._claimedIfaces) {
      try { await this.usbDevice.releaseInterface(ifaceNum); } catch (_) {}
    }
    this._claimedIfaces = [];
    if (this.usbDevice.opened) {
      try { await this.usbDevice.close(); } catch (_) {}
    }
  }

  async close() {
    this._closing = true;
    this._open = false;
    this.readable = null;
    this.writable = null;
    await this._cleanupHardware();
  }
}

export function isAndroidOrHarmonyBrowser() {
  const ua = (typeof navigator !== 'undefined' && navigator.userAgent) || '';
  const plat = (typeof navigator !== 'undefined' && navigator.platform) || '';
  const touch = (typeof navigator !== 'undefined' && navigator.maxTouchPoints) || 0;
  if (/Android|HarmonyOS|OpenHarmony|HMOS|HUAWEI|HONOR/i.test(ua)) return true;
  // Catch Android / HarmonyOS tablets running Chrome/Edge in "Desktop site" mode (Linux UA + touch screen)
  if (touch > 0 && /Linux/i.test(`${plat} ${ua}`) && !/Win|Mac/i.test(plat)) return true;
  return false;
}

export function isAndroidBrowser() {
  return isAndroidOrHarmonyBrowser();
}

export function isIOSBrowser() {
  const ua = (typeof navigator !== 'undefined' && navigator.userAgent) || '';
  return /iPhone|iPad|iPod/i.test(ua) || (navigator.platform === 'MacIntel' && navigator.maxTouchPoints > 1);
}

export function getSerialTransportCapabilities() {
  const hasWebSerial = typeof navigator !== 'undefined' && typeof navigator.serial?.requestPort === 'function';
  const hasWebUSB = typeof navigator !== 'undefined' && 'usb' in navigator;
  const isSecure = typeof window !== 'undefined' ? Boolean(window.isSecureContext) : true;
  const androidOrHarmony = isAndroidOrHarmonyBrowser();
  const ios = isIOSBrowser();
  // On Android / HarmonyOS phones & tablets, native navigator.serial is often Bluetooth-only
  // (shows "找不到兼容的设备" for wired OTG boards), so prefer WebUSB OTG first whenever available.
  const defaultMode = androidOrHarmony
    ? (hasWebUSB ? 'webusb' : (hasWebSerial ? 'webserial' : 'none'))
    : (hasWebSerial ? 'webserial' : (hasWebUSB ? 'webusb' : 'none'));
  return {
    hasWebSerial,
    hasWebUSB,
    isSecure,
    supported: hasWebSerial || hasWebUSB,
    android: androidOrHarmony,
    ios,
    defaultMode,
  };
}

export function inspectUSBDevice(usbDevice) {
  const vid = usbDevice?.vendorId || 0;
  const pid = usbDevice?.productId || 0;
  const vidHex = `0x${vid.toString(16).padStart(4, '0').toUpperCase()}`;
  const pidHex = `0x${pid.toString(16).padStart(4, '0').toUpperCase()}`;
  const ifaces = [];
  const cfg = usbDevice?.configuration || (usbDevice?.configurations && usbDevice.configurations[0]);
  if (cfg && cfg.interfaces) {
    for (const iface of cfg.interfaces) {
      for (const alt of iface.alternates) {
        const eps = (alt.endpoints || []).map((ep) => `${ep.direction}:${ep.type}#${ep.endpointNumber}(${ep.packetSize || 0}B)`);
        ifaces.push(`#${iface.interfaceNumber}(cls=0x${(alt.interfaceClass || 0).toString(16).padStart(2, '0')}, ${eps.join(', ') || 'no-ep'})`);
      }
    }
  }
  let matchedDriver = null;
  let driverError = '';
  try {
    const meta = findInterfacesAndDriver(usbDevice);
    matchedDriver = meta.driver;
  } catch (err) {
    driverError = err?.message || String(err);
  }
  return {
    vid,
    pid,
    vidHex,
    pidHex,
    productName: usbDevice?.productName || '',
    manufacturerName: usbDevice?.manufacturerName || '',
    serialNumber: usbDevice?.serialNumber || '',
    matchedDriver,
    canUse: Boolean(matchedDriver),
    driverError,
    interfaces: ifaces,
  };
}

export async function requestCompatSerialPort(preferredMode = null) {
  const caps = getSerialTransportCapabilities();
  const mode = preferredMode || caps.defaultMode;
  if (mode === 'webserial' && caps.hasWebSerial) {
    return await navigator.serial.requestPort();
  }
  if (mode === 'webusb-all' && caps.hasWebUSB) {
    const usbDevice = await navigator.usb.requestDevice({ filters: [] });
    return new WebUSBSerialPort(usbDevice);
  }
  if (mode === 'webusb' && caps.hasWebUSB) {
    const usbDevice = await navigator.usb.requestDevice({ filters: WEBUSB_FILTERS });
    return new WebUSBSerialPort(usbDevice);
  }
  if (caps.hasWebUSB && (mode === 'webusb' || mode === 'webusb-all')) {
    const usbDevice = await navigator.usb.requestDevice({ filters: mode === 'webusb-all' ? [] : WEBUSB_FILTERS });
    return new WebUSBSerialPort(usbDevice);
  }
  if (caps.hasWebSerial) {
    return await navigator.serial.requestPort();
  }
  if (caps.hasWebUSB) {
    const usbDevice = await navigator.usb.requestDevice({ filters: WEBUSB_FILTERS });
    return new WebUSBSerialPort(usbDevice);
  }
  if (caps.ios) {
    throw new Error('iPhone / iPad 系统浏览器暂未开放 USB / 串口权限；你仍可在线写代码、云端编译并下载固件。手机 OTG 直刷请使用安卓/鸿蒙设备 + Chrome / Edge。');
  }
  throw new Error('当前浏览器不支持 WebSerial 或 WebUSB，请使用 Chrome / Edge 浏览器（HTTPS 环境）。');
}

export async function getGrantedCompatSerialPorts(preferredMode = null) {
  const caps = getSerialTransportCapabilities();
  const mode = preferredMode || caps.defaultMode;
  try {
    if (mode === 'webserial' && caps.hasWebSerial) {
      return await navigator.serial.getPorts();
    }
    if (mode === 'webusb' && caps.hasWebUSB) {
      const devs = await navigator.usb.getDevices();
      return devs.map((d) => new WebUSBSerialPort(d));
    }
  } catch (_) {}
  return [];
}

export function isSameCompatPort(a, b) {
  if (!a || !b) return false;
  if (a === b) return true;
  if (a.isWebUSB && b.isWebUSB) return a.usbDevice === b.usbDevice;
  return false;
}
