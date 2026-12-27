package services

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"magicpodcast/internal/config"
	"magicpodcast/internal/models"
)

// calculatePodcastRelevance 计算播客相关性得分
func calculatePodcastRelevance(title, author, description, keyword string, cfg config.SearchConfig) float64 {
	if hasSearchHan(keyword) {
		score := calculatePodcastRelevanceRaw(normalizeSearchText(title), normalizeSearchText(author), normalizeSearchText(description), normalizeSearchText(keyword), cfg)
		return searchTitlePriority(title, keyword, score, strings.Contains(strings.ToLower(author), strings.ToLower(keyword)) || strings.Contains(strings.ToLower(description), strings.ToLower(keyword)))
	}
	return calculatePodcastRelevanceRaw(title, author, description, keyword, cfg)
}

func calculatePodcastRelevanceRaw(title, author, description, keyword string, cfg config.SearchConfig) float64 {
	// 优化：缓存ToLower结果，避免重复调用
	keywordLower := strings.ToLower(keyword)
	titleLower := strings.ToLower(title)
	authorLower := strings.ToLower(author)
	descLower := strings.ToLower(description)

	var score float64

	// 检查关键词是否为纯数字且较短（如"42"）
	isShortNumber := isPureNumber(keyword) && len([]rune(keyword)) <= 3

	// 标题匹配（使用缓存的titleLower）
	if titleLower == keywordLower {
		score += cfg.Weights.PodcastTitle * cfg.MatchMultipliers.Exact
	} else if strings.HasPrefix(titleLower, keywordLower) {
		score += cfg.Weights.PodcastTitle * cfg.MatchMultipliers.Prefix
	} else if strings.Contains(titleLower, keywordLower) {
		// 如果是短数字关键词，只有在标题中完整包含时才给分
		if isShortNumber {
			// 检查是否是独立的数字（被空格、标点包围，或在开头/结尾）
			if isStandaloneNumber(titleLower, keywordLower) {
				score += cfg.Weights.PodcastTitle * cfg.MatchMultipliers.Contains * 0.5
			}
		} else {
			score += cfg.Weights.PodcastTitle * cfg.MatchMultipliers.Contains
		}
	}

	// 作者匹配（使用缓存的authorLower）
	if authorLower == keywordLower {
		score += cfg.Weights.Author * cfg.MatchMultipliers.Exact
	} else if strings.HasPrefix(authorLower, keywordLower) {
		score += cfg.Weights.Author * cfg.MatchMultipliers.Prefix
	} else if strings.Contains(authorLower, keywordLower) {
		if isShortNumber {
			if isStandaloneNumber(authorLower, keywordLower) {
				score += cfg.Weights.Author * cfg.MatchMultipliers.Contains * 0.5
			}
		} else {
			score += cfg.Weights.Author * cfg.MatchMultipliers.Contains
		}
	}

	// 简介匹配（使用缓存的descLower）
	if strings.Contains(descLower, keywordLower) {
		// 如果是短数字关键词，大幅降低描述匹配的权重
		if isShortNumber {
			if isStandaloneNumber(descLower, keywordLower) {
				occurrences := strings.Count(descLower, keywordLower)
				descScore := cfg.Weights.PodcastDesc * cfg.MatchMultipliers.Contains * 0.3
				if occurrences > 1 {
					descScore *= (1 + float64(occurrences-1)*cfg.MatchMultipliers.Occurrence)
				}
				score += descScore
			}
		} else {
			occurrences := strings.Count(descLower, keywordLower)
			descScore := cfg.Weights.PodcastDesc * cfg.MatchMultipliers.Contains
			if occurrences > 1 {
				descScore *= (1 + float64(occurrences-1)*cfg.MatchMultipliers.Occurrence)
			}
			score += descScore
		}
	}

	// 改进：对完整关键词匹配给予额外加分
	// 如果关键词是多字符且在内容中完整出现，给予额外权重
	if len([]rune(keyword)) >= 2 {
		// 检查是否在标题中完整出现
		if strings.Contains(titleLower, keywordLower) && titleLower != keywordLower {
			score += 0.3 // 标题包含完整关键词的额外加分
		}
		// 检查是否在作者中完整出现
		if strings.Contains(authorLower, keywordLower) && authorLower != keywordLower {
			score += 0.2 // 作者包含完整关键词的额外加分
		}
	}

	return score
}

// calculateEpisodeRelevance 计算单集相关性得分
func calculateEpisodeRelevance(title, showNotes, keyword string, cfg config.SearchConfig) float64 {
	if onlyHan(keyword) {
		score := episodeFieldScore(normalizeSearchText(title), showNotes, keyword, cfg, -1)
		return searchTitlePriority(title, keyword, score, strings.Contains(showNotes, keyword))
	}
	if hasSearchHan(keyword) {
		term := strings.TrimSpace(keyword)
		// A Latin prefix and an all-Han suffix have one optional gap. Locate
		// suffixes first, avoiding case conversion of the entire notes field.
		i := strings.IndexFunc(term, func(r rune) bool { return !searchASCII(r) })
		suffix := strings.TrimLeftFunc(term[i:], unicode.IsSpace)
		if i > 0 && onlyHan(suffix) {
			prefix, gap := strings.ToLower(term[:i]), term[i:len(term)-len(suffix)]
			matches, raw := countMixedMatches(showNotes, prefix, suffix, gap)
			score := episodeFieldScore(normalizeSearchText(title), "", prefix+suffix, cfg, matches)
			return searchTitlePriority(title, keyword, score, raw)
		}
		score := calculateEpisodeRelevanceRaw(normalizeSearchText(title), normalizeSearchText(showNotes), normalizeSearchText(keyword), cfg)
		return searchTitlePriority(title, keyword, score, strings.Contains(strings.ToLower(showNotes), strings.ToLower(keyword)))
	}
	return calculateEpisodeRelevanceRaw(title, showNotes, keyword, cfg)
}

func calculateEpisodeRelevanceRaw(title, showNotes, keyword string, cfg config.SearchConfig) float64 {
	// 优化：缓存ToLower结果
	keywordLower := strings.ToLower(keyword)
	titleLower := strings.ToLower(title)
	if keywordLower != "" && !isPureNumber(keywordLower) && strings.IndexFunc(keywordLower, func(r rune) bool { return r > unicode.MaxASCII }) < 0 {
		// Preserve Go's non-ASCII case mappings for Latin I and K.
		if !(strings.Contains(keywordLower, "i") && strings.Contains(showNotes, "İ")) && !(strings.Contains(keywordLower, "k") && strings.Contains(showNotes, "K")) {
			return episodeFieldScore(titleLower, "", keywordLower, cfg, countASCIIHits(showNotes, keywordLower))
		}
	}
	notesLower := strings.ToLower(showNotes)
	return episodeFieldScore(titleLower, notesLower, keywordLower, cfg, -1)
}

func episodeFieldScore(titleLower, notesLower, keywordLower string, cfg config.SearchConfig, occurrences int) float64 {

	var score float64

	// 检查关键词是否为纯数字且较短（如"42"）
	isShortNumber := isPureNumber(keywordLower) && len([]rune(keywordLower)) <= 3

	// 标题匹配（使用缓存的titleLower）
	if titleLower == keywordLower {
		score += cfg.Weights.EpisodeTitle * cfg.MatchMultipliers.Exact
	} else if strings.HasPrefix(titleLower, keywordLower) {
		score += cfg.Weights.EpisodeTitle * cfg.MatchMultipliers.Prefix
	} else if strings.Contains(titleLower, keywordLower) {
		// 如果是短数字关键词，只有在标题中完整包含时才给分
		if isShortNumber {
			if isStandaloneNumber(titleLower, keywordLower) {
				score += cfg.Weights.EpisodeTitle * cfg.MatchMultipliers.Contains * 0.5
			}
		} else {
			score += cfg.Weights.EpisodeTitle * cfg.MatchMultipliers.Contains
		}
	}

	// 内容匹配（使用缓存的notesLower）
	if occurrences < 0 {
		occurrences = strings.Count(notesLower, keywordLower)
	}
	if occurrences > 0 && (!isShortNumber || isStandaloneNumber(notesLower, keywordLower)) {
		notesScore := cfg.Weights.EpisodeContent * cfg.MatchMultipliers.Contains
		if isShortNumber {
			notesScore *= 0.3
		}
		if occurrences > 1 {
			notesScore *= 1 + float64(occurrences-1)*cfg.MatchMultipliers.Occurrence
		}
		score += notesScore
	}

	// 改进：对完整关键词匹配给予额外加分
	// 如果关键词是多字符且在内容中完整出现，给予额外权重
	if len([]rune(keywordLower)) >= 2 {
		// 检查是否在标题中完整出现
		if strings.Contains(titleLower, keywordLower) && titleLower != keywordLower {
			score += 0.3 // 标题包含完整关键词的额外加分
		}
	}

	return score
}

// extractMatchedFields 提取匹配字段（播客）
func extractMatchedFields(title, author, description, keyword string, cfg config.SearchConfig) []models.MatchedField {
	var fields []models.MatchedField

	if searchContains(title, keyword) {
		fields = append(fields, models.MatchedField{
			Field:   "title",
			Score:   cfg.Weights.PodcastTitle,
			Snippet: generateSnippet(title, keyword),
		})
	}

	if searchContains(author, keyword) {
		fields = append(fields, models.MatchedField{
			Field:   "author",
			Score:   cfg.Weights.Author,
			Snippet: generateSnippet(author, keyword),
		})
	}

	if searchContains(description, keyword) {
		fields = append(fields, models.MatchedField{
			Field:   "description",
			Score:   cfg.Weights.PodcastDesc,
			Snippet: generateSnippet(description, keyword),
		})
	}

	return fields
}

// extractMatchedFieldsFromEpisode 提取匹配字段（单集）
func extractMatchedFieldsFromEpisode(title, showNotes, keyword string, cfg config.SearchConfig) []models.MatchedField {
	var fields []models.MatchedField

	if searchContains(title, keyword) {
		fields = append(fields, models.MatchedField{
			Field:   "title",
			Score:   cfg.Weights.EpisodeTitle,
			Snippet: generateSnippet(title, keyword),
		})
	}

	if searchContains(showNotes, keyword) {
		fields = append(fields, models.MatchedField{
			Field:   "show_notes",
			Score:   cfg.Weights.EpisodeContent,
			Snippet: generateShowNotesSnippet(showNotes, keyword),
		})
	}

	return fields
}

// For a nonnumeric term only its non-overlapping occurrence count affects
// the body weight. The priority tier also needs to know if a gap was used.
func countMixedMatches(notes, prefix, suffix, gap string) (int, bool) {
	matched := 0
	raw := false
	for {
		i := strings.Index(notes, suffix)
		if i < 0 {
			return matched, raw
		}
		before := strings.TrimRightFunc(notes[:i], unicode.IsSpace)
		start := len(before)
		for range prefix {
			if start <= 0 {
				break
			}
			_, size := utf8.DecodeLastRuneInString(before[:start])
			start -= size
		}
		if strings.ToLower(before[start:]) == prefix {
			// Only ASCII next to Han can lose its gap. A non-ASCII letter
			// such as İ may fold to i, but its original gap must survive.
			if len(before) == i || before[len(before)-1] < utf8.RuneSelf {
				matched++
			}
			raw = raw || notes[len(before):i] == gap
		}
		notes = notes[i+len(suffix):]
	}
}

// SQLite already narrowed candidates. Count non-overlapping matches
// without copying or case-folding the unrelated text.
func countASCIIHits(body, term string) int {
	hits := 0
	for i := 0; i+len(term) <= len(body); {
		c := body[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c == term[0] && strings.EqualFold(body[i:i+len(term)], term) {
			hits++
			i += len(term)
		} else {
			i++
		}
	}
	return hits
}
