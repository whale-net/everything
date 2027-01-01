// Stand-in for esptool-js.bundle.js, served at /flash/assets/esptool-js.bundle.js.
// Every call is appended to window.__fake.log; writes and erases change the
// in-page board flash so the harness can compare it before and after.

function fnvBytes(bytes) {
  let h = 0x811c9dc5;
  for (let i = 0; i < bytes.length; i++) {
    h ^= bytes[i];
    h = Math.imul(h, 16777619) >>> 0;
  }
  return h.toString(16);
}

function rec(op, board, extra) {
  window.__fake.log.push({ t: performance.now(), op, board: board || "", ...(extra || {}) });
}

export class Transport {
  constructor(port) {
    this.port = port;
  }
  async disconnect() {
    rec("transport.disconnect", this.port.board.name);
  }
  async setDTR() {
    rec("transport.setDTR", this.port.board.name);
  }
  async setRTS() {
    rec("transport.setRTS", this.port.board.name);
  }
}

export class ESPLoader {
  constructor({ transport }) {
    this.transport = transport;
    this.board = transport.port.board;
    this.chip = null;
    rec("loader.new", this.board.name);
  }
  async main() {
    const board = this.board;
    rec("main", board.name);
    // window.__fake.connectError = {name, message} makes this connect fail like an open error.
    const fault = window.__fake.connectError;
    if (fault) {
      rec("main.fault", board.name, { fault: fault.name });
      throw new DOMException(fault.message, fault.name);
    }
    this.chip = {
      CHIP_NAME: "ESP32",
      readMac: async () => {
        rec("readMac", board.name);
        return board.mac;
      },
    };
  }
  async getFlashSize() {
    rec("getFlashSize", this.board.name);
    return 4096;
  }
  async readFlash(address, length, onChunk) {
    rec("readFlash", this.board.name, { address, length });
    const out = this.board.flash.slice(address, address + length);
    // window.__fake.corruptReadAt = address flips the first byte read from that address, as a read-back that differs.
    if (window.__fake.corruptReadAt === address && out.length > 0) {
      out[0] ^= 0xff;
    }
    if (onChunk) {
      onChunk(out, length);
    }
    return out;
  }
  async writeFlash(opts) {
    for (let i = 0; i < opts.fileArray.length; i++) {
      const file = opts.fileArray[i];
      const bytes = new Uint8Array(file.data.length);
      for (let j = 0; j < file.data.length; j++) {
        bytes[j] = file.data.charCodeAt(j);
      }
      const hash = fnvBytes(bytes);
      // window.__fake.failWrites makes every write fail, as a board write that errors after the erase.
      // window.__fake.failAt = address fails only the write to that address.
      if (window.__fake.failWrites || window.__fake.failAt === file.address) {
        rec("writeFlash.failed", this.board.name, { address: file.address, length: bytes.length, hash });
        throw new Error("injected write failure");
      }
      rec("writeFlash", this.board.name, { address: file.address, length: bytes.length, hash });
      this.board.flash.set(bytes, file.address);
      if (opts.reportProgress) {
        opts.reportProgress(i, bytes.length, bytes.length);
      }
    }
  }
  async eraseFlash() {
    // window.__fake.failErase makes the whole-board erase throw before any byte is cleared.
    if (window.__fake.failErase) {
      rec("eraseFlash.failed", this.board.name);
      throw new Error("injected erase failure");
    }
    rec("eraseFlash", this.board.name);
    this.board.flash.fill(0xff);
  }
  ui8ToBstr(u8) {
    let s = "";
    for (let i = 0; i < u8.length; i++) {
      s += String.fromCharCode(u8[i]);
    }
    return s;
  }
}
