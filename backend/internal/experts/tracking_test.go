package experts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
)

const testTrackingProof = `{"name":"李四","name_type":"canonical","status":"confirmed","identity_anchor":{"kind":"distinctive_affiliation","key":"青木实验室","evidence":{"source":"transcript","fragment":0,"quote":"我是李四，来自青木实验室。"}}}`

func trackingFixture(t *testing.T, ep uint) pi.EpisodePeople {
	t.Helper()
	v := confirmedView(fmt.Sprintf("artifact-%d", ep))
	v.EpisodeID = ep
	var m pi.ReviewMatch
	require.NoError(t, json.Unmarshal([]byte(`{"display_name":"李四","role":"guest","speaker_label":"A","selected":true,"orders":[0,1],"relation":{"state":"direct","reason":"自我介绍","candidates":[{"level":"direct","display_name":"李四","status":"confirmed","evidence":[{"source":"transcript","fragment":0,"quote":"我是李四，来自青木实验室。"}]}]}}`), &m))
	m.Relation.Candidates[0].EvidenceLocator = testTrackingProof
	v.Draft = &pi.ReviewDraft{SourceVersion: v.SourceVersion, Matches: []pi.ReviewMatch{m}}
	for i, txt := range []string{"我是李四，来自青木实验室。", "我认为需求比速度更重要。"} {
		v.Attributions = append(v.Attributions, pi.AttributionView{SourceKind: "transcript", SourceVersion: v.SourceVersion, SpeakerLabel: "A", FragmentOrder: i, StartMS: int64(i+1) * 1000, Text: txt, Status: pi.StatusPending})
	}
	return v
}

func setupTracking(t *testing.T, n int) (*testEnv, uint) {
	t.Helper()
	env := setup(t)
	db, err := env.db.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	require.NoError(t, env.db.AutoMigrate(&models.EpisodeArtifactSet{}, &models.PersonPreparation{}, &models.PersonDraft{}, &models.PersonAppearanceOverride{}, &models.PersonUserConfirmation{}, &models.ExpertTracking{}))
	person := personView(7, "李四", pi.StatusConfirmed, 1, 0)
	person.EvidenceLocator = testTrackingProof
	env.seedEpisode(t, 1, "artifact-1", person)
	v := env.people.episodes[1]
	v.PreparationState = "ready"
	env.people.episodes[1] = v
	env.setSpeech(1, 7, fact(0, 100, "我在青木实验室工作。"))
	for i := uint(1); i <= uint(n); i++ {
		if i > 1 {
			env.seedEpisode(t, i, fmt.Sprintf("artifact-%d", i))
			env.people.episodes[i] = trackingFixture(t, i)
		}
		require.NoError(t, env.db.Create(&models.EpisodeArtifactSet{ID: i, RunID: i, EpisodeID: i, IsCurrent: true, TranscriptSHA256: strings.Repeat("a", 64)}).Error)
	}
	env.svc.people = TrackingPeople(env.db, env.people)
	detail, err := env.svc.Create(context.Background(), CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 1, PersonID: 7}}})
	require.NoError(t, err)
	return env, detail.ID
}

func TestTrackingReplayWithExplicitExclusions(t *testing.T) {
	p := trackingProfile{Names: map[string]bool{"李四": true, "lee": true}, Seeds: []trackingSeed{{PersonID: 7, Name: "李四", Anchor: "distinctive_affiliation:青木实验室"}}}
	for _, tc := range []struct {
		name, want string
		edit       func(*pi.EpisodePeople, *pi.ReviewMatch)
	}{
		{"self introduction", trackVerified, func(v *pi.EpisodePeople, m *pi.ReviewMatch) {}},
		{"career change", trackReview, func(v *pi.EpisodePeople, m *pi.ReviewMatch) {
			m.Relation.Candidates[0].EvidenceLocator = strings.ReplaceAll(testTrackingProof, "青木实验室", "云海研究院")
		}},
		{"namesakes in one episode", trackConflict, func(v *pi.EpisodePeople, m *pi.ReviewMatch) { v.Draft.Matches = append(v.Draft.Matches, *m) }},
		{"cross-show alias", trackReview, func(v *pi.EpisodePeople, m *pi.ReviewMatch) {
			m.DisplayName = "Lee"
			m.Relation.Candidates[0].DisplayName = "Lee"
		}},
		{"regular without self-intro", trackReview, func(v *pi.EpisodePeople, m *pi.ReviewMatch) {
			m.Uncertain = true
			m.Relation.State = "inferred"
			v.Attributions[0].Text = "今天聊聊用户需求。"
		}},
		{"replacement", trackConflict, func(v *pi.EpisodePeople, m *pi.ReviewMatch) { v.Attributions[1].Text = "我今天代班。" }},
		{"paraphrase", trackConflict, func(v *pi.EpisodePeople, m *pi.ReviewMatch) { v.Attributions[1].Text = "我来转述他的观点。" }},
		{"mixed speaker", trackConflict, func(v *pi.EpisodePeople, m *pi.ReviewMatch) { v.Attributions[1].SpeakerLabel = "B" }},
		{"manual correction", trackConflict, func(v *pi.EpisodePeople, m *pi.ReviewMatch) { v.Attributions[1].UserConfirmed = true }},
		{"same name only", trackReview, func(v *pi.EpisodePeople, m *pi.ReviewMatch) { m.Relation.Candidates[0].EvidenceLocator = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := trackingFixture(t, 2)
			tc.edit(&v, &v.Draft.Matches[0])
			status, d := decideTracking(p, v, v.Draft.Matches)
			require.Equal(t, tc.want, status)
			if status == trackVerified {
				require.Equal(t, uint(7), d.PersonID)
				require.Equal(t, []int{0, 1}, d.Orders)
			}
		})
	}
}

func TestTrackingAdoptionRetractionAndPause(t *testing.T) {
	ctx := context.Background()
	env, id := setupTracking(t, 2)
	ext := &scriptedExtractor{outputs: []ExtractOutput{{}, statementOutput("需求", "需求比速度更重要。", "需求比速度更重要", []int{1})}}
	env.svc.WithStatementExtractor(ext)
	for i := 0; i < 3; i++ {
		require.NoError(t, env.svc.trackBatch(ctx))
	}
	require.Equal(t, 2, ext.calls)
	result, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 2, result.Checked)
	require.Len(t, result.Items, 1)
	it := result.Items[0]
	require.Equal(t, trackVerified, it.Status)
	require.Len(t, it.Samples, 2)
	timeline, err := env.svc.Timeline(ctx, id)
	require.NoError(t, err)
	require.Len(t, timeline.Topics, 1)
	raw, err := env.people.ReliableSpeech(ctx, 2, 7)
	require.NoError(t, err)
	require.Empty(t, raw)
	verified, err := env.svc.people.ReliableSpeech(ctx, 2, 7)
	require.NoError(t, err)
	require.Len(t, verified, 2)
	_, err = env.svc.SetStatus(ctx, id, models.ExpertStatusPaused)
	require.NoError(t, err)
	env.people.episodes[2].Attributions[1].UserConfirmed = true
	invalid, err := env.svc.people.ReliableSpeech(ctx, 2, 7)
	require.NoError(t, err)
	require.Empty(t, invalid)
	timeline, err = env.svc.Timeline(ctx, id)
	require.NoError(t, err)
	require.Empty(t, timeline.Topics)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"reject", []TrackingSelection{it.TrackingSelection}})
	require.NoError(t, err)
	env.people.episodes[2].Attributions[1].UserConfirmed = false
	_, err = env.svc.SetStatus(ctx, id, models.ExpertStatusActive)
	require.NoError(t, err)
	require.NoError(t, env.svc.trackBatch(ctx))
	stillGone, err := env.svc.people.ReliableSpeech(ctx, 2, 7)
	require.NoError(t, err)
	require.Empty(t, stillGone)
}

func TestTrackingReviewAtomicityAndDrift(t *testing.T) {
	ctx := context.Background()
	env, id := setupTracking(t, 4)
	for i := uint(2); i <= 4; i++ {
		env.people.episodes[i].Draft.Matches[0].Uncertain = true
	}
	env.people.episodes[4].Attributions[1].Text = "代班"
	require.NoError(t, env.svc.trackBatch(ctx))
	result, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, result.Items, 3)
	a, b, c := result.Items[0], result.Items[1], result.Items[2]
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", []TrackingSelection{a.TrackingSelection, c.TrackingSelection}})
	require.ErrorIs(t, err, ErrInvalidExpertRequest)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", []TrackingSelection{a.TrackingSelection, b.TrackingSelection}})
	require.NoError(t, err)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"reject", []TrackingSelection{a.TrackingSelection}})
	require.ErrorIs(t, err, ErrSourcesChanged)
	facts, err := env.svc.people.ReliableSpeech(ctx, a.EpisodeID, 7)
	require.NoError(t, err)
	require.Len(t, facts, 2)
	require.NoError(t, env.db.Model(&models.Episode{}).Where("id=?", a.EpisodeID).Update("title", "不同的嘉宾").Error)
	facts, err = env.svc.people.ReliableSpeech(ctx, a.EpisodeID, 7)
	require.NoError(t, err)
	require.Empty(t, facts)
}

type trackingLiveFixture struct {
	*fakePeople
	calls int
	t     *testing.T
}

func (f *trackingLiveFixture) TrackingSources(_ Ctx, id uint) (pi.EpisodeSources, error) {
	v := trackingFixture(f.t, id)
	src := pi.EpisodeSources{EpisodeID: id, SourceVersion: v.SourceVersion}
	for _, a := range v.Attributions {
		src.Segments = append(src.Segments, pi.Segment{Order: a.FragmentOrder, Text: a.Text, SpeakerLabel: a.SpeakerLabel, StartMS: a.StartMS})
	}
	return src, nil
}

func (f *trackingLiveFixture) TrackingSuggest(_ Ctx, src pi.EpisodeSources) ([]pi.ReviewMatch, error) {
	f.calls++
	return trackingFixture(f.t, src.EpisodeID).Draft.Matches, nil
}

func TestTrackingNoDraftRespectsBudgetAndDeduplicates(t *testing.T) {
	ctx := context.Background()
	env, id := setupTracking(t, 4)
	reader := &trackingLiveFixture{fakePeople: env.people, t: t}
	env.svc.people = TrackingPeople(env.db, reader)
	for _, ep := range []uint{2, 3} {
		v := env.people.episodes[ep]
		v.Draft = nil
		v.Attributions = nil
		env.people.episodes[ep] = v
	}
	t.Setenv("MAGIC_EXPERT_TRACKING_LIMIT", "0")
	require.NoError(t, env.svc.trackBatch(ctx))
	result, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 2, result.Waiting)
	require.Equal(t, 0, reader.calls)
	// Manual and saved-draft paths remain available without model work.
	require.Equal(t, 2, result.Checked)
	t.Setenv("MAGIC_EXPERT_TRACKING_LIMIT", "1")
	for i := 0; i < 3; i++ {
		require.NoError(t, env.svc.trackBatch(ctx))
	}
	require.Equal(t, 1, reader.calls)
	result, err = env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 1, result.Requests)
	require.Equal(t, 1, result.Waiting)
	require.Equal(t, 0, result.Allowance)
	facts, err := env.svc.people.ReliableSpeech(ctx, 3, 7)
	require.NoError(t, err)
	require.Len(t, facts, 2)
	require.Nil(t, env.people.episodes[3].Draft)
	var drafts int64
	require.NoError(t, env.db.Model(&models.PersonDraft{}).Count(&drafts).Error)
	require.Zero(t, drafts)
}

func TestTrackingMoveNeedsEpisodeReviewAndUndoRestoresScope(t *testing.T) {
	ctx := context.Background()
	env, id := setupTracking(t, 2)
	require.NoError(t, env.db.Create(&models.EpisodeArtifactSet{ID:3,RunID:3,EpisodeID:3,IsCurrent:true,TranscriptSHA256:strings.Repeat("c",64)}).Error)
	env.seedEpisode(t, 3, "artifact-3", personView(8, "李四同名", pi.StatusConfirmed, 1, 0))
	env.setSpeech(3, 8, fact(0, 0, "我在别的实验室。"))
	target, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四同名", Appearances: []AppearanceSeed{{EpisodeID: 3, PersonID: 8}}})
	require.NoError(t, err)
	require.NoError(t, env.svc.trackBatch(ctx))
	getLink := func() uint {
		var a models.ExpertAppearance
		require.NoError(t, env.db.Where("expert_id=? AND episode_id=2 AND status='active'", id).First(&a).Error)
		return a.ID
	}
	req := SplitRequest{TargetExpertID: target.ID, AppearanceIDs: []uint{getLink()}}
	_, err = env.svc.Split(ctx, id, req)
	require.ErrorIs(t, err, ErrExpertConflict)
	_, err = env.svc.Merge(ctx, target.ID, id)
	require.ErrorIs(t, err, ErrExpertConflict)

	// Explicit application under the current transcript turns this into a
	// local fact. Moving it and undoing the move no longer needs the overlay.
	v := env.people.episodes[2]
	v.People = []pi.PersonView{personView(7, "李四", pi.StatusConfirmed, 2, 0)}
	pid := uint(7)
	for i := range v.Attributions {
		v.Attributions[i].PersonID = &pid
		v.Attributions[i].Status = pi.StatusConfirmed
		v.Attributions[i].UserConfirmed = true
	}
	env.people.episodes[2] = v
	env.setSpeech(2, 7, fact(0, 1000, v.Attributions[0].Text), fact(1, 2000, v.Attributions[1].Text))
	require.NoError(t, env.db.Create(&models.PersonPreparation{EpisodeID: 2, Revision: 2}).Error)
	require.NoError(t, env.svc.trackBatch(ctx))
	req.AppearanceIDs = []uint{getLink()}
	_, err = env.svc.Split(ctx, id, req)
	require.NoError(t, err)
	require.NoError(t, env.svc.trackBatch(ctx))
	overview, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Empty(t, overview.Items)
	_, err = undoCurrent(t, env.svc, ctx, id)
	require.NoError(t, err)
	overview, err = env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, overview.Items, 1)
	require.Equal(t, trackConfirmed, overview.Items[0].Status)
}

func TestCitationRechecksSystemVerifiedSpeechWithoutPromotingIt(t *testing.T) {
	env, id := setupTracking(t, 2)
	ctx := t.Context()
	require.NoError(t, env.svc.trackBatch(ctx))
	read, err := env.svc.EvidencePeople(ctx, id, 2)
	require.NoError(t, err)
	require.Nil(t, read.Draft)
	require.Equal(t, "expert_verified", read.Attributions[1].EvidenceKind)
	require.Equal(t, uint(7), *read.Attributions[1].PersonID)
	require.False(t, read.Attributions[1].UserConfirmed)
	require.Nil(t, env.people.episodes[2].Attributions[1].PersonID)
	env.people.episodes[2].Attributions[1].UserConfirmed = true
	invalid, err := env.svc.EvidencePeople(ctx, id, 2)
	require.NoError(t, err)
	require.NotEqual(t, "expert_verified", invalid.Attributions[1].EvidenceKind)
}
