package workflow

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"

	"github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrWorkflowJobActive is returned when a workflow already has a non-terminal Job.
var ErrWorkflowJobActive = errors.New("workflow already has an active job")

// ProcessInterruptedReason is the durable marker written when a leftover
// running/finalizing Job is settled on process restart (#38).
const ProcessInterruptedReason = "process_interrupted"

// ClaimActiveJob creates a new running Job for the workflow only when no other
// active Job exists. A partial unique index is the actual arbiter so manual,
// cron, and compensation races cannot both win.
func ClaimActiveJob(db *gorm.DB, workflowID uint, triggeredBy string) (*models.Job, error) {
	return claimScheduledJob(db, workflowID, triggeredBy, nil)
}
func claimScheduledJob(db *gorm.DB, workflowID uint, triggeredBy string, planned *time.Time) (*models.Job, error) {
	if db == nil {
		return nil, fmt.Errorf("database is nil")
	}
	start := time.Now()
	job := models.Job{
		PlannedAt:   planned,
		WorkflowID:  workflowID,
		Status:      models.JobStatusRunning,
		StartTime:   &start,
		TriggeredBy: triggeredBy,
	}
	var err error
	if triggeredBy == "cron-catchup" {
		err = db.Transaction(func(tx *gorm.DB) error { return claimCatchup(tx, &job) })
		if err == nil && job.ID == 0 {
			return nil, ErrCatchupConsumed
		}
	} else {
		err = db.Create(&job).Error
	}
	if err != nil {
		var sqliteErr sqlite3.Error
		if errors.As(err, &sqliteErr) && sqliteErr.ExtendedCode == sqlite3.ErrConstraintUnique {
			return nil, ErrWorkflowJobActive
		}
		return nil, err
	}
	return &job, nil
}

// A legacy worker could commit the report before exposing it. Only make
// that selection visible when its stored evidence agrees. Do not try to
// rebuild the selection from today's feed or release disputed inclusions.
func canRestoreReport(tx *gorm.DB, job *models.Job, report *models.Report) (bool, error) {
	if report.GeneratedAt.IsZero() || strings.TrimSpace(report.Content) == "" ||
		report.FileSize != len(report.Content) || strings.TrimSpace(report.Summary) == "" ||
		report.MatchedCount != job.EpisodesMatched || report.MatchedCount != report.EpisodesCount ||
		report.MatchedCount != len(report.StructuredEpisodes) {
		return false, nil
	}
	ids := make(map[uint]bool, report.MatchedCount)
	for _, entry := range report.StructuredEpisodes {
		if entry.EpisodeID == 0 || ids[entry.EpisodeID] {
			return false, nil
		}
		ids[entry.EpisodeID] = true
	}
	if !models.OfficialReportTrigger(job.TriggeredBy) {
		return true, nil
	}
	if !tx.Migrator().HasTable(&models.ReportEpisodeInclusion{}) {
		return false, nil
	}
	var claims []models.ReportEpisodeInclusion
	if err := tx.Select("workflow_id", "job_id", "episode_id", "report_id").Where("job_id=? OR report_id=?", job.ID, report.ID).Find(&claims).Error; err != nil {
		return false, err
	}
	for _, claim := range claims {
		if claim.ReportID != report.ID || claim.JobID != job.ID || claim.WorkflowID != job.WorkflowID || !ids[claim.EpisodeID] {
			return false, nil
		}
		delete(ids, claim.EpisodeID)
	}
	return len(ids) == 0, nil
}

// Restore visibility only for a fully committed legacy publication.
// Startup recovery never calls remote summarization or notification.
func interruptedJobStatus(tx *gorm.DB, job *models.Job) (models.JobStatus, error) {
	if job.Status != models.JobStatusFinalizing || !tx.Migrator().HasTable(&models.Report{}) {
		return models.JobStatusCancelled, nil
	}
	var report models.Report
	found := tx.Where("job_id=?", job.ID).Limit(1).Find(&report)
	if found.Error != nil || found.RowsAffected == 0 {
		return models.JobStatusCancelled, found.Error
	}
	verified, err := canRestoreReport(tx, job, &report)
	if err != nil {
		return models.JobStatusCancelled, err
	}
	if !verified {
		logger.Warnf("中断任务的报告与收录证据不完整，保留原记录待核对 [JobID=%d, ReportID=%d]", job.ID, report.ID)
		return models.JobStatusCancelled, nil
	}
	var succeeded, failed int64
	for status, count := range map[models.ExecutionStatus]*int64{models.ExecutionStatusSuccess: &succeeded, models.ExecutionStatusFailed: &failed} {
		if err := tx.Model(&models.JobExecution{}).Where("job_id=? AND status=?", job.ID, status).Count(count).Error; err != nil {
			return models.JobStatusCancelled, err
		}
	}
	if succeeded == 0 {
		return models.JobStatusCancelled, nil
	}
	job.ErrorCount = int(failed)
	return finalJobStatus(int(succeeded), int(failed), int(succeeded+failed)), nil
}

// Rebuild the summary only for interrupted writes. Leave the subscription
// cursor untouched so the next sync can revisit the entire unfinished range.
func restoreInterruptedPodcastSummaries(tx *gorm.DB, jobID uint) error {
	var ids []uint
	err := tx.Model(&models.JobExecution{}).
		Where("job_id = ? AND status = ? AND podcast_id IS NOT NULL AND episodes_found > 0", jobID, models.ExecutionStatusRunning).
		Distinct("podcast_id").Pluck("podcast_id", &ids).Error
	if err != nil || len(ids) == 0 {
		return err
	}
	return tx.Model(&models.Podcast{}).Where("id IN ?", ids).UpdateColumns(map[string]any{
		"episode_count":       gorm.Expr("(SELECT COUNT(*) FROM episodes WHERE podcast_id = podcasts.id AND deleted_at IS NULL)"),
		"newest_episode_date": gorm.Expr("(SELECT published_date FROM episodes WHERE podcast_id = podcasts.id AND deleted_at IS NULL ORDER BY published_date DESC, id DESC LIMIT 1)"),
	}).Error
}

// SettleInterruptedJobs reconciles leftover jobs and marks interrupted
// executions failed before retry scheduling. It must run on
// process start before any compensation scheduling (#38).
func SettleInterruptedJobs(db *gorm.DB) (jobsSettled, executionsSettled int, err error) {
	if db == nil {
		return 0, 0, fmt.Errorf("database is nil")
	}
	now := time.Now()
	err = db.Transaction(func(tx *gorm.DB) error {
		var leftover []models.Job
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("status IN ?", models.ActiveJobStatuses).
			Find(&leftover).Error; err != nil {
			return err
		}
		for i := range leftover {
			job := &leftover[i]
			if err := restoreInterruptedPodcastSummaries(tx, job.ID); err != nil {
				return err
			}
			res := tx.Model(&models.JobExecution{}).
				Where("job_id = ? AND status IN ?", job.ID, []models.ExecutionStatus{
					models.ExecutionStatusPending,
					models.ExecutionStatusRunning,
				}).
				Updates(map[string]interface{}{
					"status":        models.ExecutionStatusFailed,
					"error_message": ProcessInterruptedReason,
				})
			if res.Error != nil {
				return res.Error
			}
			executionsSettled += int(res.RowsAffected)

			terminal, err := interruptedJobStatus(tx, job)
			if err != nil {
				return err
			}
			job.Status = terminal
			job.EndTime = &now
			if job.Status == models.JobStatusCancelled && job.ErrorCount == 0 {
				job.ErrorCount = 1
			}
			if err := tx.Save(job).Error; err != nil {
				return err
			}
			if err := reconcileRecovery(tx, job); err != nil {
				return err
			}
			jobsSettled++
			logger.Infof("🧹 收口遗留 Job [JobID=%d, WorkflowID=%d] → %s/%s",
				job.ID, job.WorkflowID, job.Status, ProcessInterruptedReason)
		}
		return nil
	})
	return jobsSettled, executionsSettled, err
}

// MarkJobFinalizing transitions a running Job to finalizing so the execution
// lock remains held through report persistence.
func MarkJobFinalizing(db *gorm.DB, job *models.Job) error {
	if db == nil || job == nil {
		return fmt.Errorf("job or database is nil")
	}
	// Only the worker that claims the transition may summarize or notify.
	// A replay must not save a stale copy over a cancellation or a delivery.
	result := db.Model(&models.Job{}).
		Where("id = ? AND status = ?", job.ID, models.JobStatusRunning).
		Where("NOT EXISTS (SELECT 1 FROM reports WHERE job_id=?)", job.ID).
		Updates(map[string]any{
			"status": models.JobStatusFinalizing, "podcasts_processed": job.PodcastsProcessed,
			"episodes_found": job.EpisodesFound, "episodes_created": job.EpisodesCreated,
			"error_count": job.ErrorCount,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return fmt.Errorf("任务 %d 已停止或正在收尾", job.ID)
	}
	job.Status = models.JobStatusFinalizing
	return nil
}

// ErrCompensationNotAllowed is returned when a Job cannot start "retry failed only".
var ErrCompensationNotAllowed = errors.New("compensation not allowed for this job")

// ErrCompensationAlreadyExists is returned when the original Job already has a compensation Job.
var ErrCompensationAlreadyExists = errors.New("compensation job already exists")

// FailedPodcastIDsFromJob returns podcast IDs whose final execution on the job failed.
func FailedPodcastIDsFromJob(db *gorm.DB, jobID uint) ([]uint, error) {
	if db == nil {
		return nil, fmt.Errorf("database is nil")
	}
	var executions []models.JobExecution
	if err := db.Where("job_id = ? AND status = ?", jobID, models.ExecutionStatusFailed).Find(&executions).Error; err != nil {
		return nil, err
	}
	ids := make([]uint, 0, len(executions))
	seen := map[uint]struct{}{}
	for _, ex := range executions {
		if ex.PodcastID == nil || *ex.PodcastID == 0 {
			continue
		}
		if _, ok := seen[*ex.PodcastID]; ok {
			continue
		}
		seen[*ex.PodcastID] = struct{}{}
		ids = append(ids, *ex.PodcastID)
	}
	return ids, nil
}

// ValidateCompensationSource checks that a Job is partial, terminal, and not yet compensated.
func ValidateCompensationSource(job *models.Job) error {
	if job == nil {
		return fmt.Errorf("%w: job is nil", ErrCompensationNotAllowed)
	}
	if job.Status != models.JobStatusPartial {
		return fmt.Errorf("%w: status=%s (only partial)", ErrCompensationNotAllowed, job.Status)
	}
	if job.CompensatedByJobID != nil && *job.CompensatedByJobID > 0 {
		return ErrCompensationAlreadyExists
	}
	return nil
}
