package models

import "strings"

// Episode selection is shared by feed ingestion and the report's library
// query. Apply the per-show limit after exclusions and scheduled deduplication.
func (r RulesConfig) MatchesEpisode(title, description string, duration int) bool {
	if r.MinDuration > 0 && duration <= r.MinDuration {
		return false
	}
	if r.Keywords == "" && r.ExcludeWords == "" {
		return true
	}
	text := strings.ToLower(title + "\n" + description)
	matches := func(input string, empty bool) bool {
		for _, token := range strings.FieldsFunc(input, func(r rune) bool { return r == ',' || r == '，' }) {
			term := strings.TrimSpace(token)
			if term == "" {
				continue
			}
			empty = false
			if strings.Contains(text, strings.ToLower(term)) {
				return true
			}
		}
		return empty
	}
	return !matches(r.ExcludeWords, false) && matches(r.Keywords, true)
}

func (r RulesConfig) SinceLastUpdate() bool {
	return r.TimeRangeMode == "since_last_update" || r.TimeRange == -1
}
