package updater

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestGitHubRedirectAllowlist(t *testing.T) {
	first, _ := http.NewRequest("GET", "https://raw.githubusercontent.com/"+RepoOwner+"/"+RepoName+"/updates/packages.json?t=1", nil)
	allowed := []string{
		"https://raw.githubusercontent.com/" + RepoOwner + "/" + RepoName + "/updates/packages.json",
		"https://github.com/" + RepoOwner + "/" + RepoName + "/releases/latest",
		"https://api.github.com/repos/" + RepoOwner + "/" + RepoName + "/releases/latest",
	}
	blocked := []string{
		"https://gitee.com/yueguang145/mooncast-endpoints/raw/master/server_packages.json",
		"http://raw.githubusercontent.com/" + RepoOwner + "/" + RepoName + "/updates/packages.json",
		"https://evil.example/" + RepoOwner + "/" + RepoName + "/updates/packages.json",
	}
	for _, link := range allowed {
		next, _ := http.NewRequest("GET", link, nil)
		if err := client(0).CheckRedirect(next, []*http.Request{first}); err != nil {
			t.Fatalf("expected allow %s: %v", link, err)
		}
	}
	for _, link := range blocked {
		next, _ := http.NewRequest("GET", link, nil)
		if client(0).CheckRedirect(next, []*http.Request{first}) == nil {
			t.Fatalf("expected block %s", link)
		}
	}
}

func TestLiveForkNotes(t *testing.T) {
	if os.Getenv("MOONCAST_CHECK_LIVE") != "1" {
		t.Skip("opt-in live read")
	}
	for _, node := range []string{"direct", "auto"} {
		c, e := CheckUpdate(context.Background(), node)
		if e != nil {
			t.Fatal(e)
		}
		t.Log(node, c.LatestVersion, len(c.Notes), c.SelectedNode, c.Status, c.DownloadURL, c.ReleaseURL)
		joined := strings.Join([]string{c.DownloadURL, c.ReleaseURL, ReleasePageURL}, "\n")
		if strings.Contains(joined, "xiaohui1") || strings.Contains(joined, "yueguang145") {
			t.Fatalf("live check still pointed at upstream: %s", joined)
		}
		if !strings.Contains(joined, "Yccci/mooncast") {
			t.Fatalf("live check missing Yccci/mooncast: %s", joined)
		}
	}
}
