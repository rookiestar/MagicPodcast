package services

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"magicpodcast/internal/config"
	"magicpodcast/internal/models"

	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/unicode/rangetable"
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

// The fallback sees the same ASCII prefix terms as MATCH. SQLite LIKE
// cannot be used as a prefilter: unicode61 finds café for cafe, LIKE does not.
func sourceTokenPredicate(keyword string, fields []string) clause.Expression {
	var predicates []clause.Expression
	for _, prefix := range strings.Fields(buildFTSMatchQuery(keyword)) {
		term := strings.TrimSuffix(prefix, "*")
		var alternatives []clause.Expression
		for _, field := range fields {
			expr := clause.Expr{SQL: "search_prefix(COALESCE(" + field + ", ''), ?)", Vars: []any{term}}
			// Reject unrelated short titles before crossing from SQLite to
			// Go. GLOB scans the entire field, so avoid it for long notes.
			if field == "episodes.title" {
				expr.SQL = "(" + field + " GLOB ? AND " + expr.SQL + ")"
				expr.Vars = []any{prefixCandidateGlob(term), term}
			}
			alternatives = append(alternatives, expr)
		}
		predicates = append(predicates, clause.Or(alternatives...))
	}
	return clause.And(predicates...)
}

// Terms come from [A-Za-z0-9]+. Include both ASCII cases and the entire
// range that can supply a non-ASCII initial (À through the Angstrom sign).
// The token check remains authoritative for boundaries and diacritics.
func prefixCandidateGlob(term string) string {
	initial := term[:1]
	return "*[" + initial + strings.ToUpper(initial) + "\u00c0-\u212b]*"
}

func searchPrefix(value, term string) bool {
	if term == "" {
		return false
	}
	// Defer decoding the preceding character until the prefix matches.
	// Only Latin characters up through U+212B can fold to an ASCII letter.
	for i := 0; i+len(term) <= len(value); i++ {
		c := value[i]
		if c < utf8.RuneSelf {
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != term[0] {
				continue
			}
		} else if c >= 0xe3 {
			// Runes starting with E3 or higher cannot match this prefix.
			// Skip two continuation bytes, never another potential start.
			if i+2 < len(value) && !utf8.RuneStart(value[i+1]) && !utf8.RuneStart(value[i+2]) {
				i += 2
			}
			continue
		} else if c < 0xc3 {
			continue
		}
		if !matchesPrefix(value[i:], term) {
			continue
		}
		if i == 0 {
			return true
		}
		prev, _ := utf8.DecodeLastRuneInString(value[:i])
		if unicode61Separator(prev) {
			return true
		}
	}
	return false
}

// unicode61 treats code points unassigned in 6.1 (including newer emoji)
// as token characters. A few Mongolian, Tai and Vedic marks also changed
// category since 6.1. Keep the fallback consistent with the indexed path.
var assignedUnicode61 = rangetable.Assigned("6.1.0")

func unicode61Separator(r rune) bool {
	switch {
	case r == 0x1885 || r == 0x1886:
		return false
	case r == 0xfffe || r == 0xffff:
		// SQLite decodes both noncharacters as the replacement character.
		return true
	case r >= 0x19b0 && r <= 0x19c0, r == 0x19c8, r == 0x19c9, r == 0x1cf2, r == 0x1cf3:
		return true
	case unicode.IsLetter(r), unicode.IsNumber(r), unicode61Mark(r), unicode.Is(unicode.Co, r):
		return false
	default:
		return unicode.Is(assignedUnicode61, r)
	}
}

func matchesPrefix(value, term string) bool {
	for i := 0; i < len(term); {
		if value == "" {
			return false
		}
		r, n := utf8.DecodeRuneInString(value)
		if r >= utf8.RuneSelf {
			if unicode61Mark(r) {
				value = value[n:]
				continue
			}
			// FTS4 defaults to remove_diacritics=1. Fold one Latin accent
			// only, preserving multiply accented characters like ộ.
			d := norm.NFD.PropertiesString(value).Decomposition()
			if len(d) == 3 && d[0] < utf8.RuneSelf {
				r = rune(d[0])
			} else if r == 'ẛ' || r == 'ſ' {
				r = 's'
			}
		}
		if unicode.ToLower(r) != rune(term[i]) {
			return false
		}
		i++
		value = value[n:]
	}
	return true
}

// unicode61 ignores this subset of combining marks inside a token.
// Other marks separate words. Keep this aligned with the FTS4 reference test.
func unicode61Mark(r rune) bool {
	switch r {
	case 0x300, 0x301, 0x302, 0x303, 0x304, 0x306, 0x307, 0x308, 0x309,
		0x30a, 0x30b, 0x30c, 0x30f, 0x311, 0x31b, 0x323, 0x324, 0x325,
		0x326, 0x327, 0x328, 0x32d, 0x32e, 0x330, 0x331:
		return true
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
