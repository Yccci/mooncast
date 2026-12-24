package updater

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestCompareSemver(t *testing.T) {
	tests := []struct {
		name string
		a    string
		b    string
		want int
	}{
		{"prerelease newer than previous patch", "1.6.3-beta", "1.6.2", 1},
		{"prerelease older than stable", "1.6.3-beta", "1.6.3", -1},
		{"stable newer than prerelease", "1.6.3", "1.6.3-beta", 1},
		{"prerelease lexical order", "1.6.3-beta.1", "1.6.3-beta.2", -1},
		{"equal stable", "1.6.3", "1.6.3", 0},
		{"older patch", "1.6.2", "1.6.3", -1},
		{"prefixes and build metadata ignored", " v1.6.3+build.42 ", "V1.6.3+meta", 0},
		{"prerelease with build metadata older than stable", "v1.6.3-beta+meta", "1.6.3", -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := compareSemver(tt.a, tt.b); got != tt.want {
				t.Fatalf("compareSemver(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.want)
			}
		})
	}
}

func TestIsMoonCastBinaryEntry(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"bare mooncast", "mooncast", true},
		{"relative path", "./mooncast", true},
		{"nested path", "out/amd64/mooncast", true},
		{"linux amd64 tarball member", "mooncast-linux-amd64", true},
		{"linux arm64 tarball member", "mooncast-linux-arm64", true},
		{"readme", "README.md", false},
		{"fpk package", "mooncast.fpk", false},
		{"empty", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isMoonCastBinaryEntry(tt.in); got != tt.want {
				t.Fatalf("isMoonCastBinaryEntry(%q) = %v, want %v", tt.in, got, tt.want)
			}
		})
	}
}

func TestRewriteReleaseURL(t *testing.T) {
	githubURL := "https://github.com/Yccci/mooncast/releases/download/v1.3.0/mooncast-linux-amd64.tar.gz"

	direct := defaultNodes[0]  // direct
	ghfast := defaultNodes[1]  // ghfast
	ghproxy := defaultNodes[2] // ghproxy

	t.Run("github URL untouched for direct", func(t *testing.T) {
		if got := rewriteReleaseURL(githubURL, direct); got != githubURL {
			t.Fatalf("direct rewrote github URL: got %q want %q", got, githubURL)
		}
	})

	t.Run("github URL rewritten for ghfast", func(t *testing.T) {
		want := ghfast.WebPrefix + strings.TrimPrefix(githubURL, "https://github.com")
		if got := rewriteReleaseURL(githubURL, ghfast); got != want {
			t.Fatalf("ghfast: got %q want %q", got, want)
		}
	})

	t.Run("github URL rewritten for ghproxy", func(t *testing.T) {
		want := ghproxy.WebPrefix + strings.TrimPrefix(githubURL, "https://github.com")
		if got := rewriteReleaseURL(githubURL, ghproxy); got != want {
			t.Fatalf("ghproxy: got %q want %q", got, want)
		}
	})

	t.Run("empty URL unchanged", func(t *testing.T) {
		if got := rewriteReleaseURL("", ghfast); got != "" {
			t.Fatalf("empty URL rewritten to %q", got)
		}
	})
}

// githubPackagesTransport redirects fork package-index requests to a local httptest.Server
// and short-circuits other updater probe hosts so tests stay offline.
type githubPackagesTransport struct {
	testServerURL string
	base          http.RoundTripper
}

func (tr *githubPackagesTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if strings.Contains(req.URL.Host, "raw.githubusercontent.com") && strings.Contains(req.URL.Path, "/"+RepoOwner+"/"+RepoName+"/updates/packages.json") {
		u, err := url.Parse(tr.testServerURL)
		if err != nil {
			return nil, err
		}
		req = req.Clone(req.Context())
		req.URL.Scheme = u.Scheme
		req.URL.Host = u.Host
		req.URL.Path = "/packages.json"
		req.URL.RawQuery = ""
		req.Host = u.Host
	}
	if strings.HasSuffix(req.URL.Path, "/latest/download/version.json") ||
		strings.Contains(req.URL.Host, "gitee.com") ||
		strings.Contains(req.URL.Host, "ghfast.top") ||
		strings.Contains(req.URL.Host, "gh-proxy.com") ||
		(strings.Contains(req.URL.Host, "api.github.com") && !strings.Contains(req.URL.Host, "raw.githubusercontent.com")) {
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Body:       http.NoBody,
			Header:     make(http.Header),
			Request:    req,
		}, nil
	}
	base := tr.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}

func checkResultFromPackage(pkg PackageIndex, node NodeInfo) *CheckResult {
	key := archAssetKey()
	asset := pkg.Assets[key]
	relURL := pkg.ReleaseURL
	if relURL == "" {
		relURL = ReleasePageURL
	}
	mode := "binary"
	if isDocker() {
		mode = "docker"
	}
	return &CheckResult{
		CurrentVersion: Version,
		Commit:         Commit,
		LatestVersion:  pkg.LatestVersion,
		HasUpdate:      compareSemver(Version, pkg.LatestVersion) < 0,
		PublishedAt:    pkg.PublishedAt,
		Notes:          pkg.Notes,
		ReleaseURL:     relURL,
		AssetName:      asset.Name,
		AssetSize:      asset.Size,
		DownloadURL:    rewriteReleaseURL(asset.URL, node),
		ExpectedSHA256: asset.SHA256,
		DeployMode:     mode,
		SelectedNode:   node.Name,
	}
}

func TestCheckUpdateFromGitHubPackages(t *testing.T) {
	key := archAssetKey()
	wantSHA := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	assetName := "mooncast-linux-amd64.tar.gz"
	if key == "linux-arm64" {
		assetName = "mooncast-linux-arm64.tar.gz"
	}
	githubAssetURL := "https://github.com/Yccci/mooncast/releases/download/v1.4.0/" + assetName

	pkgIndex := PackageIndex{
		LatestVersion: "1.4.0",
		PublishedAt:   "2026-12-13T00:00:00Z",
		Notes:         "test release",
		ReleaseURL:    "https://github.com/Yccci/mooncast/releases/tag/v1.4.0",
		Assets: map[string]struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
		}{
			key: {
				Name:   assetName,
				Size:   12345678,
				URL:    githubAssetURL,
				SHA256: wantSHA,
			},
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/packages.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(pkgIndex); err != nil {
			t.Errorf("encode package index: %v", err)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	t.Run("decode packages.json via http.Get", func(t *testing.T) {
		resp, err := http.Get(srv.URL + "/packages.json")
		if err != nil {
			t.Fatalf("http.Get: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		var got PackageIndex
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatalf("decode PackageIndex: %v", err)
		}
		if got.LatestVersion != "1.4.0" {
			t.Fatalf("LatestVersion = %q, want %q", got.LatestVersion, "1.4.0")
		}
		asset := got.Assets[key]
		if asset.Name != assetName {
			t.Fatalf("asset.Name = %q, want %q", asset.Name, assetName)
		}
		if asset.SHA256 != wantSHA {
			t.Fatalf("asset.SHA256 = %q, want %q", asset.SHA256, wantSHA)
		}
		if asset.URL != githubAssetURL {
			t.Fatalf("asset.URL = %q, want %q", asset.URL, githubAssetURL)
		}
	})

	t.Run("helper maps PackageIndex to CheckResult", func(t *testing.T) {
		oldVersion := Version
		Version = "1.3.0"
		t.Cleanup(func() { Version = oldVersion })

		node := defaultNodes[0]
		chk := checkResultFromPackage(pkgIndex, node)

		if chk.LatestVersion != "1.4.0" {
			t.Fatalf("LatestVersion = %q, want %q", chk.LatestVersion, "1.4.0")
		}
		if !chk.HasUpdate {
			t.Fatalf("HasUpdate = false, want true (current %s < latest %s)", Version, chk.LatestVersion)
		}
		if chk.AssetName != assetName {
			t.Fatalf("AssetName = %q, want %q", chk.AssetName, assetName)
		}
		if chk.DownloadURL != githubAssetURL {
			t.Fatalf("DownloadURL = %q, want %q", chk.DownloadURL, githubAssetURL)
		}
		if chk.ExpectedSHA256 != wantSHA {
			t.Fatalf("ExpectedSHA256 = %q, want %q", chk.ExpectedSHA256, wantSHA)
		}
	})

	t.Run("CheckUpdate via GitHub packages.json", func(t *testing.T) {
		oldVersion := Version
		Version = "1.3.0"
		t.Cleanup(func() { Version = oldVersion })

		oldTransport := http.DefaultTransport
		http.DefaultTransport = &githubPackagesTransport{testServerURL: srv.URL, base: oldTransport}
		t.Cleanup(func() { http.DefaultTransport = oldTransport })

		ctx := context.Background()
		chk, err := CheckUpdate(ctx, "direct")
		if err != nil {
			t.Fatalf("CheckUpdate: %v", err)
		}

		if chk.LatestVersion != "1.4.0" {
			t.Fatalf("LatestVersion = %q, want %q", chk.LatestVersion, "1.4.0")
		}
		if !chk.HasUpdate {
			t.Fatalf("HasUpdate = false, want true")
		}
		if chk.AssetName != assetName {
			t.Fatalf("AssetName = %q, want %q", chk.AssetName, assetName)
		}
		if chk.DownloadURL != githubAssetURL {
			t.Fatalf("DownloadURL = %q, want %q", chk.DownloadURL, githubAssetURL)
		}
		if chk.ExpectedSHA256 != wantSHA {
			t.Fatalf("ExpectedSHA256 = %q, want %q", chk.ExpectedSHA256, wantSHA)
		}
		if chk.SelectedNode != defaultNodes[0].Name {
			t.Fatalf("SelectedNode = %q, want %q", chk.SelectedNode, defaultNodes[0].Name)
		}
		if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
			t.Logf("GOARCH=%s: archAssetKey()=%s", runtime.GOARCH, key)
		}
	})
}

func TestCheckUpdateRequestsForkURLs(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	old := http.DefaultTransport
	http.DefaultTransport = localMirror(func(r *http.Request) (*http.Response, error) {
		mu.Lock()
		seen = append(seen, r.URL.String())
		mu.Unlock()
		return &http.Response{StatusCode: 404, Body: http.NoBody, Header: make(http.Header), Request: r}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })

	_, _ = CheckUpdate(context.Background(), "auto")
	if len(seen) == 0 {
		t.Fatal("system update check made no outbound requests")
	}
	joined := strings.Join(seen, "\n")
	if strings.Contains(joined, "xiaohui1") || strings.Contains(joined, "yueguang145") {
		t.Fatalf("requested upstream URLs:\n%s", joined)
	}
	found := false
	for _, u := range seen {
		if strings.Contains(u, "Yccci/mooncast") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("did not request Yccci/mooncast:\n%s", joined)
	}
}

func TestCheckUpdateCanApplyInDockerMode(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("in-place apply is linux amd64/arm64")
	}
	marker := filepath.Join(t.TempDir(), "dockerenv")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	oldMarker := dockerEnvFile
	dockerEnvFile = marker
	t.Cleanup(func() { dockerEnvFile = oldMarker })

	oldVersion := Version
	Version = "1.3.0"
	t.Cleanup(func() { Version = oldVersion })

	key := archAssetKey()
	wantSHA := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	assetName := "mooncast-v1.4.0-" + key + ".tar.gz"
	pkgIndex := PackageIndex{
		LatestVersion: "1.4.0",
		Notes:         "docker apply",
		Assets: map[string]struct {
			Name   string `json:"name"`
			Size   int64  `json:"size"`
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
		}{
			key: {
				Name:   assetName,
				Size:   12345678,
				URL:    "https://github.com/Yccci/mooncast/releases/download/v1.4.0/" + assetName,
				SHA256: wantSHA,
			},
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/packages.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pkgIndex)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	oldTransport := http.DefaultTransport
	http.DefaultTransport = &githubPackagesTransport{testServerURL: srv.URL, base: oldTransport}
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	chk, err := CheckUpdate(context.Background(), "direct")
	if err != nil {
		t.Fatalf("CheckUpdate: %v", err)
	}
	if chk.DeployMode != "docker" {
		t.Fatalf("DeployMode = %q, want docker", chk.DeployMode)
	}
	if !chk.HasUpdate {
		t.Fatal("HasUpdate = false, want true")
	}
	if chk.Status != "verified" {
		t.Fatalf("verification_status = %q, want verified", chk.Status)
	}
	if !chk.CanApply {
		t.Fatal("CanApply = false in docker mode, want true so 立即更新 is offered")
	}
}

func TestHasNewBuild(t *testing.T) {
	for _, tt := range []struct {
		current, latest string
		currentBuild, latestBuild int64
		want bool
	}{
		{"2.0.3", "2.0.3", 1, 2, true},
		{"2.0.3", "2.0.3", 2, 2, false},
		{"2.0.3", "2.0.3", 2, 1, false},
		{"2.0.3", "2.0.3", 0, 1, true},
		{"2.0.3", "2.0.4", 2, 3, true},
		{"2.0.4", "2.0.3", 2, 3, false},
		{"2.0.3", "2.0.4", 0, 0, true},
		{"2.0.3", "2.0.3", 2, 0, false},
	} {
		if got := hasNewBuild(tt.current, tt.latest, tt.currentBuild, tt.latestBuild); got != tt.want {
			t.Errorf("hasNewBuild(%+v) = %v", tt, got)
		}
	}
}
