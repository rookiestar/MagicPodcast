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
		return len(c.Previous) == 0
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
	for _, prev := range c.Previous {
		if len(prev.Parts) != 0 || len(prev.Previous) != 0 || prev.AudioDigest != c.AudioDigest || prev.Phase != feishuPhaseTranscriptStored || !sha256Pattern.MatchString(prev.CoreDigest) || !validFeishuCheckpoint(prev) {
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
	out, err := worker.resumePhase(ctx, r, c)
	if err != nil || out.Status != ExternalProgressCompleted {
		return out, err
	}
	current, err := decodeFeishuCheckpoint(out.Checkpoint)
	if err != nil || current.CoreDigest != partCoreDigest(out) {
		return progressWithCheckpoint(c), NewAdapterError("part_snapshot_invalid", "分段内容校验失败，请核对原妙记", false)
	}
	if worker.partNumber < len(c.Parts) {
		current.Parts = nil
		current.Previous = nil
		next := feishuCheckpoint{Version: c.Version, Phase: feishuPhaseDriveReady, AudioDigest: c.AudioDigest, Parts: c.Parts, Previous: append(c.Previous, current)}
		return progressWithCheckpoint(next), nil
	}
	results := make([]TranscriptionProgress, 0, len(c.Parts))
	for _, saved := range c.Previous {
		item, readErr := a.readStoredResult(ctx, r.PipelineVersion, saved)
		if readErr != nil || partCoreDigest(item) != saved.CoreDigest {
			return progressWithCheckpoint(current), NewAdapterError("part_snapshot_invalid", "已完成分段无法校验，已停止汇总以保护原结果", false)
		}
		results = append(results, item)
	}
	merged, err := a.combineParts(ctx, r, c.Parts, append(results, out))
	if err != nil {
		return progressWithCheckpoint(current), err
	}
	merged.Status = ExternalProgressCompleted
	merged.Checkpoint = out.Checkpoint
	return merged, nil
}

func partProgress(state json.RawMessage) (stage string, index, total, done int) {
	c, err := decodeFeishuCheckpoint(state)
	if err != nil || len(c.Parts) == 0 {
		return
	}
	total = len(c.Parts)
	done = len(c.Previous)
	index = done + 1
	stage = "transcribing"
	switch c.Phase {
	case feishuPhaseDriveReady:
		stage = "preparing"
	case feishuPhaseMinutesEnrichment:
		stage = "enrichment"
	case feishuPhaseTranscriptStored:
		done++
		if done == total {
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
