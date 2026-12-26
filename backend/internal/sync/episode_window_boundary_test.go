package sync

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---- #700 AC1：日常同步最近 7 天，以任务开始时间为上界 ----

// offsetFeedXML 生成含指定相对偏移条目的 feed（offset 为相对生成时刻的时长，
// 可为负表示过去）。用显式偏移固定「7 天边界前后」的样本。
func offsetFeedXML(t *testing.T, offsets []time.Duration) string {
	t.Helper()
	now := time.Now().UTC()
	xml := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel><title>Offset Feed</title><link>https://example.com</link><description>t</description>`
	for i, offset := range offsets {
		date := now.Add(offset)
		xml += fmt.Sprintf(`<item><title>Offset Episode %d</title><guid>offset-%d</guid>
<pubDate>%s</pubDate><description>body %d</description></item>`, i+1, i+1,
			date.Format(http.TimeFormat), i+1)
	}
	xml += `</channel></rss>`
	return xml
}

// 日常同步窗口 = [任务开始时间-7天, 任务开始时间]，两侧边界都收敛：
// 恰好 7 天前的条目不入窗（严格大于窗口下界才写），未来发布的条目
// 不越过任务开始时间写入。
func TestDailySyncWindowBoundsAtTaskStartTime(t *testing.T) {
	// 样本：-7天整（边界，不入窗）、-7天+30秒（刚入窗）、
	// -1小时（窗内）、+2小时（晚于任务开始时间，不入窗）。
	body := offsetFeedXML(t, []time.Duration{
		-7 * 24 * time.Hour,
		-7*24*time.Hour + 30*time.Second,
		-1 * time.Hour,
		2 * time.Hour,
	})
	server := newCursorFeedServer(t, body)
	db := setupTestDB(t)
	service, err := NewService(db, "")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, service.Close()) })

	path := writeTestOPML(t, server.URL+"/feed.xml")
	result, err := service.ImportOPMLFromPodcastIndexOnly(path, &recordingReporter{})
	require.NoError(t, err)
	require.Equal(t, 1, result.SuccessPodcasts)
	var podcast models.Podcast
	require.NoError(t, db.First(&podcast).Error)

	res, err := service.SyncPodcastEpisodes(podcast.ID, &recordingReporter{}, DefaultEpisodeSyncConfig)
	require.NoError(t, err)
	assert.Equal(t, 2, res.Created, "只写入窗口内（7天边界后、任务开始时间前）的条目")

	var titles []string
	require.NoError(t, db.Model(&models.Episode{}).Where("podcast_id = ?", podcast.ID).
		Order("id asc").Pluck("title", &titles).Error)
	assert.Contains(t, titles, "Offset Episode 2", "7 天边界后 30 秒的条目入窗")
	assert.Contains(t, titles, "Offset Episode 3", "1 小时前的条目入窗")
	assert.NotContains(t, titles, "Offset Episode 1", "恰好 7 天前的条目不入窗")
	assert.NotContains(t, titles, "Offset Episode 4", "晚于任务开始时间的条目不入窗")
}
