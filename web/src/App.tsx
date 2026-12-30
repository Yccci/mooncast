import { useEffect, useRef, useState } from 'react';
import { AnimatePresence, MotionConfig, motion } from 'framer-motion';
import { CheckCircle2, AlertCircle, Sparkles, Play, Loader2, X, Tv, ShieldCheck, KeyRound, Search } from 'lucide-react';
import { api, formatBytes, setUnauthorizedHandler } from './api';
import { fmtClock } from './utils/playerMetrics';
import type { DoubanItem, NavTab, SearchItem, UserMe, WatchHistoryItem } from './types';
import {
  isNativePlayerAvailable,
  openNativePlayer,
  openNativeServerSettings,
  subscribeNativeCallbacks,
  syncNativeAuthToken,
  syncNativeTheme,
  triggerNativeCheckUpdate,
  type NativePlayerEpisode,
  type NativePlayerPayload,
} from './utils/nativeBridge';
import { AuthModal } from './components/AuthModal';
import { ChangePasswordModal } from './components/PasswordModals';
import { TopNav } from './components/TopNav';
import { HomeView } from './components/HomeView';
import { ExploreView } from './components/ExploreView';
import { LibraryView } from './components/LibraryView';
import { SubscriptionsView } from './components/SubscriptionsView';
import { HistoryView } from './components/HistoryView';
import { MineView } from './components/MineView';
import { MobileBottomNav } from './components/MobileBottomNav';
import { MobilePullToRefresh } from './components/MobilePullToRefresh';
import { SettingsView } from './components/SettingsView';
import { PreviewTheater, type TheaterInput } from './components/PreviewTheater';
import { useBackHandler } from './utils/backHandler';

interface ToastState {
  id: number;
  msg: string;
  tone: 'info' | 'error';
}

function parseTvPairCodeFromUrl(): string | null {
  try {
    const searchParams = new URLSearchParams(window.location.search);
    const fromSearch = searchParams.get('tv_pair')?.trim();
    if (fromSearch) return fromSearch;
    const hash = window.location.hash || '';
    const qIdx = hash.indexOf('?');
    const hashQuery = qIdx >= 0 ? hash.slice(qIdx + 1) : hash.replace(/^#\/?/, '');
    if (hashQuery.includes('tv_pair=')) {
      const hashParams = new URLSearchParams(hashQuery);
      const fromHash = hashParams.get('tv_pair')?.trim();
      if (fromHash) return fromHash;
    }
  } catch {
    // ignore malformed URL
  }
  return null;
}

function clearTvPairFromUrl(): void {
  try {
    const url = new URL(window.location.href);
    url.searchParams.delete('tv_pair');
    if (url.hash.includes('tv_pair=')) {
      const qIdx = url.hash.indexOf('?');
      if (qIdx >= 0) {
        const prefix = url.hash.slice(0, qIdx);
        const hp = new URLSearchParams(url.hash.slice(qIdx + 1));
        hp.delete('tv_pair');
        const rest = hp.toString();
        url.hash = rest ? `${prefix}?${rest}` : prefix;
      } else {
        url.hash = '';
      }
    }
    window.history.replaceState(null, '', url.pathname + url.search + url.hash);
  } catch {
    // ignore
  }
}

function buildNativePlayerPayload(input: TheaterInput): NativePlayerPayload {
  const savedByName = new Map<string, string>();
  for (const f of input.session?.files || []) {
    if (f.is_video) savedByName.set(f.file_name, f.fid);
  }
  if (input.play.file_name && input.play.file_id) {
    savedByName.set(input.play.file_name, input.play.file_id);
  }

  let episodes: NativePlayerEpisode[] = [];
  if (input.mode === 'library' && input.episodes?.length) {
    episodes = input.episodes.map((ep) => ({
      fid: ep.quark_fid,
      name: ep.title || ep.file_name,
      fileName: ep.file_name,
      size: ep.file_size,
      episodeId: ep.id,
      id: ep.id,
    }));
  } else if (input.shareEpisodes?.length) {
    episodes = input.shareEpisodes.map((sf) => ({
      fid: input.session?.share_fid_map?.[sf.fid]?.fid ||
        (sf.fid === input.shareFid ? input.play.file_id : '') ||
        (input.shareEpisodes?.filter(v => v.file_name === sf.file_name).length === 1 ? savedByName.get(sf.file_name) : '') || '',
      shareFid: sf.fid,
      name: sf.file_name,
      fileName: sf.file_name,
      size: sf.size,
    }));
  } else if (input.session?.files?.length) {
    episodes = input.session.files
      .filter((f) => f.is_video)
      .map((f) => ({
        fid: f.fid,
        shareFid: Object.entries(input.session?.share_fid_map || {}).find(([, saved]) => saved.fid === f.fid)?.[0] ||
          (f.fid === input.play.file_id ? input.shareFid : undefined),
        name: f.file_name,
        fileName: f.file_name,
        size: f.size,
      }));
  }

  if (episodes.length === 0) {
    episodes = [
      {
        fid: input.play.file_id,
        shareFid: input.shareFid,
        name: input.play.file_name || input.title,
        fileName: input.play.file_name,
        size: input.play.file_size,
      },
    ];
  }

  let currentIndex = input.play.file_id
    ? episodes.findIndex((ep) => ep.fid && ep.fid === input.play.file_id)
    : -1;
  if (currentIndex < 0 && input.play.file_name) {
    const matches = episodes.map((ep, index) => ({ ep, index })).filter(({ ep }) =>
      ep.fileName === input.play.file_name || ep.name === input.play.file_name
    );
    if (matches.length === 1) {
      currentIndex = matches[0].index;
      if (input.mode === 'preview') episodes[currentIndex] = { ...episodes[currentIndex], fid: input.play.file_id, shareFid: input.shareFid || episodes[currentIndex].shareFid };
    }
  }
  if (currentIndex < 0 && input.mode === 'preview' && input.play.file_id) {
    currentIndex = episodes.length;
    episodes.push({ fid: input.play.file_id, shareFid: input.shareFid, name: input.play.file_name || input.title, fileName: input.play.file_name, size: input.play.file_size });
  }
  if (currentIndex < 0) currentIndex = 0;

  const subtitles = (input.cloudSubtitles || []).map((s) => ({
    fid: s.fid,
    fileName: s.file_name,
    url: s.url,
  }));

  return {
    mode: input.mode,
    title: input.title,
    fid: input.play.file_id,
    mediaKey: input.mediaKey,
    mediaId: input.libraryItemId,
    sessionId: input.session?.id,
    posterPath: input.posterPath,
    resumeSec: input.resumeSec,
    currentIndex,
    episodes,
    subtitles: subtitles.length > 0 ? subtitles : undefined,
    shareUrl:
      input.session?.share_url ||
      input.shareUrl ||
      (input.mediaKey.startsWith('share:') ? input.mediaKey.slice(6) : undefined),
    sharePwd: input.session?.share_pwd || input.sharePwd || undefined,
    serverOrigin: window.location.origin,
    preferredSubtitleFid: input.preferredSubtitleFid,
    preferredSubtitleName: input.preferredSubtitleName,
    shareDirectoryReady: input.shareDirectoryReady,
    cachedOnly: input.cachedOnly,
  };
}

export function App() {
  const [user, setUser] = useState<UserMe>({ authenticated: false, role: 'guest', allow_register: true });
  const [authReady, setAuthReady] = useState(false);
  const [showAuthModal, setShowAuthModal] = useState(false);
  const pendingActionRef = useRef<(() => void) | null>(null);
  const [authHint, setAuthHint] = useState<string>('');

  const [tab, setTab] = useState<NavTab>('home');
  const tabRef = useRef<NavTab>('home');
  tabRef.current = tab;
  const userRoleRef = useRef(user.role);
  userRoleRef.current = user.role;
  const tabScrollRef = useRef<Partial<Record<NavTab, number>>>({});

  const switchTab = (next: NavTab) => {
    if (next === 'settings' && userRoleRef.current !== 'admin') return;
    const currentTab = tabRef.current;
    tabScrollRef.current[currentTab] = window.scrollY || document.documentElement.scrollTop || 0;
    tabRef.current = next;
    setTab(next);
    requestAnimationFrame(() =>
      requestAnimationFrame(() =>
        window.scrollTo({ top: tabScrollRef.current[next] ?? 0, behavior: 'auto' })
      )
    );
  };
  const [dark, setDark] = useState(() => localStorage.getItem('mooncast.theme') === 'dark');
  const [changePwdOpen, setChangePwdOpen] = useState(false);
  const [switchTarget, setSwitchTarget] = useState<WatchHistoryItem | null>(null);
  const [switchRecs, setSwitchRecs] = useState<SearchItem[]>([]);
  const [loadingRecs, setLoadingRecs] = useState(false);
  const [switchRecsErr, setSwitchRecsErr] = useState('');
  const [switchingUrl, setSwitchingUrl] = useState<string | null>(null);

  const openSmartSourceSwitch = async (h: WatchHistoryItem) => {
    setSwitchTarget(h);
    setSwitchRecs([]);
    setSwitchRecsErr('');
    setLoadingRecs(true);
    try {
      const res = await api.recommendSources(h.title, h.episode_name);
      setSwitchRecs(res.items || []);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : '搜寻替代源失败';
      setSwitchRecsErr(msg);
      notify(msg, 'error');
    } finally {
      setLoadingRecs(false);
    }
  };

  const handlePlayCachedHistory = async () => {
    if (!switchTarget || switchingUrl) return;
    const history = switchTarget;
    setSwitchingUrl('cached-only');
    try {
      const res = await api.resumeHistory({ history_id: history.id, cached_only: true });
      const { resolveHistoryTheaterInput } = await import('./utils/historyPlay');
      const input = await resolveHistoryTheaterInput(history, res);
      setSwitchTarget(null);
      launchTheater(input);
    } catch (err: unknown) {
      notify(err instanceof Error ? err.message : '已转存文件暂不可播放', 'error');
    } finally {
      setSwitchingUrl(null);
    }
  };

  const handleConfirmSwitchSource = async (item: SearchItem) => {
    if (!switchTarget) return;
    setSwitchingUrl(item.url);
    try {
      const res = await api.switchSourceAndPlay({
        share_url: item.url,
        share_pwd: item.password,
        title: switchTarget.title,
        episode_name: switchTarget.episode_name,
        position_sec: switchTarget.position_sec,
      });
      const sibVideos = (res.share_files || []).filter((f) => f.is_video);
      const sibSubs = (res.share_files || []).filter((f) => f.is_subtitle);
      setSwitchTarget(null);
      launchTheater({
        mode: 'preview',
        title: switchTarget.title,
        mediaKey: switchTarget.media_key,
        posterPath: switchTarget.poster_path,
        resumeSec: res.resume_sec,
        session: res.session,
        play: res.play,
        cloudSubtitles: res.subtitles,
        shareEpisodes: sibVideos,
        shareSubtitles: sibSubs,
        shareUrl: res.session?.share_url || item.url,
        sharePwd: res.session?.share_pwd || item.password,
      });
      notify(
        res.matched_episode > 0
          ? `已切换新源并匹配第 ${res.matched_episode} 集，接续上次进度播放`
          : '已切换新源并接续上次进度播放'
      );
    } catch (err: unknown) {
      notify(err instanceof Error ? err.message : '换源播放失败', 'error');
    } finally {
      setSwitchingUrl(null);
    }
  };

  const [theater, setTheater] = useState<TheaterInput | null>(null);
  const [libRefresh, setLibRefresh] = useState(0);
  const [historyRefresh, setHistoryRefresh] = useState(0);
  const [tabRefreshNonce, setTabRefreshNonce] = useState(0);
  const [isMobileViewport, setIsMobileViewport] = useState(() =>
    typeof window !== 'undefined' ? window.innerWidth < 768 : false
  );

  useEffect(() => {
    if (typeof window === 'undefined') return;
    const mq = window.matchMedia('(max-width: 767px)');
    const onChange = () => setIsMobileViewport(mq.matches);
    onChange();
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, []);
  const [focusSearchSignal, setFocusSearchSignal] = useState(0);
  const [externalSearch, setExternalSearch] = useState<{ kw: string; posterUrl?: string; discovery?: DoubanItem; nonce: number } | null>(null);
  const [toast, setToast] = useState<ToastState | null>(null);
  const [nativeShell, setNativeShell] = useState(() => isNativePlayerAvailable());
  const [tvPairCode, setTvPairCode] = useState<string | null>(() => parseTvPairCodeFromUrl());
  const [confirmingTvPair, setConfirmingTvPair] = useState(false);
  const [tvPairErr, setTvPairErr] = useState('');

  const launchTheater = (input: TheaterInput) => {
    if (isNativePlayerAvailable() && openNativePlayer(buildNativePlayerPayload(input))) {
      return;
    }
    setTheater(input);
  };

  const notify = (msg: string, tone: 'info' | 'error' = 'info') => {
    const id = Date.now();
    setToast({ id, msg, tone });
    window.setTimeout(() => {
      setToast((curr) => (curr?.id === id ? null : curr));
    }, 2600);
  };

  useEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
    localStorage.setItem('mooncast.theme', dark ? 'dark' : 'light');
    syncNativeTheme(dark);
  }, [dark]);

  const refreshingUnauthorizedRef = useRef(false);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      syncNativeAuthToken('');
      setTheater(null);
      setUser((prev) => ({
        authenticated: false,
        role: 'guest',
        allow_register: prev.allow_register,
        require_login: prev.require_login,
        guest_search_enabled: prev.guest_search_enabled,
        session_expired: true,
      }));
      switchTab('home');
      if (!refreshingUnauthorizedRef.current) {
        refreshingUnauthorizedRef.current = true;
        api
          .me()
          .then((me) => {
            if (!me.authenticated && me.session_expired) syncNativeAuthToken('');
            setUser({ ...me, session_expired: me.session_expired ?? true });
            setShowAuthModal(!me.require_login);
          })
          .catch(() => {
            setShowAuthModal(true);
          })
          .finally(() => {
            refreshingUnauthorizedRef.current = false;
          });
      }
    });
    api
      .me()
      .then((me) => {
        if (!me.authenticated && me.session_expired) syncNativeAuthToken('');
        setUser(me);
      })
      .catch(() => setUser({ authenticated: false, role: 'guest', allow_register: true }))
      .finally(() => setAuthReady(true));
  }, []);

  const refreshAccessPolicy = () => {
    api
      .me()
      .then((me) => {
        if (!me.authenticated && me.session_expired) syncNativeAuthToken('');
        setUser(me);
      })
      .catch(() => {});
  };

  const handleSessionsInvalidated = () => {
    syncNativeAuthToken('');
    setTheater(null);
    setShowAuthModal(false);
    setUser((prev) => ({
      authenticated: false,
      role: 'guest',
      allow_register: prev.allow_register,
      require_login: true,
      guest_search_enabled: prev.guest_search_enabled,
      session_expired: true,
    }));
    switchTab('home');
  };

  const openAuthModal = (afterAuth?: () => void, hint?: string) => {
    pendingActionRef.current = afterAuth || null;
    setAuthHint(hint || '');
    setShowAuthModal(true);
  };

  useEffect(() => {
    const syncNative = () => {
      if (isNativePlayerAvailable()) {
        setNativeShell(true);
      }
    };
    syncNative();
    window.addEventListener('mooncast:native-ready', syncNative);
    window.addEventListener('load', syncNative);
    const t1 = window.setTimeout(syncNative, 400);
    const t2 = window.setTimeout(syncNative, 1500);
    const unsub = subscribeNativeCallbacks({
      onPlayerClosed: () => {
        setHistoryRefresh((n) => n + 1);
        window.dispatchEvent(new CustomEvent('mooncast:history-updated'));
      },
      onPreviewDestroyed: () => {
        setHistoryRefresh((n) => n + 1);
        window.dispatchEvent(new CustomEvent('mooncast:history-updated'));
      },
    });
    return () => {
      window.removeEventListener('mooncast:native-ready', syncNative);
      window.removeEventListener('load', syncNative);
      window.clearTimeout(t1);
      window.clearTimeout(t2);
      unsub();
    };
  }, []);

  useEffect(() => {
    const onHash = () => {
      const pairCode = parseTvPairCodeFromUrl();
      if (pairCode) {
        setTvPairCode(pairCode);
        setTvPairErr('');
      }
    };
    window.addEventListener('hashchange', onHash);
    return () => window.removeEventListener('hashchange', onHash);
  }, []);

  const triggerSearchFromNavOrHome = (kw: string, posterUrl?: string, discovery?: DoubanItem) => {
    switchTab('explore');
    setExternalSearch({ kw, posterUrl, discovery, nonce: Date.now() });
  };

  const dismissTvPair = () => {
    setTvPairCode(null);
    setTvPairErr('');
    clearTvPairFromUrl();
  };

  const closeAuthModal = () => {
    pendingActionRef.current = null;
    setAuthHint('');
    setShowAuthModal(false);
  };

  const closeSwitchModal = () => {
    if (switchingUrl) return;
    setSwitchTarget(null);
  };

  useEffect(() => {
    if (!switchTarget) return;
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && !switchingUrl) {
        setSwitchTarget(null);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [switchTarget, switchingUrl]);

  // 按 LIFO 优先级从底到顶注册返回拦截：Tab 回首页 -> 换源/放映室/TV配对 -> 登录弹窗
  useBackHandler(tab !== 'home', () => switchTab('home'));
  useBackHandler(Boolean(switchTarget), closeSwitchModal);
  useBackHandler(Boolean(theater), () => setTheater(null));
  useBackHandler(Boolean(tvPairCode && authReady), dismissTvPair);
  useBackHandler(showAuthModal, closeAuthModal);

  if (!authReady) {
    return <div className="min-h-screen" />;
  }

  if (user.require_login && !user.authenticated) {
    const gateHint = tvPairCode
      ? '管理员已开启仅限登录访问，请先登录后再确认授权客厅电视'
      : user.session_expired
        ? '登录凭证已失效（管理员开启了强制登录），请重新登录后继续使用'
        : '管理员已开启仅限登录访问，请使用已开通的账号登录';
    return (
      <MotionConfig reducedMotion="user">
        <div className="min-h-screen flex flex-col transition-colors duration-300">
          <AnimatePresence>
            {toast && (
              <motion.div
                key={toast.id}
                initial={{ opacity: 0, y: -24, scale: 0.92 }}
                animate={{ opacity: 1, y: 0, scale: 1 }}
                exit={{ opacity: 0, y: -18, scale: 0.94 }}
                transition={{ type: 'spring', stiffness: 460, damping: 32 }}
                className="fixed top-4 left-1/2 -translate-x-1/2 z-[80] glass-sheet px-4 py-2 rounded-full flex items-center gap-2 text-[13px] font-medium shadow-2xl"
              >
                {toast.tone === 'error' ? (
                  <AlertCircle className="w-4 h-4 text-rose-500 shrink-0" />
                ) : (
                  <CheckCircle2 className="w-4 h-4 text-emerald-500 shrink-0" />
                )}
                <span>{toast.msg}</span>
              </motion.div>
            )}
          </AnimatePresence>
          <AuthModal
            allowRegister={user.allow_register}
            hint={gateHint}
            closable={false}
            nativeShell={nativeShell}
            onNativeSettings={() => openNativeServerSettings()}
            onClose={() => {}}
            onSuccess={(loggedInUser) => {
              setUser((prev) => ({
                ...loggedInUser,
                require_login: prev.require_login,
                guest_search_enabled: prev.guest_search_enabled,
              }));
              setAuthHint('');
              setShowAuthModal(false);
              notify(`欢迎回来，${loggedInUser.display_name || loggedInUser.username}`);
              refreshAccessPolicy();
              const cb = pendingActionRef.current;
              pendingActionRef.current = null;
              if (cb) cb();
            }}
          />
        </div>
      </MotionConfig>
    );
  }

  const handleConfirmTvPair = async () => {
    if (!tvPairCode || confirmingTvPair) return;
    setConfirmingTvPair(true);
    setTvPairErr('');
    try {
      await api.confirmTvQrLogin(tvPairCode);
      notify('已授权客厅电视登录');
      dismissTvPair();
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : '电视扫码授权失败，请重试';
      setTvPairErr(msg);
      notify(msg, 'error');
    } finally {
      setConfirmingTvPair(false);
    }
  };

  const handlePullRefresh = async () => {
    try {
      const me = await api.me();
      setUser(me);
    } catch {
      // ignore transient auth check error on pull-to-refresh
    }
    if (tab === 'library') {
      setLibRefresh((n) => n + 1);
    } else if (tab === 'home' || tab === 'history') {
      setHistoryRefresh((n) => n + 1);
    } else {
      setTabRefreshNonce((n) => n + 1);
    }
    notify('已刷新当前页面');
  };

  const handleLogout = async () => {
    await api.logout().catch(() => {});
    syncNativeAuthToken('');
    const requireLogin = Boolean(user.require_login);
    setUser((prev) => ({
      authenticated: false,
      role: 'guest',
      allow_register: prev.allow_register,
      require_login: prev.require_login,
      guest_search_enabled: prev.guest_search_enabled,
    }));
    switchTab('home');
    notify(requireLogin ? '已退出登录' : '已切换为游客模式');
    refreshAccessPolicy();
  };

  const sheetOpen = Boolean(theater || showAuthModal || switchTarget || (tvPairCode && authReady));

  return (
    <MotionConfig reducedMotion="user">
      <div className="min-h-screen flex flex-col transition-colors duration-300">
        {/* Dynamic Island Notification Pill */}
        <AnimatePresence>
          {toast && (
            <motion.div
              key={toast.id}
              initial={{ opacity: 0, y: -24, scale: 0.92 }}
              animate={{ opacity: 1, y: 0, scale: 1 }}
              exit={{ opacity: 0, y: -18, scale: 0.94 }}
              transition={{ type: 'spring', stiffness: 460, damping: 32 }}
              className="fixed top-4 left-1/2 -translate-x-1/2 z-[80] glass-sheet px-4 py-2 rounded-full flex items-center gap-2 text-[13px] font-medium shadow-2xl"
            >
              {toast.tone === 'error' ? (
                <AlertCircle className="w-4 h-4 text-rose-500 shrink-0" />
              ) : (
                <CheckCircle2 className="w-4 h-4 text-emerald-500 shrink-0" />
              )}
              <span>{toast.msg}</span>
            </motion.div>
          )}
        </AnimatePresence>

        {/* Sticky Top macOS Frosted Glass Header */}
        <TopNav
          active={tab}
          user={user}
          dark={dark}
          onToggleTheme={setDark}
          onSelectTab={(next) => {
            switchTab(next);
            if (next === 'explore') {
              setFocusSearchSignal((s) => s + 1);
            }
          }}
          onQuickSearch={triggerSearchFromNavOrHome}
          onOpenAuth={() => openAuthModal()}
          onOpenChangePassword={() => setChangePwdOpen(true)}
          onLogout={handleLogout}
          nativeShell={nativeShell}
          onNativeSettings={() => openNativeServerSettings()}
          onNativeCheckUpdate={() => triggerNativeCheckUpdate()}
        />

        {/* Main Content Workspace */}
        <motion.main
          animate={{
            scale: sheetOpen ? 0.988 : 1,
            opacity: sheetOpen ? 0.88 : 1,
          }}
          transition={{ type: 'spring', stiffness: 360, damping: 34 }}
          className="flex-1 w-full max-w-7xl mx-auto px-4 sm:px-6 lg:px-8 py-5 pb-24 md:pb-5"
        >
          <MobilePullToRefresh disabled={sheetOpen || Boolean(switchTarget)} onRefresh={handlePullRefresh}>
          <AnimatePresence mode={isMobileViewport ? 'sync' : 'wait'}>
            <motion.div
              key={tab}
              initial={isMobileViewport ? { opacity: 0.72, y: 6 } : { opacity: 0, y: 12, scale: 0.992 }}
              animate={isMobileViewport ? { opacity: 1, y: 0 } : { opacity: 1, y: 0, scale: 1 }}
              exit={isMobileViewport ? { opacity: 0, transition: { duration: 0.06 } } : { opacity: 0, y: -8, scale: 0.992 }}
              transition={
                isMobileViewport
                  ? { duration: 0.14, ease: [0.22, 1, 0.36, 1] }
                  : { type: 'spring', stiffness: 380, damping: 32 }
              }
            >
              {tab === 'home' && (
                <HomeView
                  refreshTrigger={historyRefresh}
                  user={user}
                  onSelectTitle={triggerSearchFromNavOrHome}
                  onGoSearch={() => {
                    switchTab('explore');
                    setFocusSearchSignal((s) => s + 1);
                  }}
                  onNavigate={switchTab}
                  onPlayHistory={(input) => launchTheater(input)}
                  onNeedSwitchSource={openSmartSourceSwitch}
                  onNotify={notify}
                />
              )}
              {tab === 'explore' && (
                <ExploreView
                  user={user}
                  onNavigate={switchTab}
                  onOpenAuth={() => openAuthModal()}
                  focusSearchSignal={focusSearchSignal}
                  externalSearch={externalSearch}
                  onConsumeExternalSearch={() => setExternalSearch(null)}
                  onNotify={notify}
                  onCollectedFolder={(title) => {
                    setLibRefresh((n) => n + 1);
                    notify(`《${title}》已按选定子文件夹收藏入库并完成海报刮削`);
                  }}
                  onOpenTheater={({
                    prepared,
                    siblingVideos,
                    siblingSubtitles,
                    folderName,
                    folderPath,
                    posterPath,
                    preferredSubtitleName,
                    preferredSubtitleFid,
                  }) =>
                    launchTheater({
                      mode: 'preview',
                      title: folderName || prepared.session.file_name,
                      mediaKey: `share:${prepared.session.share_url}`,
                      posterPath,
                      session: prepared.session,
                      play: prepared.play,
                      cloudSubtitles: prepared.subtitles,
                      folderPath,
                      shareEpisodes: siblingVideos,
                      shareSubtitles: siblingSubtitles,
                      shareUrl: prepared.session.share_url,
                      sharePwd: prepared.session.share_pwd,
                      preferredSubtitleName,
                      preferredSubtitleFid,
                    })
                  }
                />
              )}
              {tab === 'library' && user.authenticated && (
                <LibraryView
                  refreshTrigger={libRefresh}
                  onNotify={notify}
                  onPlayLibrary={(input) => launchTheater(input)}
                  onOpenSubscriptions={() => switchTab('subscriptions')}
                />
              )}
              {tab === 'subscriptions' && user.authenticated && (
                <SubscriptionsView
                  isAdmin={user.role === 'admin'}
                  refreshTrigger={tabRefreshNonce}
                  onNotify={notify}
                  onOpenLibrary={() => switchTab('library')}
                />
              )}
              {tab === 'history' && user.authenticated && (
                <HistoryView
                  refreshTrigger={historyRefresh}
                  onNotify={notify}
                  onPlayHistory={(input) => launchTheater(input)}
                  onNeedSwitchSource={openSmartSourceSwitch}
                />
              )}
              {tab === 'settings' && user.authenticated && user.role === 'admin' && (
                <SettingsView
                  onNotify={notify}
                  onAccessPolicyChanged={refreshAccessPolicy}
                  onSessionsInvalidated={handleSessionsInvalidated}
                />
              )}
              {tab === 'mine' && (
                <MineView
                  user={user}
                  nativeShell={nativeShell}
                  onNavigate={switchTab}
                  onOpenAuth={() => openAuthModal()}
                  onOpenChangePassword={() => setChangePwdOpen(true)}
                  onLogout={handleLogout}
                  onNotify={notify}
                  onPlayHistory={(input) => launchTheater(input)}
                  onNeedSwitchSource={openSmartSourceSwitch}
                />
              )}
            </motion.div>
          </AnimatePresence>
          </MobilePullToRefresh>
        </motion.main>

        <MobileBottomNav
          active={tab}
          user={user}
          onSelectTab={(next) => {
            switchTab(next);
            if (next === 'explore') {
              setFocusSearchSignal((s) => s + 1);
            }
          }}
          onOpenAuth={() => openAuthModal()}
        />

        <AnimatePresence>
          {theater && (
            <PreviewTheater
              input={theater}
              user={user}
              onRequireAuth={(afterAuth) => openAuthModal(afterAuth)}
              onNotify={notify}
              onCollected={(title) => {
                setLibRefresh((n) => n + 1);
                notify(`《${title}》已收藏至个人影库并完成海报刮削`);
              }}
              onClose={() => {
                setTheater(null);
              }}
            />
          )}
        </AnimatePresence>

        <AnimatePresence>
          {switchTarget && (
            <motion.div
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              transition={{ duration: isMobileViewport ? 0.16 : 0.2 }}
              className="fixed inset-0 z-[60] bg-black/55 md:backdrop-blur-sm flex items-end md:items-center justify-center p-0 md:p-4"
              onClick={closeSwitchModal}
            >
              <motion.div
                initial={isMobileViewport ? { opacity: 0, y: 36 } : { opacity: 0, y: 16, scale: 0.96 }}
                animate={{ opacity: 1, y: 0, scale: 1 }}
                exit={isMobileViewport ? { opacity: 0, y: 28 } : { opacity: 0, y: 10, scale: 0.97 }}
                transition={
                  isMobileViewport
                    ? { duration: 0.22, ease: [0.22, 1, 0.36, 1] }
                    : { type: 'spring', stiffness: 420, damping: 32 }
                }
                onClick={(e) => e.stopPropagation()}
                className="w-full md:max-w-lg rounded-t-[28px] md:rounded-[26px] max-h-[82dvh] flex flex-col overflow-hidden glass-sheet border border-[var(--border-hairline)] shadow-2xl"
              >
                <div className="md:hidden pt-2.5 pb-1 flex justify-center shrink-0">
                  <span className="w-10 h-1 rounded-full bg-black/15 dark:bg-white/20" />
                </div>

                {/* Header */}
                <div className="shrink-0 px-4 md:px-5 pt-2 md:pt-4 pb-3 border-b border-[var(--border-hairline)] flex items-start justify-between gap-3">
                  <div className="flex items-start gap-2.5 min-w-0 flex-1">
                    <div className="w-9 h-9 rounded-2xl bg-[#2563EB]/15 text-[#2563EB] flex items-center justify-center shrink-0 mt-0.5">
                      <Sparkles className="w-4 h-4" />
                    </div>
                    <div className="min-w-0 flex-1">
                      <h3 className="text-[15px] md:text-[16px] font-bold text-[var(--text-primary)] truncate">
                        智能换源推荐 · {switchTarget.title}
                      </h3>
                      <p className="text-[12px] text-[var(--text-secondary)] truncate mt-0.5">
                        上次观看：{switchTarget.episode_name || '正片'} · 已播 {fmtClock(switchTarget.position_sec)}
                      </p>
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={closeSwitchModal}
                    disabled={Boolean(switchingUrl)}
                    aria-label="关闭换源推荐"
                    className="min-w-[44px] min-h-[44px] md:min-w-[36px] md:min-h-[36px] rounded-full subtle-chip subtle-chip-hover flex items-center justify-center text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer shrink-0 disabled:opacity-40"
                  >
                    <X className="w-4 h-4" />
                  </button>
                </div>

                <p className="px-4 md:px-5 pt-3 text-[12px] text-[var(--text-secondary)]">原片源已失效或无法恢复上次剧集，请选择其他片源；也可以尝试仅播放已转存文件。</p>
                {/* Body */}
                <div className="flex-1 min-h-0 overflow-y-auto px-4 md:px-5 py-3 space-y-2.5">
                  {loadingRecs ? (
                    <div className="py-12 flex flex-col items-center justify-center gap-2.5 text-center">
                      <Loader2 className="w-6 h-6 animate-spin text-[#2563EB]" />
                      <div className="text-[13px] font-medium text-[var(--text-primary)]">
                        正在检索并验活可用夸克片源…
                      </div>
                      <div className="text-[11.5px] text-[var(--text-secondary)]">
                        匹配到新源后将自动定位集数并接续上次进度播放
                      </div>
                    </div>
                  ) : switchRecs.length > 0 ? (
                    switchRecs.map((item) => {
                      const isSwitching = switchingUrl === item.url;
                      return (
                        <button
                          key={item.url}
                          type="button"
                          onClick={() => handleConfirmSwitchSource(item)}
                          disabled={Boolean(switchingUrl)}
                          className={`w-full min-h-[44px] text-left bento-card rounded-2xl p-3.5 transition-colors flex items-start justify-between gap-3 cursor-pointer disabled:opacity-60 ${
                            isSwitching
                              ? 'border-[#2563EB]/60 bg-[#2563EB]/5'
                              : 'hover:border-[#2563EB]/40 active:scale-[0.99]'
                          }`}
                        >
                          <div className="min-w-0 flex-1 space-y-1.5">
                            <div className="text-[13.5px] font-semibold leading-snug text-[var(--text-primary)] break-words line-clamp-2">
                              {item.title}
                            </div>
                            <div className="flex items-center flex-wrap gap-1.5">
                              {item.verified && (
                                <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] font-medium bg-emerald-500/12 text-emerald-600 dark:text-emerald-400 whitespace-nowrap shrink-0">
                                  <ShieldCheck className="w-3 h-3" />
                                  已验活
                                </span>
                              )}
                              {item.password && (
                                <span className="inline-flex items-center gap-1 px-2 py-0.5 rounded-md text-[11px] bg-amber-500/12 text-amber-600 dark:text-amber-300 border border-amber-500/20 whitespace-nowrap shrink-0">
                                  <KeyRound className="w-3 h-3" />
                                  {item.password}
                                </span>
                              )}
                              {typeof item.share_size === 'number' && item.share_size > 0 && (
                                <span className="inline-flex items-center px-2 py-0.5 rounded-md text-[11px] font-medium bg-violet-500/12 text-violet-700 dark:text-violet-300 tabular-nums whitespace-nowrap shrink-0">
                                  {formatBytes(item.share_size)}
                                </span>
                              )}
                              {typeof item.episode_count === 'number' && item.episode_count > 0 && (
                                <span className="inline-flex items-center px-2 py-0.5 rounded-md text-[11px] font-medium bg-indigo-500/12 text-indigo-700 dark:text-indigo-300 tabular-nums whitespace-nowrap shrink-0">
                                  {item.episode_count} 集
                                </span>
                              )}
                              {item.tags?.slice(0, 4).map((tag) => (
                                <span
                                  key={tag}
                                  className={`px-2 py-0.5 rounded-md text-[11px] font-medium whitespace-nowrap ${
                                    tag === '4K' || tag === '杜比' || tag === 'HDR'
                                      ? 'bg-[#2563EB]/12 text-[#2563EB] dark:text-[#60A5FA]'
                                      : 'subtle-chip text-[var(--text-secondary)]'
                                  }`}
                                >
                                  {tag}
                                </span>
                              ))}
                              {(item.source || item.datetime) && (
                                <span className="text-[11px] text-[var(--text-tertiary)] truncate max-w-full">
                                  {item.source}
                                  {item.datetime ? ` · ${item.datetime}` : ''}
                                </span>
                              )}
                            </div>
                          </div>

                          <div className="shrink-0 flex items-center gap-1.5 pt-0.5 text-[12px] font-medium text-[#2563EB]">
                            {isSwitching ? (
                              <>
                                <Loader2 className="w-4 h-4 animate-spin" />
                                <span>切换中</span>
                              </>
                            ) : (
                              <>
                                <Play className="w-4 h-4 fill-current" />
                                <span className="hidden sm:inline">换源续播</span>
                              </>
                            )}
                          </div>
                        </button>
                      );
                    })
                  ) : (
                    <div className="subtle-chip rounded-2xl p-4 text-center space-y-2">
                      <AlertCircle className="w-6 h-6 mx-auto text-amber-500" />
                      <div className="text-[13px] font-medium text-[var(--text-primary)]">
                        {switchRecsErr || '暂未自动匹配到可用替代源'}
                      </div>
                      <p className="text-[11.5px] text-[var(--text-secondary)] leading-relaxed">
                        可前往搜片页输入片名手动检索并选择其他可用网盘资源
                      </p>
                    </div>
                  )}
                </div>

                {/* Footer */}
                <div className="shrink-0 px-4 md:px-5 pt-3 pb-[calc(1rem+env(safe-area-inset-bottom))] md:pb-5 border-t border-[var(--border-hairline)] flex flex-wrap items-center justify-between gap-2">
                  <button
                    type="button"
                    disabled={Boolean(switchingUrl)}
                    onClick={() => {
                      const title = switchTarget.title;
                      const poster = switchTarget.poster_path || undefined;
                      setSwitchTarget(null);
                      triggerSearchFromNavOrHome(title, poster);
                    }}
                    className={`min-h-[44px] px-4 py-2 rounded-full text-[13px] font-medium inline-flex items-center justify-center gap-1.5 cursor-pointer disabled:opacity-50 ${
                      !loadingRecs && switchRecs.length === 0
                        ? 'bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white shadow-sm shadow-blue-500/25 hover:brightness-105'
                        : 'subtle-chip subtle-chip-hover text-[var(--text-primary)]'
                    }`}
                  >
                    <Search className="w-3.5 h-3.5" />
                    前往搜片页手动搜源
                  </button>
                  <button type="button" disabled={Boolean(switchingUrl)} onClick={handlePlayCachedHistory}
                    className="min-h-[44px] px-4 py-2 rounded-full subtle-chip subtle-chip-hover text-[13px] font-medium cursor-pointer disabled:opacity-50">
                    {switchingUrl === 'cached-only' ? '正在检查缓存…' : '播放已转存'}
                  </button>
                  <button
                    type="button"
                    disabled={Boolean(switchingUrl)}
                    onClick={closeSwitchModal}
                    className="min-h-[44px] px-4 py-2 rounded-full subtle-chip subtle-chip-hover text-[13px] font-medium text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer disabled:opacity-50"
                  >
                    取消
                  </button>
                </div>
              </motion.div>
            </motion.div>
          )}
        </AnimatePresence>

        <AnimatePresence>
          {tvPairCode && authReady && !showAuthModal && (
            <motion.div
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              className="fixed inset-0 z-50 bg-black/55 backdrop-blur-sm flex items-center justify-center p-4"
              onClick={dismissTvPair}
            >
              <motion.div
                initial={{ scale: 0.94, opacity: 0, y: 12 }}
                animate={{ scale: 1, opacity: 1, y: 0 }}
                exit={{ scale: 0.96, opacity: 0, y: 8 }}
                transition={{ type: 'spring', stiffness: 420, damping: 32 }}
                onClick={(e) => e.stopPropagation()}
                className="w-full max-w-sm rounded-3xl glass-sheet border border-[var(--border-hairline)] p-6 space-y-4 shadow-2xl"
              >
                <div className="flex items-start justify-between gap-3">
                  <div className="flex items-center gap-3 min-w-0">
                    <div className="w-10 h-10 rounded-2xl bg-[#2563EB]/15 text-[#2563EB] flex items-center justify-center shrink-0">
                      <Tv className="w-5 h-5" />
                    </div>
                    <div className="min-w-0">
                      <h3 className="text-[16px] font-bold">确认授权登录客厅电视</h3>
                      <p className="text-[12px] text-[var(--text-secondary)]">
                        配对码：<span className="font-mono font-semibold text-[var(--text-primary)]">{tvPairCode}</span>
                      </p>
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={dismissTvPair}
                    className="w-8 h-8 rounded-full subtle-chip flex items-center justify-center text-[var(--text-secondary)] hover:text-[var(--text-primary)] cursor-pointer shrink-0"
                  >
                    <X className="w-4 h-4" />
                  </button>
                </div>

                {user.authenticated ? (
                  <div className="space-y-3">
                    <div className="subtle-chip rounded-2xl p-3.5 text-[12px] text-[var(--text-secondary)] leading-relaxed">
                      即将使用当前账号{' '}
                      <span className="font-semibold text-[var(--text-primary)]">
                        {user.display_name || user.username}
                      </span>{' '}
                      授权客厅电视端免密登录，请确认该电视设备为您本人操作。
                    </div>
                    {tvPairErr && (
                      <div className="rounded-xl bg-rose-500/12 border border-rose-500/20 px-3 py-2 text-[12px] text-rose-500">
                        {tvPairErr}
                      </div>
                    )}
                    <div className="flex items-center justify-end gap-2 pt-1">
                      <button
                        type="button"
                        onClick={dismissTvPair}
                        disabled={confirmingTvPair}
                        className="px-4 py-2 rounded-full subtle-chip subtle-chip-hover text-[13px] font-medium cursor-pointer disabled:opacity-50"
                      >
                        取消
                      </button>
                      <button
                        type="button"
                        onClick={handleConfirmTvPair}
                        disabled={confirmingTvPair}
                        className="px-4 py-2 rounded-full bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white text-[13px] font-medium shadow-sm shadow-blue-500/25 hover:brightness-105 inline-flex items-center gap-1.5 cursor-pointer disabled:opacity-50"
                      >
                        {confirmingTvPair && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                        {confirmingTvPair ? '授权中...' : '确认登录电视'}
                      </button>
                    </div>
                  </div>
                ) : (
                  <div className="space-y-3">
                    <div className="subtle-chip rounded-2xl p-3.5 text-[12px] text-[var(--text-secondary)] leading-relaxed">
                      检测到电视端扫码配对请求，请先登录您的月映账号，登录后即可一键完成电视授权。
                    </div>
                    <div className="flex items-center justify-end gap-2 pt-1">
                      <button
                        type="button"
                        onClick={dismissTvPair}
                        className="px-4 py-2 rounded-full subtle-chip subtle-chip-hover text-[13px] font-medium cursor-pointer"
                      >
                        取消
                      </button>
                      <button
                        type="button"
                        onClick={() => openAuthModal(undefined, '请先登录月映账号，再确认授权客厅电视')}
                        className="px-4 py-2 rounded-full bg-gradient-to-b from-[#3B82F6] to-[#2563EB] text-white text-[13px] font-medium shadow-sm shadow-blue-500/25 hover:brightness-105 cursor-pointer"
                      >
                        先登录再确认
                      </button>
                    </div>
                  </div>
                )}
              </motion.div>
            </motion.div>
          )}
        </AnimatePresence>

        <AnimatePresence>
          {showAuthModal && (
            <AuthModal
              allowRegister={user.allow_register}
              hint={authHint}
              onClose={closeAuthModal}
              onSuccess={(loggedInUser) => {
                setUser((prev) => ({
                  ...loggedInUser,
                  require_login: prev.require_login,
                  guest_search_enabled: prev.guest_search_enabled,
                }));
                setAuthHint('');
                setShowAuthModal(false);
                notify(`欢迎回来，${loggedInUser.display_name || loggedInUser.username}`);
                refreshAccessPolicy();
                const cb = pendingActionRef.current;
                pendingActionRef.current = null;
                if (cb) cb();
              }}
            />
          )}
        </AnimatePresence>

        <ChangePasswordModal
          open={changePwdOpen && user.authenticated}
          username={user.username}
          onClose={() => setChangePwdOpen(false)}
          onNotify={notify}
        />

      </div>
    </MotionConfig>
  );
}

export default App;
