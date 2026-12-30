package quark

import (
	"bytes"
	"context"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPreviewTimeline(t *testing.T) {
	base, _ := url.Parse("https://cdn.quark.cn/q/video.m3u8")
	body := "#EXTM3U\n#EXTINF:4.75,\na.ts\n#EXTINF:5.25,\nb.ts\n#EXT-X-ENDLIST"
	parts, err := parsePreviewList(body, base)
	if err != nil || len(parts) != 2 || parts[0].end != 4750 || parts[1].end != 10000 || parts[1].link != "https://cdn.quark.cn/q/b.ts" {
		t.Fatal(parts, err)
	}
	for _, line := range []string{"http://localhost/x", "https://quark.cn.invalid/x", "file:///a", "//127.0.0.1/x", "#EXT-X-KEY:METHOD=AES-128\na.ts"} {
		if _, err := parsePreviewList("#EXTM3U\n#EXTINF:5,\n"+line+"\n#EXT-X-ENDLIST", base); err == nil {
			t.Fatal(line)
		}
	}
}

type previewTransport []byte

func TestPreviewTierIsolation(t *testing.T) {
	p := NewPlayService(nil, nil)
	ctx := context.Background()
	list := []StreamingQuality{{Resolution: "low", URL: "https://cdn.quark.cn/low.mp4"}, {Resolution: "high", URL: "https://cdn.quark.cn/high.mp4"}}
	for _, tier := range []string{"low", "high"} {
		_, err := p.preview.frames.get(ctx, "movie:"+tier+":1", func(context.Context) ([]byte, error) { return []byte(tier), nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	for tier, want := range map[string]string{"": "high", "high": "high", "low": "low"} {
		b, err := p.previewFromTracks(ctx, "movie", tier, 5500, list)
		if err != nil || string(b) != want {
			t.Fatalf("tier %q got %q: %v", tier, b, err)
		}
	}
	if _, err := p.previewFromTracks(ctx, "movie", "high", 5500, list[:1]); err == nil {
		t.Fatal("unexpected substitution")
	}
}

func (p previewTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	http.ServeContent(w, r, "test", time.Time{}, bytes.NewReader(p))
	return w.Result(), nil
}

func TestPreviewFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("requires ffmpeg")
	}
	for _, format := range []string{"ts", "mp4"} {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "clip."+format)
			cmd := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=24", "-t", "12", "-g", "24", "-threads", "1", "-c:v", "libx264", "-preset", "ultrafast", path)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			p := NewPlayService(nil, nil)
			p.getStreamClient().Transport = previewTransport(data)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			link := "https://cdn.quark.cn/video." + format
			q := StreamingQuality{URL: link, Size: int64(len(data))}
			var b []byte
			if format == "ts" {
				b, err = p.tsFrame(ctx, link)
			} else {
				b, err = p.mp4Frame(ctx, q, 5000)
				if err == nil {
					other, e := p.mp4Frame(ctx, q, 10000)
					if e != nil || bytes.Equal(b, other) {
						t.Fatal("seek failed", e)
					}
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			img, err := jpeg.Decode(bytes.NewReader(b))
			if err != nil || img.Bounds().Dx() != 320 || img.Bounds().Dy() != 180 {
				t.Fatal(err)
			}
		})
	}
}
