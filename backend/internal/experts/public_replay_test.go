package experts

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/models"
)

// TestPublicSubscriptionReplay 仅显式指定本地订阅环境时联网。隔离 SQLite，
// 不读生产库、不绑定项目 API 路由、不记录网页全文或模型原始回复。
func TestPublicSubscriptionReplay(t *testing.T) {
	python := os.Getenv("MAGIC_EXPERT_REPLAY_PYTHON")
	if python == "" {
		t.Skip("offline by default")
	}
	require.True(t, filepath.IsAbs(python))
	script, err := filepath.Abs("../codexruntime/runtime_host.py")
	require.NoError(t, err)
	root := t.TempDir()
	host, err := codexruntime.NewProcessHost(codexruntime.ProcessHostConfig{
		Command: []string{python, script}, WorkRoot: root, Profiles: codexruntime.DefaultProfiles(),
	})
	require.NoError(t, err)
	ctx := context.Background()
	defer host.Close(ctx)
	env, id, _ := publicFixture(t)
	env.svc.WithNow(time.Now).WithPublicResearch(nil, host, root)
	v := env.people.episodes[2]
	v.People[0].DisplayName = "Geoffrey Hinton"
	env.people.episodes[2] = v
	require.NoError(t, env.db.Model(&models.Expert{}).Where("id = ?", id).Updates(map[string]any{
		"display_name": "Geoffrey Hinton", "affiliation": "University of Toronto",
	}).Error)
	require.NoError(t, env.db.Model(&models.Episode{}).Where("id = ?", 2).Update("show_notes", "Geoffrey Hinton, University of Toronto").Error)
	env.svc.checkNextPublic(ctx)
	detail, err := env.svc.Public(ctx, id)
	require.NoError(t, err)
	items, err := env.svc.PublicEvidence(ctx, id)
	require.NoError(t, err)
	t.Logf("status=%s candidates=%d adopted=%d", detail.Check.Status, len(detail.Sources), len(items))
	require.NotEmpty(t, items, "未获得可核实的原文，需单独检查网络、页面变化或订阅状态")
	for _, item := range items {
		t.Logf("%s %s %s", item.Kind, item.PublishedAt, item.URL)
		_, err = env.svc.ExcludePublic(ctx, id, item.ID)
		require.NoError(t, err)
	}
	after, err := env.svc.PublicEvidence(ctx, id)
	require.NoError(t, err)
	require.Empty(t, after)
}
