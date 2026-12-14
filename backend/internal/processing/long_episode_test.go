package processing

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
)

func TestWholeEpisodeArtifactKeepsSourcesAndClocks(t *testing.T) {
	ctx := context.Background()
	runtime := newAdapterFakeRuntime(json.RawMessage(`{"summary":"最初的判断被最后的证据推翻。","topics":[{"title":"判断修正","body":"反例推翻假设。","order":3}]}`))
	local, err := NewLocalRuntimeAdapter(runtime, t.TempDir())
	require.NoError(t, err)
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	a := &FeishuMinutesAdapter{workRoot: root, synthesis: local}
	img := mustTestPNG(t)
	parts := []audioPart{{0, 12158000}, {12143000, 24300000}}
	results := []TranscriptionProgress{
		{MinutesSummary: "假说", Segments: []TranscriptSegment{{Order: 1, Speaker: "说话人 1", Text: "开头假说"}, {Order: 2, Speaker: "说话人 2", Text: "这里是跨段重复的完整证据。", StartMS: 12147000}}},
		{MinutesSummary: "结论", Segments: []TranscriptSegment{{Order: 1, Speaker: "说话人 1", Text: "这里是跨段重复的完整证据", StartMS: 4100}, {Order: 2, Speaker: "说话人 1", Text: "结尾推翻", StartMS: 600000}}},
	}
	for i := range results {
		r := &results[i]
		r.MinutesEnrichment = MinutesEnrichment{
			Quotes:     []MinutesQuote{{Quote: r.MinutesSummary}},
			Chapters:   []MinutesChapter{{Title: r.MinutesSummary, StartMS: 2000, EndMS: 7000}},
			Whiteboard: &MinutesWhiteboard{MediaID: "whiteboard", Alt: "飞书智能纪要画板", SHA256: digestBytes(img), MediaType: "image/png", Width: 2, Height: 2},
		}
		r.WhiteboardPreview = img
		r.RawArtifacts = map[string][]byte{"minutes-detail.json": []byte("{}")}
	}
	pub := nativeArtifactTestRequest(608)
	request := TranscriptionRequest{RunID: pub.RunID, EpisodeID: pub.EpisodeID, PipelineVersion: pub.PipelineVersion, AudioDigest: pub.AudioDigest}
	out, err := a.combineParts(ctx, request, parts, results)
	require.NoError(t, err)
	require.JSONEq(t, string(synthesisOutputSchema), string(runtime.request().OutputSchema))
	require.Contains(t, runtime.request().Prompt, "结尾推翻")
	require.Contains(t, runtime.request().Prompt, "开头假说")
	require.Len(t, out.RawArtifacts, 2)
	require.Len(t, out.Segments, 3)
	require.Equal(t, "第 2 段 · 说话人 1", out.Segments[1].OverlapSpeaker)
	require.NotEqual(t, out.Segments[0].Speaker, out.Segments[2].Speaker)
	require.Contains(t, out.Transcript, "03:32:23.000")
	require.Equal(t, 1, strings.Count(out.Transcript, "跨段重复"))
	store, err := NewDiskArtifactStore(t.TempDir())
	require.NoError(t, err)
	pub.MinutesSummary = out.MinutesSummary
	pub.Transcript = out.Transcript
	pub.TranscriptSegments = out.Segments
	pub.MinutesEnrichment = out.MinutesEnrichment
	pub.VisualPreviews = out.VisualPreviews
	pub.RawArtifacts = out.RawArtifacts
	published, err := store.Publish(ctx, pub)
	require.NoError(t, err)
	artifact := models.EpisodeArtifactSet{ID: 1, RunID: pub.RunID, EpisodeID: pub.EpisodeID, PipelineVersion: pub.PipelineVersion, RootPath: published.RootPath, ManifestPath: published.ManifestPath, ManifestSHA256: published.ManifestSHA256, AudioSHA256: published.AudioSHA256, MinutesSummarySHA256: published.MinutesSummarySHA256, TranscriptSHA256: published.TranscriptSHA256, TranscriptTimelineSHA256: published.TranscriptTimelineSHA256}
	content, err := store.ReadText(ctx, artifact, "minutes_summary")
	require.NoError(t, err)
	require.Contains(t, content.EpisodeSummary, "推翻")
	require.Equal(t, int64(12743000), content.Topics[0].StartMS)
	require.Equal(t, int64(12145000), content.Chapters[1].StartMS)
	require.Len(t, content.MinuteSources, 2)
	for i, src := range content.MinuteSources {
		require.Equal(t, results[i].MinutesSummary, src.Summary)
		require.Equal(t, src.Summary, src.Quotes[0].Quote)
		require.Equal(t, []string{fmt.Sprintf("image-%d", i+1)}, src.MediaIDs)
		media, err := store.ReadMedia(ctx, artifact, src.MediaIDs[0])
		require.NoError(t, err)
		require.Equal(t, img, media.Body)
	}
	parts[1].StartMS = parts[0].EndMS + 1
	_, err = a.combineParts(ctx, request, parts, results)
	require.Error(t, err)
}

func TestWholeEpisodeConflictsAndRealRepeats(t *testing.T) {
	left := []TranscriptSegment{{Text: "这个例子里，我们首先应该检查它的正确性", StartMS: 1000}, {Text: "这是第一次强调", StartMS: 19000}}
	right := []TranscriptSegment{{Text: "我们首先应该检查它的正确性，然后进行验证。", StartMS: 10000}, {Text: "完全不同的解读", StartMS: 19100}, {Text: "这是第一次强调", StartMS: 27000}}
	kept := joinBoundary(left, right, 10000, 25000)
	require.Equal(t, "这个例子里，我们首先应该检查它的正确性，然后进行验证。", left[0].Text)
	require.Len(t, kept, 2)
	require.True(t, kept[0].NeedsReview)
	require.True(t, left[1].NeedsReview)
	require.Equal(t, left[1].Text, kept[1].Text)
	require.False(t, kept[1].NeedsReview)
}

type synthesisFixture struct {
	RuntimeAdapter
	calls  []string
	orders []int
}

func (f *synthesisFixture) Execute(_ context.Context, r RuntimeRequest) (RuntimeResult, error) {
	n := len(f.calls)
	f.calls = append(f.calls, r.synthesisPrompt)
	return RuntimeResult{EpisodeNotes: fmt.Sprintf(`{"summary":"综合全篇","topics":[{"title":"观点","body":"观点变化","order":%d}]}`, f.orders[n])}, nil
}
func TestWholeEpisodeBatchesVerifyReferencesAndReuseSuccess(t *testing.T) {
	runtime := &synthesisFixture{orders: []int{1, 999, 2, 3, 1}}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	a := &FeishuMinutesAdapter{workRoot: dir, synthesis: runtime}
	req := TranscriptionRequest{RunID: 33, EpisodeID: 3, PipelineVersion: NativeMinutesPipelineVersion}
	out := TranscriptionProgress{SkillVersions: map[string]string{}}
	for i, t := range []string{"开头主张", "中段证据", "尾声推翻"} {
		out.Segments = append(out.Segments, TranscriptSegment{Speaker: "A", Order: i + 1, Text: t + strings.Repeat("x", 60000), StartMS: int64(i * 1000)})
	}
	require.Error(t, a.synthesize(context.Background(), req, &out))
	require.Empty(t, out.MinutesSummary)
	req.synthesisRunID, req.RunID = req.RunID, 34
	require.NoError(t, a.synthesize(context.Background(), req, &out))
	require.Len(t, runtime.calls, 5)
	require.Contains(t, runtime.calls[0], "开头主张")
	require.Contains(t, runtime.calls[2], "中段证据")
	require.Contains(t, runtime.calls[3], "尾声推翻")
	require.Contains(t, runtime.calls[4], "贯通全篇")
	require.Len(t, out.MinutesEnrichment.Topics, 3)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, a.synthesize(ctx, req, &out), context.Canceled)
}
