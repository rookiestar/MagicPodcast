package services

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	episodelabel "magicpodcast/internal/episode"

	"github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
)

const (
	CompletionHistoryDefaultLimit = 50
	CompletionHistoryMaxLimit     = 50

	CompletionHistoryStatusDismissed  = "dismissed"
	CompletionHistoryStatusUnassigned = "unassigned"
)

var ErrInvalidCompletionHistoryCursor = errors.New("invalid completion history cursor")

const completionHasTranscriptSQL = `EXISTS (
	SELECT 1 FROM episode_artifact_sets
	WHERE episode_artifact_sets.episode_id = episodes.id AND ` + savedTranscriptSQL + `
)`

type CompletionHistoryOptions struct {
	Query             string
	Cursor            string
	Limit             int
	TranscriptOnly    bool
	UntranscribedOnly bool
}

type CompletionHistoryItem struct {
	EpisodeID       uint      `json:"episode_id"`
	PodcastID       uint      `json:"podcast_id"`
	PodcastTitle    string    `json:"podcast_title"`
	PodcastCoverURL string    `json:"podcast_cover_url"`
	EpisodeTitle    string    `json:"episode_title"`
	EpisodeNo       string    `json:"episode_no"`
	ImageURL        string    `json:"image_url"`
	CompletedAt     time.Time `json:"completed_at"`
	CurrentStatus   string    `json:"current_status"`
	HasTranscript   bool      `json:"has_transcript"`
}

type CompletionHistorySnapshot struct {
	Items              []CompletionHistoryItem `json:"items"`
	TotalCount         int64                   `json:"total_count"`
	MatchCount         int64                   `json:"match_count"`
	TranscribedCount   int64                   `json:"transcribed_count"`
	UntranscribedCount int64                   `json:"untranscribed_count"`
	HasMore            bool                    `json:"has_more"`
	NextCursor         string                  `json:"next_cursor,omitempty"`
	SearchQuery        string                  `json:"search_query"`
}

type completionHistoryCursor struct {
	// Preserve SQLite MAX text exactly for the cursor comparison.
	GroupCompletedAt  string    `json:"group_completed_at"`
	PodcastID         uint      `json:"podcast_id"`
	CompletedAt       time.Time `json:"completed_at"`
	EpisodeID         uint      `json:"episode_id"`
	SnapshotAt        time.Time `json:"snapshot_at"`
	Query             string    `json:"query"`
	TranscriptOnly    bool      `json:"transcript_only,omitempty"`
	UntranscribedOnly bool      `json:"untranscribed_only,omitempty"`
}

type completionHistoryRow struct {
	GroupCompletedAt string
	EpisodeID        uint
	PodcastID        uint
	PodcastTitle     string
	PodcastCoverURL  string
	EpisodeTitle     string
	EpisodeNo        string
	ImageURL         string
	CompletedAt      time.Time
	QueueState       *string
	DismissedAt      *time.Time
	HasTranscript    bool
}

func (s *ConsumptionService) ListCompletionHistory(
	options CompletionHistoryOptions,
) (CompletionHistorySnapshot, error) {
	limit := options.Limit
	if limit <= 0 {
		limit = CompletionHistoryDefaultLimit
	}
	if limit > CompletionHistoryMaxLimit {
		limit = CompletionHistoryMaxLimit
	}
	query := normalizeCompletionHistoryQuery(options.Query)
	snapshotAt := s.now().UTC()

	var cursor *completionHistoryCursor
	if options.Cursor != "" {
		decoded, err := decodeCompletionHistoryCursor(options.Cursor)
		if err != nil || decoded.Query != query ||
			decoded.TranscriptOnly != options.TranscriptOnly ||
			decoded.UntranscribedOnly != options.UntranscribedOnly {
			return CompletionHistorySnapshot{}, ErrInvalidCompletionHistoryCursor
		}
		cursor = &decoded
	}

	var snapshot CompletionHistorySnapshot
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if cursor != nil {
			var changedCompletions int64
			if err := tx.Table("episode_completions").
				Where("completed_at > ?", cursor.SnapshotAt).
				Count(&changedCompletions).Error; err != nil {
				return fmt.Errorf("check completion history cursor freshness: %w", err)
			}
			if changedCompletions > 0 {
				return ErrInvalidCompletionHistoryCursor
			}
			if options.TranscriptOnly || options.UntranscribedOnly {
				var changedArtifacts int64
				if err := completionHistoryBaseQuery(tx, query).
					Where(`EXISTS (
						SELECT 1 FROM episode_artifact_sets
						WHERE episode_artifact_sets.episode_id = episodes.id
						AND episode_artifact_sets.is_current = 1
						AND episode_artifact_sets.created_at > ?
					)`, cursor.SnapshotAt).Count(&changedArtifacts).Error; err != nil {
					return fmt.Errorf("check transcript filter cursor freshness: %w", err)
				}
				if changedArtifacts > 0 {
					return ErrInvalidCompletionHistoryCursor
				}
			}
		}
		var counts struct {
			SearchCount      int64
			TranscribedCount int64
		}
		if err := completionHistoryBaseQuery(tx, query).
			Select("COUNT(*) AS search_count, COUNT(*) FILTER (WHERE " + completionHasTranscriptSQL + ") AS transcribed_count").
			Scan(&counts).Error; err != nil {
			return fmt.Errorf("count matching completion history: %w", err)
		}
		snapshot.MatchCount = counts.SearchCount
		snapshot.TranscribedCount = counts.TranscribedCount
		snapshot.UntranscribedCount = counts.SearchCount - counts.TranscribedCount
		if query == "" {
			snapshot.TotalCount = counts.SearchCount
		} else if err := completionHistoryBaseQuery(tx, "").Count(&snapshot.TotalCount).Error; err != nil {
			return fmt.Errorf("count completion history: %w", err)
		}
		matches := func() *gorm.DB {
			base := completionHistoryBaseQuery(tx, query)
			if options.TranscriptOnly {
				return base.Where(completionHasTranscriptSQL)
			}
			if options.UntranscribedOnly {
				return base.Where("NOT " + completionHasTranscriptSQL)
			}
			return base
		}
		if options.TranscriptOnly {
			snapshot.MatchCount = snapshot.TranscribedCount
		} else if options.UntranscribedOnly {
			snapshot.MatchCount = snapshot.UntranscribedCount
		}

		// Rank matching facts before applying the page boundary.
		groups := matches().
			Select("episodes.podcast_id, MAX(episode_completions.completed_at) AS group_completed_at").
			Group("episodes.podcast_id")
		pageQuery := matches().
			Joins("JOIN (?) AS completion_groups ON completion_groups.podcast_id = episodes.podcast_id", groups).
			Select(`
				completion_groups.group_completed_at,
				episode_completions.episode_id,
				episode_completions.completed_at,
				episodes.podcast_id,
				episodes.title AS episode_title,
				episodes.episode_no,
				episodes.image_url,
				podcasts.title AS podcast_title,
				CASE
					WHEN podcasts.custom_cover_url <> '' THEN podcasts.custom_cover_url
					ELSE podcasts.cover_url
				END AS podcast_cover_url,
				episode_triage_decisions.queue_state,
				episode_triage_decisions.dismissed_at,
				` + completionHasTranscriptSQL + ` AS has_transcript
			`)
		if cursor != nil {
			pageQuery = pageQuery.Where(
				`(completion_groups.group_completed_at, episodes.podcast_id,
				 episode_completions.completed_at, episode_completions.episode_id) < (?, ?, ?, ?)`,
				cursor.GroupCompletedAt, cursor.PodcastID, cursor.CompletedAt, cursor.EpisodeID,
			)
		}

		var rows []completionHistoryRow
		if err := pageQuery.
			Order("completion_groups.group_completed_at DESC").
			Order("episodes.podcast_id DESC").
			Order("episode_completions.completed_at DESC").
			Order("episode_completions.episode_id DESC").
			Limit(limit + 1).
			Scan(&rows).Error; err != nil {
			return fmt.Errorf("list completion history: %w", err)
		}

		snapshot.HasMore = len(rows) > limit
		if snapshot.HasMore {
			rows = rows[:limit]
		}
		snapshot.Items = make([]CompletionHistoryItem, 0, len(rows))
		for _, row := range rows {
			snapshot.Items = append(snapshot.Items, CompletionHistoryItem{
				EpisodeID:       row.EpisodeID,
				PodcastID:       row.PodcastID,
				PodcastTitle:    row.PodcastTitle,
				PodcastCoverURL: row.PodcastCoverURL,
				EpisodeTitle:    row.EpisodeTitle,
				EpisodeNo:       episodelabel.Normalize(row.EpisodeTitle, row.EpisodeNo),
				ImageURL:        row.ImageURL,
				CompletedAt:     row.CompletedAt,
				CurrentStatus:   completionHistoryStatus(row.QueueState, row.DismissedAt),
				HasTranscript:   row.HasTranscript,
			})
		}
		if snapshot.HasMore && len(rows) > 0 {
			last := rows[len(rows)-1]
			encoded, err := encodeCompletionHistoryCursor(completionHistoryCursor{
				GroupCompletedAt:  last.GroupCompletedAt,
				PodcastID:         last.PodcastID,
				CompletedAt:       last.CompletedAt,
				EpisodeID:         last.EpisodeID,
				SnapshotAt:        snapshotAt,
				Query:             query,
				TranscriptOnly:    options.TranscriptOnly,
				UntranscribedOnly: options.UntranscribedOnly,
			})
			if err != nil {
				return err
			}
			snapshot.NextCursor = encoded
		}
		snapshot.SearchQuery = query
		return nil
	})
	if err != nil {
		return CompletionHistorySnapshot{}, err
	}
	return snapshot, nil
}

func completionHistoryBaseQuery(tx *gorm.DB, query string) *gorm.DB {
	// SQLite keeps CROSS JOIN operands in order. Start with the completed facts
	// and look up just their episodes and podcasts, even when their indexes look selective.
	result := tx.
		Table("episode_completions").
		Joins(
			"CROSS JOIN episodes ON episodes.id = episode_completions.episode_id AND episodes.deleted_at IS NULL",
		).
		Joins(
			"CROSS JOIN podcasts ON podcasts.id = episodes.podcast_id AND podcasts.deleted_at IS NULL",
		).
		Joins(
			"LEFT JOIN episode_triage_decisions ON episode_triage_decisions.episode_id = episode_completions.episode_id",
		)
	if query == "" {
		return result
	}
	pattern := "%" + escapeCompletionHistoryLike(query) + "%"
	return result.Where(
		`(
			LOWER(episodes.title) LIKE ? ESCAPE '\'
			OR LOWER(podcasts.title) LIKE ? ESCAPE '\'
		)`,
		pattern,
		pattern,
	)
}

func normalizeCompletionHistoryQuery(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func escapeCompletionHistoryLike(value string) string {
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`%`, `\%`,
		`_`, `\_`,
	)
	return replacer.Replace(value)
}

func completionHistoryStatus(queueState *string, dismissedAt *time.Time) string {
	if queueState != nil && ValidQueueState(*queueState) {
		return *queueState
	}
	if dismissedAt != nil {
		return CompletionHistoryStatusDismissed
	}
	return CompletionHistoryStatusUnassigned
}

func encodeCompletionHistoryCursor(cursor completionHistoryCursor) (string, error) {
	payload, err := json.Marshal(cursor)
	if err != nil {
		return "", fmt.Errorf("encode completion history cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(payload), nil
}

func decodeCompletionHistoryCursor(value string) (completionHistoryCursor, error) {
	payload, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return completionHistoryCursor{}, ErrInvalidCompletionHistoryCursor
	}
	var cursor completionHistoryCursor
	if err := json.Unmarshal(payload, &cursor); err != nil {
		return completionHistoryCursor{}, ErrInvalidCompletionHistoryCursor
	}
	if cursor.EpisodeID == 0 || cursor.CompletedAt.IsZero() || cursor.PodcastID == 0 || cursor.GroupCompletedAt == "" || cursor.SnapshotAt.IsZero() {
		return completionHistoryCursor{}, ErrInvalidCompletionHistoryCursor
	}
	// The group timestamp comes from SQLite MAX, which returns text rather
	// than a typed timestamp. Use the driver's existing formats at this API boundary.
	for _, format := range sqlite3.SQLiteTimestampFormats {
		parsed, err := time.Parse(format, strings.TrimSuffix(cursor.GroupCompletedAt, "Z"))
		if err == nil && !parsed.IsZero() {
			cursor.Query = normalizeCompletionHistoryQuery(cursor.Query)
			return cursor, nil
		}
	}
	return completionHistoryCursor{}, ErrInvalidCompletionHistoryCursor
}
