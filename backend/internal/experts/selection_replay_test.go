package experts

import (
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	pi "magicpodcast/internal/personidentity"
)

// 回放仅消费隔离副本已有的草稿与人工事实。先按发布时间固定前半为参照，
// 后半不更新人名、别名或参照出场。只记录汇总数据，不导出节目内容。
// 待确认：历史副本曾参与调试，#950 仍缺调试前独立封存的人工作答、真机与同场旧版人工操作记录。
func TestSelectionReplay(t *testing.T) {
	path := os.Getenv("EXPERT_REPLAY_COPY")
	if path == "" {
		t.Skip("requires read-only replay copy")
	}
	db, err := gorm.Open(sqlite.Open("file:"+path+"?mode=ro"), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	people, err := pi.NewService(db, nil)
	require.NoError(t, err)
	eps, err := trackingEpisodes(db, 0)
	require.NoError(t, err)
	sort.SliceStable(eps, func(i, j int) bool {
		if eps[i].Published == eps[j].Published {
			return eps[i].ID < eps[j].ID
		}
		return eps[i].Published < eps[j].Published
	})
	profiles := map[uint]trackingProfile{}
	var cases []pi.EpisodePeople
	shows := make(map[uint]uint)
	for _, ep := range eps {
		shows[ep.ID] = ep.PodcastID
		view, err := people.ListEpisodePeople(t.Context(), ep.ID)
		require.NoError(t, err)
		if view.Draft == nil || view.Draft.Outdated || view.Draft.SourceVersion != view.SourceVersion {
			continue
		}
		cases = append(cases, view)
	}
	require.Greater(t, len(cases), 1)
	split := len(cases) / 2
	referenceShows := make(map[uint]bool)
	queryShows := make(map[uint]bool)
	querySpeakers := make(map[uint]bool)
	var sharedEpisodes, sharedSpeakers, sharedShows int
	for _, view := range cases[:split] {
		referenceShows[shows[view.EpisodeID]] = true
	}
	for _, view := range cases[split:] {
		show := shows[view.EpisodeID]
		if referenceShows[show] {
			sharedEpisodes++
			if !queryShows[show] {
				sharedShows++
			}
		}
		queryShows[show] = true
		for _, person := range view.People {
			if person.Status == pi.StatusConfirmed && person.ConfirmedSpeech > 0 {
				querySpeakers[person.ID] = true
			}
		}
	}
	for _, view := range cases[:split] {
		for _, person := range view.People {
			if person.Status != pi.StatusConfirmed || person.ConfirmedSpeech == 0 || len(profiles[person.ID].Seeds) > 0 {
				continue
			}
			p := trackingProfile{Names: map[string]bool{}, Seeds: []trackingSeed{{EpisodeID: view.EpisodeID, PersonID: person.ID, Name: person.DisplayName, Anchor: pi.TrackingAnchor(person.DisplayName, person.EvidenceLocator)}}}
			for _, name := range append([]string{person.DisplayName}, person.Aliases...) {
				if name != "" {
					p.Names[strings.ToLower(strings.TrimSpace(name))] = true
				}
			}
			profiles[person.ID] = p
		}
	}
	require.NotEmpty(t, profiles)
	for personID := range profiles {
		if querySpeakers[personID] {
			sharedSpeakers++
		}
	}
	t.Logf("eligible_episodes=%d excluded_episodes=%d reference_shows=%d test_shows=%d overlapping_shows=%d test_episodes_in_overlapping_shows=%d reference_people=%d test_people=%d overlapping_people=%d", len(cases), len(eps)-len(cases), len(referenceShows), len(queryShows), sharedShows, sharedEpisodes, len(profiles), len(querySpeakers), sharedSpeakers)
	type totals struct {
		Confirmed, Missed, Wrong, Review, Conflict, Deferred, Failures, Requests int
	}
	var baseline, assisted totals
	var eligible, seen, verifiedOther, unavailable int
	var durations []time.Duration
	for _, view := range cases[split:] {
		for id, p := range profiles {
			for _, person := range view.People {
				if person.Status != pi.StatusConfirmed || person.ConfirmedSpeech == 0 {
					unavailable++
					continue
				}
				if !p.matches(append([]string{person.DisplayName}, person.Aliases...)...) {
					if person.ID == id {
						eligible++
						baseline.Missed++
						assisted.Missed++
					} else {
						verifiedOther++
					}
					continue
				}
				// 同一单集的人工编号可能直接泄露是否同人。为测试出场提供独立编号，
				// 保留人工发言段归属，清除草稿与跨集人物编号的关联。
				candidateID := ^person.ID
				isolated := view
				isolated.People = append([]pi.PersonView{}, view.People...)
				for i := range isolated.People {
					if isolated.People[i].ID == person.ID {
						isolated.People[i].ID = candidateID
					}
				}
				isolated.Attributions = append([]pi.AttributionView{}, view.Attributions...)
				for i := range isolated.Attributions {
					a := &isolated.Attributions[i]
					if a.PersonID != nil && *a.PersonID == person.ID {
						a.PersonID = &candidateID
					}
				}
				isolated.Draft = nil
				truth := person.ID == id
				if truth {
					eligible++
				}
				seen++
				row := SeedPreview{EpisodeID: view.EpisodeID, PersonID: candidateID, PersonName: person.DisplayName}
				queue := func(counts *totals, state string) {
					switch state {
					case trackConfirmed, trackVerified:
						if truth {
							counts.Confirmed++
						} else {
							counts.Wrong++
						}
					case trackReview:
						counts.Review++
					case trackConflict:
						counts.Conflict++
					default:
						counts.Failures++
					}
					if truth && !trackingAccepted(state) {
						counts.Deferred++
					}
				}
				queue(&baseline, trackReview)
				masked := append([]pi.ReviewMatch{}, view.Draft.Matches...)
				for i := range masked {
					masked[i].Applied = false
					masked[i].PersonID = 0
				}
				start := time.Now()
				status, d := decideTracking(p, isolated, nil)
				if status != trackConfirmed || d.PersonID != candidateID {
					status = compareSelection(p, isolated, row, masked, IdentityResult{}).Status
				}
				durations = append(durations, time.Since(start))
				queue(&assisted, status)
			}
		}
	}
	require.Positive(t, seen)
	require.Positive(t, eligible)
	t.Logf("non_matching_pairs=%d, unusable_pairs=%d", verifiedOther, unavailable)
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	for _, run := range []struct {
		name string
		data totals
	}{{"manual", baseline}, {"assisted", assisted}} {
		c := run.data
		require.Equal(t, eligible, c.Confirmed+c.Missed+c.Deferred)
		require.Equal(t, seen, c.Confirmed+c.Wrong+c.Review+c.Conflict+c.Failures)
		t.Logf("%s: references=%d test_episodes=%d known_repeat=%d matched=%d linked=%d wrong=%d missed=%d pending_positive=%d review=%d conflict=%d failures=%d queue_per_10=%.2f requests=%d", run.name, split, len(cases)-split, eligible, seen, c.Confirmed, c.Wrong, c.Missed, c.Deferred, c.Review, c.Conflict, c.Failures, float64(c.Review+c.Conflict)*10/float64(len(cases)-split), c.Requests)
		require.Zero(t, c.Wrong)
	}
	t.Logf("saved drafts only; compute p50=%s p95=%s, no external requests", durations[len(durations)/2], durations[(len(durations)*95+99)/100-1])
}
