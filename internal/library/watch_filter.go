package library

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var validWatchCategories = map[string]bool{
	"video":    true,
	"image":    true,
	"audio":    true,
	"document": true,
	"archive":  true,
	"other":    true,
}

func compilePatternMatcher(raw string, useRegex bool) (func(string) bool, bool, error) {
	if len(raw) > 4096 {
		return nil, false, errors.New("筛选条件不能超过 4096 字节")
	}
	pattern := strings.TrimSpace(raw)
	if pattern == "" {
		return nil, false, nil
	}
	if useRegex {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, false, fmt.Errorf("正则表达式无效：%w", err)
		}
		return re.MatchString, true, nil
	}
	terms := []string{}
	for _, term := range strings.Split(pattern, "\n") {
		if term = strings.TrimSpace(term); term != "" {
			terms = append(terms, strings.ToLower(term))
		}
	}
	if len(terms) == 0 {
		return nil, false, nil
	}
	return func(value string) bool {
		value = strings.ToLower(value)
		for _, term := range terms {
			if strings.Contains(value, term) {
				return true
			}
		}
		return false
	}, true, nil
}

func normalizeWatchCategories(categories []string) ([]string, error) {
	if len(categories) == 0 {
		return []string{}, nil
	}
	clean := make([]string, 0, len(categories))
	seen := map[string]bool{}
	for _, raw := range categories {
		c := strings.ToLower(strings.TrimSpace(raw))
		if c == "" {
			continue
		}
		if !validWatchCategories[c] {
			return nil, fmt.Errorf("不支持的监控文件分类：%s", raw)
		}
		if !seen[c] {
			seen[c] = true
			clean = append(clean, c)
		}
	}
	return clean, nil
}

func watchMatcher(w Watch) (func(Entry) bool, error) {
	if w.MatchTarget != "" && w.MatchTarget != "name" && w.MatchTarget != "path" {
		return nil, errors.New("匹配范围必须是文件名或分享内相对路径")
	}
	if w.MinSize < 0 || w.MaxSize < 0 {
		return nil, errors.New("文件大小筛选不能为负数")
	}
	if w.MaxSize > 0 && w.MinSize > w.MaxSize {
		return nil, errors.New("最小文件大小不能大于最大文件大小")
	}
	includeMatch, hasInclude, err := compilePatternMatcher(w.Pattern, w.UseRegex)
	if err != nil {
		return nil, err
	}
	excludeMatch, hasExclude, err := compilePatternMatcher(w.ExcludePattern, w.UseRegex)
	if err != nil {
		return nil, err
	}
	cleanCats, err := normalizeWatchCategories(w.Categories)
	if err != nil {
		return nil, err
	}
	catSet := map[string]bool{}
	for _, c := range cleanCats {
		catSet[c] = true
	}

	return func(e Entry) bool {
		if e.Directory {
			return false
		}
		if w.MinSize > 0 && e.Size < w.MinSize {
			return false
		}
		if w.MaxSize > 0 && e.Size > w.MaxSize {
			return false
		}
		if len(catSet) > 0 {
			cat := e.Category
			if cat == "" {
				cat = category(e.Name, e.Directory)
			}
			if !catSet[cat] {
				return false
			}
		}
		target := e.Name
		if w.MatchTarget == "path" {
			target = e.Path
		}
		if hasInclude && !includeMatch(target) {
			return false
		}
		if hasExclude && excludeMatch(target) {
			return false
		}
		return true
	}, nil
}

func (s *Service) PreviewWatch(w Watch) (WatchPreview, error) {
	result := WatchPreview{Samples: []Entry{}}
	match, err := watchMatcher(w)
	if err != nil {
		return result, err
	}
	source, err := s.store.Source(w.SourceID)
	if err != nil || source.RootID == "" {
		return result, errors.New("请先完成来源扫描")
	}
	if w.NodeID == "" {
		w.NodeID = source.RootID
	}
	if _, err = s.store.DirectoryPath(w.SourceID, w.NodeID); err != nil {
		return result, err
	}
	files, err := s.store.watchedFiles(w)
	if err != nil {
		return result, err
	}
	result.Total = len(files)
	for _, file := range files {
		if match(file) {
			result.Matched++
			result.MatchedCount++
			result.MatchedBytes += file.Size
			if len(result.Samples) < 5 {
				result.Samples = append(result.Samples, file)
			}
		}
	}
	return result, nil
}
