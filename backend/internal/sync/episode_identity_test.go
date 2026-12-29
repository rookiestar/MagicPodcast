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
		"different day":      func(v *models.Episode) { v.PublishedDate = v.PublishedDate.Add(24 * time.Hour) },
		"missing date":       func(v *models.Episode) { v.PublishedDate = time.Time{} },
		"missing duration":   func(v *models.Episode) { v.Duration = 0 },
		"different duration": func(v *models.Episode) { v.Duration++ },
		"different title":    func(v *models.Episode) { v.Title += "下篇" },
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
