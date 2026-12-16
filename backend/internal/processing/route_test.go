package processing

import (
	"context"
	"fmt"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/codexruntime"
	"path/filepath"
	"strings"
	"testing"
)

func TestSynthesisRouteCheckpoints(t *testing.T) {
	for _, pauseAt := range []int{2, 3} {
		root, e := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, e)
		a := &FeishuMinutesAdapter{workRoot: root}
		req := TranscriptionRequest{RunID: 33, EpisodeID: 3, PipelineVersion: NativeMinutesPipelineVersion}
		out := TranscriptionProgress{SkillVersions: map[string]string{}}
		for i := 1; i <= 2; i++ {
			out.Segments = append(out.Segments, TranscriptSegment{Order: i, Text: strings.Repeat("x", 60000), StartMS: int64(i * 1000)})
		}
		calls := 0
		ids := map[string]bool{}
		task := airouting.Task{ID: "test", Authorized: func() bool { return true }, Dispatch: func(ctx context.Context, step airouting.Step) (o airouting.Outcome, err error) {
			require.Equal(t, codexruntime.Selection{ID: codexruntime.SynthesisProfile}, *step.Input.Selection)
			calls++
			require.False(t, ids[step.ID])
			if calls == pauseAt {
				return o, airouting.ErrPaused
			}
			ids[step.ID] = true
			order := len(ids)
			if order > 2 {
				order = 1
			}
			o.Data = []byte(fmt.Sprintf(`{"summary":"观点发生变化","topics":[{"title":"观点","body":"核对证据","order":%d}]}`, order))
			return o, nil
		}}
		ctx := airouting.WithTask(context.Background(), task)
		require.Error(t, a.synthesize(ctx, req, &out))
		require.Empty(t, out.MinutesSummary)
		a = &FeishuMinutesAdapter{workRoot: root}
		req.synthesisRunID, req.RunID = 33, 34
		require.NoError(t, a.synthesize(ctx, req, &out))
		require.Equal(t, 4, calls)
		require.Len(t, out.MinutesEnrichment.Topics, 2)
		require.NotEqual(t, synthesisVersion, out.SkillVersions["episode-synthesis"])
	}
}
