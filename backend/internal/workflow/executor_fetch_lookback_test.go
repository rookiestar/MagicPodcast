package workflow

import (
	"context"
	"fmt"
	"magicpodcast/internal/testdb"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/models"
	"magicpodcast/internal/sync"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// rssFeedWithEpisodes 构造一个包含指定发布时刻的 RSS 文档。
func rssFeedWithEpisodes(title string, publishedAts ...time.Time) string {
	var items strings.Builder
	for i, published := range publishedAts {
		items.WriteString(fmt.Sprintf(
			"<item><title>%s 第%d集</title><guid>lookback-%d</guid><pubDate>%s</pubDate><description>内容</description></item>",
			title, i, i, published.UTC().Format(time.RFC1123Z),
		))
	}
	return `<?xml version="1.0"?><rss version="2.0"><channel><title>` + title +
		`</title>` + items.String() + `</channel></rss>`
}

// TestScheduledFetchLookbackExtendsIngestionWindow 验证定时轮次抓取回看扩展
// 到 3 天：晚到单集得以入库，并自然进入本轮正式报告；手动轮次保持原 1 天
// 合同（先手动后定时，同一来源对照）。
func TestScheduledFetchLookbackExtendsIngestionWindow(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	recent := now.Add(-30 * time.Minute) // 正常 1 天窗口内
	old := now.Add(-54 * time.Hour)      // 2.25 天前：原窗口外，扩展窗口内
	body := rssFeedWithEpisodes("回看节目", recent, old)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFoundWorkflow(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)

	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:lookback_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&models.Podcast{}, &models.Workflow{}, &models.Job{}, &models.JobExecution{},
		&models.Report{}, &models.Episode{}, &models.ReportEpisodeInclusion{},
	))
	testdb.AddEpisodeChanges(t, db)

	podcast := &models.Podcast{
		XYZID: "lookback-podcast", Title: "回看节目", FeedURL: server.URL + "/feed.xml", IsSubscribed: true,
	}
	require.NoError(t, db.Create(podcast).Error)
	// 节目早已存在（早于晚到单集发布）：本工作流长期覆盖该节目。
	require.NoError(t, db.Model(&models.Podcast{}).Where("id = ?", podcast.ID).
		Update("created_at", now.Add(-96*time.Hour)).Error)
	workflowModel := &models.Workflow{
		Name:        "回看日报",
		Schedule:    "0 30 7 * * *",
		ScopeType:   models.ScopeTypeSpecificPodcasts,
		ScopeConfig: models.ScopeConfig{PodcastIDs: []int{int(podcast.ID)}},
		RulesConfig: models.RulesConfig{TimeRange: 1, TimeRangeMode: "days"},
		IsEnabled:   true,
	}
	require.NoError(t, db.Create(workflowModel).Error)

	previous := models.Job{WorkflowID: workflowModel.ID, TriggeredBy: "cron", Status: models.JobStatusCompleted}
	require.NoError(t, db.Create(&previous).Error)
	require.NoError(t, db.Create(&models.JobExecution{JobID: previous.ID, PodcastID: &podcast.ID, Status: models.ExecutionStatusSuccess}).Error)
	require.NoError(t, db.Create(&models.Report{JobID: previous.ID, GeneratedAt: now.Add(-48 * time.Hour), Title: "上期"}).Error)
	service, err := sync.NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	// 第一轮（对照）：手动执行保持原 1 天合同。
	executor := NewExecutor(db, service, nil, nil)
	executor.UseInstantBatchClock()
	manualJob, err := executor.Execute(context.Background(), workflowModel, "manual")
	require.NoError(t, err)
	require.Equal(t, models.JobStatusCompleted, manualJob.Status)

	var episodeCount int64
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).Count(&episodeCount).Error)
	require.Equal(t, int64(1), episodeCount, "手动轮次不扩展抓取回看，54 小时前的单集不入库")

	// 第二轮：定时执行扩展回看到 3 天，晚到单集入库并自然进入报告。
	cronJob, err := executor.Execute(context.Background(), workflowModel, "cron")
	require.NoError(t, err)
	require.Equal(t, models.JobStatusCompleted, cronJob.Status)

	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).Count(&episodeCount).Error)
	require.Equal(t, int64(2), episodeCount, "定时轮次抓取回看 3 天，晚到单集入库")

	var oldEpisode models.Episode
	require.NoError(t, db.Where("podcast_id = ? AND guid = ?", podcast.ID, "lookback-1").First(&oldEpisode).Error)

	var cronReport models.Report
	require.NoError(t, db.Where("job_id = ?", cronJob.ID).First(&cronReport).Error)
	structured := cronReport.StructuredEpisodes
	require.Len(t, structured, 2, "晚到单集自然进入本轮正式报告")
	found := false
	for _, item := range structured {
		if item.EpisodeID == oldEpisode.ID {
			found = true
			published, parseErr := time.Parse(time.RFC3339, item.PublishedDate)
			require.NoError(t, parseErr)
			require.True(t, published.Equal(old), "晚到单集保留真实发布日期")
			require.NotContains(t, item.EpisodeTitle, "补收")
		}
	}
	require.True(t, found, "晚到单集在报告结构化条目中")

	var inclusions []models.ReportEpisodeInclusion
	require.NoError(t, db.Find(&inclusions).Error)
	require.Len(t, inclusions, 2, "正式轮次登记全部收录")
	// 手动报告不写收录。
	var manualReport models.Report
	require.NoError(t, db.Where("job_id = ?", manualJob.ID).First(&manualReport).Error)
	require.Len(t, manualReport.StructuredEpisodes, 1)
}
