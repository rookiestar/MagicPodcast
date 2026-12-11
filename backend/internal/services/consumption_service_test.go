package services

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupConsumptionService(t *testing.T, now time.Time) (*ConsumptionService, models.Podcast) {
	t.Helper()
	db := setupDiscoveryTestDB(t)
	service := NewConsumptionService(db)
	service.now = func() time.Time { return now }
	return service, createDiscoveryPodcast(t, db, "消费状态节目")
}

func TestConsumptionService_SetQueueCollectsIdempotentlyAndClearsDismissed(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "待收集", now.Add(-24*time.Hour), nil)

	dismissed, err := service.SetDismissed(episode.ID, true)
	require.NoError(t, err)
	require.NotNil(t, dismissed.DismissedAt)

	collected, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	require.NotNil(t, collected.QueueState)
	require.Equal(t, models.QueueStateInbox, *collected.QueueState)
	require.Nil(t, collected.DismissedAt)
	require.Equal(t, models.TriageStateShortlisted, collected.State)
	firstUpdatedAt := *collected.QueueUpdatedAt

	repeated, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	require.Equal(t, collected.ID, repeated.ID)
	require.NotNil(t, repeated.QueueUpdatedAt)
	require.True(t, repeated.QueueUpdatedAt.Equal(firstUpdatedAt))

	var count int64
	require.NoError(t, service.db.Model(&models.EpisodeTriageDecision{}).
		Where("episode_id = ?", episode.ID).Count(&count).Error)
	require.Equal(t, int64(1), count)
}

func TestConsumptionService_SetQueueMaintainsMutualExclusionAndManualDone(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "显式流转", now, nil)

	_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	now = now.Add(time.Hour)
	focus, err := service.SetQueue(episode.ID, models.QueueStateFocus, QueueWriteOptions{})
	require.NoError(t, err)
	require.Equal(t, models.QueueStateFocus, *focus.QueueState)

	now = now.Add(time.Hour)
	progress, err := service.MarkInProgress(episode.ID)
	require.NoError(t, err)
	require.NotNil(t, progress.InProgressAt)
	require.Equal(t, models.QueueStateFocus, *progress.QueueState)

	now = now.Add(time.Hour)
	done, err := service.SetQueue(episode.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	require.Equal(t, models.QueueStateDone, *done.QueueState)
	require.Nil(t, done.InProgressAt)

	queues, err := service.QueueSummary()
	require.NoError(t, err)
	require.Equal(t, int64(0), queues.Counts[models.QueueStateInbox])
	require.Equal(t, int64(0), queues.Counts[models.QueueStateFocus])
	require.Equal(t, int64(1), queues.Counts[models.QueueStateDone])
}

func TestConsumptionService_FocusLimitRequiresExplicitAcknowledgement(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	summary, err := service.QueueSummary()
	require.NoError(t, err)
	require.Equal(t, int64(0), summary.Counts[models.QueueStateFocus])
	require.False(t, summary.FocusOverLimit)

	var seventh, eighth models.Episode
	for index := 0; index < FocusSoftLimit+1; index++ {
		episode := createDiscoveryEpisode(t, service.db, podcast.ID, "Focus", now.Add(time.Duration(index)*time.Minute), nil)
		switch {
		case index < FocusSoftLimit-1:
			_, err := service.SetQueue(episode.ID, models.QueueStateFocus, QueueWriteOptions{})
			require.NoError(t, err)
		case index == FocusSoftLimit-1:
			seventh = episode
		default:
			eighth = episode
		}
	}

	summary, err = service.QueueSummary()
	require.NoError(t, err)
	require.Equal(t, int64(6), summary.Counts[models.QueueStateFocus])
	require.False(t, summary.FocusOverLimit)

	_, err = service.SetQueue(seventh.ID, models.QueueStateFocus, QueueWriteOptions{})
	require.NoError(t, err)
	summary, err = service.QueueSummary()
	require.NoError(t, err)
	require.Equal(t, int64(FocusSoftLimit), summary.Counts[models.QueueStateFocus])
	require.False(t, summary.FocusOverLimit)

	_, err = service.SetQueue(eighth.ID, models.QueueStateFocus, QueueWriteOptions{})
	var limitErr *FocusLimitConfirmationError
	require.ErrorAs(t, err, &limitErr)
	require.Equal(t, FocusSoftLimit, limitErr.CurrentCount)

	added, err := service.SetQueue(eighth.ID, models.QueueStateFocus, QueueWriteOptions{
		AcknowledgeFocusLimit: true,
	})
	require.NoError(t, err)
	require.Equal(t, models.QueueStateFocus, *added.QueueState)

	summary, err = service.QueueSummary()
	require.NoError(t, err)
	require.Equal(t, int64(FocusSoftLimit+1), summary.Counts[models.QueueStateFocus])
	require.True(t, summary.FocusOverLimit)
}

func TestConsumptionService_CompactQueueKeepsOrderAndDefersDescriptions(t *testing.T) {
	now := time.Date(2026, 8, 11, 12, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	showNotes := strings.Repeat("节目完整介绍。", 700)
	for _, title := range []string{"第一条", "第二条"} {
		episode := createDiscoveryEpisode(t, service.db, podcast.ID, title, now, nil)
		require.NoError(t, service.db.Model(&episode).Update("show_notes", showNotes).Error)
		_, err := service.SetQueue(episode.ID, models.QueueStateFocus, QueueWriteOptions{})
		require.NoError(t, err)
	}
	full, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)
	compact, err := service.ListQueueRows(models.QueueStateFocus)
	require.NoError(t, err)
	require.NotNil(t, compact.Summary)
	require.Equal(t, int64(2), compact.Summary.Counts[models.QueueStateFocus])
	require.Equal(t, full.Revision, compact.Revision)
	require.Len(t, compact.Items, len(full.Items))
	for index, row := range compact.Items {
		require.Equal(t, full.Items[index].EpisodeID, row.EpisodeID)
		require.Equal(t, full.Items[index].EpisodeTitle, row.EpisodeTitle)
		require.Equal(t, full.Items[index].HasTranscript, row.HasTranscript)
		require.Empty(t, row.ShowNotes)
		detail, err := service.GetItem(row.EpisodeID)
		require.NoError(t, err)
		require.Equal(t, showNotes, detail.ShowNotes)
	}
	encodedFull, err := json.Marshal(full)
	require.NoError(t, err)
	encodedCompact, err := json.Marshal(compact)
	require.NoError(t, err)
	require.Less(t, len(encodedCompact)*100, len(encodedFull)*40)
}

func TestConsumptionService_ListQueueUsesStableOrderAndAttentionBoundaries(t *testing.T) {
	now := time.Date(2026, 8, 11, 12, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	review := createDiscoveryEpisode(t, service.db, podcast.ID, "30 天复盘", now.Add(-40*24*time.Hour), nil)
	stale29 := createDiscoveryEpisode(t, service.db, podcast.ID, "29 天陈旧", now.Add(-35*24*time.Hour), nil)
	stale7 := createDiscoveryEpisode(t, service.db, podcast.ID, "7 天陈旧", now.Add(-10*24*time.Hour), nil)
	fresh := createDiscoveryEpisode(t, service.db, podcast.ID, "6 天内", now.Add(-time.Hour), nil)

	for _, fixture := range []struct {
		episode models.Episode
		at      time.Time
	}{
		{review, now.Add(-30 * 24 * time.Hour)},
		{stale29, now.Add(-29 * 24 * time.Hour)},
		{stale7, now.Add(-7 * 24 * time.Hour)},
		{fresh, now.Add(-6 * 24 * time.Hour)},
	} {
		service.now = func() time.Time { return fixture.at }
		_, err := service.SetQueue(fixture.episode.ID, models.QueueStateInbox, QueueWriteOptions{})
		require.NoError(t, err)
	}
	service.now = func() time.Time { return now }

	snapshot, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	require.Len(t, snapshot.Items, 4)
	require.Equal(t, fresh.ID, snapshot.Items[0].EpisodeID)
	require.Equal(t, AttentionNone, snapshot.Items[0].Attention)
	require.Equal(t, stale7.ID, snapshot.Items[1].EpisodeID)
	require.Equal(t, AttentionStale, snapshot.Items[1].Attention)
	require.Equal(t, stale29.ID, snapshot.Items[2].EpisodeID)
	require.Equal(t, AttentionStale, snapshot.Items[2].Attention)
	require.Equal(t, review.ID, snapshot.Items[3].EpisodeID)
	require.Equal(t, AttentionReview, snapshot.Items[3].Attention)
}

func TestConsumptionService_MarkReadAndInProgressDoNotChangeQueue(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "阅读与外跳", now, nil)
	_, err := service.SetQueue(episode.ID, models.QueueStateSomeday, QueueWriteOptions{})
	require.NoError(t, err)

	now = now.Add(time.Hour)
	read, err := service.MarkRead(episode.ID)
	require.NoError(t, err)
	require.NotNil(t, read.ReadAt)
	require.Equal(t, models.QueueStateSomeday, *read.QueueState)

	firstRead := *read.ReadAt
	now = now.Add(time.Hour)
	readAgain, err := service.MarkRead(episode.ID)
	require.NoError(t, err)
	require.True(t, readAgain.ReadAt.Equal(firstRead))

	progress, err := service.MarkInProgress(episode.ID)
	require.NoError(t, err)
	require.NotNil(t, progress.InProgressAt)
	require.Equal(t, models.QueueStateSomeday, *progress.QueueState)
}

func TestConsumptionService_RejectsInvalidQueueAndMissingEpisode(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "合法单集", now, nil)

	_, err := service.SetQueue(episode.ID, "later", QueueWriteOptions{})
	require.ErrorIs(t, err, ErrInvalidQueueState)
	_, err = service.SetQueue(999999, models.QueueStateInbox, QueueWriteOptions{})
	require.ErrorIs(t, err, ErrConsumptionEpisodeNotFound)
	_, err = service.ListQueue("later")
	require.ErrorIs(t, err, ErrInvalidQueueState)
}

func TestConsumptionService_RestoringDismissedReturnsNeutralDiscoveryState(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "恢复不感兴趣", now, nil)
	_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)

	dismissed, err := service.SetDismissed(episode.ID, true)
	require.NoError(t, err)
	require.Nil(t, dismissed.QueueState)
	require.NotNil(t, dismissed.DismissedAt)
	require.Equal(t, models.TriageStateDiscarded, dismissed.State)

	restored, err := service.SetDismissed(episode.ID, false)
	require.NoError(t, err)
	require.Nil(t, restored.QueueState)
	require.Nil(t, restored.DismissedAt)
	require.Equal(t, models.TriageStatePending, restored.State)

	snapshot, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	assert.Empty(t, snapshot.Items)
}

func TestConsumptionService_PlaceQueueReordersWithoutChangingActivityAndRejectsStaleRevision(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	first := createDiscoveryEpisode(t, service.db, podcast.ID, "第一项", now, nil)
	second := createDiscoveryEpisode(t, service.db, podcast.ID, "第二项", now, nil)
	third := createDiscoveryEpisode(t, service.db, podcast.ID, "第三项", now, nil)

	for _, episode := range []models.Episode{first, second, third} {
		_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
		require.NoError(t, err)
	}
	progress, err := service.MarkInProgress(first.ID)
	require.NoError(t, err)
	require.NotNil(t, progress.QueueUpdatedAt)
	require.NotNil(t, progress.InProgressAt)
	originalQueueUpdatedAt := *progress.QueueUpdatedAt
	originalInProgressAt := *progress.InProgressAt

	initial, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	require.Equal(t, []uint{third.ID, second.ID, first.ID}, consumptionItemIDs(initial.Items))

	before := third.ID
	result, err := service.PlaceQueue(first.ID, models.QueueStateInbox, QueuePlacementOptions{
		BeforeEpisodeID:   &before,
		ExpectedRevisions: map[string]int64{models.QueueStateInbox: initial.Revision},
	})
	require.NoError(t, err)
	require.Equal(t, []uint{first.ID, third.ID, second.ID}, consumptionItemIDs(result.Queues[models.QueueStateInbox].Items))
	require.Greater(t, result.Queues[models.QueueStateInbox].Revision, initial.Revision)

	var reordered models.EpisodeTriageDecision
	require.NoError(t, service.db.Where("episode_id = ?", first.ID).First(&reordered).Error)
	require.NotNil(t, reordered.QueueUpdatedAt)
	require.True(t, reordered.QueueUpdatedAt.Equal(originalQueueUpdatedAt))
	require.NotNil(t, reordered.InProgressAt)
	require.True(t, reordered.InProgressAt.Equal(originalInProgressAt))

	currentRevision := result.Queues[models.QueueStateInbox].Revision
	noOp, err := service.PlaceQueue(first.ID, models.QueueStateInbox, QueuePlacementOptions{
		BeforeEpisodeID:   &before,
		ExpectedRevisions: map[string]int64{models.QueueStateInbox: currentRevision},
	})
	require.NoError(t, err)
	require.Equal(t, currentRevision, noOp.Queues[models.QueueStateInbox].Revision)

	_, err = service.PlaceQueue(second.ID, models.QueueStateInbox, QueuePlacementOptions{
		ExpectedRevisions: map[string]int64{models.QueueStateInbox: initial.Revision},
	})
	require.ErrorIs(t, err, ErrQueueOrderConflict)

	afterConflict, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	require.Equal(t, []uint{first.ID, third.ID, second.ID}, consumptionItemIDs(afterConflict.Items))
	require.Equal(t, currentRevision, afterConflict.Revision)
}

func TestConsumptionService_PlaceQueueMovesAcrossQueuesAndLegacyMovesUseQueueHead(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	inboxFirst := createDiscoveryEpisode(t, service.db, podcast.ID, "Inbox 第一项", now, nil)
	inboxSecond := createDiscoveryEpisode(t, service.db, podcast.ID, "Inbox 第二项", now, nil)
	focusItem := createDiscoveryEpisode(t, service.db, podcast.ID, "Focus 原有项", now, nil)

	for _, fixture := range []struct {
		episode models.Episode
		queue   string
	}{
		{inboxFirst, models.QueueStateInbox},
		{inboxSecond, models.QueueStateInbox},
		{focusItem, models.QueueStateFocus},
	} {
		_, err := service.SetQueue(fixture.episode.ID, fixture.queue, QueueWriteOptions{})
		require.NoError(t, err)
	}
	inbox, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	focus, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)

	before := focusItem.ID
	result, err := service.PlaceQueue(inboxFirst.ID, models.QueueStateFocus, QueuePlacementOptions{
		BeforeEpisodeID: &before,
		ExpectedRevisions: map[string]int64{
			models.QueueStateInbox: inbox.Revision,
			models.QueueStateFocus: focus.Revision,
		},
	})
	require.NoError(t, err)
	require.Equal(t, []uint{inboxSecond.ID}, consumptionItemIDs(result.Queues[models.QueueStateInbox].Items))
	require.Equal(t, []uint{inboxFirst.ID, focusItem.ID}, consumptionItemIDs(result.Queues[models.QueueStateFocus].Items))
	require.Greater(t, result.Queues[models.QueueStateInbox].Revision, inbox.Revision)
	require.Greater(t, result.Queues[models.QueueStateFocus].Revision, focus.Revision)

	legacyFirst := createDiscoveryEpisode(t, service.db, podcast.ID, "Someday 旧项", now, nil)
	legacySecond := createDiscoveryEpisode(t, service.db, podcast.ID, "Someday 新项", now, nil)
	_, err = service.SetQueue(legacyFirst.ID, models.QueueStateSomeday, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.SetQueue(legacySecond.ID, models.QueueStateSomeday, QueueWriteOptions{})
	require.NoError(t, err)
	someday, err := service.ListQueue(models.QueueStateSomeday)
	require.NoError(t, err)
	require.Equal(t, []uint{legacySecond.ID, legacyFirst.ID}, consumptionItemIDs(someday.Items))
}

func TestConsumptionService_PlaceQueueConflictsWhenAnotherDeviceMovedTheItem(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "已被移动", now, nil)

	_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	inbox, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	focus, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)

	// Simulate a second device moving the item after this client loaded Inbox.
	_, err = service.SetQueue(episode.ID, models.QueueStateSomeday, QueueWriteOptions{})
	require.NoError(t, err)

	_, err = service.PlaceQueue(episode.ID, models.QueueStateFocus, QueuePlacementOptions{
		ExpectedRevisions: map[string]int64{
			models.QueueStateInbox: inbox.Revision,
			models.QueueStateFocus: focus.Revision,
		},
	})
	require.ErrorIs(t, err, ErrQueueOrderConflict)

	someday, err := service.ListQueue(models.QueueStateSomeday)
	require.NoError(t, err)
	require.Equal(t, []uint{episode.ID}, consumptionItemIDs(someday.Items))
	afterFocus, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)
	require.Empty(t, afterFocus.Items)
}

func TestConsumptionService_PlaceQueueConflictsWhenAnotherDeviceClearedTheItem(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "已被移出", now, nil)

	_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	inbox, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	focus, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)

	// A stale drag must not put an item back after another device cleared it.
	_, err = service.ClearQueue(episode.ID)
	require.NoError(t, err)

	_, err = service.PlaceQueue(episode.ID, models.QueueStateFocus, QueuePlacementOptions{
		ExpectedRevisions: map[string]int64{
			models.QueueStateInbox: inbox.Revision,
			models.QueueStateFocus: focus.Revision,
		},
	})
	require.ErrorIs(t, err, ErrQueueOrderConflict)

	item, err := service.GetItem(episode.ID)
	require.NoError(t, err)
	require.Nil(t, item.QueueState)
	afterFocus, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)
	require.Empty(t, afterFocus.Items)
}

func TestConsumptionService_PlaceQueueIntoEmptyDoneKeepsDoneRules(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "完成空队列", now, nil)

	_, err := service.SetQueue(episode.ID, models.QueueStateFocus, QueueWriteOptions{})
	require.NoError(t, err)
	progress, err := service.MarkInProgress(episode.ID)
	require.NoError(t, err)
	require.NotNil(t, progress.InProgressAt)

	focus, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)
	done, err := service.ListQueue(models.QueueStateDone)
	require.NoError(t, err)
	result, err := service.PlaceQueue(episode.ID, models.QueueStateDone, QueuePlacementOptions{
		ExpectedRevisions: map[string]int64{
			models.QueueStateFocus: focus.Revision,
			models.QueueStateDone:  done.Revision,
		},
	})
	require.NoError(t, err)
	require.Empty(t, result.Queues[models.QueueStateFocus].Items)
	require.Equal(t, []uint{episode.ID}, consumptionItemIDs(result.Queues[models.QueueStateDone].Items))
	require.Greater(t, result.Queues[models.QueueStateFocus].Revision, focus.Revision)
	require.Greater(t, result.Queues[models.QueueStateDone].Revision, done.Revision)

	placed, err := service.GetItem(episode.ID)
	require.NoError(t, err)
	require.NotNil(t, placed.QueueState)
	require.Equal(t, models.QueueStateDone, *placed.QueueState)
	require.Nil(t, placed.InProgressAt)
}

func TestConsumptionService_PlaceQueueFocusLimitDoesNotWriteBeforeConfirmation(t *testing.T) {
	now := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	for index := 0; index < FocusSoftLimit; index++ {
		episode := createDiscoveryEpisode(t, service.db, podcast.ID, "Focus 已满", now, nil)
		_, err := service.SetQueue(episode.ID, models.QueueStateFocus, QueueWriteOptions{})
		require.NoError(t, err)
	}
	candidate := createDiscoveryEpisode(t, service.db, podcast.ID, "待确认", now, nil)
	_, err := service.SetQueue(candidate.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)

	inbox, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	focus, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)
	_, err = service.PlaceQueue(candidate.ID, models.QueueStateFocus, QueuePlacementOptions{
		ExpectedRevisions: map[string]int64{
			models.QueueStateInbox: inbox.Revision,
			models.QueueStateFocus: focus.Revision,
		},
	})
	var limitErr *FocusLimitConfirmationError
	require.ErrorAs(t, err, &limitErr)
	require.Equal(t, FocusSoftLimit, limitErr.CurrentCount)

	afterInbox, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	afterFocus, err := service.ListQueue(models.QueueStateFocus)
	require.NoError(t, err)
	require.Equal(t, inbox.Revision, afterInbox.Revision)
	require.Equal(t, focus.Revision, afterFocus.Revision)
	require.Equal(t, []uint{candidate.ID}, consumptionItemIDs(afterInbox.Items))
	require.Len(t, afterFocus.Items, FocusSoftLimit)
}

func TestConsumptionService_RecentCompletionsUseWindowLimitAndCurrentDone(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	outside := createDiscoveryEpisode(t, service.db, podcast.ID, "窗口外", now, nil)
	boundary := createDiscoveryEpisode(t, service.db, podcast.ID, "窗口边界", now, nil)
	recent := createDiscoveryEpisode(t, service.db, podcast.ID, "最近完成", now, nil)

	service.now = func() time.Time { return now.Add(-RecentCompletionWindow - time.Nanosecond) }
	_, err := service.SetQueue(outside.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	service.now = func() time.Time { return now.Add(-RecentCompletionWindow) }
	_, err = service.SetQueue(boundary.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	service.now = func() time.Time { return now }
	_, err = service.SetQueue(recent.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)

	snapshot, err := service.ListQueue(models.QueueStateDone)
	require.NoError(t, err)
	require.Equal(t, []uint{recent.ID, boundary.ID}, consumptionItemIDs(snapshot.Items))
	require.False(t, snapshot.HasMore)
	require.NotNil(t, snapshot.Items[0].CompletedAt)
	require.True(t, snapshot.Items[0].CompletedAt.Equal(now))

	for index := 0; index < RecentCompletionLimit; index++ {
		episode := createDiscoveryEpisode(
			t,
			service.db,
			podcast.ID,
			"溢出完成",
			now.Add(time.Duration(index)*time.Minute),
			nil,
		)
		completedAt := now.Add(time.Duration(index+1) * time.Minute)
		service.now = func() time.Time { return completedAt }
		_, err := service.SetQueue(episode.ID, models.QueueStateDone, QueueWriteOptions{})
		require.NoError(t, err)
	}
	service.now = func() time.Time { return now.Add(2 * time.Hour) }
	snapshot, err = service.ListQueue(models.QueueStateDone)
	require.NoError(t, err)
	require.Len(t, snapshot.Items, RecentCompletionLimit)
	require.True(t, snapshot.HasMore)
	for index := 1; index < len(snapshot.Items); index++ {
		require.True(
			t,
			snapshot.Items[index-1].CompletedAt.After(*snapshot.Items[index].CompletedAt),
		)
	}

	_, err = service.SetQueue(recent.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.SetDismissed(recent.ID, true)
	require.NoError(t, err)
	snapshot, err = service.ListQueue(models.QueueStateDone)
	require.NoError(t, err)
	require.NotContains(t, consumptionItemIDs(snapshot.Items), recent.ID)
	var completionCount int64
	require.NoError(t, service.db.Model(&models.EpisodeCompletion{}).
		Where("episode_id = ?", recent.ID).
		Count(&completionCount).Error)
	require.Equal(t, int64(1), completionCount)
}

func TestConsumptionService_UndoCompletionRestoresQueuePositionAndCompletionFact(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	first := createDiscoveryEpisode(t, service.db, podcast.ID, "第一项", now, nil)
	second := createDiscoveryEpisode(t, service.db, podcast.ID, "第二项", now, nil)
	third := createDiscoveryEpisode(t, service.db, podcast.ID, "第三项", now, nil)
	for _, episode := range []models.Episode{first, second, third} {
		_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
		require.NoError(t, err)
	}
	progress, err := service.MarkInProgress(second.ID)
	require.NoError(t, err)
	require.NotNil(t, progress.InProgressAt)
	originalProgressAt := *progress.InProgressAt
	before, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	require.Equal(t, []uint{third.ID, second.ID, first.ID}, consumptionItemIDs(before.Items))

	now = now.Add(time.Hour)
	completed, err := service.SetQueueWithResult(second.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	require.NotNil(t, completed.CompletionUndo)
	var completionCount int64
	require.NoError(t, service.db.Model(&models.EpisodeCompletion{}).
		Where("episode_id = ?", second.ID).
		Count(&completionCount).Error)
	require.Equal(t, int64(1), completionCount)

	result, err := service.UndoCompletion(second.ID, completed.CompletionUndo.Token)
	require.NoError(t, err)
	require.Equal(
		t,
		[]uint{third.ID, second.ID, first.ID},
		consumptionItemIDs(result.Queues[models.QueueStateInbox].Items),
	)
	require.Empty(t, result.Queues[models.QueueStateDone].Items)
	restored, err := service.GetItem(second.ID)
	require.NoError(t, err)
	require.Equal(t, models.QueueStateInbox, *restored.QueueState)
	require.NotNil(t, restored.InProgressAt)
	require.True(t, restored.InProgressAt.Equal(originalProgressAt))
	require.NoError(t, service.db.Model(&models.EpisodeCompletion{}).
		Where("episode_id = ?", second.ID).
		Count(&completionCount).Error)
	require.Zero(t, completionCount)
}

func TestConsumptionService_UndoRepeatedCompletionRestoresPreviousFact(t *testing.T) {
	now := time.Date(2026, 8, 20, 9, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "再次完成", now, nil)
	_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	firstCompletedAt := now.Add(time.Hour)
	service.now = func() time.Time { return firstCompletedAt }
	_, err = service.SetQueue(episode.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	service.now = func() time.Time { return firstCompletedAt.Add(time.Hour) }
	_, err = service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)

	secondCompletedAt := firstCompletedAt.Add(2 * time.Hour)
	service.now = func() time.Time { return secondCompletedAt }
	completed, err := service.SetQueueWithResult(episode.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	require.NotNil(t, completed.CompletionUndo)
	_, err = service.UndoCompletion(episode.ID, completed.CompletionUndo.Token)
	require.NoError(t, err)

	item, err := service.GetItem(episode.ID)
	require.NoError(t, err)
	require.Equal(t, models.QueueStateInbox, *item.QueueState)
	require.NotNil(t, item.CompletedAt)
	require.True(t, item.CompletedAt.Equal(firstCompletedAt))
}

func TestConsumptionService_UndoCompletionRejectsExpiredAndConflictingState(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	candidate := createDiscoveryEpisode(t, service.db, podcast.ID, "冲突完成", now, nil)
	other := createDiscoveryEpisode(t, service.db, podcast.ID, "另一设备改动", now, nil)
	for _, episode := range []models.Episode{candidate, other} {
		_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
		require.NoError(t, err)
	}
	completed, err := service.SetQueueWithResult(candidate.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.SetQueue(other.ID, models.QueueStateSomeday, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.UndoCompletion(candidate.ID, completed.CompletionUndo.Token)
	require.ErrorIs(t, err, ErrCompletionUndoConflict)
	item, err := service.GetItem(candidate.ID)
	require.NoError(t, err)
	require.Equal(t, models.QueueStateDone, *item.QueueState)
	require.NotNil(t, item.CompletedAt)

	expiring := createDiscoveryEpisode(t, service.db, podcast.ID, "超时完成", now, nil)
	_, err = service.SetQueue(expiring.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	service.now = func() time.Time { return now }
	expiringResult, err := service.SetQueueWithResult(expiring.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	service.now = func() time.Time { return now.Add(CompletionUndoWindow + time.Nanosecond) }
	_, err = service.UndoCompletion(expiring.ID, expiringResult.CompletionUndo.Token)
	require.ErrorIs(t, err, ErrCompletionUndoExpired)
	item, err = service.GetItem(expiring.ID)
	require.NoError(t, err)
	require.Equal(t, models.QueueStateDone, *item.QueueState)
}

func TestConsumptionService_OverlappingUndoRestoresAdjacentEpisodesInEitherOrder(t *testing.T) {
	for _, undoFirstCompleted := range []bool{true, false} {
		t.Run(fmt.Sprintf("undo_first_completed_%t", undoFirstCompleted), func(t *testing.T) {
			now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
			service, podcast := setupConsumptionService(t, now)
			service.now = func() time.Time { return now }
			var inboxIDs []uint
			for index := 0; index < 4; index++ {
				episode := createDiscoveryEpisode(t, service.db, podcast.ID, fmt.Sprint(index), now, nil)
				_, err := service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
				require.NoError(t, err)
				inboxIDs = append([]uint{episode.ID}, inboxIDs...)
			}
			focus := createDiscoveryEpisode(t, service.db, podcast.ID, "Focus", now, nil)
			_, err := service.SetQueue(focus.ID, models.QueueStateFocus, QueueWriteOptions{})
			require.NoError(t, err)

			// Complete the right-hand neighbor first to catch incorrect restore
			// order when the original next episode has also been moved to Done.
			right, err := service.SetQueueWithResult(inboxIDs[2], models.QueueStateDone, QueueWriteOptions{})
			require.NoError(t, err)
			now = now.Add(time.Second)
			left, err := service.SetQueueWithResult(inboxIDs[1], models.QueueStateDone, QueueWriteOptions{})
			require.NoError(t, err)
			_, err = service.SetQueue(focus.ID, models.QueueStateDone, QueueWriteOptions{})
			require.NoError(t, err)

			firstID, firstToken := inboxIDs[2], right.CompletionUndo.Token
			secondID, secondToken := inboxIDs[1], left.CompletionUndo.Token
			if !undoFirstCompleted {
				firstID, secondID = secondID, firstID
				firstToken, secondToken = secondToken, firstToken
			}
			first, err := service.UndoCompletion(firstID, firstToken)
			require.NoError(t, err)
			require.Equal(t, removeEpisodeID(inboxIDs, secondID), consumptionItemIDs(first.Queues[models.QueueStateInbox].Items))
			result, err := service.UndoCompletion(secondID, secondToken)
			require.NoError(t, err)
			require.Equal(t, inboxIDs, consumptionItemIDs(result.Queues[models.QueueStateInbox].Items))
			require.Equal(t, []uint{focus.ID}, consumptionItemIDs(result.Queues[models.QueueStateDone].Items))
		})
	}
}

func TestConsumptionService_OverlappingDonePlacementsHaveIndependentExpiry(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	service.now = func() time.Time { return now }
	first := createDiscoveryEpisode(t, service.db, podcast.ID, "A", now, nil)
	second := createDiscoveryEpisode(t, service.db, podcast.ID, "B", now, nil)
	_, err := service.SetQueue(first.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.SetQueue(second.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	inbox, err := service.ListQueue(models.QueueStateInbox)
	require.NoError(t, err)
	done, err := service.ListQueue(models.QueueStateDone)
	require.NoError(t, err)
	options := QueuePlacementOptions{ExpectedRevisions: map[string]int64{
		models.QueueStateInbox: inbox.Revision, models.QueueStateDone: done.Revision,
	}}
	completedFirst, err := service.PlaceQueue(first.ID, models.QueueStateDone, options)
	require.NoError(t, err)
	require.Equal(t, now.Add(5*time.Second), completedFirst.CompletionUndo.ExpiresAt)
	now = now.Add(2 * time.Second)
	completedSecond, err := service.PlaceQueue(second.ID, models.QueueStateDone, options)
	require.NoError(t, err)
	require.Equal(t, now.Add(5*time.Second), completedSecond.CompletionUndo.ExpiresAt)

	now = completedFirst.CompletionUndo.ExpiresAt
	_, err = service.UndoCompletion(first.ID, completedFirst.CompletionUndo.Token)
	require.ErrorIs(t, err, ErrCompletionUndoExpired)
	result, err := service.UndoCompletion(second.ID, completedSecond.CompletionUndo.Token)
	require.NoError(t, err)
	require.Equal(t, []uint{second.ID}, consumptionItemIDs(result.Queues[models.QueueStateInbox].Items))
	require.Equal(t, []uint{first.ID}, consumptionItemIDs(result.Queues[models.QueueStateDone].Items))
}

func TestConsumptionService_ConcurrentCompletionKeepsOneFact(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	sqlDB, err := service.db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	episode := createDiscoveryEpisode(t, service.db, podcast.ID, "并发完成", now, nil)
	_, err = service.SetQueue(episode.ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)

	var wait sync.WaitGroup
	errorsCh := make(chan error, 8)
	for index := 0; index < 8; index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, completionErr := service.SetQueueWithResult(
				episode.ID,
				models.QueueStateDone,
				QueueWriteOptions{},
			)
			errorsCh <- completionErr
		}()
	}
	wait.Wait()
	close(errorsCh)
	for completionErr := range errorsCh {
		require.NoError(t, completionErr)
	}
	var completionCount int64
	require.NoError(t, service.db.Model(&models.EpisodeCompletion{}).
		Where("episode_id = ?", episode.ID).
		Count(&completionCount).Error)
	require.Equal(t, int64(1), completionCount)
	recent, err := service.ListQueue(models.QueueStateDone)
	require.NoError(t, err)
	require.Equal(t, []uint{episode.ID}, consumptionItemIDs(recent.Items))
}

func TestConsumptionService_CompletionHistorySearchesAndPaginatesStableUniqueFacts(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	service, firstPodcast := setupConsumptionService(t, now)
	secondPodcast := createDiscoveryPodcast(t, service.db, "可检索节目")
	episodes := make([]models.Episode, 0, 55)

	for index := 0; index < 55; index++ {
		podcastID := firstPodcast.ID
		if index%2 == 1 {
			podcastID = secondPodcast.ID
		}
		title := fmt.Sprintf("完成历史 %02d", index)
		if index == 7 {
			title = "唯一检索针 100%_完成"
		}
		episode := createDiscoveryEpisode(
			t,
			service.db,
			podcastID,
			title,
			now.Add(-time.Duration(index)*time.Hour),
			nil,
		)
		episodes = append(episodes, episode)
		completedAt := now.Add(-time.Duration(index/2) * time.Minute)
		service.now = func() time.Time { return completedAt }
		_, err := service.SetQueue(episode.ID, models.QueueStateDone, QueueWriteOptions{})
		require.NoError(t, err)
	}

	service.now = func() time.Time { return now.Add(time.Hour) }
	_, err := service.SetQueue(episodes[0].ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.SetQueue(episodes[1].ID, models.QueueStateFocus, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.SetQueue(episodes[2].ID, models.QueueStateSomeday, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.SetDismissed(episodes[3].ID, true)
	require.NoError(t, err)
	_, err = service.ClearQueue(episodes[5].ID)
	require.NoError(t, err)

	var (
		cursor        string
		allItems      []CompletionHistoryItem
		previousItem  *CompletionHistoryItem
		observedPages int
	)
	for {
		page, pageErr := service.ListCompletionHistory(CompletionHistoryOptions{
			Cursor: cursor,
			Limit:  10,
		})
		require.NoError(t, pageErr)
		require.Equal(t, int64(55), page.TotalCount)
		require.Equal(t, int64(55), page.MatchCount)
		require.LessOrEqual(t, len(page.Items), 10)
		observedPages++
		for index := range page.Items {
			item := page.Items[index]
			if previousItem != nil && previousItem.PodcastID == item.PodcastID {
				require.True(t,
					previousItem.CompletedAt.After(item.CompletedAt) ||
						(previousItem.CompletedAt.Equal(item.CompletedAt) &&
							previousItem.EpisodeID > item.EpisodeID),
				)
			}
			itemCopy := item
			previousItem = &itemCopy
			allItems = append(allItems, item)
		}
		if !page.HasMore {
			require.Empty(t, page.NextCursor)
			break
		}
		require.NotEmpty(t, page.NextCursor)
		cursor = page.NextCursor
	}
	require.Equal(t, 6, observedPages)
	require.Len(t, allItems, 55)
	var expectedIDs []uint
	for _, parity := range []int{1, 0} {
		for i := parity; i < len(episodes); i += 2 {
			expectedIDs = append(expectedIDs, episodes[i].ID)
		}
	}
	require.Equal(t, expectedIDs, completionHistoryItemIDs(allItems))
	seen := make(map[uint]struct{}, len(allItems))
	for _, item := range allItems {
		_, duplicate := seen[item.EpisodeID]
		require.False(t, duplicate)
		seen[item.EpisodeID] = struct{}{}
	}

	statuses := make(map[uint]string, len(allItems))
	for _, item := range allItems {
		statuses[item.EpisodeID] = item.CurrentStatus
	}
	require.Equal(t, models.QueueStateInbox, statuses[episodes[0].ID])
	require.Equal(t, models.QueueStateFocus, statuses[episodes[1].ID])
	require.Equal(t, models.QueueStateSomeday, statuses[episodes[2].ID])
	require.Equal(t, CompletionHistoryStatusDismissed, statuses[episodes[3].ID])
	require.Equal(t, models.QueueStateDone, statuses[episodes[4].ID])
	require.Equal(t, CompletionHistoryStatusUnassigned, statuses[episodes[5].ID])

	titleSearch, err := service.ListCompletionHistory(CompletionHistoryOptions{
		Query: " 唯一检索针 ",
	})
	require.NoError(t, err)
	require.Equal(t, int64(55), titleSearch.TotalCount)
	require.Equal(t, int64(1), titleSearch.MatchCount)
	require.Equal(t, []uint{episodes[7].ID}, completionHistoryItemIDs(titleSearch.Items))

	literalSearch, err := service.ListCompletionHistory(CompletionHistoryOptions{
		Query: "100%_完成",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), literalSearch.MatchCount)
	require.Equal(t, []uint{episodes[7].ID}, completionHistoryItemIDs(literalSearch.Items))

	podcastSearch, err := service.ListCompletionHistory(CompletionHistoryOptions{
		Query: "可检索节目",
		Limit: 5,
	})
	require.NoError(t, err)
	require.Equal(t, int64(27), podcastSearch.MatchCount)
	require.Len(t, podcastSearch.Items, 5)
	require.True(t, podcastSearch.HasMore)

	_, err = service.ListCompletionHistory(CompletionHistoryOptions{
		Query:  "另一条件",
		Cursor: podcastSearch.NextCursor,
		Limit:  5,
	})
	require.ErrorIs(t, err, ErrInvalidCompletionHistoryCursor)
	_, err = service.ListCompletionHistory(CompletionHistoryOptions{
		Cursor: "not-a-cursor",
	})
	require.ErrorIs(t, err, ErrInvalidCompletionHistoryCursor)

	require.Equal(t, models.QueueStateDone, statuses[episodes[4].ID])
	_, err = service.SetQueue(episodes[4].ID, models.QueueStateInbox, QueueWriteOptions{})
	require.NoError(t, err)
	reprocessed, err := service.ListCompletionHistory(CompletionHistoryOptions{
		Query: episodes[4].Title,
	})
	require.NoError(t, err)
	require.Len(t, reprocessed.Items, 1)
	require.Equal(t, models.QueueStateInbox, reprocessed.Items[0].CurrentStatus)
	require.False(t, reprocessed.Items[0].CompletedAt.IsZero())
}

func TestConsumptionService_RejectsCompletionHistoryCursorAfterCompletionChanges(t *testing.T) {
	now := time.Date(2026, 8, 23, 12, 0, 0, 0, time.UTC)
	service, podcast := setupConsumptionService(t, now)
	first := createDiscoveryEpisode(t, service.db, podcast.ID, "首条完成历史", now.Add(-2*time.Hour), nil)
	second := createDiscoveryEpisode(t, service.db, podcast.ID, "后续完成历史", now.Add(-time.Hour), nil)
	service.now = func() time.Time { return now }
	_, err := service.SetQueue(first.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.SetQueue(second.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)

	page, err := service.ListCompletionHistory(CompletionHistoryOptions{Limit: 1})
	require.NoError(t, err)
	require.True(t, page.HasMore)

	service.now = func() time.Time { return now.Add(time.Minute) }
	_, err = service.SetQueue(second.ID, models.QueueStateDone, QueueWriteOptions{})
	require.NoError(t, err)
	_, err = service.ListCompletionHistory(CompletionHistoryOptions{
		Cursor: page.NextCursor,
		Limit:  1,
	})
	require.ErrorIs(t, err, ErrInvalidCompletionHistoryCursor)
}

func consumptionItemIDs(items []ConsumptionItem) []uint {
	result := make([]uint, 0, len(items))
	for _, item := range items {
		result = append(result, item.EpisodeID)
	}
	return result
}

func completionHistoryItemIDs(items []CompletionHistoryItem) []uint {
	result := make([]uint, 0, len(items))
	for _, item := range items {
		result = append(result, item.EpisodeID)
	}
	return result
}
