package experts

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
)

func TestReviewBoundToSpecificReference(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 5)
	a := confirmedGuest(t, env, 2, 12)
	b := confirmedGuest(t, env, 3, 13)
	c := confirmedGuest(t, env, 4, 14)
	pair := env.reviewed(t, a, b)
	// 同名不同出场也需重新核对。
	_, err := env.svc.Create(ctx, CreateRequest{Appearances: []AppearanceSeed{c, pair[1]}})
	require.ErrorIs(t, err, ErrSourcesChanged)
	view := env.people.episodes[4]
	view.People[0].DisplayName = "王五"
	env.people.episodes[4] = view
	c = env.reviewed(t, c)[0]
	_, err = env.svc.Create(ctx, CreateRequest{Appearances: []AppearanceSeed{c, pair[1]}})
	require.ErrorIs(t, err, ErrSourcesChanged)
	anchor := env.people.episodes[2]
	anchor.SourceVersion = "artifact-new"
	env.people.episodes[2] = anchor
	_, err = env.svc.Create(ctx, CreateRequest{Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 12}, pair[1]}})
	require.ErrorIs(t, err, ErrSourcesChanged)
	d, err := env.svc.Create(ctx, CreateRequest{Appearances: []AppearanceSeed{c}})
	require.NoError(t, err)
	target := env.reviewTarget(t, id, b)
	_, err = env.svc.AddAppearances(ctx, d.ID, target)
	require.ErrorIs(t, err, ErrSourcesChanged)
	require.NoError(t, env.db.Model(&models.Expert{}).Where("id=?", id).Update("display_name", "身份线索已更正").Error)
	_, err = env.svc.AddAppearances(ctx, id, target)
	require.ErrorIs(t, err, ErrSourcesChanged)
	dest, err := env.svc.Get(ctx, d.ID)
	require.NoError(t, err)
	require.Len(t, dest.Appearances, 1)
	fresh := env.reviewTarget(t, id, b)
	for range 2 {
		added, err := env.svc.AddAppearances(ctx, id, fresh)
		require.NoError(t, err)
		require.Len(t, added.Appearances, 2)
	}
}

func TestRejectedSeedRequiresRestoreBeforeAdd(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 3)
	item := confirmedGuest(t, env, 2, 12)
	item.Pending = true
	_, err := env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, item))
	require.NoError(t, err)
	item.Pending = false
	stale := env.reviewTarget(t, id, item)
	q, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	q, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"reject", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	_, err = env.svc.SetStatus(ctx, id, models.ExpertStatusPaused)
	require.NoError(t, err)
	require.NoError(t, env.svc.trackBatch(ctx))
	rows, err := env.svc.previewSelections(ctx, stale, id, true)
	require.NoError(t, err)
	require.Equal(t, "rejected", rows[0].Reason)
	require.False(t, rows[0].OK)
	_, err = env.svc.AddAppearances(ctx, id, stale)
	require.ErrorIs(t, err, ErrExpertConflict)
	_, err = env.svc.AddAppearances(ctx, id, []AppearanceSeed{{EpisodeID: 2, PersonID: 12}})
	require.ErrorIs(t, err, ErrExpertConflict)
	d, err := env.svc.Get(ctx, id)
	require.NoError(t, err)
	require.Len(t, d.Appearances, 1)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"undo", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	for range 2 {
		d, err = env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, item))
		require.NoError(t, err)
		require.Len(t, d.Appearances, 2)
	}
}

func TestConcurrentCreateCannotDiscardWaiting(t *testing.T) {
	ctx := t.Context()
	env, _ := setupTracking(t, 3)
	a := confirmedGuest(t, env, 2, 12)
	b := confirmedGuest(t, env, 3, 13)
	b.Pending = true
	request := CreateRequest{Appearances: env.reviewed(t, a, b)}
	detail, err := env.svc.Create(ctx, CreateRequest{Appearances: []AppearanceSeed{a}})
	require.NoError(t, err)
	_, err = env.svc.Create(ctx, request)
	require.ErrorIs(t, err, ErrExpertConflict)
	require.Contains(t, err.Error(), "未保存")
	b = env.reviewTarget(t, detail.ID, b)[0]
	for range 2 {
		d, err := env.svc.AddAppearances(ctx, detail.ID, []AppearanceSeed{b})
		require.NoError(t, err)
		require.Len(t, d.Appearances, 1)
		require.EqualValues(t, 1, d.Stats.PendingCount)
	}
}

func TestExplicitReviewAfterRemoval(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 2)
	b := confirmedGuest(t, env, 2, 12)
	added, err := env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
	require.NoError(t, err)
	for _, a := range added.Appearances {
		if a.EpisodeID == 2 {
			_, err = env.svc.RemoveAppearance(ctx, id, a.ID, "本人移除")
			require.NoError(t, err)
		}
	}
	require.NoError(t, env.svc.trackBatch(ctx))
	overview, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Empty(t, overview.Items)
	_, err = env.svc.SetStatus(ctx, id, models.ExpertStatusPaused)
	require.NoError(t, err)
	b.Pending = true
	for range 2 {
		d, err := env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
		require.NoError(t, err)
		require.Len(t, d.Appearances, 1)
		require.EqualValues(t, 1, d.Stats.PendingCount)
	}
	q, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.EqualValues(t, 2, q.Items[0].EpisodeID)
	q, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"defer", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	require.Equal(t, trackDeferred, q.Items[0].Status)
	q, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"undo", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	detail, err := env.svc.Get(ctx, id)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 2)
	require.Zero(t, detail.Stats.PendingCount)
}

func TestUndoAfterExplicitReviewDoesNotDuplicate(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 2)
	b := confirmedGuest(t, env, 2, 12)
	added, err := env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
	require.NoError(t, err)
	for _, a := range added.Appearances {
		if a.EpisodeID == 2 {
			_, err = env.svc.RemoveAppearance(ctx, id, a.ID, "本人移除")
			require.NoError(t, err)
		}
	}
	b.Pending = true
	_, err = env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
	require.NoError(t, err)
	d, err := undoCurrent(t, env.svc, ctx, id)
	require.NoError(t, err)
	require.Len(t, d.Appearances, 2)
	require.Zero(t, d.Stats.PendingCount)
	q, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Empty(t, q.Items)
}

func TestReviewAppendDriftCannotBeReplayed(t *testing.T) {
	env, id := setupTracking(t, 4)
	ctx := t.Context()
	b := confirmedGuest(t, env, 2, 12)
	waiting := confirmedGuest(t, env, 3, 13)
	waiting.Pending = true
	stale := env.reviewTarget(t, id, b, waiting)
	_, err := env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
	require.NoError(t, err)
	_, err = env.svc.AddAppearances(ctx, id, stale)
	require.ErrorIs(t, err, ErrExpertConflict)
	fresh := env.reviewTarget(t, id, b, waiting)
	for range 2 {
		detail, err := env.svc.AddAppearances(ctx, id, fresh)
		require.NoError(t, err)
		require.Len(t, detail.Appearances, 2)
		require.EqualValues(t, 1, detail.Stats.PendingCount)
	}
}

func TestReopenedTrackedAppearanceCanBeRejectedAndRestored(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 2)
	b := confirmedGuest(t, env, 2, 12)
	b.Pending = true
	_, err := env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
	require.NoError(t, err)
	q, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	added, err := env.svc.Get(ctx, id)
	require.NoError(t, err)
	require.Len(t, added.Appearances, 2)
	for _, a := range added.Appearances {
		if a.EpisodeID == 2 {
			_, err = env.svc.RemoveAppearance(ctx, id, a.ID, "用户移除")
			require.NoError(t, err)
		}
	}
	_, err = env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
	require.NoError(t, err)
	q, err = env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	q, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"reject", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.Equal(t, trackRejected, q.Items[0].Status)
	q, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"undo", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.Equal(t, trackReview, q.Items[0].Status)
	require.NoError(t, env.db.Model(&models.PersonUserConfirmation{}).Create(&models.PersonUserConfirmation{EpisodeID: 2, UpdatedAt: time.Now()}).Error)
	q, err = env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.Equal(t, trackConflict, q.Items[0].Status)
	require.Empty(t, q.Items[0].Samples)
	_, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"confirm", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.ErrorIs(t, err, ErrSourcesChanged)

	q, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"reject", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.Equal(t, trackRejected, q.Items[0].Status)
	q, err = env.svc.ReviewTracking(ctx, id, TrackingReview{"undo", []TrackingSelection{q.Items[0].TrackingSelection}})
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.Equal(t, trackConflict, q.Items[0].Status)
	_, err = env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
	require.NoError(t, err)
	q, err = env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Len(t, q.Items, 1)
	require.Equal(t, trackReview, q.Items[0].Status)
}

func TestNewSelectionDoesNotReuseStaleAdvice(t *testing.T) {
	ctx := t.Context()
	env, _ := setupTracking(t, 4)
	a := confirmedGuest(t, env, 2, 12)
	b := confirmedGuest(t, env, 3, 13)
	c := confirmedGuest(t, env, 4, 14)
	pair := env.reviewed(t, a, b)
	old, err := env.svc.CheckSeed(ctx, IdentityRequest{Reference: pair[0], Candidate: pair[1]})
	require.NoError(t, err)
	require.Equal(t, trackConfirmed, old.Status)
	corrected := env.people.episodes[4]
	corrected.People[0].DisplayName = "小李"
	corrected.People[0].Aliases = []string{"李四"}
	env.people.episodes[4] = corrected
	b.Reviewed = old.Revision
	_, err = env.svc.CheckSeed(ctx, IdentityRequest{Reference: env.reviewed(t, c)[0], Candidate: b})
	require.ErrorIs(t, err, ErrSourcesChanged)
	current := env.reviewed(t, c, b)
	for range 2 {
		detail, err := env.svc.Create(ctx, CreateRequest{Appearances: current})
		require.NoError(t, err)
		require.Equal(t, "小李", detail.DisplayName)
		require.Len(t, detail.Appearances, 2)
	}
}

func TestExplicitReviewAfterOtherArchiveClaim(t *testing.T) {
	ctx := t.Context()
	env, id := setupTracking(t, 2)
	b := confirmedGuest(t, env, 2, 12)
	d, err := env.svc.AddAppearances(ctx, id, env.reviewTarget(t, id, b))
	require.NoError(t, err)
	for _, row := range d.Appearances {
		if row.EpisodeID == 2 {
			_, err = env.svc.RemoveAppearance(ctx, id, row.ID, "移出")
			require.NoError(t, err)
		}
	}
	b.Pending = true
	wait := env.reviewTarget(t, id, b)
	b.Pending = false
	taken, err := env.svc.Create(ctx, CreateRequest{Appearances: []AppearanceSeed{b}})
	require.NoError(t, err)
	_, err = env.svc.AddAppearances(ctx, id, wait)
	require.ErrorIs(t, err, ErrSourcesChanged)
	saved, err := env.svc.Get(ctx, taken.ID)
	require.NoError(t, err)
	require.Len(t, saved.Appearances, 1)
	q, err := env.svc.Tracking(ctx, id)
	require.NoError(t, err)
	require.Empty(t, q.Items)
}
