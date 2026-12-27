package workflow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
	"magicpodcast/internal/services"
)

// The report, inclusion and counters must commit together. Simulate loss
// of the process at each write boundary with an isolated SQLite failure.
func TestInterruptedReportRollsBackAndCatchesUp(t *testing.T) {
	for _, stage := range []struct{ name, at string }{
		{"before report", "BEFORE INSERT ON reports"},
		{"before inclusion", "BEFORE INSERT ON report_episode_inclusions"},
		{"after inclusion", "AFTER INSERT ON report_episode_inclusions"},
	} {
		t.Run(stage.name, func(t *testing.T) {
			f := newLateArrivalFixture(t)
			pool, err := f.db.DB()
			require.NoError(t, err)
			defer pool.Close()
			pool.SetMaxOpenConns(1)
			f.createEpisode(t, "resume", "补跑样本", lateArrivalBase.Add(-time.Hour), lateArrivalBase.Add(-time.Minute))
			job := f.createOfficialRound(t, "cron", lateArrivalBase)
			require.NoError(t, f.db.Model(&job).Update("status", models.JobStatusFinalizing).Error)
			require.NoError(t, f.db.Exec("CREATE TRIGGER interrupt_round "+stage.at+" BEGIN SELECT RAISE(ABORT,'interrupted'); END;").Error)
			_, err = NewReportGenerator(f.db, nil).GenerateForJob(t.Context(), &job)
			require.ErrorContains(t, err, "interrupted")
			require.NoError(t, f.db.Exec("DROP TRIGGER interrupt_round").Error)
			var written int64
			require.NoError(t, f.db.Model(&models.Report{}).Where("job_id=?", job.ID).Count(&written).Error)
			require.Zero(t, written)
			require.Empty(t, f.inclusionRows(t))
			n, _, err := SettleInterruptedJobs(f.db)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			var stored models.Job
			require.NoError(t, f.db.First(&stored, job.ID).Error)
			require.Equal(t, models.JobStatusCancelled, stored.Status)
			require.Zero(t, stored.EpisodesMatched)
			for _, want := range []int{1, 0} {
				retry := f.createOfficialRound(t, "cron-catchup", lateArrivalBase)
				report := f.generate(t, &retry)
				require.Equal(t, want, report.MatchedCount)
				require.Len(t, f.inclusionRows(t), 1)
				if want == 1 {
					view, err := services.NewHomepageReportService(f.db).GetPublishedReport(report.ID)
					require.NoError(t, err)
					require.NotNil(t, view)
					require.Equal(t, retry.ID, view.JobID)
					require.Len(t, view.Episodes, 1)
				}
			}
		})
	}
}

func TestInterruptedReportRestoresOnlyReadableContent(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		partial, empty, finished bool
	}{
		{name: "after commit"}, {name: "partial", partial: true}, {name: "empty", empty: true}, {name: "after finish", finished: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLateArrivalFixture(t)
			pool, err := f.db.DB()
			require.NoError(t, err)
			defer pool.Close()
			pool.SetMaxOpenConns(1)
			if !tc.empty {
				f.createEpisode(t, "resume", "复测样本", lateArrivalBase.Add(-time.Hour), lateArrivalBase.Add(-time.Minute))
			}
			job := f.createOfficialRound(t, "cron", lateArrivalBase)
			require.NoError(t, f.db.Model(&job).Update("status", models.JobStatusFinalizing).Error)
			if tc.partial {
				require.NoError(t, f.db.Create(&models.JobExecution{JobID: job.ID, PodcastTitle: "失败样本", Status: models.ExecutionStatusFailed}).Error)
			}
			report := f.generate(t, &job)
			home := services.NewHomepageReportService(f.db)
			if tc.finished {
				require.NoError(t, f.db.Model(&job).Update("status", models.JobStatusCompleted).Error)
			} else {
				_, err = home.GetPublishedReport(report.ID)
				require.Error(t, err)
			}
			n, _, err := SettleInterruptedJobs(f.db)
			require.NoError(t, err)
			if tc.finished {
				require.Zero(t, n)
			} else {
				require.Equal(t, 1, n)
			}
			var stored models.Job
			require.NoError(t, f.db.First(&stored, job.ID).Error)
			if tc.partial {
				require.Equal(t, models.JobStatusPartial, stored.Status)
				require.Equal(t, 1, stored.ErrorCount)
			} else {
				require.Equal(t, models.JobStatusCompleted, stored.Status)
			}
			view, err := home.GetPublishedReport(report.ID)
			require.NoError(t, err)
			require.Equal(t, report.MatchedCount, stored.EpisodesMatched)
			if tc.empty {
				require.Nil(t, view)
				require.Empty(t, f.inclusionRows(t))
			} else {
				require.NotNil(t, view)
				require.Equal(t, job.ID, view.JobID)
				require.Len(t, view.Episodes, 1)
				require.Len(t, f.inclusionRows(t), 1)
			}
		})
	}
}
