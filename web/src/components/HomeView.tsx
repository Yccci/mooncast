import React, { useCallback, useEffect, useRef, useState } from 'react';
import { motion } from 'framer-motion';
import {
  Star,
  Play,
  Loader2,
  ChevronLeft,
  SlidersHorizontal,
  Search,
  Clock,
  ChevronRight,
  Film,
} from 'lucide-react';
import { api, ApiError } from '../api';
import type { DoubanItem, DoubanTab, NavTab, UserMe, WatchHistoryItem } from '../types';
import type { TheaterInput } from './PreviewTheater';
import { isHistoryFinished, resolveHistoryTheaterInput } from '../utils/historyPlay';

// Group the existing Douban collections by media type; never invent upstream IDs.
const DISCOVERY_GROUPS = [
  { id: 'tv', label: '剧集', tabs: [
    ['tv_hot', '热播'], ['tv_real_time_hotest', '实时热门'], ['tv_chinese_best_weekly', '华语口碑'], ['tv_global_best_weekly', '全球口碑'], ['tv_coming_soon', '即将播出'],
    ['tv_domestic', '国产剧'], ['tv_american', '欧美剧'], ['tv_japanese', '日剧'], ['tv_korean', '韩剧'],
  ] },
  { id: 'movie', label: '电影', tabs: [['movie_hot', '热播'], ['movie_real_time_hotest', '实时热门'], ['movie_weekly_best', '一周口碑'], ['movie_top250', 'Top 250'], ['movie_showing', '影院热映'], ['movie_coming_soon_domestic', '国内待映'], ['movie_coming_soon_international', '全球期待']] },
  { id: 'animation', label: '动漫', tabs: [['tv_animation', '热门']] },
  { id: 'show', label: '综艺', tabs: [['show_hot', '热播'], ['show_domestic', '国内综艺'], ['show_foreign', '国外综艺'], ['show_chinese_best_weekly', '华语口碑']] },
  { id: 'documentary', label: '纪录片', tabs: [['tv_documentary', '热门']] },
] as const;

function groupDiscoveryTabs(tabs: DoubanTab[]) {
  const available = new Map(tabs.map(t => [t.id, t]));
  const groups: { id: string; label: string; tabs: DoubanTab[] }[] = DISCOVERY_GROUPS.map(group => ({
    id: group.id,
    label: group.label,
    tabs: group.tabs.filter(([id]) => available.has(id)).map(([id, name]) => ({ id, name })),
  })).filter(group => group.tabs.length > 0);
  const known = new Set(groups.flatMap(group => group.tabs.map(t => t.id)));
  const extra = tabs.filter(t => !known.has(t.id));
  if (extra.length) groups.push({ id: 'other', label: '其他', tabs: extra });
  return groups;
}

type FilterMode = 'tv' | 'movie' | 'anime_tv' | 'anime_movie' | 'show' | 'doc_tv' | 'doc_movie';
type DiscoveryFilter = { mode: FilterMode; genre: string; region: string; year: string; sort: string; platform: string };
const FILTER_GENRES: Partial<Record<FilterMode, string[]>> = {
  movie: '剧情 喜剧 爱情 动作 科幻 动画 悬疑 犯罪 惊悚 冒险 奇幻 恐怖 战争 武侠 灾难 传记 历史 家庭 音乐 运动 歌舞 西部'.split(' '),
  tv: '剧情 爱情 喜剧 悬疑 武侠 古装 家庭 犯罪 科幻 恐怖 历史 战争 动作 冒险 传记 奇幻 惊悚 灾难'.split(' '),
  show: '真人秀 脱口秀 音乐 选秀 访谈 美食 旅行 喜剧'.split(' '),
};
const FILTER_REGIONS = '华语 中国大陆 中国香港 中国台湾 欧美 美国 英国 法国 德国 意大利 西班牙 日本 韩国 印度 泰国 俄罗斯 加拿大 澳大利亚 爱尔兰 瑞典 巴西 丹麦'.split(' ');
const FILTER_PLATFORMS = '腾讯视频 爱奇艺 优酷 芒果TV 湖南卫视 Netflix'.split(' ');
const FILTER_YEARS = [...Array.from({ length: Math.max(1, new Date().getFullYear() - 2019 + 1) }, (_, i) => String(new Date().getFullYear() - i)), '2010年代', '2000年代', '90年代', '80年代', '70年代', '60年代', '更早'];
const FILTER_MODES: Record<string, FilterMode> = { tv: 'tv', movie: 'movie', animation: 'anime_tv', show: 'show', documentary: 'doc_tv' };
function filterGroup(mode: string) {
  if (mode.startsWith('anime_')) return 'animation';
  if (mode.startsWith('doc_')) return 'documentary';
  return mode;
}
function defaultFilter(mode: FilterMode): DiscoveryFilter {
  return { mode, genre: '', region: '', year: '', sort: 'recommend', platform: '' };
}
function filterId(f: DiscoveryFilter) {
  return ['filter', f.mode, f.genre, f.region, f.year, f.sort, f.platform].join('|');
}
function isMovieFilter(mode: FilterMode) {
  return mode === 'movie' || mode === 'anime_movie' || mode === 'doc_movie';
}

function FilterSelect({ label, value, options, onChange, all = '全部' }: {
  label: string;
  value: string;
  options: (string | { value: string; label: string })[];
  onChange: (value: string) => void;
  all?: string | false;
}) {
  return (
    <label className="flex min-w-0 flex-col gap-1 text-[11px] text-[var(--text-secondary)]">
      {label}
      <select value={value} onChange={e => onChange(e.target.value)} className="min-w-0 w-full rounded-lg subtle-chip px-2.5 py-2 text-[13px] text-[var(--text-primary)] outline-none cursor-pointer">
        {all !== false && <option value="">{all}</option>}
        {options.map(o => typeof o === 'string' ? <option key={o} value={o}>{o}</option> : <option key={o.value} value={o.value}>{o.label}</option>)}
      </select>
    </label>
  );
}

interface HomeViewProps {
  user: UserMe;
  refreshTrigger?: number;
  onSelectTitle: (title: string, posterUrl?: string) => void;
  onGoSearch: () => void;
  onNavigate?: (tab: NavTab) => void;
  onPlayHistory: (input: TheaterInput) => void;
  onNeedSwitchSource?: (h: WatchHistoryItem) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
}

export const HomeView: React.FC<HomeViewProps> = ({
  user,
  refreshTrigger = 0,
  onSelectTitle,
  onGoSearch,
  onNavigate,
  onPlayHistory,
  onNeedSwitchSource,
  onNotify,
}) => {
  const [tabs, setTabs] = useState<DoubanTab[]>([]);
  const [activeTab, setActiveTab] = useState('tv_hot');
  const [draftFilter, setDraftFilter] = useState<DiscoveryFilter>(() => defaultFilter('tv'));
  const [items, setItems] = useState<DoubanItem[]>([]);
  const [page, setPage] = useState(1);
  const [hasMore, setHasMore] = useState(false);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [history, setHistory] = useState<WatchHistoryItem[]>([]);
  const [resumingFid, setResumingFid] = useState<string | null>(null);
  const [brokenImages, setBrokenImages] = useState<Record<string, boolean>>({});
  const markImageBroken = (src?: string) => {
    if (!src) return;
    setBrokenImages((prev) => (prev[src] ? prev : { ...prev, [src]: true }));
  };
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  const discoveryRef = useRef<HTMLElement | null>(null);
  const continueRailRef = useRef<HTMLDivElement | null>(null);
  const loadingMoreRef = useRef(false);
  const categoryGeneration = useRef(0);

  useEffect(() => {
    let mounted = true;
    const generation = ++categoryGeneration.current;
    loadingMoreRef.current = false;
    setLoadingMore(false);
    setLoading(true);
    api
      .doubanHome()
      .then((res) => {
        if (!mounted || generation !== categoryGeneration.current) return;
        setTabs(res.tabs || []);
        setActiveTab(res.active_tab || 'tv_hot');
        setItems(res.category?.items || []);
        setPage(res.category?.page || 1);
        setHasMore(Boolean(res.category?.has_more));
      })
      .catch((err: unknown) => {
        if (mounted && generation === categoryGeneration.current) onNotify(err instanceof Error ? err.message : '加载豆瓣影视榜单失败', 'error');
      })
      .finally(() => {
        if (mounted && generation === categoryGeneration.current) setLoading(false);
      });
    return () => {
      mounted = false;
    };
  }, [refreshTrigger]);

  useEffect(() => {
    if (!user.authenticated) {
      setHistory([]);
      return;
    }
    api
      .listHistory()
      .then((list) => setHistory((list || []).filter((h) => !isHistoryFinished(h)).slice(0, 6)))
      .catch(() => {});
  }, [user.authenticated, refreshTrigger]);

  const switchCategory = async (tabId: string) => {
    if (tabId === activeTab && (items.length > 0 || loading)) return;
    const generation = ++categoryGeneration.current;
    loadingMoreRef.current = false;
    setLoadingMore(false);
    // When the filters are pinned, return to the beginning of the new list.
    if (discoveryRef.current && discoveryRef.current.getBoundingClientRect().top < 61) {
      discoveryRef.current.scrollIntoView({ block: 'start', behavior: 'auto' });
    }
    setActiveTab(tabId);
    setItems([]);
    setPage(1);
    setHasMore(false);
    setLoading(true);
    try {
      const cat = await api.doubanCategory(tabId, 1);
      if (generation !== categoryGeneration.current) return;
      setItems(cat.items || []);
      setPage(cat.page || 1);
      setHasMore(Boolean(cat.has_more));
    } catch (err: unknown) {
      if (generation === categoryGeneration.current) onNotify(err instanceof Error ? err.message : '切换榜单失败', 'error');
    } finally {
      if (generation === categoryGeneration.current) setLoading(false);
    }
  };

  const loadMore = useCallback(async () => {
    if (loadingMoreRef.current || !hasMore || loading) return;
    const generation = categoryGeneration.current;
    loadingMoreRef.current = true;
    setLoadingMore(true);
    try {
      const next = page + 1;
      const cat = await api.doubanCategory(activeTab, next);
      if (generation !== categoryGeneration.current) return;
      setItems((prev) => {
        const seen = new Set(prev.map((x) => x.id));
        const merged = [...prev];
        for (const it of cat.items || []) {
          if (!seen.has(it.id)) {
            seen.add(it.id);
            merged.push(it);
          }
        }
        return merged;
      });
      setPage(cat.page || next);
      setHasMore(Boolean(cat.has_more));
    } catch (err: unknown) {
      if (generation === categoryGeneration.current) onNotify(err instanceof Error ? err.message : '加载更多失败', 'error');
    } finally {
      if (generation === categoryGeneration.current) {
        loadingMoreRef.current = false;
        setLoadingMore(false);
      }
    }
  }, [activeTab, hasMore, loading, onNotify, page]);

  useEffect(() => {
    const el = sentinelRef.current;
    if (!el || !hasMore || loading) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (entries[0]?.isIntersecting) {
          void loadMore();
        }
      },
      { rootMargin: '360px 0px' }
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, [hasMore, loading, loadMore]);

  const handleResumeHistory = async (h: WatchHistoryItem) => {
    setResumingFid(h.quark_fid || String(h.id));
    try {
      const res = await api.resumeHistory({ history_id: h.id });
      const theaterInput = await resolveHistoryTheaterInput(h, res);
      onPlayHistory(theaterInput);
      if (res.mode === 'rebuilt') {
        onNotify('已自动重新载入临时缓存并续播');
      }
    } catch (err: unknown) {
      if (err instanceof ApiError && err.errCode === 'share_invalid_need_switch' && onNeedSwitchSource) {
        onNeedSwitchSource(h);
        return;
      }
      onNotify(err instanceof Error ? err.message : '续播解析失败', 'error');
    } finally {
      setResumingFid(null);
    }
  };

  const discoveryGroups = groupDiscoveryTabs(tabs);
  const filtering = activeTab.startsWith('filter|');
  const activeGroup = discoveryGroups.find(group => filtering
    ? group.id === filterGroup(activeTab.split('|')[1] || '')
    : group.tabs.some(t => t.id === activeTab));
  const openFilters = () => {
    if (!activeGroup || !FILTER_MODES[activeGroup.id] || filtering) return;
    const next = defaultFilter(FILTER_MODES[activeGroup.id]);
    setDraftFilter(next);
    void switchCategory(filterId(next));
  };
  const patchFilter = (patch: Partial<DiscoveryFilter>) => setDraftFilter(prev => ({ ...prev, ...patch }));
  const continueHistory = history.filter((h) => !isHistoryFinished(h));
  const showContinue = user.authenticated && continueHistory.length > 0;
  const posterGrid = 'grid grid-cols-2 sm:grid-cols-3 md:grid-cols-4 lg:grid-cols-5 xl:grid-cols-6 gap-3 sm:gap-4';

  return (
    <div className="min-w-0 space-y-5 pb-12">
      {/* Continue Watching (authenticated users with history) */}
      {showContinue && (
        <section aria-label="继续观看" className="min-w-0 space-y-2.5">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-[17px] font-semibold">
              <Clock className="w-4 h-4 text-[#2563EB]" /> 继续观看
            </div>
            <div className="flex items-center gap-2 shrink-0">
              {continueHistory.length > 1 && (
                <div className="hidden sm:flex items-center gap-1">
                  <button type="button" aria-label="向左浏览继续观看" onClick={() => continueRailRef.current?.scrollBy({ left: -480, behavior: 'smooth' })} className="p-1.5 rounded-lg subtle-chip subtle-chip-hover cursor-pointer"><ChevronLeft className="w-3.5 h-3.5" /></button>
                  <button type="button" aria-label="向右浏览继续观看" onClick={() => continueRailRef.current?.scrollBy({ left: 480, behavior: 'smooth' })} className="p-1.5 rounded-lg subtle-chip subtle-chip-hover cursor-pointer"><ChevronRight className="w-3.5 h-3.5" /></button>
                </div>
              )}
            {onNavigate && (
              <button
                type="button"
                onClick={() => onNavigate('history')}
                className="text-[12px] text-[var(--text-secondary)] hover:text-[#2563EB] inline-flex items-center gap-0.5 cursor-pointer transition-colors"
              >
                查看全部 <ChevronRight className="w-3.5 h-3.5" />
              </button>
            )}
            </div>
          </div>
          <div ref={continueRailRef} className="flex gap-2.5 overflow-x-auto no-scrollbar snap-x snap-proximity pb-1">
            {continueHistory.map((h) => {
              const knownDuration = Number.isFinite(h.duration_sec) && h.duration_sec > 0;
              const position = Number.isFinite(h.position_sec) ? Math.max(0, h.position_sec) : 0;
              const progress = knownDuration ? Math.min(100, position / h.duration_sec * 100) : 0;
              const remaining = knownDuration ? Math.max(0, Math.ceil((h.duration_sec - position) / 60)) : 0;
              return (
              <motion.button
                key={h.id}
                type="button"
                whileHover={{ y: -2 }}
                whileTap={{ scale: 0.985 }}
                onClick={() => handleResumeHistory(h)}
                disabled={resumingFid === (h.quark_fid || String(h.id))}
                className="bento-card flex w-[220px] sm:w-[250px] shrink-0 snap-start rounded-xl p-2.5 items-center gap-2.5 text-left cursor-pointer min-w-0"
              >
                <div className="w-10 sm:w-11 aspect-[2/3] rounded-lg bg-black/10 dark:bg-white/10 overflow-hidden shrink-0 flex items-center justify-center">
                  {h.poster_path && !brokenImages[h.poster_path] ? (
                    <img
                      src={h.poster_path}
                      alt={h.title}
                      onError={() => markImageBroken(h.poster_path)}
                      className="w-full h-full object-cover"
                    />
                  ) : (
                    <Play className="w-4 h-4 text-[#2563EB]" />
                  )}
                </div>
                <div className="min-w-0 flex-1">
                  <div className="text-[13px] font-semibold truncate">{h.title}</div>
                  <div className="text-[11px] text-[var(--text-secondary)] truncate mt-0.5">
                    {h.episode_name || '正片'} · {knownDuration ? `剩余 ${remaining} 分钟` : `已播 ${Math.floor(position / 60)} 分钟`}
                  </div>
                  {knownDuration && (
                    <div role="progressbar" aria-label="播放进度" aria-valuenow={Math.round(progress)} aria-valuemin={0} aria-valuemax={100} className="mt-2 h-1 rounded-full bg-black/10 dark:bg-white/10 overflow-hidden">
                      <div className="h-full rounded-full bg-[#2563EB]" style={{ width: `${progress}%` }} />
                    </div>
                  )}
                </div>
                {resumingFid === (h.quark_fid || String(h.id)) ? (
                  <Loader2 className="w-4 h-4 animate-spin text-[#2563EB] shrink-0" />
                ) : (
                  <Play className="w-4 h-4 text-[#2563EB] shrink-0" />
                )}
              </motion.button>
              );
            })}
          </div>
        </section>
      )}


      {/* Recommendations */}
      <section ref={discoveryRef} aria-label="发现影视" className="min-w-0 space-y-3 scroll-mt-[61px]">
        {/* Keep filters in context with the poster wall, below the 60px top navigation and its border. */}
        <div className="sticky top-[61px] z-30 bg-[var(--bg-canvas)] pt-1 pb-2 space-y-2.5">
          <div className="flex items-center justify-between gap-2">
            <h2 className="text-[18px] font-semibold">发现影视</h2>
            <button type="button" onClick={onGoSearch} className="inline-flex items-center gap-1 text-[12px] text-[var(--text-secondary)] hover:text-[#2563EB] cursor-pointer">
              <Search className="w-3.5 h-3.5" /> 搜索
            </button>
          </div>
          <div aria-label="影视类型" className="flex items-center gap-4 sm:gap-6 overflow-x-auto no-scrollbar border-b border-[var(--border-hairline)]">
            {discoveryGroups.map(group => {
              const active = activeGroup?.id === group.id;
              return (
                <button key={group.id} type="button" aria-pressed={active}
                  onClick={() => { if (!active) void switchCategory(group.tabs[0].id); }}
                  className={`relative shrink-0 px-1 py-2 text-[14px] font-semibold whitespace-nowrap cursor-pointer transition-colors ${active ? 'text-[#2563EB] dark:text-[#60A5FA]' : 'text-[var(--text-secondary)] hover:text-[var(--text-primary)]'}`}>
                  {group.label}
                  {active && <motion.span layoutId="douban-group-underline" className="absolute inset-x-0 bottom-0 h-0.5 rounded-full bg-[#2563EB] dark:bg-[#60A5FA]" />}
                </button>
              );
            })}
          </div>
          {activeGroup && (
          <div aria-label="榜单分类" className="flex items-center gap-2 overflow-x-auto pb-1 no-scrollbar">
          {activeGroup.tabs.map((t) => {
            const active = activeTab === t.id;
            return (
              <button
                key={t.id}
                type="button"
                onClick={() => switchCategory(t.id)}
                aria-pressed={active}
                className={`relative px-3.5 py-1.5 rounded-full text-[13px] font-medium shrink-0 transition-colors cursor-pointer ${
                  active
                    ? 'text-white'
                    : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                }`}
              >
                {active && (
                  <motion.span
                    layoutId="douban-cat-pill"
                    transition={{ type: 'spring', stiffness: 450, damping: 34 }}
                    className="absolute inset-0 rounded-full bg-gradient-to-b from-[#3B82F6] to-[#2563EB] shadow-sm shadow-blue-500/25"
                  />
                )}
                <span className="relative z-10 whitespace-nowrap">{t.name}</span>
              </button>
            );
          })}
            {FILTER_MODES[activeGroup.id] && (
              <button type="button" onClick={openFilters} aria-pressed={filtering}
                className={`inline-flex items-center gap-1.5 px-3.5 py-1.5 rounded-full text-[13px] font-medium shrink-0 cursor-pointer ${filtering ? 'bg-[#2563EB] text-white' : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)]'}`}>
                <SlidersHorizontal className="w-3.5 h-3.5" /> 分类筛选
              </button>
            )}
          </div>
          )}
        </div>
        {filtering && activeGroup && (
          <form onSubmit={e => { e.preventDefault(); void switchCategory(filterId(draftFilter)); }} className="bento-card rounded-xl p-3 space-y-3">
            <div className="grid grid-cols-2 sm:grid-cols-3 lg:grid-cols-6 gap-2.5">
              {(activeGroup.id === 'animation' || activeGroup.id === 'documentary') && (
                <FilterSelect label="形式" value={draftFilter.mode} all={false}
                  options={activeGroup.id === 'animation' ? [{value:'anime_tv',label:'番剧'},{value:'anime_movie',label:'动画电影'}] : [{value:'doc_tv',label:'纪录剧集'},{value:'doc_movie',label:'纪录电影'}]}
                  onChange={mode => patchFilter({ mode: mode as FilterMode, genre: '', platform: '' })} />
              )}
              {FILTER_GENRES[draftFilter.mode] && (
                <FilterSelect label="类型" value={draftFilter.genre} options={FILTER_GENRES[draftFilter.mode] || []} onChange={genre => patchFilter({ genre })} />
              )}
              <FilterSelect label="地区" value={draftFilter.region} options={FILTER_REGIONS} onChange={region => patchFilter({ region })} />
              <FilterSelect label="年代" value={draftFilter.year} options={FILTER_YEARS} onChange={year => patchFilter({ year })} />
              {!isMovieFilter(draftFilter.mode) && (
                <FilterSelect label="平台" value={draftFilter.platform} options={FILTER_PLATFORMS} onChange={platform => patchFilter({ platform })} />
              )}
              <FilterSelect label="排序" value={draftFilter.sort} all={false}
                options={[{value:'recommend',label:'综合热度'},{value:'time',label:'最新上映'},{value:'rank',label:'高分优先'}]}
                onChange={sort => patchFilter({ sort })} />
            </div>
            <div className="flex items-center justify-between gap-2">
              <span className="text-[11px] text-[var(--text-tertiary)]">豆瓣分类推荐 · 可组合筛选</span>
              <div className="flex items-center gap-2">
                <button type="button" onClick={() => setDraftFilter(defaultFilter(FILTER_MODES[activeGroup.id]))} className="subtle-chip subtle-chip-hover px-3 py-1.5 rounded-lg text-[12px] cursor-pointer">重置</button>
                <button type="submit" className="bg-[#2563EB] text-white px-3 py-1.5 rounded-lg text-[12px] font-medium cursor-pointer">应用筛选</button>
              </div>
            </div>
          </form>
        )}
        {/* Poster Wall Grid */}
        {loading ? (
          <div className={posterGrid}>
            {Array.from({ length: 12 }).map((_, i) => (
              <div key={i} className="space-y-2 animate-pulse">
                <div className="aspect-[2/3] rounded-2xl bg-black/5 dark:bg-white/10" />
                <div className="h-3.5 w-3/4 rounded bg-black/5 dark:bg-white/10" />
              </div>
            ))}
          </div>
        ) : items.length === 0 ? (
          <div className="bento-card rounded-3xl py-16 text-center text-[13px] text-[var(--text-secondary)]">
            暂无影片，试试其他分类
          </div>
        ) : (
          <>
            <div className={posterGrid}>
              {items.map((it, idx) => (
                <motion.button
                  key={`${it.id}-${idx}`}
                  type="button"
                  initial={{ opacity: 0, y: 10 }}
                  animate={{ opacity: 1, y: 0 }}
                  transition={{ type: 'spring', stiffness: 400, damping: 32, delay: Math.min(idx * 0.015, 0.25) }}
                  whileHover={{ y: -4 }}
                  whileTap={{ scale: 0.97 }}
                  onClick={() => onSelectTitle(it.title, it.poster_url)}
                  className="group text-left cursor-pointer focus:outline-none"
                >
                  <div className="relative aspect-[2/3] rounded-2xl overflow-hidden bento-card shadow-sm">
                    {it.poster_url && !brokenImages[it.poster_url] ? (
                      <img
                        src={it.poster_url}
                        alt={it.title}
                        loading="lazy"
                        onError={() => markImageBroken(it.poster_url)}
                        className="w-full h-full object-cover group-hover:scale-105 transition-transform duration-300"
                      />
                    ) : (
                      <div className="w-full h-full flex flex-col items-center justify-center p-4 text-center bg-gradient-to-br from-[#2563EB]/10 to-transparent">
                        <Film className="w-8 h-8 text-[var(--text-tertiary)] mb-2" />
                        <span className="text-[12px] text-[var(--text-secondary)] font-medium line-clamp-2">
                          {it.title}
                        </span>
                      </div>
                    )}
                    <div className="absolute inset-0 bg-gradient-to-t from-black/75 via-transparent to-black/20 opacity-85 group-hover:opacity-100 transition-opacity" />

                    {it.rating > 0 && (
                      <span className="absolute top-2 left-2 px-2 py-0.5 rounded-full bg-black/60 backdrop-blur-md text-amber-300 text-[11px] font-semibold inline-flex items-center gap-0.5">
                        <Star className="w-2.5 h-2.5 fill-current" />
                        {it.rating.toFixed(1)}
                      </span>
                    )}

                    {(it.remarks || it.year) && (
                      <span className="absolute bottom-2 right-2 max-w-[85%] truncate px-2 py-0.5 rounded-md bg-black/60 backdrop-blur-md text-white/90 text-[10px]">
                        {it.remarks || it.year}
                      </span>
                    )}

                    <div className="absolute inset-0 flex items-center justify-center opacity-0 group-hover:opacity-100 transition-opacity">
                      <div className="w-11 h-11 rounded-full bg-white/90 text-[#2563EB] shadow-xl flex items-center justify-center">
                        <Play className="w-5 h-5 fill-current ml-0.5" />
                      </div>
                    </div>
                  </div>
                  <div className="mt-2 px-0.5">
                    <div className="text-[13px] font-semibold truncate group-hover:text-[#2563EB] transition-colors">
                      {it.title}
                    </div>
                    {it.subtitle && (
                      <div className="text-[11px] text-[var(--text-tertiary)] truncate">{it.subtitle}</div>
                    )}
                  </div>
                </motion.button>
              ))}
            </div>

            <div ref={sentinelRef} className="py-5 flex items-center justify-center" aria-live="polite">
              {loadingMore && (
                <div className="inline-flex items-center gap-2 text-[12px] text-[var(--text-tertiary)]">
                  <Loader2 className="w-4 h-4 text-[#2563EB] animate-spin" />
                  加载中…
                </div>
              )}
            </div>
          </>
        )}
      </section>
    </div>
  );
};
