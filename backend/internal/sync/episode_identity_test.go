package sync

import (
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
	ext "github.com/mmcdole/gofeed/extensions"
	"github.com/stretchr/testify/require"
)

func TestEpisodeNoFromItemDoesNotUseUnreliableITunesPosition(t *testing.T) {
	item := &gofeed.Item{
		Title: "昆山杜克大学周忆粟：AI 来了，年轻人的梯子被抽掉了",
		ITunesExt: &ext.ITunesItemExtension{
			Episode: "1",
		},
	}

	if got := episodeNoFromItem(item); got != "" {
		t.Fatalf("episodeNoFromItem() = %q, want empty for an unlabelled title", got)
	}
}

func TestEpisodeNoFromItemPrefersValidatedTitleLabel(t *testing.T) {
	item := &gofeed.Item{
		Title: "E246 对话餐饮收尸人",
		ITunesExt: &ext.ITunesItemExtension{
			Episode: "1",
		},
	}

	if got := episodeNoFromItem(item); got != "246" {
		t.Fatalf("episodeNoFromItem() = %q, want 246 from the title", got)
	}
}

func TestEpisodeIdentityKeyMatchesChineseSpacingVariants(t *testing.T) {
	published := time.Date(2026, 8, 21, 16, 38, 26, 0, time.UTC)
	tight := &models.Episode{
		PodcastID:     7,
		Title:         "第229期 永远的钟鼓楼",
		PublishedDate: published,
	}
	spaced := &models.Episode{
		PodcastID:     7,
		Title:         "第 229 期 永远的钟鼓楼",
		PublishedDate: published,
	}
	other := &models.Episode{
		PodcastID:     7,
		Title:         "第230期 机器人运动会",
		PublishedDate: published,
	}

	tightKey, tightOK := episodeIdentityKey(tight)
	spacedKey, spacedOK := episodeIdentityKey(spaced)
	if !tightOK || !spacedOK {
		t.Fatalf("episodeIdentityKey ok = %v/%v, want both true", tightOK, spacedOK)
	}
	if tightKey != spacedKey {
		t.Fatalf("identity keys differ: %q vs %q", tightKey, spacedKey)
	}
	otherKey, _ := episodeIdentityKey(other)
	if tightKey == otherKey {
		t.Fatalf("different episode numbers must not share an identity key: %q", tightKey)
	}
}

func TestEpisodeNoFromItemRecognizesChineseMarker(t *testing.T) {
	item := &gofeed.Item{Title: "第 229 期 永远的钟鼓楼"}

	if got := episodeNoFromItem(item); got != "229" {
		t.Fatalf("episodeNoFromItem() = %q, want 229 from the chinese marker", got)
	}
}

func TestAlternativeReviewRespectsDistinctEpisodes(t *testing.T) {
	prior := models.Episode{
		PodcastID: 7, GUID: "main", Title: "访谈", Duration: 1000,
		PublishedDate: time.Date(2026, 12, 7, 5, 30, 0, 0, time.UTC),
		Link:          "https://www.xiaoyuzhoufm.com/episode/6a0b0f8f1b7bd50295623a91",
		ShowNotes:     "本期访谈介绍山谷的地形、天气、常见动植物和适合露营的场地，并邀请三位当地向导共同讲述他们如何带队完成徒步、应对雨雪以及遇到风险时如何撤离的经验。",
	}
	next := prior
	next.GUID = "mirror"
	next.Link = ""
	key := alternativeReviewKey(&next)
	require.NotEmpty(t, key)
	require.Contains(t, episodeLookupKeys(&prior, true), key)
	require.NotContains(t, episodeLookupKeys(&prior, false), key)
	require.NotContains(t, episodeLookupKeys(&next, true), key)
	require.NotNil(t, alternativeReviewCandidate([]models.Episode{prior}, &next, next.Link))
	for name, modify := range map[string]func(*models.Episode){
		"different podcast":  func(v *models.Episode) { v.PodcastID++ },
		"missing date":       func(v *models.Episode) { v.PublishedDate = time.Time{} },
		"missing duration":   func(v *models.Episode) { v.Duration = 0 },
		"different duration": func(v *models.Episode) { v.Duration++ },
	} {
		item := next
		modify(&item)
		require.NotEqual(t, key, alternativeReviewKey(&item), name)
	}
	next.Link = "https://www.xiaoyuzhoufm.com/episode/6a0b0f8f1b7bd50295623a92"
	require.Nil(t, alternativeReviewCandidate([]models.Episode{prior}, &next, next.Link))
	next.Link = ""
	next.ShowNotes = "只是一段很短的节目简介"
	require.Nil(t, alternativeReviewCandidate([]models.Episode{prior}, &next, next.Link))
	next.ShowNotes = strings.Repeat("内容不同", 24)
	require.Nil(t, alternativeReviewCandidate([]models.Episode{prior}, &next, next.Link))
}

func TestAlternativeReviewPublicationSkew(t *testing.T) {
	// 不同平台换号，移除标题前缀，来源前后各带自己的说明。
	body := strings.Repeat("林", 64) + strings.Repeat("海", 64) + strings.Repeat("路", 64)
	old := models.Episode{
		PodcastID: 24, GUID: "old", Title: "219. 远行记录", Duration: 2701,
		PublishedDate: time.Date(2026, 4, 7, 17, 0, 0, 0, time.UTC),
		Link:          "https://www.xiaoyuzhoufm.com/episode/6a0b0f8f1b7bd50295623a91",
		ShowNotes:     body + "平台声明",
	}
	incoming := old
	incoming.Title = "远行记录"
	incoming.GUID = "new"
	incoming.Link = ""
	incoming.PublishedDate = old.PublishedDate.Add(-245 * time.Second)
	incoming.ShowNotes = "<span>渠道寄语</span>" + body
	prior := []models.Episode{old}
	require.Contains(t, episodeLookupKeys(&old, true), alternativeReviewKey(&old))
	require.NotContains(t, episodeLookupKeys(&old, false), alternativeReviewKey(&old))
	require.True(t, alternativeReviewTitle(old.Title, incoming.Title))
	require.True(t, alternativeReviewTitle(incoming.Title, old.Title))
	require.False(t, alternativeReviewTitle(old.Title, "220. 远行记录"))
	candidate := func(v models.Episode) bool {
		if alternativeReviewKey(&old) != alternativeReviewKey(&v) {
			return false
		}
		return alternativeReviewCandidate(prior, &v, v.Link) != nil
	}
	require.True(t, candidate(incoming))
	incoming.PublishedDate = old.PublishedDate.Add(time.Hour)
	require.True(t, candidate(incoming))
	for name, modify := range map[string]func(*models.Episode){
		"later edition":    func(v *models.Episode) { v.PublishedDate = v.PublishedDate.Add(time.Second) },
		"earlier edition":  func(v *models.Episode) { v.PublishedDate = old.PublishedDate.Add(-time.Hour - time.Second) },
		"different number": func(v *models.Episode) { v.Title = "220. 远行记录" },
		"different part":   func(v *models.Episode) { v.Title += "下集" },
		"unrelated prefix": func(v *models.Episode) { v.Title = "重制版 远行记录" },
		"no date":          func(v *models.Episode) { v.PublishedDate = time.Time{} },
		"different title":  func(v *models.Episode) { v.Title = "另一段旅程" },
		"stable link":      func(v *models.Episode) { v.Link = "https://www.xiaoyuzhoufm.com/episode/6a0b0f8f1b7bd50295623a92" },
		"public id":        func(v *models.Episode) { v.GUID = "6a0b0f8f1b7bd50295623a92" },
		"shared footer":    func(v *models.Episode) { v.ShowNotes = strings.Repeat("海", 192) },
		"two excerpts":     func(v *models.Episode) { v.ShowNotes = body[:len(body)*2/3] },
		"different order": func(v *models.Episode) {
			v.ShowNotes = strings.Repeat("路", 64) + strings.Repeat("海", 64) + strings.Repeat("林", 64)
		},
	} {
		item := incoming
		modify(&item)
		require.False(t, candidate(item), name)
	}
}

func TestRecoveredMirrorWithoutDescriptionNeedsExactAudio(t *testing.T) {
	prior := models.Episode{
		GUID: "origin-a", PodcastID: 9, Title: "特刊", Duration: 6072, PublishedDate: time.Now().UTC(),
		MediumURL: "https://cdn.example.org/special.mp3?sig=alternate",
	}
	fresh := prior
	fresh.PublishedDate = fresh.PublishedDate.Add(245 * time.Second)
	fresh.GUID = "main-a"
	const public = "https://www.xiaoyuzhoufm.com/episode/6a0b0f8f1b7bd50295623a92"
	existing := []models.Episode{prior}
	require.True(t, needsMirrorCheck(&fresh, true))
	require.False(t, needsMirrorCheck(&fresh, false))
	require.NotNil(t, recoveredMirrorCandidate(existing, &fresh, public))
	require.Nil(t, recoveredMirrorCandidate(existing, &fresh, ""))
	for name, change := range map[string]func(*models.Episode){
		"changed url signature alone": func(r *models.Episode) { r.MediumURL += "x" },
		"other recording":             func(r *models.Episode) { r.MediumURL = "https://cdn.example.org/distinct.mp3" },
		"other title":                 func(r *models.Episode) { r.Title += "下集" },
		"next release":                func(r *models.Episode) { r.PublishedDate = r.PublishedDate.Add(24 * time.Hour) },
	} {
		candidate := fresh
		change(&candidate)
		require.Nil(t, recoveredMirrorCandidate(existing, &candidate, public), name)
	}
}
