package processing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"magicpodcast/internal/models"
)

// 生成可控内容的测试服务器：每次请求都返回同一份字节。
func newFixedContentServer(t *testing.T, content []byte, contentType string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write(content)
	}))
	t.Cleanup(server.Close)
	return server
}

// 预置一条「解码失败且带内容校验值」的历史失败行。
func seedDecodeFailedAsset(t *testing.T, db *gorm.DB, episodeID uint, digest string) {
	t.Helper()
	now := "2026-12-19 00:00:00+00:00"
	require.NoError(t, db.Exec(`INSERT INTO episode_audio_assets
		(episode_id, source_digest, status, relative_path, sha256, size_bytes, duration_seconds,
		 media_type, extension, error_code, error_message, queued_at, created_at, updated_at, failed_at,
		 decode_failed_at)
		VALUES (?, 'seed-digest', 'failed', '', ?, 100, 0, 'audio/mpeg', 'mp3',
			'audio_decode_failed', '音频内容无法解码', ?, ?, ?, ?, ?)`,
		episodeID, digest, now, now, now, now, now).Error)
}

// #669：解码失败类的历史行与本次内容一致时，Prepare 以 audio_bad_content_repeated
// 终止（同内容最多重取一次）；换到不同内容则正常就绪。
func TestPrepareStopsOnRepeatedBadContent(t *testing.T) {
	body := []byte("still-bad-content-bytes")
	sha := sha256Hex(body)

	t.Run("same-content-stops", func(t *testing.T) {
		db := openAudioStoreTestDB(t)
		server := newFixedContentServer(t, body, "audio/mpeg")
		resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
		store := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, resolver, WithAudioSourceCompat(true))
		episode := createAudioEpisode(t, db, "http://audio.example/bad.mp3", 30)
		seedDecodeFailedAsset(t, db, episode.ID, sha)

		enqueued, err := store.Enqueue(context.Background(), episode.ID)
		require.NoError(t, err)
		claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		_, err = store.Prepare(context.Background(), claim)
		requireAudioErrorCode(t, err, AudioErrorBadContentRepeated)
	})

	t.Run("different-content-proceeds", func(t *testing.T) {
		db := openAudioStoreTestDB(t)
		server := newFixedContentServer(t, body, "audio/mpeg")
		resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
		store := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, resolver, WithAudioSourceCompat(true))
		episode := createAudioEpisode(t, db, "http://audio.example/bad.mp3", 30)
		// 历史失败行是另一份内容：不命中「同内容停止」。
		seedDecodeFailedAsset(t, db, episode.ID, sha256Hex([]byte("a-different-old-bad-file")))

		enqueued, err := store.Enqueue(context.Background(), episode.ID)
		require.NoError(t, err)
		claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		// 该内容本身仍是文本外垃圾 → 识别阶段失败，但错误类别应为解码失败
		// （不可重试类别不再扩大重取），而非同内容重复。
		_, err = store.Prepare(context.Background(), claim)
		require.Error(t, err)
		require.NotEqual(t, AudioErrorBadContentRepeated, requireStoreErrorCode(t, err))
	})
}

// #669：429 携带 Retry-After 时提示写入失败行，reconcile 取较大退避。
func TestPrepareRecordsRetryAfterHint(t *testing.T) {
	db := openAudioStoreTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte("slow down"))
	}))
	t.Cleanup(server.Close)
	resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
	store := newHTTPAudioStore(t, db, t.TempDir(), server, resolver)
	episode := createAudioEpisode(t, db, "http://audio.example/limited.mp3", 30)

	enqueued, err := store.Enqueue(context.Background(), episode.ID)
	require.NoError(t, err)
	claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	_, err = store.Prepare(context.Background(), claim)
	requireAudioErrorCode(t, err, AudioErrorHTTPTemporary)

	asset := models.EpisodeAudioAsset{}
	require.NoError(t, db.Where("episode_id = ?", episode.ID).Order("id DESC").First(&asset).Error)
	require.EqualValues(t, 7, asset.RetryAfterSeconds)
}

func requireStoreErrorCode(t *testing.T, err error) string {
	t.Helper()
	storeErr, ok := err.(*AudioStoreError)
	require.True(t, ok, "expected AudioStoreError, got %T", err)
	return storeErr.Code
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// #669：自动重取开关关闭时，解码失败不使缓存退出复用（旧行为保持）。
func TestPlanAudioPartsOffKeepsCache(t *testing.T) {
	bad := []byte("undecodable-binary-not-audio at all")
	sha := sha256Hex(bad)
	db := openAudioStoreTestDB(t)
	episode := createAudioEpisode(t, db, "http://audio.example/off.mp3", 30)
	now := "2026-12-19 00:00:00+00:00"
	relative := filepath.ToSlash(filepath.Join("episodes", fmt.Sprintf("%d", episode.ID), "asset-off.mp3"))
	require.NoError(t, db.Exec(`INSERT INTO episode_audio_assets
		(episode_id, source_digest, status, relative_path, sha256, size_bytes, duration_seconds,
		 media_type, extension, error_code, error_message, queued_at, created_at, updated_at)
		VALUES (?, 'off-digest', 'ready', ?, ?, ?, 30, 'audio/mpeg', 'mp3',
			'', '', ?, ?, ?)`,
		episode.ID, relative, sha, len(bad), now, now, now).Error)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, filepath.Dir(relative)), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, relative), bad, 0o600))

	store := &DiskAudioStore{}
	store.db = db
	store.root = dir
	store.now = func() time.Time { return time.Now().UTC() }
	store.autoRecovery = false
	_, err := store.PlanAudioParts(context.Background(), filepath.Join(dir, relative))
	require.Error(t, err)
	var asset models.EpisodeAudioAsset
	require.NoError(t, db.Where("episode_id = ?", episode.ID).First(&asset).Error)
	require.Equal(t, models.EpisodeAudioAssetStatusReady, asset.Status, "关闭开关不得失效缓存")
}
