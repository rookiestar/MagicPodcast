package services

import (
	"context"
	"regexp"
	"strings"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

const (
	defaultHomepageHistoryLimit  = 30
	maxHomepageHistoryLimit      = 100
	homepageReportQueryBatchSize = 100
)

type homepageReportView uint8

const (
	homepageReportFull homepageReportView = iota
	homepageReportHistory
	homepageReportInitial
	homepageReportDirectory
)

// HomepageReportEpisode is one interactive episode on a discovery homepage report.
type HomepageReportEpisode struct {
	EpisodeID       uint   `json:"episode_id"`
	Order           int    `json:"order"`
	PodcastID       uint   `json:"podcast_id"`
	PodcastTitle    string `json:"podcast_title"`
	PodcastCoverURL string `json:"podcast_cover_url,omitempty"`
	EpisodeTitle    string `json:"episode_title"`
	EpisodeNo       string `json:"episode_no,omitempty"`
	Duration        int    `json:"duration,omitempty"`
	PublishedDate   string `json:"published_date,omitempty"`
	ImageURL        string `json:"image_url,omitempty"`
	Link            string `json:"link,omitempty"`
	// Recommendation is report-authored rationale; never ordinary Show Notes (#93).
	Recommendation string `json:"recommendation,omitempty"`
	// Context is program context (Show Notes excerpt etc.).
	Context string `json:"context,omitempty"`
	// Excerpt is a deprecated alias of Context for older clients.
	Excerpt           string     `json:"excerpt,omitempty"`
	DecisionState     string     `json:"decision_state"`
	DecisionUpdatedAt *time.Time `json:"decision_updated_at,omitempty"`
	QueueState        *string    `json:"queue_state"`
	DismissedAt       *time.Time `json:"dismissed_at,omitempty"`
	QueueUpdatedAt    *time.Time `json:"queue_updated_at,omitempty"`
	InProgressAt      *time.Time `json:"in_progress_at,omitempty"`
	ReadAt            *time.Time `json:"read_at,omitempty"`
}

// HomepageReport is a publishable workflow report for the discovery homepage.
// When MetadataOnly is true, Content is omitted from JSON for bounded history lists (#95).
type HomepageReport struct {
	Coverage     *ReportCoverage         `json:"coverage,omitempty"`
	ID           uint                    `json:"id"`
	JobID        uint                    `json:"job_id"`
	WorkflowID   uint                    `json:"workflow_id"`
	WorkflowName string                  `json:"workflow_name"`
	ReportType   string                  `json:"report_type"`
	Title        string                  `json:"title"`
	Theme        string                  `json:"theme"`
	Content      string                  `json:"content,omitempty"`
	Summary      string                  `json:"summary,omitempty"`
	CompletedAt  time.Time               `json:"completed_at"`
	GeneratedAt  time.Time               `json:"generated_at"`
	EpisodeCount int                     `json:"episode_count"`
	Episodes     []HomepageReportEpisode `json:"episodes"`
	// ReportStats is the compact title-line payload shared with the report modal.
	ReportStats models.ReportStats `json:"report_stats"`
	// MetadataOnly marks history summary rows without full Markdown body (#95).
	MetadataOnly bool `json:"metadata_only,omitempty"`
}

// HomepageReportsPayload is the discovery reports API body.
type HomepageReportsPayload struct {
	Date     string           `json:"date"`
	Timezone string           `json:"timezone"`
	Today    []HomepageReport `json:"today"`
	// History is metadata-only by default (no full Markdown bodies).
	History []HomepageReport `json:"history,omitempty"`
	// Latest contains the most recent day of reports when today has none.
	Latest []HomepageReport `json:"latest,omitempty"`
}

// HomepageReportService lists structured homepage workflow reports.
type HomepageReportService struct {
	db       *gorm.DB
	location *time.Location
	now      func() time.Time
}

func NewHomepageReportService(db *gorm.DB) *HomepageReportService {
	return NewHomepageReportServiceWithLocation(db, time.UTC)
}

func NewHomepageReportServiceWithLocation(db *gorm.DB, location *time.Location) *HomepageReportService {
	if location == nil {
		location = time.UTC
	}
	return &HomepageReportService{
		db:       db,
		location: location,
		now:      time.Now,
	}
}

func (s *HomepageReportService) WithContext(ctx context.Context) *HomepageReportService {
	reader := *s
	reader.db = s.db.WithContext(ctx)
	return &reader
}

// ListToday returns today's publishable homepage reports with full content, newest first.
func (s *HomepageReportService) ListToday() ([]HomepageReport, error) {
	start, end := s.todayBounds()
	return s.listPublished(start, end, 0, homepageReportFull)
}

// ListHistory returns past publishable homepage report metadata before today, newest first.
// Bodies are omitted so the first homepage load is not forced to download many Markdown reports (#95).
func (s *HomepageReportService) ListHistory(limit int) ([]HomepageReport, error) {
	start, _ := s.todayBounds()
	return s.listHistory(start, limit, homepageReportHistory)
}

func (s *HomepageReportService) listHistory(before time.Time, limit int, view homepageReportView) ([]HomepageReport, error) {
	if limit <= 0 {
		limit = defaultHomepageHistoryLimit
	}
	if limit > maxHomepageHistoryLimit {
		limit = maxHomepageHistoryLimit
	}
	return s.listPublished(time.Time{}, before, limit, view)
}

// GetPublishedReport returns one report with full body for on-demand history reading (#95).
func (s *HomepageReportService) GetPublishedReport(reportID uint) (*HomepageReport, error) {
	// A publication or rollback may commit between the body and progress queries.
	var result *HomepageReport
	err := s.db.Transaction(func(tx *gorm.DB) error {
		reader := *s
		reader.db = tx
		var err error
		result, err = reader.GetPublishedReportSnapshot(reportID)
		return err
	})
	return result, err
}

func (s *HomepageReportService) GetPublishedReportSnapshot(reportID uint) (*HomepageReport, error) {
	if reportID == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	type reportRow struct {
		models.Report
		WorkflowID       uint       `gorm:"column:workflow_id"`
		WorkflowSchedule string     `gorm:"column:workflow_schedule"`
		JobStatus        string     `gorm:"column:job_status"`
		JobEndTime       *time.Time `gorm:"column:job_end_time"`
	}
	var row reportRow
	err := s.db.Table("reports").
		Select(`reports.*, jobs.workflow_id AS workflow_id, workflows.schedule AS workflow_schedule, jobs.status AS job_status, jobs.end_time AS job_end_time`).
		Joins("JOIN jobs ON jobs.id = reports.job_id AND jobs.deleted_at IS NULL").
		Joins("LEFT JOIN workflows ON workflows.id = jobs.workflow_id AND workflows.deleted_at IS NULL").
		Where("reports.id = ?", reportID).
		Where("jobs.status IN ?", homepageReportJobStatuses()).
		First(&row).Error
	if err != nil {
		return nil, err
	}
	row.Report.ReportType = resolveHomepageReportType(row.Report, row.WorkflowSchedule)
	report := s.toHomepageReport(row.Report, row.WorkflowID, row.JobEndTime, false)
	if report != nil {
		coverage, err := ReportCoverageByJob(s.db, []uint{row.JobID})
		if err != nil {
			return nil, err
		}
		report.Coverage = coverage[row.JobID]
	}
	return report, nil
}

// ListTodayAndHistory is the homepage combined payload.
// Today rows include full content; history rows are metadata-only (#95).
func (s *HomepageReportService) ListTodayAndHistory(historyLimit int) (HomepageReportsPayload, error) {
	today, err := s.ListToday()
	if err != nil {
		return HomepageReportsPayload{}, err
	}
	history, err := s.ListHistory(historyLimit)
	if err != nil {
		return HomepageReportsPayload{}, err
	}
	start, _ := s.todayBounds()
	return HomepageReportsPayload{
		Date:     start.Format("2006-01-02"),
		Timezone: s.location.String(),
		Today:    today,
		History:  history,
	}, nil
}

// ListInitial returns a full default report and the directory for its day.
func (s *HomepageReportService) ListInitial() (HomepageReportsPayload, error) {
	start, end := s.todayBounds()
	today, err := s.listPublished(start, end, 0, homepageReportInitial)
	if err != nil {
		return HomepageReportsPayload{}, err
	}
	payload := HomepageReportsPayload{Date: start.Format("2006-01-02"), Timezone: s.location.String(), Today: today}
	if len(today) == 0 {
		payload.Latest, err = s.listHistory(start, defaultHomepageHistoryLimit, homepageReportInitial)
	}
	return payload, err
}

// ListHistoryDirectory provides the drawer's catalog without episode details.
func (s *HomepageReportService) ListHistoryDirectory(limit int) (HomepageReportsPayload, error) {
	start, _ := s.todayBounds()
	history, err := s.listHistory(start, limit, homepageReportDirectory)
	return HomepageReportsPayload{
		Date: start.Format("2006-01-02"), Timezone: s.location.String(), Today: []HomepageReport{}, History: history,
	}, err
}

func (s *HomepageReportService) todayBounds() (time.Time, time.Time) {
	now := s.now().In(s.location)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.location)
	end := start.AddDate(0, 0, 1)
	return start, end
}

func (s *HomepageReportService) listPublished(from, to time.Time, limit int, view homepageReportView) ([]HomepageReport, error) {
	// A publication or rollback may commit between the body and progress queries.
	var result []HomepageReport
	err := s.db.Transaction(func(tx *gorm.DB) error {
		reader := *s
		reader.db = tx
		var err error
		result, err = reader.listPublishedSnapshot(from, to, limit, view)
		return err
	})
	return result, err
}

func (s *HomepageReportService) listPublishedSnapshot(from, to time.Time, limit int, view homepageReportView) ([]HomepageReport, error) {
	type reportRow struct {
		models.Report
		WorkflowID       uint       `gorm:"column:workflow_id"`
		WorkflowSchedule string     `gorm:"column:workflow_schedule"`
		JobStatus        string     `gorm:"column:job_status"`
		JobEndTime       *time.Time `gorm:"column:job_end_time"`
	}

	// Every report-bearing completed/partial Job is eligible. Failed and
	// cancelled Jobs do not represent a usable report result.
	query := s.db.Table("reports").
		Select(`reports.*, jobs.workflow_id AS workflow_id, workflows.schedule AS workflow_schedule, jobs.status AS job_status, jobs.end_time AS job_end_time`).
		Joins("JOIN jobs ON jobs.id = reports.job_id AND jobs.deleted_at IS NULL").
		Joins("LEFT JOIN workflows ON workflows.id = jobs.workflow_id AND workflows.deleted_at IS NULL").
		Where("jobs.status IN ?", homepageReportJobStatuses())

	// Completion clock: prefer job end_time, fall back to report.generated_at.
	// Normalize SQLite timestamps before comparing: stored values may carry a
	// local offset, while query bounds are UTC. Lexical comparison would put
	// reports across a day boundary in the wrong homepage bucket.
	completionExpr := "julianday(COALESCE(jobs.end_time, reports.generated_at))"
	if !from.IsZero() {
		query = query.Where(completionExpr+" >= julianday(?)", from.UTC())
	}
	if !to.IsZero() {
		query = query.Where(completionExpr+" < julianday(?)", to.UTC())
	}
	query = query.Order(completionExpr + " DESC").Order("reports.id DESC")

	out := make([]HomepageReport, 0)
	// Before the first report of the day, the initial page only needs the
	// latest visible day. Resolve its links in small batches, continuing past
	// empty reports and across batch boundaries in the same snapshot.
	batchSize := homepageReportQueryBatchSize
	if view == homepageReportInitial && limit > 0 {
		batchSize = 8
	}
	offset := 0
	for {
		batchQuery := query
		if limit > 0 {
			// Apply the history limit after homepage eligibility filtering. A
			// newer empty/deleted report must not consume a visible slot.
			batchQuery = batchQuery.Limit(batchSize).Offset(offset)
		}

		var rows []reportRow
		if err := batchQuery.Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			break
		}

		// Batch-resolve live episode IDs once for all rows (#93).
		candidateIDs := make([]uint, 0)
		for _, row := range rows {
			for _, item := range row.StructuredEpisodes.ValidEpisodes() {
				candidateIDs = append(candidateIDs, item.EpisodeID)
			}
		}
		jobs := make([]uint, len(rows))
		for i, row := range rows {
			jobs[i] = row.JobID
		}
		coverage, err := ReportCoverageByJob(s.db, jobs)
		if err != nil {
			return nil, err
		}
		liveLinks, err := s.liveEpisodeLinks(candidateIDs)
		if err != nil {
			return nil, err
		}

		for _, row := range rows {
			row.Report.ReportType = resolveHomepageReportType(row.Report, row.WorkflowSchedule)
			directoryOnly := view == homepageReportDirectory || (view == homepageReportInitial && len(out) > 0)
			report := s.toHomepageReportFiltered(row.Report, row.WorkflowID, row.JobEndTime, view == homepageReportHistory || directoryOnly, liveLinks)
			if report == nil {
				continue
			}
			if view == homepageReportInitial && from.IsZero() && len(out) > 0 &&
				report.CompletedAt.In(s.location).Format("2006-01-02") != out[0].CompletedAt.In(s.location).Format("2006-01-02") {
				return out, nil
			}
			if directoryOnly {
				report.Episodes = []HomepageReportEpisode{}
			}
			report.Coverage = coverage[row.JobID]
			out = append(out, *report)
			if limit > 0 && len(out) >= limit {
				return out[:limit], nil
			}
		}

		if limit == 0 || len(rows) < batchSize {
			break
		}
		offset += len(rows)
	}
	return out, nil
}

func homepageReportJobStatuses() []string {
	return []string{
		string(models.JobStatusCompleted),
		string(models.JobStatusPartial),
	}
}

func resolveHomepageReportType(report models.Report, schedule string) string {
	if strings.TrimSpace(schedule) != "" {
		return string(models.InferHomepageReportType(schedule))
	}
	if models.IsValidHomepageReportType(report.ReportType) {
		return report.ReportType
	}
	return string(models.HomepageReportTypeCustom)
}

func (s *HomepageReportService) liveEpisodeLinks(ids []uint) (map[uint]string, error) {
	result := make(map[uint]string)
	if len(ids) == 0 {
		return result, nil
	}
	// Deduplicate inputs.
	unique := make([]uint, 0, len(ids))
	seen := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return result, nil
	}
	// GORM soft-delete scope excludes deleted_at IS NOT NULL automatically.
	var existing []struct {
		ID   uint
		Link string
	}
	if err := s.db.Model(&models.Episode{}).
		Where("id IN ?", database.IDList(unique)).
		Select("id", "link").Find(&existing).Error; err != nil {
		return nil, err
	}
	for _, row := range existing {
		result[row.ID] = row.Link
	}
	return result, nil
}

func (s *HomepageReportService) toHomepageReport(
	report models.Report,
	workflowID uint,
	jobEndTime *time.Time,
	metadataOnly bool,
) *HomepageReport {
	liveLinks, err := s.liveEpisodeLinks(collectStructuredIDs(report.StructuredEpisodes))
	if err != nil {
		return nil
	}
	return s.toHomepageReportFiltered(report, workflowID, jobEndTime, metadataOnly, liveLinks)
}

func collectStructuredIDs(list models.ReportEpisodeList) []uint {
	out := make([]uint, 0, len(list))
	for _, item := range list.ValidEpisodes() {
		out = append(out, item.EpisodeID)
	}
	return out
}

func (s *HomepageReportService) toHomepageReportFiltered(
	report models.Report,
	workflowID uint,
	jobEndTime *time.Time,
	metadataOnly bool,
	liveLinks map[uint]string,
) *HomepageReport {
	valid := report.StructuredEpisodes.ValidEpisodes()
	if len(valid) == 0 {
		return nil
	}

	completedAt := report.GeneratedAt
	if jobEndTime != nil && !jobEndTime.IsZero() {
		completedAt = *jobEndTime
	}

	workflowName := report.WorkflowName
	if workflowName == "" {
		workflowName = report.Title
	}

	var formattedContexts map[reportContextKey]string
	if !metadataOnly {
		formattedContexts = reportContextsFromMarkdown(report.Content)
	}
	episodes := make([]HomepageReportEpisode, 0, len(valid))
	for _, item := range valid {
		currentLink, ok := liveLinks[item.EpisodeID]
		if !ok {
			// Missing or soft-deleted library episodes never surface on homepage (#93).
			continue
		}
		link := item.Link
		if strings.TrimSpace(link) == "" {
			link = currentLink
		}
		order := item.Order
		if order <= 0 {
			order = len(episodes) + 1
		}
		contextText := strings.TrimSpace(item.Context)
		if contextText == "" {
			// Legacy rows stored Show Notes under Excerpt; keep as context only.
			contextText = strings.TrimSpace(item.Excerpt)
		}
		if formatted := formattedContexts[reportContextKey{item.EpisodeTitle, contextText}]; formatted != "" {
			contextText = formatted
		}
		recommendation := strings.TrimSpace(item.Recommendation)
		episodes = append(episodes, HomepageReportEpisode{
			EpisodeID:       item.EpisodeID,
			Order:           order,
			PodcastID:       item.PodcastID,
			PodcastTitle:    item.PodcastTitle,
			PodcastCoverURL: item.PodcastCoverURL,
			EpisodeTitle:    item.EpisodeTitle,
			EpisodeNo:       item.EpisodeNo,
			Duration:        item.Duration,
			PublishedDate:   item.PublishedDate,
			ImageURL:        item.ImageURL,
			// Preserve rejected non-empty candidates for the shared frontend
			// planner; this API value is data, never a server-approved action.
			Link:           link,
			Recommendation: recommendation,
			Context:        contextText,
			// Do not re-export legacy excerpt as recommendation; omit unless empty context needs alias.
			Excerpt:       "",
			DecisionState: models.TriageStatePending,
		})
	}
	if len(episodes) == 0 {
		// A report with no live, interactive episode cannot be consumed on the homepage.
		return nil
	}
	content := report.Content
	summary := report.Summary
	if metadataOnly {
		content = ""
		// Keep a short summary for list cards if present; strip huge bodies.
		if len(summary) > 240 {
			runes := []rune(summary)
			if len(runes) > 240 {
				summary = string(runes[:240]) + "…"
			}
		}
	}

	return &HomepageReport{
		ID:           report.ID,
		JobID:        report.JobID,
		WorkflowID:   workflowID,
		WorkflowName: workflowName,
		ReportType:   report.ReportType,
		Title:        report.Title,
		Theme:        homepageReportTheme(report, episodes, workflowName),
		Content:      content,
		Summary:      summary,
		CompletedAt:  completedAt,
		GeneratedAt:  report.GeneratedAt,
		EpisodeCount: len(episodes),
		Episodes:     episodes,
		ReportStats:  report.BuildReportStats(),
		MetadataOnly: metadataOnly,
	}
}

type reportContextKey struct {
	title   string
	context string
}

var reportEpisodeHeading = regexp.MustCompile(`(?m)^(?:### 节目名称：|#### 单集名称：)([^\n]*)$`)

// Older reports flattened the context field but kept the original lines in the
// same snapshot's Markdown. Match the saved excerpt before restoring its breaks.
func reportContextsFromMarkdown(markdown string) map[reportContextKey]string {
	_, details, found := strings.Cut(markdown, "\n## 📝 单集详情\n")
	if !found {
		return nil
	}
	contexts := make(map[reportContextKey]string)
	headings := reportEpisodeHeading.FindAllStringSubmatchIndex(details, -1)
	for i, heading := range headings {
		if !strings.HasPrefix(details[heading[0]:heading[2]], "#### ") {
			continue
		}
		end := len(details)
		if i+1 < len(headings) {
			end = headings[i+1][0]
		}
		_, notes, found := strings.Cut(details[heading[1]:end], "\n\n**节目详情**:\n\n")
		if !found {
			continue
		}
		notes = strings.TrimSuffix(strings.TrimSpace(notes), "\n\n---")
		key := reportContextKey{details[heading[2]:heading[3]], models.LegacyReportEpisodeContext(notes)}
		formatted := models.ReportEpisodeContext(notes)
		if previous, exists := contexts[key]; exists && previous != formatted {
			// Same title and compacted text with different formatting is ambiguous.
			contexts[key] = ""
			continue
		}
		contexts[key] = formatted
	}
	return contexts
}

const maxHomepageReportThemeRunes = 64

func homepageReportTheme(
	report models.Report,
	episodes []HomepageReportEpisode,
	workflowName string,
) string {
	for _, line := range strings.Split(report.LLMSummary, "\n") {
		theme := strings.TrimSpace(strings.TrimLeft(line, "#> \t"))
		if strings.HasPrefix(theme, "- ") || strings.HasPrefix(theme, "* ") {
			theme = strings.TrimSpace(theme[2:])
		}
		if theme != "" {
			return truncateHomepageReportTheme(theme)
		}
	}

	if len(episodes) > 0 {
		theme := strings.TrimSpace(episodes[0].EpisodeTitle)
		if theme != "" {
			if len(episodes) > 1 {
				theme += " 等精选"
			}
			return truncateHomepageReportTheme(theme)
		}
	}

	title := strings.TrimSpace(report.Title)
	if title != "" && title != workflowName &&
		!strings.HasPrefix(title, workflowName+" - ") {
		return truncateHomepageReportTheme(title)
	}
	return workflowName
}

func truncateHomepageReportTheme(theme string) string {
	runes := []rune(strings.TrimSpace(theme))
	if len(runes) <= maxHomepageReportThemeRunes {
		return string(runes)
	}
	return string(runes[:maxHomepageReportThemeRunes]) + "…"
}

// AttachDecisions fills triage state for all episodes across reports.
func AttachHomepageReportDecisions(
	reports []HomepageReport,
	decisions map[uint]models.EpisodeTriageDecision,
) {
	if len(reports) == 0 || len(decisions) == 0 {
		return
	}
	for i := range reports {
		for j := range reports[i].Episodes {
			episodeID := reports[i].Episodes[j].EpisodeID
			if decision, ok := decisions[episodeID]; ok {
				reports[i].Episodes[j].DecisionState = decision.State
				decidedAt := decision.DecidedAt
				reports[i].Episodes[j].DecisionUpdatedAt = &decidedAt
				reports[i].Episodes[j].QueueState = decision.QueueState
				reports[i].Episodes[j].DismissedAt = decision.DismissedAt
				reports[i].Episodes[j].QueueUpdatedAt = decision.QueueUpdatedAt
				reports[i].Episodes[j].InProgressAt = decision.InProgressAt
				reports[i].Episodes[j].ReadAt = decision.ReadAt
			}
		}
	}
}

// CollectHomepageEpisodeIDs gathers unique episode IDs across reports.
func CollectHomepageEpisodeIDs(reports ...[]HomepageReport) []uint {
	seen := make(map[uint]struct{})
	var ids []uint
	for _, group := range reports {
		for _, report := range group {
			for _, episode := range report.Episodes {
				if episode.EpisodeID == 0 {
					continue
				}
				if _, ok := seen[episode.EpisodeID]; ok {
					continue
				}
				seen[episode.EpisodeID] = struct{}{}
				ids = append(ids, episode.EpisodeID)
			}
		}
	}
	return ids
}
