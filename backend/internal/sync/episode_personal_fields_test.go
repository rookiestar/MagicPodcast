package sync

import (
	"github.com/mmcdole/gofeed"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"magicpodcast/internal/models"
	"testing"
	"time"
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
