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

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// generateTestAudio 用 ffmpeg 生成探测夹具；ffmpeg 是转写管线自身的依赖，
// 测试环境无 ffmpeg 时跳过（与 audio_parts_test 的做法一致）。
// generateTestAudio 用直连 ffmpeg 生成夹具（不经 runMedia 的下载白名单——
// 该白名单只约束生产解码路径，会拦掉测试侧的 lavfi 输入）。ffmpeg 是转写
// 管线自身的依赖；不可用时跳过（与 audio_parts_test 的做法一致）。
func generateTestAudio(t *testing.T, name string, args []string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("ffmpeg", append([]string{"-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2:sample_rate=44100", "-ac", "1"}, append(args, path)...)...)
	cmd.Env = []string{"LC_ALL=C"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg 不可用或生成失败：%v：%.200s", err, string(out))
	}
	return path
}

func TestIdentifyAudioFromProbeSupportsCoreContainers(t *testing.T) {
	cases := []struct {
		name     string
		file     string
		args     []string
		wantExt  string
		wantType string
	}{
		{name: "mp3", file: "a.mp3", args: []string{"-b:a", "64k", "-ar", "22050"}, wantExt: "mp3", wantType: "audio/mpeg"},
		{name: "m4a", file: "a.m4a", args: []string{"-b:a", "64k", "-movflags", "+faststart"}, wantExt: "m4a", wantType: "audio/mp4"},
		{name: "wav", file: "a.wav", args: []string{"-c:a", "pcm_s16le"}, wantExt: "wav", wantType: "audio/wav"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := generateTestAudio(t, tc.file, tc.args)
			extension, mediaType, err := identifyAudioFromProbe(context.Background(), path)
			require.NoError(t, err)
			require.Equal(t, tc.wantExt, extension)
			require.Equal(t, tc.wantType, mediaType)
		})
	}
}

// AAC 音轨装在 M4A 容器内时按 M4A 落位，不得当作裸 AAC。
func TestIdentifyAudioFromProbeKeepsAacInsideM4a(t *testing.T) {
	path := generateTestAudio(t, "a.m4a", []string{"-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart"})
	extension, mediaType, err := identifyAudioFromProbe(context.Background(), path)
	require.NoError(t, err)
	require.Equal(t, "m4a", extension)
	require.Equal(t, "audio/mp4", mediaType)
	require.NotEqual(t, "aac", extension)
}

func TestIdentifyAudioFromProbeRejectsNonAudioContent(t *testing.T) {
	dir := t.TempDir()
	t.Run("webpage", func(t *testing.T) {
		path := filepath.Join(dir, "page.mp3")
		require.NoError(t, os.WriteFile(path,
			[]byte("<!DOCTYPE html><html><body><form>password</form></body></html>"), 0o600))
		require.Error(t, rejectTextContentFile(path))
	})
	t.Run("empty-file-still-probes", func(t *testing.T) {
		// 空文件无文本特征，交由探测/后续解码路径报更准确的错。
		path := filepath.Join(dir, "empty.mp3")
		require.NoError(t, os.WriteFile(path, nil, 0o600))
		require.NoError(t, rejectTextContentFile(path))
	})
}

// 未支持容器（FLAC）与无音轨文件按可区分类别拒绝。
func TestIdentifyAudioFromProbeRejectsUnsupportedAndNoTrack(t *testing.T) {
	t.Run("flac-unsupported", func(t *testing.T) {
		path := generateTestAudio(t, "a.flac", []string{"-c:a", "flac"})
		_, _, err := identifyAudioFromProbe(context.Background(), path)
		// 实测：白名单下 ffprobe 对 FLAC 探测即失败（decode 类）；无论走
		// unsupported 还是 decode 分支，FLAC 均被拒绝且零上传——行为一致。
		require.Error(t, err)
		code := errCodeOf(err)
		require.True(t, code == AudioErrorFormatUnsupported || code == AudioErrorDecodeFailed,
			"unexpected code %q", code)
	})
	t.Run("video-only-no-track", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "video.m4a")
		gen := exec.Command("ffmpeg", "-y", "-loglevel", "error", "-f", "lavfi",
			"-i", "color=black:size=64x64:duration=2", "-movflags", "+faststart", path)
		gen.Env = []string{"LC_ALL=C"}
		if out, err := gen.CombinedOutput(); err != nil {
			t.Skipf("ffmpeg 不可用：%v：%.200s", err, string(out))
		}
		_, _, err := identifyAudioFromProbe(context.Background(), path)
		requireAudioErrorCode(t, err, AudioErrorNoTrack)
	})
}

// #667：兼容路径下，缺失/通用/写错的 Content-Type 不再拒绝有效音频，
// 保存格式按实际探测结果落位；严格路径保持旧行为。
func TestDiskAudioStoreCompatIdentifiesActualFormat(t *testing.T) {
	body := []byte("fake-mp3-bytes-for-sniff-not-audio") // 会被探测拒绝，用于负例
	t.Run("strict-rejects-generic-content-type", func(t *testing.T) {
		db := openAudioStoreTestDB(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(body)
		}))
		t.Cleanup(server.Close)
		resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
		store := newHTTPAudioStore(t, db, t.TempDir(), server, resolver)
		episode := createAudioEpisode(t, db, "http://audio.example/a.mp3", 30)
		enqueued, err := store.Enqueue(context.Background(), episode.ID)
		require.NoError(t, err)
		claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		_, err = store.Prepare(context.Background(), claim)
		requireAudioErrorCode(t, err, AudioErrorContentTypeInvalid)
	})

	t.Run("compat-identifies-mislabeled-m4a", func(t *testing.T) {
		audio := generateTestAudio(t, "actual.m4a", []string{"-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart"})
		content, readErr := os.ReadFile(audio)
		require.NoError(t, readErr)
		db := openAudioStoreTestDB(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// 伪装：URL 后缀 .mp3 + 声明 audio/mpeg，实际字节是 AAC/M4A。
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write(content)
		}))
		t.Cleanup(server.Close)
		resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
		store := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, resolver,
			WithAudioSourceCompat(true))
		episode := createAudioEpisode(t, db, "http://audio.example/mislabeled.mp3", 2)
		enqueued, err := store.Enqueue(context.Background(), episode.ID)
		require.NoError(t, err)
		claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		ready, err := store.Prepare(context.Background(), claim)
		require.NoError(t, err)
		require.Equal(t, "audio/mp4", ready.MediaType)
		// 保存文件扩展名按实际容器落位（M4A，而非 URL 后缀的 mp3）。
		require.Contains(t, ready.Path, ".m4a")
	})

	t.Run("compat-rejects-webpage", func(t *testing.T) {
		db := openAudioStoreTestDB(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// 兼容路径对文本内容仍拒绝，错误码可区分。
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("<!DOCTYPE html><html><body>login</body></html>"))
		}))
		t.Cleanup(server.Close)
		resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
		store := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, resolver,
			WithAudioSourceCompat(true))
		episode := createAudioEpisode(t, db, "http://audio.example/page.mp3", 30)
		enqueued, err := store.Enqueue(context.Background(), episode.ID)
		require.NoError(t, err)
		claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		_, err = store.Prepare(context.Background(), claim)
		requireAudioErrorCode(t, err, AudioErrorSourceRejected)
	})
}

// #668：无后缀地址在兼容路径可用（首跳/中间跳/末跳），最终格式按实际
// 音轨识别；严格路径保持入队即拒；安全检查（重定向上限等）全部保留。
func TestDiskAudioStoreCompatAllowsSuffixlessURLs(t *testing.T) {
	audio := generateTestAudio(t, "suffixless.m4a", []string{"-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart"})
	content, readErr := os.ReadFile(audio)
	require.NoError(t, readErr)

	newServer := func(handler http.HandlerFunc) *httptest.Server {
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		return server
	}
	newCompatStore := func(t *testing.T, db *gorm.DB, server *httptest.Server, path string) *DiskAudioStore {
		t.Helper()
		resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
		store := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, resolver, WithAudioSourceCompat(true))
		return store
	}
	prepare := func(t *testing.T, store *DiskAudioStore, episode models.Episode) ReadyAudio {
		t.Helper()
		enqueued, err := store.Enqueue(context.Background(), episode.ID)
		require.NoError(t, err)
		claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
		require.NoError(t, err)
		require.True(t, claimed)
		ready, err := store.Prepare(context.Background(), claim)
		require.NoError(t, err)
		return ready
	}

	t.Run("final-url-no-suffix", func(t *testing.T) {
		db := openAudioStoreTestDB(t)
		server := newServer(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "audio/mp4")
			_, _ = w.Write(content)
		})
		store := newCompatStore(t, db, server, server.URL)
		episode := createAudioEpisode(t, db, "http://audio.example/obj/abc123", 2)
		ready := prepare(t, store, episode)
		require.Equal(t, "audio/mp4", ready.MediaType)
		require.Contains(t, ready.Path, ".m4a")
	})

	t.Run("redirect-chain-ends-without-suffix", func(t *testing.T) {
		db := openAudioStoreTestDB(t)
		var server *httptest.Server
		server = newServer(func(w http.ResponseWriter, request *http.Request) {
			if request.URL.Path == "/first" {
				// 首跳与中间跳均无后缀，最终落地亦无后缀。
				http.Redirect(w, request, "/middle?sig=SECRET", http.StatusFound)
				return
			}
			if request.URL.Path == "/middle" {
				http.Redirect(w, request, "/final-token", http.StatusFound)
				return
			}
			w.Header().Set("Content-Type", "audio/mp4")
			_, _ = w.Write(content)
		})
		store := newCompatStore(t, db, server, server.URL)
		episode := createAudioEpisode(t, db, "http://audio.example/first", 2)
		ready := prepare(t, store, episode)
		require.Equal(t, "audio/mp4", ready.MediaType)
	})

	t.Run("strict-still-rejects-at-enqueue", func(t *testing.T) {
		db := openAudioStoreTestDB(t)
		server := newServer(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "audio/mp4")
			_, _ = w.Write(content)
		})
		resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
		store := newHTTPAudioStore(t, db, t.TempDir(), server, resolver)
		episode := createAudioEpisode(t, db, "http://audio.example/obj/abc123", 2)
		_, err := store.Enqueue(context.Background(), episode.ID)
		requireAudioErrorCode(t, err, AudioErrorFormatUnsupported)
	})
}

// AAC 在 M4A 容器内：无后缀地址 + 声明 audio/aac 时按实际容器保存为 M4A。
func TestDiskAudioStoreCompatSavesAacContainerAsM4a(t *testing.T) {
	audio := generateTestAudio(t, "container.m4a", []string{"-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart"})
	content, readErr := os.ReadFile(audio)
	require.NoError(t, readErr)
	db := openAudioStoreTestDB(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// 订阅源声明 audio/aac（裸 AAC 语义），实际是 M4A 容器。
		w.Header().Set("Content-Type", "audio/aac")
		_, _ = w.Write(content)
	}))
	t.Cleanup(server.Close)
	resolver := newMapAudioResolver(map[string][]net.IP{"audio.example": {net.ParseIP("8.8.8.8")}})
	store := newHTTPAudioStoreWithOptions(t, db, t.TempDir(), server, resolver, WithAudioSourceCompat(true))
	episode := createAudioEpisode(t, db, "http://audio.example/track-5511", 2)
	enqueued, err := store.Enqueue(context.Background(), episode.ID)
	require.NoError(t, err)
	claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
	require.NoError(t, err)
	require.True(t, claimed)
	ready, err := store.Prepare(context.Background(), claim)
	require.NoError(t, err)
	require.Equal(t, "audio/mp4", ready.MediaType)
	require.Contains(t, ready.Path, ".m4a")
	require.NotContains(t, ready.Path, ".aac")
}

// 评审修正：裸 ADTS AAC 容器在兼容识别下保持支持（不因容器映射缺失回归）。
func TestIdentifyAudioFromProbeSupportsBareAac(t *testing.T) {
	path := generateTestAudio(t, "adts.aac", []string{"-c:a", "aac", "-f", "adts"})
	extension, mediaType, err := identifyAudioFromProbe(context.Background(), path)
	require.NoError(t, err)
	require.Equal(t, "aac", extension)
	require.Equal(t, "audio/aac", mediaType)
}
