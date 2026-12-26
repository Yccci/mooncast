package updater

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	BuildNotes   string
	Version      = "2.0.5"
	Commit       = "local"
	BuildNumber  = "0"
	validVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-beta(\.[0-9]+)?)?$`)
	validSHA     = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

const (
	RepoOwner      = "Yccci"
	RepoName       = "mooncast"
	ReleasePageURL = "https://github.com/Yccci/mooncast/releases"
)

type NodeInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	RawPrefix string `json:"-"`
	WebPrefix string `json:"-"`
	LatencyMs int64  `json:"latency_ms"`
	OK        bool   `json:"ok"`
}

var defaultNodes = []NodeInfo{
	{ID: "direct", Name: "GitHub 官方直连", RawPrefix: "https://raw.githubusercontent.com", WebPrefix: "https://github.com"},
	{ID: "ghfast", Name: "加速节点 1 (ghfast.top)", RawPrefix: "https://ghfast.top/https://raw.githubusercontent.com", WebPrefix: "https://ghfast.top/https://github.com"},
	{ID: "ghproxy", Name: "加速节点 2 (gh-proxy.com)", RawPrefix: "https://gh-proxy.com/https://raw.githubusercontent.com", WebPrefix: "https://gh-proxy.com/https://github.com"},
}

type PackageIndex struct {
	BuildNumber int64 `json:"build_number"`
	Commit string `json:"commit"`
	LatestVersion string `json:"latest_version"`
	PublishedAt   string `json:"published_at"`
	Notes         string `json:"notes"`
	ReleaseURL    string `json:"release_url"`
	Assets        map[string]struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		URL    string `json:"url"`
		SHA256 string `json:"sha256"`
	} `json:"assets"`
}

type CheckResult struct {
	CurrentBuild int64 `json:"current_build"`
	LatestBuild int64 `json:"latest_build"`
	CurrentNotes   string `json:"current_notes,omitempty"`
	Status         string `json:"verification_status"`
	Reason         string `json:"reason_code"`
	CanApply       bool   `json:"can_apply"`
	CurrentVersion string `json:"current_version"`
	Commit         string `json:"commit"`
	LatestVersion  string `json:"latest_version"`
	HasUpdate      bool   `json:"has_update"`
	PublishedAt    string `json:"published_at"`
	Notes          string `json:"notes"`
	ReleaseURL     string `json:"release_url"`
	AssetName      string `json:"asset_name"`
	AssetSize      int64  `json:"asset_size"`
	DownloadURL    string `json:"download_url"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	DeployMode     string `json:"deploy_mode"`
	SelectedNode   string `json:"selected_node"`
}

var dockerEnvFile = "/.dockerenv"

func isDocker() bool {
	_, err := os.Stat(dockerEnvFile)
	return err == nil
}

func canApplyInPlace(hasUpdate bool) bool {
	return hasUpdate && runtime.GOOS == "linux" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64")
}

func archAssetKey() string {
	if runtime.GOARCH == "arm64" {
		return "linux-arm64"
	}
	return "linux-amd64"
}

func isMoonCastBinaryEntry(name string) bool {
	base := filepath.Base(name)
	return base == "mooncast" || strings.HasPrefix(base, "mooncast-linux-")
}

func parseSemver(raw string) ([3]int, string) {
	s := strings.TrimSpace(raw)
	if len(s) > 0 && (s[0] == 'v' || s[0] == 'V') {
		s = s[1:]
	}
	s = strings.SplitN(s, "+", 2)[0]
	var pre string
	if parts := strings.SplitN(s, "-", 2); len(parts) == 2 {
		s = parts[0]
		pre = parts[1]
	}
	var core [3]int
	segs := strings.Split(s, ".")
	for i := 0; i < 3 && i < len(segs); i++ {
		core[i], _ = strconv.Atoi(segs[i])
	}
	return core, pre
}

func compareSemver(a, b string) int {
	coreA, preA := parseSemver(a)
	coreB, preB := parseSemver(b)
	for i := 0; i < 3; i++ {
		if coreA[i] < coreB[i] {
			return -1
		}
		if coreA[i] > coreB[i] {
			return 1
		}
	}
	if preA == preB {
		return 0
	}
	if preA == "" {
		return 1
	}
	if preB == "" {
		return -1
	}
	if c := strings.Compare(preA, preB); c < 0 {
		return -1
	} else if c > 0 {
		return 1
	}
	return 0
}

func currentBuildNumber() int64 {
	n, _ := strconv.ParseInt(BuildNumber, 10, 64)
	return n
}

func hasNewBuild(current, latest string, currentBuild, latestBuild int64) bool {
	cmp := compareSemver(current, latest)
	if cmp > 0 { return false }
	if latestBuild > 0 && currentBuild > 0 {
		return latestBuild > currentBuild
	}
	return cmp < 0 || (cmp == 0 && latestBuild > currentBuild)
}

func ProbeNodes(ctx context.Context) []NodeInfo {
	out := make([]NodeInfo, len(defaultNodes))
	var wg sync.WaitGroup
	hc := client(4 * time.Second)
	for i, n := range defaultNodes {
		wg.Add(1)
		go func(idx int, node NodeInfo) {
			defer wg.Done()
			u := fmt.Sprintf("%s/%s/%s/updates/packages.json", node.RawPrefix, RepoOwner, RepoName)
			t0 := time.Now()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
			req.Header.Set("User-Agent", "MoonCast-Updater/1.0")
			resp, err := hc.Do(req)
			if err != nil {
				node.LatencyMs = -1
				node.OK = false
				out[idx] = node
				return
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
				node.LatencyMs = time.Since(t0).Milliseconds()
				node.OK = true
			} else {
				node.LatencyMs = -1
				node.OK = false
			}
			out[idx] = node
		}(i, n)
	}
	wg.Wait()
	return out
}

func pickNode(ctx context.Context, preferred string) NodeInfo {
	if preferred != "" && preferred != "auto" {
		for _, n := range defaultNodes {
			if n.ID == preferred {
				return n
			}
		}
	}
	probed := ProbeNodes(ctx)
	var best *NodeInfo
	for i := range probed {
		if probed[i].OK && (best == nil || probed[i].LatencyMs < best.LatencyMs) {
			best = &probed[i]
		}
	}
	if best != nil {
		return *best
	}
	return defaultNodes[0]
}

func pickFallbackGitHubNode(ctx context.Context, preferred string) NodeInfo {
	if preferred != "" && preferred != "auto" {
		for _, n := range defaultNodes {
			if n.ID == preferred {
				return n
			}
		}
	}
	probed := ProbeNodes(ctx)
	var best *NodeInfo
	for i := range probed {
		if probed[i].OK && (best == nil || probed[i].LatencyMs < best.LatencyMs) {
			best = &probed[i]
		}
	}
	if best != nil {
		return *best
	}
	return defaultNodes[0]
}

func rewriteReleaseURL(rawURL string, node NodeInfo) string {
	if node.ID == "direct" || rawURL == "" {
		return rawURL
	}
	if strings.HasPrefix(rawURL, "https://github.com/") {
		return node.WebPrefix + strings.TrimPrefix(rawURL, "https://github.com")
	}
	return rawURL
}
