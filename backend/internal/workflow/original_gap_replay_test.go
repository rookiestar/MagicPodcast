package workflow

import (
	"fmt"
	"testing"
	"time"

	"magicpodcast/internal/models"
	syncsvc "magicpodcast/internal/sync"

	"github.com/stretchr/testify/require"
)

// Read-only projection of three original report windows. Zero means the
// recovered list had no local candidate. Use synthetic links and titles.
func TestOriginalGapReplay26(t *testing.T) {
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	cases := []struct {
		job, report uint
		shows       []uint
		// Stable episode ID and seconds before the original planned cutoff.
		items       map[uint][2]uint
		withFilters bool
	}{
		{1276, 1249, []uint{78, 160, 162, 227, 253, 256, 289, 295, 298, 333, 334, 373, 375, 390, 400, 401, 408, 421, 455, 459},
			map[uint][2]uint{227: {78472, 174600}, 253: {78475, 378899}, 298: {78476, 228327}, 333: {78473, 252000}, 334: {78477, 558000}, 375: {78478, 25200}, 400: {78479, 439200}, 455: {78480, 469800}, 459: {78481, 171000}}, false},
		{1281, 1254, []uint{89, 195, 363, 409, 472}, map[uint][2]uint{89: {78539, 311106}, 195: {78540, 280847}}, true},
		{1288, 1261, []uint{476}, map[uint][2]uint{476: {78571, 576797}}, true},
	}
	now := patrolNow.UTC()
	cutoff := now.AddDate(0, 0, -8)
	var covered, confirmed, unverified, older int
	for _, c := range cases {
		wf := patrolWorkflow(t, db, fmt.Sprint(c.job), true)
		original := models.Job{WorkflowID: wf.ID, TriggeredBy: "cron", Status: models.JobStatusPartial}
		original.ID = c.job
		require.NoError(t, db.Create(&original).Error)
		r := models.Report{JobID: c.job, TimeRangeStart: cutoff.AddDate(0, 0, -7), TimeRangeEnd: cutoff, GeneratedAt: cutoff}
		r.ID = c.report
		require.NoError(t, db.Create(&r).Error)
		later := patrolJob(t, db, wf.ID, "cron", cutoff.AddDate(0, 0, 7), models.JobStatusCompleted, time.Minute)
		require.NoError(t, db.Create(&models.Report{JobID: later.ID, GeneratedAt: now, TimeRangeStart: cutoff, TimeRangeEnd: cutoff.AddDate(0, 0, 7)}).Error)
		for _, id := range c.shows {
			p := models.Podcast{XYZID: fmt.Sprint(id), Title: fmt.Sprint(id), FeedURL: fmt.Sprintf("https://fixture.invalid/show/%d", id), IsSubscribed: true}
			p.ID = id
			require.NoError(t, db.Create(&p).Error)
			g := models.FeedGap{WorkflowID: wf.ID, JobID: c.job, PodcastID: id, Identity: syncsvc.FeedBinding(&p), ReportID: r.ID, From: r.TimeRangeStart, Until: cutoff, RecoveredAt: &now, State: models.GapAwaitReport}
			if c.withFilters {
				g.Selection = &models.RulesConfig{}
			}
			item, exists := c.items[id]
			if exists {
				ep := models.Episode{PodcastID: id, GUID: p.Title, Title: p.Title, PublishedDate: cutoff.Add(-time.Second * time.Duration(item[1]))}
				ep.ID = item[0]
				require.NoError(t, db.Create(&ep).Error)
				if item[1] > 3*86400 {
					older++
				}
			}
			require.NoError(t, db.Create(&g).Error)
			diff, err := GapDetails(db, &g, now)
			require.NoError(t, err)
			if !exists {
				require.Empty(t, diff)
				require.Equal(t, models.GapCovered, g.State)
				covered++
				continue
			}
			require.Len(t, diff, 1)
			require.Equal(t, item[0], diff[0].EpisodeID)
			require.Equal(t, 1, g.Pending)
			if c.withFilters {
				if item[1] > 3*86400 {
					require.Equal(t, models.GapManual, g.State)
					require.Contains(t, g.Evidence, "超出")
				} else {
					require.Equal(t, models.GapAwaitReport, g.State)
				}
				require.True(t, diff[0].Candidate)
				require.Equal(t, "待补入原报告", diff[0].Reason)
				confirmed++
			} else {
				require.Equal(t, models.GapManual, g.State)
				require.False(t, diff[0].Candidate)
				require.Contains(t, g.Evidence, "缺少原筛选条件")
				unverified++
			}
			t.Logf("job=%d podcast=%d episode=%d state=%s reason=%s", g.JobID, id, item[0], g.State, diff[0].Reason)
		}
	}
	require.Equal(t, []int{14, 3, 9, 7}, []int{covered, confirmed, unverified, older})
}

func TestGapUsesSavedPerPodcastCursor(t *testing.T) {
	f := newLateArrivalFixture(t)
	require.NoError(t, f.db.AutoMigrate(&models.FeedGap{}))
	now := lateArrivalBase
	job := f.createOfficialRound(t, "cron", now)
	since := now.Add(-time.Hour)
	f.podcast.LastEpisodeSyncAt = &since
	f.workflow.RulesConfig = models.RulesConfig{TimeRange: -1}
	require.NoError(t, freezeSelection(f.db, &job, &f.workflow, []models.Podcast{f.podcast}))
	require.NoError(t, f.db.Model(&models.JobExecution{}).Where("job_id=?", job.ID).Update("status", models.ExecutionStatusFailed).Error)
	r := f.generate(t, &job)
	require.NoError(t, f.db.Model(&job).Update("status", models.JobStatusPartial).Error)
	var row models.FeedGap
	require.NoError(t, f.db.Where("report_id=?", r.ID).First(&row).Error)
	f.createEpisode(t, "cursor", "已交付起点", since, now)
	ep := f.createEpisode(t, "new", "增量", since.Add(time.Second), now)
	observe := now.Add(time.Hour)
	row.RecoveredAt = &observe
	diff, err := GapDetails(f.db, &row, observe)
	require.NoError(t, err)
	require.Equal(t, models.GapAwaitReport, row.State, row.Evidence)
	require.Len(t, diff, 1)
	require.Equal(t, ep.ID, diff[0].EpisodeID)
	require.NoError(t, f.db.Model(&f.podcast).Update("feed_url", "https://changed.invalid/rss").Error)
	diff, err = GapDetails(f.db, &row, observe)
	require.NoError(t, err)
	require.Empty(t, diff)
	require.Equal(t, models.GapManual, row.State)
	require.Zero(t, row.Pending)
	require.Contains(t, row.Evidence, "身份")
}

func TestGapDetailsFindsOnlyReadableCrossPeriodClaims(t *testing.T) {
	db := newPatrolDB(t)
	require.NoError(t, db.AutoMigrate(&models.FeedGap{}))
	wf := patrolWorkflow(t, db, "科学", true)
	now := patrolNow.UTC()
	until := now.Add(-24 * time.Hour)
	p := models.Podcast{FeedURL: "https://fixture.invalid/science", Title: "科学", IsSubscribed: true}
	require.NoError(t, db.Create(&p).Error)
	job := patrolJob(t, db, wf.ID, "cron", until, models.JobStatusPartial, time.Second)
	r := models.Report{JobID: job.ID, TimeRangeStart: until.Add(-24 * time.Hour), TimeRangeEnd: until, GeneratedAt: until}
	require.NoError(t, db.Create(&r).Error)
	g := models.FeedGap{JobID: job.ID, WorkflowID: wf.ID, PodcastID: p.ID, ReportID: r.ID, From: r.TimeRangeStart, Until: r.TimeRangeEnd, Identity: syncsvc.FeedBinding(&p), Selection: &models.RulesConfig{}, RecoveredAt: &now}
	require.NoError(t, db.Create(&g).Error)
	ep := models.Episode{PodcastID: p.ID, PublishedDate: until, GUID: "stable", Title: "同名也要核对归属"}
	require.NoError(t, db.Create(&ep).Error)
	next := patrolJob(t, db, wf.ID, "cron-catchup", now, models.JobStatusCompleted, time.Second)
	later := models.Report{JobID: next.ID, TimeRangeStart: until, TimeRangeEnd: now, GeneratedAt: now}
	require.NoError(t, db.Create(&later).Error)
	writeGapFixtureReport(t, db, later, p.ID, ep.ID)
	require.NoError(t, db.Create(&models.ReportEpisodeInclusion{WorkflowID: wf.ID, JobID: next.ID, EpisodeID: ep.ID, ReportID: later.ID, Trigger: "cron-catchup"}).Error)
	entries, err := GapDetails(db, &g, now)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, models.GapIncluded, g.State)
	require.Equal(t, later.ID, entries[0].ReportID)
	require.Equal(t, ep.ID, entries[0].EpisodeID)
	require.False(t, entries[0].Candidate)
	require.Contains(t, entries[0].Reason, "正式报告")
	require.NoError(t, db.Model(&later).Update("content", "摘要提到同名也要核对归属").Error)
	details, err := GapDetails(db, &g, now)
	require.NoError(t, err)
	require.Equal(t, models.GapManual, g.State)
	require.Equal(t, 1, g.Pending)
	require.Empty(t, g.IncludedReportID)
	require.False(t, details[0].Candidate)
	require.Contains(t, details[0].Reason, "不符")
}
