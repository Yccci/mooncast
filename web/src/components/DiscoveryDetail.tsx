import { useEffect, useState } from 'react';
import { Film, Loader2, RefreshCw } from 'lucide-react';
import { api } from '../api';
import type { DoubanItem, ScraperDetail } from '../types';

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
    api.discoveryDetail(item, ctrl.signal).then((value) => {
      if (!ctrl.signal.aborted) setDetail(value);
    }).catch(() => {
      if (!ctrl.signal.aborted) setFailed(true);
    }).finally(() => {
      if (!ctrl.signal.aborted) setLoading(false);
    });
    return () => ctrl.abort();
  }, [item.id, item.media_type, retry]);
  const title = detail?.title || item.title;
  const poster = [detail?.poster_path, item.poster_url].find((p): p is string => Boolean(p && !broken.includes(p)));
  const backdrop = detail?.backdrop_path && !broken.includes(detail.backdrop_path) ? detail.backdrop_path : poster;
  const rating = detail?.rating || item.rating;
  const meta = [detail?.year || item.year, detail?.genres, item.remarks, detail?.season_count ? `${detail.season_count} 季` : ''].filter(Boolean);
  return (
    <section className="bento-card rounded-3xl overflow-hidden" aria-label="影视详情">
      <div className="relative bg-slate-900 overflow-hidden">
        {backdrop && <img src={backdrop} alt="" onError={() => setBroken((v) => [...v, backdrop])} className="absolute inset-0 w-full h-full object-cover opacity-45" />}
        <div className="absolute inset-0 bg-gradient-to-r from-black/90 via-black/65 to-black/25" />
        <div className="relative flex items-end gap-4 sm:gap-6 p-4 sm:p-6 min-h-36 sm:min-h-52">
          {poster ? <img src={poster} alt={title} onError={() => setBroken((v) => [...v, poster])} className="w-20 sm:w-28 aspect-[2/3] rounded-xl object-cover shadow-xl border border-white/20 shrink-0" /> :
            <div className="w-20 sm:w-28 aspect-[2/3] bg-white/10 rounded-xl flex items-center justify-center text-white/70 shrink-0"><Film /></div>}
          <div className="min-w-0 text-white space-y-2">
            <h1 className="text-xl sm:text-3xl font-bold break-words">{title}</h1>
            <div className="text-sm text-white/75 flex flex-wrap gap-x-3 gap-y-1">
              {rating > 0 && <span className="text-amber-300 font-semibold">★ {rating.toFixed(1)}</span>}
              {meta.map((v, i) => <span key={i}>{v}</span>)}
            </div>
            {item.subtitle && <p className="text-xs text-white/70 line-clamp-2">{item.subtitle}</p>}
          </div>
        </div>
      </div>
      <div className="p-4 sm:p-6 space-y-3">
        {detail?.director && <p className="text-[13px] text-[var(--text-secondary)]">导演：{detail.director}</p>}
        {detail?.cast && <p className="text-[13px] text-[var(--text-secondary)]">主演：{detail.cast}</p>}
        <h2 className="font-semibold text-sm">剧情简介</h2>
        {detail?.overview ? <>
          <p className={`text-[13px] leading-relaxed text-[var(--text-secondary)] whitespace-pre-line ${expanded ? '' : 'line-clamp-3 sm:line-clamp-none'}`}>{detail.overview}</p>
          <button type="button" className="sm:hidden text-blue-500 text-xs cursor-pointer" onClick={() => setExpanded((v) => !v)}>{expanded ? '收起' : '展开简介'}</button>
        </> : loading ? <p className="text-xs text-[var(--text-secondary)] flex items-center gap-2"><Loader2 className="w-4 h-4 animate-spin" />正在加载影视详情…</p> :
          <p className="text-xs text-[var(--text-secondary)]">{failed ? '暂时无法获取完整影视详情，资源搜索不受影响。' : '暂无剧情简介'}</p>}
        {failed && <button type="button" className="text-blue-500 text-xs flex items-center gap-1 cursor-pointer" onClick={() => setRetry((v) => v + 1)}><RefreshCw className="w-3.5 h-3.5" />重试详情</button>}
      </div>
    </section>
  );
}
