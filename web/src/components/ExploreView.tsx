import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { motion, AnimatePresence } from 'framer-motion';
import {
  Search,
  Copy,
  Check,
  Lock,
  FolderOpen,
  Loader2,
  RefreshCw,
  KeyRound,
  ChevronRight,
  Clock,
  X,
} from 'lucide-react';
import { api, ApiError, formatBytes } from '../api';
import { useViewport } from '../hooks/useViewport';
import { copyToClipboard } from '../utils/clipboard';
import type { DoubanItem, NavTab, PrepareResponse, SearchItem, SearchProgress, SearchStats, ShareFileItem, UserMe } from '../types';
import { MacButton } from './MacControls';
import { DiscoveryDetail } from './DiscoveryDetail';
import { formatSearchSummary } from '../utils/searchProgress';
import { searchDisplayTags } from '../utils/searchDisplayTags';
import { PanTypeBadge } from './PanTypeBadge';
import { ShareFileBrowser, type ShareFolderContext } from './ShareFileBrowser';
import { useBackHandler } from '../utils/backHandler';

export interface OpenPreviewPayload {
  folderPath?: string;
  prepared: PrepareResponse;
  siblingVideos?: ShareFileItem[];
  siblingSubtitles?: ShareFileItem[];
  folderName?: string;
  posterPath?: string;
  preferredSubtitleName?: string;
  preferredSubtitleFid?: string;
}

interface ExploreViewProps {
  user: UserMe;
  onNavigate: (tab: NavTab) => void;
  onOpenAuth: () => void;
  onOpenTheater: (payload: OpenPreviewPayload) => void;
  onCollectedFolder?: (title: string) => void;
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
  focusSearchSignal: number;
  externalSearch?: { kw: string; posterUrl?: string; discovery?: DoubanItem; nonce: number } | null;
  onConsumeExternalSearch?: () => void;
}

const AUTO_FILL_TARGET = 60;
const SEARCH_PAGE_LIMIT = 20;
const AUTO_FILL_DELAY_MS = 300;
const MAX_HISTORY_ITEMS = 20;
const EMPTY_FILES: ShareFileItem[] = [];

const SEARCH_STAGE_STEPS = [
  { label: '搜索', text: '正在搜索片源…' },
  { label: '检查', text: '正在检查片源…' },
  { label: '整理', text: '正在整理结果…' },
] as const;

const SKELETON_TITLE_WIDTHS = [
  'w-4/5 sm:w-80',
  'w-3/4 sm:w-72',
  'w-5/6 sm:w-96',
  'w-2/3 sm:w-64',
] as const;

type SearchResultFilter = 'all' | 'smooth' | '4k' | 'hdr' | 'dolby' | 'latest';

const SEARCH_FILTER_OPTIONS: ReadonlyArray<{ id: SearchResultFilter; label: string }> = [
  { id: 'all', label: '综合推荐' },
  { id: 'smooth', label: '流畅优先 (<15GB)' },
  { id: '4k', label: '4K 高码' },
  { id: 'hdr', label: 'HDR' },
  { id: 'dolby', label: '杜比视界' },
  { id: 'latest', label: '最新更新' },
];

const FIFTEEN_GB_BYTES = 15 * 1024 * 1024 * 1024;
const TWO_HUNDRED_MB_BYTES = 200 * 1024 * 1024;

function parseTextSizeBytes(text: string): number {
  const re = /(\d+(?:\.\d+)?)\s*(TiB|GiB|MiB|KiB|TB|GB|MB|KB|T|G|M)(?![A-Za-z0-9])/gi;
  let maxBytes = 0;
  for (const m of text.matchAll(re)) {
    const num = parseFloat(m[1]);
    if (!Number.isFinite(num) || num <= 0) continue;
    const unit = m[2].toUpperCase();
    let bytes = 0;
    if (unit === 'TB' || unit === 'TIB' || unit === 'T') bytes = num * 1024 * 1024 * 1024 * 1024;
    else if (unit === 'GB' || unit === 'GIB' || unit === 'G') bytes = num * 1024 * 1024 * 1024;
    else if (unit === 'MB' || unit === 'MIB' || unit === 'M') bytes = num * 1024 * 1024;
    else if (unit === 'KB' || unit === 'KIB') bytes = num * 1024;
    if (bytes > maxBytes) maxBytes = bytes;
  }
  return maxBytes;
}

function getPlayableSizeBytes(item: SearchItem): number {
  if (typeof item.unit_size_bytes === 'number' && item.unit_size_bytes > 0) {
    return item.unit_size_bytes;
  }
  if (typeof item.share_size === 'number' && item.share_size > 0) {
    if (typeof item.episode_count === 'number' && item.episode_count > 1) {
      return item.share_size / item.episode_count;
    }
    return item.share_size;
  }
  return parseTextSizeBytes(`${item.title || ''} ${(item.tags || []).join(' ')}`);
}

function getSortTotalBytes(item: SearchItem): number {
  if (typeof item.share_size === 'number' && item.share_size > 0) {
    return item.share_size;
  }
  if (typeof item.unit_size_bytes === 'number' && item.unit_size_bytes > 0) {
    return item.unit_size_bytes;
  }
  return parseTextSizeBytes(`${item.title || ''} ${(item.tags || []).join(' ')}`);
}

function parseSearchDatetimeMs(dt?: string): number {
  if (!dt) return 0;
  const s = dt.trim();
  if (!s) return 0;
  if (/^\d{10,13}$/.test(s)) {
    const n = Number(s);
    return s.length === 10 ? n * 1000 : n;
  }
  const normalized = s.replace(/\//g, '-');
  let ms = Date.parse(normalized);
  if (Number.isNaN(ms) && normalized.includes(' ')) {
    ms = Date.parse(normalized.replace(' ', 'T'));
  }
  if (!Number.isNaN(ms)) return ms;
  const now = Date.now();
  if (s === '刚刚') return now;
  if (s === '昨天') return now - 24 * 3600 * 1000;
  const rel = s.match(/^(\d+)\s*(秒|分钟|小时|天|周|个月|年)前$/);
  if (rel) {
    const n = Number(rel[1]);
    const unit = rel[2];
    const mult =
      unit === '秒'
        ? 1000
        : unit === '分钟'
          ? 60 * 1000
          : unit === '小时'
            ? 3600 * 1000
            : unit === '天'
              ? 24 * 3600 * 1000
              : unit === '周'
                ? 7 * 24 * 3600 * 1000
                : unit === '个月'
                  ? 30 * 24 * 3600 * 1000
                  : 365 * 24 * 3600 * 1000;
    return now - n * mult;
  }
  return 0;
}

function formatCompactBytes(bytes: number, shortUnit = false): string {
  if (!bytes || bytes <= 0) return '—';
  const units = shortUnit ? ['B', 'K', 'M', 'G', 'T'] : ['B', 'KB', 'MB', 'GB', 'TB'];
  let idx = 0;
  let val = bytes;
  while (val >= 1024 && idx < units.length - 1) {
    val /= 1024;
    idx++;
  }
  const text = val.toFixed(idx >= 2 ? 1 : 0);
  return shortUnit ? `${text}${units[idx]}` : `${text} ${units[idx]}`;
}

interface SearchResultCardProps {
  item: SearchItem;
  isNarrow: boolean;
  isExpanded: boolean;
  isInspecting: boolean;
  files: ShareFileItem[];
  isCopied: boolean;
  preparingKey: string | null;
  collectingKey: string | null;
  onToggleInspect: (item: SearchItem, retry?: boolean) => void;
  onCopy: (item: SearchItem) => void;
  onPreviewFiles: (
    item: SearchItem,
    fileIds: string[],
    titleHint: string,
    busyKey: string,
    ctx?: ShareFolderContext
  ) => void;
  onCollectFolder: (
    item: SearchItem,
    fileIds: string[],
    folderName: string,
    busyKey: string,
    subPath?: string
  ) => void;
}

const SearchResultCard = React.memo<SearchResultCardProps>(({
  item,
  isNarrow,
  isExpanded,
  isInspecting,
  files,
  isCopied,
  preparingKey,
  collectingKey,
  onToggleInspect,
  onCopy,
  onPreviewFiles,
  onCollectFolder,
}) => {
  const handlePreview = useCallback(
    (fids: string[], titleHint: string, busyKey: string, ctx?: ShareFolderContext) => {
      onPreviewFiles(item, fids, titleHint, busyKey, ctx);
    },
    [item, onPreviewFiles]
  );

  const handleCollect = useCallback(
    (fids: string[], folderName: string, busyKey: string, subPath?: string) => {
      onCollectFolder(item, fids, folderName, busyKey, subPath);
    },
    [item, onCollectFolder]
  );

  return (
    <div className="rounded-xl border border-[var(--border-hairline)] overflow-hidden">
      <div className="p-3 sm:p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5">
        <div className="min-w-0 flex-1 cursor-pointer" onClick={() => onToggleInspect(item)}>
          <div className="flex items-center gap-2 flex-wrap">
            <h3 className="text-[14px] sm:text-[15px] font-semibold text-[var(--text-primary)] leading-snug">
              {item.title}
            </h3>
            <PanTypeBadge item={item} />
          </div>
          <div className="mt-2 flex items-center flex-wrap gap-1.5">
            {typeof item.share_size === 'number' && item.share_size > 0 && (
              <span className="inline-flex items-center px-2 py-0.5 rounded-md text-[11px] font-medium text-[var(--text-secondary)] tabular-nums whitespace-nowrap shrink-0">
                {typeof item.episode_count === 'number' &&
                item.episode_count > 1 &&
                typeof item.unit_size_bytes === 'number' &&
                item.unit_size_bytes > 0
                  ? isNarrow
                    ? `${formatCompactBytes(item.share_size)} · 均${formatCompactBytes(item.unit_size_bytes, true)}/集`
                    : `${formatBytes(item.share_size)} · 均 ${formatBytes(item.unit_size_bytes)}/集`
                  : formatBytes(item.share_size)}
              </span>
            )}
            {typeof item.season_span === 'number' &&
              item.season_span >= 2 &&
              !item.tags?.some((tg) => /^全\d+季$/.test(tg)) && (
                <span className="inline-flex items-center px-2 py-0.5 rounded-md text-[11px] font-medium text-[var(--text-secondary)] whitespace-nowrap shrink-0">
                  全 {item.season_span} 季
                </span>
              )}
            {searchDisplayTags(item).map((tag) => (
              <span
                key={tag}
                className={`px-2 py-0.5 rounded-md text-[11px] font-medium ${
                  tag === '4K' || tag === '杜比' || tag === 'HDR'
                    ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
                    : 'subtle-chip text-[var(--text-secondary)]'
                }`}
              >
                {tag}
              </span>
            ))}
            {item.password && (
              <span className="text-[11px] text-[var(--text-secondary)] whitespace-nowrap">提取码 {item.password}</span>
            )}
            <span className="text-[11px] text-[var(--text-tertiary)] ml-1">
              {item.source} {item.datetime ? `· ${item.datetime}` : ''}
            </span>
          </div>
        </div>

        <div className="flex items-center gap-2 shrink-0">
          <MacButton
            variant="primary"
            size="sm"
            onClick={() => onToggleInspect(item)}
            className="h-8"
          >
            <FolderOpen className="w-3.5 h-3.5" />
            {isExpanded ? '收起' : '查看片源'}
            <span
              className={`inline-flex transition-transform duration-150 ${
                isExpanded ? 'rotate-90' : ''
              }`}
            >
              <ChevronRight className="w-3.5 h-3.5" />
            </span>
          </MacButton>

          <button
            type="button"
            onClick={() => onCopy(item)}
            aria-label="复制分享链接"
            title={item.password ? `复制链接与提取码 (${item.password})` : '复制分享链接'}
            className={`h-8 inline-flex items-center justify-center gap-1.5 px-3 py-1.5 rounded-xl text-[12px] font-medium border transition-colors cursor-pointer whitespace-nowrap shrink-0 active:scale-95 ${
              isCopied
                ? 'bg-emerald-500/12 border-emerald-500/30 text-emerald-700 dark:text-emerald-300'
                : 'subtle-chip border-[var(--border-hairline)] text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
            }`}
          >
            {isCopied ? (
              <span className="inline-flex items-center gap-1">
                <Check className="w-3.5 h-3.5" />
                已复制
              </span>
            ) : (
              <span className="inline-flex items-center gap-1">
                <Copy className="w-3.5 h-3.5" />
                <span className="sr-only">复制链接</span>
              </span>
            )}
          </button>
        </div>
      </div>

      {isExpanded && (
        <div className="border-t border-[var(--border-hairline)] bg-white/65 dark:bg-white/[0.04] px-4 py-3">
          {isInspecting ? (
            <div className="flex items-center gap-2 py-3 text-[12px] text-[var(--text-secondary)]">
              <Loader2 className="w-4 h-4 animate-spin text-[#2563EB]" />
              正在读取片源…
            </div>
          ) : !files.some((file) => file.is_video) ? (
            <div className="flex flex-wrap items-center justify-between gap-2 py-2 text-[12px] text-[var(--text-secondary)]">
              <span>分享中未找到可播放的视频文件（共 {files.length} 项）</span>
              <MacButton size="sm" onClick={() => onToggleInspect(item, true)}>
                <RefreshCw className="w-3.5 h-3.5" /> 重试
              </MacButton>
            </div>
          ) : (
            <ShareFileBrowser
              shareUrl={item.url}
              shareTitle={item.title}
              files={files}
              preparingKey={preparingKey}
              collectingKey={collectingKey}
              onPreviewFiles={handlePreview}
              onCollectFolder={handleCollect}
            />
          )}
        </div>
      )}
    </div>
  );
});

function isAbortError(err: unknown): boolean {
  if (!err || typeof err !== 'object') return false;
  return (err as { name?: string }).name === 'AbortError';
}

function appendUniqueItems(prev: SearchItem[], incoming: SearchItem[]): SearchItem[] {
  if (incoming.length === 0) return prev;
  const seen = new Set(prev.map((it) => it.url));
  const fresh: SearchItem[] = [];
  for (const it of incoming) {
    if (!it.url || seen.has(it.url)) continue;
    seen.add(it.url);
    fresh.push(it);
  }
  return fresh.length > 0 ? [...prev, ...fresh] : prev;
}

function mergeBatchStats(
  prevStats: SearchStats | null,
  incomingStats: SearchStats | undefined,
  isFirstPage: boolean
): SearchStats | null {
  if (!incomingStats) return prevStats;
  if (isFirstPage || !prevStats) {
    return {
      ...incomingStats,
      total: incomingStats.total ?? 0,
      verified_count: incomingStats.verified_count ?? 0,
      filtered_invalid: incomingStats.filtered_invalid ?? 0,
      filtered_noise: incomingStats.filtered_noise ?? 0,
    };
  }
  return {
    ...incomingStats,
    total: Math.max(prevStats.total ?? 0, incomingStats.total ?? 0),
    verified_count: (prevStats.verified_count ?? 0) + (incomingStats.verified_count ?? 0),
    filtered_invalid: (prevStats.filtered_invalid ?? 0) + (incomingStats.filtered_invalid ?? 0),
    filtered_noise: Math.max(prevStats.filtered_noise ?? 0, incomingStats.filtered_noise ?? 0),
  };
}

function readSearchHistory(storageKey: string): string[] {
  try {
    const raw = localStorage.getItem(storageKey);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed
      .filter((x): x is string => typeof x === 'string' && x.trim().length > 0)
      .slice(0, MAX_HISTORY_ITEMS);
  } catch {
    return [];
  }
}

export const ExploreView: React.FC<ExploreViewProps> = ({
  user,
  onOpenAuth,
  onOpenTheater,
  onCollectedFolder,
  onNotify,
  focusSearchSignal,
  externalSearch,
  onConsumeExternalSearch,
}) => {
  const [query, setQuery] = useState('');
  const [discovery, setDiscovery] = useState<DoubanItem | null>(null);
  const [searchError, setSearchError] = useState('');
  const [hasSearched, setHasSearched] = useState(false);
  const [searching, setSearching] = useState(false);
  const [searchProgress, setSearchProgress] = useState<SearchProgress | null>(null);
  const searchStage = searchProgress?.stage === 'organize' ? 2 : searchProgress?.stage === 'check' ? 1 : 0;
  const progressText = SEARCH_STAGE_STEPS[searchStage].text;
  const progressDetail = searchProgress && searchProgress.stage !== 'search'
    ? `候选 ${searchProgress.total} · 已检查 ${searchProgress.checked} · 有效 ${searchProgress.valid} · 过滤 ${searchProgress.invalid}`
    : '';
  const [autoFilling, setAutoFilling] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [items, setItems] = useState<SearchItem[]>([]);
  const [stats, setStats] = useState<SearchStats | null>(null);
  // Keep the progress card in place when the first batch arrives. Fast server
  // stages can coalesce into a single React render; the final counts stay visible.
  const initialProgressActive = (searching || autoFilling) && items.length === 0;
  const progressFinished = !initialProgressActive && stats !== null;
  const visibleSearchStage = progressFinished ? SEARCH_STAGE_STEPS.length : searchStage;
  const visibleProgressText = progressFinished
    ? hasMore || autoFilling || loadingMore ? '本批结果已就绪' : '搜索完成'
    : progressText;
  const visibleProgressDetail = progressFinished && stats ? formatSearchSummary(stats) : progressDetail;
  const [expandedURL, setExpandedURL] = useState<string | null>(null);
  const [inspectingURL, setInspectingURL] = useState<string | null>(null);
  const [inspectedFiles, setInspectedFiles] = useState<Record<string, ShareFileItem[]>>({});
  const [preparingKey, setPreparingKey] = useState<string | null>(null);
  const [copiedUrl, setCopiedUrl] = useState<string | null>(null);
  const [guestLimitModal, setGuestLimitModal] = useState<{
    message: string;
    shareUrl: string;
    sharePwd?: string;
  } | null>(null);
  const [collectingKey, setCollectingKey] = useState<string | null>(null);
  const [historyOpen, setHistoryOpen] = useState(false);
  const [resultFilter, setResultFilter] = useState<SearchResultFilter>('all');

  const historyStorageKey = useMemo(
    () => `mooncast.search_history.u_${user.authenticated && user.id ? user.id : 'guest'}`,
    [user.authenticated, user.id]
  );
  const [searchHistory, setSearchHistory] = useState<string[]>(() =>
    readSearchHistory(
      `mooncast.search_history.u_${user.authenticated && user.id ? user.id : 'guest'}`
    )
  );

  const { width } = useViewport();
  const isNarrow = width < 640;

  const inputRef = useRef<HTMLInputElement>(null);
  const searchBarRef = useRef<HTMLDivElement>(null);
  const loadMoreSentinelRef = useRef<HTMLDivElement>(null);
  const searchSeqRef = useRef(0);
  const abortCtrlRef = useRef<AbortController | null>(null);
  const autoFillTimerRef = useRef<number | null>(null);
  const activeQueryRef = useRef('');
  const activeSearchPosterUrlRef = useRef('');
  const nextCursorRef = useRef(0);
  const itemsRef = useRef<SearchItem[]>([]);
  const statsRef = useRef<SearchStats | null>(null);
  const loadingMoreLockRef = useRef(false);
  const lastExternalNonceRef = useRef(0);
  const expandedURLRef = useRef<string | null>(null);
  expandedURLRef.current = expandedURL;
  const inspectedFilesRef = useRef<Record<string, ShareFileItem[]>>({});
  inspectedFilesRef.current = inspectedFiles;

  useEffect(() => {
    itemsRef.current = items;
  }, [items]);

  useEffect(() => {
    statsRef.current = stats;
  }, [stats]);

  useEffect(() => {
    if (user.authenticated) {
      let cancelled = false;
      (async () => {
        try {
          const res = await api.listSearchHistory();
          if (!cancelled) {
            const items = (res.items || []).slice(0, MAX_HISTORY_ITEMS);
            setSearchHistory(items);
            try {
              localStorage.setItem(historyStorageKey, JSON.stringify(items));
            } catch {
              // ignore
            }
          }
        } catch {
          if (!cancelled) {
            setSearchHistory(readSearchHistory(historyStorageKey));
          }
        }
      })();
      return () => {
        cancelled = true;
      };
    }
    setSearchHistory(readSearchHistory(historyStorageKey));
  }, [historyStorageKey, user.authenticated]);

  const persistHistory = useCallback(
    (next: string[]) => {
      const normalized = next.slice(0, MAX_HISTORY_ITEMS);
      setSearchHistory(normalized);
      try {
        localStorage.setItem(historyStorageKey, JSON.stringify(normalized));
      } catch {
        // ignore storage quota errors
      }
    },
    [historyStorageKey]
  );

  const recordHistory = useCallback(
    (kw: string) => {
      const trimmed = kw.trim();
      if (!trimmed) return;
      if (user.authenticated) {
        void api.addSearchHistory(trimmed).then((res) => {
          const items = (res.items || []).slice(0, MAX_HISTORY_ITEMS);
          persistHistory(items);
        }).catch(() => {
          setSearchHistory((prev) => {
            const next = [
              trimmed,
              ...prev.filter((item) => item.toLowerCase() !== trimmed.toLowerCase()),
            ].slice(0, MAX_HISTORY_ITEMS);
            try {
              localStorage.setItem(historyStorageKey, JSON.stringify(next));
            } catch {
              // ignore
            }
            return next;
          });
        });
        return;
      }
      setSearchHistory((prev) => {
        const next = [
          trimmed,
          ...prev.filter((item) => item.toLowerCase() !== trimmed.toLowerCase()),
        ].slice(0, MAX_HISTORY_ITEMS);
        try {
          localStorage.setItem(historyStorageKey, JSON.stringify(next));
        } catch {
          // ignore
        }
        return next;
      });
    },
    [historyStorageKey, persistHistory, user.authenticated]
  );

  const removeHistory = useCallback(
    (kw: string) => {
      if (user.authenticated) {
        void api.deleteSearchHistory(kw).then((res) => {
          persistHistory((res.items || []).slice(0, MAX_HISTORY_ITEMS));
        }).catch(() => {
          setSearchHistory((prev) => {
            const next = prev.filter((item) => item !== kw);
            try {
              localStorage.setItem(historyStorageKey, JSON.stringify(next));
            } catch {
              // ignore
            }
            return next;
          });
        });
        return;
      }
      setSearchHistory((prev) => {
        const next = prev.filter((item) => item !== kw);
        try {
          localStorage.setItem(historyStorageKey, JSON.stringify(next));
        } catch {
          // ignore
        }
        return next;
      });
    },
    [historyStorageKey, persistHistory, user.authenticated]
  );

  const clearHistory = useCallback(() => {
    if (user.authenticated) {
      void api.deleteSearchHistory().then((res) => {
        persistHistory((res.items || []).slice(0, MAX_HISTORY_ITEMS));
        setHistoryOpen(false);
      }).catch(() => {
        persistHistory([]);
        setHistoryOpen(false);
      });
      return;
    }
    persistHistory([]);
    setHistoryOpen(false);
  }, [persistHistory, user.authenticated]);

  const cancelActiveSearch = useCallback(() => {
    searchSeqRef.current += 1;
    if (autoFillTimerRef.current !== null) {
      window.clearTimeout(autoFillTimerRef.current);
      autoFillTimerRef.current = null;
    }
    if (abortCtrlRef.current) {
      abortCtrlRef.current.abort();
      abortCtrlRef.current = null;
    }
    loadingMoreLockRef.current = false;
    setSearchProgress(null);
    setAutoFilling(false);
    setLoadingMore(false);
  }, []);

  const clearSearchResults = useCallback(() => {
    cancelActiveSearch();
    activeQueryRef.current = '';
    activeSearchPosterUrlRef.current = '';
    nextCursorRef.current = 0;
    itemsRef.current = [];
    statsRef.current = null;
    setHasSearched(false);
    setDiscovery(null);
    setSearchError('');
    setSearching(false);
    setHasMore(false);
    setItems([]);
    setStats(null);
    setExpandedURL(null);
    setHistoryOpen(false);
    setResultFilter('all');
  }, [cancelActiveSearch]);

  useBackHandler(hasSearched, clearSearchResults);
  useBackHandler(Boolean(expandedURL), () => setExpandedURL(null));
  useBackHandler(historyOpen, () => setHistoryOpen(false));
  useBackHandler(Boolean(guestLimitModal), () => setGuestLimitModal(null));

  const formatQuarkCopyText = (url: string, pwd?: string) => {
    const cleanPwd = (pwd || '').trim();
    return cleanPwd ? `${url} 提取码: ${cleanPwd}` : url;
  };

  const handleCopyQuarkLink = useCallback(
    async (url: string, pwd?: string) => {
      const text = formatQuarkCopyText(url, pwd);
      const ok = await copyToClipboard(text);
      if (!ok) {
        onNotify('复制失败，请手动长按复制链接', 'error');
        return;
      }
      setCopiedUrl(url);
      onNotify(pwd?.trim() ? '已复制夸克链接及提取码' : '已复制夸克分享链接');
      window.setTimeout(() => {
        setCopiedUrl((prev) => (prev === url ? null : prev));
      }, 1800);
    },
    [onNotify]
  );

  const handleCopyItem = useCallback(
    (item: SearchItem) => {
      handleCopyQuarkLink(item.url, item.password);
    },
    [handleCopyQuarkLink]
  );

  useEffect(() => {
    return () => {
      cancelActiveSearch();
    };
  }, [cancelActiveSearch]);

  const reportProgress = useCallback((seq: number, ctrl: AbortController) => (progress: SearchProgress) => {
    if (seq === searchSeqRef.current && !ctrl.signal.aborted && abortCtrlRef.current === ctrl) {
      setSearchProgress(progress);
    }
  }, []);

  useEffect(() => {
    if (focusSearchSignal > 0 && typeof window !== 'undefined' && window.innerWidth >= 768) {
      inputRef.current?.focus();
    }
  }, [focusSearchSignal]);

  useEffect(() => {
    if (!historyOpen) return;
    const handleOutside = (e: MouseEvent | TouchEvent) => {
      if (searchBarRef.current && !searchBarRef.current.contains(e.target as Node)) {
        setHistoryOpen(false);
      }
    };
    const handleEsc = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setHistoryOpen(false);
      }
    };
    document.addEventListener('mousedown', handleOutside);
    document.addEventListener('touchstart', handleOutside, { passive: true });
    window.addEventListener('keydown', handleEsc);
    return () => {
      document.removeEventListener('mousedown', handleOutside);
      document.removeEventListener('touchstart', handleOutside);
      window.removeEventListener('keydown', handleEsc);
    };
  }, [historyOpen]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        inputRef.current?.focus();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const scheduleAutoFill = useCallback(
    (seq: number, kw: string, cursor: number) => {
      if (seq !== searchSeqRef.current) return;
      setAutoFilling(true);
      autoFillTimerRef.current = window.setTimeout(async () => {
        autoFillTimerRef.current = null;
        if (seq !== searchSeqRef.current) return;

        const ctrl = new AbortController();
        abortCtrlRef.current = ctrl;
        setSearchProgress(null);
        try {
          const res = await api.search(kw, false, {
            cursor,
            limit: SEARCH_PAGE_LIMIT,
            signal: ctrl.signal,
            onProgress: reportProgress(seq, ctrl),
          });
          if (seq !== searchSeqRef.current || ctrl.signal.aborted) return;

          const incoming = res.items || [];
          const nextList = appendUniqueItems(itemsRef.current, incoming);
          itemsRef.current = nextList;
          setItems(nextList);

          const nextStats = mergeBatchStats(statsRef.current, res.stats, false);
          statsRef.current = nextStats;
          setStats(nextStats);

          const nextCur =
            typeof res.next_cursor === 'number' ? res.next_cursor : cursor + incoming.length;
          const canContinue = Boolean(res.has_more) && (nextCur > cursor || incoming.length > 0);
          nextCursorRef.current = nextCur;
          setHasMore(canContinue);

          if (canContinue && nextList.length < AUTO_FILL_TARGET) {
            scheduleAutoFill(seq, kw, nextCur);
          } else {
            setAutoFilling(false);
          }
        } catch (err: unknown) {
          if (seq !== searchSeqRef.current || ctrl.signal.aborted || isAbortError(err)) return;
          setAutoFilling(false);
        }
      }, AUTO_FILL_DELAY_MS);
    },
    [reportProgress]
  );

  const guestSearchBlocked = !user.authenticated && user.guest_search_enabled === false;

  const runSearch = useCallback(
    async (kw: string, refresh = false, posterUrl?: string, selected?: DoubanItem) => {
      const trimmed = kw.trim();
      if (!trimmed) return;
      if (selected) setDiscovery(selected);
      else if (!refresh || trimmed !== activeQueryRef.current) setDiscovery(null);
      if (guestSearchBlocked) {
        cancelActiveSearch();
        activeQueryRef.current = trimmed;
        setSearching(false);
        setItems([]);
        setStats(null);
        setHasMore(false);
        setHasSearched(Boolean(selected));
        setQuery(trimmed);
        setSearchError('请登录后搜索资源');
        onNotify('管理员已关闭游客搜片功能，请登录后使用', 'error');
        onOpenAuth();
        return;
      }
      const prevKw = activeQueryRef.current;
      if (posterUrl !== undefined) {
        activeSearchPosterUrlRef.current = posterUrl;
      } else if (!(refresh && trimmed === prevKw)) {
        activeSearchPosterUrlRef.current = '';
      }

      cancelActiveSearch();
      const seq = searchSeqRef.current;
      const ctrl = new AbortController();
      abortCtrlRef.current = ctrl;
      activeQueryRef.current = trimmed;
      nextCursorRef.current = 0;

      recordHistory(trimmed);
      setHistoryOpen(false);
      setQuery(trimmed);
      setHasSearched(true);
      setSearchError('');
      setSearching(true);
      setExpandedURL(null);
      setHasMore(false);
      setResultFilter('all');
      itemsRef.current = [];
      statsRef.current = null;
      setItems([]);
      setStats(null);

      try {
        const res = await api.search(trimmed, refresh, {
          cursor: 0,
          limit: SEARCH_PAGE_LIMIT,
          signal: ctrl.signal,
          onProgress: reportProgress(seq, ctrl),
        });
        if (seq !== searchSeqRef.current || ctrl.signal.aborted) return;

        const firstItems = appendUniqueItems([], res.items || []);
        itemsRef.current = firstItems;
        setItems(firstItems);

        const nextStats = mergeBatchStats(null, res.stats, true);
        statsRef.current = nextStats;
        setStats(nextStats);

        const nextCur =
          typeof res.next_cursor === 'number' ? res.next_cursor : firstItems.length;
        const more = Boolean(res.has_more) && (nextCur > 0 || firstItems.length > 0);
        nextCursorRef.current = nextCur;
        setHasMore(more);

        if (more && firstItems.length < AUTO_FILL_TARGET) {
          scheduleAutoFill(seq, trimmed, nextCur);
        }
      } catch (err: unknown) {
        if (seq !== searchSeqRef.current || ctrl.signal.aborted || isAbortError(err)) return;
        setSearchError(err instanceof Error ? err.message : '搜索失败');
        if (err instanceof ApiError && err.errCode === 'guest_search_disabled') {
          onNotify(err.message || '管理员已关闭游客搜片功能，请登录后使用', 'error');
          onOpenAuth();
          return;
        }
        onNotify(err instanceof Error ? err.message : '搜索失败', 'error');
      } finally {
        if (seq === searchSeqRef.current) {
          setSearching(false);
        }
      }
    },
    [cancelActiveSearch, guestSearchBlocked, onNotify, onOpenAuth, recordHistory, scheduleAutoFill, reportProgress]
  );

  const loadMore = useCallback(async () => {
    if (loadingMoreLockRef.current || searching || autoFilling || !hasMore) return;
    const kw = activeQueryRef.current;
    if (!kw) return;

    const seq = searchSeqRef.current;
    const cursor = nextCursorRef.current;
    const ctrl = new AbortController();
    abortCtrlRef.current = ctrl;
    loadingMoreLockRef.current = true;
    setLoadingMore(true);
    setSearchProgress(null);

    try {
      const res = await api.search(kw, false, {
        cursor,
        limit: SEARCH_PAGE_LIMIT,
        signal: ctrl.signal,
        onProgress: reportProgress(seq, ctrl),
      });
      if (seq !== searchSeqRef.current || ctrl.signal.aborted) return;

      const incoming = res.items || [];
      const nextList = appendUniqueItems(itemsRef.current, incoming);
      itemsRef.current = nextList;
      setItems(nextList);

      const nextStats = mergeBatchStats(statsRef.current, res.stats, false);
      statsRef.current = nextStats;
      setStats(nextStats);

      const nextCur =
        typeof res.next_cursor === 'number' ? res.next_cursor : cursor + incoming.length;
      const more = Boolean(res.has_more) && (nextCur > cursor || incoming.length > 0);
      nextCursorRef.current = nextCur;
      setHasMore(more);
    } catch (err: unknown) {
      if (seq !== searchSeqRef.current || ctrl.signal.aborted || isAbortError(err)) return;
      onNotify(err instanceof Error ? err.message : '加载更多资源失败', 'error');
    } finally {
      if (seq === searchSeqRef.current) {
        loadingMoreLockRef.current = false;
        setLoadingMore(false);
      }
    }
  }, [autoFilling, hasMore, onNotify, searching, reportProgress]);

  useEffect(() => {
    if (
      externalSearch?.nonce &&
      externalSearch.nonce !== lastExternalNonceRef.current &&
      externalSearch.kw.trim()
    ) {
      lastExternalNonceRef.current = externalSearch.nonce;
      runSearch(externalSearch.kw.trim(), false, externalSearch.posterUrl || '', externalSearch.discovery);
      onConsumeExternalSearch?.();
    }
  }, [externalSearch?.nonce, externalSearch?.kw, externalSearch?.posterUrl, externalSearch?.discovery, runSearch, onConsumeExternalSearch]);

  useEffect(() => {
    const el = loadMoreSentinelRef.current;
    if (!el || !hasSearched || !hasMore || searching || autoFilling) return;
    if (typeof IntersectionObserver === 'undefined') return;

    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          loadMore();
        }
      },
      { rootMargin: '240px' }
    );
    observer.observe(el);
    return () => observer.disconnect();
  }, [hasSearched, hasMore, searching, autoFilling, items.length, loadMore]);

  const dropDeadIfMatched = useCallback((url: string, err: unknown) => {
    const msg = err instanceof Error ? err.message : String(err || '');
    const low = msg.toLowerCase();
    if (
      low.includes('41012') ||
      low.includes('41004') ||
      low.includes('41010') ||
      low.includes('41011') ||
      low.includes('http 404') ||
      msg.includes('失效') ||
      msg.includes('已取消') ||
      msg.includes('不存在') ||
      msg.includes('已过期')
    ) {
      setItems((prev) => prev.filter((it) => it.url !== url));
      setExpandedURL((prev) => (prev === url ? null : prev));
    }
  }, []);

  const handleToggleInspect = useCallback(
    async (item: SearchItem, retry = false) => {
      if (guestSearchBlocked) {
        onNotify('管理员已关闭游客搜片与解析功能，请登录后使用', 'error');
        onOpenAuth();
        return;
      }
      if (!retry && expandedURLRef.current === item.url) {
        setExpandedURL(null);
        return;
      }
      setExpandedURL(item.url);
      // Empty/non-video results are retryable; only reuse a successful video listing.
      if (!retry && inspectedFilesRef.current[item.url]?.some((f) => f.is_video)) return;

      const seq = searchSeqRef.current;
      setInspectingURL(item.url);
      try {
        const res = await api.inspectShare(item.url, item.password);
        if (seq !== searchSeqRef.current) return;
        const files = res.files || [];
        // Keep the search result and show the empty state in its expanded directory.
        setInspectedFiles((prev) => ({ ...prev, [item.url]: files }));
      } catch (err: unknown) {
        if (seq !== searchSeqRef.current) return;
        if (err instanceof ApiError && err.errCode === 'guest_search_disabled') {
          onNotify(err.message || '管理员已关闭游客搜片与解析功能，请登录后使用', 'error');
          setExpandedURL(null);
          onOpenAuth();
          return;
        }
        dropDeadIfMatched(item.url, err);
        onNotify(err instanceof Error ? err.message : '解析分享文件列表失败', 'error');
        setExpandedURL((prev) => prev === item.url ? null : prev);
      } finally {
        setInspectingURL((prev) => prev === item.url ? null : prev);
      }
    },
    [dropDeadIfMatched, guestSearchBlocked, onNotify, onOpenAuth]
  );

  const handlePreview = useCallback(
    async (
      item: SearchItem,
      fileIds?: string[],
      fileTitle?: string,
      customBusyKey?: string,
      folderCtx?: ShareFolderContext
    ) => {
      const key = customBusyKey || (fileIds?.length ? `${item.url}#ep:${fileIds[0]}` : item.url);
      setPreparingKey(key);
      try {
        let sibVideos = folderCtx?.siblingVideos;
        let sibSubs = folderCtx?.siblingSubtitles;
        const folderName = folderCtx?.folderName;
        // 如果未先展开「选集」直接点极速预览，也优先复用已缓存目录列表
        const cachedFiles = inspectedFilesRef.current[item.url];
        if (!sibVideos && cachedFiles) {
          sibVideos = cachedFiles.filter((f) => f.is_video);
          sibSubs = cachedFiles.filter(
            (f) => f.is_subtitle || /\.(srt|ass|ssa|vtt)$/i.test(f.file_name || '')
          );
        }
        const prepared = await api.preparePreview({
          share_url: item.url,
          share_pwd: item.password,
          file_ids: fileIds,
          title_hint: fileTitle || item.title,
        });
        const activeSearchKw = activeQueryRef.current.trim();
        onOpenTheater({
          prepared,
          siblingVideos: sibVideos,
          siblingSubtitles: sibSubs,
          folderName: activeSearchKw || folderName || item.title,
          folderPath: folderCtx?.folderPath,
          posterPath: activeSearchPosterUrlRef.current || undefined,
          preferredSubtitleName: folderCtx?.preferredSubtitleName,
          preferredSubtitleFid: folderCtx?.preferredSubtitleFid,
        });
      } catch (err: unknown) {
        if (err instanceof ApiError && err.errCode === 'guest_limit_reached') {
          setGuestLimitModal({
            message: err.message,
            shareUrl: item.url,
            sharePwd: item.password,
          });
          return;
        }
        dropDeadIfMatched(item.url, err);
        onNotify(err instanceof Error ? err.message : '临时转存预览失败', 'error');
      } finally {
        setPreparingKey(null);
      }
    },
    [dropDeadIfMatched, onNotify, onOpenTheater]
  );

  const handleCollectFolder = useCallback(
    async (
      item: SearchItem,
      fileIds: string[],
      folderTitle: string,
      busyKey: string,
      subPath?: string
    ) => {
      if (!user.authenticated) {
        onOpenAuth();
        return;
      }
      setCollectingKey(busyKey);
      try {
        const res = await api.collectShareDirect({
          share_url: item.url,
          share_pwd: item.password,
          file_ids: fileIds,
          title: folderTitle || item.title,
          share_sub_path: subPath || '',
        });
        onCollectedFolder?.(res.media_item.title);
      } catch (err: unknown) {
        onNotify(err instanceof Error ? err.message : '收藏子文件夹失败', 'error');
      } finally {
        setCollectingKey(null);
      }
    },
    [onCollectedFolder, onNotify, onOpenAuth, user.authenticated]
  );

  const filteredItems = useMemo(() => {
    if (resultFilter === 'all') return items;
    const searchText = (it: SearchItem) => `${it.title || ''} ${(it.tags || []).join(' ')}`;

    if (resultFilter === 'smooth') {
      return items
        .filter((it) => {
          const txt = searchText(it);
          if (/remux/i.test(txt)) return false;
          const sz = getPlayableSizeBytes(it);
          return sz > 0 && sz <= FIFTEEN_GB_BYTES;
        })
        .sort((a, b) => {
          const sa = getPlayableSizeBytes(a);
          const sb = getPlayableSizeBytes(b);
          const aReasonable = sa >= TWO_HUNDRED_MB_BYTES ? 0 : 1;
          const bReasonable = sb >= TWO_HUNDRED_MB_BYTES ? 0 : 1;
          if (aReasonable !== bReasonable) return aReasonable - bReasonable;
          return sa - sb;
        });
    }

    if (resultFilter === '4k') {
      return items
        .filter((it) => /4k|2160p|高码/i.test(searchText(it)))
        .sort((a, b) => getSortTotalBytes(b) - getSortTotalBytes(a));
    }

    if (resultFilter === 'hdr') {
      return items.filter((it) => /hdr|hlg/i.test(searchText(it)));
    }
    if (resultFilter === 'dolby') {
      return items.filter((it) => /杜比视界|dovi|dolby[ ._-]*vision|\bDV\b/i.test(searchText(it)));
    }

    if (resultFilter === 'latest') {
      return [...items].sort(
        (a, b) => parseSearchDatetimeMs(b.datetime) - parseSearchDatetimeMs(a.datetime)
      );
    }

    return items;
  }, [items, resultFilter]);

  return (
    <div className="max-w-6xl mx-auto pb-10 space-y-5">
      {discovery && <DiscoveryDetail key={`${discovery.media_type}:${discovery.id}`} item={discovery} />}
      {/* Top Hero Bento Grid (when idle) OR Compact Search Bar (after search) */}
      <AnimatePresence mode="wait">
        {!hasSearched ? (
          <motion.div
            key="hero-bento"
            initial={{ opacity: 0, y: 12 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -12, scale: 0.985 }}
            transition={{ type: 'spring', stiffness: 360, damping: 32 }}
            className="space-y-5"
          >
            <div className="max-w-2xl mx-auto pt-8 sm:pt-16 space-y-6">
              <h1 className="text-[24px] sm:text-[30px] font-semibold text-center tracking-tight">搜索影视</h1>

                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    runSearch(query, false);
                  }}
                >
                  <div className="rounded-2xl bg-[var(--surface-subtle)] border border-[var(--border-hairline)] px-3 sm:px-4 py-2.5 sm:py-3 flex items-center gap-2 sm:gap-3 focus-within:ring-2 focus-within:ring-[#2563EB]/45 focus-within:bg-white/90 dark:focus-within:bg-white/10 transition-all">
                    <Search className="w-5 h-5 text-[#2563EB] shrink-0" />
                    <input
                      ref={inputRef}
                      type="text"
                      value={query}
                      disabled={guestSearchBlocked}
                      onChange={(e) => setQuery(e.target.value)}
                      placeholder={
                        guestSearchBlocked
                          ? '游客搜片已关闭，请先登录后搜索'
                          : '搜索电影、剧集、动漫'
                      }
                      className="w-full min-w-0 bg-transparent text-[15px] outline-none placeholder:text-[var(--text-tertiary)] disabled:cursor-not-allowed"
                    />
                    {!guestSearchBlocked && (
                      <kbd className="hidden sm:inline-flex px-2 py-0.5 text-[11px] text-[var(--text-tertiary)] bg-white/70 dark:bg-white/10 rounded-md border border-black/5 dark:border-white/10">
                        ⌘K
                      </kbd>
                    )}
                    <MacButton type="submit" variant="primary" size="sm">
                      {guestSearchBlocked ? '登录后搜索' : '搜索'}
                    </MacButton>
                  </div>
                </form>

                {guestSearchBlocked && (
                  <div className="rounded-2xl bg-amber-500/10 border border-amber-500/25 px-4 py-3 flex flex-wrap items-center justify-between gap-2.5">
                    <div className="flex items-center gap-2 min-w-0 text-[12.5px] text-amber-700 dark:text-amber-300">
                      <Lock className="w-4 h-4 shrink-0" />
                      <span>请登录后搜索影视</span>
                    </div>
                    <MacButton variant="primary" size="sm" onClick={onOpenAuth}>
                      立即登录
                    </MacButton>
                  </div>
                )}

                {searchHistory.length > 0 && (
                  <div className="space-y-2">
                    <div className="flex items-center justify-between gap-2">
                      <span className="inline-flex items-center gap-1.5 text-[12px] font-medium text-[var(--text-secondary)]">
                        <Clock className="w-3.5 h-3.5 text-[var(--text-tertiary)]" />
                        最近搜索
                      </span>
                      <button
                        type="button"
                        onClick={clearHistory}
                        className="text-[11.5px] text-[var(--text-tertiary)] hover:text-rose-500 active:text-rose-500 transition-colors cursor-pointer px-1.5 py-0.5 rounded-md"
                      >
                        清空
                      </button>
                    </div>
                    <div className="flex flex-wrap gap-2">
                      {searchHistory.map((kw) => (
                        <div
                          key={kw}
                          className="inline-flex items-center rounded-full subtle-chip border border-[var(--border-hairline)] hover:border-[#2563EB]/35 transition-colors group max-w-full"
                        >
                          <button
                            type="button"
                            onClick={() => runSearch(kw, false)}
                            title={kw}
                            className="pl-3 pr-1 py-1.5 sm:py-1 text-[12px] text-[var(--text-secondary)] group-hover:text-[var(--text-primary)] truncate max-w-[200px] sm:max-w-[240px] cursor-pointer"
                          >
                            {kw}
                          </button>
                          <button
                            type="button"
                            aria-label={`删除搜索历史 ${kw}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              removeHistory(kw);
                            }}
                            className="pr-2 pl-1 py-1.5 sm:py-1 text-[var(--text-tertiary)] hover:text-rose-500 active:text-rose-500 transition-colors cursor-pointer shrink-0 flex items-center justify-center"
                          >
                            <X className="w-3 h-3" />
                          </button>
                        </div>
                      ))}
                    </div>
                  </div>
                )}

            </div>
          </motion.div>
        ) : (
          <motion.div
            key="search-results"
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ type: 'spring', stiffness: 380, damping: 32 }}
            className="space-y-4"
          >
            {/* Compact Top Search Bar + History Dropdown */}
            <div ref={searchBarRef} className="relative z-30">
              <div className="bento-card rounded-2xl p-3 flex flex-wrap items-center justify-between gap-2.5 sm:gap-3">
                <form
                  onSubmit={(e) => {
                    e.preventDefault();
                    setHistoryOpen(false);
                    inputRef.current?.blur();
                    runSearch(query, false);
                  }}
                  className="flex-1 min-w-[200px] flex items-center gap-2.5 px-2"
                >
                  {searching ? (
                    <Loader2 className="w-4 h-4 text-[#2563EB] animate-spin shrink-0" />
                  ) : (
                    <Search className="w-4 h-4 text-[#2563EB] shrink-0" />
                  )}
                  <input
                    ref={inputRef}
                    type="text"
                    value={query}
                    onFocus={() => {
                      if (searchHistory.length > 0) setHistoryOpen(true);
                    }}
                    onChange={(e) => setQuery(e.target.value)}
                    placeholder="搜索影视"
                    className="w-full min-w-0 bg-transparent text-[14px] outline-none"
                  />
                </form>

                <div className="flex items-center gap-2 flex-wrap">
                  <span className="hidden sm:inline text-[12px] text-[var(--text-secondary)]" aria-live="polite">
                    {items.length} 个片源
                  </span>
                  {autoFilling && (
                    <span className="hidden sm:inline-flex items-center gap-1.5 text-[12px] text-[var(--text-secondary)]">
                      <Loader2 className="w-3 h-3 animate-spin" /> {progressText}
                    </span>
                  )}
                  <MacButton size="sm" onClick={() => runSearch(query, true)} disabled={searching}>
                    <RefreshCw className={`w-3.5 h-3.5 ${searching ? 'animate-spin' : ''}`} />
                    刷新
                  </MacButton>
                  <MacButton size="sm" onClick={clearSearchResults}>
                    返回
                  </MacButton>
                </div>

                <div className="flex sm:hidden w-full items-center gap-2 px-2 text-[12px] text-[var(--text-secondary)]" aria-live="polite">
                  <span>{items.length} 个片源</span>
                  {autoFilling && <span className="inline-flex items-center gap-1"><Loader2 className="w-3 h-3 animate-spin" /> {progressText}</span>}
                </div>
              </div>

              {/* Search History Dropdown */}
              <AnimatePresence>
                {historyOpen && searchHistory.length > 0 && (
                  <motion.div
                    initial={{ opacity: 0, y: -6, scale: 0.985 }}
                    animate={{ opacity: 1, y: 0, scale: 1 }}
                    exit={{ opacity: 0, y: -6, scale: 0.985 }}
                    transition={{ type: 'spring', stiffness: 420, damping: 32 }}
                    className="absolute left-0 right-0 top-full mt-2 z-30 rounded-2xl glass-sheet border border-[var(--border-hairline)] shadow-2xl p-2.5 sm:p-3"
                  >
                    <div className="flex items-center justify-between gap-2 px-1.5 pb-2 border-b border-[var(--border-hairline)]">
                      <span className="inline-flex items-center gap-1.5 text-[11.5px] font-medium text-[var(--text-secondary)]">
                        <Clock className="w-3.5 h-3.5 text-[var(--text-tertiary)]" />
                        最近搜索
                      </span>
                      <button
                        type="button"
                        onClick={clearHistory}
                        className="text-[11.5px] text-[var(--text-tertiary)] hover:text-rose-500 active:text-rose-500 transition-colors cursor-pointer px-1.5 py-0.5 rounded-md"
                      >
                        清空
                      </button>
                    </div>
                    <div className="mt-1.5 max-h-60 overflow-y-auto space-y-1">
                      {searchHistory.map((kw) => (
                        <div
                          key={kw}
                          className="flex items-center justify-between gap-2 rounded-xl hover:bg-white/75 dark:hover:bg-white/10 transition-colors group"
                        >
                          <button
                            type="button"
                            onClick={() => {
                              setHistoryOpen(false);
                              inputRef.current?.blur();
                              runSearch(kw, false);
                            }}
                            className="flex-1 min-w-0 flex items-center gap-2 px-2.5 py-2 sm:py-1.5 text-left text-[13px] text-[var(--text-primary)] cursor-pointer"
                          >
                            <Clock className="w-3.5 h-3.5 text-[var(--text-tertiary)] shrink-0" />
                            <span className="truncate">{kw}</span>
                          </button>
                          <button
                            type="button"
                            aria-label={`删除搜索历史 ${kw}`}
                            onClick={(e) => {
                              e.stopPropagation();
                              removeHistory(kw);
                            }}
                            className="p-2 sm:p-1.5 mr-1 rounded-lg text-[var(--text-tertiary)] hover:text-rose-500 active:text-rose-500 hover:bg-rose-500/10 transition-colors cursor-pointer shrink-0"
                          >
                            <X className="w-3.5 h-3.5" />
                          </button>
                        </div>
                      ))}
                    </div>
                  </motion.div>
                )}
              </AnimatePresence>
            </div>

            {(initialProgressActive || progressFinished) && (
              <div className="space-y-3">
                <div className="bento-card rounded-2xl p-4 sm:px-5 sm:py-4 space-y-3" role="status" aria-live="polite">
                  <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-2.5">
                    <div className="flex items-center gap-2.5 min-w-0">
                      {progressFinished
                        ? <Check className="w-4 h-4 text-emerald-500 shrink-0" />
                        : <Loader2 className="w-4 h-4 animate-spin text-[#2563EB] shrink-0" />}
                      <span className="text-[13px] sm:text-[13.5px] font-medium text-[var(--text-primary)] truncate">
                        {visibleProgressText}
                      </span>
                    </div>

                    <div className="grid grid-cols-3 sm:inline-flex items-center gap-1.5 w-full sm:w-auto shrink-0">
                      {SEARCH_STAGE_STEPS.map((step, idx) => {
                        const isDone = idx < visibleSearchStage;
                        const isCurrent = idx === visibleSearchStage;
                        return (
                          <span
                            key={step.label}
                            className={`inline-flex items-center justify-center gap-1 px-2 sm:px-2.5 py-1 rounded-full text-[11px] font-medium border whitespace-nowrap transition-colors duration-300 ${
                              isDone
                                ? 'bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 border-emerald-500/25'
                                : isCurrent
                                ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] border-[#2563EB]/25'
                                : 'subtle-chip text-[var(--text-tertiary)] border-[var(--border-hairline)]'
                            }`}
                          >
                            {isDone ? (
                              <Check className="w-3 h-3 shrink-0" />
                            ) : (
                              <span
                                className={`w-1.5 h-1.5 rounded-full shrink-0 ${
                                  isCurrent ? 'bg-[#2563EB] animate-pulse' : 'bg-current opacity-40'
                                }`}
                              />
                            )}
                            <span>{step.label}</span>
                          </span>
                        );
                      })}
                    </div>
                  </div>

                  {visibleProgressDetail && <p className="text-[12px] text-[var(--text-secondary)] tabular-nums">{visibleProgressDetail}</p>}
                  {!progressFinished && (
                    <div className="relative h-1.5 w-full rounded-full bg-slate-900/[0.06] dark:bg-white/[0.08] overflow-hidden" aria-label="已完成阶段">
                      <div
                        className="absolute inset-y-0 left-0 rounded-full bg-[#2563EB]/25 transition-[width] duration-700 ease-out"
                        style={{ width: `${visibleSearchStage * 100 / 3}%` }}
                      />
                      <div className="absolute inset-y-0 left-0 w-1/3 rounded-full bg-gradient-to-r from-transparent via-[#3B82F6] to-sky-400 search-flow-bar" />
                    </div>
                  )}
                </div>

                {initialProgressActive && <div className="space-y-2.5" aria-hidden="true">
                  {SKELETON_TITLE_WIDTHS.map((titleWidth, idx) => (
                    <div
                      key={idx}
                      className="bento-card rounded-2xl p-4 flex flex-col sm:flex-row sm:items-center justify-between gap-3"
                    >
                      <div className="min-w-0 flex-1 space-y-2.5 animate-pulse">
                        <div
                          className={`h-4 sm:h-[18px] max-w-full rounded-lg bg-slate-900/[0.08] dark:bg-white/[0.1] ${titleWidth}`}
                        />
                        <div className="flex items-center flex-wrap gap-1.5">
                          <div className="h-5 w-14 rounded-md bg-emerald-500/12" />
                          <div className="h-5 w-20 rounded-md bg-violet-500/12" />
                          <div className="h-5 w-12 rounded-md bg-[#2563EB]/12" />
                          <div className="h-5 w-16 rounded-md bg-slate-900/[0.06] dark:bg-white/[0.08]" />
                        </div>
                      </div>
                      <div className="flex items-center gap-2 shrink-0 animate-pulse">
                        <div className="h-8 flex-1 sm:flex-none sm:w-24 rounded-xl bg-[#2563EB]/14" />
                        <div className="h-8 flex-1 sm:flex-none sm:w-24 rounded-xl bg-slate-900/[0.06] dark:bg-white/[0.08]" />
                      </div>
                    </div>
                  ))}
                </div>}
              </div>
            )}

            {!searching && !autoFilling && items.length === 0 && (
              <div className="bento-card rounded-3xl py-10 text-center text-[14px] text-[var(--text-secondary)] space-y-3">
                <p>{searchError || '未找到相关影视资源，可尝试更换关键词或点击刷新'}</p>
                <MacButton size="sm" onClick={() => runSearch(query, true)}><RefreshCw className="w-3.5 h-3.5" />重新搜索</MacButton>
              </div>
            )}

            {items.length > 0 && (
              <div className="flex items-center gap-1.5 overflow-x-auto whitespace-nowrap no-scrollbar pb-0.5">
                {SEARCH_FILTER_OPTIONS.map((opt) => {
                  const active = resultFilter === opt.id;
                  return (
                    <button
                      key={opt.id}
                      type="button"
                      onClick={() => setResultFilter(opt.id)}
                      className={`px-3 py-1.5 rounded-full text-[12px] font-medium shrink-0 whitespace-nowrap inline-flex items-center gap-1.5 transition-colors cursor-pointer ${
                        active
                          ? 'bg-[#2563EB] text-white shadow-sm'
                          : 'subtle-chip subtle-chip-hover text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                      }`}
                    >
                      <span>{opt.label}</span>
                      {active && opt.id !== 'all' && (
                        <span className="px-1.5 py-0.5 rounded-full bg-white/20 text-[10px] leading-none tabular-nums">
                          {filteredItems.length}
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            )}

            {items.length > 0 && filteredItems.length === 0 ? (
              <div className="bento-card rounded-3xl py-12 px-4 text-center space-y-3">
                <p className="text-[14px] text-[var(--text-secondary)]">
                  当前「{SEARCH_FILTER_OPTIONS.find((o) => o.id === resultFilter)?.label}」筛选下暂无匹配资源（共搜到 {items.length} 条）
                </p>
                <MacButton variant="primary" size="sm" onClick={() => setResultFilter('all')}>
                  返回综合推荐
                </MacButton>
              </div>
            ) : (
              <div className="space-y-2.5">
                {filteredItems.map((item) => {
                  const isExpanded = expandedURL === item.url;
                  return (
                    <SearchResultCard
                      key={item.url}
                      item={item}
                      isNarrow={isNarrow}
                      isExpanded={isExpanded}
                      isInspecting={isExpanded && inspectingURL === item.url}
                      files={inspectedFiles[item.url] ?? EMPTY_FILES}
                      isCopied={copiedUrl === item.url}
                      preparingKey={isExpanded ? preparingKey : null}
                      collectingKey={isExpanded ? collectingKey : null}
                      onToggleInspect={handleToggleInspect}
                      onCopy={handleCopyItem}
                      onPreviewFiles={handlePreview}
                      onCollectFolder={handleCollectFolder}
                    />
                  );
                })}
              </div>
            )}

            {items.length > 0 && (
              <div className="pt-2 flex flex-col items-center justify-center gap-2">
                {hasMore && !autoFilling && !searching && (
                  <div ref={loadMoreSentinelRef} className="w-full h-1" aria-hidden="true" />
                )}
                {autoFilling ? (
                  <div className="inline-flex items-center gap-2 px-4 py-2 rounded-full subtle-chip border border-[var(--border-hairline)] text-[12px] text-[var(--text-secondary)]">
                    <Loader2 className="w-3.5 h-3.5 animate-spin text-[#2563EB]" />
                    <span>{progressText}{progressDetail ? ` · ${progressDetail}` : ''}</span>
                  </div>
                ) : loadingMore ? (
                  <div className="inline-flex items-center gap-2 px-4 py-2 rounded-full subtle-chip border border-[var(--border-hairline)] text-[12.5px] text-[var(--text-secondary)] shadow-sm">
                    <Loader2 className="w-4 h-4 animate-spin text-[#2563EB]" />
                    <span>{progressText}{progressDetail ? ` · ${progressDetail}` : ''}</span>
                  </div>
                ) : hasMore ? (
                  <MacButton variant="secondary" size="sm" onClick={() => loadMore()}>
                    加载更多资源
                  </MacButton>
                ) : (
                  !searching && (
                    <div className="py-2 text-[12px] text-[var(--text-tertiary)] text-center">
                      已展示全部有效影视资源（共 {items.length} 条）
                    </div>
                  )
                )}
              </div>
            )}
          </motion.div>
        )}
      </AnimatePresence>

      <AnimatePresence>
        {guestLimitModal && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-50 bg-black/50 backdrop-blur-sm flex items-center justify-center p-4"
            onClick={() => setGuestLimitModal(null)}
          >
            <motion.div
              initial={{ scale: 0.94, opacity: 0, y: 12 }}
              animate={{ scale: 1, opacity: 1, y: 0 }}
              exit={{ scale: 0.96, opacity: 0, y: 8 }}
              transition={{ type: 'spring', stiffness: 420, damping: 32 }}
              onClick={(e) => e.stopPropagation()}
              className="w-full max-w-md rounded-3xl glass-sheet border border-[var(--border-hairline)] p-6 space-y-4 shadow-2xl"
            >
              <div className="flex items-center gap-3">
                <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                  <Lock className="w-5 h-5" />
                </div>
                <div>
                  <h3 className="text-[15px] font-bold">游客试看额度已达上限</h3>
                  <p className="text-[12px] text-[var(--text-secondary)] mt-0.5">{guestLimitModal.message}</p>
                </div>
              </div>
              <div className="flex flex-wrap items-center justify-end gap-2 pt-2">
                <MacButton
                  variant="secondary"
                  size="sm"
                  onClick={() => {
                    handleCopyQuarkLink(guestLimitModal.shareUrl, guestLimitModal.sharePwd);
                    setGuestLimitModal(null);
                  }}
                >
                  <Copy className="w-3.5 h-3.5" />
                  复制原夸克链接
                </MacButton>
                <MacButton
                  variant="primary"
                  size="sm"
                  onClick={() => {
                    setGuestLimitModal(null);
                    onOpenAuth();
                  }}
                >
                  登录解锁无限 4K
                </MacButton>
              </div>
            </motion.div>
          </motion.div>
        )}
      </AnimatePresence>
    </div>
  );
};