package experts

import (
	"context"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	pi "magicpodcast/internal/personidentity"
)

// Opt in with the path of an isolated replay copy. The database is opened
// read-only and only aggregate counters leave the fixture.
func TestTrackingReadOnlyReplay(t *testing.T) {
	path := os.Getenv("EXPERT_REPLAY_COPY")
	if path == "" {
		t.Skip("set EXPERT_REPLAY_COPY to an isolated replay database")
	}
	db, err := gorm.Open(sqlite.Open("file:"+path+"?mode=ro"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	base, err := pi.NewService(db, nil)
	require.NoError(t, err)
	eps, err := trackingEpisodes(db, 0)
	require.NoError(t, err)
	sort.Slice(eps, func(i, j int) bool { return eps[i].Published < eps[j].Published })
	profiles := map[uint]trackingProfile{}
	var drafted, eligible, linked, linkedFacts, accepted, correct, wrong, review, missing int
	for _, ep := range eps {
		view, err := base.ListEpisodePeople(context.Background(), ep.ID)
		require.NoError(t, err)
		if view.Draft == nil || view.Draft.Outdated {
			continue
		}
		drafted++
		truth := map[uint]bool{}
		for _, person := range view.People {
			if person.Status == pi.StatusConfirmed && person.ConfirmedSpeech > 0 {
				truth[person.ID] = true
			}
		}
		// Mask this episode's manual decisions before testing a live draft.
		// This still measures consistency, since users may have edited names.
		masked := view
		masked.People = nil
		masked.Attributions = append([]pi.AttributionView{}, view.Attributions...)
		for i := range masked.Attributions {
			a := &masked.Attributions[i]
			a.Status, a.UserConfirmed, a.PersonID = pi.StatusPending, false, nil
		}
		matches := append([]pi.ReviewMatch{}, view.Draft.Matches...)
		for i := range matches {
			matches[i].Applied = false
			matches[i].PersonID = 0
		}
		for pid, p := range profiles {
			if truth[pid] {
				eligible++
			}
			state, d := decideTracking(p, view, view.Draft.Matches)
			if state == trackConfirmed {
				require.Equal(t, pid, d.PersonID)
				require.True(t, truth[pid])
				linked++
				linkedFacts += len(d.Orders)
			}
			state, d = decideTracking(p, masked, matches)
			switch state {
			case trackVerified:
				accepted++
				accurate := truth[pid]
				for _, order := range d.Orders {
					match := false
					for _, a := range view.Attributions {
						if a.FragmentOrder == order && a.PersonID != nil && *a.PersonID == pid && a.UserConfirmed {
							match = true
						}
					}
					accurate = accurate && match
				}
				if accurate {
					correct++
				} else {
					wrong++
				}
			case trackReview, trackConflict:
				review++
			}
			if truth[pid] && state != trackVerified {
				missing++
			}
		}
		for _, x := range view.People {
			if !truth[x.ID] || len(profiles[x.ID].Seeds) > 0 {
				continue
			}
			profiles[x.ID] = trackingProfile{Names: map[string]bool{strings.ToLower(x.DisplayName): true}, Seeds: []trackingSeed{{
				EpisodeID: ep.ID, PodcastID: ep.PodcastID, PersonID: x.ID, Name: x.DisplayName, Anchor: pi.TrackingAnchor(x.DisplayName, x.EvidenceLocator),
			}}}
		}
	}
	t.Logf("transcripts=%d current drafts=%d seeds=%d repeat=%d confirmed links=%d fragments=%d masked auto=%d correct=%d wrong=%d missed=%d review=%d", len(eps), drafted, len(profiles), eligible, linked, linkedFacts, accepted, correct, wrong, missing, review)
	require.Zero(t, wrong)
}
