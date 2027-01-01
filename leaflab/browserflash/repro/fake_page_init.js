// Runs before the flash page on every load. Installs a fake Web Serial port
// and two fake boards: A is blank, B has a marker outside the NVS and identity
// partitions so any erase or write to it shows up in its flash hash.
(() => {
  const SIZE = 0x400000;
  const board = (name, mac) => ({ name, mac, flash: new Uint8Array(SIZE).fill(0xff) });
  const a = board("A", "24:0a:c4:00:00:0a");
  const b = board("B", "24:0a:c4:00:00:0b");
  for (let i = 0; i < 0x10000; i++) {
    b.flash[0x100000 + i] = (i * 31 + 7) & 0xff;
  }
  window.__fake = { log: [], boards: { A: a, B: b }, plugged: a };
  Object.defineProperty(navigator, "serial", {
    configurable: true,
    value: {
      requestPort: async () => ({ board: window.__fake.plugged }),
    },
  });
})();
