package personidentity

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/processing"
)

func readingFixture(t *testing.T) (*Service, EpisodeSources) {
	t.Helper()
	s, src := reviewFixture(t)
	src.Segments[0].SpeakerLabel = "第 1 段 · Speaker 1"
	src.Segments[1].SpeakerLabel = "第 1 段 · Speaker 2"
	src.Segments[2].SpeakerLabel = src.Segments[0].SpeakerLabel
	src.Segments[3].SpeakerLabel = "第 2 段 · Speaker 2"
	src.Segments[2].Text = "必须分清加班时间与实际的工作效率。"
	src.Segments[2].OverlapSpeaker = src.Segments[3].SpeakerLabel
	src = publishReviewFixture(t, s, src)
	s.WithArtifactReader(reviewReader{readingTimeline(src)})
	return s, src
}

func TestReadingSpeakerPreviewSplitRestoreAndExceptions(t *testing.T) {
	s, src := readingFixture(t)
	ctx := context.Background()
	left, right := src.Segments[0].SpeakerLabel, src.Segments[3].SpeakerLabel
	p, err := s.Prepare(ctx, src)
	require.NoError(t, err)
	draft := p.Draft
	require.NotNil(t, draft)
	act := func(m ManualMatch) {
		t.Helper()
		m.Revision = p.Revision
		m.SourceVersion = src.SourceVersion
		p, err = s.ApplyManual(ctx, src.EpisodeID, m)
		require.NoError(t, err)
		require.Equal(t, draft, p.Draft)
	}
	act(ManualMatch{Scope: "split", FragmentOrder: 4, ExpectedOrders: []int{4}})
	require.True(t, p.SplitSpeakers[right])
	require.NotEqual(t, p.ReadingSpeakers[left], p.ReadingSpeakers[right])
	require.Empty(t, p.Attributions)
	p, err = s.ListEpisodePeople(ctx, src.EpisodeID)
	require.NoError(t, err)
	require.True(t, p.SplitSpeakers[right])
	act(ManualMatch{Scope: "restore", FragmentOrder: 4, ExpectedOrders: []int{4}})
	require.Empty(t, p.SplitSpeakers)
	require.Equal(t, "Speaker 1", p.ReadingSpeakers[right])
	stale := ManualMatch{Scope: "reading", FragmentOrder: 1, DisplayName: "林", SourceVersion: src.SourceVersion, Revision: p.Revision, ExpectedOrders: []int{1, 2, 3, 4}}
	_, err = s.ApplyManual(ctx, src.EpisodeID, stale)
	require.ErrorIs(t, err, ErrSourcesChanged)
	act(ManualMatch{Scope: "reading", FragmentOrder: 1, DisplayName: "林", ExpectedOrders: []int{1, 3, 4}})
	require.Equal(t, "林", p.Attributions[3].DisplayName)
	require.Equal(t, right, p.Attributions[3].SpeakerLabel)
	require.Equal(t, "Speaker 1", p.Attributions[3].ReadingSpeaker)
	require.Nil(t, p.Attributions[1].PersonID)
	stale.ExpectedOrders = []int{1, 3, 4}
	_, err = s.ApplyManual(ctx, src.EpisodeID, stale)
	require.ErrorIs(t, err, ErrSourcesChanged)
	_, err = s.Review(ctx, src.EpisodeID, draftRequest(p), true)
	require.ErrorIs(t, err, ErrInvalidCorrection)
	act(ManualMatch{Scope: "fragment", FragmentOrder: 4, DisplayName: "周"})
	require.True(t, p.SpeakerExceptions[4])
	require.NotEqual(t, p.ReadingSpeakers[left], p.ReadingSpeakers[right])
	act(ManualMatch{Scope: "fragment", FragmentOrder: 4, Clear: true})
	require.Equal(t, p.ReadingSpeakers[left], p.ReadingSpeakers[right])
	act(ManualMatch{Scope: "reading", FragmentOrder: 1, DisplayName: "林老师", ExpectedOrders: []int{1, 3}})
	require.Nil(t, p.Attributions[3].PersonID)
	require.Equal(t, "林老师", p.Attributions[0].DisplayName)
	act(ManualMatch{Scope: "split", FragmentOrder: 1, ExpectedOrders: []int{1, 3}})
	act(ManualMatch{Scope: "reading", FragmentOrder: 1, Clear: true, ExpectedOrders: []int{1, 3}})
	require.True(t, p.SplitSpeakers[left])
	require.Nil(t, p.Attributions[0].PersonID)
}

func TestReadingSpeakerSingleConfirmationDoesNotSpread(t *testing.T) {
	s, src := readingFixture(t)
	ctx := context.Background()
	p, err := s.ApplyManual(ctx, src.EpisodeID, ManualMatch{SourceVersion: src.SourceVersion, Scope: "fragment", FragmentOrder: 4, DisplayName: "小周"})
	require.NoError(t, err)
	require.Equal(t, p.Attributions[0].ReadingSpeaker, p.Attributions[3].ReadingSpeaker)
	require.Nil(t, p.Attributions[0].PersonID)
	p, err = s.ApplyManual(ctx, src.EpisodeID, ManualMatch{SourceVersion: src.SourceVersion, Revision: p.Revision, Scope: "reading", FragmentOrder: 1, DisplayName: "小林", ExpectedOrders: []int{1, 3}})
	require.NoError(t, err)
	require.Equal(t, "小周", p.Attributions[3].DisplayName)
	require.Equal(t, "小林", p.Attributions[0].DisplayName)
	aliases, split, err := processing.ReadingAliases(ctx, s.db, src.EpisodeID, "artifact-next", readingTimeline(src), nil)
	require.NoError(t, err)
	require.Empty(t, split)
	require.Equal(t, "Speaker 1", aliases[src.Segments[3].SpeakerLabel])
}

func TestReadingSpeakerSplitBeforeRecognition(t *testing.T) {
	s, src := readingFixture(t)
	ctx := context.Background()
	left, right := src.Segments[0].SpeakerLabel, src.Segments[3].SpeakerLabel
	req := ManualMatch{SourceVersion: src.SourceVersion, Scope: "split", FragmentOrder: 4, ExpectedOrders: []int{4}}
	p, err := s.ApplyManual(ctx, src.EpisodeID, req)
	require.NoError(t, err)
	require.NotZero(t, p.Revision)
	require.Nil(t, p.Draft)
	require.Empty(t, p.Attributions)
	require.True(t, p.SplitSpeakers[right])
	require.NotEmpty(t, p.ReadingSpeakers[right])
	require.NotEqual(t, p.ReadingSpeakers[left], p.ReadingSpeakers[right])
	reopened, err := s.ListEpisodePeople(ctx, src.EpisodeID)
	require.NoError(t, err)
	require.Equal(t, p.ReadingSpeakers, reopened.ReadingSpeakers)
	req.Scope, req.Revision = "restore", p.Revision
	p, err = s.ApplyManual(ctx, src.EpisodeID, req)
	require.NoError(t, err)
	require.Greater(t, p.Revision, req.Revision)
	require.Empty(t, p.SplitSpeakers)
	require.NotEmpty(t, p.ReadingSpeakers[right])
	require.Equal(t, p.ReadingSpeakers[left], p.ReadingSpeakers[right])
	reopened, err = s.ListEpisodePeople(ctx, src.EpisodeID)
	require.NoError(t, err)
	require.Equal(t, p.ReadingSpeakers, reopened.ReadingSpeakers)
}
