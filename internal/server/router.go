package server

import (
	"bufio"
	"embed"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

//go:embed dist/*
var distFS embed.FS

type metaResponseWriter struct {
	http.ResponseWriter
	method string
	path   string
	ip     string
}

func (w *metaResponseWriter) RequestMeta() (string, string) {
	return w.method, w.path
}

func (w *metaResponseWriter) RequestIP() string {
	return w.ip
}

func (w *metaResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *metaResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *metaResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := w.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("hijack not supported")
}

func requestErrorMetaMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&metaResponseWriter{
			ResponseWriter: w,
			method:         r.Method,
			path:           r.URL.Path,
			ip:             resolvedClientIP(r),
		}, r)
	})
}

const (
	defaultMaxRequestBodyBytes  int64 = 1 << 20 // 1 MB 常规 API 上限，防单请求 OOM
	subtitleMaxRequestBodyBytes int64 = 4 << 20 // 4 MB 字幕上传/采纳放宽
)

func maxRequestBodyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			limit := defaultMaxRequestBodyBytes
			if strings.HasPrefix(r.URL.Path, "/api/v1/subtitles/") {
				limit = subtitleMaxRequestBodyBytes
			}
			r.Body = http.MaxBytesReader(w, r.Body, limit)
		}
		next.ServeHTTP(w, r)
	})
}

func NewRouter(h *Handler) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	r.Use(maxRequestBodyMiddleware)
	r.Use(requestErrorMetaMiddleware)
	r.Use(trustedRealIPMiddleware)
	if h.ipLimiter != nil {
		r.Use(h.ipLimiter.Middleware)
	}

	r.Route("/api/v1", func(api chi.Router) {
		// 公开健康检查与登录注册
		api.Get("/health", h.health)
		api.Post("/auth/login", h.login)
		api.Get("/auth/captcha", h.getAuthCaptcha)
		api.Post("/auth/register", h.register)
		api.Post("/auth/logout", h.logout)
		api.Post("/auth/tv-qr/start", h.startTVQR)
		api.Get("/auth/tv-qr/poll", h.pollTVQR)

		// 302 播放与 M3U8 清单接口由短期 HMAC Token 鉴权
		api.Get("/stream/302/{fid}", h.stream302)
		api.Head("/stream/302/{fid}", h.stream302)
		api.Get("/stream/m3u8/{fid}", h.streamM3U8)
		api.Head("/stream/m3u8/{fid}", h.streamM3U8)
		api.Get("/stream/proxy/m3u8/{fid}", h.streamProxyM3U8)
		api.Head("/stream/proxy/m3u8/{fid}", h.streamProxyM3U8)
		api.Get("/stream/proxy/media/{fid}", h.streamProxyMedia)
		api.Head("/stream/proxy/media/{fid}", h.streamProxyMedia)
		api.Get("/stream/proxy/resource/{fid}", h.streamProxyResource)
		api.Head("/stream/proxy/resource/{fid}", h.streamProxyResource)
		api.Get("/stream/subtitle/{fid}", h.streamSubtitle)

		// 海报静态资源缓存（浏览器 <img> 标签直接加载）
		api.Get("/scraper/thumb/{token}", h.scraperThumbnail)
		api.Get("/posters/{filename}", h.servePoster)
		api.Get("/douban/poster", h.serveDoubanPoster)

		// 1. 游客可选鉴权路由（/auth/me 始终放行以同步门禁状态；其余业务接口受 require_login 总开关控制）
		api.Group(func(pub chi.Router) {
			pub.Use(h.auth.OptionalAuth)
			pub.Get("/auth/me", h.me)

			pub.Group(func(guest chi.Router) {
				guest.Use(h.auth.RequireLoginIfEnabled)
				guest.Get("/public/stats", h.publicStats)
				guest.Get("/douban/home", h.doubanHome)
				guest.Get("/douban/category", h.doubanCategory)
				guest.Get("/douban/detail", h.discoveryDetail)
				guest.Post("/logs/player", h.reportPlayerLog)
				guest.Get("/search", h.search)
				guest.Post("/share/inspect", h.inspectShare)
				guest.Post("/preview/prepare", h.preparePreview)
				guest.Post("/preview/{id}/heartbeat", h.heartbeatPreview)
				guest.Post("/preview/{id}/switch-share-file", h.switchShareFile)
				guest.Post("/preview/{id}/subtitle", h.fetchShareSubtitle)
				guest.Delete("/preview/{id}", h.destroyPreview)
				guest.Get("/play/{fid}", h.resolvePlay)
				guest.Get("/play/{fid}/frame", h.seekFrame)

				// 在线字幕搜索、采纳与缓存推荐
				guest.Get("/subtitles/online/search", h.searchOnlineSubtitles)
				guest.Post("/subtitles/online/adopt", h.adoptOnlineSubtitle)
				guest.Get("/subtitles/cached", h.listCachedSubtitles)
				guest.Get("/subtitles/cached/{id}/content", h.getCachedSubtitleContent)

				// 现有播放器与新版客户端共用内置弹幕引擎。
				guest.Get("/danmaku/prefs", h.getDanmakuPrefs)
				guest.Get("/danmaku/match", h.matchDanmaku)
				guest.Get("/danmaku/search", h.searchDanmaku)
				guest.Get("/danmaku/episodes", h.listDanmakuEpisodes)
				guest.Get("/danmaku/status", h.danmakuStatus)
				guest.Post("/danmaku/load", h.loadDanmaku)
			})
		})

		// 2. 登录用户路由（RequireUser：普通用户与管理员完全平等享有独立个人影库、追更、历史与跳过标记）
		api.Group(func(usr chi.Router) {
			usr.Use(h.auth.RequireUser)
			usr.Post("/auth/password", h.changePassword)
			usr.Put("/auth/profile", h.updateProfile)
			usr.Post("/auth/tv-qr/confirm", h.confirmTVQR)
			usr.Patch("/subtitles/cached/{id}/offset", h.updateCachedSubtitleOffset)

			usr.Post("/preview/{id}/collect", h.collectPreview)
			usr.Post("/share/collect", h.collectShareDirect)

			usr.Get("/library", h.listLibrary)
			usr.Get("/library/{id}", h.getLibraryItem)
			usr.Get("/library/{id}/subtitles", h.getLibrarySubtitles)
			usr.Post("/library/{id}/scrape", h.rescrapeLibraryItem)
			usr.Post("/library/{id}/split-season", h.splitLibrarySeason)
			usr.Post("/library/{id}/track", h.toggleLibraryTrack)
			usr.Post("/library/{id}/check-update", h.checkLibraryUpdate)
			usr.Post("/library/{id}/replace-source", h.replaceLibrarySource)
			usr.Delete("/library/{id}", h.deleteLibraryItem)
			usr.Get("/tmdb/search", h.searchTMDB)
			usr.Get("/scraper/sources", h.scraperSources)
			usr.Get("/scraper/search", h.scraperSearch)
			usr.Get("/scraper/detail", h.scraperDetail)

			usr.Get("/subscriptions", h.listSubscriptions)
			usr.Post("/subscriptions", h.upsertSubscription)
			usr.Patch("/subscriptions/{id}", h.patchSubscription)
			usr.Delete("/subscriptions/{id}", h.deleteSubscription)
			usr.Post("/subscriptions/{id}/run", h.runSubscription)
			usr.Post("/subscriptions/{id}/replace-source", h.replaceSubscriptionSource)
			usr.Post("/subscriptions/run-all", h.runAllSubscriptions)
			usr.Get("/subscriptions/schedule", h.getTrackSchedule)
			usr.Put("/subscriptions/schedule", h.updateTrackSchedule)

			usr.Get("/history", h.listHistory)
			usr.Put("/history", h.upsertHistory)
			usr.Post("/history/resume", h.resumeHistory)
			usr.Post("/history/backfill-posters", h.backfillHistoryPosters)
			usr.Post("/source/recommend", h.recommendSources)
			usr.Post("/source/switch", h.switchSourceAndPlay)
			usr.Delete("/history/{id}", h.deleteHistory)

			usr.Get("/search/history", h.listSearchHistory)
			usr.Post("/search/history", h.upsertSearchHistory)
			usr.Delete("/search/history", h.deleteSearchHistory)

			usr.Put("/danmaku/prefs", h.updateDanmakuPrefs)
			usr.Post("/danmaku/bind", h.bindDanmaku)
			usr.Delete("/danmaku/bind", h.unbindDanmaku)
			usr.Get("/skipmarks", h.getSkipMarks)
			usr.Put("/skipmarks", h.upsertSkipMarks)
			usr.Get("/subtitle-binding", h.getSubtitleBinding)
			usr.Put("/subtitle-binding", h.upsertSubtitleBinding)

		})

		// 3. 管理员专属路由（RequireAdmin：普通用户返回 403，游客返回 401）
		api.Group(func(adm chi.Router) {
			adm.Use(h.auth.RequireAdmin)
			adm.Get("/settings", h.getSettings)
			adm.Put("/settings", h.updateSettings)
			adm.Put("/settings/cookie", h.updateCookie)
			adm.Post("/settings/cookie/qr/start", h.startCookieQR)
			adm.Get("/settings/cookie/qr/poll", h.pollCookieQR)
			adm.Get("/settings/quark/profile", h.getQuarkProfile)
			adm.Put("/settings/115/cookie", h.update115Cookie)
			adm.Post("/settings/115/cookie/qr/start", h.start115CookieQR)
			adm.Get("/settings/115/cookie/qr/poll", h.poll115CookieQR)
			adm.Get("/settings/115/profile", h.get115Profile)
			adm.Get("/settings/quarktv", h.getQuarkTV)
			adm.Put("/settings/quarktv", h.updateQuarkTV)
			adm.Post("/settings/quarktv/qr/start", h.startQuarkTVQR)
			adm.Get("/settings/quarktv/qr/poll", h.pollQuarkTVQR)
			adm.Post("/settings/tmp/cleanup", h.cleanupTmp)
			adm.Post("/settings/scraper/test", h.checkScraperSources)
			adm.Get("/settings/fnos/oauth-url", h.getFnosOAuthURL)
			adm.Post("/settings/fnos/sync-cookie", h.syncFnosCookie)
			adm.Post("/settings/tmdb/test", h.testTMDB)
			adm.Post("/settings/proxy/test", h.testProxy)
			adm.Post("/danmaku/sources/test", h.testDanmakuSources)
			adm.Get("/settings/update/check", h.checkSystemUpdate)
			adm.Post("/settings/update/probe", h.probeUpdateNodes)
			adm.Post("/settings/update/apply", h.applySystemUpdate)
			adm.Post("/settings/update/jobs", h.applySystemUpdate)
			adm.Get("/settings/update/jobs/current", h.currentSystemUpdate)

			adm.Get("/admin/users", h.adminListUsers)
			adm.Post("/admin/users", h.adminCreateUser)
			adm.Patch("/admin/users/{id}", h.adminPatchUser)
			adm.Delete("/admin/users/{id}", h.adminDeleteUser)
			adm.Get("/admin/logs/days", h.adminLogDays)
			adm.Get("/admin/logs", h.adminReadLog)
			adm.Post("/admin/logs/cleanup", h.adminCleanupLogs)
			adm.Get("/admin/cache-stats", h.adminCacheStats)
			adm.Get("/admin/cloud-storage-stats", h.adminCloudStorageStats)
			adm.Get("/admin/storage-details", h.adminStorageDetails)
			adm.Post("/admin/cache-clear", h.adminCacheClear)
		})
	})

	sub, err := fs.Sub(distFS, "dist")
	if err == nil {
		fileServer := http.FileServer(http.FS(sub))
		r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/api/") {
				http.NotFound(w, req)
				return
			}
			clean := strings.TrimPrefix(path.Clean(req.URL.Path), "/")
			if clean == "" || clean == "." {
				clean = "index.html"
			}
			w.Header().Set("Referrer-Policy", "no-referrer")
			if f, err := sub.Open(clean); err == nil {
				_ = f.Close()
				if clean == "index.html" {
					w.Header().Set("Cache-Control", "no-cache")
				}
				fileServer.ServeHTTP(w, req)
				return
			}
			idx, err := sub.Open("index.html")
			if err != nil {
				http.NotFound(w, req)
				return
			}
			defer idx.Close()
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = io.Copy(w, idx)
		})
	}
	return r
}
