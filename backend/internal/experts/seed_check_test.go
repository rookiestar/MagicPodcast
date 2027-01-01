package experts

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
)

func confirmedGuest(t *testing.T, env *testEnv, id uint, guest uint) AppearanceSeed {
	t.Helper()
	v := env.people.episodes[id]
	guestView := personView(guest, "李四", pi.StatusConfirmed, 2, 0)
	guestView.EvidenceLocator = testTrackingProof
	v.People = []pi.PersonView{guestView}
	for i := range v.Attributions {
		a := &v.Attributions[i]
		a.UserConfirmed = true
		a.PersonID = &guest
		a.Status = pi.StatusConfirmed
	}
	env.people.episodes[id] = v
	env.setSpeech(id, guest, fact(0, 1000, v.Attributions[0].Text))
	return env.reviewed(t, AppearanceSeed{EpisodeID: id, PersonID: guest})[0]
}

func TestSeedChecksRespectBudgetDriftAndConsent(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 4)
	reader := &trackingLiveFixture{fakePeople: env.people, t: t}
	env.svc.people = TrackingPeople(env.db, reader)
	candidate := confirmedGuest(t, env, 2, 8)
	_, invalidErr := env.svc.CheckSeed(ctx, IdentityRequest{Candidate: candidate, Reference: AppearanceSeed{Reviewed: "invalid"}})
	require.ErrorIs(t, invalidErr, ErrInvalidExpertRequest)
	candidate = env.reviewTarget(t, id, candidate)[0]
	req := IdentityRequest{ExpertID: id, Candidate: candidate}
	t.Setenv("MAGIC_EXPERT_TRACKING_LIMIT", "0")
	result, err := env.svc.CheckSeed(ctx, req)
	require.NoError(t, err)
	require.Equal(t, trackConfirmed, result.Status)
	require.NotEmpty(t, result.Samples)
	require.Zero(t, reader.calls)
	view := env.people.episodes[2]
	view.Draft = nil
	env.people.episodes[2] = view
	result, err = env.svc.CheckSeed(ctx, req)
	require.NoError(t, err)
	require.Equal(t, trackWaiting, result.Status)
	require.Zero(t, reader.calls)
	t.Setenv("MAGIC_EXPERT_TRACKING_LIMIT", "1")
	result, err = env.svc.CheckSeed(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 1, result.Requests)
	require.Equal(t, 1, reader.calls)
	for range 2 {
		result, err = env.svc.CheckSeed(ctx, req)
		require.NoError(t, err)
		require.Zero(t, result.Requests)
	}
	require.Equal(t, 1, reader.calls)
	detail, err := env.svc.Get(ctx, id)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 1)
	require.NoError(t, env.db.Model(&models.PersonUserConfirmation{}).Create(&models.PersonUserConfirmation{EpisodeID: 2, UpdatedAt: time.Now()}).Error)
	_, err = env.svc.AddAppearances(ctx, id, []AppearanceSeed{candidate})
	require.ErrorIs(t, err, ErrSourcesChanged)
}

func TestDeferredSelectionDoesNotEnterEvidence(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 4)
	second := confirmedGuest(t, env, 2, 10)
	third := confirmedGuest(t, env, 3, 11)
	third.Pending = true
	pair := env.reviewTarget(t, id, second, third)
	second, third = pair[0], pair[1]
	detail, err := env.svc.AddAppearances(ctx, id, []AppearanceSeed{second, third})
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 2)
	overview, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, overview.Items, 1)
	require.Equal(t, trackReview, overview.Items[0].Status)
	require.EqualValues(t, 3, overview.Items[0].EpisodeID)
	require.NotEmpty(t, overview.Items[0].Samples)
	again, err := env.svc.AddAppearances(ctx, id, []AppearanceSeed{second, third})
	require.NoError(t, err)
	require.Len(t, again.Appearances, 2)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", []TrackingSelection{overview.Items[0].TrackingSelection}})
	require.NoError(t, err)
	updated, err := env.svc.Get(ctx, id)
	require.NoError(t, err)
	require.Len(t, updated.Appearances, 3)
}

func TestFirstSelectionKeepsReviewSeparate(t *testing.T) {
	env, _ := setupTracking(t, 4)
	first := confirmedGuest(t, env, 2, 11)
	second := confirmedGuest(t, env, 3, 12)
	second.Pending = true
	second = env.reviewed(t, first, second)[1]
	created, err := env.svc.Create(t.Context(), CreateRequest{Appearances: []AppearanceSeed{first, second}})
	require.NoError(t, err)
	require.Len(t, created.Appearances, 1)
	review, err := env.svc.Tracking(t.Context(), created.ID)
	require.NoError(t, err)
	require.Len(t, review.Items, 1)
	require.Equal(t, trackReview, review.Items[0].Status)
	_, err = env.svc.ReviewTracking(t.Context(), created.ID, TrackingReview{"reject", []TrackingSelection{review.Items[0].TrackingSelection}})
	require.NoError(t, err)
	other := confirmedGuest(t, env, 4, 14)
	_, err = env.svc.AddAppearances(t.Context(), created.ID, []AppearanceSeed{other, second})
	require.ErrorIs(t, err, ErrSourcesChanged)
	detail, err := env.svc.Get(t.Context(), created.ID)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 1)
}

func TestIdentityEvidenceAndCounterexamples(t *testing.T) {
	profile := trackingProfile{Names: map[string]bool{"李四": true}, Seeds: []trackingSeed{{Name: "李四", PersonID: 7, Anchor: "distinctive_affiliation:青木实验室"}}}
	for _, tc := range []struct {
		name string
		edit func(*pi.EpisodePeople)
		want string
	}{
		{"direct", func(v *pi.EpisodePeople) {}, trackConfirmed},
		{"forged affiliation", func(v *pi.EpisodePeople) {
			v.Attributions[0].Text = "我是李四，来自云朵实验室。"
			v.Draft.Matches[0].Relation.Candidates[0].Evidence[0].Quote = "我是李四"
		}, trackReview},
		{"duplicate order", func(v *pi.EpisodePeople) { v.Draft.Matches[0].Orders = []int{0, 0} }, trackConflict},
		{"out of order", func(v *pi.EpisodePeople) { v.Draft.Matches[0].Orders = []int{1, 0} }, trackConflict},
		{"stale fragment", func(v *pi.EpisodePeople) { v.Attributions[0].SourceVersion = "artifact-old" }, trackConflict},
		{"replacement host", func(v *pi.EpisodePeople) { v.Draft.Matches[0].Relation.Reason = "今天代班主持" }, trackConflict},
		{"replay", func(v *pi.EpisodePeople) { v.Attributions[1].Text = "现在重播往期录音。" }, trackConflict},
		{"preview", func(v *pi.EpisodePeople) {
			v.Attributions[0].Text = "这是片头预告：我是李四，来自青木实验室。"
		}, trackConflict},
		{"unverified speaker", func(v *pi.EpisodePeople) { v.Attributions[0].PersonID = nil }, trackConflict},
		{"split speaker", func(v *pi.EpisodePeople) { v.SplitSpeakers = map[string]bool{"A": true} }, trackConflict},
		{"mention only", func(v *pi.EpisodePeople) { v.Attributions[0].Text = "上期的李四今天没有参加本期录制。" }, trackReview},
		{"career change", func(v *pi.EpisodePeople) { v.Attributions[1].Text = "我换到新的实验室了。" }, trackConfirmed},
		{"namesakes", func(v *pi.EpisodePeople) { v.Draft.Matches = append(v.Draft.Matches, v.Draft.Matches[0]) }, trackConflict},
		{"reassigned", func(v *pi.EpisodePeople) {
			other := uint(9)
			v.Attributions[1].PersonID = &other
		}, trackConflict},
		{"changed speaker", func(v *pi.EpisodePeople) { v.Attributions[1].SpeakerLabel = "Y" }, trackConflict},
		{"substitute", func(v *pi.EpisodePeople) { v.Attributions[1].Text = "我今天代班。" }, trackConflict},
		{"reported", func(v *pi.EpisodePeople) { v.Attributions[1].Text = "我转述他的观点。" }, trackConflict},
		{"correction", func(v *pi.EpisodePeople) { v.Attributions[0].UserConfirmed = false }, trackConflict},
		{"fictitious quote", func(v *pi.EpisodePeople) { v.Attributions[0].Text = "我们讨论的是新闻。" }, trackReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := trackingFixture(t, 2)
			id := uint(8)
			for i := range v.Attributions {
				a := &v.Attributions[i]
				a.UserConfirmed = true
				a.Status = pi.StatusConfirmed
				a.PersonID = &id
			}
			tc.edit(&v)
			row := SeedPreview{PersonID: id, PersonName: "李四"}
			d := compareSelection(profile, v, row, v.Draft.Matches, IdentityResult{})
			require.Equal(t, tc.want, d.Status)
			if tc.name == "reassigned" {
				require.Len(t, d.Samples, 1)
				require.Equal(t, 0, d.Samples[0].FragmentOrder)
			}
			if tc.name == "reported" {
				require.Len(t, d.Samples, 2)
				require.Empty(t, d.Samples[0].Caution)
				require.NotEmpty(t, d.Samples[1].Caution)
				require.Equal(t, 1, d.Samples[1].FragmentOrder)
			}
			if tc.name == "direct" {
				require.Len(t, d.Samples, 2)
				require.Contains(t, d.Warning, "一致")
			}
		})
	}
}

func TestEightEpisodesWithMentionAndDeferredCandidates(t *testing.T) {
	ctx := t.Context()
	env, _ := setupTracking(t, 9)
	var selected []AppearanceSeed
	for id := uint(2); id <= 8; id++ {
		item := confirmedGuest(t, env, id, id+10)
		item.Pending = id > 6
		selected = append(selected, item)
	}
	selected = env.reviewed(t, selected...)
	// 第八集提到此人，逐字稿里没有归属于本人的出场。
	mention := AppearanceSeed{EpisodeID: 9, PersonID: 12}
	view := env.people.episodes[9]
	view.Attributions[0].Text = "上周李四谈过这个问题。"
	env.people.episodes[9] = view
	preview, err := env.svc.PreviewSeeds(ctx, append(selected, mention))
	require.NoError(t, err)
	require.Len(t, preview, 8)
	require.False(t, preview[7].OK)
	_, err = env.svc.Create(ctx, CreateRequest{Appearances: append(selected, mention)})
	require.ErrorAs(t, err, new(*SeedInvalidError))
	_, err = env.svc.Create(ctx, CreateRequest{Appearances: selected[5:]})
	require.ErrorIs(t, err, ErrInvalidExpertRequest)
	for range 2 {
		created, err := env.svc.Create(ctx, CreateRequest{Appearances: selected})
		require.NoError(t, err)
		require.Len(t, created.Appearances, 5)
		require.EqualValues(t, 5, created.Stats.ValidCount)
		require.EqualValues(t, 2, created.Stats.PendingCount)
		queue, err := env.svc.Tracking(ctx, created.ID)
		require.NoError(t, err)
		require.Len(t, queue.Items, 2)
		for _, item := range queue.Items {
			require.Contains(t, []uint{7, 8}, item.EpisodeID)
			require.Equal(t, trackReview, item.Status)
		}
	}
}

func TestDeferredSelectionSurvivesProfileDriftWithoutRevivingEvidence(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 4)
	later := confirmedGuest(t, env, 2, 8)
	later.Pending = true
	_, err := env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, confirmedGuest(t, env, 3, 9), later))
	require.NoError(t, err)
	q, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	original := q.Items[0].TrackingSelection
	_, err = env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, confirmedGuest(t, env, 4, 10)))
	require.NoError(t, err)
	require.NoError(t, env.svc.trackBatch(ctx))
	q, err = env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.Equal(t, trackConflict, q.Items[0].Status)
	require.Empty(t, q.Items[0].Samples)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", []TrackingSelection{original}})
	require.ErrorIs(t, err, ErrSourcesChanged)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"reject", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	require.NoError(t, env.svc.trackBatch(ctx))
	detail, err := env.svc.Get(ctx, id)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 3)
}

func TestSeedCheckLimitsContextToCurrentSpeech(t *testing.T) {
	target, other := uint(9), uint(10)
	v := pi.EpisodePeople{EpisodeID: 2, SourceVersion: "artifact-2"}
	src := pi.EpisodeSources{EpisodeID: v.EpisodeID, SourceVersion: v.SourceVersion, OriginalBytes: []byte("整份录音"), ShowNotes: "无关说明", PodcastDescription: "节目资料"}
	for i := 0; i < 8; i++ {
		src.Segments = append(src.Segments, pi.Segment{Order: i, Text: "上下文"})
		a := pi.AttributionView{FragmentOrder: i, SourceVersion: v.SourceVersion, SourceKind: pi.SourceTranscript, PersonID: &other, UserConfirmed: true, Status: pi.StatusConfirmed}
		switch i {
		case 2:
			a.PersonID = &target
		case 4:
			a.PersonID = &target
			a.UserConfirmed = false
		case 6:
			a.PersonID = &target
			a.SourceVersion = "artifact-old"
		}
		v.Attributions = append(v.Attributions, a)
	}
	limited := seedCheckSources(src, v, target)
	require.Empty(t, limited.OriginalBytes)
	require.Empty(t, limited.ShowNotes)
	require.Empty(t, limited.PodcastDescription)
	require.Equal(t, src.Segments[1:4], limited.Segments)
	require.Empty(t, seedCheckSources(src, v, 11).Segments)
	require.Len(t, src.Segments, 8)
}

func TestIntroductionRetainsContext(t *testing.T) {
	for _, item := range []struct {
		text   string
		accept bool
	}{
		{"我是林夏，来自青木实验室。", true},
		{"我之前是咨询师。我是林夏。", true},
		{"你说如果我是林夏，我会怎么回答？", false},
		{"我是林夏青，今天来讨论。", false},
		{"对方说：“我是林夏，来自实验室。”", false},
		{"大家问我是林夏吗？", false},
	} {
		require.Equal(t, item.accept, validIntroduction(item.text, "我是林夏", "林夏"), item.text)
	}
}

type interruptedSeedReader struct {
	*trackingLiveFixture
	cause error
}

func (r *interruptedSeedReader) TrackingSuggest(_ Ctx, _ pi.EpisodeSources) ([]pi.ReviewMatch, error) {
	r.calls++
	return nil, r.cause
}

func TestUnknownSeedRequestsAreNotResent(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) {
			t.Setenv("MAGIC_EXPERT_TRACKING_LIMIT", "2")
			env, id := setupTracking(t, 3)
			reader := &interruptedSeedReader{&trackingLiveFixture{fakePeople: env.people, t: t}, cause}
			env.svc.people = TrackingPeople(env.db, reader)
			candidate := confirmedGuest(t, env, 2, 8)
			view := env.people.episodes[2]
			view.Draft = nil
			env.people.episodes[2] = view
			candidate = env.reviewTarget(t, id, candidate)[0]
			req := IdentityRequest{ExpertID: id, Candidate: candidate}
			out, err := env.svc.CheckSeed(t.Context(), req)
			if cause == context.Canceled {
				require.ErrorIs(t, err, context.Canceled)
			} else {
				require.NoError(t, err)
				require.Equal(t, trackFailed, out.Status)
			}
			require.Equal(t, 1, out.Requests)
			for range 3 {
				res, err := env.svc.CheckSeed(t.Context(), req)
				require.NoError(t, err)
				require.Equal(t, trackFailed, res.Status)
				require.Zero(t, res.Requests)
				require.Contains(t, res.Reason, "未知")
			}
			require.Equal(t, 1, reader.calls)
			remaining, err := env.svc.trackingAllowance(t.Context())
			require.NoError(t, err)
			require.Equal(t, 1, remaining)
		})
	}
}

func TestPendingConflictCannotBecomeBulkConfirmation(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 4)
	var seeds []AppearanceSeed
	for _, ep := range []uint{2, 3} {
		seed := confirmedGuest(t, env, ep, 10+ep)
		view := env.people.episodes[ep]
		view.People = append(view.People, personView(ep+20, "李四", pi.StatusConfirmed, 1, 0))
		env.people.episodes[ep] = view
		seed = env.reviewTarget(t, id, seed)[0]
		result, err := env.svc.CheckSeed(ctx, IdentityRequest{ExpertID: id, Candidate: seed})
		require.NoError(t, err)
		require.Equal(t, trackConflict, result.Status)
		seed.Pending = true
		seeds = append(seeds, seed)
	}
	_, err := env.svc.AddAppearances(ctx, id, seeds)
	require.NoError(t, err)
	q, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, q.Items, 2)
	var selection []TrackingSelection
	for _, item := range q.Items {
		require.Equal(t, trackConflict, item.Status)
		selection = append(selection, item.TrackingSelection)
	}
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", selection})
	require.Error(t, err)
	// 历史版本可能已写成普通待核对，直接调用确认也应重新核对身份。
	require.NoError(t, env.db.Model(&models.ExpertTracking{}).Where("expert_id=?", id).Update("status", trackReview).Error)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", selection})
	require.ErrorIs(t, err, ErrSourcesChanged)
	detail, err := env.svc.Get(ctx, id)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 1)
}
