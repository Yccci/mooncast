// Run from web/: node --test tests/playbackCapabilities.test.cjs
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('typescript');

const source = fs.readFileSync(path.join(__dirname, '../src/utils/playbackCapabilities.ts'), 'utf8');
const output = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  reportDiagnostics: true,
});
assert.equal(output.diagnostics?.filter(d => d.category === ts.DiagnosticCategory.Error).length, 0);
const exportsObject = {};
let decodingCalls = 0;
let lastConfig;
const browser = {
  MediaSource: { isTypeSupported: mime => mime.includes('avc1') },
  fetch: () => {},
  navigator: { mediaCapabilities: { decodingInfo: async config => {
    decodingCalls++;
    lastConfig = config;
    return { supported: true, smooth: true, powerEfficient: false };
  } } },
  exports: exportsObject,
};
vm.runInNewContext(output.outputText, browser);
const { orderedQualities, initialQuality, nextQuality, isHlsStream, supportsMseCodec, probeVideoCodec } = exportsObject;
const q = (resolution, width, height, format = 'mp4') => ({ resolution, width, height, format, url: 'https://example.invalid/stream', label: resolution });
const play = {
  transcodes: [q('super', 1920, 1080), q('low', 640, 360), q('4k', 3840, 2160, 'hls'), q('high', 1280, 720)],
  recommended_mode: 'transcode', recommended_resolution: 'super',
};
test('highest authorized quality is tried first without mutating the server list', () => {
  assert.equal(initialQuality(play), '4k');
  assert.equal(orderedQualities(play).map(x => x.resolution).join(','), '4k,super,high,low');
  assert.equal(play.transcodes[0].resolution, 'super');
});
test('all quality levels are attempted only once; failure terminates', () => {
  const failed = new Set(['4k']);
  assert.equal(nextQuality(play, '4k', failed), 'super');
  failed.add('super');
  assert.equal(nextQuality(play, 'super', failed), 'high');
  failed.add('high');
  assert.equal(nextQuality(play, 'high', failed), 'low');
  failed.add('low');
  assert.equal(nextQuality(play, 'low', failed), undefined);
});
test('original is only offered when the server provides it', () => {
  const original = { ...play, original: { stream_302_url: '/original' } };
  const failed = new Set(play.transcodes.map(x => x.resolution));
  assert.equal(nextQuality(original, 'low', failed), 'original');
  assert.equal(nextQuality(original, 'original', failed), undefined);
  assert.equal(initialQuality({ ...original, recommended_mode: 'original' }), 'original');
});
test('HLS detection recognizes explicit manifest URL, format and query strings', () => {
  assert.equal(isHlsStream(q('4k', 3840, 2160, 'HLS')), true);
  assert.equal(isHlsStream({ ...q('4k', 3840, 2160), m3u8_url: '/manifest' }), true);
  assert.equal(isHlsStream({ ...q('4k', 3840, 2160), url: 'https://example.invalid/master.m3u8?x=1' }), true);
  assert.equal(isHlsStream(q('super', 1920, 1080)), false);
});
test('MediaCapabilities needs real complete metadata and reports efficiency separately', async () => {
  const video = { canPlayType: mime => mime.includes('avc1') ? 'probably' : '' };
  assert.equal(supportsMseCodec('avc1.640028'), true);
  assert.equal(supportsMseCodec('hvc1.2.4.L153.B0'), false);
  const unknown = await probeVideoCodec(video, 'avc1.640028', 1920, 1080, 0, 30, 'mse');
  assert.equal(unknown.supported, null);
  assert.equal(decodingCalls, 0);
  const known = await probeVideoCodec(video, 'avc1.640028', 1920, 1080, 5000000, 30, 'mse');
  assert.equal(decodingCalls, 1);
  assert.equal(lastConfig.type, 'media-source');
  assert.equal(lastConfig.video.framerate, 30);
  assert.equal(known.supported, true);
  assert.equal(known.powerEfficient, false);
});


test('MKV original remains available and engine choice uses actual capability hints', () => {
  const { chooseFileRoute } = exportsObject;
  const original = { ...play, recommended_mode: 'original', original: { web_playable: false, stream_302_url: '/original' } };
  assert.equal(initialQuality(original), 'original');
  assert.equal(chooseFileRoute('auto', 'mkv', '', true, false), 'mediabunny');
  assert.equal(chooseFileRoute('auto', 'mkv', 'maybe', true, false), 'direct');
  assert.equal(chooseFileRoute('native', 'mkv', '', true, false), 'direct');
  assert.equal(chooseFileRoute('enhanced', 'mp4', 'probably', true, true), 'mediabunny');
  assert.equal(chooseFileRoute('enhanced', 'mkv', '', false, false), 'direct');
  assert.equal(nextQuality(original, 'low', new Set(play.transcodes.map(x => x.resolution))), 'original');
});

test('experimental remux is explicit and does not replace existing automatic routing', () => {
  const { chooseFileRoute, remuxAvailable } = exportsObject;
  assert.equal(remuxAvailable(), true);
  assert.equal(chooseFileRoute('remux', 'mkv', '', false), 'remux');
  assert.equal(chooseFileRoute('auto', 'mkv', '', true), 'mediabunny');
});


test('browser codec samples return independent structured support flags', () => {
  const { browserCodecSamples } = exportsObject;
  const samples = browserCodecSamples({ canPlayType: mime => mime.includes('hvc1') ? 'maybe' : '' });
  assert.equal(samples.map(s => s.name).join(','), 'AVC,HEVC,AV1,VP9');
  assert.equal(samples.map(s => String(s.supported)).join(','), 'true,true,false,false');
});
