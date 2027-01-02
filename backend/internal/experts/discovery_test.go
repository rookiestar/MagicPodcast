package experts

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
)

func TestDiscoveryScopeAndSpeakers(t *testing.T) {
	env, _ := setupTracking(t, 2)
	db := env.db
	require.NoError(t, db.AutoMigrate(&models.Person{}, &models.PersonAlias{}, &models.EpisodeAppearance{}, &models.ContentSearchFragment{}))
	require.NoError(t, db.Exec("INSERT INTO podcasts_tags(podcast_id,tag_id) SELECT podcast_id,7 FROM episodes WHERE id=1").Error)
	require.NoError(t, db.Exec("INSERT INTO episodes_tags(episode_id,tag_id) VALUES(1,8),(2,7)").Error)
	require.NoError(t, db.AutoMigrate(&models.Tag{}))
	require.NoError(t, db.Create(&[]models.Tag{{ID: 7, Name: "访谈"}, {ID: 8, Name: "科技"}, {ID: 11, Name: "无关联"}}).Error)
	pid := uint(7)
	require.NoError(t, db.Create(&models.Person{ID: 7, DisplayName: "李四", StableKey: "li"}).Error)
	require.NoError(t, db.Create(&models.PersonAlias{PersonID: 7, Alias: "小李"}).Error)
	require.NoError(t, db.Create(&models.PersonUserConfirmation{EpisodeID: 1, Kind: models.PersonConfirmationKindName, PersonID: &pid, DisplayName: "李四", Status: "confirmed", SourceVersion: "artifact-1"}).Error)
	require.NoError(t, db.Create(&models.EpisodeAppearance{EpisodeID: 1, PersonID: 7, Status: "confirmed", SourceVersion: "artifact-1"}).Error)
	require.NoError(t, db.Model(&models.Episode{}).Where("id=2").Update("show_notes", "节目简介提及李四").Error)
	require.NoError(t, db.Create(&models.ContentSearchFragment{EpisodeID: 2, SourceVersion: "artifact-2", SourceKind: "transcript", Text: "提及李四", Current: true, StartMS: 6000}).Error)
	env.people.episodes[1] = confirmedView("artifact-1", personView(7, "李四", "confirmed", 1, 0))
	env.people.episodes[1].People[0].Aliases = []string{"小李"}
	grouped, err := env.svc.Discover(t.Context(), DiscoveryQuery{Mode: "person", GroupPeople: true, Query: "小李"})
	require.NoError(t, err)
	require.EqualValues(t, 1, grouped.Total)
	require.Len(t, grouped.Items, 1)
	require.EqualValues(t, 7, grouped.Items[0].MatchID)
	require.EqualValues(t, 1, grouped.Items[0].Appearances)
	scope, err := env.svc.Discover(t.Context(), DiscoveryQuery{Mode: "episode", Tags: []uint{7}, ListTags: true})
	require.NoError(t, err)
	require.Len(t, scope.Items, 2)
	require.NotNil(t, scope.AvailableTags)
	require.ElementsMatch(t, []uint{7, 8}, *scope.AvailableTags)
	for _, row := range scope.Items {
		require.NotEmpty(t, row.TagSources[7])
		require.Contains(t, row.Tags, "访谈")
	}
	_, err = env.svc.Discover(t.Context(), DiscoveryQuery{Mode: "person", GroupPeople: true, PersonID: 7})
	require.ErrorIs(t, err, ErrInvalidExpertRequest)
	for _, c := range []struct {
		q  DiscoveryQuery
		id uint
	}{
		{DiscoveryQuery{Mode: "episode", Tags: []uint{7, 8}}, 1},
		{DiscoveryQuery{Mode: "episode", PodcastTags: []uint{7}}, 1},
		{DiscoveryQuery{Mode: "episode", EpisodeTags: []uint{7}}, 2},
		{DiscoveryQuery{Mode: "episode", PodcastTags: []uint{7}, EpisodeTags: []uint{8}, Confirmed: "yes"}, 1},
		{DiscoveryQuery{Mode: "person", Query: "小李"}, 1},
		{DiscoveryQuery{Mode: "person", Query: "李老师", Aliases: []string{"小李"}}, 1},
		{DiscoveryQuery{Mode: "content", Query: "李四"}, 2},
		{DiscoveryQuery{Mode: "content", Tags: []uint{7}}, 2},
	} {
		result, err := env.svc.Discover(t.Context(), c.q)
		require.NoError(t, err)
		require.EqualValues(t, 1, result.Total, c.q)
		require.Len(t, result.Items, 1)
		require.Equal(t, c.id, result.Items[0].ID)
		if c.id == 1 {
			require.Len(t, result.Items[0].People, 1)
		} else if c.q.Mode == "content" {
			require.Empty(t, result.Items[0].People)
			require.EqualValues(t, 6000, result.Items[0].Position)
			require.Equal(t, "节目简介提及李四", result.Items[0].Notes)
			require.Equal(t, "提及李四", result.Items[0].Hit)
			require.Zero(t, result.Items[0].Speaker)
		}
	}
}

func TestDiscoveryGroupsAllEpisodesByPersonID(t *testing.T) {
	env, _ := setupTracking(t, 2)
	db := env.db
	require.NoError(t, db.AutoMigrate(&models.Person{}, &models.PersonAlias{}, &models.EpisodeAppearance{}, &models.ContentSearchFragment{}))
	require.NoError(t, db.Create(&models.Person{ID: 7, DisplayName: "李四", StableKey: "li"}).Error)
	pid := uint(7)
	for _, id := range []uint{1, 2} {
		version := fmt.Sprintf("artifact-%d", id)
		require.NoError(t, db.Create(&models.PersonUserConfirmation{EpisodeID: id, Kind: models.PersonConfirmationKindName, PersonID: &pid, DisplayName: "李四", Status: "confirmed", SourceVersion: version}).Error)
		require.NoError(t, db.Create(&models.EpisodeAppearance{EpisodeID: id, PersonID: 7, Status: "confirmed", SourceVersion: version}).Error)
		env.people.episodes[id] = confirmedView(version, personView(7, "李四", "confirmed", 1, 0))
	}
	people, err := env.svc.Discover(t.Context(), DiscoveryQuery{Mode: "person", GroupPeople: true})
	require.NoError(t, err)
	require.EqualValues(t, 1, people.Total)
	require.Len(t, people.Items, 1)
	require.EqualValues(t, 2, people.Items[0].Appearances)
	require.Len(t, people.Items[0].People, 1)
	episodes, err := env.svc.Discover(t.Context(), DiscoveryQuery{Mode: "person", PersonID: pid})
	require.NoError(t, err)
	require.Len(t, episodes.Items, 2)
}

func TestTranscriptMentionsDoNotIdentifyTheGuest(t *testing.T) {
	env, _ := setupTracking(t, 2)
	db := env.db
	require.NoError(t, db.AutoMigrate(&models.ContentSearchFragment{}))
	text := "今天我们聊聊李四在上一期的发言。"
	require.NoError(t, db.Create(&models.ContentSearchFragment{EpisodeID: 2, SourceVersion: "artifact-2", SourceKind: "transcript", Text: text, Current: true, StartMS: 1000}).Error)
	host := uint(14)
	view := env.people.episodes[2]
	view.People = []pi.PersonView{personView(host, "王五", pi.StatusConfirmed, 1, 0)}
	a := &view.Attributions[0]
	a.PersonID, a.Status, a.UserConfirmed, a.Text = &host, pi.StatusConfirmed, true, text
	env.people.episodes[2] = view
	env.setSpeech(2, host, fact(0, 1000, text))
	query := DiscoveryQuery{Mode: "content", Query: "李四"}
	results, err := env.svc.Discover(t.Context(), query)
	require.NoError(t, err)
	require.Len(t, results.Items, 1)
	item := results.Items[0]
	require.Empty(t, item.Notes)
	require.Equal(t, host, item.Speaker)
	require.Len(t, item.People, 1)
	require.Equal(t, "王五", item.People[0].PersonName)
	a.UserConfirmed = false
	env.people.episodes[2] = view
	results, err = env.svc.Discover(t.Context(), query)
	require.NoError(t, err)
	require.Zero(t, results.Items[0].Speaker)
}

func TestDiscoveryDatesPagesAndDeletedEpisodes(t *testing.T) {
	env, _ := setupTracking(t, 15)
	ctx := t.Context()
	require.NoError(t, env.db.Model(&models.Episode{}).Where("id>0").Update("published_date", "2026-07-31 23:59:59").Error)
	require.NoError(t, env.db.Model(&models.Episode{}).Where("id=1").Update("published_date", "2026-07-01 00:00:00").Error)
	require.NoError(t, env.db.Delete(&models.Episode{}, 14).Error)
	query := DiscoveryQuery{Mode: "episode", From: "2026-07-01", Until: "2026-07-31"}
	first, err := env.svc.Discover(ctx, query)
	require.NoError(t, err)
	require.Len(t, first.Items, 12)
	require.EqualValues(t, 14, first.Total)
	query.Offset = 12
	second, err := env.svc.Discover(ctx, query)
	require.NoError(t, err)
	require.Len(t, second.Items, 2)
	require.Equal(t, first.Total, second.Total)
	require.EqualValues(t, 1, second.Items[1].ID)
	seen := map[uint]bool{}
	for _, row := range append(first.Items, second.Items...) {
		require.NotEqualValues(t, 14, row.ID)
		require.False(t, seen[row.ID])
		seen[row.ID] = true
	}
	query.From = "2026-08-01"
	_, err = env.svc.Discover(ctx, query)
	require.ErrorIs(t, err, ErrInvalidExpertRequest)
	query.From = "2026-02-29"
	_, err = env.svc.Discover(ctx, query)
	require.ErrorIs(t, err, ErrInvalidExpertRequest)
}
