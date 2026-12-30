package quark

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

var errPreview = errors.New("preview unavailable")
var previewSlots = make(chan struct{}, 2)

type previewPart struct {
	end  int64
	link string
}

type previewCache struct {
	frames playCache[[]byte]
	lists  playCache[[]previewPart]
	blocks playCache[[]byte]
}

// SeekFrame never uses the original URL or the player's preferred resolution.
func (p *PlayService) SeekFrame(ctx context.Context, fid, tier string, at int64) ([]byte, error) {
	if p.tv == nil || p.is115FID(fid) || (tier != "" && tier != "high" && tier != "low") || at < 0 || at >= 86400000 {
		return nil, errPreview
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, errPreview
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	list, _, err := p.tv.ResolveQualities(ctx, fid)
	if err != nil {
		return nil, errPreview
	}
	return p.previewFromTracks(ctx, fid, tier, at, list)
}

func (p *PlayService) previewFromTracks(ctx context.Context, fid, tier string, at int64, list []StreamingQuality) ([]byte, error) {
	if tier == "" {
		tier = "high"
	}
	for _, q := range list {
		if q.Resolution != tier || !isAllowedQuarkMediaURL(q.URL) {
			continue
		}
		// A rotated upstream URL must invalidate manifests and MP4 byte offsets.
		key := q.URL + "|" + tier
		frameKey := fmt.Sprintf("%s:%s:%d", fid, tier, at/5000)
		return p.preview.frames.getFor(ctx, frameKey, 15*time.Minute, func(work context.Context) ([]byte, error) {
			select {
			case previewSlots <- struct{}{}:
				defer func() { <-previewSlots }()
			default:
				return nil, errPreview
			}
			work, stop := context.WithTimeout(work, 6*time.Second)
			defer stop()
			target := at / 5000 * 5000
			if q.Format == "m3u8" || q.Format == "hls" || strings.Contains(strings.ToLower(q.URL), ".m3u8") {
				parts, err := p.preview.lists.get(work, key, func(c context.Context) ([]previewPart, error) {
					c, done := context.WithTimeout(c, 4*time.Second)
					defer done()
					return p.previewList(c, q.URL)
				})
				if err != nil {
					return nil, errPreview
				}
				for _, part := range parts {
					if target < part.end {
						return p.tsFrame(work, part.link)
					}
				}
			} else if q.Format == "mp4" {
				if q.Size <= 0 {
					r, err := p.previewGet(work, q.URL, "bytes=0-0")
					if err != nil {
						return nil, errPreview
					}
					r.Body.Close()
					_, size, _ := strings.Cut(r.Header.Get("Content-Range"), "/")
					q.Size, err = strconv.ParseInt(size, 10, 64)
					if r.StatusCode != 206 || err != nil || q.Size <= 0 {
						return nil, errPreview
					}
				}
				return p.mp4Frame(work, q, target)
			}
			return nil, errPreview
		})
	}
	return nil, errPreview
}

func (p *PlayService) previewGet(ctx context.Context, link, region string) (*http.Response, error) {
	if !isAllowedQuarkMediaURL(link) {
		return nil, errPreview
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, errPreview
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept-Encoding", "identity")
	if region != "" {
		req.Header.Set("Range", region)
	}
	return p.proxyHTTPClient().Do(req)
}

func (p *PlayService) previewList(ctx context.Context, link string) ([]previewPart, error) {
	resp, err := p.previewGet(ctx, link, "")
	if err != nil {
		return nil, errPreview
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != 200 || len(raw) >= 1<<20 {
		return nil, errPreview
	}
	return parsePreviewList(string(raw), resp.Request.URL)
}

func parsePreviewList(body string, base *url.URL) ([]previewPart, error) {
	if !strings.HasPrefix(body, "#EXTM3U") || !strings.Contains(body, "#EXT-X-ENDLIST") {
		return nil, errPreview
	}
	var parts []previewPart
	var end, dt float64
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "#EXTINF:"):
			val, _, _ := strings.Cut(line[8:], ",")
			dt, _ = strconv.ParseFloat(val, 64)
			if !(dt > 0 && dt <= 600) {
				return nil, errPreview
			}
		case strings.HasPrefix(line, "#EXT-X-KEY:"), strings.HasPrefix(line, "#EXT-X-MAP:"), strings.HasPrefix(line, "#EXT-X-BYTERANGE:"):
			return nil, errPreview
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		default:
			u, err := base.Parse(line)
			if err != nil || dt == 0 || !isAllowedQuarkMediaURL(u.String()) || len(parts) >= 20000 {
				return nil, errPreview
			}
			end += dt
			parts = append(parts, previewPart{int64(math.Round(end * 1000)), u.String()})
			dt = 0
		}
	}
	if len(parts) == 0 {
		return nil, errPreview
	}
	return parts, nil
}

func (p *PlayService) previewBytes(ctx context.Context, link string, start, count int64) ([]byte, error) {
	r, err := p.previewGet(ctx, link, fmt.Sprintf("bytes=%d-%d", start, start+count-1))
	if err != nil {
		return nil, errPreview
	}
	defer r.Body.Close()
	if r.StatusCode != 206 || !strings.HasPrefix(r.Header.Get("Content-Range"), fmt.Sprintf("bytes %d-", start)) {
		return nil, errPreview
	}
	return io.ReadAll(io.LimitReader(r.Body, count))
}

func (p *PlayService) tsFrame(ctx context.Context, link string) ([]byte, error) {
	const chunk = 128 << 10
	b, err := p.previewBytes(ctx, link, 0, chunk)
	if err != nil {
		return nil, errPreview
	}
	pic, err := renderFrame(ctx, b, "-protocol_whitelist", "pipe", "-err_detect", "explode", "-f", "mpegts", "-i", "pipe:0")
	if err == nil || len(b) != chunk || ctx.Err() != nil {
		return pic, err
	}
	tail, err := p.previewBytes(ctx, link, chunk, chunk)
	if err != nil {
		return nil, errPreview
	}
	return renderFrame(ctx, append(b, tail...), "-protocol_whitelist", "pipe", "-err_detect", "explode", "-f", "mpegts", "-i", "pipe:0")
}

func renderFrame(ctx context.Context, data []byte, input ...string) ([]byte, error) {
	args := []string{"-nostdin", "-v", "error", "-threads", "1", "-skip_frame", "nokey", "-analyzeduration", "500000", "-probesize", "131072"}
	args = append(args, input...)
	args = append(args, "-an", "-sn", "-frames:v", "1", "-filter_threads", "1", "-vf", "scale=320:180:force_original_aspect_ratio=decrease,pad=320:180:(ow-iw)/2:(oh-ih)/2", "-threads", "1", "-c:v", "mjpeg", "-q:v", "5", "-f", "image2pipe", "pipe:1")
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	pic, err := cmd.Output()
	if err != nil || stderr.Len() > 0 || len(pic) > 256<<10 {
		return nil, errPreview
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(pic))
	if err != nil || cfg.Width != 320 || cfg.Height != 180 || !bytes.HasSuffix(pic, []byte{255, 217}) {
		return nil, errPreview
	}
	return pic, nil
}

// Give ffmpeg seekable, bounded access to just this MP4. CDN credentials never
// appear in process arguments. Cache only the initial index blocks.
func (p *PlayService) mp4Frame(ctx context.Context, q StreamingQuality, at int64) ([]byte, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errPreview
	}
	path := "/" + rand.Text() + ".mp4"
	src := &previewMP4{ctx: ctx, service: p, quality: q}
	srv := http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.Method != "GET" {
			http.NotFound(w, r)
			return
		}
		http.ServeContent(w, r, "preview.mp4", time.Time{}, io.NewSectionReader(src, 0, q.Size))
	})}
	defer srv.Close()
	go srv.Serve(ln)
	return renderFrame(ctx, nil, "-protocol_whitelist", "http,tcp", "-f", "mov", "-noaccurate_seek", "-ss", fmt.Sprintf("%.3f", float64(at)/1000), "-i", "http://"+ln.Addr().String()+path)
}

type previewMP4 struct {
	ctx     context.Context
	service *PlayService
	quality StreamingQuality
	mu      sync.Mutex
	reads   int
	offset  int64
	block   []byte
}

func (s *previewMP4) ReadAt(buf []byte, off int64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	const size = 512 << 10
	n := 0
	for len(buf) > 0 {
		if off >= s.quality.Size {
			return n, io.EOF
		}
		if s.ctx.Err() != nil {
			return n, errPreview
		}
		start := off / size * size
		if start != s.offset || len(s.block) == 0 {
			s.reads++
			if s.reads > 20 {
				return n, errPreview
			}
			fetch := func(c context.Context) ([]byte, error) {
				c, cancel := context.WithTimeout(c, 4*time.Second)
				defer cancel()
				return s.service.previewBytes(c, s.quality.URL, start, min(size, s.quality.Size-start))
			}
			var b []byte
			var err error
			if start < 4<<20 {
				b, err = s.service.preview.blocks.get(s.ctx, fmt.Sprintf("%s:%d", s.quality.URL, start), fetch)
			} else {
				b, err = fetch(s.ctx)
			}
			if err != nil || int64(len(b)) != min(size, s.quality.Size-start) {
				return n, errPreview
			}
			s.offset, s.block = start, b
		}
		k := copy(buf, s.block[off-start:])
		n += k
		off += int64(k)
		buf = buf[k:]
	}
	return n, nil
}
