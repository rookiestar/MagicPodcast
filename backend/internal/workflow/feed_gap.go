package workflow

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"magicpodcast/internal/models"
	syncsvc "magicpodcast/internal/sync"
)

func registerReportGaps(tx *gorm.DB, job *models.Job, report *models.Report) error {
	var rows []models.JobExecution
	partial := tx.Model(&models.FeedGap{}).Select("podcast_id").Where("job_id=? AND report_id=0", job.ID)
	if err := tx.Where("job_id=? AND (status=? OR podcast_id IN (?)) AND podcast_id IS NOT NULL", job.ID, models.ExecutionStatusFailed, partial).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if err := syncsvc.RegisterReportGap(tx, job, report, row); err != nil {
			return err
		}
	}
	return nil
}

func gapIdentity(key string) (uint, uint, bool) {
	var id, job uint
	n, err := fmt.Sscanf(key, "podcast:%d/job:%d", &id, &job)
	return id, job, err == nil && n == 2 && id != 0 && job != 0 && fmt.Sprintf("podcast:%d/job:%d", id, job) == key
}

// Admission and report inclusion are independent. A successful fetch may
// have returned only the newest few episodes.
func EvaluateGap(db *gorm.DB, row *models.FeedGap, now time.Time) error {
	if !row.Until.IsZero() && row.Until.After(now) {
		row.State, row.Evidence = models.GapUnknown, "原报告窗口尚未结束"
		return nil
	}
	if row.RecoveredAt != nil && row.RecoveredAt.Before(row.Until) {
		row.State, row.Evidence = models.GapManual, "复查早于原期截止时间，需核对覆盖范围"
		return nil
	}
	var p models.Podcast
	if err := db.Where("id=?", row.PodcastID).Limit(1).Find(&p).Error; err != nil {
		return err
	}
	if row.Identity == "" || !p.IsSubscribed || syncsvc.FeedBinding(&p) != row.Identity {
		row.State, row.Evidence = models.GapManual, "订阅身份待核实"
		return nil
	}
	if row.ReportID == 0 || row.From.IsZero() || !row.Until.After(row.From) {
		row.State, row.Evidence = models.GapUnknown, "缺少原报告区间"
		return nil
	}
	var original models.Report
	if err := db.Select("reports.id,reports.time_range_start,reports.time_range_end").Joins("JOIN jobs j ON j.id=reports.job_id AND j.deleted_at IS NULL").Where("reports.id=? AND reports.job_id=? AND j.workflow_id=? AND j.triggered_by IN ?", row.ReportID, row.JobID, row.WorkflowID, []string{"cron", "cron-catchup"}).Limit(1).Find(&original).Error; err != nil {
		return err
	}
	if original.ID == 0 || !original.TimeRangeStart.Equal(row.From) || !original.TimeRangeEnd.Equal(row.Until) {
		row.State, row.Evidence = models.GapManual, "原报告范围已变化"
		return nil
	}
	if row.RecoveredAt == nil {
		row.Evidence, _, _ = strings.Cut(row.Evidence, "；已查到正式收录记录")
		var success models.JobExecution
		if err := db.Model(&models.JobExecution{}).Select("job_executions.id").Joins("JOIN jobs j ON j.id=job_executions.job_id AND j.deleted_at IS NULL").Where("j.workflow_id=? AND j.id>? AND job_executions.podcast_id=? AND job_executions.status=? AND job_executions.podcast_feed_url=?", row.WorkflowID, row.JobID, row.PodcastID, models.ExecutionStatusSuccess, p.FeedURL).Order("j.id DESC").Limit(1).Find(&success).Error; err != nil {
			return err
		}
		if success.ID > 0 {
			if row.DueAt == nil && row.State != models.GapManual {
				row.State = models.GapUnknown
			}
			row.Evidence = "后续已抓取成功，原报告区间仍待核实"
			if row.State == models.GapManual {
				row.Evidence += "，请核对原报告和未覆盖的单集"
			}
		}
	}
	row.Pending, row.IncludedReportID = 0, 0
	selection, err := evaluateGapSelection(db, row)
	if err != nil {
		return err
	}
	if row.RecoveredAt == nil && selection.disputed == 0 {
		if row.Attempts >= 3 && row.DueAt == nil {
			row.State = models.GapManual
		}
		if row.IncludedReportID > 0 {
			row.Evidence += fmt.Sprintf("；已查到正式收录记录 #%d，完整性仍待核实", row.IncludedReportID)
		}
		return nil
	}
	switch {
	case selection.disputed > 0:
		row.State, row.Evidence = models.GapManual, fmt.Sprintf("有 %d 集的收录记录与正式报告不符，请核对任务和正文", selection.disputed)
	case selection.total == 0:
		row.State, row.Evidence = models.GapCovered, "已核实原区间没有符合条件的新集"
	case row.Pending == 0:
		row.State, row.Evidence = models.GapIncluded, "原区间应收单集均已正式收录"
	case row.Selection == nil:
		// Without the original filters, unmatched rows are candidates, not confirmed omissions.
		row.State, row.Evidence = models.GapManual, fmt.Sprintf("缺少原筛选条件，%d 集未查到正式收录，请核对是否符合原规则", row.Pending)
	default:
		row.State, row.Evidence = models.GapAwaitReport, fmt.Sprintf("已有 %d 集入库，等待正式收录", row.Pending)
		if selection.expired > 0 {
			row.State = models.GapManual
			row.Evidence = fmt.Sprintf("待收录 %d 集，其中 %d 集已超出晚到自动选集范围，请核对原任务", row.Pending, selection.expired)
		}
	}
	if selection.excluded > 0 {
		row.Evidence += fmt.Sprintf("；原规则排除 %d 集", selection.excluded)
	}
	return nil
}

// Compare against the schedule that actually ran. A catch-up report
// can be published last even though it covers an earlier window.
func latestGapWindowStart(db *gorm.DB, workflowID uint) (time.Time, error) {
	var latest models.Report
	err := db.Select("reports.time_range_start,reports.time_range_end").
		Joins("JOIN jobs j ON j.id=reports.job_id AND j.deleted_at IS NULL").
		Where("j.workflow_id=? AND j.triggered_by IN ?", workflowID, []string{"cron", "cron-catchup"}).
		Order("julianday(reports.time_range_end) DESC, reports.id DESC").Limit(1).Find(&latest).Error
	if err != nil || latest.TimeRangeStart.IsZero() || !latest.TimeRangeEnd.After(latest.TimeRangeStart) {
		return time.Time{}, err
	}
	// AddDate windows can be one hour shorter or longer across DST.
	days := int((latest.TimeRangeEnd.Sub(latest.TimeRangeStart) + 12*time.Hour) / (24 * time.Hour))
	return latest.TimeRangeStart.AddDate(0, 0, days-ScheduledFetchLookbackDays(days)), nil
}

type gapSelectionStats struct {
	total, excluded, expired, disputed int
}

// The gap belongs to one podcast. Follow report ordering and exclude earlier
// claims before applying its limit. A later report can satisfy a selected slot
// but must not make another, lower-ranked episode eligible for the same slot.
func evaluateGapSelection(db *gorm.DB, row *models.FeedGap) (gapSelectionStats, error) {
	var stats gapSelectionStats
	windowStart := row.From
	if row.RecoveredAt != nil && row.Selection != nil {
		latest, err := latestGapWindowStart(db, row.WorkflowID)
		if err != nil {
			return stats, err
		}
		if latest.After(windowStart) {
			windowStart = latest
		}
	}
	var rules models.RulesConfig
	if row.Selection != nil {
		rules = *row.Selection
	}
	needText := rules.Keywords != "" || rules.ExcludeWords != ""
	rows, err := db.Table("episodes AS e").
		Select(`e.id, CASE WHEN ? THEN COALESCE(e.title,'') ELSE '' END,
			CASE WHEN ? THEN COALESCE(e.show_notes,'') ELSE '' END,
			COALESCE(e.duration,0), i.report_id, COALESCE(i.job_id, 0),
   julianday(COALESCE(e.updated_date,e.published_date)) < julianday(?)`, needText, needText, windowStart).
		Joins("LEFT JOIN report_episode_inclusions i ON i.episode_id=e.id AND i.workflow_id=? AND i.deleted_at IS NULL", row.WorkflowID).
		Where("e.podcast_id=? AND +e.deleted_at IS NULL AND e.collection_only=0 AND COALESCE(e.history_import,0)=0", row.PodcastID).
		Where("julianday(COALESCE(e.updated_date,e.published_date)) BETWEEN julianday(?) AND julianday(?)", row.From, row.Until).
		Order("julianday(COALESCE(e.updated_date,e.published_date)) DESC, e.id DESC").Rows()
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	claims := make(map[uint][]gapClaim)
	selected := 0
	for rows.Next() {
		var ep models.Episode
		var reportID *uint
		var jobID uint
		var expired bool
		if err := rows.Scan(&ep.ID, &ep.Title, &ep.ShowNotes, &ep.Duration, &reportID, &jobID, &expired); err != nil {
			return stats, err
		}
		// Report and official claims are saved in one transaction. Job IDs
		// order starts, not publication, when runs finish out of order.
		if reportID != nil && *reportID < row.ReportID {
			claims[*reportID] = append(claims[*reportID], gapClaim{jobID: jobID, episodeID: ep.ID})
			stats.total++
			continue
		}
		if (rules.MaxResults > 0 && selected >= rules.MaxResults) || !rules.MatchesEpisode(ep.Title, ep.ShowNotes, ep.Duration) {
			stats.excluded++
			continue
		}
		selected++
		stats.total++
		if reportID == nil {
			row.Pending++
			if expired {
				stats.expired++
			}
		} else {
			claims[*reportID] = append(claims[*reportID], gapClaim{jobID: jobID, episodeID: ep.ID})
		}
	}
	if err := rows.Err(); err != nil {
		return stats, err
	}
	if err := rows.Close(); err != nil {
		return stats, err
	}
	if len(claims) > 0 {
		disputed, err := verifyGapClaims(db, row, claims)
		if err != nil {
			return stats, err
		}
		stats.disputed = disputed
		row.Pending += disputed
	}
	return stats, nil
}

func GapComplete(row models.FeedGap) bool {
	return row.State == models.GapIncluded || row.State == models.GapCovered
}

type gapClaim struct{ jobID, episodeID uint }

// Decode only the publication snapshot. A later rename of the live episode
// must not invalidate a report that still shows the original title.
type gapReportItem struct {
	EpisodeID    uint   `json:"episode_id"`
	PodcastID    uint   `json:"podcast_id"`
	PodcastTitle string `json:"podcast_title"`
	EpisodeTitle string `json:"episode_title"`
}

type gapHeading struct{ show, episode string }

// Compare the two saved views of a report, never the current feed. Distinct
// shows can publish the same recording with an identical title and link.
// A single heading cannot prove two IDs. Older reports can reorder shows.
func verifiedGapHeadings(body string, entries []gapReportItem) map[gapHeading]bool {
	const marker = "\n## 📝 单集详情\n"
	_, details, found := strings.Cut(body, marker)
	if !found || strings.Contains(details, marker) {
		return nil
	}
	counts := make(map[gapHeading]int, len(entries))
	// The generator puts a show after the section break and each episode
	// after the show count or the preceding episode separator. A free-standing
	// heading in show notes is not an additional publication.
	var show, previous string
	// Titles are written verbatim. Read the whole heading paragraph so a line
	// break inside a feed title is not confused with the end of its heading.
	for block := range strings.SplitSeq(details, "\n\n") {
		block = strings.TrimLeft(block, "\n")
		if block == "" {
			continue
		}
		afterBreak := previous == "---"
		if name, ok := strings.CutPrefix(block, "### 节目名称："); ok && (previous == "" || afterBreak) {
			show = name
		} else if title, ok := strings.CutPrefix(block, "#### 单集名称："); ok && show != "" && (afterBreak || strings.HasPrefix(previous, "**单集数量**: ")) {
			counts[gapHeading{show, title}]++
		}
		previous = block
	}
	verified := make(map[gapHeading]bool, len(entries))
	for _, item := range entries {
		key := gapHeading{item.PodcastTitle, item.EpisodeTitle}
		// A repeated show/title pair cannot distinguish which ID is visible.
		verified[key] = counts[key] == 1
		delete(counts, key)
	}
	return verified
}

// A committed inclusion reserves the slot even if the report is disputed.
// Group by report so a long issue is decoded once, after closing the selection
// cursor on the shared SQLite connection. Never rewrite or release claims here.
func verifyGapClaims(db *gorm.DB, gap *models.FeedGap, claims map[uint][]gapClaim) (int, error) {
	ids := make([]uint, 0, len(claims))
	pending := 0
	for id, group := range claims {
		ids = append(ids, id)
		pending += len(group)
	}
	rows, err := db.Table("reports r").Select("r.id,r.job_id,r.content,r.structured_episodes").
		Joins("JOIN jobs j ON j.id=r.job_id AND j.deleted_at IS NULL").
		Where("r.id IN ? AND r.deleted_at IS NULL AND j.workflow_id=?", ids, gap.WorkflowID).
		Where("j.status IN ?", []models.JobStatus{models.JobStatusCompleted, models.JobStatusPartial}).
		Where("j.triggered_by IN ?", []string{"cron", "cron-catchup", "compensation"}).Rows()
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var rid, jid uint
		var body string
		var raw []byte
		if err := rows.Scan(&rid, &jid, &body, &raw); err != nil {
			return 0, err
		}
		var entries []gapReportItem
		if json.Unmarshal(raw, &entries) != nil {
			continue
		}
		headings := verifiedGapHeadings(body, entries)
		if len(headings) == 0 {
			continue
		}
		indexed := make(map[uint]gapReportItem, len(entries))
		for _, entry := range entries {
			if _, seen := indexed[entry.EpisodeID]; seen {
				indexed[entry.EpisodeID] = gapReportItem{}
				continue
			}
			indexed[entry.EpisodeID] = entry
		}
		for _, claim := range claims[rid] {
			item := indexed[claim.episodeID]
			if claim.jobID == 0 || jid != claim.jobID || item.PodcastID != gap.PodcastID ||
				item.EpisodeID != claim.episodeID || strings.TrimSpace(item.EpisodeTitle) == "" {
				continue
			}
			if !headings[gapHeading{item.PodcastTitle, item.EpisodeTitle}] {
				continue
			}

			pending--
			if rid > gap.IncludedReportID {
				gap.IncludedReportID = rid
			}
		}
	}
	return pending, rows.Err()
}
