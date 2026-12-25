/**
 * Experimental client-side packet remux. No decoding/encoding or server relay.
 * The bounded MSE window supports local seeks; seeks outside that window
 * deliberately fall back to the random-access enhanced engine.
 */
import { ALL_FORMATS, Input, UrlSource, Output, NullTarget, Mp4OutputFormat,
  EncodedPacketSink, EncodedVideoPacketSource, EncodedAudioPacketSource } from 'mediabunny';
import type { PlayerAudioTrack } from './enhancedPlayer';

type Options = {
  audioTrackId?: number;
  onTracks: (tracks: PlayerAudioTrack[], selected: number) => void;
  onFailure: (error: Error) => void;
};
const asError = (e: unknown) => e instanceof Error ? e : new Error(String(e));

export function attachRemuxPlayer(video: HTMLVideoElement, src: string, options: Options): () => void {
  if (!src || typeof MediaSource === 'undefined') throw new Error('MSE 转封装不可用');
  const ms = new MediaSource();
  const objectUrl = URL.createObjectURL(ms);
  const input = new Input({ formats: ALL_FORMATS, source: new UrlSource(new URL(src, location.href), {
    requestInit: { credentials: 'same-origin' }, maxCacheSize: 32 * 1024 * 1024,
  }) });
  let output: Output | undefined;
  let sb: SourceBuffer | undefined;
  let closed = false, failed = false, finished = false, started = false;
  let queuedBytes = 0;
  let pending: Promise<void> = Promise.resolve();
  const abort = new AbortController();
  const alive = () => !closed && !failed;
  const fail = (e: unknown) => {
    if (!alive()) return;
    failed = true; abort.abort(); input.dispose();
    if (output) void output.cancel().catch(() => {});
    options.onFailure(asError(e));
  };
  const sleep = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms));
  function waitEvent(target: EventTarget, name: string): Promise<void> {
    return new Promise((resolve, reject) => {
      if (abort.signal.aborted) { reject(new Error('转封装已取消')); return; }
      const clean = () => { target.removeEventListener(name, ok); target.removeEventListener('error', bad); abort.signal.removeEventListener('abort', bad); };
      const ok = () => { clean(); resolve(); };
      const bad = () => { clean(); reject(new Error('MSE ' + name + ' 失败或取消')); };
      target.addEventListener(name, ok, { once: true });
      target.addEventListener('error', bad, { once: true });
      abort.signal.addEventListener('abort', bad, { once: true });
    });
  }
  function enqueue(data: Uint8Array) {
    if (!alive()) return;
    const bytes = new Uint8Array(data);
    queuedBytes += bytes.byteLength;
    pending = pending.then(async () => {
      if (!alive() || !sb) return;
      if (sb.updating) await waitEvent(sb, 'updateend');
      // Release older media before appending more; all mutation is serialized.
      const old = video.currentTime - 20;
      if (old > 0 && sb.buffered.length && sb.buffered.start(0) < old - 2) {
        sb.remove(0, old);
        await waitEvent(sb, 'updateend');
      }
      if (!alive()) return;
      sb.appendBuffer(bytes);
      await waitEvent(sb, 'updateend');
      if (!started && sb.buffered.length) {
        started = true;
        void video.play().catch(() => {});
      }
    }).catch(fail).finally(() => { queuedBytes -= bytes.byteLength; });
  }
  const throttle = async () => {
    while (alive()) {
      const b = sb?.buffered;
      const end = b && b.length ? b.end(b.length - 1) : 0;
      if (queuedBytes < 24 * 1024 * 1024 && end - video.currentTime < 25) return;
      await sleep(150);
    }
    throw new Error('转封装已取消');
  };
  const onSeeking = () => {
    if (!alive()) return;
    const time = video.currentTime;
    if (!started && time < 0.25) return;
    const b = video.buffered;
    for (let i = 0; i < b.length; i++) if (time >= b.start(i) - 0.15 && time <= b.end(i) + 0.25) return;
    fail(new Error('目标时间不在转封装缓冲区，切换随机访问引擎'));
  };
  const onError = () => fail(new Error(video.error?.message || 'MSE 原生解码失败'));
  const timer = window.setTimeout(() => { if (!started) fail(new Error('转封装起播超时')); }, 35000);
  video.addEventListener('seeking', onSeeking);
  video.addEventListener('error', onError);
  const open = waitEvent(ms, 'sourceopen');
  video.src = objectUrl;
  void (async () => {
    try {
      await open;
      const vt = await input.getPrimaryVideoTrack();
      if (!vt) throw new Error('未找到视频轨道');
      const vc = await vt.getCodec(), vconfig = await vt.getDecoderConfig();
      if (!vc || !vconfig) throw new Error('视频编码无法转封装');
      const ats = await input.getAudioTracks();
      const primary = await input.getPrimaryAudioTrack();
      const tracks = await Promise.all(ats.map(async t => {
        const codec = await t.getCodecParameterString() || '';
        const supported = !!codec && MediaSource.isTypeSupported('video/mp4; codecs="' + vconfig.codec + ',' + codec + '"');
        return { id: t.id, label: [t.languageCode, codec].filter(Boolean).join(' · ') || '音轨 ' + t.id, codec, supported };
      }));
      const at = ats.find(t => t.id === options.audioTrackId) || primary;
      const ac = at ? await at.getCodec() : null;
      const aconfig = at ? await at.getDecoderConfig() : null;
      const mime = 'video/mp4; codecs="' + [vconfig.codec, aconfig?.codec].filter(Boolean).join(',') + '"';
      if ((at && (!ac || !aconfig)) || !MediaSource.isTypeSupported(mime)) throw new Error('MSE 不支持当前音视频编码组合');
      if (!alive()) return;
      options.onTracks(tracks, at?.id ?? -1);
      sb = ms.addSourceBuffer(mime);
      const duration = await input.computeDuration();
      if (Number.isFinite(duration) && duration > 0) ms.duration = duration;
      let ftyp = new Uint8Array(0), moof = new Uint8Array(0);
      const join = (a: Uint8Array, b: Uint8Array) => {
        const bytes = new Uint8Array(a.length + b.length); bytes.set(a); bytes.set(b, a.length); return bytes;
      };
      output = new Output({ target: new NullTarget(), format: new Mp4OutputFormat({
        fastStart: 'fragmented', minimumFragmentDuration: 2,
        onFtyp: data => { ftyp = new Uint8Array(data); },
        onMoov: data => enqueue(join(ftyp, data)),
        onMoof: data => { moof = new Uint8Array(data); },
        onMdat: data => enqueue(join(moof, data)),
      }) });
      const vs = new EncodedVideoPacketSource(vc);
      output.addVideoTrack(vs);
      const as = ac ? new EncodedAudioPacketSource(ac) : undefined;
      if (as) output.addAudioTrack(as);
      await output.start();
      const videoTask = async () => {
        let first = true;
        for await (const packet of new EncodedPacketSink(vt).packets()) {
          await throttle();
          await vs.add(packet, first ? { decoderConfig: vconfig } : undefined);
          first = false;
        }
        vs.close();
      };
      const audioTask = async () => {
        if (!as || !at || !aconfig) return;
        let first = true;
        for await (const packet of new EncodedPacketSink(at).packets()) {
          await throttle();
          await as.add(packet, first ? { decoderConfig: aconfig } : undefined);
          first = false;
        }
        as.close();
      };
      await Promise.all([videoTask(), audioTask()]);
      if (!alive()) return;
      await output.finalize();
      await pending;
      if (alive() && ms.readyState === 'open') { finished = true; ms.endOfStream(); }
    } catch (error) { fail(error); }
  })();
  return () => {
    if (closed) return;
    closed = true; abort.abort(); clearTimeout(timer);
    video.removeEventListener('seeking', onSeeking); video.removeEventListener('error', onError);
    input.dispose();
    if (output && !finished) void output.cancel().catch(() => {});
    video.removeAttribute('src'); video.load();
    URL.revokeObjectURL(objectUrl);
  };
}
