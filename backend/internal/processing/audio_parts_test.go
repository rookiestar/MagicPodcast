package processing

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAudioPartLimitsAndContinuousCoverage(t *testing.T) {
	const hour = 3600000
	for _, test := range []struct {
		duration, size int64
		want           int
	}{
		{6*hour - 1000, maxUploadBytes, 0},
		{6 * hour, maxUploadBytes, 0},
		{6*hour + 1000, 1000, 2},
		{6 * hour, maxUploadBytes + 1, 2},
		{6*hour + 45*60000, 1000, 2},
		{12*hour + 1000, 1000, 3},
		{24*hour - 60000, 1000, 4},
	} {
		for _, shift := range []int64{-60000, 0, 60000} {
			parts, err := splitAudio(test.duration, test.size, func(mid int64) (int64, error) { return mid + shift, nil })
			require.NoError(t, err)
			require.Len(t, parts, test.want)
			if len(parts) == 0 {
				continue
			}
			require.True(t, validPartPlan(feishuCheckpoint{Parts: parts}))
			require.Zero(t, parts[0].StartMS)
			require.Equal(t, test.duration, parts[len(parts)-1].EndMS)
			for i, part := range parts {
				require.LessOrEqual(t, part.EndMS-part.StartMS, maxUploadDuration.Milliseconds())
				if i > 0 {
					require.Equal(t, partOverlapMS, parts[i-1].EndMS-part.StartMS)
				}
			}
		}
	}
}

func requireAudioTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("integration test requires " + tool)
		}
	}
}

func createMedia(t *testing.T, args ...string) {
	t.Helper()
	out, err := exec.Command("ffmpeg", append([]string{"-nostdin", "-v", "error"}, args...)...).CombinedOutput()
	require.NoError(t, err, string(out))
}

func TestAudioPartsMeasureRealDurationAndReuseManagedFile(t *testing.T) {
	requireAudioTools(t)
	src := filepath.Join(t.TempDir(), "original.wav")
	createMedia(t, "-f", "lavfi", "-i", "anullsrc=r=8000:cl=mono", "-t", "24300", "-c:a", "pcm_u8", src)
	ctx := context.Background()
	parts, err := planAudioParts(ctx, src)
	require.NoError(t, err)
	require.Len(t, parts, 2)
	require.EqualValues(t, 24300000, parts[1].EndMS)
	require.EqualValues(t, 12150000, (parts[0].EndMS+parts[1].StartMS)/2)

	// Reuse a short file initially labelled as a seven-hour episode.
	short := filepath.Join(t.TempDir(), "short.wav")
	createMedia(t, "-f", "lavfi", "-i", "sine=duration=2", short)
	body, err := os.ReadFile(short)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(body)
	}))
	defer server.Close()
	db := openAudioStoreTestDB(t)
	store := newHTTPAudioStore(t, db, t.TempDir(), server, newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}}))
	for _, duration := range []int{0, 7 * 3600} {
		episode := createAudioEpisode(t, db, "http://audio.example/test.wav", duration)
		queued, err := store.Enqueue(ctx, episode.ID)
		require.NoError(t, err)
		claim, ok, err := store.Claim(ctx, queued.Asset.ID)
		require.NoError(t, err)
		require.True(t, ok)
		ready, err := store.Prepare(ctx, claim)
		require.NoError(t, err)
		_, err = store.ResolveReadyAudioByDigest(ctx, episode.ID, ready.SHA256)
		require.NoError(t, err)
		parts, err = store.PlanAudioParts(ctx, ready.Path)
		require.NoError(t, err)
		require.Nil(t, parts)
		reused, err := store.Enqueue(ctx, episode.ID)
		require.NoError(t, err)
		require.True(t, reused.ReusedReady)
		require.Equal(t, 2, reused.Asset.DurationSeconds)
		require.NoError(t, validateRecoveryAudioAsset(reused.Asset, ready.SHA256))
	}
}

func TestAudioPartNaturalPauseAndOffset(t *testing.T) {
	requireAudioTools(t)
	ctx := context.Background()
	dir := t.TempDir()
	for _, ext := range []string{".wav", ".m4a", ".mp3"} {
		src := filepath.Join(dir, "pause"+ext)
		createMedia(t, "-f", "lavfi", "-i", "sine=duration=9", "-f", "lavfi", "-i", "anullsrc=d=2", "-f", "lavfi", "-i", "sine=duration=10", "-filter_complex", "[0:a][1:a][2:a]concat=n=3:v=0:a=1", src)
		if ext == ".m4a" {
			actual, err := decodedAudioMS(ctx, src)
			require.NoError(t, err)
			require.EqualValues(t, 21000, actual, "exclude partial AAC frame padding")
		}
		center, err := nearestPause(ctx, src, 8000, 21000)
		require.NoError(t, err)
		require.InDelta(t, 10000, center, 50)
		for i, p := range []audioPart{{0, 17500}, {2500, 21000}} {
			c := feishuCheckpoint{Parts: []audioPart{p}}
			dst := filepath.Join(dir, c.partName(src))
			if ext == ".mp3" {
				require.Equal(t, ".mp3", filepath.Ext(dst))
			}
			require.NoError(t, renderAudioPart(ctx, src, dst, p))
			require.Equal(t, os.FileMode(0600), mustFileInfo(t, dst).Mode().Perm())
			local, err := nearestPause(ctx, dst, 6000, p.EndMS-p.StartMS)
			require.NoError(t, err)
			require.InDelta(t, 10000, local+p.StartMS, 100, "part %d %s", i, ext)
			require.NoError(t, os.Remove(dst))
		}
	}
}

func TestAudioPartFailureDoesNotLeakPathOrUploadPartialResults(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "private.mp3")
	dst := filepath.Join(dir, "part.m4a")
	require.NoError(t, os.WriteFile(src, []byte("corrupt"), 0600))
	ctx := context.Background()
	_, err := planAudioParts(ctx, src)
	require.Error(t, err)
	require.NotContains(t, err.Error(), src)
	require.Error(t, renderAudioPart(ctx, src, dst, audioPart{0, 2000}))
	require.NoFileExists(t, dst)
	files, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
	t.Setenv("PATH", dir)
	_, err = planAudioParts(ctx, src)
	require.Equal(t, "audio_tool_unavailable", classifyAdapterError(err).code)
}
