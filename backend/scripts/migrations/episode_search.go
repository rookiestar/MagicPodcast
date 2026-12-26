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
	i := strings.Index(searchDDL, "CREATE VIRTUAL TABLE episode_search_fts")
	j := strings.Index(searchDDL[i:], ";")
	table := searchDDL[i : i+j+1]
	triggers := strings.Split(searchDDL[strings.Index(searchDDL, "CREATE TRIGGER IF NOT EXISTS episode_search_fts_ai"):], "END;")
	result := make([]string, 0, 3)
	for _, part := range triggers {
		if strings.TrimSpace(part) != "" {
			result = append(result, strings.TrimSpace(part)+"END;")
		}
	}
	return table, result
}
