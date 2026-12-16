package processing

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/codexruntime"
)

// Opt-in: only the synthetic long fixtures from the frozen #633 export.
func TestSubscriptionSynthesisBaseline(t *testing.T) {
	root := os.Getenv("MP633_SYNTHETIC_RUN")
	if root == "" {
		t.Skip("requires explicit subscription trial")
	}
	raw, err := os.ReadFile(filepath.Join(root, "old.json"))
	require.NoError(t, err)
	require.Equal(t, "a395f092aa77c479b02aca16e0d18a70a01aa209aa2aae09d86762d3b27ae3ba", fmt.Sprintf("%x", sha256.Sum256(raw)), "synthetic export changed")
	var plan struct {
		Fingerprint string
		Data        struct {
			Long []struct {
				Title string
				Parts [][]json.RawMessage
			}
		}
	}
	require.NoError(t, json.Unmarshal(raw, &plan))
	require.Equal(t, "d0cc894d85c3f1f2d83d02374875dbe654de26c27deb18b4415c80c512ef1eb5", plan.Fingerprint)
	require.Len(t, plan.Data.Long, 3)
	python := os.Getenv("PERSONA_RUNTIME_PYTHON")
	_, file, _, _ := runtime.Caller(0)
	work := filepath.Join(root, "synthesis")
	require.NoError(t, os.MkdirAll(work, 0700))
	host, err := codexruntime.NewProcessHost(codexruntime.ProcessHostConfig{
		Command:    []string{python, filepath.Join(filepath.Dir(file), "../codexruntime/runtime_host.py")},
		HTTPSProxy: os.Getenv("MAGICPODCAST_PROCESSING_RUNTIME_HTTPS_PROXY"), WorkRoot: work, Profiles: codexruntime.DefaultProfiles(),
		Environment: map[string]string{"PATH": filepath.Dir(python) + string(os.PathListSeparator) + os.Getenv("PATH")},
	})
	require.NoError(t, err)
	defer host.Close(context.Background())
	adapter, err := NewLocalRuntimeAdapter(host, work)
	require.NoError(t, err)
	a := FeishuMinutesAdapter{workRoot: work, synthesis: adapter}
	for i, ep := range plan.Data.Long {
		t.Run(ep.Title, func(t *testing.T) {
			id := uint(i + 1)
			out := TranscriptionProgress{SkillVersions: map[string]string{}}
			for _, part := range ep.Parts {
				for _, line := range part {
					var segment TranscriptSegment
					values := []any{&segment.Order, &segment.Speaker, &segment.Text}
					require.NoError(t, json.Unmarshal(line, &values))
					require.Equal(t, len(out.Segments)+1, segment.Order)
					segment.StartMS = int64(segment.Order) * 4000
					out.Segments = append(out.Segments, segment)
				}
			}
			require.Len(t, out.Segments, 2801)
			started := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
			defer cancel()
			err := a.synthesize(ctx, TranscriptionRequest{RunID: id, EpisodeID: id, AudioDigest: digestBytes([]byte(ep.Title)), PipelineVersion: NativeMinutesPipelineVersion}, &out)
			t.Logf("episode %d elapsed %s", id, time.Since(started))
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(work, fmt.Sprintf("episode-%d.txt", id)), []byte(out.MinutesEnrichment.EpisodeSummary+"\n"+out.MinutesSummary), 0600))
		})
	}
}
