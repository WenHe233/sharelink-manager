package library

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

func watchMatcher(w Watch) (func(Entry) bool, error) {
	if w.MatchTarget != "" && w.MatchTarget != "name" && w.MatchTarget != "path" {
		return nil, errors.New("匹配范围必须是文件名或分享内相对路径")
	}
	if len(w.Pattern) > 4096 {
		return nil, errors.New("筛选条件不能超过 4096 字节")
	}
	pattern := strings.TrimSpace(w.Pattern)
	var match func(string) bool
	if pattern == "" {
		match = func(string) bool { return true }
	} else if w.UseRegex {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("正则表达式无效：%w", err)
		}
		match = re.MatchString
	} else {
		terms := []string{}
		for _, term := range strings.Split(pattern, "\n") {
			if term = strings.TrimSpace(term); term != "" {
				terms = append(terms, strings.ToLower(term))
			}
		}
		match = func(value string) bool {
			value = strings.ToLower(value)
			for _, term := range terms {
				if strings.Contains(value, term) {
					return true
				}
			}
			return false
		}
	}
	return func(e Entry) bool {
		if e.Directory {
			return false
		}
		if w.MatchTarget == "path" {
			return match(e.Path)
		}
		return match(e.Name)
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
			if len(result.Samples) < 5 {
				result.Samples = append(result.Samples, file)
			}
		}
	}
	return result, nil
}
