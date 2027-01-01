package experts

import (
	"context"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
	"testing"
)

func undoCurrent(t *testing.T, s *Service, ctx context.Context, id uint) (*ExpertDetail, error) {
	t.Helper()
	preview, err := s.PreviewUndo(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, preview.Operation)
	return s.Undo(ctx, id, preview.Operation.ID)
}

func TestUndoOnlyAppliesToPreview(t *testing.T) {
	ctx := t.Context()
	env := setup(t)
	env.seedEpisode(t, 2, "version", personView(3, "李四", personidentity.StatusConfirmed, 1, 0))
	detail, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	name := "李先生"
	_, err = env.svc.Update(ctx, detail.ID, UpdateRequest{DisplayName: &name})
	require.NoError(t, err)
	a, err := env.svc.PreviewUndo(ctx, detail.ID)
	require.NoError(t, err)
	b, err := env.svc.PreviewUndo(ctx, detail.ID)
	require.NoError(t, err)
	restored, err := env.svc.Undo(ctx, detail.ID, a.Operation.ID)
	require.NoError(t, err)
	require.Equal(t, "李四", restored.DisplayName)
	_, err = env.svc.Undo(ctx, detail.ID, b.Operation.ID)
	require.ErrorIs(t, err, ErrSourcesChanged)
	current, err := env.svc.PreviewUndo(ctx, detail.ID)
	require.NoError(t, err)
	require.NoError(t, env.db.Create(&models.ExpertChatWorkspace{ExpertID: detail.ID, Owner: "owner", Version: 1, Payload: "saved"}).Error)
	_, err = env.svc.Undo(ctx, detail.ID, current.Operation.ID)
	require.ErrorIs(t, err, ErrSourcesChanged)
	_, err = env.svc.Get(ctx, detail.ID)
	require.NoError(t, err)
	var saved models.ExpertChatWorkspace
	require.NoError(t, env.db.First(&saved).Error)
	require.Equal(t, "saved", saved.Payload)
}

func TestSplitUndoKeepsNewConversationAndConclusions(t *testing.T) {
	ctx := t.Context()
	env := setup(t)
	env.seedEpisode(t, 2, "v1", personView(3, "李四", personidentity.StatusConfirmed, 1, 0))
	env.seedEpisode(t, 3, "v2", personView(8, "李四", personidentity.StatusConfirmed, 2, 0))
	detail, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四", Appearances: env.reviewed(t, AppearanceSeed{EpisodeID: 2, PersonID: 3}, AppearanceSeed{EpisodeID: 3, PersonID: 8})})
	require.NoError(t, err)
	_, err = env.svc.Split(ctx, detail.ID, SplitRequest{AppearanceIDs: []uint{detail.Appearances[1].ID}, NewExpert: &CreateRequest{DisplayName: "新档案"}})
	require.NoError(t, err)
	list, err := env.svc.List(ctx, ListQuery{Query: "新档案"})
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	target := list.Items[0].ID
	preview, err := env.svc.PreviewUndo(ctx, detail.ID)
	require.NoError(t, err)
	require.False(t, preview.Blocked)
	saved := models.ExpertChatWorkspace{Owner: "other", ExpertID: target, Version: 2, Payload: "saved conclusions"}
	require.NoError(t, env.db.Create(&saved).Error)
	blocked, err := env.svc.PreviewUndo(ctx, detail.ID)
	require.NoError(t, err)
	require.True(t, blocked.Blocked)
	_, err = env.svc.Undo(ctx, detail.ID, preview.Operation.ID)
	require.ErrorIs(t, err, ErrSourcesChanged)
	for _, id := range []uint{detail.ID, target} {
		item, err := env.svc.Get(ctx, id)
		require.NoError(t, err)
		require.Len(t, item.Appearances, 1)
	}
	var workspace models.ExpertChatWorkspace
	require.NoError(t, env.db.First(&workspace, "expert_id=?", target).Error)
	require.Equal(t, saved, workspace)
}

func TestUndoRenameConcurrentConfirmationAndRollback(t *testing.T) {
	ctx := t.Context()
	env := setup(t)
	env.seedEpisode(t, 2, "version", personView(3, "李四", personidentity.StatusConfirmed, 1, 0))
	detail, err := env.svc.Create(ctx, CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	name := "李先生"
	_, err = env.svc.Update(ctx, detail.ID, UpdateRequest{DisplayName: &name})
	require.NoError(t, err)
	a, err := env.svc.PreviewUndo(ctx, detail.ID)
	require.NoError(t, err)
	b, err := env.svc.PreviewUndo(ctx, detail.ID)
	require.NoError(t, err)
	require.Equal(t, a.Operation.ID, b.Operation.ID)
	pool, err := env.db.DB()
	require.NoError(t, err)
	// Use the same single writer as the application.
	pool.SetMaxOpenConns(1)
	require.NoError(t, env.db.Exec("CREATE TRIGGER abort_undo BEFORE UPDATE OF undone_at ON expert_operations BEGIN SELECT RAISE(ABORT, 'interrupted'); END;").Error)
	_, err = env.svc.Undo(ctx, detail.ID, a.Operation.ID)
	require.ErrorContains(t, err, "interrupted")
	require.NoError(t, env.db.Exec("DROP TRIGGER abort_undo").Error)
	current, err := env.svc.Get(ctx, detail.ID)
	require.NoError(t, err)
	require.Equal(t, name, current.DisplayName)
	_, err = env.svc.Undo(ctx, detail.ID, 0)
	require.ErrorIs(t, err, ErrInvalidExpertRequest)

	start := make(chan struct{})
	results := make(chan error, 2)
	for _, preview := range []UndoPreview{a, b} {
		go func() {
			<-start
			_, err := env.svc.Undo(ctx, detail.ID, preview.Operation.ID)
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, ErrSourcesChanged)
	current, err = env.svc.Get(ctx, detail.ID)
	require.NoError(t, err)
	require.Equal(t, "李四", current.DisplayName)
	require.Len(t, current.Appearances, 1)
}
