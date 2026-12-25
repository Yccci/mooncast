/**
 * Browser-side original-file playback using Mediabunny (MPL-2.0).
 * Architecture inspired by OpenList-Frontend's MediaBunny player.
 * https://github.com/OpenListTeam/OpenList-Frontend
 * No server transcoding; preserve the existing MoonCast media controls.
 */
import { ALL_FORMATS, Input, UrlSource, VideoSampleSink, AudioBufferSink, type VideoSample } from 'mediabunny';

export type DecoderPreference = 'prefer-hardware' | 'no-preference';
export type EnhancedDiagnostics = {
  videoCodec: string;
  audioCodec: string;
  decoderPreference: DecoderPreference;
  width: number;
  height: number;
  duration: number;
};
export type PlayerAudioTrack = { id: number; label: string; codec: string; supported: boolean };
type AudioChunk = { buffer: AudioBuffer; timestamp: number; duration: number };
type Run = {
  video: AsyncIterator<VideoSample>;
  audio: AsyncIterator<AudioChunk> | null;
  frames: VideoSample[];
  sounds: AudioChunk[];
  nodes: Set<AudioBufferSourceNode>;
  videoDone: boolean;
  audioDone: boolean;
  videoBusy: boolean;
  audioBusy: boolean;
  start: number;
  anchor: number;
  audioEnd: number;
  lastFrame: number;
  raf: number;
  lastUpdate: number;
  stalledSince: number;
  clockBusy: boolean;
  waiting: boolean;
};
type Options = {
  preferHardware: boolean;
  audioTrackId?: number;
  onAudioTracks?: (tracks: PlayerAudioTrack[], selected: number) => void;
  onDiagnostics: (info: EnhancedDiagnostics) => void;
  onFailure: (error: Error, phase: string, status?: number) => void;
};
class SourceError extends Error {
  constructor(message: string, public status?: number) { super(message); }
}
let ac3Registration: Promise<void> | undefined;
function registerAc3() {
  return ac3Registration ??= import('@mediabunny/ac3').then(m => { m.registerAc3Decoder(); })
    .catch(error => { ac3Registration = undefined; throw error; });
}
const asError = (error: unknown) => error instanceof Error ? error : new Error(String(error));
function ranges(start: number, end: number): TimeRanges {
  const length = end > start ? 1 : 0;
  const check = (i: number) => { if (i !== 0 || !length) throw new DOMException('Invalid range', 'IndexSizeError'); };
  return { length, start(i) { check(i); return start; }, end(i) { check(i); return end; } };
}
function closeIterator<T>(iterator: AsyncIterator<T> | null) {
  if (iterator?.return) void Promise.resolve(iterator.return()).catch(() => {});
}

export function attachEnhancedPlayer(video: HTMLVideoElement, canvas: HTMLCanvasElement, src: string, options: Options) {
  const ctx = canvas.getContext('2d', { alpha: false });
  if (!ctx) throw new Error('Canvas 2D 不可用');
  const abort = new AbortController();
  let input: Input | undefined;
  let videoSink: VideoSampleSink | undefined;
  let audioSink: AudioBufferSink | undefined;
  let audioContext: AudioContext | undefined;
  let gain: GainNode | undefined;
  let run: Run | undefined;
  let generation = 0;
  let disposed = false, failed = false, ready = false, paused = true, ended = false, seeking = false;
  let position = 0, duration = NaN, origin = 0, width = 0, height = 0;
  let rate = video.playbackRate || 1, volume = video.volume, muted = video.muted;
  let dropped = 0, total = 0, firstFramePending = false;
  let resumeRequested = false;
  let frameLimit = 8;
  let frameTargetSec = 0.35;
  let loadPhase = 'source_fetch';
  let preference: DecoderPreference = 'no-preference';
  const emit = (name: string) => { if (!disposed) video.dispatchEvent(new Event(name)); };
  const isRun = (r: Run) => !disposed && !failed && run === r;
  const now = () => {
    if (!run || paused || seeking || !audioContext || !Number.isFinite(run.anchor)) return position;
    return Math.min(duration, Math.max(0, run.start + Math.max(0, audioContext.currentTime - run.anchor) * rate));
  };
  const stopRun = () => {
    const r = run;
    run = undefined;
    if (!r) return;
    cancelAnimationFrame(r.raf);
    for (const frame of r.frames) frame.close();
    r.frames.length = 0;
    for (const node of r.nodes) { try { node.stop(); } catch {} node.disconnect(); }
    r.nodes.clear();
    closeIterator(r.video);
    closeIterator(r.audio);
  };
  const fail = (error: unknown, phase: string) => {
    if (disposed || failed) return;
    position = now();
    failed = true; paused = true; generation++;
    stopRun();
    abort.abort();
    input?.dispose(); input = undefined;
    void audioContext?.close().catch(() => {});
    emit('pause');
    options.onFailure(asError(error), phase, error instanceof SourceError ? error.status : undefined);
  };
  const draw = (sample: VideoSample) => {
    try { sample.draw(ctx, 0, 0, width, height); total++; } finally { sample.close(); }
  };
  const fillVideo = async (r: Run) => {
    if (!isRun(r) || r.videoBusy || r.videoDone) return;
    r.videoBusy = true;
    try {
      while (isRun(r) && r.frames.length < frameLimit && !r.videoDone) {
        const first = r.frames[0], last = r.frames[r.frames.length - 1];
        if (first && last && last.timestamp + last.duration - first.timestamp >= frameTargetSec * Math.max(1, rate)) break;
        const result = await r.video.next();
        if (result.done) { r.videoDone = true; break; }
        if (!isRun(r)) { result.value.close(); break; }
        r.frames.push(result.value);
      }
    } catch (error) { if (isRun(r)) fail(error, 'video_decode'); }
    finally { r.videoBusy = false; }
  };
  const fillAudio = async (r: Run) => {
    if (!isRun(r) || !r.audio || r.audioBusy || r.audioDone) return;
    r.audioBusy = true;
    try {
      while (isRun(r) && !r.audioDone && r.sounds.length < 96) {
        const first = r.sounds[0], last = r.sounds[r.sounds.length - 1];
        if (first && last && last.timestamp + last.duration - first.timestamp > 1.2 * rate) break;
        const result = await r.audio.next();
        if (!isRun(r)) break;
        if (result.done) { r.audioDone = true; break; }
        r.sounds.push(result.value);
      }
    } catch (error) { if (isRun(r)) fail(error, 'audio_decode'); }
    finally { r.audioBusy = false; }
  };
  const scheduleAudio = (r: Run, t: number) => {
    if (!audioContext || !gain) return;
    while (r.sounds.length && r.sounds[0].timestamp - origin <= t + 1.5 * rate) {
      const chunk = r.sounds.shift()!;
      const at = r.anchor + (chunk.timestamp - origin - r.start) / rate;
      const offset = Math.max(0, (audioContext.currentTime - at) * rate, (r.start + origin - chunk.timestamp));
      if (offset >= chunk.buffer.duration) continue;
      const node = audioContext.createBufferSource();
      node.buffer = chunk.buffer; node.playbackRate.value = rate; node.connect(gain);
      const when = Math.max(at + offset / rate, audioContext.currentTime);
      node.start(when, offset);
      r.audioEnd = Math.max(r.audioEnd, when + (chunk.buffer.duration - offset) / rate);
      r.nodes.add(node);
      node.onended = () => { r.nodes.delete(node); node.disconnect(); };
    }
  };
  const tick = (r: Run) => {
    if (!isRun(r) || paused || !audioContext) return;
    try {
      const t = now();
      scheduleAudio(r, t);
      let sample: VideoSample | undefined;
      while (r.frames.length && r.frames[0].timestamp - origin <= t + 0.015) {
        if (sample) { sample.close(); dropped++; }
        sample = r.frames.shift();
      }
      if (sample) { r.lastFrame = sample.timestamp - origin; draw(sample); }
      void fillVideo(r); void fillAudio(r);
      const videoStarved = !r.videoDone && !r.frames.length && t - r.lastFrame > 0.22;
      const audioStarved = !!r.audio && !r.audioDone && r.audioEnd < audioContext.currentTime + 0.025 && !r.sounds.length;
      if ((videoStarved || audioStarved) && !r.waiting && !r.clockBusy) {
        r.waiting = true; r.clockBusy = true; r.stalledSince = performance.now();
        emit('waiting');
        void audioContext.suspend().catch(error => { if (isRun(r)) fail(error, 'audio_clock'); })
          .finally(() => { r.clockBusy = false; });
      } else if (r.waiting && !r.clockBusy && (r.frames.length || r.videoDone)
          && (!r.audio || r.audioDone || r.audioEnd > audioContext.currentTime + 0.1 || r.sounds.length)) {
        r.clockBusy = true;
        void audioContext.resume().then(() => {
          if (isRun(r)) { r.waiting = false; emit('playing'); }
        }).catch(error => { if (isRun(r)) fail(error, 'audio_clock'); })
          .finally(() => { r.clockBusy = false; });
      }
      if (r.waiting && performance.now() - r.stalledSince > 20000) {
        fail(new Error('增强解码缓冲超时'), 'buffering'); return;
      }
      if (performance.now() - r.lastUpdate > 200) { r.lastUpdate = performance.now(); emit('timeupdate'); }
      if (t >= duration - 0.015 || (r.videoDone && !r.frames.length && r.audioDone && !r.sounds.length
          && t >= r.lastFrame && audioContext.currentTime >= r.audioEnd && duration - t < 0.5)) {
        position = duration; paused = true; ended = true; stopRun();
        emit('timeupdate'); emit('pause'); emit('ended'); return;
      }
      r.raf = requestAnimationFrame(() => tick(r));
    } catch (error) { fail(error, 'render'); }
  };
  const updateGain = () => { if (gain) gain.gain.value = muted ? 0 : volume; };
  const ensureAudio = () => {
    if (!audioContext) {
      audioContext = new AudioContext();
      gain = audioContext.createGain(); gain.connect(audioContext.destination); updateGain();
    }
    return audioContext;
  };
  const play = async () => {
    if (disposed || failed) return;
    resumeRequested = true;
    if (!ready || !videoSink || !paused) return;
    const local = ++generation;
    const ac = ensureAudio();
    // May wait for a user gesture under autoplay policy; do not treat that as a codec error.
    try { await ac.resume(); } catch { return; }
    if (disposed || failed || local !== generation || !resumeRequested || !paused) return;
    if (ended) position = 0;
    ended = false;
    stopRun();
    const r: Run = {
      video: videoSink.samples(position + origin), audio: audioSink?.buffers(position + origin) ?? null,
      frames: [], sounds: [], nodes: new Set(), videoDone: false, audioDone: !audioSink,
      videoBusy: false, audioBusy: false, start: position, anchor: Infinity, audioEnd: 0,
      lastFrame: position, raf: 0, lastUpdate: 0, stalledSince: 0, clockBusy: false, waiting: false,
    };
    run = r; paused = false; seeking = false; emit('play'); emit('waiting');
    const timeout = window.setTimeout(() => { if (isRun(r) && !Number.isFinite(r.anchor)) fail(new Error('增强解码首帧缓冲超时'), 'buffering'); }, 20000);
    try {
      await Promise.all([fillVideo(r), fillAudio(r)]);
      if (!isRun(r) || paused) return;
      if (!r.frames.length) throw new Error('没有可解码的视频帧');
      if (r.audio && !r.sounds.length && r.audioDone && position < duration - 1) {
        throw new Error('没有可解码的音频数据');
      }
      r.anchor = ac.currentTime + 0.08;
      r.audioEnd = r.anchor;
      scheduleAudio(r, r.start);
      emit('playing');
      tick(r);
    } catch (error) { if (isRun(r)) fail(error, 'first_frames'); }
    finally { window.clearTimeout(timeout); }
  };
  const pause = () => {
    resumeRequested = false; generation++;
    if (paused) return;
    position = now(); paused = true; seeking = false; stopRun(); emit('pause');
  };
  const seek = (value: number) => {
    if (!Number.isFinite(value)) return;
    const resume = resumeRequested || !paused;
    pause(); ended = false;
    position = Math.max(0, Math.min(Number.isFinite(duration) ? Math.max(0, duration - 0.001) : value, value));
    if (!ready || !videoSink) { resumeRequested = resume; return; }
    seeking = true; emit('seeking'); emit('timeupdate');
    const local = ++generation;
    if (resume) {
      seeking = false; emit('seeked'); void play();
    } else {
      void videoSink.getSample(position + origin).then(sample => {
        if (disposed || failed || local !== generation) { sample?.close(); return; }
        if (sample) draw(sample);
        seeking = false; emit('seeked'); emit('timeupdate');
      }).catch(error => { if (local === generation) fail(error, 'seek'); });
    }
  };
  const props: PropertyDescriptorMap = {
    play: { value: play }, pause: { value: pause },
    currentTime: { get: now, set: seek }, duration: { get: () => duration },
    videoWidth: { get: () => width }, videoHeight: { get: () => height },
    paused: { get: () => paused }, ended: { get: () => ended }, seeking: { get: () => seeking },
    readyState: { get: () => ready ? (run?.waiting ? 2 : 4) : 0 },
    networkState: { get: () => failed ? 3 : ready ? 1 : 2 },
    currentSrc: { get: () => src },
    volume: { get: () => volume, set: (n: number) => { volume = Math.max(0, Math.min(1, n)); updateGain(); } },
    muted: { get: () => muted, set: (b: boolean) => { muted = b; updateGain(); } },
    playbackRate: { get: () => rate, set: (n: number) => {
      if (!Number.isFinite(n) || n <= 0 || n === rate) return;
      const t = now(), resume = !paused || resumeRequested;
      pause(); rate = n; position = t; if (resume) void play();
    } },
    buffered: { get: () => {
      const t = now(); if (!run) return ranges(0, 0);
      const last = run.frames[run.frames.length - 1];
      const vEnd = last ? last.timestamp - origin + last.duration : t;
      const aEnd = run.audio && audioContext ? run.start + (run.audioEnd - run.anchor) * rate : vEnd;
      return ranges(t, Math.min(duration, vEnd, Math.max(t, aEnd)));
    } },
    seekable: { get: () => ranges(0, Number.isFinite(duration) ? duration : 0) },
    getVideoPlaybackQuality: { value: () => ({ creationTime: performance.now(), totalVideoFrames: total + dropped, droppedVideoFrames: dropped, corruptedVideoFrames: 0 }) },
  };
  for (const descriptor of Object.values(props)) descriptor.configurable = true;
  const originals = new Map<string, PropertyDescriptor | undefined>();
  for (const key of Object.keys(props)) originals.set(key, Object.getOwnPropertyDescriptor(video, key));
  Object.defineProperties(video, props);

  const load = async () => {
    const timer = window.setTimeout(() => fail(new Error('原画取流或媒体解析超时'), 'source_timeout'), 30000);
    try {
      // Validate the signed source without downloading the whole file. Keep HTTP failures distinct from codecs.
      loadPhase = 'source_fetch';
      const response = await fetch(src, { headers: { Range: 'bytes=0-0' }, credentials: 'same-origin', signal: abort.signal });
      const contentType = response.headers.get('content-type') || '';
      const range = response.headers.get('content-range') || '';
      void response.body?.cancel().catch(() => {});
      if (disposed || failed) return;
      if (!response.ok) throw new SourceError('原画 HTTP ' + response.status, response.status);
      if (response.status !== 206 || !/^bytes\s+0-0\/\d+$/i.test(range)) throw new SourceError('原画未返回有效的 Range 206 响应', response.status);
      if (/text\/html|application\/json/i.test(contentType)) throw new SourceError('原画接口返回非视频内容', response.status);
      loadPhase = 'demux';
      input = new Input({ formats: ALL_FORMATS, source: new UrlSource(new URL(src, window.location.href), { requestInit: { credentials: 'same-origin' }, maxCacheSize: 32 * 1024 * 1024 }) });
      const vt = await input.getPrimaryVideoTrack();
      if (!vt) throw new Error('媒体文件未包含视频轨道');
      const primaryAudio = await input.getPrimaryAudioTrack();
      const audioTracks = await input.getAudioTracks();
      const at = options.audioTrackId === undefined ? primaryAudio : audioTracks.find(t => t.id === options.audioTrackId) || primaryAudio;
      loadPhase = 'video_config';
      const config = await vt.getDecoderConfig();
      if (!config) throw new Error('无法识别视频解码配置');
      const codec = config.codec;
      if (options.preferHardware) {
        try { if ((await VideoDecoder.isConfigSupported({ ...config, hardwareAcceleration: 'prefer-hardware' })).supported) preference = 'prefer-hardware'; } catch {}
      }
      if (!(await VideoDecoder.isConfigSupported({ ...config, hardwareAcceleration: preference })).supported) throw new Error('WebCodecs 不支持视频编码 ' + codec);
      loadPhase = 'audio_config';
      const tracks: PlayerAudioTrack[] = [];
      for (const track of audioTracks) {
        const codec = await track.getCodecParameterString() || await track.getCodec() || 'unknown';
        let supported = false;
        try {
          if (/^(ac-3|ec-3|ac3|eac3)$/i.test(codec)) await registerAc3();
          supported = await track.canDecode();
        } catch {}
        tracks.push({ id: track.id, label: [track.languageCode, codec].filter(Boolean).join(' · ') || '音轨 ' + track.id, codec, supported });
      }
      options.onAudioTracks?.(tracks, at?.id ?? -1);
      const audioCodec = at ? (await at.getCodecParameterString() || await at.getCodec() || 'unknown') : 'none';
      if (at) {
        if (/^(ac-3|ec-3|ac3|eac3)$/i.test(audioCodec)) await registerAc3();
        if (!(await at.canDecode())) throw new Error('浏览器无法解码音频 ' + audioCodec);
        audioSink = new AudioBufferSink(at);
      }
      const firstVideo = await vt.getFirstTimestamp();
      const firstAudio = at ? await at.getFirstTimestamp() : firstVideo;
      origin = Math.min(firstVideo, firstAudio);
      duration = (await input.computeDuration()) - origin;
      width = await vt.getDisplayWidth(); height = await vt.getDisplayHeight();
      // Conservative decoded-frame memory estimate (RGBA-equivalent). Higher frame rates get more frames where memory permits.
      frameLimit = Math.max(3, Math.min(36, Math.floor(96 * 1024 * 1024 / Math.max(1, width * height * 4))));
      frameTargetSec = width * height >= 3840 * 2160 ? 0.25 : 0.45;
      if (disposed || failed) return;
      if (!(Number.isFinite(duration) && duration > 0 && width > 0 && height > 0)) throw new Error('媒体时长或尺寸无效');
      canvas.width = width; canvas.height = height;
      videoSink = new VideoSampleSink(vt, { hardwareAcceleration: preference });
      firstFramePending = true;
      let first: VideoSample | null = null;
      try { first = await videoSink.getSample(firstVideo); }
      catch (error) { if (preference !== 'prefer-hardware') throw error; }
      if (!first && preference === 'prefer-hardware' && !disposed && !failed) {
        preference = 'no-preference';
        if (!(await VideoDecoder.isConfigSupported({ ...config, hardwareAcceleration: preference })).supported) {
          throw new Error('硬件优先首帧失败且默认解码配置不受支持：' + codec);
        }
        videoSink = new VideoSampleSink(vt, { hardwareAcceleration: preference });
        first = await videoSink.getSample(firstVideo);
      }
      firstFramePending = false;
      if (disposed || failed) { first?.close(); return; }
      if (!first) throw new Error('增强解码未能输出首帧');
      draw(first);
      ready = true;
      resumeRequested = true;
      options.onDiagnostics({ videoCodec: codec, audioCodec, decoderPreference: preference, width, height, duration });
      emit('loadedmetadata'); emit('loadeddata'); emit('canplay'); emit('timeupdate');
      // Existing controls receive native-like events from this adapter.
      if (!seeking && resumeRequested) void play();
    } catch (error) {
      if (!disposed) fail(error, error instanceof SourceError ? 'source_http' : firstFramePending ? 'first_frame' : loadPhase === 'source_fetch' ? 'source_network_or_cors' : loadPhase);
    } finally { window.clearTimeout(timer); }
  };
  // A Canvas renderer cannot follow the native background-video lifecycle.
  const onVisibility = () => { if (document.hidden && !paused) pause(); };
  document.addEventListener('visibilitychange', onVisibility);
  void load();
  return () => {
    if (disposed) return;
    const savedVolume = volume, savedMuted = muted, savedRate = rate;
    disposed = true; generation++; resumeRequested = false;
    document.removeEventListener('visibilitychange', onVisibility);
    abort.abort(); stopRun(); input?.dispose(); void audioContext?.close().catch(() => {});
    for (const [key, descriptor] of originals) {
      if (descriptor) Object.defineProperty(video, key, descriptor);
      else Reflect.deleteProperty(video, key);
    }
    video.volume = savedVolume; video.muted = savedMuted; video.playbackRate = savedRate;
    ctx.clearRect(0, 0, canvas.width, canvas.height);
  };
}
