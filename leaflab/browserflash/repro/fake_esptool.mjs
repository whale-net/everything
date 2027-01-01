// Stand-in for esptool-js.bundle.js, served at /flash/assets/esptool-js.bundle.js.
// Every call is appended to window.__fake.log; writes and erases change the
// in-page board flash so the harness can compare it before and after.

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
    if (onChunk) {
      onChunk(out, length);
    }
    return out;
  }
  async writeFlash(opts) {
    for (let i = 0; i < opts.fileArray.length; i++) {
      // window.__fake.failWrites makes every write fail, as a board write that errors after the erase.
      if (window.__fake.failWrites) {
        throw new Error("injected write failure");
      }
      const file = opts.fileArray[i];
      const bytes = new Uint8Array(file.data.length);
      for (let j = 0; j < file.data.length; j++) {
        bytes[j] = file.data.charCodeAt(j);
      }
      rec("writeFlash", this.board.name, { address: file.address, length: bytes.length });
      this.board.flash.set(bytes, file.address);
      if (opts.reportProgress) {
        opts.reportProgress(i, bytes.length, bytes.length);
      }
    }
  }
  async eraseFlash() {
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
