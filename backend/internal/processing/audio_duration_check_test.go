package processing

// #670/#673：偏短判定与时间轴范围核对的阈值边界穷举与处置模式验证。

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"magicpodcast/internal/models"
)

func TestEvaluateDurationSuspicionThresholds(t *testing.T) {
	cases := []struct {
		name       string
		measured   int64
		declared   int64
		suspicious bool
		hasRef     bool
	}{
		// A 组边界与两侧
		{name: "A-恰好在阈（20%/差120s）", measured: 480, declared: 600, suspicious: true, hasRef: true},
		{name: "A-低于比例阈", measured: 481, declared: 600, suspicious: false, hasRef: true},
		{name: "A-比例够但差值不足", measured: 470, declared: 550, suspicious: false, hasRef: true},
		{name: "A-差值恰60但比例不足", measured: 540, declared: 600, suspicious: false, hasRef: true},
		// B 组边界与两侧
		{name: "B-恰一半（不触发）", measured: 50, declared: 100, suspicious: false, hasRef: true},
		{name: "B-不足一半且差≥10", measured: 49, declared: 100, suspicious: true, hasRef: true},
		{name: "B-不足一半但差<10", measured: 97, declared: 100, suspicious: false, hasRef: true},
		// 评审原始样本
		{name: "30s截成9.6s", measured: 10, declared: 30, suspicious: true, hasRef: true},
		{name: "长集截半", measured: 1200, declared: 2400, suspicious: true, hasRef: true},
		// 对照：广告差 / 正常
		{name: "广告差1s内", measured: 29, declared: 30, suspicious: false, hasRef: true},
		// 无标注：未知值不按零处理
		{name: "无标注时长", measured: 10, declared: 0, suspicious: false, hasRef: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			verdict := evaluateDurationSuspicion(tc.measured, tc.declared)
			require.Equal(t, tc.suspicious, verdict.Suspicious, "reason=%q", verdict.Reason)
			require.Equal(t, tc.hasRef, verdict.HasReference)
		})
	}
}

func TestEvaluateDurationSuspicionExactEdges(t *testing.T) {
	// 比例恰 20% 且差恰 60：触发
	require.True(t, evaluateDurationSuspicion(240, 300).Suspicious)
	// 比例恰 20% 但差 59：不触发
	require.False(t, evaluateDurationSuspicion(236, 295).Suspicious)
	// B 组：恰一半不触发；不足一半且差 ≥10 触发
	require.False(t, evaluateDurationSuspicion(12, 24).Suspicious)
	require.True(t, evaluateDurationSuspicion(12, 26).Suspicious)
}

// 生成「实测 2 秒、声明 30 秒」的可疑场景并走完 Prepare，得到 ready 文件。
func prepareSuspiciousAudio(t *testing.T, mode string) (*DiskAudioStore, *gorm.DB, models.Episode, ReadyAudio) {
	t.Helper()
	requireAudioTools(t)
	short := filepath.Join(t.TempDir(), "short.wav")
	createMedia(t, "-f", "lavfi", "-i", "sine=duration=2", short)
	body, err := os.ReadFile(short)
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	db := openAudioStoreTestDB(t)
	resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
	store := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, resolver,
		WithAudioDurationCheckMode(mode))
	episode := createAudioEpisode(t, db, "http://audio.example/suspicious.wav", 30)
	enqueued, err := store.Enqueue(context.Background(), episode.ID)
	require.NoError(t, err)
	claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	ready, err := store.Prepare(context.Background(), claim)
	require.NoError(t, err)
	return store, db, episode, ready
}

func errCodeOf(err error) string {
	var adapterErr *AdapterError
	if errors.As(err, &adapterErr) {
		return adapterErr.ErrorCode
	}
	var storeErr *AudioStoreError
	if errors.As(err, &storeErr) {
		return storeErr.Code
	}
	return ""
}

// block 模式：首次可疑退出缓存并标记；log 模式只记录不拦截。
func TestPlanAudioPartsDurationModes(t *testing.T) {
	t.Run("log-mode-continues", func(t *testing.T) {
		store, db, episode, ready := prepareSuspiciousAudio(t, DurationCheckLog)
		_, err := store.PlanAudioParts(context.Background(), ready.Path)
		require.NoError(t, err, "log 模式只记录，不拦截")
		var asset models.EpisodeAudioAsset
		require.NoError(t, db.Where("episode_id = ?", episode.ID).First(&asset).Error)
		require.Equal(t, models.EpisodeAudioAssetStatusReady, asset.Status)
		require.Nil(t, asset.DurationFlaggedAt)
	})

	t.Run("block-mode-flags-and-fails-retryable", func(t *testing.T) {
		store, db, episode, ready := prepareSuspiciousAudio(t, DurationCheckBlock)
		_, err := store.PlanAudioParts(context.Background(), ready.Path)
		require.Error(t, err)
		require.Equal(t, AudioDurationSuspiciousCode, errCodeOf(err))
		var asset models.EpisodeAudioAsset
		require.NoError(t, db.Where("episode_id = ?", episode.ID).First(&asset).Error)
		require.Equal(t, models.EpisodeAudioAssetStatusFailed, asset.Status)
		require.NotNil(t, asset.DurationFlaggedAt)
	})

	t.Run("block-mode-second-hit-stops", func(t *testing.T) {
		store, db, _, ready := prepareSuspiciousAudio(t, DurationCheckBlock)
		// 预置时长标记：复核后再次可疑即终止。
		require.NoError(t, db.Exec(`UPDATE episode_audio_assets SET duration_flagged_at = ?`,
			store.now().UTC()).Error)
		_, err := store.PlanAudioParts(context.Background(), ready.Path)
		require.Error(t, err)
		require.Equal(t, AudioDurationUnresolvedCode, errCodeOf(err))
	})

	t.Run("off-mode-no-check", func(t *testing.T) {
		store, db, episode, ready := prepareSuspiciousAudio(t, DurationCheckOff)
		_, err := store.PlanAudioParts(context.Background(), ready.Path)
		require.NoError(t, err)
		var asset models.EpisodeAudioAsset
		require.NoError(t, db.Where("episode_id = ?", episode.ID).First(&asset).Error)
		require.Nil(t, asset.DurationFlaggedAt)
	})
}

// #673：时间轴范围核对边界（取整容差 3s；末段起点不充当讲话结束时间）。
func TestEvaluateTimelineRange(t *testing.T) {
	// 边界内：末段起点恰在时长处
	v := evaluateTimelineRange(30_000, 30, TranscriptTimelineToleranceSeconds)
	require.False(t, v.OutOfRange)
	require.EqualValues(t, 0, v.TailGapSeconds)
	// 容差内：末段起点超出 3 秒（测量取整余量）
	v = evaluateTimelineRange(32_000, 30, TranscriptTimelineToleranceSeconds)
	require.False(t, v.OutOfRange)
	// 越界：超出容差
	v = evaluateTimelineRange(34_500, 30, TranscriptTimelineToleranceSeconds)
	require.True(t, v.OutOfRange)
	// 16388 对照：末段起点距片尾约 522 秒（音乐片尾）——不越界，仅记录间隙
	v = evaluateTimelineRange(3_000_000, 3600, TranscriptTimelineToleranceSeconds)
	require.False(t, v.OutOfRange)
	require.EqualValues(t, 600, v.TailGapSeconds)
	// 毫秒进位：末段 9.8s、时长 10s（起点秒数 10 ≤ 10+3）
	v = evaluateTimelineRange(9_800, 10, TranscriptTimelineToleranceSeconds)
	require.False(t, v.OutOfRange)
}
