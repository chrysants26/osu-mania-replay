'use strict';

// Minimal MP4 (ISO BMFF) muxer for one H.264 video track and one AAC audio track,
// fed with chunks from WebCodecs. The moov box is written before mdat ("faststart")
// so phones and browsers can start playing right away.

const Mp4 = (() => {
  const enc = new TextEncoder();

  function concat(parts) {
    let len = 0;
    for (const p of parts) len += p.length;
    const out = new Uint8Array(len);
    let off = 0;
    for (const p of parts) {
      out.set(p, off);
      off += p.length;
    }
    return out;
  }

  function u8(...v) {
    return Uint8Array.from(v);
  }

  function u16(v) {
    return u8((v >>> 8) & 255, v & 255);
  }

  function u32(v) {
    const b = new Uint8Array(4);
    new DataView(b.buffer).setUint32(0, v >>> 0);
    return b;
  }

  function u32s(arr) {
    const b = new Uint8Array(arr.length * 4);
    const dv = new DataView(b.buffer);
    for (let i = 0; i < arr.length; i++) dv.setUint32(i * 4, arr[i] >>> 0);
    return b;
  }

  function str(s) {
    return enc.encode(s);
  }

  function box(type, ...parts) {
    const body = concat(parts);
    return concat([u32(body.length + 8), str(type), body]);
  }

  function fullbox(type, version, flags, ...parts) {
    return box(type, u8(version, (flags >> 16) & 255, (flags >> 8) & 255, flags & 255), ...parts);
  }

  const MATRIX = u32s([0x00010000, 0, 0, 0, 0x00010000, 0, 0, 0, 0x40000000]);

  function mvhd(durationMs) {
    return fullbox('mvhd', 0, 0,
      u32(0), u32(0), u32(1000), u32(durationMs),
      u32(0x00010000), u16(0x0100), u16(0), u32(0), u32(0),
      MATRIX, u32s([0, 0, 0, 0, 0, 0]), u32(3));
  }

  function tkhd(id, durationMs, width, height, isAudio) {
    return fullbox('tkhd', 0, 3,
      u32(0), u32(0), u32(id), u32(0), u32(durationMs), u32(0), u32(0),
      u16(0), u16(isAudio ? 1 : 0), u16(isAudio ? 0x0100 : 0), u16(0),
      MATRIX, u32(width * 65536), u32(height * 65536));
  }

  function mdhd(timescale, duration) {
    return fullbox('mdhd', 0, 0, u32(0), u32(0), u32(timescale), u32(duration), u16(0x55c4), u16(0));
  }

  function hdlr(type, name) {
    return fullbox('hdlr', 0, 0, u32(0), str(type), u32(0), u32(0), u32(0), str(name + '\0'));
  }

  function dinf() {
    return box('dinf', fullbox('dref', 0, 0, u32(1), fullbox('url ', 0, 1)));
  }

  function stbl(sampleEntry, sampleCount, delta, sizes, offsets, keyFrames) {
    const parts = [
      fullbox('stsd', 0, 0, u32(1), sampleEntry),
      fullbox('stts', 0, 0, u32(1), u32(sampleCount), u32(delta)),
    ];

    if (keyFrames) parts.push(fullbox('stss', 0, 0, u32(keyFrames.length), u32s(keyFrames)));

    parts.push(
      fullbox('stsc', 0, 0, u32(1), u32(1), u32(1), u32(1)),
      fullbox('stsz', 0, 0, u32(0), u32(sizes.length), u32s(sizes)),
      fullbox('stco', 0, 0, u32(offsets.length), u32s(offsets)),
    );

    return box('stbl', ...parts);
  }

  function avc1(width, height, avcC) {
    return box('avc1',
      new Uint8Array(6), u16(1), u16(0), u16(0), u32(0), u32(0), u32(0),
      u16(width), u16(height), u32(0x00480000), u32(0x00480000), u32(0), u16(1),
      new Uint8Array(32), u16(0x0018), u16(0xffff),
      box('avcC', avcC));
  }

  function descriptor(tag, payload) {
    const n = payload.length;
    return concat([u8(tag, 0x80 | ((n >> 21) & 127), 0x80 | ((n >> 14) & 127), 0x80 | ((n >> 7) & 127), n & 127), payload]);
  }

  function mp4a(sampleRate, channels, asc, bitrate) {
    const dcd = descriptor(4, concat([u8(0x40, 0x15, 0, 0, 0), u32(bitrate), u32(bitrate), descriptor(5, asc)]));
    const es = descriptor(3, concat([u16(2), u8(0), dcd, descriptor(6, u8(2))]));

    return box('mp4a',
      new Uint8Array(6), u16(1), u32(0), u32(0),
      u16(channels), u16(16), u16(0), u16(0), u32(sampleRate * 65536),
      fullbox('esds', 0, 0, es));
  }

  // Opus in ISO BMFF: 'Opus' sample entry with a dOps box (big-endian, unlike OpusHead)
  function opus(sampleRate, channels, opusHead) {
    let preSkip = 312;
    if (opusHead && opusHead.length >= 12) preSkip = opusHead[10] | (opusHead[11] << 8);

    const dOps = box('dOps', u8(0, channels), u16(preSkip), u32(sampleRate), u16(0), u8(0));

    return box('Opus',
      new Uint8Array(6), u16(1), u32(0), u32(0),
      u16(channels), u16(16), u16(0), u16(0), u32(sampleRate * 65536),
      dOps);
  }

  // AudioSpecificConfig for AAC-LC when the encoder doesn't give one
  function defaultAsc(sampleRate, channels) {
    const rates = [96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350];
    const fi = Math.max(0, rates.indexOf(sampleRate));
    return u8((2 << 3) | (fi >> 1), ((fi & 1) << 7) | (channels << 3));
  }

  /**
   * video: { width, height, fps, chunks: [{ data: Uint8Array, key: bool }], description: Uint8Array (avcC) }
   * audio: { codec: 'aac' | 'opus', sampleRate, channels, bitrate, frameSamples, chunks: [{ data }], description?: Uint8Array } or null
   * returns a Blob (video/mp4)
   */
  function build(video, audio) {
    const vTimescale = 90000;
    const vDelta = Math.round(vTimescale / video.fps);
    const vCount = video.chunks.length;
    const durationMs = Math.round(vCount * 1000 / video.fps);

    const vSizes = video.chunks.map(c => c.data.length);
    const keys = [];
    video.chunks.forEach((c, i) => c.key && keys.push(i + 1));

    const aSizes = audio ? audio.chunks.map(c => c.data.length) : [];
    const isOpus = audio && audio.codec === 'opus';
    const frameSamples = audio ? (audio.frameSamples || (isOpus ? 960 : 1024)) : 0;
    const asc = audio && !isOpus ? (audio.description && audio.description.length ? audio.description : defaultAsc(audio.sampleRate, audio.channels)) : null;

    const makeMoov = (vOffsets, aOffsets) => {
      const tracks = [
        box('trak',
          tkhd(1, durationMs, video.width, video.height, false),
          box('mdia',
            mdhd(vTimescale, vCount * vDelta),
            hdlr('vide', 'VideoHandler'),
            box('minf',
              fullbox('vmhd', 0, 1, u16(0), u16(0), u16(0), u16(0)),
              dinf(),
              stbl(avc1(video.width, video.height, video.description), vCount, vDelta, vSizes, vOffsets, keys)))),
      ];

      if (audio) {
        const aCount = audio.chunks.length;
        tracks.push(box('trak',
          tkhd(2, Math.round(aCount * frameSamples * 1000 / audio.sampleRate), 0, 0, true),
          box('mdia',
            mdhd(audio.sampleRate, aCount * frameSamples),
            hdlr('soun', 'SoundHandler'),
            box('minf',
              fullbox('smhd', 0, 0, u16(0), u16(0)),
              dinf(),
              stbl(isOpus ? opus(audio.sampleRate, audio.channels, audio.description) : mp4a(audio.sampleRate, audio.channels, asc, audio.bitrate), aCount, frameSamples, aSizes, aOffsets, null)))));
      }

      return box('moov', mvhd(durationMs), ...tracks);
    };

    const ftyp = box('ftyp', str('isom'), u32(512), str(audio && audio.codec === 'opus' ? 'isomiso2avc1mp41Opus' : 'isomiso2avc1mp41'));

    // first pass with placeholder offsets to learn the moov size (it doesn't change)
    const moovSize = makeMoov(new Array(vCount).fill(0), new Array(aSizes.length).fill(0)).length;

    let off = ftyp.length + moovSize + 8;
    const vOffsets = vSizes.map(s => {
      const o = off;
      off += s;
      return o;
    });
    const aOffsets = aSizes.map(s => {
      const o = off;
      off += s;
      return o;
    });

    const mdatSize = off - (ftyp.length + moovSize);
    if (mdatSize > 0xffffffff) throw new Error('Video terlalu besar (>4 GB). Turunkan resolusi atau kualitas.');

    const moov = makeMoov(vOffsets, aOffsets);

    const parts = [ftyp, moov, concat([u32(mdatSize), str('mdat')])];
    for (const c of video.chunks) parts.push(c.data);
    if (audio) for (const c of audio.chunks) parts.push(c.data);

    return new Blob(parts, { type: 'video/mp4' });
  }

  return { build };
})();
