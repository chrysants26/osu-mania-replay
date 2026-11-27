'use strict';

// danser mania web: osu!mania replay viewer & recorder.
// Judging is done by danser's Go code compiled to WebAssembly (web/wasm), this file only draws.

const $ = id => document.getElementById(id);

const NEVER = 1e12;
const MISS = 1, MEH = 2, OK = 3, GOOD = 4, GREAT = 5, PERFECT = 6;

const RESULT_NAMES = ['', 'Miss', '50', '100', '200', '300', 'MAX'];
const RESULT_COLORS = ['#ffffff', '#ff4d4d', '#b3b3b3', '#5999ff', '#73e659', '#ffd94d', '#bff2ff'];

const COL_A = [235, 237, 245];
const COL_B = [92, 184, 255];
const COL_SPECIAL = [255, 199, 64];

const IGNORED_EXT = /\.(mp4|avi|flv|mkv|webm|m4v|mov|wmv)$/i;

// ---------- settings ----------

const DEFAULTS = {
  scroll: 25, dim: 85, volume: 70, res: '1280x720',
  down: true, sv: true, hitError: true, counter: true,
  playback: 1, hitsounds: true, hsVolume: 60,
  colWidth: 85, hitPos: 86, keyOverlay: true, hud: true,
  autoDownload: true, fps: 60,
};

const settings = Object.assign({}, DEFAULTS, JSON.parse(localStorage.getItem('maniaweb.settings') || '{}'));

function saveSettings() {
  localStorage.setItem('maniaweb.settings', JSON.stringify(settings));
}

function bindSettings() {
  const ranges = [
    ['optScroll', 'scroll', 'scrollOut', v => v],
    ['optDim', 'dim', 'dimOut', v => v + '%'],
    ['optVolume', 'volume', 'volOut', v => v + '%'],
    ['optPlayback', 'playback', 'playbackOut', v => v.toFixed(2) + '×'],
    ['optHsVolume', 'hsVolume', 'hsVolOut', v => v + '%'],
    ['optColWidth', 'colWidth', 'colWidthOut', v => v + ' px'],
    ['optHitPos', 'hitPos', 'hitPosOut', v => v + '%'],
  ];

  for (const [id, key, out, fmt] of ranges) {
    const el = $(id);
    el.value = settings[key];
    $(out).textContent = fmt(settings[key]);
    el.addEventListener('input', () => {
      settings[key] = Number(el.value);
      $(out).textContent = fmt(settings[key]);
      saveSettings();
      if (game) game.applySettings();
    });
  }

  const checks = [['optDown', 'down'], ['optSV', 'sv'], ['optHitError', 'hitError'], ['optCounter', 'counter'],
    ['optHitsounds', 'hitsounds'], ['optKeyOverlay', 'keyOverlay'], ['optHud', 'hud'], ['optAutoDownload', 'autoDownload']];

  for (const [id, key] of checks) {
    const el = $(id);
    el.checked = settings[key];
    el.addEventListener('change', () => {
      settings[key] = el.checked;
      saveSettings();
      if (game) game.applySettings();
    });
  }

  $('optReset').addEventListener('click', () => {
    const res = settings.res;
    Object.assign(settings, DEFAULTS, { res, fps: settings.fps });
    saveSettings();

    for (const [id, key, out, fmt] of ranges) {
      $(id).value = settings[key];
      $(out).textContent = fmt(settings[key]);
    }

    for (const [id, key] of checks) $(id).checked = settings[key];

    if (game) game.applySettings();
  });

  $('optFps').value = String(settings.fps);
  $('optFps').addEventListener('change', () => {
    settings.fps = Number($('optFps').value);
    saveSettings();
  });

  $('optRes').value = settings.res;
  $('optRes').addEventListener('change', () => {
    settings.res = $('optRes').value;
    saveSettings();
  });
}

// ---------- engine ----------

let core = null;

function call(fn, ...args) {
  const r = core[fn](...args);

  if (r && typeof r === 'object' && !(r instanceof Uint8Array) && r.error) {
    throw new Error(r.error);
  }

  return typeof r === 'string' ? JSON.parse(r) : r;
}

async function loadEngine() {
  const go = new Go();
  const status = $('loading');

  // download with progress: on slow mobile connections this takes a while
  const res = await fetch('mania.wasm');
  if (!res.ok) throw new Error('mania.wasm: HTTP ' + res.status);

  const reader = res.body.getReader();
  const parts = [];
  let got = 0;

  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    parts.push(value);
    got += value.length;
    status.textContent = `Memuat engine… ${(got / 1048576).toFixed(1)} MB`;
  }

  const bytes = new Uint8Array(got);
  let off = 0;
  for (const p of parts) {
    bytes.set(p, off);
    off += p.length;
  }

  status.textContent = 'Menyiapkan engine…';
  const { instance } = await WebAssembly.instantiate(bytes, go.importObject);

  go.run(instance);

  if (!window.maniaCore) {
    await new Promise(res => window.addEventListener('maniacoreready', res, { once: true }));
  }

  core = window.maniaCore;
}

let engineReady = null;

function startEngine() {
  $('loading').hidden = false;

  engineReady = loadEngine().then(() => {
    $('loading').hidden = true;
  }, e => {
    $('loading').hidden = true;
    engineReady = null; // the next file pick tries again
    throw e;
  });

  return engineReady;
}

// ---------- file handling ----------

const state = {
  replay: null,   // replay summary from the engine
  maps: [],       // osu!mania difficulties
  otherMaps: 0,   // non-mania difficulties found
  selected: null, // selected .osu path
};

function showError(msg) {
  $('error').hidden = !msg;
  $('error').textContent = msg || '';
}

async function addFiles(list) {
  showError('');

  // files picked before the engine finished loading wait for it instead of failing
  if (!core) {
    try {
      await (engineReady || startEngine());
    } catch (e) {
      showError('Engine gagal dimuat: ' + e.message + '. Periksa koneksi lalu pilih file lagi, atau muat ulang halaman.');
      return;
    }
  }

  const errors = [];
  let newReplay = false;

  for (const { name, file } of list) {
    if (IGNORED_EXT.test(name)) continue;

    try {
      const bytes = new Uint8Array(await file.arrayBuffer());

      if (/\.osr$/i.test(name)) {
        state.replay = call('setReplay', bytes);
        state.replayName = name;
        newReplay = true;
      } else {
        call('addFile', name, bytes);
      }
    } catch (e) {
      errors.push(`${name}: ${e.message}`);
    }
  }

  if (errors.length) showError(errors.join('\n'));

  refresh();

  if (newReplay && settings.autoDownload && !replayMapLoaded()) {
    await downloadBeatmap();
  }
}

// ---------- beatmap download (mirrors of osu.ppy.sh, which itself needs a login to download) ----------

const LOOKUP_MIRRORS = [
  { name: 'osu.direct', url: md5 => `https://osu.direct/api/v2/md5/${md5}` },
  { name: 'catboy.best', url: md5 => `https://catboy.best/api/v2/md5/${md5}` },
];

const DOWNLOAD_MIRRORS = [
  { name: 'osu.direct', url: id => `https://osu.direct/api/d/${id}` },
  { name: 'catboy.best', url: id => `https://catboy.best/d/${id}n` },
  { name: 'nerinyan', url: id => `https://api.nerinyan.moe/d/${id}?nv=1` },
];

const isZip = d => d && d.length > 4 && d[0] === 0x50 && d[1] === 0x4b;

// raceDownload downloads from every mirror at once and keeps the first one that finishes.
// Mirror speed depends a lot on where the user is (and some take seconds before sending anything),
// so no fixed order is best for everyone; slow mirrors use little bandwidth anyway.
async function raceDownload(setId, onProgress) {
  const racers = DOWNLOAD_MIRRORS.map(m => ({ m, ctrl: new AbortController(), got: 0, total: 0 }));

  const report = () => {
    const r = racers.reduce((a, b) => (b.got > a.got ? b : a));
    onProgress(r.got, r.total, r.got > 0 ? r.m.name : null);
  };

  const dones = racers.map(r => fetchWithProgress(r.m.url(setId), (got, total) => {
    r.got = got;
    r.total = total;
    report();
  }, r.ctrl.signal).then(d => {
    if (!isZip(d)) throw new Error('not an osz');
    return { r, d };
  }));

  try {
    const { r, d } = await Promise.any(dones);
    racers.forEach(o => o !== r && o.ctrl.abort());
    return d;
  } catch (e) {
    return null; // every mirror failed
  }
}

let downloading = false;

function replayMapLoaded() {
  return !!state.replay && state.maps.some(m => m.md5 === state.replay.md5);
}

function setDownloadStatus(html, isError) {
  const el = $('dlStatus');
  el.hidden = !html;
  el.className = isError ? 'warn' : 'muted';
  el.innerHTML = html || '';
}

function idb() {
  return new Promise((res, rej) => {
    const req = indexedDB.open('maniaweb', 1);
    req.onupgradeneeded = () => req.result.createObjectStore('osz');
    req.onsuccess = () => res(req.result);
    req.onerror = () => rej(req.error);
  });
}

async function cacheGet(key) {
  try {
    const db = await idb();
    return await new Promise(res => {
      const r = db.transaction('osz').objectStore('osz').get(key);
      r.onsuccess = () => res(r.result || null);
      r.onerror = () => res(null);
    });
  } catch (e) {
    return null;
  }
}

async function cachePut(key, value) {
  try {
    const db = await idb();
    db.transaction('osz', 'readwrite').objectStore('osz').put(value, key);
  } catch (e) {
    // private mode etc., caching is optional
  }
}

async function lookupSet(md5) {
  const cached = await cacheGet('md5:' + md5);
  if (cached) return cached;

  for (const m of LOOKUP_MIRRORS) {
    try {
      const res = await fetch(m.url(md5));
      if (!res.ok) continue;

      const j = await res.json();
      const id = j.beatmapset_id || (j.beatmapset && j.beatmapset.id);
      if (id) {
        cachePut('md5:' + md5, id);
        return id;
      }
    } catch (e) {
      // try the next mirror
    }
  }

  return null;
}

async function fetchWithProgress(url, onProgress, signal) {
  const res = await fetch(url, { signal });
  if (!res.ok) throw new Error('HTTP ' + res.status);

  const total = Number(res.headers.get('content-length')) || 0;
  const reader = res.body.getReader();
  const parts = [];
  let got = 0;

  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    parts.push(value);
    got += value.length;
    onProgress(got, total);
  }

  const out = new Uint8Array(got);
  let off = 0;
  for (const p of parts) {
    out.set(p, off);
    off += p.length;
  }

  return out;
}

async function downloadBeatmap() {
  if (!state.replay || downloading) return;

  const md5 = state.replay.md5;
  downloading = true;
  $('btnDownload').disabled = true;
  refresh();

  try {
    setDownloadStatus('Mencari beatmap…');

    const setId = await lookupSet(md5);
    if (!setId) {
      setDownloadStatus('Beatmap tidak ditemukan di mirror (mungkin belum di-upload ke osu! atau sudah dihapus). Masukkan .osz secara manual.', true);
      return;
    }

    let bytes = null;
    const cached = await cacheGet('set:' + setId);

    if (cached) {
      bytes = new Uint8Array(await cached.arrayBuffer());
    } else {
      const started = performance.now();

      bytes = await raceDownload(setId, (got, total, mirror) => {
        const mb = (got / 1048576).toFixed(1);
        const secs = (performance.now() - started) / 1000;
        const speed = secs > 0.5 ? ` · ${(got / 1048576 / secs).toFixed(2)} MB/s` : '';
        const from = mirror ? ` (tercepat: ${mirror})` : ' (menghubungi mirror…)';
        setDownloadStatus(`Mengunduh beatmap #${setId}${from} — ${mb} MB${total ? ' / ' + (total / 1048576).toFixed(1) + ' MB' : ''}${speed}`);
      });

      if (!bytes) {
        setDownloadStatus('Gagal mengunduh beatmap dari semua mirror. Coba lagi nanti, atau masukkan .osz secara manual.', true);
        return;
      }

      cachePut('set:' + setId, new Blob([bytes]));
    }

    call('addFile', setId + '.osz', bytes);
    refresh();

    setDownloadStatus(replayMapLoaded()
      ? ''
      : 'Beatmap terunduh, tapi versinya beda dengan replay (map sudah di-update sejak replay dibuat). Hasil judgement bisa tidak akurat.', !replayMapLoaded());
  } finally {
    downloading = false;
    $('btnDownload').disabled = false;
    refresh();
  }
}

function refresh() {
  const all = call('listMaps') || [];

  state.maps = all.filter(m => m.mode === 3).sort((a, b) => a.keys - b.keys || a.version.localeCompare(b.version));
  state.otherMaps = all.length - state.maps.length;

  // replay card
  const ri = $('replayInfo');

  if (state.replay) {
    const r = state.replay;
    ri.className = '';
    ri.innerHTML = `<div class="big">${esc(r.player || '(tanpa nama)')}${r.mods ? ' <span class="muted">+' + esc(r.mods) + '</span>' : ''}</div>
      <div class="muted">${r.lazer ? 'osu!lazer' : 'osu!stable'} · skor ${r.score.toLocaleString('id-ID')} · ${r.maxCombo}x · ${fmtDate(r.timestamp)}</div>`;
  }

  // map card
  const mi = $('mapInfo');
  const sel = $('diffSelect');

  let match = state.replay ? state.maps.find(m => m.md5 === state.replay.md5) : null;

  if (state.replay && !match && state.selected && state.maps.some(m => m.file === state.selected)) {
    match = null; // keep the user's choice
  }

  if (match) state.selected = match.file;
  if (!state.maps.some(m => m.file === state.selected)) state.selected = state.maps[0] ? state.maps[0].file : null;

  sel.hidden = state.maps.length < 2;
  sel.innerHTML = state.maps.map(m => `<option value="${esc(m.file)}">[${Math.round(m.keys)}K] ${esc(m.version)}${state.replay && m.md5 === state.replay.md5 ? ' ✓ replay' : ''}</option>`).join('');
  if (state.selected) sel.value = state.selected;

  const cur = state.maps.find(m => m.file === state.selected);

  if (!cur) {
    mi.className = 'muted';
    mi.textContent = state.otherMaps ? `Ditemukan ${state.otherMaps} difficulty, tapi bukan osu!mania. Map yang dikonversi belum didukung.` : 'Belum ada beatmap.';
  } else {
    mi.className = '';

    let status = '';
    if (state.replay) {
      status = cur.md5 === state.replay.md5
        ? '<div class="ok">✓ Cocok dengan replay</div>'
        : '<div class="warn">⚠ Difficulty ini tidak cocok dengan replay (versi beatmap beda?). Hasil judgement bisa salah.</div>';
    } else {
      status = '<div class="muted">Tanpa replay → autoplay</div>';
    }

    mi.innerHTML = `<div class="big">${esc(cur.artist)} - ${esc(cur.title)}</div>
      <div class="muted">[${esc(cur.version)}] ${Math.round(cur.keys)}K · mapper ${esc(cur.creator)}</div>${status}`;
  }

  if (state.replay && !state.maps.some(m => m.md5 === state.replay.md5) && state.maps.length === 0) {
    mi.innerHTML = downloading
      ? ''
      : `<div class="warn">Beatmap untuk replay ini belum ada. Unduh otomatis, atau masukkan .osz / folder lagu.</div>`;
  }

  $('btnDownload').hidden = !state.replay || replayMapLoaded();

  $('btnPlay').disabled = !cur;
  $('btnRecord').disabled = !cur || !recordSupported();
  $('btnExport').disabled = !cur || !exportSupported();
}

function esc(s) {
  return String(s).replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);
}

function fmtDate(iso) {
  if (!iso) return '';
  const d = new Date(iso);
  return isNaN(d) ? '' : d.toLocaleString('id-ID', { dateStyle: 'medium', timeStyle: 'short' });
}

function bindInputs() {
  if (IS_TOUCH || !('webkitdirectory' in document.createElement('input'))) $('folderBtn').hidden = true;

  const fromInput = el => Array.from(el.files).map(f => ({ name: f.webkitRelativePath || f.name, file: f }));

  for (const id of ['pickReplay', 'pickOsz', 'pickFolder']) {
    $(id).addEventListener('change', e => {
      addFiles(fromInput(e.target));
      e.target.value = '';
    });
  }

  $('btnDownload').addEventListener('click', () => downloadBeatmap());

  $('diffSelect').addEventListener('change', e => {
    state.selected = e.target.value;
    refresh();
  });

  const drop = $('drop');

  window.addEventListener('dragover', e => {
    e.preventDefault();
    drop.classList.add('over');
  });

  window.addEventListener('dragleave', e => {
    if (e.relatedTarget == null) drop.classList.remove('over');
  });

  window.addEventListener('drop', async e => {
    e.preventDefault();
    drop.classList.remove('over');

    if ($('setup').hidden) return;

    const entries = Array.from(e.dataTransfer.items || []).map(i => i.webkitGetAsEntry && i.webkitGetAsEntry()).filter(Boolean);

    if (entries.length) {
      const list = [];
      for (const en of entries) await walkEntry(en, list);
      addFiles(list);
    } else {
      addFiles(Array.from(e.dataTransfer.files).map(f => ({ name: f.name, file: f })));
    }
  });

  $('btnPlay').addEventListener('click', () => startGame(false));
  $('btnExport').addEventListener('click', () => startGame('export'));
  $('btnRecord').addEventListener('click', () => startGame(true));
}

async function walkEntry(entry, list) {
  if (entry.isFile) {
    const file = await new Promise((res, rej) => entry.file(res, rej));
    list.push({ name: entry.fullPath.replace(/^\//, ''), file });
    return;
  }

  const reader = entry.createReader();

  for (;;) {
    const batch = await new Promise((res, rej) => reader.readEntries(res, rej));
    if (!batch.length) break;
    for (const en of batch) await walkEntry(en, list);
  }
}

// ---------- game ----------

let game = null;

function mix(c, a) {
  return `rgba(${c[0]},${c[1]},${c[2]},${a})`;
}

function bsearch(arr, stride, t) {
  // index (in records) of the last record with arr[i*stride] <= t, or -1
  let lo = 0, hi = arr.length / stride - 1, ans = -1;

  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    if (arr[mid * stride] <= t) {
      ans = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }

  return ans;
}

function fmtTime(ms) {
  ms = Math.max(0, ms);
  const s = Math.floor(ms / 1000);
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`;
}

function countsAccuracy(c, lazer) {
  const total = c[1] + c[2] + c[3] + c[4] + c[5] + c[6];
  if (!total) return 1;

  if (lazer) {
    return (50 * c[MEH] + 100 * c[OK] + 200 * c[GOOD] + 300 * c[GREAT] + 305 * c[PERFECT]) / (305 * total);
  }

  return (50 * c[MEH] + 100 * c[OK] + 200 * c[GOOD] + 300 * (c[GREAT] + c[PERFECT])) / (300 * total);
}

function gradeFor(acc, c) {
  if (acc >= 1 || (c[MISS] === 0 && c[MEH] === 0 && c[OK] === 0 && c[GOOD] === 0)) return 'SS';
  if (acc > 0.95) return 'S';
  if (acc > 0.9) return 'A';
  if (acc > 0.8) return 'B';
  if (acc > 0.7) return 'C';
  return 'D';
}

const GRADE_COLORS = { SS: '#ffd94d', S: '#ffd94d', A: '#73e659', B: '#5999ff', C: '#cc73ff', D: '#ff4d4d' };

class Game {
  constructor(osuFile, a) {
    this.osuFile = osuFile;
    this.a = a;
    this.canvas = $('canvas');
    this.ctx = this.canvas.getContext('2d', { alpha: false });

    this.speed = a.speed || 1; // mod speed (DT/HT)
    this.rate = this.speed * settings.playback; // map ms per real ms
    this.keys = a.keys;

    // notes
    this.notes = [];
    for (let i = 0; i < a.notes.length; i += 9) {
      const n = a.notes;
      this.notes.push({
        col: n[i], start: n[i + 1], end: n[i + 2], hold: n[i + 3] === 1,
        head: n[i + 4], broken: n[i + 5], done: n[i + 6], headRes: n[i + 7], tailRes: n[i + 8],
      });
    }

    // key events per column: [time, press, time, press, ...] and press times
    this.colEvents = Array.from({ length: this.keys }, () => []);
    this.colPresses = Array.from({ length: this.keys }, () => []);
    for (let i = 0; i < a.events.length; i += 3) {
      const c = a.events[i + 1];
      this.colEvents[c].push(a.events[i], a.events[i + 2]);
      if (a.events[i + 2] === 1) this.colPresses[c].push(a.events[i]);
    }

    // judgements & timeline (made monotonic in time for binary search)
    this.judgements = Float64Array.from(a.judgements);
    for (let i = 6; i < this.judgements.length; i += 6) {
      this.judgements[i] = Math.max(this.judgements[i], this.judgements[i - 6]);
    }

    this.timeline = Float64Array.from(a.timeline);
    for (let i = 11; i < this.timeline.length; i += 11) {
      this.timeline[i] = Math.max(this.timeline[i], this.timeline[i - 11]);
    }

    this.scrollTimes = a.scrollTimes;
    this.scrollPos = a.scrollPositions;
    this.scrollSpeeds = a.scrollSpeeds;

    // times (map ms)
    this.judgeEnd = a.lastEnd + a.windows[MEH] * 1.5;
    this.resultsStart = this.judgeEnd + 1000 * this.speed;
    this.endTime = this.resultsStart + 6000 * this.speed;

    this.applySettings();

    this.startTime = a.firstNote - Math.max(2000 * this.speed, this.visibleSpan + 500 * this.speed);

    // clock
    this.playing = false;
    this.base = this.startTime;
    this.perf = performance.now();

    this.bg = null;
    this.audio = null;
    this.recorder = null;

    this.lastCombo = 0;
    this.comboChange = -NEVER;
  }

  async load() {
    const a = this.a;

    const audioBytes = a.meta.audio ? call('getFile', this.osuFile, a.meta.audio) : null;
    if (!audioBytes) throw new Error(`File audio "${a.meta.audio}" tidak ditemukan di beatmap.`);
    this.audioBytes = audioBytes;

    const type = /\.ogg$/i.test(a.meta.audio) ? 'audio/ogg' : /\.wav$/i.test(a.meta.audio) ? 'audio/wav' : 'audio/mpeg';
    this.audioUrl = URL.createObjectURL(new Blob([audioBytes], { type }));

    const audio = new Audio();
    audio.src = this.audioUrl;
    audio.preload = 'auto';
    audio.playbackRate = this.rate;
    audio.preservesPitch = !a.nightcore;
    audio.mozPreservesPitch = !a.nightcore;
    audio.webkitPreservesPitch = !a.nightcore;

    await new Promise((res, rej) => {
      audio.addEventListener('loadedmetadata', res, { once: true });
      audio.addEventListener('error', () => rej(new Error('Audio tidak bisa diputar oleh browser ini.')), { once: true });
      audio.load();
      setTimeout(res, 5000); // don't hang if metadata is late, duration is read lazily
    });

    this.audio = audio;


    if (a.meta.bg) {
      const bgBytes = call('getFile', this.osuFile, a.meta.bg);
      if (bgBytes) {
        try {
          this.bg = await createImageBitmap(new Blob([bgBytes]));
        } catch (e) {
          this.bg = null;
        }
      }
    }

    await this.loadSamples();

    await document.fonts.load('40px Quicksand');
  }

  setupAudioGraph() {
    if (this.actx) return;

    const actx = new (window.AudioContext || window.webkitAudioContext)({ latencyHint: 'interactive', sampleRate: 48000 });
    const src = actx.createMediaElementSource(this.audio);
    const gain = actx.createGain();

    src.connect(gain);
    gain.connect(actx.destination);

    this.recDest = actx.createMediaStreamDestination();
    gain.connect(this.recDest);

    const hsGain = actx.createGain();
    hsGain.connect(actx.destination);
    hsGain.connect(this.recDest);

    this.actx = actx;
    this.gain = gain;
    this.hsGain = hsGain;
    this.applySettings();
  }

  // ----- hitsounds -----

  async loadSamples() {
    this.setupAudioGraph();
    this.samples = new Map();

    const names = new Set();
    for (const s of this.a.sounds || []) for (let i = 1; i < s.length; i++) names.add(s[i]);

    const decode = bytes => new Promise(res => {
      const copy = bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength);
      this.actx.decodeAudioData(copy, res, () => res(null));
    });

    for (const name of names) {
      let buf = null;

      if (!name.startsWith('@')) {
        const candidates = /\.[a-z0-9]{2,4}$/i.test(name) ? [name] : [name + '.wav', name + '.ogg', name + '.mp3'];

        for (const c of candidates) {
          const bytes = call('getFile', this.osuFile, c);
          if (bytes && bytes.length > 44) {
            buf = await decode(bytes);
            if (buf) break;
          }
        }
      }

      // no beatmap sample: synthesize one (keysounds that are missing stay silent)
      if (!buf && (name.startsWith('@') || /-hit(normal|whistle|finish|clap)\d*$/.test(name))) {
        buf = synthSample(this.actx, name.replace(/^@/, '').replace(/\d+$/, ''));
      }

      this.samples.set(name, buf);
    }

    this.presses = Float64Array.from(this.a.presses || []);
    this.soundTime = -NEVER;
  }

  playSounds(t) {
    if (!this.samples || !this.presses.length) return;

    const from = this.soundTime;
    this.soundTime = t;

    // after a seek or a long stall don't replay everything
    if (t < from || t - from > 250 * this.rate) return;

    let i = bsearch(this.presses, 3, from) + 1;

    for (; i * 3 < this.presses.length && this.presses[i * 3] <= t; i++) {
      const note = this.presses[i * 3 + 2];
      if (note < 0) continue;

      const snd = this.a.sounds[note];
      if (!snd) continue;

      for (let j = 1; j < snd.length; j++) {
        const buf = this.samples.get(snd[j]);
        if (!buf) continue;

        const src = this.actx.createBufferSource();
        src.buffer = buf;

        const g = this.actx.createGain();
        g.gain.value = snd[0];

        src.connect(g);
        g.connect(this.hsGain);
        src.start();
      }
    }
  }

  applySettings() {
    this.visibleSpan = 11485 / Math.min(Math.max(settings.scroll, 1), 40) * this.speed;
    if (this.gain) this.gain.gain.value = settings.volume / 100;
    if (this.hsGain) this.hsGain.gain.value = settings.hitsounds ? settings.hsVolume / 100 : 0;

    const rate = this.speed * settings.playback;

    if (rate !== this.rate && !this.recorder) {
      // keep the current position when the rate changes
      this.base = this.now();
      this.perf = performance.now();
      this.rate = rate;
      if (this.audio) this.audio.playbackRate = rate;
    }
  }

  // ----- clock -----

  now() {
    return this.playing ? this.base + (performance.now() - this.perf) * this.rate : this.base;
  }

  play() {
    if (this.playing) return;

    this.setupAudioGraph();
    if (this.actx.state === 'suspended') this.actx.resume();

    if (this.base >= this.endTime) this.base = this.startTime;

    this.perf = performance.now();
    this.playing = true;
    this.syncAudio(true);
    $('ctlPlay').textContent = '❚❚';
  }

  pause() {
    if (!this.playing) return;

    this.base = this.now();
    this.playing = false;
    this.audio.pause();
    $('ctlPlay').textContent = '▶';
  }

  seek(t) {
    this.soundTime = -NEVER;
    this.base = Math.min(Math.max(t, this.startTime), this.endTime);
    this.perf = performance.now();
    this.syncAudio(true);
  }

  syncAudio(force) {
    const t = this.now();
    const audio = this.audio;

    const dur = isFinite(audio.duration) ? audio.duration * 1000 : Infinity;
    const inRange = t >= 0 && t < dur - 50;

    if (!this.playing || !inRange) {
      if (!audio.paused) audio.pause();
      return;
    }

    if (audio.paused) {
      audio.currentTime = t / 1000;
      audio.play().catch(() => {});
      return;
    }

    const at = audio.currentTime * 1000;
    const diff = at - t;

    if (force || Math.abs(diff) > 200) {
      audio.currentTime = t / 1000;
    } else if (Math.abs(diff) > 15) {
      // follow the audio smoothly
      this.base += diff * 0.1;
    }
  }

  // ----- recording -----

  async startRecording() {
    const [w, h] = settings.res.split('x').map(Number);
    this.canvas.width = w;
    this.canvas.height = h;

    this.setupAudioGraph();

    const fps = settings.fps === 30 ? 30 : 60;

    this.pause();
    this.seek(this.startTime);
    this.draw(this.startTime);

    if (WcRecorder.supported()) {
      try {
        const rec = new WcRecorder(this.canvas, this.recDest.stream.getAudioTracks()[0], fps);
        await rec.start();
        rec.onstop = blob => this.saveBlob(blob, 'mp4');
        this.recMime = 'video/mp4';
        this.recorder = rec;
        this.afterRecordStart();
        return;
      } catch (e) {
        console.warn('WebCodecs recording unavailable, using MediaRecorder:', e);
      }
    }

    const stream = this.canvas.captureStream(fps);
    for (const tr of this.recDest.stream.getAudioTracks()) stream.addTrack(tr);

    const mime = pickMime();
    this.recMime = mime;
    this.chunks = [];

    this.recorder = new MediaRecorder(stream, {
      mimeType: mime,
      videoBitsPerSecond: h >= 1080 ? 12_000_000 : 8_000_000,
      audioBitsPerSecond: 192_000,
    });

    this.recorder.ondataavailable = e => {
      if (e.data && e.data.size) this.chunks.push(e.data);
    };

    this.recorder.onstop = () => this.saveRecording();
    this.recorder.start(1000);
    this.afterRecordStart();
  }

  afterRecordStart() {
    this.play();
    keepAwake(true);

    $('recBanner').hidden = false;
    $('ctlRecord').classList.add('on');
    $('ctlRecord').textContent = '■ Stop';
    $('ctlSeek').disabled = true;
    $('optPlayback').disabled = true;
  }

  stopRecording() {
    if (!this.recorder) return;

    const rec = this.recorder;
    this.recorder = null;
    keepAwake(false);

    if (rec.state !== 'inactive') {
      const p = rec.stop();
      if (p && p.catch) p.catch(e => alert('Gagal menyimpan rekaman: ' + e.message));
    }

    this.pause();

    $('recBanner').hidden = true;
    $('ctlRecord').classList.remove('on');
    $('ctlRecord').textContent = '● Rekam';
    $('ctlSeek').disabled = false;
    $('optPlayback').disabled = false;
    this.applySettings();
  }

  saveBlob(blob, ext) {
    const m = this.a.meta;
    const who = this.a.player ? ` (${this.a.player})` : '';
    downloadBlob(blob, `${m.artist} - ${m.title} [${m.version}]${who}.${ext}`.replace(/[\\/:*?"<>|]/g, '_'));
  }

  saveRecording() {
    const ext = this.recMime.includes('mp4') ? 'mp4' : 'webm';
    const blob = new Blob(this.chunks, { type: this.recMime.split(';')[0] });
    this.chunks = [];

    const m = this.a.meta;
    const who = this.a.player ? ` (${this.a.player})` : '';
    const name = `${m.artist} - ${m.title} [${m.version}]${who}.${ext}`.replace(/[\\/:*?"<>|]/g, '_');

    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = name;
    document.body.appendChild(link);
    link.click();
    link.remove();

    setTimeout(() => URL.revokeObjectURL(url), 60_000);
  }

  // ----- fast export: render as fast as possible with WebCodecs instead of recording in real time -----

  async exportFast(onProgress, cancelled) {
    const [w, h] = settings.res.split('x').map(Number);
    const fps = settings.fps === 30 ? 30 : 60;
    const rate = this.rate;
    const t0 = this.startTime;
    const realDuration = (this.endTime - t0) / rate / 1000;
    const total = Math.ceil(realDuration * fps);

    this.pause();
    this.exporting = true;

    try {
      // audio
      onProgress(0, 'decode');
      const mix = await this.renderAudioOffline(realDuration, onProgress);
      if (cancelled()) return null;
      const audio = await encodeAudio(mix, cancelled, onProgress);
      if (cancelled()) return null;

      // video
      this.canvas.width = w;
      this.canvas.height = h;
      this.lastCombo = 0;
      this.comboChange = -NEVER;

      const config = await pickVideoConfig(w, h, fps);
      const chunks = [];
      let description = null;
      let error = null;

      const encoder = new VideoEncoder({
        output: (chunk, meta) => {
          if (meta && meta.decoderConfig && meta.decoderConfig.description) {
            description = new Uint8Array(meta.decoderConfig.description);
          }
          const data = new Uint8Array(chunk.byteLength);
          chunk.copyTo(data);
          chunks.push({ data, key: chunk.type === 'key' });
        },
        error: e => (error = e),
      });

      encoder.configure(config);

      const started = performance.now();

      for (let i = 0; i < total; i++) {
        if (error) throw error;
        if (cancelled()) {
          encoder.close();
          return null;
        }

        this.draw(t0 + i * 1000 / fps * rate);

        const frame = new VideoFrame(this.canvas, { timestamp: Math.round(i * 1e6 / fps), duration: Math.round(1e6 / fps) });
        encoder.encode(frame, { keyFrame: i % (fps * 2) === 0 });
        frame.close();

        while (encoder.encodeQueueSize > 6) {
          await new Promise(r => encoder.addEventListener('dequeue', r, { once: true }));
        }

        if (i % 20 === 0) {
          const speedX = (i / fps) / ((performance.now() - started) / 1000);
          onProgress(i / total, 'video', speedX);
          await yieldToBrowser();
        }
      }

      await encoder.flush();
      encoder.close();
      if (error) throw error;
      if (!description) throw new Error('Encoder tidak memberikan konfigurasi H.264 (avcC).');

      onProgress(1, 'mux');

      return Mp4.build({ width: w, height: h, fps, chunks, description }, audio);
    } finally {
      this.exporting = false;
      this.canvas.width = 1920;
      this.canvas.height = 1080;
    }
  }

  async renderAudioOffline(realDuration, onProgress = () => {}) {
    const sr = 48000;
    const octx = new OfflineAudioContext(2, Math.ceil(realDuration * sr) + sr, sr);
    const rate = this.rate;
    const t0 = this.startTime;

    const music = await octx.decodeAudioData(this.audioBytes.slice().buffer);
    const src = octx.createBufferSource();
    src.buffer = music;
    src.playbackRate.value = rate;

    const mg = octx.createGain();
    mg.gain.value = settings.volume / 100;
    src.connect(mg);
    mg.connect(octx.destination);

    if (t0 < 0) src.start(-t0 / rate / 1000, 0);
    else src.start(0, t0 / 1000);

    if (settings.hitsounds && this.samples) {
      const hg = octx.createGain();
      hg.gain.value = settings.hsVolume / 100;
      hg.connect(octx.destination);

      const p = this.presses;
      for (let i = 0; i < p.length; i += 3) {
        const time = p[i], note = p[i + 2];
        if (note < 0 || time < t0 || time > this.endTime) continue;

        const snd = this.a.sounds[note];
        if (!snd) continue;

        const when = (time - t0) / rate / 1000;

        for (let j = 1; j < snd.length; j++) {
          const buf = this.samples.get(snd[j]);
          if (!buf) continue;

          const s = octx.createBufferSource();
          s.buffer = buf;
          const g = octx.createGain();
          g.gain.value = snd[0];
          s.connect(g);
          g.connect(hg);
          s.start(when);
        }
      }
    }

    onProgress(0, 'mix');

    // report progress while rendering: suspend every few seconds of audio
    const total = octx.length / sr;
    const step = Math.max(2, total / 40);
    for (let t = step; typeof octx.suspend === 'function' && t < total - 0.1; t += step) {
      octx.suspend(t).then(() => {
        onProgress(t / total, 'mix');
        octx.resume();
      });
    }

    const out = await octx.startRendering();
    return { buffer: out, length: Math.ceil(realDuration * sr) };
  }

  onVisibility() {
    if (!this.recorder) return;

    // drawing stops in background tabs, pause everything so the video stays in sync
    if (document.hidden) {
      if (this.recorder.state === 'recording') this.recorder.pause();
      // (WcRecorder also drops audio while paused)
      this.pause();
    } else {
      this.play();
      if (this.recorder.state === 'paused') this.recorder.resume();
    }
  }

  // ----- queries -----

  posAt(t) {
    if (!settings.sv) return t;

    const ts = this.scrollTimes;
    let lo = 0, hi = ts.length - 1, i = -1;
    while (lo <= hi) {
      const mid = (lo + hi) >> 1;
      if (ts[mid] <= t) {
        i = mid;
        lo = mid + 1;
      } else {
        hi = mid - 1;
      }
    }

    if (i < 0) return this.scrollPos[0] - (ts[0] - t) * this.scrollSpeeds[0];

    return this.scrollPos[i] + (t - ts[i]) * this.scrollSpeeds[i];
  }

  keyState(c, t) {
    // returns [isDown, lastChangeTime]
    const ev = this.colEvents[c];
    const i = bsearch(ev, 2, t);
    if (i < 0) return [false, -NEVER];
    return [ev[i * 2 + 1] === 1, ev[i * 2]];
  }

  pressCount(c, t) {
    return bsearch(this.colPresses[c], 1, t) + 1;
  }

  columnColor(c) {
    const k = this.keys;
    if (k % 2 === 1 && c === (k - 1) / 2) return COL_SPECIAL;
    return Math.min(c, k - 1 - c) % 2 === 0 ? COL_A : COL_B;
  }

  // ----- drawing -----

  frame() {
    if (this.exporting) return;
    if (this.playing) this.syncAudio(false);

    let t = this.now();

    if (t >= this.endTime) {
      t = this.endTime;
      if (this.recorder) this.stopRecording();
      this.pause();
      this.base = this.endTime;
    }

    if (this.playing) this.playSounds(t);
    else this.soundTime = t;

    this.draw(t);
    if (this.recorder && this.recorder.captureFrame) this.recorder.captureFrame();
    this.updateControls(t);
  }

  updateControls(t) {
    const total = this.endTime - this.startTime;
    if (!this.seeking) $('ctlSeek').value = Math.round((t - this.startTime) / total * 1000);
    $('ctlPlay').textContent = this.playing ? '❚❚' : '▶';
    $('ctlTime').textContent = `${fmtTime((t - this.startTime) / this.speed)} / ${fmtTime(total / this.speed)}`;
  }

  draw(t) {
    const ctx = this.ctx;
    const W = this.canvas.width, H = this.canvas.height;
    const k = H / 1080;
    const a = this.a;

    ctx.setTransform(1, 0, 0, 1, 0, 0);
    ctx.globalAlpha = 1;
    ctx.fillStyle = '#000';
    ctx.fillRect(0, 0, W, H);

    // background
    if (this.bg) {
      const s = Math.max(W / this.bg.width, H / this.bg.height);
      const bw = this.bg.width * s, bh = this.bg.height * s;
      ctx.drawImage(this.bg, (W - bw) / 2, (H - bh) / 2, bw, bh);
      ctx.fillStyle = `rgba(0,0,0,${settings.dim / 100})`;
      ctx.fillRect(0, 0, W, H);
    }

    // layout
    const keys = this.keys;
    const colW = Math.min(settings.colWidth, 1920 * 0.9 / keys) * k;
    const stageW = colW * keys;
    const stageX = (W - stageW) / 2;
    const down = settings.down;
    const dir = down ? -1 : 1;
    const hitPos = Math.min(Math.max(settings.hitPos, 50), 100) / 100;
    const hitY = down ? H * hitPos : H * (1 - hitPos);
    const travel = down ? hitY : H - hitY;
    const noteH = 32 * k;
    const px = travel / this.visibleSpan;
    const keyAreaTop = down ? hitY : 0;
    const keyAreaH = down ? H - hitY : hitY;

    // stage
    ctx.fillStyle = 'rgba(0,0,0,0.85)';
    ctx.fillRect(stageX, 0, stageW, H);

    ctx.fillStyle = 'rgba(255,255,255,0.06)';
    for (let c = 1; c < keys; c++) ctx.fillRect(stageX + c * colW - 0.5 * k, 0, 1 * k, H);

    // notes
    const posT = this.posAt(t);
    const yOf = time => hitY + dir * (this.posAt(time) - posT) * px;
    const visible = y => (down ? y > -noteH && y < H + noteH : y < H + noteH && y > -noteH);

    for (const n of this.notes) {
      if (n.hold) {
        if (t >= n.done && n.tailRes > MISS) continue;
      } else if (t >= n.head && n.headRes > MISS) {
        continue;
      }

      let yh = yOf(n.start);

      if (!n.hold) {
        if (!visible(yh)) continue;

        // missed note: keep falling and fade out past the line
        const past = (yh - hitY) * -dir;
        const alpha = past > 0 ? Math.max(0, 1 - past / (120 * k)) * 0.6 : 1;
        if (alpha <= 0) continue;

        this.drawNote(n.col, yh, stageX, colW, noteH, dir, this.columnColor(n.col), alpha);
        continue;
      }

      let yt = yOf(n.end);

      // hold note: entirely off screen?
      if (down ? (yt > H + noteH || yh < -noteH) : (yt < -noteH || yh > H + noteH)) continue;

      const [isDown] = this.keyState(n.col, t);
      const holding = isDown && t >= n.head && t < n.done;
      const broken = t >= n.broken;

      if (holding) {
        yh = down ? Math.min(yh, hitY) : Math.max(yh, hitY);
        if (down ? yt > yh : yt < yh) yt = yh;
      }

      const col = broken ? [110, 110, 115] : this.columnColor(n.col);
      const past = (yt - hitY) * -dir;
      const alpha = !holding && past > 0 ? Math.max(0, 1 - past / (200 * k)) : 1;
      if (alpha <= 0) continue;

      // body
      const bx = stageX + n.col * colW + colW * 0.12;
      const top = Math.min(yh, yt), bottom = Math.max(yh, yt);
      ctx.fillStyle = mix(col, 0.55 * alpha);
      ctx.fillRect(bx, top, colW * 0.76, bottom - top);

      // tail cap
      ctx.fillStyle = mix(col, 0.9 * alpha);
      ctx.fillRect(bx, down ? yt - noteH * 0.3 : yt, colW * 0.76, noteH * 0.3);

      // head
      this.drawNote(n.col, yh, stageX, colW, noteH, dir, col, alpha);
    }

    // HD / FI lane covers
    if (a.hidden || a.fadeIn) {
      const cover = (from, to, solidAtFrom) => {
        const y1 = hitY + dir * travel * from, y2 = hitY + dir * travel * to;
        const g = ctx.createLinearGradient(0, y1, 0, y2);
        g.addColorStop(0, solidAtFrom ? 'rgba(0,0,0,1)' : 'rgba(0,0,0,0)');
        g.addColorStop(1, solidAtFrom ? 'rgba(0,0,0,0)' : 'rgba(0,0,0,1)');
        ctx.fillStyle = g;
        ctx.fillRect(stageX, Math.min(y1, y2), stageW, Math.abs(y2 - y1));
      };

      if (a.hidden) {
        ctx.fillStyle = '#000';
        ctx.fillRect(stageX, down ? hitY - travel * 0.3 : hitY, stageW, travel * 0.3);
        cover(0.3, 0.5, true);
      }

      if (a.fadeIn) {
        cover(0.5, 0.7, false);
        ctx.fillStyle = '#000';
        ctx.fillRect(stageX, down ? 0 : hitY + travel * 0.7, stageW, travel * 0.3 + 1);
      }
    }

    // column lighting
    for (let c = 0; c < keys; c++) {
      const [isDown, changed] = this.keyState(c, t);
      const fade = isDown ? 1 : Math.max(0, 1 - (t - changed) / this.rate / 150);
      if (fade <= 0) continue;

      const col = this.columnColor(c);
      const len = travel * 0.4;
      const g = ctx.createLinearGradient(0, hitY, 0, hitY + dir * len);
      g.addColorStop(0, mix(col, 0.3 * fade));
      g.addColorStop(1, mix(col, 0));
      ctx.fillStyle = g;
      ctx.fillRect(stageX + c * colW, down ? hitY - len : hitY, colW, len);
    }

    // stage borders and judgement line
    ctx.fillStyle = 'rgba(220,220,230,0.7)';
    ctx.fillRect(stageX - 3 * k, 0, 3 * k, H);
    ctx.fillRect(stageX + stageW, 0, 3 * k, H);
    ctx.fillStyle = 'rgba(255,255,255,0.9)';
    ctx.fillRect(stageX, hitY - 2 * k, stageW, 4 * k);

    // keys
    for (let c = 0; c < keys && settings.keyOverlay && keyAreaH > 30 * k; c++) {
      const [isDown] = this.keyState(c, t);
      const col = this.columnColor(c);
      const x = stageX + c * colW + 6 * k;
      const y = keyAreaTop + 10 * k;
      const w = colW - 12 * k, h = keyAreaH - 20 * k;

      ctx.fillStyle = isDown ? mix(col, 0.85) : (col === COL_B ? 'rgba(27,42,64,1)' : 'rgba(46,47,54,1)');
      ctx.fillRect(x, y, w, h);

      this.text(String(this.pressCount(c, t)), x + w / 2, y + h / 2, 28 * k, isDown ? '#1a1a22' : '#e8e8ee', 'center', 'middle');
    }

    // stats at time t
    const ti = Math.max(0, bsearch(this.timeline, 11, t));
    const o = ti * 11;
    const tl = this.timeline;
    const score = tl[o + 1], combo = tl[o + 2], acc = tl[o + 4];
    const counts = [0, tl[o + 5], tl[o + 6], tl[o + 7], tl[o + 8], tl[o + 9], tl[o + 10]];

    if (combo !== this.lastCombo) {
      this.comboChange = t;
      this.lastCombo = combo;
    }

    const hudAlpha = t < this.resultsStart ? 1 : Math.max(0, 1 - (t - this.resultsStart) / this.rate / 300);
    ctx.globalAlpha = hudAlpha;

    // hit error meter
    if (settings.hitError && hudAlpha > 0) this.drawHitError(t, stageX + stageW / 2, hitY + dir * 60 * k, Math.min(stageW * 0.45, 160 * k), k);
    ctx.globalAlpha = hudAlpha;

    // judgement popup
    const ji = bsearch(this.judgements, 6, t);
    for (let i = ji; i >= 0 && i > ji - 8; i--) {
      const j = i * 6;
      if (this.judgements[j + 5] === 1) continue; // combo break only

      const age = (t - this.judgements[j]) / this.rate;
      if (age < 450) {
        const res = this.judgements[j + 2];
        const alpha = age < 300 ? 1 : 1 - (age - 300) / 150;
        const scale = 1 + 0.25 * Math.max(0, 1 - age / 80);
        ctx.globalAlpha = alpha * hudAlpha;
        this.text(RESULT_NAMES[res], stageX + stageW / 2, hitY + dir * travel * 0.51, 72 * k * scale, RESULT_COLORS[res], 'center', 'middle');
        ctx.globalAlpha = hudAlpha;
      }

      break;
    }

    // combo
    if (combo > 0) {
      const age = (t - this.comboChange) / this.rate;
      const scale = 1 + 0.12 * Math.max(0, 1 - age / 100);
      this.text(String(combo), stageX + stageW / 2, hitY + dir * travel * 0.65, 76 * k * scale, '#ffffff', 'center', 'middle');
    }

    ctx.globalAlpha = 1;

    // HUD
    if (hudAlpha > 0) {
      ctx.globalAlpha = hudAlpha;

      const right = W - 24 * k;

      if (settings.hud) {
      this.digits(String(Math.round(score)).padStart(8, '0'), right, 20 * k, 72 * k, '#fff', 'right');
      this.text((acc * 100).toFixed(2) + '%', right, 100 * k, 40 * k, '#fff', 'right', 'top');

      const mods = a.mods ? ' +' + a.mods : '';
      this.text((a.player || '') + mods, 24 * k, 20 * k, 36 * k, '#fff', 'left', 'top');
      this.text(`${a.meta.artist} - ${a.meta.title} [${a.meta.version}]`, 24 * k, 62 * k, 24 * k, 'rgba(204,204,204,0.85)', 'left', 'top');
      this.text(`${keys}K  OD ${a.od.toFixed(1)}${a.lazer ? '  · lazer' : ''}`, 24 * k, 92 * k, 24 * k, 'rgba(204,204,204,0.85)', 'left', 'top');

      // progress
      const p = Math.min(Math.max((t - a.firstNote) / (a.lastEnd - a.firstNote), 0), 1);
      ctx.fillStyle = 'rgba(255,255,255,0.15)';
      ctx.fillRect(0, 0, W, 5 * k);
      ctx.fillStyle = 'rgba(255,255,255,0.8)';
      ctx.fillRect(0, 0, W * p, 5 * k);
      }

      if (settings.counter) {
        let y = H / 2 - 120 * k;
        for (let r = PERFECT; r >= MISS; r--) {
          ctx.fillStyle = 'rgba(0,0,0,0.45)';
          ctx.fillRect(right - 190 * k, y, 190 * k, 38 * k);
          this.text(RESULT_NAMES[r], right - 180 * k, y + 19 * k, 26 * k, RESULT_COLORS[r], 'left', 'middle');
          this.text(String(counts[r]), right - 10 * k, y + 19 * k, 26 * k, '#fff', 'right', 'middle');
          y += 42 * k;
        }

        ctx.fillStyle = 'rgba(0,0,0,0.45)';
        ctx.fillRect(right - 190 * k, y, 190 * k, 38 * k);
        this.text('Combo', right - 180 * k, y + 19 * k, 26 * k, '#fff', 'left', 'middle');
        this.text(tl[o + 3] + 'x', right - 10 * k, y + 19 * k, 26 * k, '#fff', 'right', 'middle');
      }

      ctx.globalAlpha = 1;
    }

    // results
    if (t > this.resultsStart) {
      this.drawResults(Math.min(1, (t - this.resultsStart) / this.rate / 500), W, H, k);
    }
  }

  drawNote(c, y, stageX, colW, noteH, dir, col, alpha) {
    const ctx = this.ctx;
    const x = stageX + c * colW + 2;
    const top = dir < 0 ? y - noteH : y;

    ctx.fillStyle = mix(col, alpha);
    ctx.fillRect(x, top, colW - 4, noteH);
  }

  drawHitError(t, cx, cy, half, k) {
    const ctx = this.ctx;
    const base = ctx.globalAlpha;
    const w = this.a.windows;
    const scale = half / w[MEH];

    for (let r = MEH; r <= PERFECT; r++) {
      const hw = w[r] * scale;
      ctx.fillStyle = RESULT_COLORS[r];
      ctx.globalAlpha = 0.55 * base;
      ctx.fillRect(cx - hw, cy - 2 * k, hw * 2, 4 * k);
    }

    ctx.globalAlpha = base;

    const ji = bsearch(this.judgements, 6, t);
    for (let i = ji; i >= 0; i--) {
      const j = i * 6;
      const age = (t - this.judgements[j]) / this.rate;
      if (age > 4000) break;

      const off = this.judgements[j + 3];
      if (this.judgements[j + 5] === 1 || off >= NEVER / 2) continue;

      const res = this.judgements[j + 2];
      const x = cx + Math.max(-half, Math.min(half, (this.judgements[j + 4] === 1 && this.a.lazer ? off / 1.5 : off) * scale));

      ctx.globalAlpha = Math.max(0, 1 - age / 4000) * 0.9 * base;
      ctx.fillStyle = RESULT_COLORS[res];
      ctx.fillRect(x - 1.5 * k, cy - 12 * k, 3 * k, 24 * k);
    }

    ctx.globalAlpha = base;
    ctx.fillStyle = '#fff';
    ctx.fillRect(cx - 1.5 * k, cy - 16 * k, 3 * k, 32 * k);
  }

  drawResults(alpha, W, H, k) {
    const ctx = this.ctx;
    const a = this.a;

    let counts = a.finalCounts, score = a.finalScore, maxCombo = a.finalCombo;
    let acc = countsAccuracy(counts, a.lazer);

    if (a.hasReplay) {
      counts = a.replay.counts;
      score = a.replay.score;
      maxCombo = a.replay.maxCombo;
      acc = countsAccuracy(counts, a.lazer);
    }

    ctx.globalAlpha = alpha;

    ctx.fillStyle = 'rgba(0,0,0,0.6)';
    ctx.fillRect(0, 0, W, H);

    const w = 760 * k, h = 640 * k;
    const x = (W - w) / 2, y = (H - h) / 2;

    ctx.fillStyle = 'rgba(20,20,28,0.92)';
    ctx.fillRect(x, y, w, h);
    ctx.fillStyle = mix(COL_B, 1);
    ctx.fillRect(x, y, w, 6 * k);

    const dim = 'rgba(191,191,191,1)';

    this.text(`${a.meta.artist} - ${a.meta.title}`, x + 40 * k, y + 40 * k, 34 * k, '#fff', 'left', 'top', w - 80 * k);
    this.text(`[${a.meta.version}]  ${a.keys}K`, x + 40 * k, y + 82 * k, 26 * k, dim, 'left', 'top');

    let played = 'Played';
    if (a.player && a.hasReplay) played += ' by ' + a.player;
    if (a.hasReplay && a.replay.timestamp) played += ' on ' + fmtDate(a.replay.timestamp);
    if (!a.hasReplay) played = 'Autoplay';
    this.text(played, x + 40 * k, y + 116 * k, 22 * k, dim, 'left', 'top');

    const grade = gradeFor(acc, counts);
    this.text(grade, x + w - 60 * k, y + 200 * k, 150 * k, GRADE_COLORS[grade], 'center', 'middle');

    this.digits(String(score).padStart(8, '0'), x + 40 * k, y + 170 * k, 80 * k, '#fff', 'left');

    const order = [PERFECT, GREAT, GOOD, OK, MEH, MISS];
    order.forEach((r, i) => {
      const cx = x + 40 * k + (i % 3) * 230 * k;
      const cy = y + 290 * k + Math.floor(i / 3) * 80 * k;
      this.text(RESULT_NAMES[r], cx, cy, 30 * k, RESULT_COLORS[r], 'left', 'top');
      this.text(String(counts[r]), cx + 90 * k, cy, 30 * k, '#fff', 'left', 'top');
    });

    this.text('Accuracy', x + 40 * k, y + h - 110 * k, 30 * k, dim, 'left', 'top');
    this.text((acc * 100).toFixed(2) + '%', x + 40 * k, y + h - 70 * k, 40 * k, '#fff', 'left', 'top');
    this.text('Max Combo', x + 300 * k, y + h - 110 * k, 30 * k, dim, 'left', 'top');
    this.text(maxCombo + 'x', x + 300 * k, y + h - 70 * k, 40 * k, '#fff', 'left', 'top');
    this.text('Mods', x + 560 * k, y + h - 110 * k, 30 * k, dim, 'left', 'top');
    this.text(a.mods || 'NM', x + 560 * k, y + h - 70 * k, 40 * k, '#fff', 'left', 'top');

    ctx.globalAlpha = 1;
  }

  // digits draws a number with fixed-width digits so it doesn't wobble while counting
  digits(s, x, y, size, color, align) {
    const ctx = this.ctx;
    ctx.font = `700 ${Math.round(size)}px Quicksand, sans-serif`;
    const adv = ctx.measureText('0').width * 1.02;
    const start = align === 'right' ? x - adv * s.length : x;

    ctx.fillStyle = color;
    ctx.textAlign = 'center';
    ctx.textBaseline = 'top';

    for (let i = 0; i < s.length; i++) ctx.fillText(s[i], start + adv * (i + 0.5), y);
  }

  text(s, x, y, size, color, align, baseline, maxWidth) {
    const ctx = this.ctx;
    ctx.font = `700 ${Math.round(size)}px Quicksand, sans-serif`;
    ctx.fillStyle = color;
    ctx.textAlign = align;
    ctx.textBaseline = baseline;
    if (maxWidth) ctx.fillText(s, x, y, maxWidth);
    else ctx.fillText(s, x, y);
  }

  dispose() {
    this.stopRecording();
    if (this.audio) {
      this.audio.pause();
      this.audio.src = '';
    }
    if (this.actx) this.actx.close();
    if (this.audioUrl) URL.revokeObjectURL(this.audioUrl);
  }
}

// synthSample makes a small original hit sound for maps that rely on skin samples.
// kind is e.g. "normal-hitnormal", "soft-hitclap", "drum-hitfinish".
function synthSample(actx, kind) {
  const [set, hit] = kind.split('-');
  const sr = actx.sampleRate;

  const make = (seconds, fn) => {
    const n = Math.floor(sr * seconds);
    const buf = actx.createBuffer(1, n, sr);
    const d = buf.getChannelData(0);
    let lp = 0;
    for (let i = 0; i < n; i++) {
      const t = i / sr;
      d[i] = fn(t, () => (lp = lp * 0.6 + (Math.random() * 2 - 1) * 0.4));
    }
    return buf;
  };

  const tone = { normal: 1150, soft: 700, drum: 190 }[set] || 1150;

  switch (hit) {
    case 'hitwhistle':
      return make(0.16, t => 0.22 * Math.sin(2 * Math.PI * (tone * 2.2) * t) * Math.exp(-t / 0.045));
    case 'hitfinish':
      return make(0.5, (t, noise) => 0.28 * noise() * Math.exp(-t / 0.12) + 0.12 * Math.sin(2 * Math.PI * tone * 0.75 * t) * Math.exp(-t / 0.08));
    case 'hitclap':
      return make(0.12, (t, noise) => 0.35 * noise() * (Math.exp(-t / 0.02) + 0.6 * Math.exp(-Math.max(0, t - 0.012) / 0.03) * (t > 0.012 ? 1 : 0)));
    default: {
      const decay = set === 'drum' ? 0.05 : set === 'soft' ? 0.035 : 0.025;
      return make(0.12, (t, noise) => {
        const f = tone * (1 + 0.5 * Math.exp(-t / 0.004));
        return 0.42 * Math.sin(2 * Math.PI * f * t) * Math.exp(-t / decay) + (set === 'soft' ? 0.04 : 0.12) * noise() * Math.exp(-t / 0.006);
      });
    }
  }
}

const IS_TOUCH = matchMedia('(pointer: coarse)').matches;

let wakeLock = null;

async function keepAwake(on) {
  try {
    if (on && 'wakeLock' in navigator && !wakeLock) {
      wakeLock = await navigator.wakeLock.request('screen');
      wakeLock.addEventListener('release', () => (wakeLock = null));
    } else if (!on && wakeLock) {
      await wakeLock.release();
      wakeLock = null;
    }
  } catch (e) {
    // not supported or denied: not critical
  }
}

function yieldToBrowser() {
  // MessageChannel isn't throttled like setTimeout in background tabs
  return new Promise(r => {
    const ch = new MessageChannel();
    ch.port1.onmessage = () => r();
    ch.port2.postMessage(0);
  });
}

function exportSupported() {
  return typeof VideoEncoder !== 'undefined' && typeof AudioEncoder !== 'undefined' && typeof OfflineAudioContext !== 'undefined';
}

async function pickVideoConfig(w, h, fps) {
  const big = w * h > 1280 * 720;
  const bitrate = big ? 10_000_000 : 6_000_000;
  const codecs = big ? ['avc1.64002a', 'avc1.4d002a', 'avc1.42002a'] : ['avc1.640020', 'avc1.4d0020', 'avc1.420020'];

  for (const accel of ['prefer-hardware', 'no-preference']) {
    for (const codec of codecs) {
      const cfg = { codec, width: w, height: h, bitrate, framerate: fps, avc: { format: 'avc' }, hardwareAcceleration: accel, latencyMode: 'quality' };
      try {
        const r = await VideoEncoder.isConfigSupported(cfg);
        if (r.supported) return r.config;
      } catch (e) {
        // try the next one
      }
    }
  }

  throw new Error('Browser ini tidak bisa meng-encode H.264. Pakai tombol Rekam (real-time).');
}

// pickAudioCodec prefers AAC (plays everywhere) and falls back to Opus (e.g. Firefox), both stored in MP4
async function pickAudioCodec(sampleRate, channels) {
  const candidates = [
    { codec: 'aac', cfg: { codec: 'mp4a.40.2', sampleRate, numberOfChannels: channels, bitrate: 192000 } },
    { codec: 'opus', cfg: { codec: 'opus', sampleRate: 48000, numberOfChannels: channels, bitrate: 160000 } },
  ];

  for (const c of candidates) {
    if (c.codec === 'opus' && sampleRate !== 48000) continue;
    const r = await AudioEncoder.isConfigSupported(c.cfg).catch(() => ({ supported: false }));
    if (r.supported) return c;
  }

  return null;
}

async function encodeAudio(mix, cancelled, onProgress = () => {}) {
  const sr = 48000, ch = 2;

  const pick = await pickAudioCodec(sr, ch);
  if (!pick) throw new Error('Browser ini tidak bisa meng-encode audio (AAC/Opus). Pakai Chrome/Edge versi baru, atau tombol Rekam (real-time).');
  const cfg = pick.cfg;
  const bitrate = cfg.bitrate;

  const chunks = [];
  let description = null;
  let error = null;
  let frameSamples = 0;

  const encoder = new AudioEncoder({
    output: (chunk, meta) => {
      if (meta && meta.decoderConfig && meta.decoderConfig.description) {
        description = new Uint8Array(meta.decoderConfig.description);
      }
      if (!frameSamples && chunk.duration) frameSamples = Math.round(chunk.duration * sr / 1e6);
      const data = new Uint8Array(chunk.byteLength);
      chunk.copyTo(data);
      chunks.push({ data });
    },
    error: e => (error = e),
  });

  encoder.configure(cfg);

  const L = mix.buffer.getChannelData(0), R = mix.buffer.getChannelData(1);
  const n = mix.length;
  const step = 4800;

  for (let i = 0; i < n; i += step) {
    if (error) throw error;
    if (cancelled()) {
      encoder.close();
      return null;
    }

    const m = Math.min(step, n - i);
    const data = new Float32Array(m * 2);
    data.set(L.subarray(i, i + m), 0);
    data.set(R.subarray(i, i + m), m);

    const ad = new AudioData({ format: 'f32-planar', sampleRate: sr, numberOfFrames: m, numberOfChannels: ch, timestamp: Math.round(i / sr * 1e6), data });
    encoder.encode(ad);
    ad.close();

    while (encoder.encodeQueueSize > 16) {
      await new Promise(r => encoder.addEventListener('dequeue', r, { once: true }));
    }

    if ((i / step) % 25 === 0) {
      onProgress(i / n, 'aac');
      await yieldToBrowser();
    }
  }

  await encoder.flush();
  encoder.close();
  if (error) throw error;

  return { codec: pick.codec, sampleRate: sr, channels: ch, bitrate, frameSamples, chunks, description };
}

function downloadBlob(blob, name) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}

let exportCancel = false;

async function runFastExport() {
  if (!game || game.exporting || game.recorder) {
    if (game && game.exporting) exportCancel = true;
    return;
  }

  if (!exportSupported()) {
    alert('Browser ini belum mendukung ekspor cepat (WebCodecs). Pakai Chrome atau Edge versi baru, atau tombol Rekam (real-time).');
    return;
  }

  if (game.rate !== 1 && !game.a.nightcore &&
      !confirm('Dengan kecepatan ≠ 1× (mod DT/HT atau kecepatan putar), ekspor cepat ikut mengubah pitch lagu (seperti Nightcore). Tombol Rekam (real-time) menjaga pitch. Lanjut ekspor cepat?')) {
    return;
  }

  exportCancel = false;
  keepAwake(true);

  const banner = $('recBanner');
  const btn = $('ctlExport');
  banner.classList.add('exporting');
  banner.innerHTML = '<div class="exp-text">⚡ Ekspor: memulai…</div><div class="exp-bar"><div></div></div>';
  banner.hidden = false;

  const textEl = banner.querySelector('.exp-text');
  const barEl = banner.querySelector('.exp-bar > div');
  const exportStart = performance.now();
  let label = 'memulai…';
  let overall = 0;

  // phases and their share of the whole bar
  const PHASES = {
    decode: [0, 0.05, 'membaca lagu'],
    mix: [0.05, 0.15, 'mencampur musik + hitsound'],
    aac: [0.15, 0.25, 'encode audio'],
    video: [0.25, 0.99, 'encode video'],
    mux: [0.99, 1, 'menyusun file MP4'],
  };

  const paint = () => {
    const secs = Math.floor((performance.now() - exportStart) / 1000);
    const clock = `${Math.floor(secs / 60)}:${String(secs % 60).padStart(2, '0')}`;
    textEl.textContent = `⚡ Ekspor ${Math.floor(overall * 100)}% · ${label} · ${clock}${IS_TOUCH ? ' · jangan pindah aplikasi' : ''}`;
    barEl.style.width = (overall * 100).toFixed(1) + '%';
  };

  // keeps the clock ticking: if it stops, the page is really frozen
  const ticker = setInterval(paint, 500);
  btn.classList.add('on');
  btn.textContent = '■ Batal';
  $('ctlSeek').disabled = $('ctlRecord').disabled = $('optPlayback').disabled = true;

  try {
    const blob = await game.exportFast((p, phase, speedX) => {
      const [from, to, name] = PHASES[phase] || [overall, overall, phase];
      overall = Math.max(overall, from + (to - from) * Math.min(Math.max(p, 0), 1));
      label = name + (speedX ? ` (${speedX.toFixed(1)}× real-time)` : '');
      paint();
    }, () => exportCancel);

    if (blob) {
      const m = game.a.meta;
      const who = game.a.player ? ` (${game.a.player})` : '';
      downloadBlob(blob, `${m.artist} - ${m.title} [${m.version}]${who}.mp4`.replace(/[\\/:*?"<>|]/g, '_'));
    }
  } catch (e) {
    alert('Ekspor gagal: ' + e.message);
  } finally {
    clearInterval(ticker);
    keepAwake(false);
    banner.hidden = true;
    banner.classList.remove('exporting');
    banner.textContent = '● Merekam — biarkan tab ini tetap terbuka & terlihat sampai selesai';
    btn.classList.remove('on');
    btn.textContent = '⚡ Ekspor';
    $('ctlSeek').disabled = $('ctlRecord').disabled = $('optPlayback').disabled = false;
  }
}

// WcRecorder records in real time like MediaRecorder, but encodes H.264 + AAC with WebCodecs and writes MP4,
// so phones get an MP4 even where MediaRecorder only does WebM. Audio comes from the live mix, so pitch
// stays right with DT/HT. It has the same small interface the game uses: state, pause(), resume(), stop().
class WcRecorder {
  static supported() {
    return exportSupported() && typeof MediaStreamTrackProcessor !== 'undefined';
  }

  constructor(canvas, audioTrack, fps) {
    this.canvas = canvas;
    this.track = audioTrack;
    this.fps = fps;
    this.state = 'inactive';
    this.vchunks = [];
    this.achunks = [];
    this.onstop = null;
  }

  async start() {
    const fps = this.fps;
    const { width: w, height: h } = this.canvas;

    const vcfg = await pickVideoConfig(w, h, fps);
    this.venc = new VideoEncoder({
      output: (chunk, meta) => {
        if (meta && meta.decoderConfig && meta.decoderConfig.description) this.vdesc = new Uint8Array(meta.decoderConfig.description);
        const data = new Uint8Array(chunk.byteLength);
        chunk.copyTo(data);
        this.vchunks.push({ data, key: chunk.type === 'key' });
      },
      error: e => (this.error = e),
    });
    this.venc.configure(vcfg);

    // the audio encoder is configured from the first audio data (its real sample rate and channel count)
    const probe = await pickAudioCodec(48000, 2);
    if (!probe) throw new Error('no supported audio encoder');
    this.audioCodec = probe.codec;

    this.aenc = new AudioEncoder({
      output: (chunk, meta) => {
        if (meta && meta.decoderConfig && meta.decoderConfig.description) this.adesc = new Uint8Array(meta.decoderConfig.description);
        if (!this.frameSamples && chunk.duration) this.frameSamples = Math.round(chunk.duration * this.sampleRate / 1e6);
        const data = new Uint8Array(chunk.byteLength);
        chunk.copyTo(data);
        this.achunks.push({ data });
      },
      error: e => (this.error = e),
    });

    this.reader = new MediaStreamTrackProcessor({ track: this.track }).readable.getReader();

    this.frameIndex = 0;
    this.pausedTotal = 0;
    this.startPerf = performance.now();
    this.state = 'recording';

    this.audioLoop = this.readAudio();
  }

  async readAudio() {
    for (;;) {
      let res;
      try {
        res = await this.reader.read();
      } catch (e) {
        break;
      }

      if (res.done) break;

      const ad = res.value;

      if (!this.sampleRate) {
        this.sampleRate = ad.sampleRate;
        this.channels = Math.min(ad.numberOfChannels, 2);
        const pick = await pickAudioCodec(this.sampleRate, this.channels);
        if (!pick) throw new Error('no supported audio encoder for ' + this.sampleRate + ' Hz');
        this.audioCodec = pick.codec;
        this.aenc.configure(pick.cfg);
      }

      if (this.state === 'recording' && ad.sampleRate === this.sampleRate) {
        if (ad.numberOfChannels === this.channels) {
          this.aenc.encode(ad);
        } else {
          // downmix/upmix to the configured channel count
          const n = ad.numberOfFrames;
          const data = new Float32Array(n * this.channels);
          for (let c = 0; c < this.channels; c++) {
            ad.copyTo(data.subarray(c * n, (c + 1) * n), { planeIndex: Math.min(c, ad.numberOfChannels - 1), format: 'f32-planar' });
          }
          const fixed = new AudioData({ format: 'f32-planar', sampleRate: ad.sampleRate, numberOfFrames: n, numberOfChannels: this.channels, timestamp: ad.timestamp, data });
          this.aenc.encode(fixed);
          fixed.close();
        }
      }

      ad.close();
    }
  }

  // called after every drawn frame: encodes as many frames as are due, at a fixed frame rate
  captureFrame() {
    if (this.state !== 'recording') return;

    const due = Math.floor((performance.now() - this.startPerf - this.pausedTotal) / 1000 * this.fps);
    if (due - this.frameIndex > this.fps) this.frameIndex = due - this.fps; // don't flood after a stall

    while (this.frameIndex <= due) {
      if (this.venc.encodeQueueSize > 30) {
        // encoder can't keep up: repeat the last frame instead of queueing more
        this.frameIndex = due + 1;
        break;
      }

      const f = new VideoFrame(this.canvas, { timestamp: Math.round(this.frameIndex * 1e6 / this.fps), duration: Math.round(1e6 / this.fps) });
      this.venc.encode(f, { keyFrame: this.frameIndex % (this.fps * 2) === 0 });
      f.close();
      this.frameIndex++;
    }
  }

  pause() {
    if (this.state !== 'recording') return;
    this.state = 'paused';
    this.pausedAt = performance.now();
  }

  resume() {
    if (this.state !== 'paused') return;
    this.pausedTotal += performance.now() - this.pausedAt;
    this.state = 'recording';
  }

  async stop() {
    if (this.state === 'inactive') return;
    this.state = 'inactive';

    try {
      await this.reader.cancel();
    } catch (e) {
      // already closed
    }
    await this.audioLoop;

    await this.venc.flush();
    if (this.aenc.state === 'configured') await this.aenc.flush();
    this.venc.close();
    this.aenc.close();

    if (this.error) throw this.error;

    const blob = Mp4.build(
      { width: this.canvas.width, height: this.canvas.height, fps: this.fps, chunks: this.vchunks, description: this.vdesc },
      this.achunks.length ? { codec: this.audioCodec, sampleRate: this.sampleRate, channels: this.channels, bitrate: 192000, frameSamples: this.frameSamples, chunks: this.achunks, description: this.adesc } : null,
    );

    if (this.onstop) this.onstop(blob);
  }
}

function recordSupported() {
  return typeof MediaRecorder !== 'undefined' && !!HTMLCanvasElement.prototype.captureStream && !!pickMime();
}

function pickMime() {
  const candidates = [
    'video/mp4;codecs=avc1.640028,mp4a.40.2',
    'video/mp4;codecs=avc1,mp4a.40.2',
    'video/mp4',
    'video/webm;codecs=vp9,opus',
    'video/webm;codecs=vp8,opus',
    'video/webm',
  ];

  return candidates.find(m => MediaRecorder.isTypeSupported(m)) || '';
}

// ---------- screens ----------

let rafId = 0;

async function startGame(record, startAt) {
  showError('');

  if (!state.selected) return;

  $('btnPlay').disabled = $('btnRecord').disabled = $('btnExport').disabled = true;
  $('loading').hidden = false;
  $('loading').textContent = 'Menyiapkan replay…';

  try {
    const a = call('analyze', state.selected);

    if (game) game.dispose();
    game = new Game(state.selected, a);
    await game.load();
  } catch (e) {
    showError(e.message);
    $('loading').hidden = true;
    refresh();
    return;
  }

  $('loading').hidden = true;
  $('setup').hidden = true;
  $('player').hidden = false;

  game.canvas.width = 1920;
  game.canvas.height = 1080;

  cancelAnimationFrame(rafId);
  const loop = () => {
    if (!game) return;
    game.frame();
    rafId = requestAnimationFrame(loop);
  };
  rafId = requestAnimationFrame(loop);

  if (startAt != null) {
    game.seek(startAt);
    game.frame();
    return;
  }

  if (record === 'export') runFastExport();
  else if (record) game.startRecording();
  else game.play();
}

function toggleSettingsPanel(open) {
  const panel = $('settingsPanel');
  const card = $('settingsCard');

  if (open === undefined) open = panel.hidden;

  if (open) {
    panel.appendChild(card);
    panel.hidden = false;
  } else {
    $('settingsHome').after(card);
    panel.hidden = true;
  }
}

function backToSetup() {
  if (game && game.exporting) {
    exportCancel = true;
    return;
  }

  toggleSettingsPanel(false);
  cancelAnimationFrame(rafId);
  if (game) game.dispose();
  game = null;

  if (document.fullscreenElement) document.exitFullscreen();

  $('player').hidden = true;
  $('setup').hidden = false;
  refresh();
}

function bindPlayer() {
  $('ctlBack').addEventListener('click', backToSetup);

  $('ctlPlay').addEventListener('click', () => {
    if (!game || game.recorder) return;
    game.playing ? game.pause() : game.play();
  });

  const seek = $('ctlSeek');
  seek.addEventListener('input', () => {
    if (!game || game.recorder) return;
    game.seeking = true;
    game.seek(game.startTime + (game.endTime - game.startTime) * seek.value / 1000);
  });
  seek.addEventListener('change', () => {
    if (game) game.seeking = false;
  });

  $('ctlSettings').addEventListener('click', () => toggleSettingsPanel());
  $('ctlExport').addEventListener('click', () => runFastExport());

  $('ctlRecord').addEventListener('click', () => {
    if (!game) return;

    if (game.recorder) {
      game.stopRecording();
    } else if (recordSupported()) {
      game.startRecording();
    } else {
      alert('Browser ini tidak mendukung perekaman canvas. Coba Chrome, Edge, atau Firefox versi terbaru.');
    }
  });

  $('ctlFull').addEventListener('click', () => {
    if (document.fullscreenElement) document.exitFullscreen();
    else {
      $('player').requestFullscreen().then(() => {
        if (screen.orientation && screen.orientation.lock) screen.orientation.lock('landscape').catch(() => {});
      }).catch(() => {});
    }
  });

  document.addEventListener('keydown', e => {
    if (!game || $('player').hidden || game.recorder) return;
    if (e.target.tagName === 'SELECT') return;

    if (e.code === 'Space') {
      e.preventDefault();
      game.playing ? game.pause() : game.play();
    } else if (e.code === 'ArrowRight') {
      game.seek(game.now() + 5000 * game.speed);
    } else if (e.code === 'ArrowLeft') {
      game.seek(game.now() - 5000 * game.speed);
    } else if (e.code === 'Escape' && !$('settingsPanel').hidden) {
      toggleSettingsPanel(false);
    } else if (e.code === 'Escape' && !document.fullscreenElement) {
      backToSetup();
    }
  });

  document.addEventListener('visibilitychange', () => {
    if (game) game.onVisibility();
  });
}

// Loads files given as ?osr=URL&map=URL (repeatable) & optionally t=ms (paused at that time). Used for testing.
async function loadFromQuery() {
  const q = new URLSearchParams(location.search);
  const urls = [...q.getAll('osr'), ...q.getAll('map')];
  if (!urls.length) return;

  const list = [];
  for (const u of urls) {
    const res = await fetch(u);
    if (!res.ok) throw new Error(`${u}: HTTP ${res.status}`);
    const name = decodeURIComponent(u.split('/').pop().split('?')[0]);
    list.push({ name, file: await res.blob() });
  }

  await addFiles(list);

  if (q.has('t')) {
    for (const [k, v] of q) if (k in settings && k !== 'res') settings[k] = typeof DEFAULTS[k] === 'boolean' ? v === '1' : Number(v);
    await startGame(false, Number(q.get('t')));
    document.title = 'ready';
  }
}

async function main() {
  bindSettings();
  bindInputs();
  bindPlayer();

  try {
    await startEngine();
  } catch (e) {
    showError('Engine gagal dimuat: ' + e.message + '. Periksa koneksi lalu pilih file lagi, atau muat ulang halaman.');
    return;
  }

  try {
    await loadFromQuery();
  } catch (e) {
    showError('Gagal memuat: ' + e.message);
  }
}

main();
