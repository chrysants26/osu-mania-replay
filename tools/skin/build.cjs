// Builds the "danser mania" osu! skin (.osk) from tools/skin/sprites.html.
// Usage: node tools/skin/build.cjs <out.osk> [chrome.exe]
// Needs Node 22+ (global WebSocket/fetch) and Chrome or Edge.

const fs = require('fs');
const path = require('path');
const { spawn } = require('child_process');
const { pathToFileURL } = require('url');

const out = path.resolve(process.argv[2] || 'danser-mania.osk');
const chrome = process.argv[3] || 'C:/Program Files/Google/Chrome/Application/chrome.exe';
const page = pathToFileURL(path.join(__dirname, 'sprites.html')).href;
const port = 9340;

const sleep = ms => new Promise(r => setTimeout(r, ms));

// ---------- skin.ini ----------

const SKIN_NAME = 'danser mania';

function columnKind(c, keys) {
  if (keys % 2 === 1 && c === (keys - 1) / 2) return 's';
  return Math.min(c, keys - 1 - c) % 2 === 0 ? 'w' : 'b';
}

const LIGHT = { w: '235,237,245', b: '92,184,255', s: '255,199,64' };

function skinIni() {
  const lines = [
    '// Made to match the danser mania web viewer: https://github.com/chrysants26/osu-mania-replay',
    '[General]',
    `Name: ${SKIN_NAME}`,
    'Author: danser mania web',
    'Version: 2.7',
    '',
    '[Fonts]',
    'ScorePrefix: score',
    'ScoreOverlap: 0',
    'ComboPrefix: score',
    'ComboOverlap: 0',
    '',
  ];

  // viewer layout at 1080p → osu! 480-high coordinates
  const colW = 38;      // 85 px
  const hitPos = 413;   // judgement line at 86% of the height
  const combo = 144;    // combo at 35% of the judgement line height
  const judge = 202;    // judgement text at 49%

  for (let keys = 1; keys <= 10; keys++) {
    lines.push('[Mania]', `Keys: ${keys}`);
    lines.push(`ColumnStart: ${Math.round(320 - keys * colW / 2)}`); // centred like the viewer (osu!stable uses a 640 wide space)
    lines.push(`ColumnWidth: ${new Array(keys).fill(colW).join(',')}`);
    lines.push(`ColumnLineWidth: ${new Array(keys + 1).fill(1).join(',')}`);
    lines.push(`HitPosition: ${hitPos}`, `LightPosition: ${hitPos}`, `ComboPosition: ${combo}`, `ScorePosition: ${judge}`);
    lines.push('JudgementLine: 0', 'KeysUnderNotes: 0', 'NoteBodyStyle: 0', 'LightFramePerSecond: 60');
    lines.push('ColourColumnLine: 255,255,255,15', 'ColourJudgementLine: 255,255,255,230', 'ColourHold: 255,255,255,255');
    lines.push('StageLeft: mania-stage-left', 'StageRight: mania-stage-right', 'StageHint: mania-stage-hint', 'StageLight: mania-stage-light');
    lines.push('LightingN: mania-lighting-none', 'LightingL: mania-lighting-none');
    lines.push('Hit0: mania-hit0', 'Hit50: mania-hit50', 'Hit100: mania-hit100', 'Hit200: mania-hit200', 'Hit300: mania-hit300', 'Hit300g: mania-hit300g');

    for (let c = 0; c < keys; c++) {
      const k = columnKind(c, keys);
      lines.push(
        `Colour${c + 1}: 0,0,0,217`,
        `ColourLight${c + 1}: ${LIGHT[k]}`,
        `KeyImage${c}: mania-key-${k}`,
        `KeyImage${c}D: mania-key-${k}D`,
        `NoteImage${c}: mania-note-${k}`,
        `NoteImage${c}H: mania-note-${k}`,
        `NoteImage${c}L: mania-body-${k}`,
        `NoteImage${c}T: mania-tail-${k}`,
      );
    }

    lines.push('');
  }

  return lines.join('\r\n');
}

// ---------- zip (stored, no compression; PNGs are already compressed) ----------

const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

function crc32(buf) {
  let c = 0xffffffff;
  for (let i = 0; i < buf.length; i++) c = CRC_TABLE[(c ^ buf[i]) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function zip(files) {
  const locals = [];
  const centrals = [];
  let offset = 0;

  for (const [name, data] of files) {
    const nameBuf = Buffer.from(name, 'utf8');
    const crc = crc32(data);

    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4);
    local.writeUInt16LE(0x0800, 6); // utf-8 names
    local.writeUInt16LE(0, 8);      // stored
    local.writeUInt32LE(0, 10);     // time/date
    local.writeUInt32LE(crc, 14);
    local.writeUInt32LE(data.length, 18);
    local.writeUInt32LE(data.length, 22);
    local.writeUInt16LE(nameBuf.length, 26);
    local.writeUInt16LE(0, 28);

    const central = Buffer.alloc(46);
    central.writeUInt32LE(0x02014b50, 0);
    central.writeUInt16LE(20, 4);
    central.writeUInt16LE(20, 6);
    central.writeUInt16LE(0x0800, 8);
    central.writeUInt16LE(0, 10);
    central.writeUInt32LE(0, 12);
    central.writeUInt32LE(crc, 16);
    central.writeUInt32LE(data.length, 20);
    central.writeUInt32LE(data.length, 24);
    central.writeUInt16LE(nameBuf.length, 28);
    central.writeUInt32LE(offset, 42);

    locals.push(local, nameBuf, data);
    centrals.push(central, nameBuf);
    offset += local.length + nameBuf.length + data.length;
  }

  const cd = Buffer.concat(centrals);
  const end = Buffer.alloc(22);
  end.writeUInt32LE(0x06054b50, 0);
  end.writeUInt16LE(files.length, 8);
  end.writeUInt16LE(files.length, 10);
  end.writeUInt32LE(cd.length, 12);
  end.writeUInt32LE(offset, 16);

  return Buffer.concat([...locals, cd, end]);
}

// ---------- render sprites with Chrome ----------

async function renderSprites() {
  const prof = fs.mkdtempSync(path.join(require('os').tmpdir(), 'maniaskin-'));
  const proc = spawn(chrome, ['--headless=new', `--remote-debugging-port=${port}`, `--user-data-dir=${prof}`,
    '--allow-file-access-from-files', page], { stdio: 'ignore' });

  try {
    let targets;
    for (let i = 0; i < 100 && !targets; i++) {
      try {
        targets = await (await fetch(`http://127.0.0.1:${port}/json`)).json();
      } catch (e) {
        await sleep(200);
      }
    }

    const target = targets.find(t => t.type === 'page');
    const ws = new WebSocket(target.webSocketDebuggerUrl);
    await new Promise((res, rej) => {
      ws.onopen = res;
      ws.onerror = rej;
    });

    let id = 0;
    const pending = {};
    ws.onmessage = m => {
      const d = JSON.parse(m.data);
      if (d.id && pending[d.id]) {
        pending[d.id](d);
        delete pending[d.id];
      }
    };

    const evaluate = expr => new Promise(res => {
      pending[++id] = d => res(d.result && d.result.result ? d.result.result.value : undefined);
      ws.send(JSON.stringify({ id, method: 'Runtime.evaluate', params: { expression: expr, awaitPromise: true, returnByValue: true } }));
    });

    for (let i = 0; i < 100; i++) {
      if (await evaluate('typeof renderAll') === 'function') break;
      await sleep(100);
    }

    const ok = await evaluate("document.fonts.load('700 80px Quicksand').then(f => f.length > 0)");
    if (!ok) throw new Error('Quicksand font did not load');

    const sprites = await evaluate('renderAll()');
    ws.close();

    return sprites;
  } finally {
    proc.kill();
  }
}

(async () => {
  const sprites = await renderSprites();

  const files = [["skin.ini", Buffer.from(skinIni(), "utf8")]];

  for (const [name, url] of Object.entries(sprites)) {
    files.push([`${name}.png`, Buffer.from(url.split(',')[1], 'base64')]);
  }

  fs.writeFileSync(out, zip(files));
  console.log(`${files.length} files → ${out}`);
})().catch(e => {
  console.error(e);
  process.exit(1);
});
