package episodecopilot

import (
	"context"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/experts"
	"magicpodcast/internal/personidentity"
	"strings"
	"testing"
)

type wikiFixture struct {
	scope    uint
	valid    bool
	question string
}

func (w *wikiFixture) ExpertForPerson(_ context.Context, p, e uint) (*experts.ExpertRef, error) {
	if p == 9 && e == 81 {
		return &experts.ExpertRef{ID: 32}, nil
	}
	return nil, nil
}
func (w *wikiFixture) ChatSourcesCurrent(context.Context, uint, []experts.ChatSource) bool {
	return w.valid
}
func (w *wikiFixture) PersonaSources(_ context.Context, id uint, q string, only uint) ([]experts.ChatSource, error) {
	return []experts.ChatSource{{Kind: "podcast", EpisodeID: 81, PersonID: 9, SourceVersion: "artifact-1", FragmentOrder: 3}}, nil
}
func (w *wikiFixture) AnswerPersona(_ context.Context, id uint, q string, only uint) (string, []experts.ChatSource, error) {
	w.scope = only
	w.question = q
	return "AI 模拟推演 [1]", []experts.ChatSource{{Kind: "podcast", Title: "访谈", EpisodeID: 81, SourceVersion: "artifact-1", FragmentOrder: 3, PersonID: 9, PublishedAt: "2026-01-01"}}, nil
}
func TestExpertMentionChecksCurrentEpisodeAndEvidence(t *testing.T) {
	for _, valid := range []bool{true, false} {
		w := &wikiFixture{valid: valid}
		people := &fakePeopleModule{listed: personidentity.EpisodePeople{EpisodeID: 81, People: []personidentity.PersonView{{ID: 9, Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1}}}}
		loader := &fakeContextLoader{context: EpisodeContext{EpisodeID: 81, Transcript: "原文", PrivateNotes: "私人内容"}}
		service, err := NewService(loader, newFakeRuntime(), t.TempDir(), WithLibrary(&fakePeopleModule{}, &fakeSearchModule{}), WithExperts(w, people))
		require.NoError(t, err)
		events, err := service.Ask(context.Background(), QuestionRequest{EpisodeID: 81, Question: "本期观点？", TargetPersonID: 9})
		require.NoError(t, err)
		var result strings.Builder
		for ev := range events {
			if ev.Type == EventTypeAnswerDelta {
				result.WriteString(ev.Message)
			}
		}
		if valid {
			require.EqualValues(t, 81, w.scope)
		}
		require.NotContains(t, w.question, "私人内容")
		if valid {
			require.Contains(t, result.String(), "[库内 S1] 单集 81")
		} else {
			require.Empty(t, result.String())
		}
	}
}
