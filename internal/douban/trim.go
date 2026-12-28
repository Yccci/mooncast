package douban

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// 仅扫描豆瓣缓存目录。保护影库和历史海报，容量不足时允许保留超过目标的受保护文件。
func (s *Service) ScheduleTrim(protected func() map[string]struct{}) {
	if !s.trimMu.TryLock() { return }
	if time.Now().Before(s.nextTrim) || s.posterDir == "" { s.trimMu.Unlock(); return }
	go func() {
		defer s.trimMu.Unlock()
		s.nextTrim = time.Now().Add(5*time.Minute)
		entries, err := os.ReadDir(s.posterDir)
		if err != nil { return }
		var total int64
		var files []os.FileInfo
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".jpg") { continue }
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() { continue }
			total += info.Size()
			if time.Since(info.ModTime()) > 5*time.Minute { files = append(files, info) }
		}
		if total <= 500<<20 { return }
		keep := protected()
		if keep == nil { return }
		sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
		for _, file := range files {
			if total <= 400<<20 { break }
			if _, ok := keep[file.Name()]; ok { continue }
			path := filepath.Join(s.posterDir, file.Name())
			if now, err := os.Lstat(path); err == nil && os.SameFile(now, file) && os.Remove(path) == nil {
				total -= file.Size()
			}
		}
	}()
}
