package workflow

import (
	"errors"
	"time"

	"gorm.io/gorm"
	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
	syncsvc "magicpodcast/internal/sync"
)

// A scheduled report with usable entries and no successful source fetches
// still needs a readable terminal status. Preserve all feed failures.
func reportTerminal(job *models.Job, terminal models.JobStatus, count int) models.JobStatus {
	if terminal == models.JobStatusFailed && count > 0 && job.Selection != nil {
		return models.JobStatusPartial
	}
	return terminal
}

const episodeOrder = workflowEpisodeTime + " DESC, id DESC"

// Persist once, before any worker can advance the shared episode cursor.
// Selection excludes prompts and notification settings.
func freezeSelection(db *gorm.DB, job *models.Job, run *models.Workflow, podcasts []models.Podcast) error {
	if job.TriggeredBy != "cron" && job.TriggeredBy != "cron-catchup" {
		return nil
	}
	rules := run.RulesConfig
	mode, from, until, err := jobEpisodeWindow(job, run, rules.TimeRange)
	if err != nil {
		return err
	}
	snapshot := &models.JobSelection{
		Mode: string(mode), From: from, Until: until, Order: episodeOrder,
		Rules: models.RulesConfig{
			TimeRange: rules.TimeRange, TimeRangeMode: rules.TimeRangeMode, Keywords: rules.Keywords,
			ExcludeWords: rules.ExcludeWords, MinDuration: rules.MinDuration, MaxResults: rules.MaxResults,
			LLMEnabled: rules.LLMEnabled, LLMModel: rules.LLMModel, LLMTemperature: rules.LLMTemperature,
			LLMMaxTokens: rules.LLMMaxTokens, LLMMaxEpisodes: rules.LLMMaxEpisodes,
		},
		Targets: make(map[uint]models.SelectionTarget, len(podcasts)),
	}
	for i := range podcasts {
		p := &podcasts[i]
		target := models.SelectionTarget{Identity: syncsvc.FeedBinding(p)}
		if rules.SinceLastUpdate() {
			since, err := deliveryStart(db, job, p.ID, p.LastEpisodeSyncAt, "")
			if err != nil {
				return err
			}
			if since != nil {
				original := since.UTC()
				target.Since = &original
			}
		}
		snapshot.Targets[p.ID] = target
	}
	result := db.Model(&models.Job{}).Where("id=? AND selection IS NULL", job.ID).Select("Selection").Updates(&models.Job{Selection: snapshot})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("原期选集条件已固定或任务已失效")
	}
	job.Selection = snapshot
	return nil
}

// OriginalSelection never guesses missing historical evidence from current settings.
func OriginalSelection(db *gorm.DB, jobID, podcastID uint) (*models.JobSelection, error) {
	var job models.Job
	if err := db.Select("selection").Where("id=?", jobID).Limit(1).Find(&job).Error; err != nil {
		return nil, err
	}
	if job.Selection == nil {
		return nil, nil
	}
	if _, ok := job.Selection.Targets[podcastID]; !ok || job.Selection.Order != episodeOrder {
		return nil, errors.New("原期选集范围或排序无法核实")
	}
	return job.Selection, nil
}

// Confirm the failed execution belongs to the same source before using
// committed candidates. A missing page may displace any top-N result.
func (rg *ReportGenerator) selectionExecutions(job *models.Job) ([]models.JobExecution, error) {
	var executions []models.JobExecution
	query := rg.db.Where("job_id = ?", job.ID)
	if job.Selection == nil {
		err := query.Where("status = ?", models.ExecutionStatusSuccess).Find(&executions).Error
		return executions, err
	}
	if err := query.Find(&executions).Error; err != nil {
		return nil, err
	}
	valid, err := matchingTargets(rg.db, job.Selection)
	if err != nil {
		return nil, err
	}
	picked := executions[:0]
	for _, x := range executions {
		if x.PodcastID == nil {
			continue
		}
		if !valid[*x.PodcastID] {
			continue
		}
		if x.Status == models.ExecutionStatusSuccess || x.Status == models.ExecutionStatusFailed && job.Selection.Rules.MaxResults == 0 {
			picked = append(picked, x)
		}
	}
	return picked, nil
}

func originalStart(db *gorm.DB, job *models.Job, id uint, initial *time.Time, saved string) (*time.Time, error) {
	if job.Selection != nil {
		return job.Selection.Targets[id].Since, nil
	}
	return deliveryStart(db, job, id, initial, saved)
}

func matchingTargets(db *gorm.DB, s *models.JobSelection) (map[uint]bool, error) {
	ids := make([]uint, 0, len(s.Targets))
	for id := range s.Targets {
		ids = append(ids, id)
	}
	var rows []models.Podcast
	if err := db.Select("ID", "FeedURL", "XYZID", "Link", "PodcastGUID", "ITunesID").Where("id IN ?", database.IDList(ids)).Find(&rows).Error; err != nil {
		return nil, err
	}
	valid := make(map[uint]bool, len(rows))
	for _, p := range rows {
		valid[p.ID] = syncsvc.FeedBinding(&p) == s.Targets[p.ID].Identity
	}
	return valid, nil
}
