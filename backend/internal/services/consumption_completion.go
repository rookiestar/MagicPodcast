package services

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"magicpodcast/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RecentCompletionWindow = 168 * time.Hour
	RecentCompletionLimit  = 20
	CompletionUndoWindow   = 5 * time.Second
)

var (
	ErrInvalidCompletionUndo  = errors.New("invalid completion undo token")
	ErrCompletionUndoExpired  = errors.New("completion undo expired")
	ErrCompletionUndoConflict = errors.New(
		"completion undo conflicts with newer state",
	)
)

type CompletionUndo struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

type QueueWriteResult struct {
	Decision       *models.EpisodeTriageDecision
	CompletionUndo *CompletionUndo
}

type completionMutation struct {
	decision *models.EpisodeTriageDecision
	queues   map[string]QueueSnapshot
	undo     *CompletionUndo
}

type completionUndoDecision struct {
	State          string     `json:"state"`
	DecidedAt      time.Time  `json:"decided_at"`
	QueueState     *string    `json:"queue_state,omitempty"`
	QueuePosition  *int64     `json:"queue_position,omitempty"`
	DismissedAt    *time.Time `json:"dismissed_at,omitempty"`
	QueueUpdatedAt *time.Time `json:"queue_updated_at,omitempty"`
	InProgressAt   *time.Time `json:"in_progress_at,omitempty"`
}

type completionUndoPayload struct {
	Version             int                    `json:"version"`
	EpisodeID           uint                   `json:"episode_id"`
	CompletedAt         time.Time              `json:"completed_at"`
	ExpiresAt           time.Time              `json:"expires_at"`
	Original            completionUndoDecision `json:"original"`
	PreviousCompletedAt *time.Time             `json:"previous_completed_at,omitempty"`
	OriginalRevision    int64                  `json:"original_revision,omitempty"`
}

// Overlapping completions and undos share the order before the first write.
// Any other change to the queue breaks that chain and invalidates its positions.
type completionQueueWindow struct {
	initialRevision int64
	revision        int64
	episodeIDs      []uint
	expiresAt       time.Time
}

func (window completionQueueWindow) matches(revision int64, now time.Time) bool {
	return window.revision == revision && now.Before(window.expiresAt)
}

func (window completionQueueWindow) afterWrite(
	revision int64,
	ids []uint,
	now time.Time,
	expiresAt time.Time,
) completionQueueWindow {
	if !window.matches(revision-1, now) {
		window = completionQueueWindow{initialRevision: revision - 1, episodeIDs: ids}
	}
	window.revision = revision
	if expiresAt.After(window.expiresAt) {
		window.expiresAt = expiresAt
	}
	return window
}

func newCompletionUndoKey() []byte {
	key := make([]byte, sha256.Size)
	if _, err := rand.Read(key); err == nil {
		return key
	}
	fallback := sha256.Sum256([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	return fallback[:]
}

func (s *ConsumptionService) SetQueueWithResult(
	episodeID uint,
	queueState string,
	options QueueWriteOptions,
) (QueueWriteResult, error) {
	if queueState != models.QueueStateDone {
		decision, err := s.moveQueueToHead(episodeID, queueState, options)
		return QueueWriteResult{Decision: decision}, err
	}
	if !ValidQueueState(queueState) {
		return QueueWriteResult{}, ErrInvalidQueueState
	}
	mutation, err := s.completeEpisode(episodeID, nil)
	if err != nil {
		return QueueWriteResult{}, err
	}
	return QueueWriteResult{
		Decision:       mutation.decision,
		CompletionUndo: mutation.undo,
	}, nil
}

func (s *ConsumptionService) completeEpisode(
	episodeID uint,
	expectedRevisions map[string]int64,
) (completionMutation, error) {
	s.completionMu.Lock()
	defer s.completionMu.Unlock()

	var mutation completionMutation
	nextWindows := make(map[string]completionQueueWindow, 2)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		current, err := s.ensureState(tx, episodeID)
		if err != nil {
			return err
		}
		sourceQueue := queueStateForDecision(current)
		if expectedRevisions != nil {
			now := s.now().UTC()
			if err := validateExpectedRevisions(
				tx,
				sourceQueue,
				models.QueueStateDone,
				expectedRevisions,
				func(queue string, expected, actual int64) bool {
					window := s.completionQueues[queue]
					return window.matches(actual, now) &&
						expected >= window.initialRevision && expected < actual
				},
			); err != nil {
				return err
			}
		}

		original := snapshotCompletionUndoDecision(current)

		var sourceIDs []uint
		if sourceQueue != "" && sourceQueue != models.QueueStateDone {
			sourceIDs, err = queueEpisodeIDs(tx, sourceQueue)
			if err != nil {
				return err
			}
		}

		previousCompletedAt, err := completionTimeForEpisode(tx, episodeID)
		if err != nil {
			return err
		}
		completedAt := s.now().UTC()
		if sourceQueue == models.QueueStateDone {
			if err := tx.Model(current).Updates(map[string]any{
				"dismissed_at":     nil,
				"queue_updated_at": completedAt,
				"in_progress_at":   nil,
				"state":            models.TriageStateShortlisted,
				"decided_at":       completedAt,
			}).Error; err != nil {
				return err
			}
		} else {
			targetIDs, err := queueEpisodeIDs(tx, models.QueueStateDone)
			if err != nil {
				return err
			}
			targetIDs = removeEpisodeID(targetIDs, episodeID)
			if err := s.moveDecisionToQueue(tx, current, models.QueueStateDone); err != nil {
				return err
			}
			if sourceQueue != "" {
				if err := resequenceQueue(tx, sourceQueue, removeEpisodeID(sourceIDs, episodeID)); err != nil {
					return err
				}
			}
			targetIDs = append([]uint{episodeID}, targetIDs...)
			if err := resequenceQueue(tx, models.QueueStateDone, targetIDs); err != nil {
				return err
			}
		}

		if err := upsertCompletion(tx, episodeID, completedAt); err != nil {
			return err
		}
		affected := affectedQueueStates(sourceQueue, models.QueueStateDone)
		if err := s.bumpQueueRevisions(tx, affected); err != nil {
			return err
		}
		snapshots, err := s.snapshotsForQueues(tx, affected)
		if err != nil {
			return err
		}
		var decision models.EpisodeTriageDecision
		if err := tx.Where("episode_id = ?", episodeID).First(&decision).Error; err != nil {
			return err
		}
		expiresAt := s.now().UTC().Add(CompletionUndoWindow)
		var originalRevision int64
		for queue, snapshot := range snapshots.Queues {
			var originalIDs []uint
			if queue != models.QueueStateDone {
				originalIDs = sourceIDs
			}
			window := s.completionQueues[queue].afterWrite(snapshot.Revision, originalIDs, completedAt, expiresAt)
			nextWindows[queue] = window
			if queue != models.QueueStateDone {
				originalRevision = window.initialRevision
			}
		}
		token, err := s.signCompletionUndo(completionUndoPayload{
			Version:             1,
			EpisodeID:           episodeID,
			CompletedAt:         completedAt,
			ExpiresAt:           expiresAt,
			Original:            original,
			PreviousCompletedAt: previousCompletedAt,
			OriginalRevision:    originalRevision,
		})
		if err != nil {
			return err
		}
		mutation = completionMutation{
			decision: &decision,
			queues:   snapshots.Queues,
			undo:     &CompletionUndo{Token: token, ExpiresAt: expiresAt},
		}
		return nil
	})
	if err != nil {
		return completionMutation{}, err
	}
	for queue, window := range nextWindows {
		s.completionQueues[queue] = window
	}
	return mutation, nil
}

func (s *ConsumptionService) UndoCompletion(
	episodeID uint,
	token string,
) (QueuePlacementResult, error) {
	payload, err := s.verifyCompletionUndo(token)
	if err != nil {
		return QueuePlacementResult{}, err
	}
	if payload.EpisodeID != episodeID {
		return QueuePlacementResult{}, ErrInvalidCompletionUndo
	}
	s.completionMu.Lock()
	defer s.completionMu.Unlock()

	var result QueuePlacementResult
	var undoAt time.Time
	err = s.db.Transaction(func(tx *gorm.DB) error {
		undoAt = s.now().UTC()
		if !undoAt.Before(payload.ExpiresAt) {
			return ErrCompletionUndoExpired
		}
		var current models.EpisodeTriageDecision
		if err := tx.Where("episode_id = ?", episodeID).First(&current).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCompletionUndoConflict
			}
			return err
		}
		if current.QueueState == nil || *current.QueueState != models.QueueStateDone {
			return ErrCompletionUndoConflict
		}
		currentCompletedAt, err := completionTimeForEpisode(tx, episodeID)
		if err != nil {
			return err
		}
		if currentCompletedAt == nil || !currentCompletedAt.Equal(payload.CompletedAt) {
			return ErrCompletionUndoConflict
		}
		originalQueue := ""
		if payload.Original.QueueState != nil {
			originalQueue = *payload.Original.QueueState
		}
		doneIDs, err := queueEpisodeIDs(tx, models.QueueStateDone)
		if err != nil {
			return err
		}
		doneIDs = removeEpisodeID(doneIDs, episodeID)

		var originalQueueIDs []uint
		if originalQueue != "" && originalQueue != models.QueueStateDone {
			revision, err := queueRevision(tx, originalQueue)
			if err != nil {
				return err
			}
			window := s.completionQueues[originalQueue]
			if !window.matches(revision, undoAt) || window.initialRevision != payload.OriginalRevision {
				return ErrCompletionUndoConflict
			}
			originalQueueIDs, err = queueEpisodeIDs(tx, originalQueue)
			if err != nil {
				return err
			}
			originalQueueIDs, err = insertEpisodeBefore(
				originalQueueIDs,
				episodeID,
				restoredEpisodeAnchor(window.episodeIDs, originalQueueIDs, episodeID),
			)
			if err != nil {
				return ErrCompletionUndoConflict
			}
		}

		if err := tx.Model(&current).Updates(map[string]any{
			"state":            payload.Original.State,
			"decided_at":       payload.Original.DecidedAt,
			"queue_state":      payload.Original.QueueState,
			"queue_position":   payload.Original.QueuePosition,
			"dismissed_at":     payload.Original.DismissedAt,
			"queue_updated_at": payload.Original.QueueUpdatedAt,
			"in_progress_at":   payload.Original.InProgressAt,
		}).Error; err != nil {
			return err
		}
		if originalQueue != models.QueueStateDone {
			if err := resequenceQueue(tx, models.QueueStateDone, doneIDs); err != nil {
				return err
			}
			if originalQueue != "" {
				if err := resequenceQueue(tx, originalQueue, originalQueueIDs); err != nil {
					return err
				}
			}
		}

		if payload.PreviousCompletedAt == nil {
			if err := tx.Where("episode_id = ?", episodeID).
				Delete(&models.EpisodeCompletion{}).Error; err != nil {
				return err
			}
		} else if err := upsertCompletion(tx, episodeID, *payload.PreviousCompletedAt); err != nil {
			return err
		}

		affected := affectedQueueStates(models.QueueStateDone, originalQueue)
		if originalQueue == "" {
			affected = []string{models.QueueStateDone}
		}
		if err := s.bumpQueueRevisions(tx, affected); err != nil {
			return err
		}
		result, err = s.snapshotsForQueues(tx, affected)
		return err
	})
	if err != nil {
		return QueuePlacementResult{}, err
	}
	for queue, snapshot := range result.Queues {
		s.completionQueues[queue] = s.completionQueues[queue].afterWrite(snapshot.Revision, nil, undoAt, payload.ExpiresAt)
	}
	return result, nil
}

func (s *ConsumptionService) signCompletionUndo(
	payload completionUndoPayload,
) (string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("encode completion undo: %w", err)
	}
	mac := hmac.New(sha256.New, s.undoKey)
	_, _ = mac.Write(body)
	return base64.RawURLEncoding.EncodeToString(body) + "." +
		base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *ConsumptionService) verifyCompletionUndo(
	token string,
) (completionUndoPayload, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return completionUndoPayload{}, ErrInvalidCompletionUndo
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return completionUndoPayload{}, ErrInvalidCompletionUndo
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return completionUndoPayload{}, ErrInvalidCompletionUndo
	}
	mac := hmac.New(sha256.New, s.undoKey)
	_, _ = mac.Write(body)
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return completionUndoPayload{}, ErrInvalidCompletionUndo
	}
	var payload completionUndoPayload
	if err := json.Unmarshal(body, &payload); err != nil || payload.Version != 1 {
		return completionUndoPayload{}, ErrInvalidCompletionUndo
	}
	return payload, nil
}

func completionTimeForEpisode(db *gorm.DB, episodeID uint) (*time.Time, error) {
	var completion models.EpisodeCompletion
	err := db.Where("episode_id = ?", episodeID).First(&completion).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	completedAt := completion.CompletedAt
	return &completedAt, nil
}

func completionTimesForEpisodeIDs(
	db *gorm.DB,
	episodeIDs []uint,
) (map[uint]time.Time, error) {
	result := make(map[uint]time.Time, len(episodeIDs))
	if len(episodeIDs) == 0 {
		return result, nil
	}
	var completions []models.EpisodeCompletion
	if err := db.Where("episode_id IN ?", episodeIDs).Find(&completions).Error; err != nil {
		return nil, err
	}
	for _, completion := range completions {
		result[completion.EpisodeID] = completion.CompletedAt
	}
	return result, nil
}

func upsertCompletion(db *gorm.DB, episodeID uint, completedAt time.Time) error {
	completion := models.EpisodeCompletion{
		EpisodeID:   episodeID,
		CompletedAt: completedAt,
		CreatedAt:   completedAt,
		UpdatedAt:   completedAt,
	}
	return db.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "episode_id"}},
		DoUpdates: clause.Assignments(map[string]any{
			"completed_at": completedAt,
			"updated_at":   completedAt,
		}),
	}).Create(&completion).Error
}

func restoredEpisodeAnchor(originalIDs, currentIDs []uint, episodeID uint) *uint {
	present := make(map[uint]bool, len(currentIDs))
	for _, id := range currentIDs {
		present[id] = true
	}
	afterEpisode := false
	for _, id := range originalIDs {
		if afterEpisode && present[id] {
			return &id
		}
		afterEpisode = afterEpisode || id == episodeID
	}
	return nil
}

func snapshotCompletionUndoDecision(
	decision *models.EpisodeTriageDecision,
) completionUndoDecision {
	return completionUndoDecision{
		State:          decision.State,
		DecidedAt:      decision.DecidedAt,
		QueueState:     cloneStringPointer(decision.QueueState),
		QueuePosition:  cloneInt64Pointer(decision.QueuePosition),
		DismissedAt:    cloneTimePointer(decision.DismissedAt),
		QueueUpdatedAt: cloneTimePointer(decision.QueueUpdatedAt),
		InProgressAt:   cloneTimePointer(decision.InProgressAt),
	}
}

func cloneStringPointer(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneInt64Pointer(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneTimePointer(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}
