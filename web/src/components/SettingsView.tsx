import React, { useEffect, useState } from 'react';
import { motion, AnimatePresence } from 'framer-motion';
import { ArrowDown, ArrowUp, Key, KeyRound, Tv, Download, ExternalLink, Activity, Film, Globe, HardDrive, ShieldAlert, Trash2, QrCode, Loader2, CheckCircle2, Users, Plus, Shield, RefreshCw, X, FileText, ChevronRight, Database } from 'lucide-react';
import { api, formatBytes, type UpdateJob } from '../api';
declare const __BUNDLED_RELEASES__: {version:string;notes:string}[];
const [bundledCurrent,bundledPrevious] = __BUNDLED_RELEASES__;
const ReleaseNotes = React.lazy(() => import('./ReleaseNotes'));
import type { AdminCacheStats, AdminLibraryStorageItem, AdminPreviewSessionDetail, AdminStorageScope, StorageProvider, CloudStorageStats, AdminUser, CacheClearScope, QuarkProfile, ScraperSources, SettingsResponse, DanmakuSourceInfo, DanmakuSourceTestResult } from '../types';
import { AdminLogsPanel } from './AdminLogsPanel';
import { SubscriptionsView } from './SubscriptionsView';
import { MacButton, MacSegmented, MacSwitch } from './MacControls';
import { TelegramChannelTags, type TelegramChannelTag } from './TelegramChannelTags';
import { AdminResetPasswordModal } from './PasswordModals';

interface SettingsViewProps {
  onNotify: (msg: string, tone?: 'info' | 'error') => void;
  onAccessPolicyChanged?: () => void;
  onSessionsInvalidated?: () => void;
}

function formatCacheBytes(bytes?: number): string {
  if (typeof bytes !== 'number') return '—';
  return bytes > 0 ? formatBytes(bytes) : '0 B';
}

const PREVIEW_CACHE_HOUR_PRESETS = ['0', '12', '24', '72', '168'] as const;

const DANMU_SOURCE_GROUPS: Record<string, string> = {
  domestic: '国内影视',
  anime: '动漫',
  aggregate: '聚合搜索',
  overseas: '海外',
};

function formatPoolGB(bytes: number): string {
  if (!bytes || bytes <= 0) return '0 GB';
  const gb = bytes / (1024 * 1024 * 1024);
  if (gb < 0.01) {
    return formatBytes(bytes);
  }
  if (gb >= 0.5 && Math.abs(gb - Math.round(gb)) < 0.005) {
    return `${Math.round(gb)} GB`;
  }
  return `${gb.toFixed(gb >= 10 ? 1 : 2)} GB`;
}

// Quota is already inclusive of MoonCast's stored files. Compare the
// library with the actual remaining capacity, not total or used capacity.
function remainingDriveBytes(profile: QuarkProfile | null): number | null {
  if (!profile || !Number.isFinite(profile.total_bytes) || profile.total_bytes <= 0 ||
      !Number.isFinite(profile.used_bytes) || profile.used_bytes < 0) return null;
  return Math.max(0, profile.total_bytes - profile.used_bytes);
}

function formatStoragePct(bytes: number, capacity: number): string {
  if (capacity <= 0 || bytes <= 0) return '0.0%';
  const ratio = bytes / capacity * 100;
  return ratio < 0.1 ? '<0.1%' : ratio.toFixed(1) + '%';
}

function CredentialQrPanel({
  img,
  alt,
  status,
  spinning,
  title,
  spinClass,
  onRefresh,
  onClose,
  refreshing,
}: {
  img: string;
  alt: string;
  status: string;
  spinning: boolean;
  title: string;
  spinClass: string;
  onRefresh: () => void;
  onClose: () => void;
  refreshing: boolean;
}) {
  return (
    <motion.div
      initial={{ opacity: 0, height: 0, scale: 0.98 }}
      animate={{ opacity: 1, height: 'auto', scale: 1 }}
      exit={{ opacity: 0, height: 0, scale: 0.98 }}
      transition={{ type: 'spring', stiffness: 360, damping: 30 }}
      className="overflow-hidden"
    >
      <div className="rounded-xl bg-black/[0.03] dark:bg-white/[0.04] p-3 flex flex-col items-center gap-3">
        {img && (
          <img src={img} alt={alt} className="w-32 h-32 rounded-xl bg-white p-1.5 shadow-sm shrink-0" />
        )}
        <div className="w-full text-center space-y-1.5">
          <div className={`text-[12px] font-semibold flex items-center justify-center gap-2`}>
            {spinning && <Loader2 className={`w-3.5 h-3.5 animate-spin ${spinClass}`} />}
            {title}
          </div>
          {status && <p className="text-[11px] text-[var(--text-secondary)] leading-relaxed">{status}</p>}
          <div className="flex items-center justify-center gap-2 pt-0.5">
            <MacButton size="sm" onClick={onRefresh} disabled={refreshing}>
              <RefreshCw className={`w-3.5 h-3.5 ${refreshing ? 'animate-spin' : ''}`} />
              刷新
            </MacButton>
            <MacButton size="sm" onClick={onClose}>
              <X className="w-3.5 h-3.5" />
              关闭
            </MacButton>
          </div>
        </div>
      </div>
    </motion.div>
  );
}

function formatCacheUpdatedAt(ts?: number): string {
  if (!ts || ts <= 0) return '';
  const ms = ts > 1e12 ? ts : ts * 1000;
  const d = new Date(ms);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleString('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
}

const CACHE_SCOPE_LABELS: Record<CacheClearScope, string> = {
  search: '搜片缓存',
  douban: '豆瓣榜单缓存',
  posters: '海报图片缓存',
  subtitles: '在线字幕缓存',
};

export const SettingsView: React.FC<SettingsViewProps> = ({ onNotify, onAccessPolicyChanged, onSessionsInvalidated }) => {
  const [subTab, setSubTab] = useState<'system' | 'users' | 'logs' | 'schedule'>('system');
  const [systemCategory, setSystemCategory] = useState<'cloud' | 'metadata' | 'storage' | 'access' | 'search' | 'playback'>('cloud');
  const [settings, setSettings] = useState<SettingsResponse | null>(null);
  const [profile, setProfile] = useState<QuarkProfile | null>(null);
  const [profile115, setProfile115] = useState<QuarkProfile | null>(null);

  const [sourceOrder, setSourceOrder] = useState<string[]>([]);
  const [sourceStatus, setSourceStatus] = useState<ScraperSources | null>(null);
  const [checkingSources, setCheckingSources] = useState(false);
  const sourceNames: Record<string, string> = { fnos: '飞牛影视', tmdb: 'TMDB', douban: '豆瓣' };

  const checkSources = async (refresh = false) => {
    setCheckingSources(true);
    try {
      setSourceStatus(await (refresh ? api.checkScraperSources() : api.scraperSources()));
    } catch {
      onNotify('读取刮削源状态失败', 'error');
    } finally {
      setCheckingSources(false);
    }
  };

  function moveSource(index: number, offset: number) {
    const next = [...sourceOrder];
    next.splice(index + offset, 0, next.splice(index, 1)[0]);
    setSourceOrder(next);
  }

  const [fnosMediaUrl, setFnosMediaUrl] = useState('');
  const [fnosCookie, setFnosCookie] = useState('');
  const [clearingFnosCookie, setClearingFnosCookie] = useState(false);
  const [awaitingFnosOAuth, setAwaitingFnosOAuth] = useState(false);
  const [fnosSyncing, setFnosSyncing] = useState(false);
  const [tmdbApiKey, setTmdbApiKey] = useState('');
  const [tmdbApiHost, setTmdbApiHost] = useState('https://api.themoviedb.org');
  const [tmdbImageHost, setTmdbImageHost] = useState('https://image.tmdb.org');
  const [tmdbLanguage, setTmdbLanguage] = useState('zh-CN');
  const [tmdbProxy, setTmdbProxy] = useState('');
  const [testingProxy, setTestingProxy] = useState(false);
  const [pansouProxy, setPansouProxy] = useState('');
  const [tgChannels, setTgChannels] = useState<TelegramChannelTag[]>([]);
  const [danmuEnabled, setDanmuEnabled] = useState(true);
  const [danmuProxy, setDanmuProxy] = useState('');
  const [danmuMergeSources, setDanmuMergeSources] = useState(true);
  const [danmuSources, setDanmuSources] = useState<DanmakuSourceInfo[]>([]);
  const [danmuSourceModes, setDanmuSourceModes] = useState<Record<string, string>>({});
  const [danmuSourceTestResults, setDanmuSourceTestResults] = useState<Record<string, DanmakuSourceTestResult>>({});
  const [testingDanmuSources, setTestingDanmuSources] = useState(false);
  const [autoFind, setAutoFind] = useState(false);
  const [proxyFallbackEnabled, setProxyFallbackEnabled] = useState(false);
  const [logRetentionDays, setLogRetentionDays] = useState('14');
  const [allowRegister, setAllowRegister] = useState(false);
  const [requireLogin, setRequireLogin] = useState(false);
  const [guestSearchEnabled, setGuestSearchEnabled] = useState(true);
  const [tmpQuarkPath, setTmpQuarkPath] = useState('/_MoonCast_Tmp');
  const [libraryQuarkPath, setLibraryQuarkPath] = useState('/MoonCast_Library');
  const [guestHourlyLimit, setGuestHourlyLimit] = useState('3');
  const [guestDailyLimit, setGuestDailyLimit] = useState('8');
  const [guestMaxConcurrent, setGuestMaxConcurrent] = useState('1');
  const [guestMaxResolution, setGuestMaxResolution] = useState('4k');
  const [previewCacheHours, setPreviewCacheHours] = useState('72');
  const [previewCacheCustomMode, setPreviewCacheCustomMode] = useState(false);
  const [previewCacheMaxGB, setPreviewCacheMaxGB] = useState('500');
  const [previewCleanupInterval, setPreviewCleanupInterval] = useState('2');
  const [historyMaxEntries, setHistoryMaxEntries] = useState('500');
  const [historyRetentionDays, setHistoryRetentionDays] = useState('0');
  const [historyCleanupInterval, setHistoryCleanupInterval] = useState('1440');
  const [savingSys, setSavingSys] = useState(false);

  const [cookieQrToken, setCookieQrToken] = useState('');
  const [cookieQrImg, setCookieQrImg] = useState('');
  const [cookieQrStatus, setCookieQrStatus] = useState('');
  const [cookieQrLoading, setCookieQrLoading] = useState(false);
  const [cookie115QrToken, setCookie115QrToken] = useState('');
  const [cookie115QrImg, setCookie115QrImg] = useState('');
  const [cookie115QrStatus, setCookie115QrStatus] = useState('');
  const [cookie115QrLoading, setCookie115QrLoading] = useState(false);

  const [qrToken, setQrToken] = useState('');
  const [qrImg, setQrImg] = useState('');
  const [qrStatus, setQrStatus] = useState('');
  const [tvQrLoading, setTvQrLoading] = useState(false);

  const [users, setUsers] = useState<AdminUser[]>([]);
  const [newUsername, setNewUsername] = useState('');
  const [newDisplay, setNewDisplay] = useState('');
  const [newUserPwd, setNewUserPwd] = useState('');
  const [newUserRole, setNewUserRole] = useState<'user' | 'admin'>('user');
  const [resetPwdUser, setResetPwdUser] = useState<AdminUser | null>(null);

  const [cacheStats, setCacheStats] = useState<AdminCacheStats | null>(null);
  const [loadingCacheStats, setLoadingCacheStats] = useState(false);
  const [clearingScope, setClearingScope] = useState<CacheClearScope | null>(null);
  const [confirmClearScope, setConfirmClearScope] = useState<CacheClearScope | null>(null);

  const [cloudStats, setCloudStats] = useState<CloudStorageStats | null>(null);
  const [cloudStatsError, setCloudStatsError] = useState(false);
  const [detailProvider, setDetailProvider] = useState<StorageProvider>('quark');
  const [detailScope, setDetailScope] = useState<AdminStorageScope | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [previewDetails, setPreviewDetails] = useState<AdminPreviewSessionDetail[]>([]);
  const [libraryDetails, setLibraryDetails] = useState<AdminLibraryStorageItem[]>([]);
  const [libraryFilter, setLibraryFilter] = useState<'all' | 'movie' | 'tv'>('all');
  const [destroyingSid, setDestroyingSid] = useState<string | null>(null);

  const openStorageDetail = async (scope: AdminStorageScope, provider: StorageProvider = detailProvider) => {
    setDetailProvider(provider);
    setDetailScope(scope);
    if (scope === 'library') {
      setLibraryFilter('all');
    }
    setDetailLoading(true);
    try {
      const res = await api.getAdminStorageDetails(scope, provider);
      if (scope === 'library') {
        setLibraryDetails((res.items || []) as AdminLibraryStorageItem[]);
      } else {
        setPreviewDetails((res.items || []) as AdminPreviewSessionDetail[]);
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '获取明细失败', 'error');
    } finally {
      setDetailLoading(false);
    }
  };

  const handleForceDestroySession = async (sessionId: string) => {
    setDestroyingSid(sessionId);
    try {
      await api.forceDestroyPreview(sessionId);
      setPreviewDetails((prev) => prev.filter((item) => item.id !== sessionId));
      onNotify('已强制清理该缓存会话');
      void loadCacheStats(false);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '强制清理失败', 'error');
    } finally {
      setDestroyingSid(null);
    }
  };

  useEffect(() => {
    if (!detailScope) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setDetailScope(null);
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [detailScope]);

  const loadCacheStats = async (notifyOnError = false) => {
    setLoadingCacheStats(true);
    try {
      const res = await api.getAdminCacheStats();
      setCacheStats(res);
      setCloudStats(res);
      setCloudStatsError(false);
    } catch (err: unknown) {
      if (notifyOnError) {
        onNotify(err instanceof Error ? err.message : '加载缓存统计失败', 'error');
      }
    } finally {
      setLoadingCacheStats(false);
    }
  };

  const handleClearCache = async (scope: CacheClearScope) => {
    setClearingScope(scope);
    setConfirmClearScope(null);
    try {
      const res = await api.clearAdminCache(scope);
      if (res?.stats) {
        setCacheStats(res.stats);
      } else {
        void loadCacheStats(false);
      }
      onNotify(`已清空${CACHE_SCOPE_LABELS[scope]}`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : `清空${CACHE_SCOPE_LABELS[scope]}失败`, 'error');
    } finally {
      setClearingScope(null);
    }
  };

  const load = async () => {
    try {
      const [s, uList] = await Promise.all([
        api.getSettings(),
        api.adminListUsers(),
      ]);
      setSettings(s);
      setSourceOrder(s.scraper_source_order ?? ['douban', 'fnos', 'tmdb']);
      void checkSources();
      setFnosMediaUrl(s.fnos_media_url || '');
      setTmdbApiHost(s.tmdb_api_host || 'https://api.themoviedb.org');
      setTmdbImageHost(s.tmdb_image_host || 'https://image.tmdb.org');
      setTmdbLanguage(s.tmdb_language || 'zh-CN');
      setTmdbProxy(s.tmdb_proxy_url || '');
      setPansouProxy(s.pansou_proxy || '');
      {
        const enabled = s.pansou_channels || [];
        const known = (s.pansou_known_channels && s.pansou_known_channels.length > 0)
          ? s.pansou_known_channels
          : enabled;
        const on = new Set(enabled);
        setTgChannels(known.map((name) => ({ name, enabled: on.has(name) })));
      }
      setDanmuEnabled(s.danmu_enabled !== false);
      setDanmuProxy(s.danmu_proxy_url || '');
      setDanmuMergeSources(s.danmu_merge_sources !== false);
      setDanmuSources(s.danmu_sources || []);
      setDanmuSourceModes(s.danmu_source_modes || {});
      setDanmuSourceTestResults({});
      setAutoFind(s.track_auto_find_enabled === true);
      setProxyFallbackEnabled(s.proxy_fallback_enabled === true);
      setLogRetentionDays(s.log_retention_days || '14');
      setAllowRegister(s.allow_register);
      setRequireLogin(Boolean(s.require_login));
      setGuestSearchEnabled(s.guest_search_enabled !== false);
      setTmpQuarkPath(s.tmp_quark_path || '/_MoonCast_Tmp');
      setLibraryQuarkPath(s.library_quark_path || '/MoonCast_Library');
      setGuestHourlyLimit(s.guest_hourly_limit || '3');
      setGuestDailyLimit(s.guest_daily_limit || '8');
      setGuestMaxConcurrent(s.guest_max_concurrent || '1');
      setGuestMaxResolution(s.guest_max_resolution || '4k');
      const rawHoursTrimmed =
        s.preview_cache_hours == null ? '' : String(s.preview_cache_hours).trim();
      const rawHours = rawHoursTrimmed !== '' ? rawHoursTrimmed : '72';
      const isPresetHours = (PREVIEW_CACHE_HOUR_PRESETS as readonly string[]).includes(rawHours);
      setPreviewCacheHours(rawHours);
      setPreviewCacheCustomMode(!isPresetHours);
      setPreviewCacheMaxGB(s.preview_cache_max_gb || '500');
      setPreviewCleanupInterval(s.preview_cleanup_interval_minutes || '2');
      setHistoryMaxEntries(s.history_max_entries || '500');
      setHistoryRetentionDays(s.history_retention_days || '0');
      setHistoryCleanupInterval(s.history_cleanup_interval_minutes || '1440');
      setUsers(uList || []);
      if (s.has_quark_cookie) {
        api.getQuarkProfile().then(setProfile).catch(() => {});
      }
      if (s.has_115_cookie) {
        api.get115Profile().then(setProfile115).catch(() => {});
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '加载管理设置失败', 'error');
    }
  };

  useEffect(() => {
    load();
    loadCacheStats();
  }, []);

  // Poll only the lightweight database-backed cloud counters while visible.
  // Quota uses the existing authenticated profile API at entry, and on demand.
  useEffect(() => {
    if (subTab !== 'system' || systemCategory !== 'storage') return;
    let stopped = false;
    let busy = false;
    const refresh = async () => {
      if (stopped || busy || document.hidden) return;
      busy = true;
      try {
        const stats = await api.getAdminCloudStorageStats();
        if (!stopped) { setCloudStats(stats); setCloudStatsError(false); }
      } catch {
        if (!stopped) setCloudStatsError(true);
      } finally { busy = false; }
    };
    void refresh();
    const timer = window.setInterval(refresh, 15000);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      stopped = true;
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [subTab, systemCategory]);

  const readBrowserFnosCookie = () => {
    if (typeof document === 'undefined') return '';
    for (const part of document.cookie.split(';')) {
      const idx = part.indexOf('=');
      if (idx <= 0) continue;
      const k = part.slice(0, idx).trim();
      if (k.toLowerCase() === 'trim-mc-token') {
        return decodeURIComponent(part.slice(idx + 1).trim());
      }
    }
    return '';
  };

  const handleSyncFnosCookie = async (silent = false) => {
    if (fnosSyncing) return;
    setFnosSyncing(true);
    try {
      const browserTok = readBrowserFnosCookie();
      const res = await api.syncFnosCookie(browserTok || undefined);
      setAwaitingFnosOAuth(false);
      setFnosCookie('');
      setSourceStatus(res.sources);
      onNotify(`飞牛 Cookie 自动同步成功 (${res.fnos_cookie_preview})`);
      await load();
    } catch (err: unknown) {
      if (!silent) {
        onNotify(err instanceof Error ? err.message : '自动同步飞牛 Cookie 失败，请手动粘贴', 'error');
      }
    } finally {
      setFnosSyncing(false);
    }
  };

  const handleJumpFnosOAuth = async () => {
    try {
      const info = await api.getFnosOAuthURL();
      const win = window.open(info.authorize_url, '_blank');
      setAwaitingFnosOAuth(true);
      if (!win) {
        window.location.href = info.authorize_url;
        return;
      }
      onNotify(
        info.same_host_hint
          ? '已打开飞牛授权页：点击「授权」完成登录后切回本页面，将自动同步 Cookie'
          : '已打开飞牛授权页；因与当前访问域名不同，授权后请复制 Trim-MC-token 粘贴保存'
      );
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '生成飞牛授权链接失败', 'error');
    }
  };

  useEffect(() => {
    if (!awaitingFnosOAuth) return;
    const onReturn = () => {
      if (document.visibilityState === 'hidden') return;
      void handleSyncFnosCookie(true);
    };
    window.addEventListener('focus', onReturn);
    document.addEventListener('visibilitychange', onReturn);
    return () => {
      window.removeEventListener('focus', onReturn);
      document.removeEventListener('visibilitychange', onReturn);
    };
  }, [awaitingFnosOAuth]);

  useEffect(() => {
    if (!cookieQrToken) return;
    let cancelled = false;
    let timer: number | undefined;
    const pollOnce = async () => {
      try {
        const r = await api.pollCookieQR(cookieQrToken);
        if (cancelled) return;
        if (r.status === 'confirmed') {
          setCookieQrToken('');
          setCookieQrImg('');
          setCookieQrStatus('');
          if (r.profile) setProfile(r.profile);
          onNotify(r.message || '扫码登录成功，夸克 Cookie 已更新');
          load();
          return;
        }
        if (r.status === 'expired' || r.status === 'failed') {
          const msg = r.message || '二维码已失效，请点击刷新重新获取';
          setCookieQrStatus(msg);
          setCookieQrToken('');
          onNotify(msg, 'error');
          return;
        }
      } catch (err: unknown) {
        if (cancelled) return;
        setCookieQrStatus(err instanceof Error ? err.message : '轮询扫码状态失败，请重试');
      }
      if (!cancelled) {
        timer = window.setTimeout(pollOnce, 2000);
      }
    };
    timer = window.setTimeout(pollOnce, 2000);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [cookieQrToken]);

  useEffect(() => {
    if (!cookie115QrToken) return;
    let cancelled = false;
    let timer: number | undefined;
    const pollOnce = async () => {
      try {
        const r = await api.poll115CookieQR(cookie115QrToken);
        if (cancelled) return;
        if (r.status === 'confirmed') {
          setCookie115QrToken('');
          setCookie115QrImg('');
          setCookie115QrStatus('');
          if (r.profile) setProfile115(r.profile);
          onNotify(r.message || '扫码登录成功，115 Cookie 已更新');
          load();
          return;
        }
        if (r.status === 'expired' || r.status === 'failed') {
          const msg = r.message || '二维码已失效，请点击刷新重新获取';
          setCookie115QrStatus(msg);
          setCookie115QrToken('');
          onNotify(msg, 'error');
          return;
        }
        if (r.message) setCookie115QrStatus(r.message);
      } catch (err: unknown) {
        if (cancelled) return;
        setCookie115QrStatus(err instanceof Error ? err.message : '轮询扫码状态失败，请重试');
      }
      if (!cancelled) {
        timer = window.setTimeout(pollOnce, 2000);
      }
    };
    timer = window.setTimeout(pollOnce, 2000);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [cookie115QrToken]);

  useEffect(() => {
    if (!qrToken) return;
    let cancelled = false;
    let timer: number | undefined;
    const pollOnce = async () => {
      try {
        const r = await api.pollQuarkTVQR(qrToken);
        if (cancelled) return;
        if (r.status === 'confirmed') {
          setQrToken('');
          setQrImg('');
          setQrStatus('');
          onNotify('夸克 TV 4K 凭证绑定成功');
          load();
          return;
        }
        if (r.status === 'expired' || r.status === 'failed') {
          const msg = r.message || '二维码已失效，请重新获取';
          setQrStatus(msg);
          setQrToken('');
          onNotify(msg, 'error');
          return;
        }
      } catch (err: unknown) {
        if (cancelled) return;
        setQrStatus(err instanceof Error ? err.message : '轮询 TV 扫码失败，请重试');
      }
      if (!cancelled) {
        timer = window.setTimeout(pollOnce, 2000);
      }
    };
    timer = window.setTimeout(pollOnce, 2000);
    return () => {
      cancelled = true;
      if (timer !== undefined) window.clearTimeout(timer);
    };
  }, [qrToken]);

  const handleDriveEnabled = async (field: 'quark_enabled' | 'pan115_enabled', next: boolean) => {
    const prev = settings;
    setSettings((s) => (s ? { ...s, [field]: next } : s));
    try {
      await api.updateSettings({ [field]: next });
      onNotify(
        next
          ? field === 'quark_enabled'
            ? '已启用夸克搜片与转存'
            : '已启用 115 搜片与转存'
          : field === 'quark_enabled'
            ? '已关闭夸克搜片与转存'
            : '已关闭 115 搜片与转存'
      );
    } catch (err: unknown) {
      setSettings(prev);
      onNotify(err instanceof Error ? err.message : '更新网盘开关失败', 'error');
    }
  };

  const handleTVPref = async (res: string, dolby: boolean) => {
    try {
      const st = await api.updateQuarkTV(res, dolby);
      setSettings((prev) => (prev ? { ...prev, quarktv: st } : prev));
      onNotify('夸克 TV 画质偏好已更新');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '更新失败', 'error');
    }
  };

  const handleStartCookieQR = async () => {
    if (cookieQrLoading) return;
    setCookieQrLoading(true);
    try {
      const res = await api.startCookieQR();
      setCookieQrToken(res.token);
      setCookieQrImg(res.qr_image);
      setCookieQrStatus('请使用夸克 App 扫码并确认网页登录');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '获取 Cookie 登录二维码失败', 'error');
    } finally {
      setCookieQrLoading(false);
    }
  };

  const handleStart115CookieQR = async () => {
    if (cookie115QrLoading) return;
    setCookie115QrLoading(true);
    try {
      const res = await api.start115CookieQR();
      setCookie115QrToken(res.token);
      setCookie115QrImg(res.qr_image);
      setCookie115QrStatus('请使用 115 App 扫码并确认网页登录');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '获取 115 登录二维码失败', 'error');
    } finally {
      setCookie115QrLoading(false);
    }
  };

  const handleStartQR = async () => {
    if (tvQrLoading) return;
    setTvQrLoading(true);
    try {
      const res = await api.startQuarkTVQR();
      setQrToken(res.token);
      setQrImg(res.qr_image);
      setQrStatus('请使用夸克 App 扫码授权 TV 4K 播控');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '获取 TV 二维码失败', 'error');
    } finally {
      setTvQrLoading(false);
    }
  };



  const [updateModalOpen, setUpdateModalOpen] = useState(false);
  const [updateChecking, setUpdateChecking] = useState(false);
  const [updateInfo, setUpdateInfo] = useState<Awaited<ReturnType<typeof api.checkSystemUpdate>> | null>(null);
  const [selectedNode, setSelectedNode] = useState('auto');
  const [nodeList, setNodeList] = useState<Array<{ id: string; name: string; latency_ms: number; ok: boolean }>>([]);
  const [probingNodes, setProbingNodes] = useState(false);
  const [updating, setUpdating] = useState(false);
  const [updatePct, setUpdatePct] = useState(0);
  const [updateLogs, setUpdateLogs] = useState<string[]>([]);
  const [showUpdateLogs, setShowUpdateLogs] = useState(false);
  const [updateStatusText, setUpdateStatusText] = useState('');

  const [job,setJob] = useState<UpdateJob|null>(null);
  const [showRemoteNotes,setShowRemoteNotes] = useState(false);
  const [checkFailed,setCheckFailed] = useState(false);
  const [runningVersion, setRunningVersion] = useState('');
  const displayCurrent = updateInfo?.current_version || runningVersion;
  const localNotes = updateInfo?.current_notes || (checkFailed ? bundledCurrent?.notes : '');
  const remoteNotes = updateInfo?.notes
    || (updateInfo && updateInfo.latest_version === bundledPrevious?.version ? bundledPrevious?.notes : '')
    || (checkFailed ? bundledPrevious?.notes : '');
  const visibleNotes = showRemoteNotes ? remoteNotes : localNotes;
  const sequence = React.useRef(0);
  useEffect(() => {
    let cancelled = false;
    void api.health().then((h) => {
      if (!cancelled && h.version) setRunningVersion(h.version);
    }).catch(() => {});
    return () => { cancelled = true; };
  }, []);
  const checkVersion = async (node:string) => {
    const seq = ++sequence.current;
    setUpdateChecking(true);
    setCheckFailed(false);
    setShowRemoteNotes(true);
    try {
      const info = await api.checkSystemUpdate(node);
      if(seq===sequence.current) {setUpdateInfo(info);setShowRemoteNotes(!!info.notes || !info.current_notes);}
    } catch (err: unknown) {
      if(seq!==sequence.current) return;
      setCheckFailed(true);
      onNotify(err instanceof Error ? err.message : '检查更新失败', 'error');
    } finally {
      if(seq===sequence.current) setUpdateChecking(false);
    }
  };
  const openSystemUpdate = () => {
    setUpdateModalOpen(true);
    void checkVersion(selectedNode);
  };

  const [pollKey,setPollKey] = useState('');
  useEffect(()=>{
    if(!updateModalOpen) return;
    let closed=false;
    let timer:number|undefined;
    let attempts=0;
    let restarting=false;
    let target='';
    const tick=async()=>{
      try {
        const current=await api.updateJob();
        if(closed || !current.job_id) return;
        if(pollKey && current.job_id!==pollKey && updating) return;
        setJob(current);
        setUpdateLogs(current.logs || []);
        target=current.target_version;
        const stage=current.stage;
        const text:Record<string,string>={checking:'正在核对校验信息',connecting:'正在连接下载节点',download:'正在下载更新包',verifying:'正在校验 SHA-256',installing:'正在解压与替换',restarting:'正在等待服务重启',success:'正在核对运行版本',failed:'更新失败'};
        setUpdateStatusText(stage==='failed' ? current.logs?.at(-1)||'升级未完成' : text[stage]);
        if(stage==='failed'){setUpdating(false);setShowUpdateLogs(true);return}
        setUpdating(true);
        setUpdatePct(current.total_bytes ? Math.min(100,Math.floor(100*current.downloaded_bytes/current.total_bytes)):0);
        restarting=stage==='restarting'||stage==='success';
        if(restarting){
          const health=await api.health();
          if(closed) return;
          if(health.status==='ok'&&health.version===target){
            setUpdatePct(100);setUpdating(false);
            setUpdateStatusText(`已升级至 v${target}，服务运行正常`);
            setUpdateInfo(old=>old?{...old,current_version:target,current_build:old.latest_build,has_update:false,can_apply:false}:old);
            return;
          }
        } else attempts=0;
      } catch {
        if(closed) return;
        setUpdateStatusText('正在重新连接更新服务…');
      }
      if(++attempts>60){
        setUpdating(false);
        setUpdateStatusText(restarting?`未确认 v${target} 启动，请检查服务`:'连接中断，请重新打开更新窗口');
        return;
      }
      if(!closed) timer=window.setTimeout(tick,1000);
    };
    void tick();
    return ()=>{closed=true;window.clearTimeout(timer)};
  },[updateModalOpen,pollKey]);

  const handleProbeNodes = async () => {
    setProbingNodes(true);
    try {
      const res = await api.probeUpdateNodes();
      setNodeList(res.nodes || []);
      onNotify('已完成更新节点延迟测速');
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '测速失败', 'error');
    } finally {
      setProbingNodes(false);
    }
  };

  const handleApplyUpdate = async () => {
    if(!updateInfo?.can_apply || updating) return;
    setUpdating(true);setShowUpdateLogs(true);setUpdatePct(0);setJob(null);
    setUpdateStatusText('正在核对校验信息');setUpdateLogs([]);
    try {
      const current=await api.startUpdate(selectedNode,updateInfo.latest_version,updateInfo.expected_sha256 || '');
      setPollKey(current.job_id);
    }catch(err){
      setUpdating(false);setUpdateStatusText(err instanceof Error?err.message:'启动失败');
    }
  };

  const handleTestProxy = async () => {
    setTestingProxy(true);
    try {
      const res = await api.testProxy(pansouProxy.trim());
      onNotify(`${res.message || "代理连通正常"}（耗时 ${res.elapsed_ms} ms）`);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : "代理连通性测试失败", "error");
    } finally {
      setTestingProxy(false);
    }
  };

  const setDanmuSourceMode = (id: string, mode: string) => {
    setDanmuSourceModes((prev) => ({ ...prev, [id]: mode }));
    setDanmuSourceTestResults((prev) => {
      if (!(id in prev)) return prev;
      const next = { ...prev };
      delete next[id];
      return next;
    });
  };

  const handleTestDanmakuSources = async () => {
    setTestingDanmuSources(true);
    try {
      const res = await api.testDanmakuSources();
      const results = res.results || [];
      const map: Record<string, DanmakuSourceTestResult> = {};
      let ok = 0;
      for (const r of results) {
        map[r.id] = r;
        if (r.ok) ok++;
      }
      setDanmuSourceTestResults(map);
      if (ok === results.length) {
        onNotify(`全部 ${results.length} 个弹幕源连接正常（耗时 ${res.elapsed_ms} ms）`);
      } else {
        onNotify(`${ok}/${results.length} 个弹幕源连接正常，其余源测试失败`, 'error');
      }
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '弹幕源连接测试失败', 'error');
    } finally {
      setTestingDanmuSources(false);
    }
  };

  const handleSaveSys = async (e: React.FormEvent) => {
    e.preventDefault();
    const parsedHours = Number(previewCacheHours);
    const normalizedPreviewHours =
      previewCacheHours.trim() !== '' && Number.isFinite(parsedHours)
        ? String(Math.max(0, Math.min(720, Math.round(parsedHours))))
        : '72';
    setSavingSys(true);
    try {
      const res = await api.updateSettings({
        scraper_source_order: sourceOrder,
        fnos_media_url: fnosMediaUrl,
        fnos_cookie: fnosCookie.trim() || undefined,
        tmdb_api_key: tmdbApiKey.trim() || undefined,
        tmdb_api_host: tmdbApiHost,
        tmdb_image_host: tmdbImageHost,
        tmdb_language: tmdbLanguage,
        tmdb_proxy_url: tmdbProxy,
        pansou_proxy: pansouProxy,
        pansou_known_channels: tgChannels.map((ch) => ch.name),
        pansou_channels: tgChannels.filter((ch) => ch.enabled).map((ch) => ch.name),
        danmu_enabled: danmuEnabled,
        danmu_proxy_url: danmuProxy,
        danmu_merge_sources: danmuMergeSources,
        danmu_source_modes: danmuSourceModes,
        proxy_fallback_enabled: proxyFallbackEnabled,
        track_auto_find_enabled: autoFind,
        log_retention_days: logRetentionDays,
        allow_register: allowRegister,
        require_login: requireLogin,
        guest_search_enabled: guestSearchEnabled,
        tmp_quark_path: tmpQuarkPath,
        library_quark_path: libraryQuarkPath,
        guest_hourly_limit: guestHourlyLimit,
        guest_daily_limit: guestDailyLimit,
        guest_max_concurrent: guestMaxConcurrent,
        guest_max_resolution: guestMaxResolution,
        preview_cache_hours: normalizedPreviewHours,
        preview_cache_max_gb: previewCacheMaxGB,
        preview_cleanup_interval_minutes: previewCleanupInterval,
        history_max_entries: historyMaxEntries,
        history_retention_days: historyRetentionDays,
        history_cleanup_interval_minutes: historyCleanupInterval,
      });
      setFnosCookie('');
      setTmdbApiKey('');
      if (res?.relogin_required) {
        onNotify('已开启强制登录，全员登录凭证已重置，请重新登录');
        onSessionsInvalidated?.();
        return;
      }
      onNotify('系统配置已保存');
      onAccessPolicyChanged?.();
      await load();
      void checkSources(true);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '保存失败', 'error');
    } finally {
      setSavingSys(false);
    }
  };

  const handleCleanupTmp = async () => {
    try {
      const res = await api.cleanupTmp();
      onNotify(`已彻底清理 ${res.cleaned} 项临时预览文件（含回收站）`);
      void loadCacheStats(false);
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '清理失败', 'error');
    }
  };

  const handleCreateUser = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!newUsername.trim() || !newUserPwd.trim()) return;
    try {
      await api.adminCreateUser({
        username: newUsername.trim(),
        display_name: newDisplay.trim(),
        password: newUserPwd,
        role: newUserRole,
      });
      setNewUsername('');
      setNewDisplay('');
      setNewUserPwd('');
      onNotify('用户已创建');
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '创建用户失败', 'error');
    }
  };

  const toggleDisableUser = async (u: AdminUser) => {
    try {
      await api.adminPatchUser(u.id, { disabled: !u.disabled });
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '操作失败', 'error');
    }
  };

  const toggleUserRole = async (u: AdminUser) => {
    try {
      await api.adminPatchUser(u.id, { role: u.role === 'admin' ? 'user' : 'admin' });
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '修改角色失败', 'error');
    }
  };

  const removeUser = async (u: AdminUser) => {
    try {
      await api.adminDeleteUser(u.id);
      onNotify(`已删除用户 ${u.username}`);
      load();
    } catch (err: unknown) {
      onNotify(err instanceof Error ? err.message : '删除失败', 'error');
    }
  };

  if (!settings) {
    return (
      <div className="py-20 flex justify-center">
        <Loader2 className="w-6 h-6 animate-spin text-[#2563EB]" />
      </div>
    );
  }

  return (
    <div className="max-w-7xl mx-auto pb-16 space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-[20px] font-semibold">系统管理</h2>
        </div>

        <div className="flex flex-wrap items-center gap-2 max-w-full">
          <MacButton size="sm" onClick={openSystemUpdate}>
            <Download className="w-3.5 h-3.5 text-[#2563EB]" />
            系统更新
          </MacButton>
        </div>
      </div>

      <div className="grid grid-cols-1 lg:grid-cols-[180px_minmax(0,1fr)] gap-4 items-start">
        <nav aria-label="管理分类" className="flex lg:flex-col gap-1 overflow-x-auto lg:sticky lg:top-20 pb-1 lg:pb-0">
          {([{id:'cloud',label:'网盘账户'}, {id:'metadata',label:'影视元数据'}, {id:'search',label:'搜索服务'}, {id:'playback',label:'播放与弹幕'}, {id:'storage',label:'存储与缓存'}, {id:'access',label:'访问权限'}] as const).map(item => (
            <button key={item.id} type="button" aria-current={subTab === 'system' && systemCategory === item.id ? 'page' : undefined} onClick={() => { setSystemCategory(item.id); setSubTab('system'); }} className={`px-3 py-2 rounded-lg text-[13px] whitespace-nowrap text-left cursor-pointer ${subTab === 'system' && systemCategory === item.id ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] font-semibold' : 'text-[var(--text-secondary)] hover:bg-[var(--surface-subtle)]'}`}>{item.label}</button>
          ))}
          {([{id:'schedule',label:'自动追更'}, {id:'users',label:'用户管理'}, {id:'logs',label:'运行日志'}] as const).map(item => (
            <button key={item.id} type="button" aria-current={subTab === item.id ? 'page' : undefined} onClick={() => setSubTab(item.id)} className={`px-3 py-2 rounded-lg text-[13px] whitespace-nowrap text-left cursor-pointer ${subTab === item.id ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] font-semibold' : 'text-[var(--text-secondary)] hover:bg-[var(--surface-subtle)]'}`}>{item.label}</button>
          ))}
        </nav>
        <div className="min-w-0">
      <AnimatePresence mode="wait">
        {subTab === 'system' ? (
          <motion.div
            key="admin-system"
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -8 }}
            transition={{ type: 'spring', stiffness: 380, damping: 32 }}
            className="space-y-4"
          >
            {settings.quark_enabled !== false && (!settings.has_quark_cookie || settings.quark_cookie_status === 'expired') && (
              <div className="rounded-[20px] border border-rose-500/35 bg-rose-500/10 px-4 py-3.5 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="text-[13px] text-rose-700 dark:text-rose-300 leading-relaxed">
                  <strong>{settings.has_quark_cookie ? '夸克 Cookie 已失效或即将过期' : '尚未登录夸克'}</strong>
                  ：{settings.quark_cookie_reason || '请扫码登录，否则搜片转存、收藏追更与原生 4K 直连将无法使用。'}
                </div>
                <MacButton size="sm" variant="primary" onClick={handleStartCookieQR} disabled={cookieQrLoading} className="shrink-0 self-start sm:self-auto">
                  <QrCode className="w-3.5 h-3.5" />
                  一键扫码登录
                </MacButton>
              </div>
            )}

            <section className={systemCategory === 'cloud' ? "bento-card rounded-xl p-4 sm:p-6 space-y-4" : "hidden"}>
              <div className="flex items-center gap-3">
                <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                  <Key className="w-5 h-5" />
                </div>
                <div className="min-w-0">
                  <h3 className="text-[15px] font-semibold">网盘账户</h3>
                  <p className="text-[12px] text-[var(--text-secondary)]">
                    扫码登录即可，夸克与 115 可单独开关搜片与转存
                  </p>
                </div>
              </div>

              <div className="grid grid-cols-1 lg:grid-cols-3 gap-3">
                <article className="rounded-2xl border border-[var(--border-hairline)] p-3.5 space-y-3">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <div className="w-9 h-9 rounded-xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                        <Key className="w-4 h-4" />
                      </div>
                      <div className="min-w-0">
                        <h4 className="text-[13px] font-semibold">夸克</h4>
                        <p className="text-[11px] text-[var(--text-secondary)]">搜片转存 · 原画直连</p>
                      </div>
                    </div>
                    <MacSwitch
                      checked={settings.quark_enabled !== false}
                      onChange={(v) => handleDriveEnabled('quark_enabled', v)}
                    />
                  </div>
                  {profile ? (
                    <div className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 text-[11px] font-medium">
                      <CheckCircle2 className="w-3 h-3" />
                      {profile.nickname} · {profile.membership}
                    </div>
                  ) : (
                    <p className="text-[11px] text-[var(--text-secondary)]">
                      {settings.quark_enabled === false ? '已关闭' : '未登录，请扫码'}
                    </p>
                  )}
                  {profile && profile.total_bytes > 0 && (
                    <div className="space-y-1">
                      <div className="flex justify-between text-[11px] text-[var(--text-secondary)]">
                        <span>容量</span>
                        <span className="font-medium text-[var(--text-primary)]">
                          {formatBytes(profile.used_bytes)} / {formatBytes(profile.total_bytes)}
                        </span>
                      </div>
                      <div className="h-1.5 rounded-full bg-black/5 dark:bg-white/10 overflow-hidden">
                        <div
                          className="h-full bg-[#2563EB] rounded-full"
                          style={{ width: `${Math.min(100, (profile.used_bytes / profile.total_bytes) * 100)}%` }}
                        />
                      </div>
                    </div>
                  )}
                  <MacButton size="sm" onClick={handleStartCookieQR} disabled={cookieQrLoading} className="w-full justify-center">
                    {cookieQrLoading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <QrCode className="w-3.5 h-3.5" />}
                    {settings.has_quark_cookie ? '重新扫码' : '扫码登录'}
                  </MacButton>
                  <AnimatePresence>
                    {(cookieQrImg || cookieQrStatus) && (
                      <CredentialQrPanel
                        img={cookieQrImg}
                        alt="Quark Cookie QR"
                        status={cookieQrStatus}
                        spinning={Boolean(cookieQrToken)}
                        title="夸克扫码登录"
                        spinClass="text-[#2563EB]"
                        refreshing={cookieQrLoading}
                        onRefresh={handleStartCookieQR}
                        onClose={() => {
                          setCookieQrToken('');
                          setCookieQrImg('');
                          setCookieQrStatus('');
                        }}
                      />
                    )}
                  </AnimatePresence>
                </article>

                <article className="rounded-2xl border border-[var(--border-hairline)] p-3.5 space-y-3">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <div className="w-9 h-9 rounded-xl bg-orange-500/12 text-orange-500 flex items-center justify-center shrink-0">
                        <KeyRound className="w-4 h-4" />
                      </div>
                      <div className="min-w-0">
                        <h4 className="text-[13px] font-semibold">115</h4>
                        <p className="text-[11px] text-[var(--text-secondary)]">搜片转存 · 预览收藏</p>
                      </div>
                    </div>
                    <MacSwitch
                      checked={settings.pan115_enabled !== false}
                      onChange={(v) => handleDriveEnabled('pan115_enabled', v)}
                    />
                  </div>
                  {profile115 ? (
                    <div className="inline-flex items-center gap-1.5 px-2 py-0.5 rounded-full bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 text-[11px] font-medium">
                      <CheckCircle2 className="w-3 h-3" />
                      {profile115.nickname} · {profile115.membership}
                    </div>
                  ) : (
                    <p className="text-[11px] text-[var(--text-secondary)]">
                      {settings.pan115_enabled === false ? '已关闭' : '未登录，请扫码'}
                    </p>
                  )}
                  {settings.pan115_enabled !== false && (!settings.has_115_cookie || settings.pan115_cookie_status === 'expired') && (
                    <p className="text-[11px] text-orange-700 dark:text-orange-300 leading-relaxed">
                      {settings.has_115_cookie
                        ? settings.pan115_cookie_reason || 'Cookie 已失效，请重新扫码。'
                        : '登录后才能转存预览 115 分享'}
                    </p>
                  )}
                  {profile115 && profile115.total_bytes > 0 && (
                    <div className="space-y-1">
                      <div className="flex justify-between text-[11px] text-[var(--text-secondary)]">
                        <span>容量</span>
                        <span className="font-medium text-[var(--text-primary)]">
                          {formatBytes(profile115.used_bytes)} / {formatBytes(profile115.total_bytes)}
                        </span>
                      </div>
                      <div className="h-1.5 rounded-full bg-black/5 dark:bg-white/10 overflow-hidden">
                        <div
                          className="h-full bg-orange-500 rounded-full"
                          style={{ width: `${Math.min(100, (profile115.used_bytes / profile115.total_bytes) * 100)}%` }}
                        />
                      </div>
                    </div>
                  )}
                  <MacButton size="sm" onClick={handleStart115CookieQR} disabled={cookie115QrLoading} className="w-full justify-center">
                    {cookie115QrLoading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <QrCode className="w-3.5 h-3.5" />}
                    {settings.has_115_cookie ? '重新扫码' : '扫码登录'}
                  </MacButton>
                  <AnimatePresence>
                    {(cookie115QrImg || cookie115QrStatus) && (
                      <CredentialQrPanel
                        img={cookie115QrImg}
                        alt="115 Cookie QR"
                        status={cookie115QrStatus}
                        spinning={Boolean(cookie115QrToken)}
                        title="115 扫码登录"
                        spinClass="text-orange-500"
                        refreshing={cookie115QrLoading}
                        onRefresh={handleStart115CookieQR}
                        onClose={() => {
                          setCookie115QrToken('');
                          setCookie115QrImg('');
                          setCookie115QrStatus('');
                        }}
                      />
                    )}
                  </AnimatePresence>
                </article>

                <article className="rounded-2xl border border-[var(--border-hairline)] p-3.5 space-y-3">
                  <div className="flex items-start justify-between gap-2">
                    <div className="flex items-center gap-2.5 min-w-0">
                      <div className="w-9 h-9 rounded-xl bg-amber-500/12 text-amber-500 flex items-center justify-center shrink-0">
                        <Tv className="w-4 h-4" />
                      </div>
                      <div className="min-w-0">
                        <h4 className="text-[13px] font-semibold">夸克 TV</h4>
                        <p className="text-[11px] text-[var(--text-secondary)]">4K 云转码 · 免 Cookie 302</p>
                      </div>
                    </div>
                  </div>
                  <p className="text-[11px] text-[var(--text-secondary)] leading-relaxed">
                    {settings.quarktv.bound
                      ? `已绑定 ${settings.quarktv.tv_nickname || settings.quarktv.tv_uid}`
                      : '扫码后开启网页端多清晰度云转码'}
                  </p>
                  <MacSegmented
                    layoutId="quarktv-res-seg"
                    size="sm"
                    value={settings.quarktv.preferred_resolution || '4k'}
                    onChange={(r) => handleTVPref(r, settings.quarktv.allow_dolby)}
                    options={[
                      { id: '4k', label: '4K' },
                      { id: '2k', label: '2K' },
                      { id: 'super', label: '1080P' },
                    ]}
                  />
                  <div className="inline-flex items-center justify-between gap-2.5 text-[11px] w-full">
                    <span>允许杜比视界</span>
                    <MacSwitch
                      checked={settings.quarktv.allow_dolby}
                      onChange={(v) => handleTVPref(settings.quarktv.preferred_resolution, v)}
                    />
                  </div>
                  <MacButton size="sm" onClick={handleStartQR} disabled={tvQrLoading} className="w-full justify-center">
                    {tvQrLoading ? <Loader2 className="w-3.5 h-3.5 animate-spin" /> : <QrCode className="w-3.5 h-3.5" />}
                    {settings.quarktv.bound ? '重新扫码' : '扫码绑定'}
                  </MacButton>
                  <AnimatePresence>
                    {(qrImg || qrStatus) && (
                      <CredentialQrPanel
                        img={qrImg}
                        alt="QuarkTV QR"
                        status={qrStatus}
                        spinning={Boolean(qrToken)}
                        title="夸克 TV 扫码授权"
                        spinClass="text-amber-500"
                        refreshing={tvQrLoading}
                        onRefresh={handleStartQR}
                        onClose={() => {
                          setQrToken('');
                          setQrImg('');
                          setQrStatus('');
                        }}
                      />
                    )}
                  </AnimatePresence>
                </article>
              </div>
            </section>

            {/* 3. 元数据刮削设置（按来源独立分块，清晰隔离） */}
            <section className={systemCategory === 'metadata' ? "bento-card rounded-xl p-4 sm:p-6 space-y-5" : "hidden"}>
              <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-violet-500/12 text-violet-500 flex items-center justify-center shrink-0">
                    <Film className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">元数据刮削</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      按来源分块配置；保存后立即生效并刷新刮削缓存
                    </p>
                  </div>
                </div>
                <MacButton size="sm" onClick={() => checkSources(true)} disabled={checkingSources}>
                  {checkingSources ? '检测中…' : '重新检测'}
                </MacButton>
              </div>

              {/* 区块一：刮削源优先级 */}
              <div className="rounded-2xl border border-[var(--border-hairline)] p-3.5 sm:p-4 space-y-2.5">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <h4 className="text-sm font-semibold">1. 刮削源优先级</h4>
                  <span className="text-[11px] text-[var(--text-tertiary)]">
                    按上到下顺序优先执行；来源失效或抓不到海报时自动往下顺延（历史记录海报爬取同理）
                  </span>
                </div>
                <div className="space-y-2">
                  {[...sourceOrder, ...Object.keys(sourceNames).filter(id => !sourceOrder.includes(id))].map(id => {
                    const index = sourceOrder.indexOf(id);
                    const status = sourceStatus?.sources.find(s => s.id === id);
                    return (
                      <div key={id} className="subtle-chip rounded-xl px-3 py-2 flex items-center gap-2">
                        <label className="flex items-center gap-3 flex-1 min-w-0 cursor-pointer">
                          <input type="checkbox" className="size-4 shrink-0 accent-blue-500" checked={index >= 0}
                            disabled={index >= 0 && sourceOrder.length === 1}
                            onChange={e => setSourceOrder(e.target.checked ? [...sourceOrder, id] : sourceOrder.filter(v => v !== id))} />
                          <span className="min-w-0 text-sm">
                            <span className="inline-flex items-center gap-1.5 flex-wrap">
                              <span>{sourceNames[id]}</span>
                              {id === 'fnos' && (
                                <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-amber-500/15 text-amber-600 dark:text-amber-400 font-medium">
                                  测试功能 · 随时可能失效
                                </span>
                              )}
                              {index >= 0 && status && !status.available && (
                                <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-red-500/12 text-red-500 font-medium">
                                  已顺延下一源
                                </span>
                              )}
                            </span>
                            <span className="block text-xs text-[var(--text-secondary)]">
                              {!status ? '待检测' : status.reason || '连接正常'}
                            </span>
                          </span>
                        </label>
                        {index >= 0 && (
                          <div className="flex items-center gap-1.5">
                            <button
                              type="button"
                              title="上移"
                              aria-label="上移"
                              className="w-8 h-8 rounded-lg subtle-chip subtle-chip-hover flex items-center justify-center disabled:opacity-30 cursor-pointer disabled:cursor-not-allowed"
                              disabled={index === 0}
                              onClick={() => moveSource(index, -1)}
                            >
                              <ArrowUp className="w-3.5 h-3.5" />
                            </button>
                            <button
                              type="button"
                              title="下移"
                              aria-label="下移"
                              className="w-8 h-8 rounded-lg subtle-chip subtle-chip-hover flex items-center justify-center disabled:opacity-30 cursor-pointer disabled:cursor-not-allowed"
                              disabled={index === sourceOrder.length - 1}
                              onClick={() => moveSource(index, 1)}
                            >
                              <ArrowDown className="w-3.5 h-3.5" />
                            </button>
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </div>

              <form onSubmit={handleSaveSys} className="space-y-4">
                {/* 区块二：飞牛影视授权（测试功能 · 随时可能失效，失败自动按序往下顺延） */}
                <div className="rounded-2xl border border-[var(--border-hairline)] p-3.5 sm:p-4 space-y-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div>
                      <div className="flex items-center gap-2 flex-wrap">
                        <h4 className="text-sm font-semibold">2. 飞牛影视授权</h4>
                        <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-amber-500/15 text-amber-600 dark:text-amber-400 font-medium">
                          测试功能 · 随时可能失效
                        </span>
                      </div>
                      <p className="text-[11px] text-[var(--text-secondary)] mt-0.5">
                        Cookie：{settings.has_fnos_cookie ? `已授权 (${settings.fnos_cookie_preview})` : '未配置（云端免密搜索/详情可用；授权后可取本地海报）'}；飞牛接口属于测试功能，失效或无图时将按上方优先级顺序自动往下顺延到豆瓣 / TMDB。
                      </p>
                    </div>
                    <div className="flex flex-wrap items-center gap-2">
                      <MacButton type="button" size="sm" variant="primary" onClick={() => void handleJumpFnosOAuth()}>
                        跳转飞牛授权获取
                      </MacButton>
                      <MacButton type="button" size="sm" onClick={() => void handleSyncFnosCookie(false)} disabled={fnosSyncing}>
                        {fnosSyncing ? '同步中…' : '读取浏览器 Cookie'}
                      </MacButton>
                      {settings.has_fnos_cookie && (
                        <MacButton
                          type="button"
                          size="sm"
                          disabled={clearingFnosCookie}
                          onClick={async () => {
                            setClearingFnosCookie(true);
                            try {
                              await api.updateSettings({ clear_fnos_cookie: true });
                              setFnosCookie('');
                              onNotify('已清除飞牛 Cookie');
                              await load();
                              void checkSources(true);
                            } catch (err: unknown) {
                              onNotify(err instanceof Error ? err.message : '清除失败', 'error');
                            } finally {
                              setClearingFnosCookie(false);
                            }
                          }}
                        >
                          {clearingFnosCookie ? '清除中' : '清除'}
                        </MacButton>
                      )}
                    </div>
                  </div>
                  {awaitingFnosOAuth && (
                    <p className="text-xs text-[#2563EB] bg-blue-500/8 rounded-xl px-3 py-2">
                      正在等待飞牛授权完成：请在打开的飞牛页面点击「授权」并完成跳转后切回本页（同 IP/域名下将自动抓取 Trim-MC-token），也可点上方「读取浏览器 Cookie」。
                    </p>
                  )}
                  <div className="grid grid-cols-1 sm:grid-cols-2 gap-3">
                    <div>
                      <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">
                        飞牛 Cookie（留空保持不变）
                      </label>
                      <input
                        type="password"
                        value={fnosCookie}
                        onChange={(e) => setFnosCookie(e.target.value)}
                        placeholder={settings.has_fnos_cookie ? settings.fnos_cookie_preview : '自动同步失败时可手动粘贴 Trim-MC-token'}
                        className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                      />
                    </div>
                    <div>
                      <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">
                        本机影视地址（飞牛宿主留空自动探测 :8005）
                      </label>
                      <input
                        type="text"
                        value={fnosMediaUrl}
                        onChange={(e) => setFnosMediaUrl(e.target.value)}
                        placeholder="http://127.0.0.1:8005"
                        className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                      />
                    </div>
                  </div>
                </div>

                {/* 区块三：TMDB 配置 */}
                <div className="rounded-2xl border border-[var(--border-hairline)] p-3.5 sm:p-4 space-y-3">
                  <div>
                    <h4 className="text-sm font-semibold">3. TMDB 配置</h4>
                    <p className="text-[11px] text-[var(--text-secondary)]">
                      API Key：{settings.has_tmdb_key ? `已配置 (${settings.tmdb_api_key_preview})` : '未配置'}
                    </p>
                  </div>
                  <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
                    <div>
                      <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">TMDB API Key（留空保持不变）</label>
                      <input
                        type="password"
                        value={tmdbApiKey}
                        onChange={(e) => setTmdbApiKey(e.target.value)}
                        placeholder={settings.has_tmdb_key ? settings.tmdb_api_key_preview : '填写 v3 API Key'}
                        className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                      />
                    </div>
                    <div>
                      <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">搜索语言</label>
                      <select
                        value={tmdbLanguage}
                        onChange={(e) => setTmdbLanguage(e.target.value)}
                        className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                      >
                        <option value="zh-CN">简体中文 (zh-CN)</option>
                        <option value="zh-TW">繁体中文 (zh-TW)</option>
                        <option value="en-US">English (en-US)</option>
                      </select>
                    </div>
                    <div>
                      <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">TMDB API 主域名</label>
                      <input
                        type="text"
                        value={tmdbApiHost}
                        onChange={(e) => setTmdbApiHost(e.target.value)}
                        placeholder="https://api.themoviedb.org"
                        className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                      />
                    </div>
                    <div>
                      <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">TMDB 图片主域名</label>
                      <input
                        type="text"
                        value={tmdbImageHost}
                        onChange={(e) => setTmdbImageHost(e.target.value)}
                        placeholder="https://image.tmdb.org"
                        className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                      />
                    </div>
                    <div>
                      <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">TMDB 代理地址（留空直连）</label>
                      <input
                        type="text"
                        value={tmdbProxy}
                        onChange={(e) => setTmdbProxy(e.target.value)}
                        placeholder="如 http://127.0.0.1:7890"
                        className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                      />
                    </div>
                  </div>
                </div>

                <div className="flex justify-end">
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys}>
                    {savingSys ? '保存中...' : '保存系统配置'}
                  </MacButton>
                </div>
              </form>
            </section>

            {/* 4. 网盘存储路径与临时缓存池 */}
            <section className={systemCategory === 'storage' ? "bento-card rounded-xl p-4 sm:p-6 space-y-4" : "hidden"}>
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-sky-500/12 text-sky-500 flex items-center justify-center shrink-0">
                    <HardDrive className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">网盘存储</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      夸克与 115 共用这对路径，各自在对应网盘建同名目录；路径带 / 为多级目录，不带为根目录；追更与收藏不建 u_xxx 子文件夹
                    </p>
                  </div>
                </div>
                <MacButton variant="danger" size="sm" onClick={handleCleanupTmp} className="self-start sm:self-auto">
                  <Trash2 className="w-3.5 h-3.5" /> 一键清空临时目录
                </MacButton>
              </div>

              <form onSubmit={handleSaveSys} className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-3">
                <div className="sm:col-span-2">
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">临时预览路径</label>
                  <input
                    value={tmpQuarkPath}
                    onChange={(e) => setTmpQuarkPath(e.target.value)}
                    placeholder="/_MoonCast_Tmp"
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div className="sm:col-span-2">
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">追更与收藏根路径</label>
                  <input
                    value={libraryQuarkPath}
                    onChange={(e) => setLibraryQuarkPath(e.target.value)}
                    placeholder="/MoonCast_Library"
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div className="sm:col-span-2">
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">临时缓存保留时长</label>
                  <div className="flex flex-col sm:flex-row gap-2">
                    <select
                      value={previewCacheCustomMode ? 'custom' : previewCacheHours}
                      onChange={(e) => {
                        const v = e.target.value;
                        if (v === 'custom') {
                          setPreviewCacheCustomMode(true);
                        } else {
                          setPreviewCacheCustomMode(false);
                          setPreviewCacheHours(v);
                        }
                      }}
                      className="w-full sm:w-auto sm:flex-1 min-w-0 subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                    >
                      <option value="0">即播即焚 (0 小时，关闭即删)</option>
                      <option value="12">12 小时</option>
                      <option value="24">1 天 (24 小时)</option>
                      <option value="72">3 天 (72 小时 · 推荐)</option>
                      <option value="168">7 天 (168 小时)</option>
                      <option value="custom">自定义</option>
                    </select>
                    {previewCacheCustomMode && (
                      <div className="flex items-center gap-1.5 sm:w-36 shrink-0">
                        <input
                          type="number"
                          min={0}
                          max={720}
                          value={previewCacheHours}
                          onChange={(e) => setPreviewCacheHours(e.target.value)}
                          placeholder="0~720"
                          className="w-full min-w-0 subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none tabular-nums"
                        />
                        <span className="text-[12px] text-[var(--text-secondary)] shrink-0">小时</span>
                      </div>
                    )}
                  </div>
                  <p className="text-[11px] text-[var(--text-tertiary)] mt-1.5 leading-relaxed">
                    所有非收藏临时缓存（含观看历史）最长保留此时长；设为 0 则关闭预览后立即删除云盘文件，后续点击历史仍可自动重转存。
                  </p>
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">临时目录容量上限（GB）</label>
                  <input
                    type="number"
                    min={10}
                    max={5000}
                    value={previewCacheMaxGB}
                    onChange={(e) => setPreviewCacheMaxGB(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none tabular-nums"
                  />
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">临时缓存检查间隔（分钟）</label>
                  <input type="number" required min={1} max={1440} value={previewCleanupInterval}
                    onChange={e => setPreviewCleanupInterval(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none tabular-nums" />
                </div>
                <div className="sm:col-span-2 lg:col-span-4 border-t border-[var(--border)] pt-3">
                  <h4 className="font-semibold text-[14px]">观看历史管理</h4>
                  <p className="text-[11px] text-[var(--text-tertiary)] mt-1">自动清理仅移除观看记录，不直接删除网盘文件。0 表示不限制数量或保留期限。</p>
                </div>
                {[
                  {label:'每用户最大记录数', value:historyMaxEntries, set:setHistoryMaxEntries, min:0,max:100000},
                  {label:'历史保留天数（0 为永久）', value:historyRetentionDays, set:setHistoryRetentionDays, min:0,max:3650},
                  {label:'历史清理检查间隔（分钟）', value:historyCleanupInterval, set:setHistoryCleanupInterval, min:1,max:10080},
                ].map(field => (
                  <div key={field.label}>
                    <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">{field.label}</label>
                    <input type="number" required min={field.min} max={field.max} value={field.value}
                      onChange={e => field.set(e.target.value)}
                      className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none tabular-nums" />
                  </div>
                ))}
                <div className="flex items-end justify-end">
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys} className="w-full sm:w-auto">
                    {savingSys ? '保存中...' : '保存路径、缓存与历史设置'}
                  </MacButton>
                </div>
              </form>

              <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-[var(--text-tertiary)]">
                <span>云端文件统计 · 页面可见时每 15 秒刷新{cloudStatsError ? '（刷新失败，保留上次结果）' : ''}</span>
                <button type="button" className="text-[#2563EB] dark:text-[#60A5FA] cursor-pointer" onClick={() => {
                  void loadCacheStats(true);
                  if (settings?.has_quark_cookie) void api.getQuarkProfile().then(setProfile).catch(() => {});
                  if (settings?.has_115_cookie) void api.get115Profile().then(setProfile115).catch(() => {});
                }}>刷新容量</button>
              </div>
              {(['quark', '115'] as const).map(provider => {
                const providerLabel = provider === '115' ? '115' : '夸克';
                const driveProfile = provider === '115' ? profile115 : profile;
                const pool = cloudStats?.[provider === '115' ? '115_preview_pool' : 'quark_preview_pool'];
                const lib = cloudStats?.[provider === '115' ? '115_library_pool' : 'quark_library_pool'];
                return <React.Fragment key={provider}>
              {pool && (() => {
                const pct =
                  pool.max_bytes > 0
                    ? Math.min(100, Math.max(0, (pool.total_bytes / pool.max_bytes) * 100))
                    : 0;
                return (
                  <div className="subtle-chip rounded-2xl p-3.5 sm:p-4 space-y-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                      <span className="font-semibold text-[var(--text-primary)]">{providerLabel}临时缓存池实时占用</span>
                      <span className="font-medium tabular-nums text-[var(--text-secondary)]">
                        {formatPoolGB(pool.total_bytes)} / {pool.max_bytes > 0 ? formatPoolGB(pool.max_bytes) : '不限'}
                      </span>
                    </div>
                    <div className="h-2 rounded-full bg-black/5 dark:bg-white/10 overflow-hidden">
                      <div
                        className="h-full bg-[#2563EB] rounded-full transition-all duration-300"
                        style={{ width: `${pct}%` }}
                      />
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-[11px] tabular-nums">
                      <button
                        type="button"
                        onClick={() => openStorageDetail('active', provider)}
                        title="点击查看活跃播放明细"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`活跃播放中 ${pool.active_count}`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                      <button
                        type="button"
                        onClick={() => openStorageDetail('history_cached', provider)}
                        title="点击查看历史关联缓存明细"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA] font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`历史关联缓存 ${pool.history_cached_count} (${formatCacheBytes(pool.history_cached_bytes)})`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                      <button
                        type="button"
                        onClick={() => openStorageDetail('normal_cached', provider)}
                        title="点击查看普通临时缓存明细"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-black/5 dark:bg-white/10 text-[var(--text-secondary)] font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`普通临时缓存 ${pool.normal_cached_count} (${formatCacheBytes(pool.normal_cached_bytes)})`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                    </div>
                    <p className="text-[11px] text-[var(--text-tertiary)]">仅统计已转存缓存；两个网盘共享容量上限。</p>
                  </div>
                );
              })()}

              {lib && (() => {
                const remainingBytes = remainingDriveBytes(driveProfile);
                const usedBytes = driveProfile?.used_bytes ?? 0;
                const pct = remainingBytes !== null && remainingBytes > 0
                  ? Math.min(100, Math.max(0, lib.total_bytes / remainingBytes * 100))
                  : remainingBytes === 0 && lib.total_bytes > 0 ? 100 : 0;
                const usedPctLabel = formatStoragePct(lib.total_bytes, usedBytes);
                return (
                  <div className="subtle-chip rounded-2xl p-3.5 sm:p-4 space-y-2.5">
                    <div className="flex flex-wrap items-center justify-between gap-2 text-[12px]">
                      <span className="font-semibold text-[var(--text-primary)]">{providerLabel}收藏库占剩余空间</span>
                      <span className="font-medium tabular-nums text-[var(--text-secondary)]">
                        {remainingBytes === null
                          ? `${formatPoolGB(lib.total_bytes)}（暂未获取剩余空间）`
                          : remainingBytes === 0
                            ? `${formatPoolGB(lib.total_bytes)} / 0 GB（剩余空间不足，无法计算占比）`
                            : `${formatPoolGB(lib.total_bytes)} / ${formatPoolGB(remainingBytes)}（${formatStoragePct(lib.total_bytes, remainingBytes)}）`}
                      </span>
                    </div>
                    <div className="h-2 rounded-full bg-black/5 dark:bg-white/10 overflow-hidden">
                      <div
                        className="h-full bg-indigo-500 rounded-full transition-all duration-300"
                        style={{ width: `${pct}%` }}
                      />
                    </div>
                    <div className="flex flex-wrap items-center gap-2 text-[11px] tabular-nums">
                      <button
                        type="button"
                        onClick={() => openStorageDetail('library', provider)}
                        title="点击查看收藏库影视详情"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-indigo-500/12 text-indigo-700 dark:text-indigo-300 font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`影视 ${lib.item_count} 部（电影 ${lib.movie_count} · 剧集 ${lib.tv_count}）`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                      <button
                        type="button"
                        onClick={() => openStorageDetail('library', provider)}
                        title="点击查看云端文件与收藏明细"
                        className="inline-flex items-center gap-1 px-2.5 py-1 rounded-full bg-black/5 dark:bg-white/10 text-[var(--text-secondary)] font-medium whitespace-nowrap cursor-pointer hover:brightness-95 active:scale-[0.98] transition"
                      >
                        <span>{`云端去重文件 ${lib.unique_files} 个`}</span>
                        <ChevronRight className="w-3 h-3 opacity-70" />
                      </button>
                      {usedBytes > 0 && (
                        <span className="px-2.5 py-1 rounded-full bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 font-medium whitespace-nowrap">
                          {`占${providerLabel}已用 ${usedPctLabel}`}
                        </span>
                      )}
                    </div>
                  </div>
                );
              })()}
                  {(!pool || !lib) && <p className="text-[11px] text-[var(--text-tertiary)]">{providerLabel}存储统计暂不可用</p>}
                </React.Fragment>;
              })}
            </section>

            {/* 5. 游客防风控与访问权限 */}
            <section className={systemCategory === 'access' ? "bento-card rounded-xl p-4 sm:p-6 space-y-4" : "hidden"}>
              <div className="flex items-center gap-3 min-w-0">
                <div className="w-10 h-10 rounded-2xl bg-amber-500/12 text-amber-500 flex items-center justify-center shrink-0">
                  <ShieldAlert className="w-5 h-5" />
                </div>
                <div className="min-w-0 flex-1">
                  <h3 className="text-[15px] font-semibold">访问权限</h3>
                  <p className="text-[12px] text-[var(--text-secondary)]">
                    控制私有强制登录门禁、游客搜片权限、试看配额与自助注册开关
                  </p>
                </div>
              </div>

              <form onSubmit={handleSaveSys} className="space-y-4">
                <div className="space-y-2.5">
                  <div
                    className={`rounded-2xl p-3.5 border flex items-center justify-between gap-3 transition-colors ${
                      requireLogin
                        ? 'bg-rose-500/8 border-rose-500/30'
                        : 'subtle-chip border-[var(--border-hairline)]'
                    }`}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-[13px] font-semibold">强制登录后访问（关闭游客模式）</span>
                        {requireLogin && (
                          <span className="px-2 py-0.5 rounded-full text-[10.5px] font-medium bg-rose-500/15 text-rose-600 dark:text-rose-300">
                            已关闭全部游客入口
                          </span>
                        )}
                      </div>
                      <p className="text-[11.5px] text-[var(--text-secondary)] mt-0.5 leading-relaxed">
                        开启后未登录访客无法访问发现页、搜片、预览等全部业务接口，并立即使全员（含管理员）既有登录 Cookie/Token 失效，需重新登录
                      </p>
                    </div>
                    <MacSwitch checked={requireLogin} onChange={setRequireLogin} />
                  </div>

                  <div
                    className={`rounded-2xl p-3.5 border subtle-chip border-[var(--border-hairline)] flex items-center justify-between gap-3 transition-opacity ${
                      requireLogin ? 'opacity-60' : ''
                    }`}
                  >
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-[13px] font-semibold">允许游客使用搜片与分享解析</span>
                        {requireLogin ? (
                          <span className="px-2 py-0.5 rounded-full text-[10.5px] font-medium bg-slate-500/15 text-[var(--text-secondary)]">
                            强制登录模式下已自动关闭
                          </span>
                        ) : !guestSearchEnabled ? (
                          <span className="px-2 py-0.5 rounded-full text-[10.5px] font-medium bg-amber-500/15 text-amber-600 dark:text-amber-300">
                            游客搜片已关闭
                          </span>
                        ) : null}
                      </div>
                      <p className="text-[11.5px] text-[var(--text-secondary)] mt-0.5 leading-relaxed">
                        关闭后未登录游客不可调用搜片验活、分享目录解析及在线字幕搜索，防止刷接口消耗夸克账号配额
                      </p>
                    </div>
                    <MacSwitch
                      checked={!requireLogin && guestSearchEnabled}
                      disabled={requireLogin}
                      onChange={setGuestSearchEnabled}
                    />
                  </div>
                </div>

                <div className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                  <div>
                    <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">游客每小时预览上限（0=禁用）</label>
                    <input
                      type="number"
                      min={0}
                      max={999}
                      disabled={requireLogin}
                      value={guestHourlyLimit}
                      onChange={(e) => setGuestHourlyLimit(e.target.value)}
                      className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none disabled:opacity-50"
                    />
                  </div>
                  <div>
                    <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">游客每天预览上限（0=禁用）</label>
                    <input
                      type="number"
                      min={0}
                      max={999}
                      disabled={requireLogin}
                      value={guestDailyLimit}
                      onChange={(e) => setGuestDailyLimit(e.target.value)}
                      className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none disabled:opacity-50"
                    />
                  </div>
                  <div>
                    <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">游客最高画质限制</label>
                    <select
                      disabled={requireLogin}
                      value={guestMaxResolution}
                      onChange={(e) => setGuestMaxResolution(e.target.value)}
                      className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none disabled:opacity-50"
                    >
                      <option value="4k">4K 极清（不限制，默认）</option>
                      <option value="super">1080P 高清</option>
                      <option value="high">720P 清晰</option>
                      <option value="low">360P 流畅</option>
                    </select>
                  </div>
                </div>

                <div className="flex flex-wrap items-center justify-between gap-3 pt-1">
                  <div className="inline-flex items-center gap-2.5 text-[12px]">
                    <span>允许游客自助注册新用户账号</span>
                    <MacSwitch checked={allowRegister} onChange={setAllowRegister} />
                  </div>
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys}>
                    {savingSys ? '保存中...' : '保存风控与权限'}
                  </MacButton>
                </div>
              </form>
            </section>

            {/* 6. 搜索引擎与日志设置 */}
            <section className={systemCategory === 'search' ? "bento-card rounded-xl p-4 sm:p-6 space-y-4" : "hidden"}>
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-emerald-500/12 text-emerald-500 flex items-center justify-center shrink-0">
                    <Globe className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">搜索服务</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      内置搜索引擎已加载 {settings.pansou_stats.plugin_count} 个插件 ·{' '}
                      {tgChannels.filter((ch) => ch.enabled).length} / {tgChannels.length} 个 Telegram 频道
                    </p>
                  </div>
                </div>
                <MacButton size="sm" onClick={handleTestProxy} disabled={testingProxy} className="self-start sm:self-auto">
                  <RefreshCw className={`w-3.5 h-3.5 ${testingProxy ? "animate-spin" : ""}`} />
                  {testingProxy ? "测试中..." : "测试代理连通性"}
                </MacButton>
              </div>

              <form onSubmit={handleSaveSys} className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">搜索引擎代理地址</label>
                  <input
                    type="text"
                    value={pansouProxy}
                    onChange={(e) => setPansouProxy(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div>
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">按天日志保留天数</label>
                  <input
                    type="number"
                    min={1}
                    max={365}
                    value={logRetentionDays}
                    onChange={(e) => setLogRetentionDays(e.target.value)}
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                </div>
                <div className="flex items-end justify-end">
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys}>
                    {savingSys ? '保存中...' : '保存系统配置'}
                  </MacButton>
                </div>
                <TelegramChannelTags
                  channels={tgChannels}
                  onChange={setTgChannels}
                  onNotify={onNotify}
                />
              </form>
            </section>

            {/* 播放策略与内置弹幕：备用代理由此处统一控制，无播放时弹窗 */}
            <section className={systemCategory === 'playback' ? "bento-card rounded-xl p-4 sm:p-6 space-y-4" : "hidden"}>
              <div className="rounded-2xl border border-[var(--border-hairline)] p-3.5 sm:p-4 flex items-center justify-between gap-4">
                <div className="min-w-0 space-y-1">
                  <h4 className="text-[13px] font-semibold">允许备用代理播放</h4>
                  <p className="text-[11px] leading-relaxed text-[var(--text-secondary)]">
                    默认关闭。开启后优先 CDN 直连；直连及自动重新取链仍失败时，自动改由 MoonCast 服务端代理视频数据，会占用 NAS 上传带宽。修改后点击下方保存系统配置。
                  </p>
                </div>
                <MacSwitch checked={proxyFallbackEnabled} onChange={setProxyFallbackEnabled} />
              </div>
              <div className="rounded-2xl border border-[var(--border-hairline)] p-3.5 sm:p-4 flex items-center justify-between gap-4">
                <div className="min-w-0 space-y-1">
                  <h4 className="text-[13px] font-semibold">追更自动换源与补集</h4>
                  <p className="text-[11px] leading-relaxed text-[var(--text-secondary)]">
                    默认关闭。开启后，夸克追更源失效或定时检查没有更新时，系统会搜索其他分享，匹配剧名和集数后可更换订阅源并转存缺集。保存系统配置后生效。
                  </p>
                </div>
                <MacSwitch checked={autoFind} onChange={setAutoFind} />
              </div>
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-sky-500/12 text-sky-500 flex items-center justify-center shrink-0">
                    <Tv className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">内置弹幕服务</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      自动匹配腾讯视频、爱奇艺、哔哩哔哩、芒果 TV 和优酷的弹幕，无需配置外部服务。
                    </p>
                  </div>
                </div>
                <div className="flex flex-wrap items-center gap-2 text-[12px] text-[var(--text-secondary)] self-start sm:self-auto">
                  <span>启用弹幕</span>
                  <MacSwitch checked={danmuEnabled} onChange={setDanmuEnabled} />
                </div>
              </div>
              <form onSubmit={handleSaveSys} className="grid grid-cols-1 sm:grid-cols-3 gap-3">
                <div className="sm:col-span-3 rounded-2xl border border-[var(--border-hairline)] p-3.5 sm:p-4 flex items-center justify-between gap-4">
                  <div className="min-w-0 space-y-1">
                    <h4 className="text-[13px] font-semibold">合并多源弹幕</h4>
                    <p className="text-[11px] leading-relaxed text-[var(--text-secondary)]">
                      默认开启。同一部作品同时命中多个平台（如 Animeko、巴哈姆特或影视站）时，将各来源通过校验的弹幕按时间合并并去除跨源重复，条数会明显增加；关闭后只保留匹配分最高的单一来源。
                    </p>
                  </div>
                  <MacSwitch checked={danmuMergeSources} onChange={setDanmuMergeSources} />
                </div>
                <div className="sm:col-span-3">
                  <label className="text-[11px] text-[var(--text-tertiary)] block mb-1">弹幕代理地址（留空直连）</label>
                  <input
                    type="text"
                    value={danmuProxy}
                    onChange={(e) => setDanmuProxy(e.target.value)}
                    placeholder="如 http://127.0.0.1:7890（容器内自动映射宿主机）"
                    className="w-full subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                  />
                  <p className="text-[11px] text-[var(--text-tertiary)] mt-1">
                    未单独设置时所有弹幕源默认走此代理；与 TMDB 代理相同的填写方式，保存后立即生效。下方可按源单独切换直连/代理。
                  </p>
                </div>
                <div className="sm:col-span-3 rounded-2xl border border-[var(--border-hairline)] p-3.5 sm:p-4 space-y-3">
                  <div className="flex flex-col sm:flex-row sm:items-start sm:justify-between gap-3">
                    <div className="min-w-0 space-y-1">
                      <h4 className="text-[13px] font-semibold">弹幕源连接方式</h4>
                      <p className="text-[11px] leading-relaxed text-[var(--text-secondary)]">
                        为每个弹幕源单独选择走弹幕代理还是直连：开关打开=代理，关闭=直连。修改后先点击「保存系统配置」，再点击右侧按钮测试（测试使用已保存的配置）。
                      </p>
                    </div>
                    <MacButton
                      type="button"
                      size="sm"
                      onClick={handleTestDanmakuSources}
                      disabled={testingDanmuSources || danmuSources.length === 0}
                      className="self-start sm:self-auto shrink-0"
                    >
                      <RefreshCw className={`w-3.5 h-3.5 ${testingDanmuSources ? 'animate-spin' : ''}`} />
                      {testingDanmuSources ? '测试中...' : '一键测试连接'}
                    </MacButton>
                  </div>
                  {danmuSources.length > 0 ? (
                    <div className="grid grid-cols-1 md:grid-cols-2 gap-2">
                      {danmuSources.map((src) => {
                        const mode = danmuSourceModes[src.id] === 'direct' ? 'direct' : 'proxy';
                        const result = danmuSourceTestResults[src.id];
                        return (
                          <div key={src.id} className="flex items-center justify-between gap-3 rounded-xl border border-[var(--border-hairline)] px-3 py-2">
                            <div className="min-w-0 flex-1">
                              <div className="flex items-center gap-2 min-w-0">
                                <span className="text-[13px] font-medium truncate">{src.label}</span>
                                <span className="text-[10px] px-1.5 py-0.5 rounded-full bg-[var(--surface-subtle)] text-[var(--text-tertiary)] shrink-0">
                                  {DANMU_SOURCE_GROUPS[src.group] || src.group}
                                </span>
                              </div>
                              {result ? (
                                <div
                                  className={`text-[11px] mt-0.5 truncate ${result.ok ? 'text-emerald-600 dark:text-emerald-400' : 'text-red-500'}`}
                                  title={result.ok ? undefined : (result.message || '连接失败')}
                                >
                                  {result.ok
                                    ? `连接正常 · ${result.latency_ms}ms · 候选 ${result.count}`
                                    : `连接失败 · ${result.message || '未知错误'}`}
                                </div>
                              ) : null}
                            </div>
                            <div className="flex items-center gap-2 shrink-0">
                              <span className="text-[11px] text-[var(--text-secondary)] w-8 text-right">{mode === 'direct' ? '直连' : '代理'}</span>
                              <MacSwitch
                                checked={mode !== 'direct'}
                                onChange={(checked) => setDanmuSourceMode(src.id, checked ? 'proxy' : 'direct')}
                              />
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  ) : (
                    <p className="text-[11px] text-[var(--text-tertiary)]">暂无可用弹幕源信息，请刷新页面重试。</p>
                  )}
                </div>
                <div className="sm:col-span-3 flex justify-end">
                  <MacButton type="submit" variant="primary" size="sm" disabled={savingSys}>
                    {savingSys ? '保存中...' : '保存系统配置'}
                  </MacButton>
                </div>
              </form>
            </section>

            {/* 7. 本地缓存管理 */}
            <section className={systemCategory === 'storage' ? "bento-card rounded-xl p-4 sm:p-6 space-y-4" : "hidden"}>
              <div className="flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3">
                <div className="flex items-center gap-3 min-w-0 flex-1">
                  <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/12 text-[#2563EB] flex items-center justify-center shrink-0">
                    <Database className="w-5 h-5" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <h3 className="text-[15px] font-semibold">本地缓存管理</h3>
                    <p className="text-[12px] text-[var(--text-secondary)]">
                      查看本地磁盘与内存缓存占用，按需独立清理以测试冷启动搜片速度或刷新数据
                    </p>
                  </div>
                </div>
                <MacButton
                  size="sm"
                  onClick={() => loadCacheStats(true)}
                  disabled={loadingCacheStats}
                  className="self-start sm:self-auto"
                >
                  <RefreshCw className={`w-3.5 h-3.5 ${loadingCacheStats ? 'animate-spin' : ''}`} />
                  {loadingCacheStats ? '刷新中...' : '刷新统计'}
                </MacButton>
              </div>

              <div className="grid grid-cols-1 md:grid-cols-2 gap-3">
                {[
                  {
                    scope: 'search' as const,
                    title: '搜片缓存',
                    bytes: cacheStats?.search.disk_bytes,
                    bytesHighlight: true,
                    meta: `候选池 ${cacheStats?.search.pool_count ?? 0} 词 · 验活缓存 ${cacheStats?.search.checker_count ?? 0} 条`,
                    hint: '清空后可立即测试冷启动首次搜片速度',
                    btnLabel: '清空搜片缓存',
                    variant: 'primary' as const,
                    requireConfirm: false,
                  },
                  {
                    scope: 'douban' as const,
                    title: '豆瓣榜单缓存',
                    bytes: cacheStats?.douban.disk_bytes,
                    bytesHighlight: false,
                    meta: `缓存文件 ${cacheStats?.douban.disk_files ?? 0} 个${
                      cacheStats?.douban.updated_at
                        ? ` · 更新于 ${formatCacheUpdatedAt(cacheStats.douban.updated_at)}`
                        : ''
                    }`,
                    hint: '清空后下次访问首页将重新拉取榜单数据',
                    btnLabel: '清空豆瓣缓存',
                    variant: 'secondary' as const,
                    requireConfirm: false,
                  },
                  {
                    scope: 'posters' as const,
                    title: '海报图片缓存',
                    bytes: cacheStats?.posters.disk_bytes,
                    bytesHighlight: false,
                    meta:
                      typeof cacheStats?.posters.protected_files === 'number' &&
                      typeof cacheStats?.posters.clearable_files === 'number'
                        ? `本地海报 ${cacheStats?.posters.disk_files ?? 0} 张（受保护 ${cacheStats.posters.protected_files} 张 · 可清理 ${cacheStats.posters.clearable_files} 张）`
                        : `本地海报 ${cacheStats?.posters.disk_files ?? 0} 张`,
                    hint: '自动保护已收藏影库与观看历史封面，仅清理临时海报缓存',
                    btnLabel: '清空海报缓存',
                    variant: 'secondary' as const,
                    requireConfirm: false,
                  },
                  {
                    scope: 'subtitles' as const,
                    title: '在线字幕缓存',
                    bytes: cacheStats?.subtitles?.disk_bytes,
                    bytesHighlight: false,
                    meta: `已缓存 ${cacheStats?.subtitles?.disk_files ?? 0} 个文件 · ${cacheStats?.subtitles?.record_count ?? 0} 条片名关联`,
                    hint: '清空后已下载字幕与片名推荐关联将被移除',
                    btnLabel: '清空字幕缓存',
                    variant: 'secondary' as const,
                    requireConfirm: true,
                  },
                ].map((card) => {
                  const isClearing = clearingScope === card.scope;
                  const isConfirming = confirmClearScope === card.scope;
                  return (
                    <div key={card.scope} className="subtle-chip rounded-2xl p-4 flex flex-col justify-between gap-3">
                      <div className="space-y-1.5">
                        <div className="flex items-center justify-between gap-2">
                          <span className="text-[13px] font-semibold text-[var(--text-primary)]">{card.title}</span>
                          <span
                            className={`text-[13px] font-bold tabular-nums ${
                              card.bytesHighlight
                                ? 'text-[#2563EB] dark:text-[#60A5FA]'
                                : 'text-[var(--text-primary)]'
                            }`}
                          >
                            {formatCacheBytes(card.bytes)}
                          </span>
                        </div>
                        <p className="text-[12px] text-[var(--text-secondary)] tabular-nums">{card.meta}</p>
                        <p className="text-[11px] text-[var(--text-tertiary)]">{card.hint}</p>
                      </div>
                      {isConfirming ? (
                        <div className="flex items-center gap-2">
                          <MacButton
                            variant="danger"
                            size="sm"
                            onClick={() => handleClearCache(card.scope)}
                            disabled={clearingScope !== null}
                            className="flex-1"
                          >
                            {isClearing ? (
                              <>
                                <Loader2 className="w-3.5 h-3.5 animate-spin" />
                                清空中...
                              </>
                            ) : (
                              '确认清空'
                            )}
                          </MacButton>
                          <MacButton
                            variant="secondary"
                            size="sm"
                            onClick={() => setConfirmClearScope(null)}
                            disabled={clearingScope !== null}
                            className="shrink-0"
                          >
                            取消
                          </MacButton>
                        </div>
                      ) : (
                        <MacButton
                          variant={card.variant}
                          size="sm"
                          onClick={() => {
                            if (card.requireConfirm) {
                              setConfirmClearScope(card.scope);
                            } else {
                              void handleClearCache(card.scope);
                            }
                          }}
                          disabled={clearingScope !== null}
                          className="w-full"
                        >
                          {isClearing ? (
                            <>
                              <Loader2 className="w-3.5 h-3.5 animate-spin" />
                              清空中...
                            </>
                          ) : (
                            <>
                              <Trash2 className="w-3.5 h-3.5" />
                              {card.btnLabel}
                            </>
                          )}
                        </MacButton>
                      )}
                    </div>
                  );
                })}
              </div>
            </section>

          </motion.div>
        ) : subTab === 'schedule' ? (
          <SubscriptionsView key="admin-schedule" isAdmin scheduleOnly onNotify={onNotify} />
        ) : subTab === 'logs' ? (
          <AdminLogsPanel onNotify={onNotify} />
        ) : (
          <motion.section
            key="admin-users"
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            exit={{ opacity: 0, y: -8 }}
            transition={{ type: 'spring', stiffness: 380, damping: 32 }}
            className="bento-card rounded-[24px] p-4 sm:p-6 space-y-5"
          >
            <form onSubmit={handleCreateUser} className="subtle-chip rounded-2xl p-4 space-y-3">
              <div className="text-[13px] font-semibold inline-flex items-center gap-1.5">
                <Plus className="w-4 h-4 text-[#2563EB]" /> 新增用户账号
              </div>
              <div className="grid grid-cols-1 sm:grid-cols-4 gap-2.5">
                <input
                  type="text"
                  value={newUsername}
                  onChange={(e) => setNewUsername(e.target.value)}
                  placeholder="用户名"
                  className="subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                />
                <input
                  type="text"
                  value={newDisplay}
                  onChange={(e) => setNewDisplay(e.target.value)}
                  placeholder="昵称（可选）"
                  className="subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                />
                <input
                  type="password"
                  value={newUserPwd}
                  onChange={(e) => setNewUserPwd(e.target.value)}
                  placeholder="初始密码（≥4位）"
                  className="subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none"
                />
                <div className="flex gap-2">
                  <select
                    value={newUserRole}
                    onChange={(e) => setNewUserRole(e.target.value as 'user' | 'admin')}
                    className="subtle-chip rounded-xl px-2.5 py-2 text-[12px] outline-none bg-transparent"
                  >
                    <option value="user" className="text-black">普通用户</option>
                    <option value="admin" className="text-black">管理员</option>
                  </select>
                  <MacButton type="submit" variant="primary" size="sm" className="flex-1">
                    创建
                  </MacButton>
                </div>
              </div>
            </form>

            <div className="space-y-2">
              {users.map((u) => (
                <div
                  key={u.id}
                  className="subtle-chip rounded-2xl p-3.5 flex flex-col sm:flex-row sm:items-center sm:justify-between gap-3"
                >
                  <div className="flex items-center gap-3 min-w-0">
                    <div
                      className={`w-9 h-9 rounded-full flex items-center justify-center shrink-0 text-white ${
                        u.role === 'admin'
                          ? 'bg-gradient-to-br from-amber-400 to-orange-500'
                          : 'bg-gradient-to-br from-blue-500 to-indigo-500'
                      }`}
                    >
                      {u.role === 'admin' ? <Shield className="w-4 h-4" /> : <Users className="w-4 h-4" />}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-1.5 sm:gap-2">
                        <span className="text-[14px] font-semibold truncate max-w-[160px] sm:max-w-none">{u.display_name || u.username}</span>
                        <span className="text-[11px] text-[var(--text-tertiary)] truncate">@{u.username}</span>
                        <span
                          className={`px-2 py-0.5 rounded-full text-[10px] font-medium whitespace-nowrap ${
                            u.role === 'admin'
                              ? 'bg-amber-500/15 text-amber-600 dark:text-amber-300'
                              : 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
                          }`}
                        >
                          {u.role === 'admin' ? '管理员' : '普通用户'}
                        </span>
                        {u.disabled && (
                          <span className="px-2 py-0.5 rounded-full text-[10px] bg-rose-500/15 text-rose-500 whitespace-nowrap">
                            已停用
                          </span>
                        )}
                      </div>
                    </div>
                  </div>

                  <div className="flex flex-wrap items-center justify-end sm:justify-start gap-2 shrink-0">
                    <MacButton size="sm" onClick={() => setResetPwdUser(u)}>
                      <KeyRound className="w-3.5 h-3.5" />
                      重置密码
                    </MacButton>
                    <MacButton size="sm" onClick={() => toggleUserRole(u)}>
                      {u.role === 'admin' ? '设为普通用户' : '设为管理员'}
                    </MacButton>
                    <MacSwitch checked={!u.disabled} onChange={() => toggleDisableUser(u)} />
                    <motion.button
                      whileTap={{ scale: 0.9 }}
                      onClick={() => removeUser(u)}
                      className="w-8 h-8 rounded-xl subtle-chip subtle-chip-hover hover:text-rose-500 flex items-center justify-center cursor-pointer"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </motion.button>
                  </div>
                </div>
              ))}
            </div>
          </motion.section>
        )}
      </AnimatePresence>
        </div>
      </div>

      <AnimatePresence>
        {updateModalOpen && (
          <motion.div
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            exit={{ opacity: 0 }}
            className="fixed inset-0 z-50 bg-black/55 backdrop-blur-sm flex items-center justify-center p-4"
            onClick={() => setUpdateModalOpen(false)}
          >
            <motion.div
              initial={{ scale: 0.94, opacity: 0, y: 12 }}
              animate={{ scale: 1, opacity: 1, y: 0 }}
              exit={{ scale: 0.96, opacity: 0, y: 8 }}
              transition={{ type: 'spring', stiffness: 420, damping: 32 }}
              onClick={(e) => e.stopPropagation()}
              className="w-full max-w-2xl max-h-[88dvh] rounded-3xl glass-sheet border border-[var(--border-hairline)] overflow-hidden flex flex-col shadow-2xl"
            >
              <div className="px-6 py-4 border-b border-[var(--border-hairline)] flex items-center justify-between">
                <div>
                  <h3 className="text-[16px] font-bold">系统更新</h3>
                  <p className="text-[12px] text-[var(--text-tertiary)]">
                    当前版本：{displayCurrent ? `v${displayCurrent}${updateInfo?.current_build ? ` (Build ${updateInfo.current_build})` : ""}` : checkFailed ? '暂不可用' : '检测中…'} · 最新正式版：{updateInfo?.latest_version ? `v${updateInfo.latest_version}${updateInfo.latest_build ? ` (Build ${updateInfo.latest_build})` : ""}` : checkFailed ? '暂不可用' : '检测中…'}
                  </p>
                </div>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={openSystemUpdate}
                    disabled={updateChecking || updating}
                    className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center cursor-pointer"
                    title="重新检查"
                  >
                    <RefreshCw className={`w-4 h-4 ${updateChecking ? 'animate-spin' : ''}`} />
                  </button>
                  <button
                    type="button"
                    onClick={() => setUpdateModalOpen(false)}
                    className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center cursor-pointer"
                  >
                    <X className="w-4 h-4" />
                  </button>
                </div>
              </div>

              <div className="flex-1 min-h-0 overflow-y-auto p-6 space-y-4">
                <div className="rounded-2xl subtle-chip border border-[var(--border-hairline)] p-4 space-y-3">
                  <div className="flex items-center gap-3">
                    <div className={`w-10 h-10 rounded-2xl flex items-center justify-center shrink-0 ${
                      checkFailed ? 'bg-amber-500/15 text-amber-600' : updateInfo?.has_update ? 'bg-[#2563EB]/15 text-[#2563EB]' : 'bg-emerald-500/15 text-emerald-600'
                    }`}>
                      {checkFailed ? <ShieldAlert className="w-5 h-5" /> : updateChecking ? <Loader2 className="w-5 h-5 animate-spin" /> : <CheckCircle2 className="w-5 h-5" />}
                    </div>
                    <div className="min-w-0 flex-1">
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="text-[15px] font-bold">
                          {!updateInfo
                            ? (checkFailed?'暂时无法连接发布源，显示内置说明':'正在检查更新...')
                            : updateInfo.has_update
                              ? `发现新构建 v${updateInfo.latest_version}${updateInfo.latest_build ? ` (Build ${updateInfo.latest_build})` : ""}`
                              : `当前运行 v${updateInfo.current_version}`}
                        </span>
                        {updateInfo?.deploy_mode === 'docker' && (
                          <span className="px-2 py-0.5 rounded-full text-[11px] font-medium bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]">
                            Docker 部署模式
                          </span>
                        )}
                        <span className={`px-2 py-0.5 rounded-full text-[11px] font-medium ${updateInfo?.verification_status==="verified"?"bg-emerald-500/15 text-emerald-600":"bg-amber-500/15 text-amber-600"}`}>
                          {!updateInfo ? (checkFailed?'离线 · 仅供查看':'待核验') : updateInfo.verification_status==='verified' ? `v${updateInfo.latest_version} · SHA-256 已就绪` : updateInfo.verification_status==='missing_sha256' ? `v${updateInfo.latest_version} 缺少 SHA-256 · 禁止安装` : `v${updateInfo.latest_version} 校验信息异常 · 禁止安装`}
                        </span>
                      </div>
                      <div className="text-[11px] text-[var(--text-tertiary)] mt-0.5">
                        {updateInfo?.published_at ? `发布时间：${updateInfo.published_at}` : ''}
                        {updateInfo?.asset_size ? ` · 更新包 ${(updateInfo.asset_size / (1024 * 1024)).toFixed(1)} MB` : ''}
                      </div>
                    </div>
                  </div>

                  <div className="space-y-1.5">
                    <div className="flex flex-wrap items-center gap-3 text-xs font-semibold pb-1">
                      {localNotes ? <>
                        <button className={!showRemoteNotes?'text-blue-500':''} onClick={()=>setShowRemoteNotes(false)}>当前版本 · {displayCurrent || (checkFailed ? bundledCurrent?.version : '…')}{updateInfo?.current_build ? ` (Build ${updateInfo.current_build})` : ''}</button>
                        <button className={showRemoteNotes?'text-blue-500':''} onClick={()=>setShowRemoteNotes(true)}>{updateInfo?.notes?'线上版本':'内置记录'} · {updateInfo?.notes ? updateInfo.latest_version : (checkFailed ? bundledPrevious?.version : '…')}{updateInfo?.latest_build ? ` (Build ${updateInfo.latest_build})` : ''}</button>
                      </> : '更新说明'}
                    </div>
                    {visibleNotes ? <React.Suspense fallback={<div>正在排版…</div>}>
                      <ReleaseNotes key={`${selectedNode}:${showRemoteNotes}:${updateInfo?.current_build}:${updateInfo?.latest_build}:${visibleNotes.length}`} source={visibleNotes}/>
                    </React.Suspense> : <div className="text-xs">{updateChecking?'正在读取更新说明…':checkFailed?'读取失败，请重试':'暂无更新说明'}</div>}
                    <a
                      href={updateInfo?.release_url?.startsWith('https://github.com/Yccci/mooncast/releases/') ? updateInfo.release_url : 'https://github.com/Yccci/mooncast/releases'}
                      target="_blank"
                      rel="noreferrer"
                      className="inline-flex items-center gap-1 text-[12px] text-[#2563EB] hover:underline"
                    >
                      查看线上发布信息 <ExternalLink className="w-3.5 h-3.5" />
                    </a>
                  </div>
                </div>

                {(updating || updatePct > 0 || updateStatusText) && (
                  <div className="rounded-2xl subtle-chip border border-[var(--border-hairline)] p-4 space-y-2">
                    <div className="flex items-center justify-between text-[13px] font-semibold">
                      <span>{updateStatusText.startsWith('已升级') ? '更新已完成' : '下载进度'}</span>
                      <span>{updatePct}%</span>
                    </div>
                    <div className="w-full h-2 rounded-full bg-black/10 dark:bg-white/10 overflow-hidden">
                      <div
                        className="h-full bg-emerald-500 transition-all duration-300"
                        style={{ width: `${updatePct}%` }}
                      />
                    </div>
                    <div className="flex items-center justify-between text-[12px] text-[var(--text-secondary)]">
                      <span className="break-words">{updateStatusText}</span>
                      <button
                        type="button"
                        onClick={() => setShowUpdateLogs((v) => !v)}
                        className="text-[#2563EB] hover:underline cursor-pointer"
                      >
                        {showUpdateLogs ? '收起安装日志' : '查看安装日志'}
                      </button>
                    </div>
                    {job && job.total_bytes>0 && <div className="flex flex-wrap gap-x-3 gap-y-1 text-xs tabular-nums">
                      <span>{job.node} · 第 {job.attempt} 次</span>
                      <span>{formatBytes(job.downloaded_bytes)} / {formatBytes(job.total_bytes)}</span>
                      {['download','connecting'].includes(job.stage) && <>
                        <span>{formatBytes(job.speed_bps)}/s</span>
                        <span>{job.idle_seconds>=5?`已等待 ${job.idle_seconds} 秒，暂无新数据`:job.eta_seconds==null?'剩余时间估算中':`预计剩余 ${job.eta_seconds} 秒`}</span>
                      </>}
                    </div>}
                    {showUpdateLogs && updateLogs.length > 0 && (
                      <pre className="rounded-xl bg-slate-900 text-slate-100 p-3 text-[11px] font-mono max-h-36 overflow-y-auto">
                        {updateLogs.join('\n')}
                      </pre>
                    )}
                  </div>
                )}

                <div className="rounded-2xl subtle-chip border border-[var(--border-hairline)] p-4 space-y-2.5">
                  <div className="flex items-center justify-between text-[13px] font-semibold">
                    <span>更新线路：{updateInfo?.selected_node || '自动选择'}</span>
                  </div>
                  <div className="flex flex-wrap sm:flex-nowrap items-center gap-2">
                    <select
                      value={selectedNode}
                      disabled={updating} onChange={(e) => {setSelectedNode(e.target.value);void checkVersion(e.target.value)}}
                      className="flex-1 subtle-chip rounded-xl px-3 py-2 text-[13px] outline-none border border-[var(--border-hairline)]"
                    >
                      <option value="auto">自动选择（优先 GitHub 官方直连）</option>
                      <option value="direct">GitHub 官方直连</option>
                      <option value="ghfast">加速节点 1 (ghfast.top)</option>
                      <option value="ghproxy">加速节点 2 (gh-proxy.com)</option>
                    </select>
                    <MacButton size="sm" onClick={handleProbeNodes} disabled={probingNodes}>
                      <Activity className={`w-3.5 h-3.5 ${probingNodes ? 'animate-pulse' : ''}`} />
                      {probingNodes ? '测速中...' : '检测延迟'}
                    </MacButton>
                  </div>
                  {nodeList.length > 0 && (
                    <div className="flex flex-wrap gap-2 text-[11px]">
                      {nodeList.map((n) => (
                        <span
                          key={n.id}
                          className={`px-2 py-0.5 rounded-full ${
                            n.ok ? 'bg-emerald-500/12 text-emerald-600' : 'bg-rose-500/12 text-rose-500'
                          }`}
                        >
                          {n.name}: {n.ok ? `${n.latency_ms}ms` : '超时'}
                        </span>
                      ))}
                    </div>
                  )}
                  <p className="text-[11px] text-[var(--text-tertiary)]">
                    自动模式优先使用 GitHub（Yccci/mooncast），下载失败时自动回退到其他同版本节点，安装前强制校验 SHA-256。手动选择后固定使用该线路。
                  </p>
                </div>
              </div>

              <div className="px-6 py-3.5 border-t border-[var(--border-hairline)] flex items-center justify-end gap-2">
                {updateInfo?.deploy_mode === 'docker' && (
                  <p className="mr-auto text-[11px] text-[var(--text-tertiary)] max-w-[22rem]">
                    Docker 内直接替换正在运行的二进制；重建容器会回到镜像版本。
                  </p>
                )}
                <MacButton size="sm" onClick={() => setUpdateModalOpen(false)}>
                  关闭
                </MacButton>
                {updateInfo?.can_apply && (
                  <MacButton variant="primary" size="sm" onClick={handleApplyUpdate} disabled={updating}>
                    <Download className="w-3.5 h-3.5" />
                    {updating ? '更新中...' : '立即更新'}
                  </MacButton>
                )}
                <MacButton variant="primary" size="sm" onClick={openSystemUpdate} disabled={updateChecking || updating}>
                  重新检查
                </MacButton>
              </div>
            </motion.div>
          </motion.div>
        )}
      </AnimatePresence>

      <AdminResetPasswordModal
        open={Boolean(resetPwdUser)}
        targetUser={resetPwdUser}
        onClose={() => setResetPwdUser(null)}
        onNotify={onNotify}
      />

      <AnimatePresence>
        {detailScope && (() => {
          const isLibrary = detailScope === 'library';
          const dirCounts = new Map<string, number>();
          if (isLibrary) {
            for (const it of libraryDetails) {
              const fid = (it.quark_dir_fid || '').trim();
              if (fid) dirCounts.set(fid, (dirCounts.get(fid) || 0) + 1);
            }
          }
          const filteredLib = libraryDetails.filter((it) =>
            libraryFilter === 'all' ? true : it.media_type === libraryFilter
          );
          const totalDisplayBytes = isLibrary
            ? filteredLib.reduce((sum, it) => sum + (it.total_bytes || 0), 0)
            : previewDetails.reduce((sum, it) => sum + (it.total_bytes || 0), 0);
          const itemCount = isLibrary ? filteredLib.length : previewDetails.length;
          const remainingBytes = remainingDriveBytes(detailProvider === '115' ? profile115 : profile);

          return (
            <motion.div
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              className="fixed inset-0 z-50 bg-black/45 backdrop-blur-sm flex items-end sm:items-center justify-center p-0 sm:p-4"
              onClick={() => setDetailScope(null)}
            >
              <motion.div
                initial={{ opacity: 0, y: 24, scale: 0.98 }}
                animate={{ opacity: 1, y: 0, scale: 1 }}
                exit={{ opacity: 0, y: 24, scale: 0.98 }}
                transition={{ duration: 0.18 }}
                onClick={(e) => e.stopPropagation()}
                className="bento-card w-full sm:max-w-xl max-h-[85dvh] [@media(max-height:500px)]:max-h-[92dvh] rounded-t-[24px] sm:rounded-[24px] flex flex-col overflow-hidden shadow-2xl"
              >
                {/* 固定头部 */}
                <div className="shrink-0 px-4 sm:px-5 pt-4 pb-3 border-b border-black/5 dark:border-white/10 space-y-3">
                  <div className="flex items-center justify-between gap-2">
                    <div className="min-w-0">
                      <h3 className="text-[15px] font-semibold text-[var(--text-primary)] truncate">
                        {(detailProvider === '115' ? '115' : '夸克') + (isLibrary ? '收藏库影视明细' : '临时缓存池明细')}
                      </h3>
                      <p className="text-[11px] text-[var(--text-tertiary)] mt-0.5 tabular-nums">
                        {`共 ${itemCount} 条记录 · 合计 ${formatPoolGB(totalDisplayBytes)}`}
                      </p>
                    </div>
                    <button
                      type="button"
                      onClick={() => setDetailScope(null)}
                      className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center text-[var(--text-secondary)] hover:text-[var(--text-primary)] shrink-0 cursor-pointer"
                      aria-label="关闭弹窗"
                    >
                      <X className="w-4 h-4" />
                    </button>
                  </div>

                  {/* 快捷切换栏（移动端横向滑动不折行） */}
                  <div className="flex items-center gap-1.5 overflow-x-auto whitespace-nowrap pb-0.5 [-ms-overflow-style:none] [scrollbar-width:none]">
                    {isLibrary ? (
                      <>
                        {(
                          [
                            ['all', `全部 (${libraryDetails.length})`],
                            ['movie', `电影 (${libraryDetails.filter((i) => i.media_type === 'movie').length})`],
                            ['tv', `剧集 (${libraryDetails.filter((i) => i.media_type === 'tv').length})`],
                          ] as const
                        ).map(([key, label]) => (
                          <button
                            key={key}
                            type="button"
                            onClick={() => setLibraryFilter(key)}
                            className={`px-3 py-1 rounded-full text-[11px] font-medium transition shrink-0 cursor-pointer ${
                              libraryFilter === key
                                ? 'bg-[#2563EB] text-white'
                                : 'subtle-chip text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                            }`}
                          >
                            {label}
                          </button>
                        ))}
                      </>
                    ) : (
                      <>
                        {(
                          [
                            ['active', '活跃播放中'],
                            ['history_cached', '历史关联缓存'],
                            ['normal_cached', '普通临时缓存'],
                          ] as const
                        ).map(([key, label]) => (
                          <button
                            key={key}
                            type="button"
                            onClick={() => openStorageDetail(key)}
                            className={`px-3 py-1 rounded-full text-[11px] font-medium transition shrink-0 cursor-pointer ${
                              detailScope === key
                                ? 'bg-[#2563EB] text-white'
                                : 'subtle-chip text-[var(--text-secondary)] hover:text-[var(--text-primary)]'
                            }`}
                          >
                            {label}
                          </button>
                        ))}
                      </>
                    )}
                  </div>
                </div>

                {/* 可滚动内容区 */}
                <div className="flex-1 min-h-0 overflow-y-auto overscroll-contain p-4 space-y-2.5">
                  {detailLoading ? (
                    <div className="py-12 flex flex-col items-center justify-center gap-2 text-[var(--text-tertiary)] text-[12px]">
                      <Loader2 className="w-5 h-5 animate-spin text-[#2563EB]" />
                      <span>正在读取云端存储明细...</span>
                    </div>
                  ) : itemCount === 0 ? (
                    <div className="py-12 text-center text-[12px] text-[var(--text-tertiary)]">
                      当前分类暂无记录
                    </div>
                  ) : isLibrary ? (
                    filteredLib.map((it) => {
                      const shared = Boolean(it.quark_dir_fid && (dirCounts.get(it.quark_dir_fid) || 0) > 1);
                      const pctStr = remainingBytes !== null && remainingBytes > 0 && it.total_bytes > 0
                        ? formatStoragePct(it.total_bytes, remainingBytes)
                        : '';
                      return (
                        <div
                          key={it.id}
                          className="subtle-chip rounded-2xl p-3 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5"
                        >
                          <div className="min-w-0 space-y-1">
                            <div className="flex items-start sm:items-center gap-1.5 flex-wrap">
                              <span
                                className={`px-1.5 py-0.5 rounded-md text-[10px] font-medium shrink-0 ${
                                  it.media_type === 'tv'
                                    ? 'bg-indigo-500/12 text-indigo-600 dark:text-indigo-300'
                                    : 'bg-sky-500/12 text-sky-600 dark:text-sky-300'
                                }`}
                              >
                                {it.media_type === 'tv' ? '剧集' : '电影'}
                              </span>
                              <span className="text-[13px] font-medium text-[var(--text-primary)] break-words line-clamp-2">
                                {it.title}
                              </span>
                              {it.year && (
                                <span className="text-[11px] text-[var(--text-tertiary)] shrink-0">
                                  {`(${it.year})`}
                                </span>
                              )}
                              {shared && (
                                <span className="px-1.5 py-0.5 rounded-md text-[10px] font-medium bg-emerald-500/12 text-emerald-700 dark:text-emerald-300 shrink-0">
                                  同源共享
                                </span>
                              )}
                            </div>
                            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-[var(--text-tertiary)] tabular-nums">
                              <span>{`用户：${it.username}`}</span>
                              <span>{`分集：${it.episode_count} 集`}</span>
                              {it.updated_at > 0 && <span>{`更新：${formatCacheUpdatedAt(it.updated_at)}`}</span>}
                            </div>
                          </div>
                          <div className="flex sm:flex-col items-center sm:items-end justify-between gap-1 shrink-0 tabular-nums border-t sm:border-t-0 border-black/5 dark:border-white/5 pt-2 sm:pt-0">
                            <span className="text-[13px] font-semibold text-[var(--text-primary)]">
                              {formatCacheBytes(it.total_bytes)}
                            </span>
                            {pctStr && (
                              <span className="text-[11px] text-[var(--text-tertiary)]">{`占剩余空间 ${pctStr}`}</span>
                            )}
                          </div>
                        </div>
                      );
                    })
                  ) : (
                    previewDetails.map((sess) => {
                      const isDestroying = destroyingSid === sess.id;
                      return (
                        <div
                          key={sess.id}
                          className="subtle-chip rounded-2xl p-3 flex flex-col sm:flex-row sm:items-center justify-between gap-2.5"
                        >
                          <div className="min-w-0 space-y-1 flex-1">
                            <div className="flex items-start sm:items-center gap-1.5 flex-wrap">
                              <span
                                className={`px-1.5 py-0.5 rounded-md text-[10px] font-medium shrink-0 ${
                                  sess.category === 'active'
                                    ? 'bg-emerald-500/12 text-emerald-700 dark:text-emerald-300'
                                    : sess.category === 'history_cached'
                                      ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
                                      : 'bg-black/8 dark:bg-white/10 text-[var(--text-secondary)]'
                                }`}
                              >
                                {sess.category === 'active'
                                  ? '播放中'
                                  : sess.category === 'history_cached'
                                    ? '历史缓存'
                                    : '普通缓存'}
                              </span>
                              <span className="text-[13px] font-medium text-[var(--text-primary)] break-words line-clamp-2">
                                {sess.file_name || '未命名影片'}
                              </span>
                            </div>
                            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-[var(--text-tertiary)] tabular-nums">
                              <span>{`用户：${sess.username}`}</span>
                              <span>{`体积：${formatCacheBytes(sess.total_bytes)}`}</span>
                              <span>{`文件数：${sess.file_count}`}</span>
                              {sess.last_heartbeat_at > 0 && (
                                <span>{`活跃：${formatCacheUpdatedAt(sess.last_heartbeat_at)}`}</span>
                              )}
                            </div>
                          </div>
                          <div className="flex items-center justify-end shrink-0 border-t sm:border-t-0 border-black/5 dark:border-white/5 pt-2 sm:pt-0">
                            <MacButton
                              type="button"
                              size="sm"
                              variant="danger"
                              disabled={isDestroying}
                              onClick={() => handleForceDestroySession(sess.id)}
                            >
                              <Trash2 className="w-3.5 h-3.5" />
                              {isDestroying ? '清理中...' : '强制清理'}
                            </MacButton>
                          </div>
                        </div>
                      );
                    })
                  )}
                </div>

                {/* 固定底部 */}
                <div className="shrink-0 px-4 sm:px-5 py-3 border-t border-black/5 dark:border-white/10 flex items-center justify-between gap-2">
                  <span className="text-[11px] text-[var(--text-tertiary)] truncate">
                    {isLibrary ? '注：同源共享文件在云端只占一份空间' : '强制清理会立刻删除该临时网盘目录'}
                  </span>
                  <div className="flex items-center gap-2 shrink-0">
                    <MacButton
                      type="button"
                      size="sm"
                      variant="secondary"
                      disabled={detailLoading}
                      onClick={() => openStorageDetail(detailScope)}
                    >
                      <RefreshCw className={`w-3.5 h-3.5 ${detailLoading ? 'animate-spin' : ''}`} />
                      刷新
                    </MacButton>
                    <MacButton type="button" size="sm" variant="primary" onClick={() => setDetailScope(null)}>
                      关闭
                    </MacButton>
                  </div>
                </div>
              </motion.div>
            </motion.div>
          );
        })()}
      </AnimatePresence>
    </div>
  );
};
