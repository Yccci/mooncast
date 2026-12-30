import { useEffect, useState } from 'react';
import { Film, Loader2, RefreshCw } from 'lucide-react';
import { api } from '../api';
import type { DoubanItem, ScraperDetail } from '../types';

const sourceName = (source?: string) => ({ douban: '豆瓣', tmdb: 'TMDB', fnos: '飞牛' } as Record<string, string>)[source || ''] || '';

function SourceTag({ source }: { source?: string }) {
  const name = sourceName(source);
  return name ? <span className="inline-flex shrink-0 items-center rounded-md border border-current/20 px-1.5 py-0.5 text-[10px] font-normal leading-none opacity-80">{name}</span> : null;
}

export function DiscoveryDetail({ item }: { item: DoubanItem }) {
  const [detail, setDetail] = useState<ScraperDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [expanded, setExpanded] = useState(false);
  const [broken, setBroken] = useState<string[]>([]);
  useEffect(() => {
    const ctrl = new AbortController();
    setLoading(true);
    setFailed(false);
    (async () => {
      const primary = await api.discoveryDetail(item, ctrl.signal, 'primary');
      if (ctrl.signal.aborted) return;
      setDetail(primary);
      if (primary.has_more_sources) {
        const full = await api.discoveryDetail(item, ctrl.signal, 'full');
        if (!ctrl.signal.aborted) setDetail(full);
      }
    })().catch(() => {
      if (!ctrl.signal.aborted) setFailed(true);
    }).finally(() => {
      if (!ctrl.signal.aborted) setLoading(false);
    });
    return () => ctrl.abort();
  }, [item.id, item.media_type, item.title, item.year, retry]);
  const source = (field: string) => detail?.field_sources?.[field] || detail?.source;
  const title = detail?.title || item.title;
  const poster = [detail?.poster_path, item.poster_url].find((p): p is string => Boolean(p && !broken.includes(p)));
  const posterSource = poster && poster === detail?.poster_path ? source('poster_path') : poster ? 'douban' : '';
  const hasBackdrop = Boolean(detail?.backdrop_path && !broken.includes(detail.backdrop_path));
  const backdrop = hasBackdrop ? detail?.backdrop_path : poster;
  const rating = (detail?.rating || 0) > 0 ? detail!.rating! : item.rating;
  const ratingSource = (detail?.rating || 0) > 0 ? source('rating') : 'douban';
  const meta = [
    { value: detail?.year || item.year, source: detail?.year ? source('year') : 'douban' },
    { value: detail?.genres, source: source('genres') },
    { value: item.remarks, source: 'douban' },
    { value: detail?.season_count ? `${detail.season_count} 季` : '', source: source('season_count') }
  ].filter((entry) => entry.value);
  return (
    <section className="bento-card rounded-3xl overflow-hidden" aria-label="影视详情">
      <div className="relative bg-slate-900 overflow-hidden">
        {backdrop && <img src={backdrop} alt="" onError={() => setBroken((v) => [...v, backdrop])} className="absolute inset-0 w-full h-full object-cover opacity-45" />}
        <div className="absolute inset-0 bg-gradient-to-r from-black/90 via-black/65 to-black/25" />
        <div className="relative flex items-end gap-4 sm:gap-6 p-4 sm:p-6 min-h-36 sm:min-h-52">
          {poster ? <div className="shrink-0 relative"><img src={poster} alt={title} onError={() => setBroken((v) => [...v, poster])} className="w-20 sm:w-28 aspect-[2/3] rounded-xl object-cover shadow-xl border border-white/20" /><span className="absolute bottom-1 left-1 text-white bg-black/65 rounded-md"><SourceTag source={posterSource} /></span></div> :
            <div className="w-20 sm:w-28 aspect-[2/3] bg-white/10 rounded-xl flex items-center justify-center text-white/70 shrink-0"><Film /></div>}
          <div className="min-w-0 text-white space-y-2">
            <div className="flex flex-wrap gap-2 items-center"><h1 className="text-xl sm:text-3xl font-bold break-words">{title}</h1><SourceTag source={detail?.title ? source('title') : 'douban'} /></div>
            <div className="text-sm text-white/75 flex flex-wrap gap-x-3 gap-y-1 items-center">
              {rating > 0 && <span className="text-amber-300 font-semibold inline-flex items-center gap-1">★ {rating.toFixed(1)} <SourceTag source={ratingSource} /></span>}
              {meta.map((entry, i) => <span key={i} className="inline-flex gap-1 items-center">{entry.value}<SourceTag source={entry.source} /></span>)}
            </div>
            {item.subtitle && <p className="text-xs text-white/70 line-clamp-2">{item.subtitle} <SourceTag source="douban" /></p>}
            {hasBackdrop && <p className="text-[10px] text-white/60">背景剧照 <SourceTag source={source('backdrop_path')} /></p>}
          </div>
        </div>
      </div>
      <div className="p-4 sm:p-6 space-y-3">
        {detail?.director && <p className="text-[13px] text-[var(--text-secondary)]">导演：{detail.director} <SourceTag source={source('director')} /></p>}
        {detail?.cast && <p className="text-[13px] text-[var(--text-secondary)]">主演：{detail.cast} <SourceTag source={source('cast')} /></p>}
        <h2 className="font-semibold text-sm flex items-center gap-2">剧情简介 {detail?.overview && <SourceTag source={source('overview')} />}</h2>
        {detail?.overview ? <>
          <p className={`text-[13px] leading-relaxed text-[var(--text-secondary)] whitespace-pre-line ${expanded ? '' : 'line-clamp-3 sm:line-clamp-none'}`}>{detail.overview}</p>
          <button type="button" className="sm:hidden text-blue-500 text-xs cursor-pointer" onClick={() => setExpanded((v) => !v)}>{expanded ? '收起' : '展开简介'}</button>
        </> : !loading && <p className="text-xs text-[var(--text-secondary)]">{failed ? '暂时无法获取完整影视详情，资源搜索不受影响。' : '暂无剧情简介'}</p>}
        {loading && <p className="text-xs text-[var(--text-secondary)] flex items-center gap-2"><Loader2 className="w-4 h-4 animate-spin" />{detail ? '正在按刮削顺序补全详情…' : '正在按刮削顺序获取详情…'}</p>}
        {failed && <button type="button" className="text-blue-500 text-xs flex items-center gap-1 cursor-pointer" onClick={() => setRetry((v) => v + 1)}><RefreshCw className="w-3.5 h-3.5" />重试详情</button>}
      </div>
    </section>
  );
}
