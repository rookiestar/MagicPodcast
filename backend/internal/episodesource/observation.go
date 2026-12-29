package episodesource

import (
	"magicpodcast/internal/models"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Keep the start of the request separate from the commit time. A slow response
// must not overwrite an observation from a request started later.
type Observation struct {
	Started time.Time
	Source  string
	Batch   string
	Cached  bool
}

func (o Observation) Record(tx *gorm.DB, ep *models.Episode, before *int64, reason string, fields, triggers []string, now time.Time) error {
	return tx.Create(&models.EpisodeChange{
		EpisodeID: ep.ID, PodcastID: ep.PodcastID, Batch: o.Batch, Source: o.Source,
		ChangedMS: now.UnixMilli(), Fields: strings.Join(fields, ","), Triggers: strings.Join(triggers, ","),
		Reason: reason, RuleVersion: 1, BeforeMS: before, AfterMS: ep.DiscoveryRecentMS,
	}).Error
}

// Insert runs inside the caller's transaction with identity/link registration.
func (o Observation) Insert(tx *gorm.DB, ep *models.Episode) error {
	now := tx.NowFunc().UTC()
	ep.FetchedAt = &now
	if o.Cached {
		ep.FetchedAt = nil
	}
	if err := tx.Create(ep).Error; err != nil {
		return err
	}
	ms := now.Round(time.Millisecond).UnixMilli()
	ep.DiscoveryRecentMS = &ms
	ep.DiscoveryBasis = "imported"
	ep.SourceObservedNS = o.Started.UnixNano()
	if err := tx.Table("episodes").Where("id=?", ep.ID).UpdateColumns(map[string]any{"discovery_recent_ms": ms, "discovery_basis": ep.DiscoveryBasis, "source_observed_ns": ep.SourceObservedNS}).Error; err != nil {
		return err
	}
	fields, _ := Diff(&models.Episode{}, ep)
	return o.Record(tx, ep, nil, "imported", fields, nil, now)
}
