package services

import (
	"context"
	"log"
	"slices"
	"strconv"
	"time"

	episodelabel "magicpodcast/internal/episode"
	"magicpodcast/internal/models"
	"magicpodcast/internal/utils"

	"gorm.io/gorm"
)

const (
	defaultDiscoveryCandidateLimit = 500
	maxDiscoveryCandidateLimit     = 1000
	discoverySourceRecentUpdates   = "最近更新"
	discoveryRecentWindow          = 14 * 24 * time.Hour
)

type DiscoveryCandidate struct {
	RecentAfter string `json:"recent_after,omitempty"`

	EpisodeID         uint               `json:"episode_id"`
	PodcastID         uint               `json:"podcast_id"`
	PodcastTitle      string             `json:"podcast_title"`
	PodcastAuthor     string             `json:"podcast_author"`
	PodcastCoverURL   string             `json:"podcast_cover_url"`
	EpisodeTitle      string             `json:"episode_title"`
	EpisodeNo         string             `json:"episode_no"`
	Duration          int                `json:"duration"`
	CandidateTime     time.Time          `json:"candidate_time"`
	TimeBasis         string             `json:"time_basis"`
	Source            string             `json:"source"`
	Excerpt           string             `json:"excerpt,omitempty"`
	MetadataOnly      bool               `json:"metadata_only,omitempty"`
	ShowNotes         string             `json:"show_notes,omitempty"`
	ShowNotesStatus   string             `json:"show_notes_status"`
	OriginalURL       string             `json:"original_url"`
	ImageURL          string             `json:"image_url"`
	DecisionState     string             `json:"decision_state"`
	DecisionUpdatedAt *time.Time         `json:"decision_updated_at,omitempty"`
	QueueState        *string            `json:"queue_state"`
	DismissedAt       *time.Time         `json:"dismissed_at,omitempty"`
	QueueUpdatedAt    *time.Time         `json:"queue_updated_at,omitempty"`
	InProgressAt      *time.Time         `json:"in_progress_at,omitempty"`
	ReadAt            *time.Time         `json:"read_at,omitempty"`
	PreReads          []DiscoveryPreRead `json:"pre_reads,omitempty"`
}

type DiscoveryService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewDiscoveryService(db *gorm.DB) *DiscoveryService {
	return &DiscoveryService{
		db:  db,
		now: time.Now,
	}
}

func (s *DiscoveryService) WithContext(ctx context.Context) *DiscoveryService {
	scoped := *s
	scoped.db = s.db.WithContext(ctx)
	return &scoped
}

func (s *DiscoveryService) ListRecentCandidates(limit int) ([]DiscoveryCandidate, error) {
	episodes, err := s.listRecentCandidateEpisodes(limit, true, RecentWindow{})
	if err != nil {
		return nil, err
	}

	candidates := make([]DiscoveryCandidate, 0, len(episodes))
	preReadGeneratedAt := s.now().UTC()
	for _, episode := range episodes {
		candidates = append(candidates, buildDiscoveryCandidate(episode, preReadGeneratedAt))
	}

	return candidates, nil
}

func (s *DiscoveryService) ListRecentCandidateSummaries(limit int) ([]DiscoveryCandidate, error) {
	return s.RecentPage(RecentWindow{}, limit)
}

type RecentWindow struct {
	After  *RecentCursor
	Before *RecentCursor

	// Include zero when the first request observed an empty library.
	ThroughID *int64
	Until     int64
	Offset    int
	Filter    string
}

type RecentCursor struct {
	Millis    int64
	EpisodeID int64
}
type RecentCounts struct {
	All         int64 `json:"all"`
	Unread      int64 `json:"unread"`
	Uncollected int64 `json:"uncollected"`
}

// Pin the high-water mark before loading the first page. A sync may
// insert a whole batch in the same millisecond, or supply older dates.
func (s *DiscoveryService) RecentReadWindow() (RecentWindow, error) {
	var maxID int64
	if err := s.db.Raw("SELECT COALESCE(MAX(id),0) FROM episodes").Row().Scan(&maxID); err != nil {
		return RecentWindow{}, err
	}
	return RecentWindow{Until: s.RecentBoundary(), ThroughID: &maxID}, nil
}
func (s *DiscoveryService) RecentBoundary() int64 {
	return s.now().UTC().Round(time.Millisecond).UnixMilli()
}

func (s *DiscoveryService) RecentPage(window RecentWindow, limit int) ([]DiscoveryCandidate, error) {
	var episodes []models.Episode
	err := s.recentRead("page", func(db *gorm.DB) error {
		scoped := *s
		scoped.db = db
		var err error
		episodes, err = scoped.listRecentCandidateEpisodes(limit, false, window)
		return err
	})
	if err != nil {
		return nil, err
	}

	candidates := make([]DiscoveryCandidate, 0, len(episodes))
	for _, episode := range episodes {
		if ctx := s.db.Statement.Context; ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		row := buildDiscoveryCandidateSummary(episode)
		if window.ThroughID != nil {
			// Match the rounding of discovery_recent_ms, including carry to the next second.
			stamp := row.CandidateTime.Round(time.Millisecond).UnixMilli()
			row.RecentAfter = strconv.FormatInt(stamp, 10) + ":" + strconv.FormatUint(uint64(episode.ID), 10)
		}
		candidates = append(candidates, row)
	}

	return candidates, nil
}

func (s *DiscoveryService) GetCandidate(episodeID uint) (*DiscoveryCandidate, error) {
	var episode models.Episode
	err := s.db.
		Preload("Podcast").
		Preload("Podcast.Tags").
		Preload("Tags").
		Joins("JOIN podcasts ON podcasts.id = episodes.podcast_id").
		Where("podcasts.is_subscribed = ?", true).
		Where("episodes.id = ?", episodeID).
		First(&episode).Error
	if err != nil {
		return nil, err
	}

	candidate := buildDiscoveryCandidate(episode, s.now().UTC())
	return &candidate, nil
}

func (s *DiscoveryService) listRecentCandidateEpisodes(
	limit int,
	includeSignals bool, window RecentWindow,
) ([]models.Episode, error) {
	if limit <= 0 {
		limit = defaultDiscoveryCandidateLimit
	}
	if limit > maxDiscoveryCandidateLimit {
		limit = maxDiscoveryCandidateLimit
	}
	// Discovery only reads episodes already persisted by configured workflows.
	// It must not trigger or broaden podcast synchronization.
	var episodes []models.Episode
	query := s.db.Preload("Podcast")
	if includeSignals {
		query = query.Preload("Podcast.Tags").Preload("Tags").
			Joins("JOIN podcasts ON podcasts.id = episodes.podcast_id")
	} else {
		// Production statistics can favor the soft-delete index plus a sort.
		// The managed schema provides the recent-order index so the scan
		// can stop at the requested limit after filtering subscriptions.
		query = s.db.Table("episodes INDEXED BY "+models.EpisodeDiscoveryRecentIndexName).
			Joins("CROSS JOIN podcasts ON podcasts.id = episodes.podcast_id").
			Select("episodes.id", "episodes.podcast_id", "episodes.title", "episodes.episode_no",
				"episodes.show_notes", "episodes.duration", "episodes.link", "episodes.image_url",
				"episodes.discovery_recent_ms", "episodes.discovery_basis", "episodes.created_at").
			Preload("Podcast", func(db *gorm.DB) *gorm.DB {
				return db.Select("id", "title", "author", "custom_cover_url", "cover_url")
			})
	}
	if window.Filter != "" && window.Filter != "all" {
		query = query.Joins(recentDecisionJoin)
	}
	query = s.recentScope(query, window)
	// The row previously shown at the boundary can itself be edited or deleted.
	// Keep its original sort key instead of loading the row again or counting
	// preceding records, either of which may have changed since the last page.
	switch {
	case window.Before != nil:
		// Take the nearest newer records from the visible head, then restore
		// the same descending order used by the rest of the list.
		query = query.Where("(episodes.discovery_recent_ms, episodes.id) > (?,?)", window.Before.Millis, window.Before.EpisodeID).
			Order("episodes.discovery_recent_ms ASC").Order("episodes.id ASC")
	case window.After != nil:
		query = query.Where("(episodes.discovery_recent_ms, episodes.id) < (?,?)", window.After.Millis, window.After.EpisodeID).
			Order("episodes.discovery_recent_ms DESC").Order("episodes.id DESC")
	default:
		query = query.Offset(window.Offset).Order("episodes.discovery_recent_ms DESC").Order("episodes.id DESC")
	}
	if err := query.Limit(limit).Find(&episodes).Error; err != nil {
		return nil, err
	}
	if window.Before != nil {
		slices.Reverse(episodes)
	}
	return episodes, nil
}

func AttachConsumptionStateToCandidate(
	candidate *DiscoveryCandidate,
	state models.EpisodeTriageDecision,
) {
	candidate.DecisionState = state.State
	candidate.DecisionUpdatedAt = &state.DecidedAt
	candidate.QueueState = state.QueueState
	candidate.DismissedAt = state.DismissedAt
	candidate.QueueUpdatedAt = state.QueueUpdatedAt
	candidate.InProgressAt = state.InProgressAt
	candidate.ReadAt = state.ReadAt
}

func buildDiscoveryCandidate(episode models.Episode, preReadGeneratedAt time.Time) DiscoveryCandidate {
	candidate := buildDiscoveryCandidateMetadata(episode)
	candidate.ShowNotes = episode.ShowNotes
	candidate.PreReads = buildDiscoveryPreReads(episode, preReadGeneratedAt)
	return candidate
}

func buildDiscoveryCandidateSummary(episode models.Episode) DiscoveryCandidate {
	candidate := buildDiscoveryCandidateMetadata(episode)
	notes := utils.ShowNotesPlainText(episode.ShowNotes)
	runes := []rune(notes)
	if len(runes) > 220 {
		notes = string(runes[:220]) + "…"
	}
	candidate.Excerpt = notes
	candidate.MetadataOnly = true
	return candidate
}

func buildDiscoveryCandidateMetadata(episode models.Episode) DiscoveryCandidate {
	candidateTime := episode.CreatedAt
	timeBasis := episode.DiscoveryBasis
	if episode.DiscoveryRecentMS != nil {
		candidateTime = time.UnixMilli(*episode.DiscoveryRecentMS).UTC()
	}
	if timeBasis == "" {
		timeBasis = "legacy"
	}

	showNotesStatus := "available"
	if episode.ShowNotes == "" {
		showNotesStatus = "missing"
	}

	candidate := DiscoveryCandidate{
		EpisodeID:       episode.ID,
		PodcastID:       episode.PodcastID,
		PodcastTitle:    episode.Podcast.Title,
		PodcastAuthor:   episode.Podcast.Author,
		PodcastCoverURL: episode.Podcast.CustomCoverURL,
		EpisodeTitle:    episode.Title,
		EpisodeNo:       episodelabel.Normalize(episode.Title, episode.EpisodeNo),
		Duration:        episode.Duration,
		CandidateTime:   candidateTime,
		TimeBasis:       timeBasis,
		Source:          discoverySourceRecentUpdates,
		ShowNotesStatus: showNotesStatus,
		OriginalURL:     episode.Link,
		ImageURL:        episode.ImageURL,
		DecisionState:   models.TriageStatePending,
	}
	if candidate.PodcastCoverURL == "" {
		candidate.PodcastCoverURL = episode.Podcast.CoverURL
	}
	return candidate
}

// Time connection acquisition separately so a queued read is not mistaken
// for slow SQL. A canceled waiter never reaches the callback.
func (s *DiscoveryService) recentRead(view string, read func(*gorm.DB) error) error {
	start := time.Now()
	var acquired time.Time
	err := s.db.Connection(func(db *gorm.DB) error {
		acquired = time.Now()
		return read(db.Session(&gorm.Session{NewDB: true}))
	})
	end := time.Now()
	if err != nil || end.Sub(start) >= 100*time.Millisecond {
		if acquired.IsZero() {
			acquired = end
		}
		log.Printf("recent view=%s wait=%s query=%s canceled=%t failed=%t", view, acquired.Sub(start), end.Sub(acquired), s.db.Statement.Context.Err() != nil, err != nil)
	}
	return err
}

func (s *DiscoveryService) recentScope(query *gorm.DB, w RecentWindow) *gorm.DB {
	until := w.Until
	if until == 0 {
		until = s.RecentBoundary()
	}
	query = query.Where("podcasts.is_subscribed = ?", true).
		Where("episodes.collection_only = 0").
		Where("episodes.discovery_recent_ms >= ?", until-discoveryRecentWindow.Milliseconds())
	// Legacy callers can have future timestamps. Paged callers pin both ends.
	if w.Until > 0 {
		query = query.Where("episodes.discovery_recent_ms <= ?", until)
	}
	if w.ThroughID != nil {
		query = query.Where("episodes.id <= ?", *w.ThroughID)
	}
	switch w.Filter {
	case "unread":
		query = query.Where("d.read_at IS NULL")
	case "uncollected":
		query = query.Where("d.queue_state IS NULL AND d.dismissed_at IS NULL")
	}
	return query
}

const recentDecisionJoin = "LEFT JOIN episode_triage_decisions d ON d.episode_id=episodes.id AND d.deleted_at IS NULL"

func (s *DiscoveryService) RecentTotals(until int64) (RecentCounts, error) {
	return s.RecentWindowTotals(RecentWindow{Until: until})
}
func (s *DiscoveryService) RecentWindowTotals(window RecentWindow) (RecentCounts, error) {
	counts, _, err := s.RecentCountsWithFocus(window, 0)
	return counts, err

}

// RecentCountsWithFocus reads the selected item's one-based rank and the
// three totals in the same statement, without fetching the intervening rows.
// A filtered-out, missing, or out-of-window episode has no position.
func (s *DiscoveryService) RecentCountsWithFocus(window RecentWindow, focus int64) (RecentCounts, int64, error) {
	var result struct {
		RecentCounts `gorm:"embedded"`
		Position     int64
	}
	err := s.recentRead("counts", func(db *gorm.DB) error {
		// Pin the two range scans to the recent index. The focus lookup
		// can use the primary key even in a large window.
		base := func(scanWindow bool) *gorm.DB {
			rows := db.Model(&models.Episode{})
			if scanWindow {
				rows = db.Table("episodes INDEXED BY " + models.EpisodeDiscoveryRecentIndexName).Where("episodes.deleted_at IS NULL")
			}
			return rows.Joins("CROSS JOIN podcasts ON podcasts.id=episodes.podcast_id")
		}
		totals := base(true).Joins(recentDecisionJoin)
		totals = s.recentScope(totals, RecentWindow{Until: window.Until, ThroughID: window.ThroughID})
		columns := "COUNT(*) AS 'all', COUNT(*) FILTER(WHERE d.read_at IS NULL) AS unread, COUNT(*) FILTER(WHERE d.queue_state IS NULL AND d.dismissed_at IS NULL) AS uncollected"
		if focus > 0 {
			eligible := func(rows *gorm.DB) *gorm.DB {
				if window.Filter != "" && window.Filter != "all" {
					rows = rows.Joins(recentDecisionJoin)
				}
				return s.recentScope(rows, window)
			}
			selected := eligible(base(false)).Where("episodes.id=?", focus).Select("episodes.discovery_recent_ms,episodes.id")
			rank := eligible(base(true)).Where("(episodes.discovery_recent_ms,episodes.id) >= (?)", selected).Select("COUNT(*)")
			totals = totals.Select(columns+", (?) AS position", rank)
		} else {
			totals = totals.Select(columns)
		}
		return totals.Scan(&result).Error
	})
	return result.RecentCounts, result.Position, err
}
