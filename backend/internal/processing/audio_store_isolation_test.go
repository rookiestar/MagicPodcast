package processing

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestNewDiskAudioStoreForIsolationRejectsInvalidSpec(t *testing.T) {
	db := newAudioStoreTestDB(t)
	for _, spec := range []string{
		"",
		"resolve=a.example=93.184.216.34",
		"dial=127.0.0.1:9",
		"resolve=a.example;dial=127.0.0.1:9",
		"resolve=a.example=not-an-ip;dial=127.0.0.1:9",
	} {
		_, err := NewDiskAudioStoreForIsolation(db, t.TempDir(), spec, false)
		require.Error(t, err, "spec %q must be rejected", spec)
	}
}

// 隔离替身必须保持公网检查语义：解析仍报告声明的公网 IP，
// 只有实际 TCP 连接改拨受控源。生产路径不经过该构造器。
func TestNewDiskAudioStoreForIsolationDialsControlledOrigin(t *testing.T) {
	db := newAudioStoreTestDB(t)
	// 兼容路径会做文本内容粗判与容器探测：夹具必须是真实音频字节。
	body, err := os.ReadFile(generateTestAudio(t, "controlled.mp3",
		[]string{"-b:a", "64k", "-ar", "22050"}))
	require.NoError(t, err)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(body)
	}))
	defer server.Close()

	store, err := NewDiskAudioStoreForIsolation(
		db, t.TempDir(),
		"resolve=audio666.local=93.184.216.34;dial="+server.Listener.Addr().String(),
		true,
	)
	require.NoError(t, err)

	episode := createAudioEpisode(t, db, "http://audio666.local/a/sample.mp3", 30)
	enqueued, err := store.Enqueue(context.Background(), episode.ID)
	require.NoError(t, err)
	claim, claimed, err := store.Claim(context.Background(), enqueued.Asset.ID)
	require.NoError(t, err)
	require.True(t, claimed)

	ready, prepareErr := store.Prepare(context.Background(), claim)
	require.NoError(t, prepareErr)
	require.Equal(t, int64(len(body)), ready.SizeBytes)
	require.Equal(t, "audio/mpeg", ready.MediaType)
}

// 解析覆盖只作用于声明的映射主机，其他主机回落默认解析且公网检查不变。
func TestIsolationAudioResolverFallsBackToDefault(t *testing.T) {
	resolver := &isolationAudioResolver{answers: map[string][]net.IP{
		"audio666.local": {net.ParseIP("93.184.216.34")},
	}}
	ips, err := resolver.LookupIPAddr(context.Background(), "audio666.local")
	require.NoError(t, err)
	require.Len(t, ips, 1)
	require.True(t, net.ParseIP("93.184.216.34").Equal(ips[0].IP))
	require.True(t, isPublicAudioIP(ips[0].IP))

	// 未映射主机：本地回环名仍由默认解析器给出回环地址（公网检查会拒绝）。
	loopback, err := resolver.LookupIPAddr(context.Background(), "localhost")
	if err == nil && len(loopback) > 0 {
		require.True(t, loopback[0].IP.IsLoopback())
		require.False(t, isPublicAudioIP(loopback[0].IP))
	}
}

func newAudioStoreTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	return openAudioStoreTestDB(t)
}
