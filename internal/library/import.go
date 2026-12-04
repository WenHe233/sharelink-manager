// SPDX-License-Identifier: AGPL-3.0-only
package library

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/WenHe233/sharelink-manager/internal/cloud"
	"github.com/WenHe233/sharelink-manager/internal/secrets"
)

var (
	// Matches http(s), webdav(s), dav(s), openlist(s) URLs in free-form chat, forum, or Markdown text.
	// Stops before whitespace, quotes, angle brackets, and Chinese full-width punctuation.
	freeTextURLPattern = regexp.MustCompile(`(?i)\b(?:https?|webdavs?|davs?|openlists?)://[^\s<>"'` + "`" + `\x00-\x1f，。；！？（）【】《》「」『』、：]+`)

	// Extracts inline or next-line share passwords like "密码：abc123", "提取码: 1234", "pwd=secret".
	inlinePasswordColonPattern = regexp.MustCompile(`(?i)(?:分享密码|访问密码|提取码|访问码|密码|口令|pass(?:word)?|pwd)\s*[:：=]\s*([^\s，。；！？）】》」』、"'<>` + "`" + `]+)`)
	inlinePasswordSpacePattern = regexp.MustCompile(`(?i)(?:分享密码|访问密码|提取码|访问码|密码|口令)\s+([A-Za-z0-9@#%^&*._-]{2,64})`)
)

type importCandidate struct {
	rawURL   string
	password string
}

// cleanExtractedURL strips Chinese trailing punctuation and unmatched closing brackets/quotes
// without damaging valid URL characters or balanced parentheses inside paths.
func cleanExtractedURL(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimLeft(s, "<\"'（【《「『([")
	for s != "" {
		r, size := utf8.DecodeLastRuneInString(s)
		switch r {
		case '，', '。', '；', '！', '？', '）', '】', '》', '」', '』', '、',
			'.', ',', ';', ':', '!', '?', '>', '"', '\'', '`', ']', '}':
			s = s[:len(s)-size]
		case ')':
			if strings.Count(s, ")") > strings.Count(s, "(") {
				s = s[:len(s)-size]
			} else {
				return s
			}
		default:
			return s
		}
	}
	return s
}

func extractPasswordFromSegment(segment string) string {
	segment = strings.TrimSpace(segment)
	if segment == "" {
		return ""
	}
	if m := inlinePasswordColonPattern.FindStringSubmatch(segment); len(m) == 2 {
		return cleanPasswordToken(m[1])
	}
	if m := inlinePasswordSpacePattern.FindStringSubmatch(segment); len(m) == 2 {
		return cleanPasswordToken(m[1])
	}
	return ""
}

func cleanPasswordToken(pw string) string {
	pw = strings.TrimSpace(pw)
	for pw != "" {
		r, size := utf8.DecodeLastRuneInString(pw)
		switch r {
		case '，', '。', '；', '！', '？', '）', '】', '》', '」', '』', '、', ',', ';', ')', ']', '"', '\'':
			pw = pw[:len(pw)-size]
		default:
			return pw
		}
	}
	return pw
}

// extractImportCandidates extracts all URLs and adjacent/inline passwords from messy text.
func extractImportCandidates(text string) []importCandidate {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	candidates := []importCandidate{}

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		matches := freeTextURLPattern.FindAllStringIndex(line, -1)
		if len(matches) == 0 {
			continue
		}
		for idx, span := range matches {
			rawURL := cleanExtractedURL(line[span[0]:span[1]])
			if rawURL == "" {
				continue
			}
			// Look for inline password between this URL and the next URL on the same line.
			segEnd := len(line)
			if idx+1 < len(matches) {
				segEnd = matches[idx+1][0]
			}
			pw := extractPasswordFromSegment(line[span[1]:segEnd])

			// If this is the last URL on the line and no inline password was found,
			// inspect the immediately following non-empty line if it does not contain a URL.
			if pw == "" && idx == len(matches)-1 {
				for nextIdx := i + 1; nextIdx < len(lines); nextIdx++ {
					nextLine := strings.TrimSpace(lines[nextIdx])
					if nextLine == "" {
						continue
					}
					if freeTextURLPattern.MatchString(nextLine) {
						break
					}
					pw = extractPasswordFromSegment(nextLine)
					break
				}
			}
			candidates = append(candidates, importCandidate{rawURL: rawURL, password: pw})
		}
	}

	// Fallback: if no URLs matched the scheme regex, split non-empty lines so
	// malformed input still produces helpful per-item validation errors.
	if len(candidates) == 0 {
		for _, field := range strings.Fields(text) {
			trimmed := strings.Trim(field, "<>\"")
			if trimmed != "" {
				candidates = append(candidates, importCandidate{rawURL: trimmed})
			}
		}
	}
	return candidates
}

// Import imports one or more share links from text (backward-compatible signature).
func (s *Service) Import(text, name string) (ImportResult, error) {
	return s.importSources(text, name, "", "")
}

// ImportWithOptions smart-extracts links and inline passwords from free-form text,
// optionally forcing an explicit provider and/or shared password.
func (s *Service) ImportWithOptions(text, provider, password string) (ImportResult, error) {
	return s.importSources(text, "", provider, password)
}

func (s *Service) importSources(text, name, explicitProvider, explicitPassword string) (ImportResult, error) {
	result := ImportResult{
		AddedIDs:   []string{},
		Duplicates: []ImportDuplicate{},
		Errors:     []string{},
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return result, errors.New("请粘贴至少一个分享文件夹链接")
	}
	if len(text) > 1024*1024 {
		return result, errors.New("一次导入的文本不能超过 1 MiB")
	}
	if len(explicitPassword) > 4096 {
		return result, errors.New("分享密码过长")
	}
	explicitProvider = strings.TrimSpace(explicitProvider)
	if explicitProvider != "" {
		if _, ok := cloud.DefaultRegistry.Spec(explicitProvider); !ok {
			return result, errors.New("不支持的网盘类型")
		}
	}

	candidates := extractImportCandidates(text)
	if len(candidates) == 0 {
		return result, errors.New("未在文本中找到有效的分享链接")
	}
	if len(candidates) > 1000 {
		return result, errors.New("一次最多导入 1000 个链接")
	}

	type existingRef struct {
		id, name, url string
	}
	seenIDs := map[string]existingRef{}
	seenCanonical := map[string]existingRef{}

	added := []string{}
	s.mu.Lock()
	for i, cand := range candidates {
		parsed, err := parseSourceLinkFor(explicitProvider, cand.rawURL)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("第 %d 项：%s", i+1, err))
			continue
		}
		canonicalKey := strings.TrimSpace(parsed.CanonicalKey)
		if canonicalKey == "" {
			canonicalKey = cloud.DefaultRegistry.CanonicalKey(parsed.Provider, parsed.URL)
		}

		// 1. Check in-batch duplicates
		if prev, ok := seenIDs[parsed.ID]; ok {
			result.Duplicates = append(result.Duplicates, ImportDuplicate{
				URL:                parsed.URL,
				ExistingSourceID:   prev.id,
				ExistingSourceName: prev.name,
				TokenDiffers:       prev.url != parsed.URL,
			})
			continue
		}
		if canonicalKey != "" {
			if prev, ok := seenCanonical[canonicalKey]; ok {
				result.Duplicates = append(result.Duplicates, ImportDuplicate{
					URL:                parsed.URL,
					ExistingSourceID:   prev.id,
					ExistingSourceName: prev.name,
					TokenDiffers:       prev.url != parsed.URL,
				})
				continue
			}
		}

		// 2. Check existing DB duplicates by ID or canonical_key
		var existing existingRef
		var dbErr error
		if canonicalKey != "" {
			dbErr = s.store.DB.QueryRow(
				"SELECT id,name,url FROM sources WHERE id=? OR canonical_key=? LIMIT 1",
				parsed.ID, canonicalKey,
			).Scan(&existing.id, &existing.name, &existing.url)
		} else {
			dbErr = s.store.DB.QueryRow(
				"SELECT id,name,url FROM sources WHERE id=? LIMIT 1",
				parsed.ID,
			).Scan(&existing.id, &existing.name, &existing.url)
		}
		if dbErr == nil {
			result.Duplicates = append(result.Duplicates, ImportDuplicate{
				URL:                parsed.URL,
				ExistingSourceID:   existing.id,
				ExistingSourceName: existing.name,
				TokenDiffers:       existing.url != parsed.URL,
			})
			continue
		}

		// Determine effective password: explicit > parsed link > inline/adjacent extracted
		pw := explicitPassword
		if pw == "" {
			pw = parsed.Password
		}
		if pw == "" {
			pw = cand.password
		}
		protectedPW := ""
		if pw != "" {
			spec, ok := cloud.DefaultRegistry.Spec(parsed.Provider)
			if ok && spec.SupportsPassword {
				protectedPW, err = secrets.Protect(pw)
				if err != nil {
					result.Errors = append(result.Errors, fmt.Sprintf("第 %d 项：%s", i+1, err))
					continue
				}
			}
		}

		label := "分享 " + parsed.ID
		if len(candidates) == 1 && strings.TrimSpace(name) != "" {
			label = strings.TrimSpace(name)
		}
		_, err = s.store.DB.Exec(
			"INSERT INTO sources(id,name,url,added,provider,password,canonical_key) VALUES(?,?,?,?,?,?,?)",
			parsed.ID, label, parsed.URL, time.Now().Unix(), parsed.Provider, protectedPW, canonicalKey,
		)
		if err != nil {
			s.mu.Unlock()
			return result, err
		}
		ref := existingRef{id: parsed.ID, name: label, url: parsed.URL}
		seenIDs[parsed.ID] = ref
		if canonicalKey != "" {
			seenCanonical[canonicalKey] = ref
		}
		added = append(added, parsed.ID)
		result.AddedIDs = append(result.AddedIDs, parsed.ID)
		result.Added++
	}
	s.mu.Unlock()

	if len(added) > 0 {
		s.emit("sources:changed", nil)
	}
	for _, id := range added {
		_ = s.Scan(id)
	}
	return result, nil
}
