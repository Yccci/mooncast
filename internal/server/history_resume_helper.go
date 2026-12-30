package server

import (
	"sort"
	"context"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"mooncast/internal/database"
	"mooncast/internal/quark"
)

var (
	reSEpisode       = regexp.MustCompile(`(?i)S\d*E(\d+)`)
	reEEpisode       = regexp.MustCompile(`(?i)(?:^|[^A-Z0-9])E(?:P)?(\d+)(?:[^0-9]|$)`)
	reChineseEpisode = regexp.MustCompile(`第\s*(\d+)\s*[集话]`)
	reResolutionP    = regexp.MustCompile(`(?i)\d{3,4}p\b`)
	re4KToken        = regexp.MustCompile(`(?i)\b4k\b`)
	reDigits         = regexp.MustCompile(`\d+`)
)

var excludedEpisodeNumbers = map[int]struct{}{
	2160: {}, 1080: {}, 720: {}, 480: {}, 3840: {},
}

func extractShareURLFromMediaKey(mediaKey string) string {
	s := strings.TrimSpace(mediaKey)
	if len(s) <= len("share:") {
		return ""
	}
	if !strings.HasPrefix(strings.ToLower(s), "share:") {
		return ""
	}
	urlPart := strings.TrimSpace(s[len("share:"):])
	lower := strings.ToLower(urlPart)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return urlPart
	}
	return ""
}

func matchShareFileByEpisodeName(files []quark.ShareFileItem, episodeName string) string {
	episodeName = strings.TrimSpace(episodeName)
	if episodeName == "" || len(files) == 0 {
		return ""
	}
	candidates := shareFileCandidates(files)

	for _, f := range candidates {
		for _, name := range shareFileNames(f) {
			if strings.EqualFold(strings.TrimSpace(name), episodeName) {
				return f.FID
			}
		}
	}

	epStem := strings.ToLower(stripFilenameExt(episodeName))
	if epStem != "" {
		for _, f := range candidates {
			for _, name := range shareFileNames(f) {
				if strings.ToLower(stripFilenameExt(strings.TrimSpace(name))) == epStem {
					return f.FID
				}
			}
		}
	}

	epNum := extractEpisodeNumber(episodeName)
	if epNum <= 0 {
		return ""
	}
	for _, f := range candidates {
		for _, name := range shareFileNames(f) {
			if extractEpisodeNumber(name) == epNum {
				return f.FID
			}
		}
	}
	return ""
}

func shareFileCandidates(files []quark.ShareFileItem) []quark.ShareFileItem {
	hasVideo := false
	for _, f := range files {
		if f.IsVideo {
			hasVideo = true
			break
		}
	}
	if !hasVideo {
		return files
	}
	out := make([]quark.ShareFileItem, 0, len(files))
	for _, f := range files {
		if f.IsVideo {
			out = append(out, f)
		}
	}
	return out
}

func shareFileNames(f quark.ShareFileItem) []string {
	names := make([]string, 0, 2)
	if name := strings.TrimSpace(f.FileName); name != "" {
		names = append(names, name)
	}
	if rel := strings.TrimSpace(f.RelPath); rel != "" {
		if base := shareBasename(rel); base != "" && (len(names) == 0 || !strings.EqualFold(base, names[0])) {
			names = append(names, base)
		}
	}
	return names
}

func shareBasename(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	path = strings.ReplaceAll(path, `\`, `/`)
	return filepath.Base(path)
}

func stripFilenameExt(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	ext := filepath.Ext(name)
	if ext == "" {
		return name
	}
	return strings.TrimSpace(name[:len(name)-len(ext)])
}

func extractEpisodeNumber(text string) int {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0
	}
	text = shareBasename(text)

	if m := reSEpisode.FindStringSubmatch(text); len(m) > 1 {
		return parsePositiveEpisodeInt(m[1])
	}
	if m := reEEpisode.FindStringSubmatch(text); len(m) > 1 {
		return parsePositiveEpisodeInt(m[1])
	}
	if m := reChineseEpisode.FindStringSubmatch(text); len(m) > 1 {
		return parsePositiveEpisodeInt(m[1])
	}

	cleaned := reResolutionP.ReplaceAllString(text, " ")
	cleaned = re4KToken.ReplaceAllString(cleaned, " ")
	for _, m := range reDigits.FindAllString(cleaned, -1) {
		n := parsePositiveEpisodeInt(m)
		if n > 0 && !isExcludedEpisodeNumber(n) {
			return n
		}
	}
	return 0
}

func parsePositiveEpisodeInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func isExcludedEpisodeNumber(n int) bool {
	if _, ok := excludedEpisodeNumbers[n]; ok {
		return true
	}
	if n >= 1990 && n <= 2099 {
		return true
	}
	return false
}

// Fill the original source without guessing from title or borrowing another user's session.
func mergeHistoryShare(h *database.WatchHistoryItem, s *database.PreviewSession) {
	if s == nil || s.UserID != h.UserID || s.ShareURL == "" { return }
	if h.ShareURL != "" && h.ShareURL != s.ShareURL { return }
	if h.ShareURL == "" { h.ShareURL = s.ShareURL }
	if h.SharePwd == "" { h.SharePwd = s.SharePwd }
	if h.ShareFID != "" || h.QuarkFID == "" { return }
	var matched string
	for sfid, saved := range s.ShareFIDMap {
		if saved.FID != h.QuarkFID || strings.TrimSpace(sfid) == "" { continue }
		if matched != "" && matched != sfid { return }
		matched = sfid
	}
	h.ShareFID = matched
}

func (h *Handler) restoreHistoryShare(ctx context.Context, item *database.WatchHistoryItem) {
	if strings.HasPrefix(item.MediaKey, "lib:") || strings.HasPrefix(item.MediaKey, "library:") { return }
	if item.ShareURL == "" { item.ShareURL = extractShareURLFromMediaKey(item.MediaKey) }
	if item.ShareURL != "" && item.ShareFID != "" { return }
	// A saved file may have been switched into a newer session. Prefer its
	// exact owner-scoped mapping over the original preview session ID.
	if s, err := h.db.FindHistoryPreviewByFID(ctx, item.UserID, item.QuarkFID); err == nil {
		mergeHistoryShare(item, s)
	}
	if (item.ShareURL == "" || item.ShareFID == "") && strings.HasPrefix(item.MediaKey, "preview:") {
		id := strings.TrimPrefix(item.MediaKey, "preview:")
		if s, err := h.db.GetPreviewSession(ctx, id); err == nil {
			mergeHistoryShare(item, s)
		}
	}
}

func historyDirectoryContainsVideo(files []quark.ShareFileItem,fid string) bool {
	for _,f:=range files {if f.IsVideo && f.FID==fid{return true}}
	return false
}

// Only exact unique file names may recover a missing source identity.
func uniqueHistoryShareFID(files []quark.ShareFileItem,name string) string {
	name=strings.TrimSpace(name)
	if name=="" {return ""}
	var hit string
	for _,f:=range files {
		if !f.IsVideo || !strings.EqualFold(f.FileName,name) {continue}
		if hit!="" && hit!=f.FID{return ""}
		hit=f.FID
	}
	return hit
}

func historySiblingFiles(files []quark.ShareFileItem,fid string) []quark.ShareFileItem {
	var dir string
	found:=false
	for _,f:=range files {
		if f.IsVideo && f.FID==fid {dir=quark.DirOfRelPath(f.RelPath);found=true;break}
	}
	out:=make([]quark.ShareFileItem,0)
	if !found{return out}
	for _,f:=range files {
		if (f.IsVideo || f.IsSubtitle) && quark.DirOfRelPath(f.RelPath)==dir {
			f.ShareFidToken=""
			out=append(out,f)
		}
	}
	sort.SliceStable(out,func(i,j int)bool{return out[i].RelPath<out[j].RelPath})
	return out
}
