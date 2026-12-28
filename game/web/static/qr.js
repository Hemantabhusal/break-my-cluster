// Minimal offline QR Code (Versions 1-6, Error Correction Level L, Byte mode) SVG generator.
window.renderQRSvg = function renderQRSvg(text) {
  const bytes = Array.from(new TextEncoder().encode(text));

  // Version specs for ECC Level L (total codewords, data codewords, ec per block, blocks, alignment centers).
  const versions = [
    null,
    { size: 21, data: 19, ec: 7, blocks: 1, align: [] },
    { size: 25, data: 34, ec: 10, blocks: 1, align: [6, 18] },
    { size: 29, data: 55, ec: 15, blocks: 1, align: [6, 22] },
    { size: 33, data: 80, ec: 20, blocks: 1, align: [6, 26] },
    { size: 37, data: 108, ec: 26, blocks: 1, align: [6, 30] },
    { size: 41, data: 136, ec: 18, blocks: 2, align: [6, 34] },
  ];

  let ver = 1;
  while (ver < versions.length && bytes.length + 2 > versions[ver].data) ver++;
  if (ver >= versions.length) {
    return '<svg viewBox="0 0 100 100" xmlns="http://www.w3.org/2000/svg"><text x="50" y="52" text-anchor="middle" font-size="10">URL too long</text></svg>';
  }
  const spec = versions[ver];

  // GF(256) tables with primitive polynomial 0x11d.
  const gfExp = new Uint8Array(512);
  const gfLog = new Uint8Array(256);
  let x = 1;
  for (let i = 0; i < 255; i++) {
    gfExp[i] = x;
    gfLog[x] = i;
    x <<= 1;
    if (x & 0x100) x ^= 0x11d;
  }
  for (let i = 255; i < 512; i++) gfExp[i] = gfExp[i - 255];

  function gfMul(a, b) {
    return a === 0 || b === 0 ? 0 : gfExp[gfLog[a] + gfLog[b]];
  }

  function rsGenerator(degree) {
    let poly = [1];
    for (let i = 0; i < degree; i++) {
      const next = new Array(poly.length + 1).fill(0);
      const root = gfExp[i];
      for (let j = 0; j < poly.length; j++) {
        next[j] ^= poly[j];
        next[j + 1] ^= gfMul(poly[j], root);
      }
      poly = next;
    }
    return poly;
  }

  function rsEncode(data, ecLen) {
    const gen = rsGenerator(ecLen);
    const rem = new Array(ecLen).fill(0);
    for (const b of data) {
      const factor = b ^ rem.shift();
      rem.push(0);
      if (factor !== 0) {
        for (let i = 0; i < ecLen; i++) rem[i] ^= gfMul(gen[i + 1], factor);
      }
    }
    return rem;
  }

  // Encode byte-mode bitstream.
  const bits = [];
  const pushBits = (val, len) => {
    for (let i = len - 1; i >= 0; i--) bits.push((val >> i) & 1);
  };
  pushBits(0b0100, 4);
  pushBits(bytes.length, 8);
  for (const b of bytes) pushBits(b, 8);
  const totalBits = spec.data * 8;
  pushBits(0, Math.min(4, totalBits - bits.length));
  while (bits.length % 8 !== 0) bits.push(0);

  const dataCW = [];
  for (let i = 0; i < bits.length; i += 8) {
    let v = 0;
    for (let j = 0; j < 8; j++) v = (v << 1) | bits[i + j];
    dataCW.push(v);
  }
  const padBytes = [0xec, 0x11];
  for (let i = 0; dataCW.length < spec.data; i++) dataCW.push(padBytes[i % 2]);

  // Interleave blocks (1 or 2 equal-size blocks for Versions 1-6 Level L).
  const blockSize = spec.data / spec.blocks;
  const dBlocks = [];
  const eBlocks = [];
  for (let b = 0; b < spec.blocks; b++) {
    const slice = dataCW.slice(b * blockSize, (b + 1) * blockSize);
    dBlocks.push(slice);
    eBlocks.push(rsEncode(slice, spec.ec));
  }
  const codewords = [];
  for (let i = 0; i < blockSize; i++) for (let b = 0; b < spec.blocks; b++) codewords.push(dBlocks[b][i]);
  for (let i = 0; i < spec.ec; i++) for (let b = 0; b < spec.blocks; b++) codewords.push(eBlocks[b][i]);

  const N = spec.size;
  const mod = Array.from({ length: N }, () => new Int8Array(N).fill(-1));
  const isFunc = Array.from({ length: N }, () => new Uint8Array(N));

  const setFunc = (r, c, dark) => {
    if (r < 0 || r >= N || c < 0 || c >= N) return;
    mod[r][c] = dark ? 1 : 0;
    isFunc[r][c] = 1;
  };

  const drawFinder = (r0, c0) => {
    for (let dr = -1; dr <= 7; dr++) {
      for (let dc = -1; dc <= 7; dc++) {
        const r = r0 + dr;
        const c = c0 + dc;
        const inOuter = dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6;
        const dark = inOuter && (dr === 0 || dr === 6 || dc === 0 || dc === 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4));
        setFunc(r, c, dark);
      }
    }
  };
  drawFinder(0, 0);
  drawFinder(0, N - 7);
  drawFinder(N - 7, 0);

  for (let i = 8; i < N - 8; i++) {
    setFunc(6, i, i % 2 === 0);
    setFunc(i, 6, i % 2 === 0);
  }

  for (const r of spec.align) {
    for (const c of spec.align) {
      if (isFunc[r][c]) continue;
      for (let dr = -2; dr <= 2; dr++) {
        for (let dc = -2; dc <= 2; dc++) {
          const dark = Math.max(Math.abs(dr), Math.abs(dc)) !== 1;
          setFunc(r + dr, c + dc, dark);
        }
      }
    }
  }

  // Reserve format info + dark module.
  for (let i = 0; i < 9; i++) {
    if (!isFunc[8][i]) setFunc(8, i, false);
    if (!isFunc[i][8]) setFunc(i, 8, false);
  }
  for (let i = 0; i < 8; i++) {
    setFunc(8, N - 1 - i, false);
    setFunc(N - 1 - i, 8, false);
  }
  setFunc(N - 8, 8, true);

  // Place data bits with Mask 0: (r + c) % 2 === 0.
  let bitIdx = 0;
  let upward = true;
  for (let right = N - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5;
    for (let vert = 0; vert < N; vert++) {
      const r = upward ? N - 1 - vert : vert;
      for (let j = 0; j < 2; j++) {
        const c = right - j;
        if (isFunc[r][c]) continue;
        let dark = false;
        if (bitIdx < codewords.length * 8) {
          dark = ((codewords[bitIdx >> 3] >> (7 - (bitIdx & 7))) & 1) === 1;
        }
        if ((r + c) % 2 === 0) dark = !dark;
        mod[r][c] = dark ? 1 : 0;
        bitIdx++;
      }
    }
    upward = !upward;
  }

  // Format bits for ECC Level L (01) + Mask 0 (000): 0x77c4 (MSB first).
  const fmt = 0x77c4;
  const fBit = (i) => ((fmt >> i) & 1) === 1;
  const coordsA = [[8, 0], [8, 1], [8, 2], [8, 3], [8, 4], [8, 5], [8, 7], [8, 8], [7, 8], [5, 8], [4, 8], [3, 8], [2, 8], [1, 8], [0, 8]];
  const coordsB = [[N - 1, 8], [N - 2, 8], [N - 3, 8], [N - 4, 8], [N - 5, 8], [N - 6, 8], [N - 7, 8], [8, N - 8], [8, N - 7], [8, N - 6], [8, N - 5], [8, N - 4], [8, N - 3], [8, N - 2], [8, N - 1]];
  for (let i = 0; i < 15; i++) {
    const bit = fBit(14 - i) ? 1 : 0;
    mod[coordsA[i][0]][coordsA[i][1]] = bit;
    mod[coordsB[i][0]][coordsB[i][1]] = bit;
  }

  const quiet = 2;
  const total = N + quiet * 2;
  let paths = "";
  for (let r = 0; r < N; r++) {
    for (let c = 0; c < N; c++) {
      if (mod[r][c] === 1) {
        paths += `M${c + quiet},${r + quiet}h1v1h-1z`;
      }
    }
  }
  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${total} ${total}" shape-rendering="crispEdges"><rect width="${total}" height="${total}" fill="#fff"/><path d="${paths}" fill="#000"/></svg>`;
};
