import { api } from '../api';
import type { TheaterInput } from '../components/PreviewTheater';
import type { CloudSubtitle, MediaEpisode, WatchHistoryItem } from '../types';

export function isHistoryFinished(h: WatchHistoryItem): boolean {
  return (
    h.duration_sec > 0 &&
    (h.position_sec / h.duration_sec >= 0.95 ||
      (h.duration_sec - h.position_sec <= 120 && h.position_sec > 60))
  );
}

/**
 * 统一组装历史续播参数，优先使用服务端已经验活的选集目录。
 */
export async function resolveHistoryTheaterInput(
  h: WatchHistoryItem,
  res: Awaited<ReturnType<typeof api.resumeHistory>>
): Promise<TheaterInput> {
  let libItemId: number | undefined;
  let libEpisodes: MediaEpisode[] | undefined;
  let cloudSubs: CloudSubtitle[] | undefined = res.subtitles;
  const shareUrl = (
    res.session?.share_url ||
    res.history?.share_url ||
    h.share_url ||
    (h.media_key.startsWith('share:') ? h.media_key.slice(6) : '')
  ).trim();
  const sharePwd = (res.session?.share_pwd || res.history?.share_pwd || h.share_pwd || '').trim();

  const libMatch = h.media_key.match(/^(?:lib|library):(\d+)$/);
  const parsedId = res.library_item_id || (libMatch ? Number(libMatch[1]) : 0);
  if (parsedId > 0) {
    const [full, fallbackSubs] = await Promise.all([
      api.getLibraryItem(parsedId).catch(() => null),
      !cloudSubs?.length ? api.getLibrarySubtitles(parsedId).catch(() => []) : Promise.resolve(cloudSubs),
    ]);
    if (full) {
      libItemId = full.id;
      libEpisodes = full.episodes || [];
    }
    if (!cloudSubs?.length && fallbackSubs?.length) {
      cloudSubs = fallbackSubs;
    }
  }

  const isLibrary = Boolean(libEpisodes?.length || libItemId);
  // Older servers omit the verified directory; retain player-side fallback.
  const mode: 'preview' | 'library' = isLibrary
    ? 'library'
    : res.session || shareUrl
      ? 'preview'
      : 'library';

  return {
    mode,
    libraryItemId: libItemId,
    title: h.title,
    mediaKey: h.media_key,
    posterPath: h.poster_path,
    resumeSec: h.position_sec,
    session: res.session ? { ...res.session, share_fid_map: { ...res.session.share_fid_map, ...res.share_fid_map } } : undefined,
    shareEpisodes: res.share_files?.filter(f => f.is_video),
    shareSubtitles: res.share_files?.filter(f => f.is_subtitle),
    shareDirectoryReady: res.share_directory_ready,
    cachedOnly: res.cached_only,
    play: res.play,
    episodes: libEpisodes,
    cloudSubtitles: cloudSubs,
    shareFid: res.history?.share_fid || h.share_fid || undefined,
    shareUrl: shareUrl || undefined,
    sharePwd: sharePwd || undefined,
  };
}
