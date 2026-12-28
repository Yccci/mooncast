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
// the dandanplay fileNameOnly query. Known TV seasons use 剧名.SxxExx;
// unknown seasons are not invented; variety shows preserve their installment
// and segment. Synthesized names have no video extension.
func buildMatchFileName(title, fileName string) string {
	title = strings.TrimSpace(title)
	fileName = strings.TrimSpace(fileName)
	id := makeMatchIdentity(title, fileName)
	search := id.name
	if search != "" {
		if id.variety || id.part != "" || id.special != "" {
			return id.queryName()
		}
		if id.episode > 0 && (isWeakFileName(fileName) || !containsFold(fileName, search) || (id.season > 0 && explicitSeason(fileName) != id.season)) {
			if id.season > 0 {
				return fmt.Sprintf("%s.S%02dE%02d", search, id.season, id.episode)
			}
			return fmt.Sprintf("%s 第%d集", search, id.episode)
		}
		if isWeakFileName(fileName) || !containsFold(fileName, search) {
			return search
		}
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
	id := makeMatchIdentity(title, fileName)
	if id.name != "" {
		if id.season > 0 { return id.name + " " + seasonLabel(id.season) }
		return id.name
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
	// Season identifiers are captured independently; don't let the title
	// normalizer retain or interpret them as sequel numbers.
	titleHint := strings.TrimSpace(cnSeasonRe.ReplaceAllString(title, " "))
	search, _ := scraper.ExtractTitleAndYear(titleHint, hints)
	// A movie sequel number is identity, not an episode or season.
	if sequelTitleRe.MatchString(title) && explicitSeason(title) == 0 && explicitEpisode(title) == 0 {
		search = title
	}
	search = strings.TrimSpace(search)
	if search == "" || isWeakFileName(search) {
		return ""
	}
	return search
}

func episodeFromNames(fileName, title string) (season, episode int) {
	season = explicitSeason(fileName)
	if season == 0 { season = explicitSeason(title) }
	episode = explicitEpisode(fileName)
	if episode == 0 { episode = episodeOnlyNumber(fileName) }
	if episode == 0 { _, episode = scraper.ParseEpisodeNumbers(fileName) }
	if episode == 0 { episode = explicitEpisode(title) }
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
