package sync

import (
	"context"
	"fmt"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSyncPreservesConcurrentEpisodeEdits(t *testing.T) {
	for _, value := range []string{"saved-note", ""} {
		t.Run("save-"+value, func(t *testing.T) {
			db := setupTestDB(t)
			service := &Service{db: db}
			podcast := models.Podcast{Title: "Distinct", XYZID: "test", FeedURL: "https://publisher.example.org/rss", IsSubscribed: true}
			require.NoError(t, db.Create(&podcast).Error)
			at := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
			old := models.Episode{PodcastID: podcast.ID, GUID: "existing", Title: "Before", Notes: "old-note", MyRate: 2, PublishedDate: at}
			require.NoError(t, db.Create(&old).Error)
			done := false
			require.NoError(t, db.Callback().Query().After("gorm:after_query").Register("review:save_note", func(tx *gorm.DB) {
				if done || tx.Statement.Table != "episodes" {
					return
				}
				done = true
				require.NoError(t, db.Model(&old).Updates(map[string]any{"notes": value, "my_rate": 4}).Error)
				var check models.Episode
				require.NoError(t, db.First(&check, old.ID).Error)
				require.Equal(t, value, check.Notes)
				require.Equal(t, 4, check.MyRate)
			}))
			item := &gofeed.Item{Title: "After", GUID: old.GUID, PublishedParsed: &at}
			result := EpisodeSyncResult{}
			require.NoError(t, service.syncEpisodeWindow(t.Context(), &podcast, []*gofeed.Item{item}, DefaultEpisodeSyncConfig, &result))
			require.True(t, done)
			var final models.Episode
			require.NoError(t, db.First(&final, old.ID).Error)
			require.Equal(t, 1, result.Updated)
			require.Equal(t, value, final.Notes)
			require.Equal(t, "After", final.Title)
			require.Equal(t, 4, final.MyRate)

			require.NoError(t, service.syncEpisodeWindow(t.Context(), &podcast, []*gofeed.Item{item}, DefaultEpisodeSyncConfig, &result))
			require.Equal(t, 1, result.Unchanged)
		})
	}
}

func TestSyncRechecksOwnershipBeforePromotion(t *testing.T) {
	for _, edit := range []string{"renamed", "moved", "removed", "cancelled", "already promoted"} {
		t.Run(edit, func(t *testing.T) {
			db := setupTestDB(t)
			svc := &Service{db: db}
			podcast := models.Podcast{Title: "A", FeedURL: "https://a.example.invalid/feed", XYZID: "a", IsSubscribed: true}
			other := models.Podcast{Title: "B", FeedURL: "https://b.example.invalid/feed", XYZID: "b", IsSubscribed: true}
			require.NoError(t, db.Create(&podcast).Error)
			require.NoError(t, db.Create(&other).Error)
			at := time.Now().UTC().Truncate(time.Second)
			row := models.Episode{PodcastID: podcast.ID, GUID: "stable", Title: "Existing", Notes: "personal", PublishedDate: at, CollectionOnly: true}
			require.NoError(t, db.Create(&row).Error)
			changed := false
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			require.NoError(t, db.Callback().Query().After("gorm:after_query").Register("test:ownership", func(tx *gorm.DB) {
				if changed || tx.Statement.Table != "episodes" {
					return
				}
				changed = true
				switch edit {
				case "renamed":
					require.NoError(t, db.Model(&row).Update("guid", "other-key").Error)
				case "moved":
					require.NoError(t, db.Model(&row).Update("podcast_id", other.ID).Error)
				case "removed":
					require.NoError(t, db.Delete(&row).Error)
				case "cancelled":
					cancel()
				case "already promoted":
					require.NoError(t, db.Model(&row).Update("collection_only", false).Error)
				}
			}))
			items := []*gofeed.Item{{Title: "Source title", GUID: "stable", PublishedParsed: &at}}
			cfg := EpisodeSyncConfig{Mode: SyncModeFull, UpdateExisting: true}
			res, err := svc.syncPodcastEpisodeItemsWithContext(ctx, &podcast, items, cfg, false, nil)
			require.True(t, changed)
			var records []models.Episode
			require.NoError(t, db.Unscoped().Find(&records).Error)
			require.Len(t, records, 1)
			require.Equal(t, "personal", records[0].Notes)
			if edit == "already promoted" {
				require.NoError(t, err)
				require.False(t, records[0].CollectionOnly)
				require.Equal(t, "Source title", records[0].Title)
				return
			}
			require.Error(t, err)
			require.True(t, res.Incomplete)
			require.Nil(t, podcast.LastEpisodeSyncAt)
			require.True(t, records[0].CollectionOnly)
			require.Equal(t, "Existing", records[0].Title)
		})
	}
}

func TestSyncRetryKeepsEpisodeAttachments(t *testing.T) {
	for _, history := range []bool{false, true} {
		t.Run(fmt.Sprintf("history=%t", history), func(t *testing.T) {
			db := setupTestDB(t)
			require.NoError(t, db.AutoMigrate(&models.Tag{}, &models.EpisodeProcessingRun{}, &models.ReportEpisodeInclusion{}))
			s := &Service{db: db}
			p := models.Podcast{Title: "isolated", FeedURL: "https://fixture.invalid/rss", XYZID: "one", IsSubscribed: true}
			require.NoError(t, db.Create(&p).Error)
			at := time.Date(2026, 12, 7, 1, 0, 0, 0, time.UTC)
			pos, q := int64(730), "queue"
			var items []*gofeed.Item
			for i := 0; i < 6; i++ {
				stamp := at.Add(-time.Duration(i) * time.Hour)
				items = append(items, &gofeed.Item{GUID: fmt.Sprintf("item-%d", i), Title: fmt.Sprintf("session%d", i), PublishedParsed: &stamp, Link: "https://fixture.invalid/show", Enclosures: []*gofeed.Enclosure{{URL: fmt.Sprintf("https://fixture.invalid/%d.mp3?sig=1", i)}}})
			}
			retained := s.convertGofeedItemToEpisode(&p, items[0])
			retained.Notes = "keeper"
			retained.MyRate = 5
			require.NoError(t, db.Create(retained).Error)
			tag := models.Tag{Name: "personal"}
			require.NoError(t, db.Create(&tag).Error)
			require.NoError(t, db.Model(retained).Association("Tags").Append(&tag))
			decision := models.EpisodeTriageDecision{EpisodeID: retained.ID, State: "keep", DecidedAt: at, QueueState: &q, QueuePosition: &pos, InProgressAt: &at}
			require.NoError(t, db.Create(&decision).Error)
			run := models.EpisodeProcessingRun{EpisodeID: retained.ID, ProcessingKey: "synthetic", AudioDigest: "keep", PipelineVersion: "v1", TriggerSource: "manual", Status: "completed", RetryDeadlineAt: at}
			require.NoError(t, db.Create(&run).Error)
			inclusion := models.ReportEpisodeInclusion{WorkflowID: 7, ReportID: 4, EpisodeID: retained.ID}
			require.NoError(t, db.Create(&inclusion).Error)
			items[0].Title = "new title"
			for i, it := range items {
				it.Enclosures[0].URL = fmt.Sprintf("https://fixture.invalid/%d.mp3?sig=2", i)
			}
			cfg := EpisodeSyncConfig{Mode: SyncModeFull, MaxEpisodesPerPodcast: 2, UpdateExisting: true, historyImport: history}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			aborted, err := s.syncPodcastEpisodeItemsWithContext(ctx, &p, items, cfg, false, nil)
			require.ErrorIs(t, err, context.Canceled)
			require.True(t, aborted.Incomplete)
			require.Nil(t, p.LastEpisodeSyncAt)
			require.NoError(t, db.Exec("CREATE TRIGGER hold_one BEFORE INSERT ON episodes WHEN NEW.title='session4' BEGIN SELECT RAISE(ABORT,'isolated failure'); END;").Error)
			broken, err := s.syncPodcastEpisodeItems(&p, items, cfg)
			require.Error(t, err)
			require.True(t, broken.Incomplete)
			var saved models.Podcast
			require.NoError(t, db.First(&saved, p.ID).Error)
			require.Nil(t, saved.LastEpisodeSyncAt)
			require.NoError(t, db.Exec("DROP TRIGGER hold_one").Error)
			// Retry the missed row, then replay the feed in reverse order.
			for _, want := range []int{1, 0} {
				rep, err := s.syncPodcastEpisodeItems(&p, items, cfg)
				require.NoError(t, err)
				require.Equal(t, want, rep.Created)
				require.False(t, rep.Incomplete)
				for i, j := 0, len(items)-1; i < j; i, j = i+1, j-1 {
					items[i], items[j] = items[j], items[i]
				}
			}
			// The original ID carries all personal, processing and delivery state.
			var rows []models.Episode
			require.NoError(t, db.Preload("Tags").Order("id").Find(&rows).Error)
			require.Len(t, rows, 6)
			got := rows[0]
			require.Equal(t, retained.ID, got.ID)
			require.Equal(t, retained.GUID, got.GUID)
			require.Equal(t, "keeper", got.Notes)
			require.Equal(t, "new title", got.Title)
			require.Equal(t, 5, got.MyRate)
			require.Len(t, got.Tags, 1)
			require.Equal(t, tag.ID, got.Tags[0].ID)
			var progress models.EpisodeTriageDecision
			require.NoError(t, db.First(&progress, decision.ID).Error)
			require.Equal(t, got.ID, progress.EpisodeID)
			require.Equal(t, pos, *progress.QueuePosition)
			require.Equal(t, q, *progress.QueueState)
			require.True(t, at.Equal(*progress.InProgressAt))
			var proof models.ReportEpisodeInclusion
			require.NoError(t, db.First(&proof, inclusion.ID).Error)
			require.Equal(t, got.ID, proof.EpisodeID)
			require.Equal(t, uint(4), proof.ReportID)
			var transcript models.EpisodeProcessingRun
			require.NoError(t, db.First(&transcript, run.ID).Error)
			require.Equal(t, got.ID, transcript.EpisodeID)
			require.Equal(t, "keep", transcript.AudioDigest)

		})
	}
}
