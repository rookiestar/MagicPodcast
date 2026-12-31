package sync

import (
	"context"
	"fmt"
	"time"

	"magicpodcast/internal/episodesource"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func (c *EpisodeSyncConfig) startObservation(at time.Time, access *feed.AccessOutcome) {
	if !c.observation.Started.IsZero() {
		return
	}
	source := "rss"
	if c.historyImport {
		source = "history"
	}

	cached := false
	if access != nil {
		switch access.SourceType {
		case feed.AccessSourceAlternative:
			source = "alternative"
		case feed.AccessSourceLocalCache, feed.AccessSourceLastGood:
			cached = true
			source = "cached"
		case feed.AccessSourceSharedCache:
			source = "shared"
			if access.RetrievedAt == nil {
				cached = true
			} else if access.RetrievedAt.Before(at) {
				at = *access.RetrievedAt
			}
		}
	}
	batch := uuid.NewString()
	if c.WorkflowJobID != 0 {
		batch = fmt.Sprintf("job:%d", c.WorkflowJobID)
	}
	c.observation = episodesource.Observation{Started: at, Source: source, Batch: batch, Cached: cached}
}

// Empty RSS fields cannot distinguish omission from a removal. Only a source
// that explicitly confirms removal may clear one of the protected text fields.
func mergeSourceFields(old, next *models.Episode, cleared map[string]bool) {
	if episodesource.Empty(next.Title) && !cleared["title"] {
		next.Title = old.Title
	}
	if episodesource.Empty(next.ShowNotes) && !cleared["show_notes"] {
		next.ShowNotes = old.ShowNotes
	}
	if episodesource.Empty(next.Content) && !cleared["content"] {
		next.Content = old.Content
	}
	if next.Link == "" && !cleared["link"] {
		next.Link = old.Link
	}
	if next.MediumURL == "" && !cleared["medium_url"] {
		next.MediumURL = old.MediumURL
	}
	if next.ImageURL == "" && !cleared["image_url"] {
		next.ImageURL = old.ImageURL
	}
	if next.EpisodeNo == "" && !cleared["episode_no"] {
		next.EpisodeNo = old.EpisodeNo
	}
	if next.Duration == 0 && !cleared["duration"] {
		next.Duration = old.Duration
	}
	if next.EnclosureType == "" && !cleared["enclosure_type"] {
		next.EnclosureType = old.EnclosureType
	}
	if next.EnclosureLength == 0 && !cleared["enclosure_length"] {
		next.EnclosureLength = old.EnclosureLength
	}
	if next.UpdatedDate == nil && !cleared["updated_date"] {
		next.UpdatedDate = old.UpdatedDate
	}
	if next.PublishedDate.IsZero() && !cleared["published_date"] {
		next.PublishedDate = old.PublishedDate
	}
}

func updateObservedEpisode(ctx context.Context, db *gorm.DB, o episodesource.Observation, old, next *models.Episode, fields, triggers []string, progress workflowProgress) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		now := tx.NowFunc().UTC()
		next.ID = old.ID
		next.VideoAvailability = ""
		next.FetchedAt = &now
		next.SourceObservedNS = o.Started.UnixNano()
		next.DiscoveryRecentMS = old.DiscoveryRecentMS
		next.DiscoveryBasis = old.DiscoveryBasis
		reason := "metadata"
		if len(triggers) > 0 {
			reason = "content_changed"
			ms := now.Round(time.Millisecond).UnixMilli()
			if old.DiscoveryRecentMS != nil && ms < *old.DiscoveryRecentMS {
				ms = *old.DiscoveryRecentMS
			}
			next.DiscoveryRecentMS = &ms
			next.DiscoveryBasis = reason
		} else if fields[0] == "title" || fields[0] == "show_notes" || fields[0] == "content" {
			reason = "equivalent_text"
		}
		// Write only the classified columns. Never save a stale copy of user-owned fields.
		values := map[string]any{"updated_at": now, "fetched_at": now, "source_observed_ns": next.SourceObservedNS}
		// A publisher can add or remove video without changing the playback
		// URL. Preserve the original reprobe contract on every source edit.
		values["video_availability"] = ""
		if len(triggers) > 0 {
			values["discovery_recent_ms"] = *next.DiscoveryRecentMS
			values["discovery_basis"] = reason
		}
		source := episodesource.Values(next)
		for _, name := range fields {
			values[name] = source[name]
		}
		updated := tx.Table("episodes").Where("deleted_at IS NULL AND id=? AND podcast_id=? AND guid=? AND source_observed_ns=?", old.ID, old.PodcastID, old.GUID, old.SourceObservedNS).Updates(values)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return fmt.Errorf("单集 %d 已变化，请重新同步", old.ID)
		}
		if err := o.Record(tx, next, old.DiscoveryRecentMS, reason, fields, triggers, now); err != nil {
			return err
		}
		return progress.record(tx, old.PodcastID, false)
	})
}

// No feed-owned fields changed. Keep updated_at and the discovery index intact.
// IDs are only queued after the ownership and cross-source guards succeeded.
func checkObservedEpisodes(db *gorm.DB, o episodesource.Observation, podcastID uint, ids []uint) error {
	if len(ids) == 0 || o.Cached {
		return nil
	}
	return db.Table("episodes").Where("deleted_at IS NULL AND podcast_id=? AND id IN ? AND source_observed_ns < ?", podcastID, ids, o.Started.UnixNano()).
		UpdateColumns(map[string]any{"fetched_at": db.NowFunc().UTC(), "source_observed_ns": o.Started.UnixNano()}).Error
}
