package sync

import (
	"fmt"

	episodelabel "magicpodcast/internal/episode"
	"magicpodcast/internal/models"

	"github.com/mmcdole/gofeed"
)

// episodeIdentityKey is intentionally stricter than title matching. A valid
// cross-feed identity requires both a recognizable episode number and the
// exact publication instant. It is independent of the source-specific GUID.
func episodeIdentityKey(episode *models.Episode) (string, bool) {
	if episode == nil || episode.PodcastID == 0 || episode.PublishedDate.IsZero() {
		return "", false
	}
	episodeNo := episodelabel.FromTitle(episode.Title)
	if episodeNo == "" {
		episodeNo = episodelabel.Normalize("", episode.EpisodeNo)
	}
	if episodeNo == "" {
		return "", false
	}
	return fmt.Sprintf("%d:%s:%d", episode.PodcastID, episodeNo, episode.PublishedDate.UTC().UnixNano()), true
}

// removeEpisodeFromLinkIndex 维护批内链接索引：行被更新/换链接后保持索引准确。
func removeEpisodeFromLinkIndex(existingByLink map[string][]models.Episode, link string, episodeID uint) {
	if link == "" {
		return
	}
	entries := existingByLink[link]
	for i, candidate := range entries {
		if candidate.ID == episodeID {
			existingByLink[link] = append(entries[:i], entries[i+1:]...)
			break
		}
	}
}

func episodeNoFromItem(item *gofeed.Item) string {
	if item == nil {
		return ""
	}
	return episodelabel.FromTitle(item.Title)
}

func episodeNoFromTitle(title string) string {
	return episodelabel.FromTitle(title)
}

// linkReuseVerdict 是稳定链接复用核对（#600 T2）的结论。
type linkReuseVerdict struct {
	reuse    bool
	reason   string
	existing *models.Episode
}

// safeLinkReuse 判定「无期数、guid 与音频地址同时变化」的条目能否复用既有单集。
// 只有在同节目内命中唯一活跃行，且稳定单集链接、标题、发布时间、时长逐项一致、
// 归属无冲突时才允许复用；任何含糊（复用链接多候选、通用节目页、字段不一致）
// 都不复用，交回常规新增路径，保证不误合并、不覆盖。
func safeLinkReuse(podcast *models.Podcast, incoming *models.Episode, incomingLink string, existingByLink map[string][]models.Episode) linkReuseVerdict {
	if incoming == nil || podcast == nil || incomingLink == "" {
		return linkReuseVerdict{reason: "缺少可核对的稳定链接"}
	}
	// 通用节目页/频道地址不是单集身份，不参与复用。
	if incomingLink == podcast.Link || incomingLink == podcast.FeedURL {
		return linkReuseVerdict{reason: "链接是通用节目页或订阅地址"}
	}
	candidates := existingByLink[incomingLink]
	if len(candidates) == 0 {
		return linkReuseVerdict{reason: "无既有单集命中该链接"}
	}
	if len(candidates) > 1 {
		return linkReuseVerdict{reason: fmt.Sprintf("链接命中 %d 条既有单集，疑似复用链接，不自动合并", len(candidates))}
	}
	candidate := candidates[0]
	if candidate.PodcastID != incoming.PodcastID {
		return linkReuseVerdict{reason: "命中单集归属其他播客"}
	}
	if candidate.Title != incoming.Title {
		return linkReuseVerdict{reason: "标题不一致"}
	}
	if !candidate.PublishedDate.Equal(incoming.PublishedDate) {
		return linkReuseVerdict{reason: "发布时间不一致"}
	}
	if candidate.Duration != incoming.Duration {
		return linkReuseVerdict{reason: "时长不一致"}
	}
	return linkReuseVerdict{reuse: true, reason: "稳定链接、标题、发布时间与时长一致，复用原单集", existing: &candidates[0]}
}
