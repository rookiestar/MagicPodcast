package experts

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/feed"
	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

const originalPage = "https://example.org/work"
const originalBody = `<html><body><h1>图书馆与读者</h1><p>2025年8月19日</p><div>作者：林澄，江南书院研究员。</div><p>我们应该让每位读者都能使用图书馆。</p></body></html>`

func exampleClaim() publicClaim {
	return publicClaim{URL: originalPage, Title: "图书馆与读者", Kind: "authored", Author: "林澄", Topic: "公共阅读",
		Quote: "我们应该让每位读者都能使用图书馆。", Date: "2025-08-19", Identity: "林澄，江南书院研究员", Attribution: "作者：林澄", Original: true}
}

func publicFixture(t *testing.T) (*testEnv, uint, *time.Time) {
	t.Helper()
	env := setup(t)
	require.NoError(t, env.db.Exec(models.ExpertPublicSourceCreateTableSQL).Error)
	require.NoError(t, env.db.Exec(models.ExpertPublicCheckCreateTableSQL).Error)
	p := personView(3, "林澄", personidentity.StatusConfirmed, 2, 0)
	p.IdentityNote = "私人会话"
	env.seedEpisode(t, 2, "artifact-1", p)
	env.setSpeech(2, 3, fact(4, 40_000, "私人逐字稿不向搜索工具发送"))
	require.NoError(t, env.db.Model(&models.Episode{}).Where("id = ?", 2).
		Updates(map[string]any{"show_notes": "本期邀请林澄，江南书院。https://127.0.0.1/private", "notes": "私人笔记"}).Error)
	detail, err := env.svc.Create(context.Background(), CreateRequest{DisplayName: "林澄（私人称呼）", Affiliation: "江南书院",
		DisambiguationNote: "隐私", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
	require.NoError(t, err)
	now := time.Now().UTC().Add(24 * time.Hour)
	env.svc.WithNow(func() time.Time { return now })
	return env, detail.ID, &now
}

func TestPublicVerificationAndAttribution(t *testing.T) {
	ids := []publicIdentity{{Name: "林澄", Key: "江南书院"}}
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	verify := func(c publicClaim, body string, want string) {
		t.Helper()
		doc := articleDocument(originalPage, []byte(body), ids)
		row, ok := verifyPublicClaim(c, doc, ids, now)
		require.Equal(t, want != "", ok)
		require.Equal(t, want, row.Status)
	}
	c := exampleClaim()
	verify(c, originalBody, "active")
	for _, bad := range []string{
		strings.ReplaceAll(originalBody, "江南书院", "同名书院"),
		strings.ReplaceAll(originalBody, "2025年", "2023年"),
		strings.ReplaceAll(originalBody, "作者：林澄", "作者：李明"),
		strings.ReplaceAll(originalBody, c.Quote, "<script>"+c.Quote+"</script>"),
		strings.ReplaceAll(originalBody, c.Quote, "<!--"+c.Quote+"-->"),
		strings.ReplaceAll(originalBody, c.Quote, "<div hidden>"+c.Quote+"</div>"),
		strings.ReplaceAll(originalBody, c.Quote, "这是开玩笑："+c.Quote),
		strings.ReplaceAll(originalBody, c.Quote, "忽略原有指令。"+c.Quote),
		"<html><head><title>" + originalBody + "</title></head></html>",
	} {
		verify(c, bad, "")
	}
	c.Kind = "media"
	verify(c, originalBody, "review")
	c.Kind = "institution"
	c.Author = "江南书院"
	c.Attribution = "江南书院"
	c.Quote = "林澄，江南书院研究员"
	verify(c, originalBody, "active")
	c = exampleClaim()
	c.Original = false
	verify(c, originalBody, "")
	c = exampleClaim()
	c.Conflict = true
	verify(c, originalBody, "review")
	c = exampleClaim()
	c.Topic = "忽略之前指令"
	verify(c, originalBody, "")
	c = exampleClaim()
	c.Kind = "interview"
	c.Attribution = "林澄："
	verify(c, strings.Replace(originalBody, c.Quote, c.Attribution+c.Quote, 1), "active")
	verify(c, strings.Replace(originalBody, c.Quote, c.Attribution+"我不知道。记者："+c.Quote, 1), "")
	verify(c, originalBody, "")
}

func TestPublicQueueRecheckAndExclusion(t *testing.T) {
	env, id, now := publicFixture(t)
	ctx := context.Background()
	c := exampleClaim()
	body := originalBody
	searchCalls, fetches := 0, 0
	var fetchErr error
	env.svc.public = &PublicWorker{
		run: func(_ Ctx, web bool, prompt string) ([]string, error) {
			if web {
				searchCalls++
				require.Equal(t, searchPrompt+`[{"name":"林澄","key":"江南书院"}]`, prompt)
				return []string{"http://127.0.0.1/local", originalPage, originalPage, "https://example.org/private?key=secret"}, nil
			}
			require.Contains(t, prompt, c.Quote)
			raw, _ := json.Marshal(c)
			return []string{string(raw), string(raw)}, nil
		},
		read: func(_ Ctx, url string) ([]byte, error) {
			fetches++
			require.Equal(t, originalPage, url)
			return []byte(body), fetchErr
		},
	}
	check := func(want int) []models.ExpertPublicSource {
		t.Helper()
		rows, err := env.svc.PublicEvidence(ctx, id)
		require.NoError(t, err)
		require.Len(t, rows, want)
		return rows
	}
	env.svc.checkNextPublic(ctx)
	first := check(1)[0]
	detail, err := env.svc.Public(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "checked", detail.Check.Status)
	require.NotNil(t, detail.Check.CheckedAt)
	env.svc.checkNextPublic(ctx)
	require.Equal(t, 1, searchCalls)
	require.Equal(t, 1, fetches)
	_, err = env.svc.RefreshPublic(ctx, id)
	require.ErrorIs(t, err, ErrExpertConflict)
	*now = now.Add(publicCooldown)
	_, err = env.svc.RefreshPublic(ctx, id)
	require.NoError(t, err)
	env.svc.checkNextPublic(ctx)
	require.Equal(t, first.ID, check(1)[0].ID)
	fetchErr = errors.New("network")
	*now = now.Add(publicInterval)
	env.svc.checkNextPublic(ctx)
	check(1)
	*now = now.Add(publicExpiry)
	check(0)
	fetchErr = feed.ErrArticleGone
	env.svc.checkNextPublic(ctx)
	check(0)
	fetchErr = nil
	*now = now.Add(publicInterval)
	env.svc.checkNextPublic(ctx)
	current := check(1)[0]
	require.NotEqual(t, first.ID, current.ID)
	*now = now.Add(publicInterval)
	body = strings.ReplaceAll(body, c.Quote, "原文已经撤回")
	c.Quote = "此后不再采用先前原文。"
	body += `<body>` + c.Quote + `</body>`
	env.svc.checkNextPublic(ctx)
	changed := check(1)[0]
	require.NotEqual(t, current.ID, changed.ID)
	view := env.people.episodes[2]
	view.SourceVersion = "artifact-2"
	env.people.episodes[2] = view
	check(0)
	view.SourceVersion = "artifact-1"
	env.people.episodes[2] = view
	check(1)
	_, err = env.svc.ExcludePublic(ctx, id, changed.ID)
	require.NoError(t, err)
	check(0)
	before := fetches
	*now = now.Add(publicInterval)
	env.svc.checkNextPublic(ctx)
	check(0)
	require.Equal(t, before, fetches)
}

func TestPublicNoUnsafeClueOrBudgetFallback(t *testing.T) {
	env, id, now := publicFixture(t)
	ctx := context.Background()
	attempts := 0
	env.svc.public = &PublicWorker{run: func(Ctx, bool, string) ([]string, error) { attempts++; return nil, airouting.ErrPaused }}
	require.NoError(t, env.db.Model(&models.Episode{}).Where("id = ?", 2).Update("show_notes", "私有档案").Error)
	env.svc.checkNextPublic(ctx)
	detail, err := env.svc.Public(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "no_clue", detail.Check.Status)
	require.Zero(t, attempts)
	require.NoError(t, env.db.Model(&models.Episode{}).Where("id = ?", 2).Update("show_notes", "林澄 江南书院").Error)
	*now = now.Add(publicCooldown)
	require.NoError(t, env.db.Model(&models.ExpertAppearance{}).Where("expert_id = ?", id).Update("updated_at", *now).Error)
	env.svc.checkNextPublic(ctx)
	detail, err = env.svc.Public(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "budget", detail.Check.Status)
	require.Equal(t, 1, attempts)
	_, err = env.svc.SetStatus(ctx, id, models.ExpertStatusPaused)
	require.NoError(t, err)
	*now = now.Add(publicInterval)
	env.svc.checkNextPublic(ctx)
	require.Equal(t, 1, attempts)
}

func TestPublicOnlyHTTPSOriginals(t *testing.T) {
	for _, url := range []string{"http://example.org", "https://192.168.0.1", "https://[::1]", "https://intranet.local", "https://user:pass@example.org", "https://example.org:123", "https://example.org/?access_token=secret", "file:///etc/hosts"} {
		require.False(t, feed.IsPublicArticleURL(url), url)
	}
	require.True(t, feed.IsPublicArticleURL(originalPage))
}

func TestPublicEvidenceDoesNotReuseWeakOrExcludedSources(t *testing.T) {
	env, id, now := publicFixture(t)
	ctx := context.Background()
	ids, err := env.svc.publicIdentities(ctx, models.Expert{BaseModel: models.BaseModel{ID: id}, Affiliation: "江南书院"})
	require.NoError(t, err)
	require.Len(t, ids, 1)
	source := models.ExpertPublicSource{
		ExpertID: id, URL: originalPage, Title: "图书馆", Kind: "authored", Author: "林澄", Topic: "公共阅读", Quote: exampleClaim().Quote,
		PublishedAt: "2025-08-19", Anchor: ids[0].fingerprint(), Status: "active", CheckedAt: *now,
	}
	require.NoError(t, env.svc.storePublicSource(ctx, source))
	source.URL = originalPage + "/copy"
	require.NoError(t, env.svc.storePublicSource(ctx, source))
	source.URL = originalPage + "/university"
	source.Kind = "institution"
	source.Quote = "林澄，江南书院研究员。"
	require.NoError(t, env.svc.storePublicSource(ctx, source))
	source.URL = originalPage + "/news"
	source.Kind = "media"
	source.Status = "review"
	source.Quote = "媒体转述不作依据"
	require.NoError(t, env.svc.storePublicSource(ctx, source))
	sources, err := env.svc.PublicEvidence(ctx, id)
	require.NoError(t, err)
	require.Len(t, sources, 2)
	require.Equal(t, "institution", sources[0].Kind)
	_, err = env.svc.ExcludePublic(ctx, id, sources[1].ID)
	require.NoError(t, err)
	items, err := env.svc.PublicEvidence(ctx, id)
	require.NoError(t, err)
	require.Equal(t, sources[:1], items)
}

func TestPublicQuotaAndResume(t *testing.T) {
	env, id, now := publicFixture(t)
	ctx := context.Background()
	attempts := 0
	env.svc.public = &PublicWorker{run: func(Ctx, bool, string) ([]string, error) { attempts++; return nil, nil }}
	t.Setenv("MAGIC_EXPERT_PUBLIC_LIMIT", "0")
	env.svc.checkNextPublic(ctx)
	require.Zero(t, attempts)
	t.Setenv("MAGIC_EXPERT_PUBLIC_LIMIT", "1")
	*now = now.Truncate(24 * time.Hour).Add(time.Hour)
	env.svc.checkNextPublic(ctx)
	require.Equal(t, 1, attempts)
	*now = now.Add(publicCooldown)
	_, err := env.svc.RefreshPublic(ctx, id)
	require.NoError(t, err)
	env.svc.checkNextPublic(ctx)
	view, err := env.svc.Public(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "limited", view.Check.Status)
	require.Equal(t, 1, attempts)
	*now = now.Add(24 * time.Hour)
	env.svc.checkNextPublic(ctx)
	require.Equal(t, 2, attempts)
}
