// Package migrations holds the canonical SQLite full-text search definitions.
package migrations

import (
	_ "embed"
	"strings"
)

//go:embed add_search_fts.sql
var searchDDL string

// EpisodeSearchDefinitions extracts only the standalone episode index and
// its maintenance rules. Never execute the legacy two-index reset here.
func EpisodeSearchDefinitions() (string, []string) {
	return searchDefinitions("episode_search_fts", "")
}

func PodcastSearchDefinitions() (string, []string) {
	return searchDefinitions("podcast_search_fts", "episode_search_fts")
}

func searchDefinitions(index, next string) (string, []string) {
	start := strings.Index(searchDDL, "CREATE VIRTUAL TABLE "+index)
	table, _, _ := strings.Cut(searchDDL[start:], ";")
	const triggerPrefix = "CREATE TRIGGER IF NOT EXISTS "
	rules := searchDDL[strings.Index(searchDDL, triggerPrefix+index+"_ai"):]
	if next != "" {
		rules, _, _ = strings.Cut(rules, triggerPrefix+next+"_ai")
	}
	result := make([]string, 0, 3)
	for _, part := range strings.Split(rules, "END;") {
		if strings.TrimSpace(part) != "" {
			result = append(result, strings.TrimSpace(part)+" END;")
		}
	}
	return table + ";", result
}

// CanonicalFTS ignores the formatting differences sqlite_master introduces
// when storing a standalone virtual table or trigger.
func CanonicalFTS(ddl string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.TrimSuffix(strings.TrimSpace(ddl), ";"), "IF NOT EXISTS ", "")), " ")
}
