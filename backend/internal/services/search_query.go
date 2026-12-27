package services

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"magicpodcast/internal/config"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// buildPodcastQuery 构建播客搜索查询
func buildPodcastQuery(db *gorm.DB, keyword string, tagIDs []uint) *gorm.DB {
	keywordLower := fmt.Sprintf("%s%s%s", "%", strings.ToLower(keyword), "%")
	query := db.Model(&models.Podcast{}).
		Where("podcasts.deleted_at IS NULL").
		Where(searchPodcastPredicate(db, keyword, keywordLower))

	// 标签筛选
	if len(tagIDs) > 0 {
		for i, tagID := range tagIDs {
			alias := fmt.Sprintf("pt%d", i)
			query = query.Joins(
				fmt.Sprintf("INNER JOIN podcasts_tags %s ON %s.podcast_id = podcasts.id", alias, alias),
			).Where(fmt.Sprintf("%s.tag_id = ?", alias), tagID)
		}
		query = query.Group("podcasts.id")
	}

	return query
}

// buildEpisodeQuery 构建单集搜索查询
func buildEpisodeQuery(db *gorm.DB, keyword string, tagIDs []uint) *gorm.DB {
	keywordLower := fmt.Sprintf("%s%s%s", "%", strings.ToLower(keyword), "%")
	query := db.Model(&models.Episode{}).
		Select("episodes.*, podcasts.title as podcast_title, podcasts.cover_url as podcast_cover_url").
		Joins("JOIN podcasts ON episodes.podcast_id = podcasts.id").
		Where("episodes.deleted_at IS NULL").
		Where("podcasts.deleted_at IS NULL").
		Where(searchEpisodePredicate(db, keyword, keywordLower))

	// 标签筛选（通过播客的标签）
	if len(tagIDs) > 0 {
		for i, tagID := range tagIDs {
			alias := fmt.Sprintf("pt%d", i)
			query = query.Joins(
				fmt.Sprintf("INNER JOIN podcasts_tags %s ON %s.podcast_id = podcasts.id", alias, alias),
			).Where(fmt.Sprintf("%s.tag_id = ?", alias), tagID)
		}
		query = query.Group("episodes.id")
	}

	return query
}

func searchPodcastPredicate(db *gorm.DB, keyword, pattern string) clause.Expression {
	if hasSearchHan(keyword) {
		score := searchScoreExpression(db, keyword, false)
		score.SQL += " > 0"
		return clause.And(searchCandidatePredicate(keyword, false), score)
	}
	if tokenQuery(keyword) {
		return sourceTokenPredicate(keyword, []string{"podcasts.title", "podcasts.author", "podcasts.description"})
	}
	return clause.Expr{SQL: "LOWER(podcasts.title) LIKE ? OR LOWER(podcasts.author) LIKE ? OR podcasts.description LIKE ?", Vars: []interface{}{pattern, pattern, pattern}}
}

// Removing Han/Latin boundary spaces cannot create a new all-Han match.
// Byte search keeps embedded punctuation and avoids decoding long notes.
func onlyHan(keyword string) bool {
	if keyword == "" {
		return false
	}
	for _, r := range keyword {
		if !unicode.Is(unicode.Han, r) {
			return false
		}
	}
	return true
}

func searchEpisodePredicate(db *gorm.DB, keyword, pattern string) clause.Expression {
	if onlyHan(keyword) {
		return hanCandidate(keyword)
	}
	if hasSearchHan(keyword) {
		score := searchScoreExpression(db, keyword, true)
		score.SQL += " > 0"
		return clause.And(searchCandidatePredicate(keyword, true), score)
	}
	if tokenQuery(keyword) {
		return sourceTokenPredicate(keyword, []string{"episodes.title", "episodes.show_notes"})
	}
	return clause.Expr{SQL: "episodes.title LIKE ? OR episodes.show_notes LIKE ?", Vars: []interface{}{pattern, pattern}}
}

func searchScoreExpression(db *gorm.DB, keyword string, episode bool) clause.Expr {
	cfg := defaultSearchConfig()
	if value, ok := db.Get("search.config"); ok {
		cfg = value.(config.SearchConfig)
	}
	fields := "COALESCE(podcasts.title, ''), COALESCE(podcasts.author, ''), COALESCE(podcasts.description, '')"
	titleWeight, bodyWeight := cfg.Weights.PodcastTitle, cfg.Weights.PodcastDesc
	if episode {
		fields = "COALESCE(episodes.title, ''), '', COALESCE(episodes.show_notes, '')"
		titleWeight, bodyWeight = cfg.Weights.EpisodeTitle, cfg.Weights.EpisodeContent
	}
	return clause.Expr{SQL: "search_score(" + fields + ", ?, ?, ?, ?, ?, ?, ?, ?, ?)", Vars: []interface{}{keyword, episode, titleWeight, cfg.Weights.Author, bodyWeight, cfg.MatchMultipliers.Exact, cfg.MatchMultipliers.Prefix, cfg.MatchMultipliers.Contains, cfg.MatchMultipliers.Occurrence}, WithoutParentheses: true}
}

// A LIKE superset cheaply rejects unrelated rows before the exact normalized
// scorer. Wildcards only replace optional Han/ASCII boundaries; SQL metacharacters
// in the user's query remain literal. The scorer rejects all extra matches.
func searchCandidatePredicate(keyword string, episode bool) clause.Expr {
	if episode {
		// Any normalized match still contains every consecutive Han run.
		// Use the longest fixed one to reject rows without interpreting wildcards.
		var anchor string
		for _, part := range strings.FieldsFunc(keyword, func(r rune) bool { return !unicode.Is(unicode.Han, r) }) {
			if len(part) > len(anchor) {
				anchor = part
			}
		}
		if anchor != "" {
			return hanCandidate(anchor)
		}
	}
	runes := []rune(normalizeSearchText(keyword))
	var pattern strings.Builder
	pattern.WriteByte('%')
	for i, r := range runes {
		if i > 0 && ((unicode.Is(unicode.Han, runes[i-1]) && searchASCII(r)) || (searchASCII(runes[i-1]) && unicode.Is(unicode.Han, r))) {
			pattern.WriteByte('%')
		}
		if r == '%' || r == '_' || r == '\\' {
			pattern.WriteByte('\\')
		}
		pattern.WriteRune(r)
	}
	pattern.WriteByte('%')
	fields := []string{"podcasts.title", "podcasts.author", "podcasts.description"}
	if episode {
		fields = []string{"episodes.title", "episodes.show_notes"}
	}
	conditions := make([]string, 0, len(fields))
	values := make([]interface{}, 0, len(fields))
	for _, field := range fields {
		conditions = append(conditions, field+" LIKE ? ESCAPE '\\'")
		values = append(values, pattern.String())
	}
	return clause.Expr{SQL: "(" + strings.Join(conditions, " OR ") + ")", Vars: values}
}

// SQL rejects unrelated text cheaply before examining token boundaries.
// Terms can match different fields, in any order, as in a prefix MATCH.
func sourceTokenPredicate(keyword string, fields []string) clause.Expression {
	var predicates []clause.Expression
	for _, prefix := range strings.Fields(buildFTSMatchQuery(keyword)) {
		term := strings.TrimSuffix(prefix, "*")
		var alternatives []clause.Expression
		for _, field := range fields {
			alternatives = append(alternatives, clause.Expr{SQL: "(" + field + " LIKE ? AND search_prefix(" + field + ", ?))", Vars: []any{"%" + term + "%", term}})
		}
		predicates = append(predicates, clause.Or(alternatives...))
	}
	return clause.And(predicates...)
}

func searchPrefix(value, term string) bool {
	// Fallback terms are lowercase ASCII. Read the preceding rune at a
	// potential match instead of allocating a slice of all words in the notes.
	if term == "" {
		return false
	}
	for i := 0; i+len(term) <= len(value); i++ {
		c := value[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != term[0] || !strings.EqualFold(value[i:i+len(term)], term) {
			continue
		}
		if i == 0 {
			return true
		}
		r, _ := utf8.DecodeLastRuneInString(value[:i])
		if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.IsMark(r) && !unicode.Is(unicode.Co, r) {
			return true
		}
	}
	return false
}

// Rank the entire match set before slicing it. OrderBy is required here:
// GORM ignores a bare clause.Expr in Order. The ID resolves ties in every
// path, including MATCH, fallback scans and tagged queries.
func orderedMatches(query *gorm.DB, keyword string, episode bool, page, size int) *gorm.DB {
	score := searchScoreExpression(query, keyword, episode)
	id := "podcasts.id"
	field := "podcasts.title"
	if episode {
		id = "episodes.id"
		field = "episodes.title"
	}
	expr := clause.Expr{
		SQL:                "CASE WHEN lower(" + field + ")=lower(?) THEN 1 ELSE 0 END DESC, " + score.SQL + " DESC, " + id + " DESC",
		Vars:               append([]any{keyword}, score.Vars...),
		WithoutParentheses: true,
	}
	return query.Clauses(clause.OrderBy{Expression: expr}).Offset((page - 1) * size).Limit(size + 1)
}

func hanCandidate(keyword string) clause.Expr {
	return clause.Expr{SQL: "instr(CAST(episodes.title AS blob),CAST(? AS blob))>0 OR instr(CAST(episodes.show_notes AS blob),CAST(? AS blob))>0", Vars: []interface{}{keyword, keyword}}
}
