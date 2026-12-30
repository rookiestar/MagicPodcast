package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

// Only the owner of an unchanged, officially published report may append.
// Legacy reports without a publication seal can still be previewed.
var ErrReportReview = errors.New("原报告或选集依据有冲突，请人工核对")

type RevisionPreview struct {
	ReportID uint                `json:"report_id"`
	Version  int                 `json:"version"`
	Add      []uint              `json:"add"`
	Gaps     []models.FeedGap    `json:"-"`
	Entries  map[uint][]GapEntry `json:"entries"`
	Review   string              `json:"review,omitempty"`
	original models.Report
	job      models.Job
}

func reportFingerprint(r models.Report) string {
	// Attempt locks, API associations and timestamps are not editorial content.
	r.Job = models.Job{}
	r.LLMAttemptStartedAt, r.LLMAttemptInstance = nil, ""
	r.UpdatedAt = time.Time{}
	data, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func sealOriginalReport(tx *gorm.DB, report *models.Report) error {
	var saved models.Report
	if err := tx.First(&saved, report.ID).Error; err != nil {
		return err
	}
	return tx.Create(&models.ReportRevision{ReportID: report.ID, Version: 1, Kind: "initial", Fingerprint: reportFingerprint(saved)}).Error
}

func revisionHead(db *gorm.DB, id uint) (models.ReportRevision, error) {
	var head models.ReportRevision
	err := db.Omit("previous").Where("report_id=?", id).Order("version DESC").Limit(1).Find(&head).Error
	return head, err
}

func PreviewReportRevision(db *gorm.DB, id uint, now time.Time) (*RevisionPreview, error) {
	return previewRevision(db, id, now, false)
}

// Historical corrections require an explicit decision on a particular
// report, rule record and episode list. The scheduler never takes this path.
type HistoricalPlan struct {
	ReportID uint   `json:"report_id"`
	Original []uint `json:"original"`
	Add      []uint `json:"add"`
	Digest   string `json:"digest"`
}

func PreviewHistoricalRevision(db *gorm.DB, id uint, now time.Time) (HistoricalPlan, error) {
	v, err := previewRevision(db, id, now, true)
	if err != nil {
		return HistoricalPlan{}, err
	}
	return historicalPlan(db, v)
}

func historicalPlan(db *gorm.DB, v *RevisionPreview) (HistoricalPlan, error) {
	if v.Review != "" || v.Version != 0 || v.job.Selection != nil || len(v.Add) == 0 {
		return HistoricalPlan{}, ErrReportReview
	}
	base := storedReportEpisodeIDs(&v.original)
	data, err := NewReportGenerator(db, nil).revisionData(&v.job, append(slices.Clone(base), v.Add...))
	if err != nil {
		return HistoricalPlan{}, err
	}
	for i := range v.Gaps {
		v.Gaps[i].CheckedAt = nil
		v.Gaps[i].DueAt = nil
	}
	payload, err := json.Marshal([]any{reportFingerprint(v.original), v.job.WorkflowID, v.job.TriggeredBy, v.Gaps, data})
	if err != nil {
		return HistoricalPlan{}, err
	}
	return HistoricalPlan{ReportID: v.ReportID, Original: base, Add: v.Add, Digest: fmt.Sprintf("%x", sha256.Sum256(payload))}, nil
}

func previewRevision(db *gorm.DB, id uint, now time.Time, historical bool) (*RevisionPreview, error) {
	v := &RevisionPreview{ReportID: id, Entries: make(map[uint][]GapEntry)}
	if err := db.First(&v.original, id).Error; err != nil {
		return nil, err
	}
	if err := db.First(&v.job, v.original.JobID).Error; err != nil {
		return nil, err
	}
	if !models.OfficialReportTrigger(v.job.TriggeredBy) || (v.job.Status != models.JobStatusCompleted && v.job.Status != models.JobStatusPartial && !(v.job.Status == models.JobStatusFailed && v.original.MatchedCount == 0)) {
		return nil, ErrReportReview
	}
	head, err := revisionHead(db, id)
	if err != nil {
		return nil, err
	}
	v.Version = head.Version
	switch {
	case head.SummaryState == "pending":
		v.Review = "摘要正在排队，请稍后复核"
	case head.SummaryState == "review":
		v.Review = "摘要生成前发现内容冲突，需人工核对"
	case head.SummaryState == "uncertain":
		v.Review = "摘要请求结果待核实，需先确认上轮结果"
	case head.Kind == "rollback":
		v.Review = "已回退，自动补入暂停"
	case (head.Version == 0 || v.job.Selection == nil) && !historical:
		v.Review = "缺少首次发布记录，仅供逐集核对"
	case head.Version > 0 && (head.Fingerprint == "" || head.Fingerprint != reportFingerprint(v.original)):
		v.Review = "已发布正文或清单有其他修改，请核实"
	case v.original.LLMAttemptStartedAt != nil || v.original.LLMAttemptInstance != "":
		v.Review = "上一次摘要结果待核实"
	}
	if err := db.Where("report_id=? AND job_id=?", id, v.job.ID).Order("podcast_id").Find(&v.Gaps).Error; err != nil {
		return nil, err
	}
	originalIDs := storedReportEpisodeIDs(&v.original)
	var owned int64
	if err := db.Model(&models.ReportEpisodeInclusion{}).Where("workflow_id=? AND report_id=? AND job_id=? AND episode_id IN ?", v.job.WorkflowID, id, v.job.ID, database.IDList(originalIDs)).Count(&owned).Error; err != nil {
		return nil, err
	}
	if int(owned) != len(v.original.StructuredEpisodes) {
		v.Review = "原清单与正式收录不一致，请核实移除记录"
	}
	for i := range v.Gaps {
		gap := &v.Gaps[i]
		items, err := GapDetails(db, gap, now)
		if err != nil {
			return nil, err
		}
		v.Entries[gap.PodcastID] = items
		if gap.WorkflowID != v.job.WorkflowID || gap.RecoveredAt == nil || gap.Selection == nil || gap.State != models.GapAwaitReport && gap.State != models.GapManual {
			continue
		}
		var ids []uint
		conflict := false
		for _, it := range items {
			if it.Candidate {
				ids = append(ids, it.EpisodeID)
			}
			if it.Disputed {
				conflict = true
			}
		}
		if conflict {
			v.Review = "正式收录证据与可读内容不一致，需核实"
		}
		if conflict || len(ids) == 0 {
			continue
		}
		if gap.Selection.MaxResults > 0 {
			count := 0
			for _, ep := range v.original.StructuredEpisodes {
				if ep.PodcastID == gap.PodcastID {
					count++
				}
			}
			if count+len(ids) > gap.Selection.MaxResults {
				gap.State, gap.Evidence = models.GapManual, "补入会超过原期上限或移除已有条目，需人工核实"
				v.Review = gap.Evidence
				continue
			}
		}
		v.Add = append(v.Add, ids...)
	}
	if v.Review != "" {
		v.Add = nil
		for i := range v.Gaps {
			if v.Gaps[i].Pending > 0 {
				v.Gaps[i].State, v.Gaps[i].Evidence = models.GapManual, v.Review
			}
		}
	}
	return v, nil
}

// Keep the original editorial snapshot. Read live rows for the new IDs only
// after the gap evaluator has applied each show's original rules and claims.
func (rg *ReportGenerator) revisionData(job *models.Job, ids []uint) ([]EpisodeReportData, error) {
	var executions []models.JobExecution
	if err := rg.db.Where("job_id=?", job.ID).Find(&executions).Error; err != nil {
		return nil, err
	}
	byShow := make(map[uint]models.JobExecution)
	for _, e := range executions {
		if e.PodcastID != nil {
			byShow[*e.PodcastID] = e
		}
	}
	var episodes []models.Episode
	if err := rg.db.Where("id IN ?", database.IDList(ids)).Order("podcast_id," + episodeOrder).Find(&episodes).Error; err != nil {
		return nil, err
	}
	if len(episodes) != len(ids) {
		return nil, ErrReportReview
	}
	grouped := map[uint][]models.Episode{}
	for _, e := range episodes {
		if _, ok := byShow[e.PodcastID]; !ok {
			return nil, ErrReportReview
		}
		grouped[e.PodcastID] = append(grouped[e.PodcastID], e)
	}
	return rg.renderEpisodeGroups(byShow, grouped)
}

func (rg *ReportGenerator) prepareRevision(v *RevisionPreview) (models.Report, []EpisodeReportData, error) {
	r := v.original
	originalIDs := storedReportEpisodeIDs(&r)
	if r.MatchedCount != len(originalIDs) || r.EpisodesCount != len(originalIDs) {
		return r, nil, ErrReportReview
	}
	ids := append(originalIDs, v.Add...)
	data, err := rg.revisionData(&v.job, ids)
	if err != nil {
		return r, nil, err
	}
	items := rg.buildStructuredEpisodes(data)
	if len(items) != len(ids) {
		return r, nil, ErrReportReview
	}
	old := map[uint]models.ReportEpisode{}
	for _, entry := range r.StructuredEpisodes {
		old[entry.EpisodeID] = entry
	}
	for i, item := range items {
		if prior, exists := old[item.EpisodeID]; exists {
			if prior.PodcastID != item.PodcastID || prior.EpisodeTitle != item.EpisodeTitle || prior.PodcastTitle != item.PodcastTitle || prior.Link != item.Link || prior.Context != item.Context {
				return r, nil, ErrReportReview
			}
			prior.Order = item.Order
			items[i] = prior
			delete(old, item.EpisodeID)
		}
	}
	if len(old) > 0 {
		return r, nil, ErrReportReview
	}
	r.StructuredEpisodes = items
	r.MatchedCount, r.EpisodesCount, r.PodcastsCount = len(items), len(items), len(data)
	// The original execution retains its failure counts. Current coverage is
	// displayed separately and may change even without a new publication.
	originalRun := v.job
	originalRun.Selection = nil
	r.Content = rg.generateMarkdown(&originalRun, data, r.TimeRangeStart, r.TimeRangeEnd, r.TimeRangeMode, r.WorkflowName, 0, "", rg.feedCoverage(&v.job))
	r.Summary = rg.generateSummary(&v.job, data)
	r.FileSize = len(r.Content)
	r.LLMSummary, r.LLMModelUsed, r.LLMErrorKind, r.LLMCoverageLimited = "", "", "", ""
	r.LLMSummaryTotal, r.LLMSummaryCovered, r.LLMTokensUsed, r.LLMAttemptTokens, r.LLMAttempts = 0, 0, 0, 0, 0
	r.LLMError = models.LLMErrorDisabled
	return r, data, nil
}

type reportBackup struct {
	Report models.Report
	Status models.JobStatus
}

func saveReportVersion(tx *gorm.DB, job *models.Job, draft *models.Report, version int, kind string, added int, before []byte, summary string, data []EpisodeReportData) error {
	if err := persistEpisodeInclusions(tx, job.WorkflowID, draft, job.TriggeredBy); err != nil {
		return err
	}
	if err := saveMatchedCounts(tx, job.ID, data); err != nil {
		return err
	}
	op := tx.Model(draft).Select("Content", "Summary", "StructuredEpisodes", "FileSize", "EpisodesCount", "MatchedCount", "PodcastsCount", "LLMSummary", "LLMModelUsed", "LLMTokensUsed", "LLMError", "LLMErrorKind", "LLMSummaryTotal", "LLMSummaryCovered", "LLMCoverageLimited", "LLMAttempts", "LLMAttemptTokens", "LLMAttemptStartedAt", "LLMAttemptInstance", "UpdatedAt").Updates(draft)
	if op.Error != nil {
		return op.Error
	}
	if op.RowsAffected != 1 {
		return ErrReportReview
	}
	if err := tx.Model(job).Updates(map[string]any{"episodes_matched": draft.MatchedCount, "status": job.Status}).Error; err != nil {
		return err
	}
	var saved models.Report
	if err := tx.First(&saved, draft.ID).Error; err != nil {
		return err
	}
	return tx.Create(&models.ReportRevision{ReportID: draft.ID, Version: version, Kind: kind, Added: added, Fingerprint: reportFingerprint(saved), Previous: before, SummaryState: summary}).Error
}

func refreshPublishedGaps(tx *gorm.DB, reportID uint, now time.Time) error {
	var rows []models.FeedGap
	if err := tx.Where("report_id=? AND recovered_at IS NOT NULL", reportID).Find(&rows).Error; err != nil {
		return err
	}
	for _, g := range rows {
		wasComplete := GapComplete(g)
		if err := EvaluateGap(tx, &g, now); err != nil {
			return err
		}
		if wasComplete && !GapComplete(g) && tx.Migrator().HasTable(&models.WorkflowPatrolFinding{}) {
			key := fmt.Sprintf("podcast:%d/job:%d", g.PodcastID, g.JobID)
			if err := tx.Model(&models.WorkflowPatrolFinding{}).Where("workflow_id=? AND object_key=? AND kind IN ? AND status=?", g.WorkflowID, key, []string{models.PatrolKindFeedFailed, models.PatrolKindWindowShortfall}, models.PatrolStatusArchived).Updates(map[string]any{"status": models.PatrolStatusOpen, "resolved_at": nil, "last_action": "报告已回退，需重新核对收录"}).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&g).Updates(map[string]any{"state": g.State, "pending": g.Pending, "evidence": g.Evidence, "included_report_id": g.IncludedReportID, "checked_at": now}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (rg *ReportGenerator) PublishRevision(ctx context.Context, id uint) (int, error) {
	return rg.publishRevision(ctx, id, nil)
}

func (rg *ReportGenerator) PublishReviewedHistory(ctx context.Context, plan HistoricalPlan) (int, error) {
	if plan.ReportID == 0 || plan.Digest == "" || len(plan.Add) == 0 {
		return 0, ErrReportReview
	}
	return rg.publishRevision(ctx, plan.ReportID, &plan)
}

func (rg *ReportGenerator) publishRevision(ctx context.Context, id uint, approved *HistoricalPlan) (int, error) {
	if os.Getenv("MAGICPODCAST_PAUSE_REPORT_REVISIONS") == "1" {
		return 0, nil
	}
	db := rg.db.WithContext(ctx)
	now := time.Now().UTC()
	v, err := previewRevision(db, id, now, approved != nil)
	if err != nil {
		return 0, err
	}

	if approved != nil && v.Version == 2 && len(v.Add) == 0 {
		var publication models.ReportRevision
		if err := db.Select("kind,fingerprint").Where("report_id=? AND version=2", id).Take(&publication).Error; err != nil {
			return 0, err
		}
		if publication.Kind != "append" || publication.Fingerprint != reportFingerprint(v.original) {
			return 0, ErrReportReview
		}
		actual := storedReportEpisodeIDs(&v.original)
		expected := append(slices.Clone(approved.Original), approved.Add...)
		slices.Sort(actual)
		slices.Sort(expected)
		if !slices.Equal(actual, expected) {
			return 0, ErrReportReview
		}
		return 0, nil
	}
	if v.Review != "" {
		return 0, fmt.Errorf("%w: %s", ErrReportReview, v.Review)
	}
	if approved != nil {
		proof, err := historicalPlan(db, v)
		if err != nil {
			return 0, err
		}
		if !reflect.DeepEqual(*approved, proof) {
			return 0, ErrReportReview
		}
	}
	if len(v.Add) == 0 {
		return 0, db.Transaction(func(tx *gorm.DB) error { return refreshPublishedGaps(tx, id, now) })
	}
	draft, data, err := rg.prepareRevision(v)
	if err != nil {
		return 0, err
	}
	var w models.Workflow
	if err := db.First(&w, v.job.WorkflowID).Error; err != nil {
		return 0, err
	}
	summary := "disabled"
	enabledOriginally := v.original.LLMError != models.LLMErrorDisabled
	if v.job.Selection != nil {
		enabledOriginally = v.job.Selection.Rules.LLMEnabled
	}
	if w.RulesConfig.LLMEnabled && enabledOriginally {
		summary = "pending"
		draft.LLMError = "新增单集已可读，摘要待更新"
	}
	before, err := json.Marshal(reportBackup{Report: v.original, Status: v.job.Status})
	if err != nil {
		return 0, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		latest, err := previewRevision(tx, id, now, approved != nil)
		if err != nil {
			return err
		}
		if latest.Version != v.Version || latest.Review != "" || !slices.Equal(latest.Add, v.Add) || !latest.original.UpdatedAt.Equal(v.original.UpdatedAt) {
			return ErrReportReview
		}
		if os.Getenv("MAGICPODCAST_PAUSE_REPORT_REVISIONS") == "1" {
			return ErrReportReview
		}
		// Re-evaluate the immutable plan on the rows about to be published.
		// A same-ID title change can otherwise slip through the ID comparison.
		current, err := NewReportGenerator(tx, nil).revisionData(&latest.job, append(storedReportEpisodeIDs(&latest.original), latest.Add...))
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, data) {
			return ErrReportReview
		}
		if latest.job.Status == models.JobStatusFailed {
			latest.job.Status = models.JobStatusPartial
		}
		if approved != nil {
			proof, err := historicalPlan(tx, latest)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(*approved, proof) {
				return ErrReportReview
			}
			if err := sealOriginalReport(tx, &latest.original); err != nil {
				return err
			}
			latest.Version = 1
		}
		if err := saveReportVersion(tx, &latest.job, &draft, latest.Version+1, "append", len(v.Add), before, summary, data); err != nil {
			return err
		}
		return refreshPublishedGaps(tx, id, now)
	})
	if err != nil {
		return 0, err
	}
	return len(v.Add), nil
}

// RollbackReportRevision requires the exact displayed version. A rollback
// pauses further automatic changes and only releases this revision's claims.
func RollbackReportRevision(db *gorm.DB, id uint, version int) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var rev models.ReportRevision
		if err := tx.Where("report_id=?", id).Order("version DESC").First(&rev).Error; err != nil {
			return err
		}
		if rev.Version != version || rev.Kind != "append" || len(rev.Previous) == 0 {
			return ErrReportReview
		}
		var current models.Report
		if err := tx.First(&current, id).Error; err != nil {
			return err
		}
		if rev.SummaryState == "uncertain" || current.LLMAttemptStartedAt != nil || reportFingerprint(current) != rev.Fingerprint {
			return ErrReportReview
		}
		var previous reportBackup
		if err := json.Unmarshal(rev.Previous, &previous); err != nil {
			return err
		}
		var job models.Job
		if err := tx.First(&job, current.JobID).Error; err != nil {
			return err
		}
		if previous.Report.ID != current.ID || previous.Report.JobID != job.ID || !models.OfficialReportTrigger(job.TriggeredBy) {
			return ErrReportReview
		}
		restore := storedReportEpisodeIDs(&previous.Report)
		keep := make(map[uint]bool, len(restore))
		for _, id := range restore {
			keep[id] = true
		}
		var release []uint
		for _, id := range storedReportEpisodeIDs(&current) {
			if !keep[id] {
				release = append(release, id)
			}
		}
		if len(release) != rev.Added {
			return ErrReportReview
		}
		removed := tx.Unscoped().Where("workflow_id=? AND report_id=? AND job_id=? AND episode_id IN ? AND deleted_at IS NULL", job.WorkflowID, id, job.ID, database.IDList(release)).Delete(&models.ReportEpisodeInclusion{})
		if removed.Error != nil {
			return removed.Error
		}
		if removed.RowsAffected != int64(len(release)) {
			return ErrReportReview
		}
		group := map[uint]int{}
		for _, ep := range previous.Report.StructuredEpisodes {
			group[ep.PodcastID]++
		}
		var counts []EpisodeReportData
		for p, n := range group {
			counts = append(counts, EpisodeReportData{PodcastID: p, Episodes: make([]EpisodeDetail, n)})
		}
		job.Status = previous.Status
		if err := saveReportVersion(tx, &job, &previous.Report, version+1, "rollback", 0, nil, "restored", counts); err != nil {
			return err
		}
		return refreshPublishedGaps(tx, id, time.Now().UTC())
	})
}
