//go:build patrolrehearsal

package sync

import (
	"context"
	"fmt"
	"github.com/mmcdole/gofeed"
	"gorm.io/gorm"
	"magicpodcast/internal/models"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"
)

// RehearseRecovery is compiled only in the isolated continuity binary.
func RehearseRecovery(ctx context.Context, db *gorm.DB, resume <-chan struct{}) error {
	now := time.Now().UTC()
	id := fmt.Sprintf("%024x", now.UnixNano())
	podcast := models.Podcast{Title: "隔离复查", FeedURL: "https://www.xiaoyuzhoufm.com/podcast/" + id, XYZID: id, IsSubscribed: true}
	if err := db.Create(&podcast).Error; err != nil {
		return err
	}
	row := models.FeedGap{JobID: 900000 + podcast.ID, WorkflowID: 999, PodcastID: podcast.ID, From: now.Add(-time.Hour), Until: now, DueAt: &now, ScheduledAt: now.Add(-time.Hour), Identity: FeedBinding(&podcast), State: models.GapPending}
	report := models.Report{JobID: row.JobID, TimeRangeStart: row.From, TimeRangeEnd: row.Until, GeneratedAt: now.Add(-48 * time.Hour)}
	if err := db.Create(&report).Error; err != nil {
		return err
	}
	row.ReportID = report.ID
	if err := db.Create(&row).Error; err != nil {
		return err
	}
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		select {
		case <-resume:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "<rss version=\"2.0\"><channel><title>fixture</title><item><title>probe</title></item></channel></rss>")
	}))
	defer upstream.Close()
	service := Service{db: db}
	var readers atomic.Int32
	read := func(c context.Context) error {
		req, err := http.NewRequestWithContext(c, "GET", upstream.URL, nil)
		if err != nil {
			return err
		}
		response, err := upstream.Client().Do(req)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		parsed, err := gofeed.NewParser().Parse(response.Body)
		if err != nil {
			return err
		}
		if len(parsed.Items) != 1 || !strings.EqualFold(parsed.Title, "fixture") {
			return fmt.Errorf("fixture RSS mismatch")
		}
		readers.Add(1)
		return nil
	}
	ordinary := make(chan error, 1)
	go func() { ordinary <- read(ctx) }()
	err := service.reviewDueGaps(ctx, now, func(c context.Context, _ uint, from, until time.Time, _ func(context.Context, string) error, _ string) (*EpisodeRecoveryResult, error) {
		return &EpisodeRecoveryResult{}, read(c)
	})
	if normal := <-ordinary; normal != nil {
		return normal
	}
	if err != nil {
		return err
	}
	if err := db.Where("podcast_id=?", podcast.ID).First(&row).Error; err != nil {
		return err
	}
	if row.Attempts != 1 || row.RecoveredAt != nil || readers.Load() != 2 || requests.Load() != 2 {
		return fmt.Errorf("overlap attempts=%d readers=%d requests=%d", row.Attempts, readers.Load(), requests.Load())
	}
	return nil
}
