package danmaku

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"mooncast/internal/scraper"
)

var (
	weakFileRe    = regexp.MustCompile(`(?i)^(?:e(?:p)?[\s._-]*|第)?0*\d{1,4}(?:集|话|回)?$`)
	episodeOnlyRe = regexp.MustCompile(`(?i)^(?:e(?:p)?[\s._-]*|第)?0*(\d{1,4})(?:集|话|回)?$`)
	videoExtRe    = regexp.MustCompile(`(?i)\.(mkv|mp4|ts|iso|avi|mov|m2ts|wmv|flv)$`)
)

// buildMatchFileName turns the library/search title plus a disk filename into
// the dandanplay fileNameOnly query. TV uses 剧名.SxxExx; movies use the search
// title. Synthesized names have no video extension.
func buildMatchFileName(title, fileName string) string {
	title = strings.TrimSpace(title)
	fileName = strings.TrimSpace(fileName)
	search := searchTitleFrom(title, fileName)
	season, ep := episodeFromNames(fileName, title)

	if search != "" && (isWeakFileName(fileName) || !containsFold(fileName, search)) {
		if ep > 0 {
			if season < 1 {
				season = 1
			}
			return fmt.Sprintf("%s.S%02dE%02d", search, season, ep)
		}
		return search
	}
	if fileName != "" {
		return fileName
	}
	if search != "" {
		return search
	}
	return title
}

func searchAnimeName(title, fileName string) string {
	if search := searchTitleFrom(title, fileName); search != "" {
		return search
	}
	return strings.TrimSpace(title)
}

func searchTitleFrom(title, fileName string) string {
	title = strings.TrimSpace(title)
	fileName = strings.TrimSpace(fileName)
	var hints []string
	if fileName != "" && !isWeakFileName(fileName) {
		hints = []string{fileName}
	}
	search, _ := scraper.ExtractTitleAndYear(title, hints)
	search = strings.TrimSpace(search)
	if search == "" || isWeakFileName(search) {
		return ""
	}
	return search
}

func episodeFromNames(fileName, title string) (season, episode int) {
	season, episode = scraper.ParseEpisodeNumbers(fileName)
	if episode == 0 {
		season, episode = scraper.ParseEpisodeNumbers(title)
	}
	if episode == 0 {
		if n := episodeOnlyNumber(fileName); n > 0 {
			return 1, n
		}
	}
	return season, episode
}

func episodeOnlyNumber(fileName string) int {
	stem := videoExtRe.ReplaceAllString(strings.TrimSpace(fileName), "")
	stem = strings.TrimSpace(stem)
	m := episodeOnlyRe.FindStringSubmatch(stem)
	if len(m) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

func isWeakFileName(name string) bool {
	stem := videoExtRe.ReplaceAllString(strings.TrimSpace(name), "")
	stem = strings.TrimSpace(stem)
	if stem == "" {
		return true
	}
	compact := strings.NewReplacer(" ", "", "_", "", "-", "", ".", "").Replace(stem)
	return weakFileRe.MatchString(compact)
}

func containsFold(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

func searchEpisodesURL(prefix, anime string, episode int) string {
	q := url.Values{}
	q.Set("anime", anime)
	if episode > 0 {
		q.Set("episode", strconv.Itoa(episode))
	}
	return strings.TrimRight(prefix, "/") + "/api/v2/search/episodes?" + q.Encode()
}
