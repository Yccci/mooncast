import type { PlayResponse, TranscodeStream } from '../types';

export type PlaybackRoute = 'direct' | 'mse' | 'native-hls';
export type HlsRoute = 'auto' | 'mse' | 'native-hls';

const qualityRanks: Record<string, number> = {
  dolby_vision: 2161, 'dolby-vision': 2161, dovi: 2161,
  '4k': 2160, uhd: 2160, '2160p': 2160, '2160': 2160,
  '2k': 1440, qhd: 1440, '1440p': 1440, '1440': 1440,
  super: 1080, fhd: 1080, '1080p': 1080, '1080': 1080,
  high: 720, '720p': 720, '720': 720,
  normal: 480, '480p': 480, '480': 480,
  low: 360, '360p': 360, '360': 360,
};

export function qualityRank(stream: TranscodeStream): number {
  const rank = qualityRanks[stream.resolution.toLowerCase()];
  if (rank !== undefined) return rank;
  if (stream.height > 0 && stream.width > 0) return Math.min(stream.width, stream.height);
  return Math.max(0, stream.height || 0);
}

/** Rank only server-authorized candidates; never invent a resolution or bypass account preferences. */
export function orderedQualities(play: PlayResponse): TranscodeStream[] {
  return [...(play.transcodes || [])].sort((a, b) =>
    qualityRank(b) - qualityRank(a) ||
    Number(b.resolution === play.recommended_resolution) - Number(a.resolution === play.recommended_resolution)
  );
}

export function initialQuality(play: PlayResponse): string {
  const originalUsable = Boolean(play.original && play.original.web_playable !== false);
  if (play.recommended_mode === 'original' && originalUsable) return 'original';
  // Prefer a server-authorized transcode when the source container cannot be
  // consumed by HTML5 (notably MKV in Chromium/Edge).
  return orderedQualities(play)[0]?.resolution || (play.original ? 'original' : '');
}

export function isHlsStream(stream: TranscodeStream | undefined): boolean {
  return Boolean(stream && (stream.m3u8_url || /^(hls|m3u8)$/i.test(stream.format) || /\.m3u8(?:[?#]|$)/i.test(stream.url || '')));
}

export function nextQuality(play: PlayResponse, current: string, failed: ReadonlySet<string>): string | undefined {
  const ordered = orderedQualities(play);
  const index = ordered.findIndex(q => q.resolution === current);
  const candidates = index < 0 ? ordered : [...ordered.slice(index + 1), ...ordered.slice(0, index)];
  return candidates.find(q => q.resolution !== current && !failed.has(q.resolution))?.resolution
    || (play.original && play.original.web_playable !== false && current !== 'original' && !failed.has('original') ? 'original' : undefined);
}

export interface CodecProbe {
  codec: string;
  mse: boolean | null;
  native: string;
  supported: boolean | null;
  smooth: boolean | null;
  powerEfficient: boolean | null;
}

export function supportsMseCodec(codec: string): boolean | null {
  if (!codec || typeof MediaSource === 'undefined') return null;
  try { return MediaSource.isTypeSupported('video/mp4; codecs="' + codec + '"'); }
  catch { return null; }
}

/** Only actual RFC 6381 video codec strings are probed. Missing stream metadata stays unknown. */
export async function probeVideoCodec(
  video: HTMLVideoElement,
  codec: string,
  width: number,
  height: number,
  bitrate: number,
  framerate: number,
  route: PlaybackRoute
): Promise<CodecProbe> {
  const contentType = 'video/mp4; codecs="' + codec + '"';
  const result: CodecProbe = {
    codec, mse: supportsMseCodec(codec), native: video.canPlayType(contentType),
    supported: null, smooth: null, powerEfficient: null,
  };
  // Do not invent bitrate or fps. MediaCapabilities requires the complete configuration.
  if (!navigator.mediaCapabilities?.decodingInfo || ![width, height, bitrate, framerate].every(n => Number.isFinite(n) && n > 0)) return result;
  try {
    const info = await navigator.mediaCapabilities.decodingInfo({
      type: route === 'mse' ? 'media-source' : 'file',
      video: { contentType, width, height, bitrate, framerate },
    });
    result.supported = info.supported;
    result.smooth = info.smooth;
    result.powerEfficient = info.powerEfficient;
  } catch { /* unavailable or invalid metadata is unknown, not unsupported */ }
  return result;
}

/** These are device-level samples, not a claim about the current stream. */
export function browserCodecSamples(video: HTMLVideoElement): string {
  const samples = [
    ['AVC', 'avc1.640028', 'video/mp4'], ['HEVC', 'hvc1.2.4.L153.B0', 'video/mp4'],
    ['AV1', 'av01.0.12M.10', 'video/mp4'], ['VP9', 'vp09.00.51.08', 'video/webm'],
  ];
  return samples.map(([name, codec, mime]) => {
    const contentType = mime + '; codecs="' + codec + '"';
    const native = video.canPlayType(contentType);
    let mse = false;
    try { mse = typeof MediaSource !== 'undefined' && MediaSource.isTypeSupported(contentType); }
    catch { /* unavailable */ }
    return name + ':' + (native || mse ? '支持样例' : '未报告支持');
  }).join(' · ');
}
