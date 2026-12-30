import { useEffect, useState } from 'react';
import { Film, Loader2, RefreshCw, UserRound } from 'lucide-react';
import { api } from '../api';
import type { DoubanItem, ScraperDetail } from '../types';

function ActorCard({ name, avatar }: { name: string; avatar?: string }) {
  const [broken, setBroken] = useState('');
  return (
    <div className="w-[68px] sm:w-[84px] shrink-0 text-center">
      <div className="mx-auto w-14 h-14 sm:w-[72px] sm:h-[72px] rounded-full bg-slate-900/[0.06] dark:bg-white/10 overflow-hidden flex items-center justify-center text-[var(--text-tertiary)]">
        {avatar && broken !== avatar ? <img src={avatar} alt={name} loading="lazy" onError={() => setBroken(avatar)} className="w-full h-full object-cover object-top" /> : <UserRound className="w-7 h-7" />}
      </div>
      <p title={name} className="mt-1.5 text-xs font-medium text-[var(--text-primary)] truncate">{name}</p>
    </div>
  );
}

export function DiscoveryDetail({ item }: { item: DoubanItem }) {
  const [detail, setDetail] = useState<ScraperDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [retry, setRetry] = useState(0);
  const [expanded, setExpanded] = useState(false);
  const [broken, setBroken] = useState<string[]>([]);
  useEffect(() => {
    setDetail(null);
    setExpanded(false);
    setBroken([]);
  }, [item.id, item.media_type]);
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
  const title = detail?.title || item.title;
  const poster = [detail?.poster_path, item.poster_url].find((p): p is string => Boolean(p && !broken.includes(p)));
  const backdrop = detail?.backdrop_path && !broken.includes(detail.backdrop_path) ? detail.backdrop_path : poster;
  const rating = (detail?.rating || 0) > 0 ? detail!.rating! : item.rating;
  const meta = [detail?.year || item.year, detail?.genres, item.remarks, detail?.season_count ? `${detail.season_count} 季` : ''].filter(Boolean);
  const cast: { name: string; avatar_path?: string }[] = detail?.cast_members?.length
    ? detail.cast_members : (detail?.cast || '').split('/').map(name => ({ name: name.trim() })).filter(p => p.name);
  return (
    <section className="bento-card rounded-3xl overflow-hidden" aria-label="影视详情">
      <div className="relative bg-slate-900 overflow-hidden">
        {backdrop && <img src={backdrop} alt="" onError={() => setBroken(v => [...v, backdrop])} className="absolute inset-0 w-full h-full object-cover opacity-45" />}
        <div className="absolute inset-0 bg-gradient-to-r from-black/90 via-black/65 to-black/25" />
        <div className="relative flex items-end gap-4 sm:gap-6 p-4 sm:p-6 min-h-36 sm:min-h-52">
          {poster ? <img src={poster} alt={title} onError={() => setBroken(v => [...v, poster])} className="shrink-0 w-20 sm:w-28 aspect-[2/3] rounded-xl object-cover shadow-xl border border-white/20" /> :
            <div className="w-20 sm:w-28 aspect-[2/3] bg-white/10 rounded-xl flex items-center justify-center text-white/70 shrink-0"><Film /></div>}
          <div className="min-w-0 text-white space-y-2">
            <h1 className="text-xl sm:text-3xl font-bold break-words">{title}</h1>
            <div className="text-sm text-white/75 flex flex-wrap gap-x-3 gap-y-1 items-center">
              {rating > 0 && <span className="text-amber-300 font-semibold">★ {rating.toFixed(1)}</span>}
              {meta.map((value, i) => <span key={i}>{value}</span>)}
            </div>
            {item.subtitle && <p className="text-xs text-white/70 line-clamp-2">{item.subtitle}</p>}
          </div>
        </div>
      </div>
      <div className="p-4 sm:p-6 space-y-3">
        {detail?.director && <p className="text-[13px] text-[var(--text-secondary)]">导演：{detail.director}</p>}
        {cast.length > 0 && <div>
          <h2 className="font-semibold text-sm mb-2.5">主演</h2>
          <div className="flex gap-3 overflow-x-auto no-scrollbar pb-1">
            {cast.slice(0, 6).map((person, i) => <ActorCard key={person.name + ':' + i} name={person.name} avatar={person.avatar_path} />)}
          </div>
        </div>}
        <h2 className="font-semibold text-sm">剧情简介</h2>
        {detail?.overview ? <>
          <p className={`text-[13px] leading-relaxed text-[var(--text-secondary)] whitespace-pre-line ${expanded ? '' : 'line-clamp-3 sm:line-clamp-none'}`}>{detail.overview}</p>
          <button type="button" className="sm:hidden text-blue-500 text-xs cursor-pointer" onClick={() => setExpanded(v => !v)}>{expanded ? '收起' : '展开简介'}</button>
        </> : !loading && <p className="text-xs text-[var(--text-secondary)]">{failed ? '暂时无法获取完整影视详情，资源搜索不受影响。' : '暂无剧情简介'}</p>}
        {loading && <p className="text-xs text-[var(--text-secondary)] flex items-center gap-2"><Loader2 className="w-4 h-4 animate-spin" />{detail ? '正在补全详情…' : '正在获取详情…'}</p>}
        {failed && <button type="button" className="text-blue-500 text-xs flex items-center gap-1 cursor-pointer" onClick={() => setRetry(v => v + 1)}><RefreshCw className="w-3.5 h-3.5" />重试详情</button>}
      </div>
    </section>
  );
}
