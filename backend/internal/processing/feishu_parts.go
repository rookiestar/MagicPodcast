package processing

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"magicpodcast/internal/models"
)

func (a *FeishuMinutesAdapter) SetSynthesis(runtime RuntimeAdapter) { a.synthesis = runtime }
func (a *FeishuMinutesAdapter) SetAudioPlanner(plan func(context.Context, string) ([]audioPart, error)) {
	a.planParts = plan
}

// The current part retains the ordinary checkpoint fields, including the
// write intent. Earlier parts are immutable, complete snapshots without a plan.
func validPartPlan(c feishuCheckpoint) bool {
	if len(c.Parts) == 0 {
		return len(c.Previous) == 0 && len(c.Remaining) == 0
	}
	if len(c.Parts) < 2 || len(c.Previous) >= len(c.Parts) || c.Parts[0].StartMS != 0 {
		return false
	}
	for i, p := range c.Parts {
		if p.StartMS < 0 || p.EndMS <= p.StartMS || p.EndMS-p.StartMS > maxUploadDuration.Milliseconds() {
			return false
		}
		if i > 0 {
			prev := c.Parts[i-1]
			if p.StartMS <= prev.StartMS || p.StartMS > prev.EndMS || p.EndMS <= prev.EndMS {
				return false
			}
		}
	}
	if len(c.Remaining) > 0 && len(c.Previous)+1+len(c.Remaining) != len(c.Parts) {
		return false
	}
	for _, prev := range append(c.Previous[:len(c.Previous):len(c.Previous)], c.Remaining...) {
		if len(prev.Parts) != 0 || len(prev.Remaining) != 0 || len(prev.Previous) != 0 || prev.AudioDigest != c.AudioDigest || prev.Phase != feishuPhaseTranscriptStored || !sha256Pattern.MatchString(prev.CoreDigest) || !validFeishuCheckpoint(prev) {
			return false
		}
	}
	return true
}

func (c feishuCheckpoint) partName(audioPath string) string {
	p := c.Parts[len(c.Previous)]
	extension := ".m4a"
	if strings.EqualFold(filepath.Ext(audioPath), ".mp3") {
		extension = ".mp3"
	}
	return fmt.Sprintf("mp-%s-%d-%d%s", c.AudioDigest, p.StartMS, p.EndMS, extension)
}

func partCoreDigest(p TranscriptionProgress) string {
	return digestBytes([]byte(digestBytes(p.RawArtifacts["minutes-detail.json"]) + digestBytes(p.RawArtifacts["minutes-transcript.txt"])))
}

func (a *FeishuMinutesAdapter) advancePart(ctx context.Context, r TranscriptionRequest, c feishuCheckpoint) (TranscriptionProgress, error) {
	if len(c.Parts) == 0 {
		return a.resumePhase(ctx, r, c)
	}
	if err := ctx.Err(); err != nil {
		return progressWithCheckpoint(c), err
	}
	// A separate directory per part keeps CLI output and image paths isolated
	// even when a retry uses an earlier run's completed snapshots.
	worker := *a
	worker.partNumber = len(c.Previous) + 1
	var out TranscriptionProgress
	var err error
	if c.Phase == feishuPhaseTranscriptStored {
		out, err = worker.readStoredResult(ctx, r.PipelineVersion, c)
		if ctx.Err() != nil {
			return progressWithCheckpoint(c), ctx.Err()
		}
		if err != nil || c.CoreDigest != partCoreDigest(out) {
			// Recover from the same remote Minute, never from a new upload.
			return worker.readPartAgain(c)
		}
	} else {
		out, err = worker.resumePhase(ctx, r, c)
	}
	if err != nil || out.Status != ExternalProgressCompleted {
		return out, err
	}
	current, err := decodeFeishuCheckpoint(out.Checkpoint)
	if err != nil || current.CoreDigest != partCoreDigest(out) {
		return progressWithCheckpoint(c), NewAdapterError("part_snapshot_invalid", "分段内容校验失败，请核对原妙记", false)
	}
	if worker.partNumber < len(c.Parts) {
		next := feishuCheckpoint{Version: c.Version, Phase: feishuPhaseDriveReady, AudioDigest: c.AudioDigest}
		if len(c.Remaining) > 0 {
			next = c.Remaining[0]
			next.Remaining = c.Remaining[1:]
		}
		next.Parts = c.Parts
		next.SynthesisRunID = c.SynthesisRunID
		next.Previous = append(c.Previous, current.snapshot())
		return progressWithCheckpoint(next), nil
	}
	results := make([]TranscriptionProgress, 0, len(c.Parts))
	for i, saved := range c.Previous {
		item, readErr := a.readStoredResult(ctx, r.PipelineVersion, saved)
		if readErr != nil || partCoreDigest(item) != saved.CoreDigest {
			if ctx.Err() != nil {
				return progressWithCheckpoint(current), ctx.Err()
			}
			saved.Parts = c.Parts
			saved.SynthesisRunID = c.SynthesisRunID
			saved.Previous = c.Previous[:i:i]
			saved.Remaining = append(c.Previous[i+1:], current.snapshot())
			return a.readPartAgain(saved)
		}
		results = append(results, item)
	}
	r.synthesisRunID = c.SynthesisRunID
	merged, err := a.combineParts(ctx, r, c.Parts, append(results, out))
	if err != nil {
		return progressWithCheckpoint(current), err
	}
	merged.Status = ExternalProgressCompleted
	merged.Checkpoint = out.Checkpoint
	return merged, nil
}

func (c feishuCheckpoint) snapshot() feishuCheckpoint {
	c.Parts = nil
	c.Previous = nil
	c.Remaining = nil
	return c
}

// Re-enter only the read phase. Later snapshots remain attached until the
// repaired part completes, including across restarts or a Note resync.
func (a *FeishuMinutesAdapter) readPartAgain(c feishuCheckpoint) (TranscriptionProgress, error) {
	if !larkTokenPattern.MatchString(c.MinuteToken) {
		return progressWithCheckpoint(c), NewAdapterError("part_snapshot_invalid", "无法核对原妙记，请检查来源", false)
	}
	next := feishuCheckpoint{Version: c.Version, Phase: feishuPhaseMinutesCreated, AudioDigest: c.AudioDigest, Parts: c.Parts, Previous: c.Previous, Remaining: c.Remaining, SynthesisRunID: c.SynthesisRunID, FileToken: c.FileToken, MinuteToken: c.MinuteToken, MinuteURL: c.MinuteURL}
	return progressWithCheckpoint(next), nil
}

func partProgress(state json.RawMessage) (stage string, index, total, done int) {
	c, err := decodeFeishuCheckpoint(state)
	if err != nil || len(c.Parts) == 0 {
		return
	}
	total = len(c.Parts)
	done = len(c.Previous)
	index = done + 1
	done += len(c.Remaining)
	stage = "transcribing"
	switch c.Phase {
	case feishuPhaseDriveReady:
		stage = "preparing"
	case feishuPhaseMinutesEnrichment:
		stage = "enrichment"
	case feishuPhaseTranscriptStored:
		done++
		if index == total {
			stage = "combining"
		}
	}
	return
}

func (s *Service) hydratePartProgress(ctx context.Context, run *models.EpisodeProcessingRun) error {
	var cp models.ProcessingCheckpoint
	result := s.db.WithContext(ctx).Where("run_id = ? AND step = ? AND adapter = ?", run.ID, StepTranscription, feishuMinutesAdapterName).Limit(1).Find(&cp)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 0 && checkpointIsValid(cp) {
		run.PartStage, run.PartIndex, run.PartCount, run.CompletedParts = partProgress([]byte(cp.StateJSON))
	}
	return nil
}
