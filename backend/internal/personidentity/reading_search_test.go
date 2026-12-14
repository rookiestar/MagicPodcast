package personidentity

import (
	"context"
	"testing"

	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
)

func TestReadingGroupSearchRetainsEachOriginalUtteranceOnce(t *testing.T) {
	ctx := context.Background()
	s, src := reviewFixture(t)
	const left, right = "第 1 段 · Speaker 2", "第 2 段 · Speaker 1"
	src.Segments = []Segment{
		{Order: 1, SpeakerLabel: left, OverlapSpeaker: right, StartMS: 10799000, Text: "我不赞成大家在没有任务时也被要求加班。"},
		{Order: 2, SpeakerLabel: right, StartMS: 10802000, Text: "加班无法代替工作效率。"},
	}
	src = publishReviewFixture(t, s, src)
	timeline := readingTimeline(src)
	s.WithArtifactReader(reviewReader{timeline})
	require.NoError(t, s.IndexPublishedTranscript(ctx, src.EpisodeID, src.SourceVersion, "", timeline))
	check := func(personID *uint, orders ...int) {
		t.Helper()
		result, err := s.search.Search(ctx, contentsearch.Request{
			Query: "加班", Scope: contentsearch.Scope{EpisodeIDs: []uint{src.EpisodeID}},
			Filter: contentsearch.Filter{SourceKind: SourceTranscript, PersonID: personID}, Limit: 8,
		})
		require.NoError(t, err)
		var got []int
		for _, hit := range result.Hits {
			got = append(got, hit.FragmentOrder)
			segment := src.Segments[hit.FragmentOrder-1]
			require.Equal(t, src.SourceVersion, hit.SourceVersion)
			require.Equal(t, segment.StartMS, hit.StartMS)
			require.Equal(t, segment.Text, hit.Text)
			require.NotContains(t, hit.ContextBefore+hit.ContextAfter, " 段 · ")
		}
		require.ElementsMatch(t, orders, got)
		if personID != nil {
			speech, err := s.ReliableSpeech(ctx, src.EpisodeID, *personID)
			require.NoError(t, err)
			require.Len(t, speech, len(orders))
		}
	}
	check(nil, 1, 2)
	applied, err := s.ApplyManual(ctx, src.EpisodeID, ManualMatch{
		SourceVersion: src.SourceVersion, FragmentOrder: 1, Scope: "reading", ExpectedOrders: []int{1, 2}, DisplayName: "林老师",
	})
	require.NoError(t, err)
	first := applied.Attributions[0].PersonID
	require.NotNil(t, first)
	check(first, 1, 2)
	corrected, err := s.ApplyManual(ctx, src.EpisodeID, ManualMatch{
		Revision: applied.Revision, SourceVersion: src.SourceVersion, FragmentOrder: 2, Scope: "fragment", DisplayName: "周老师",
	})
	require.NoError(t, err)
	second := corrected.Attributions[1].PersonID
	require.NotNil(t, second)
	check(first, 1)
	check(second, 2)
	_, err = s.ApplyManual(ctx, src.EpisodeID, ManualMatch{
		Revision: corrected.Revision, SourceVersion: src.SourceVersion, FragmentOrder: 2, Scope: "fragment", Clear: true,
	})
	require.NoError(t, err)
	check(second)
	check(first, 1)
	check(nil, 1, 2)
	var count int64
	require.NoError(t, s.db.Model(&models.ContentSearchFragment{}).
		Where("episode_id = ? AND source_kind = ?", src.EpisodeID, SourceTranscript).Count(&count).Error)
	require.EqualValues(t, 2, count)
}
