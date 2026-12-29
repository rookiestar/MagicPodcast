package sync

import (
	"context"
	"fmt"
	"magicpodcast/internal/feed"
	"net/url"
	"strings"
	"time"
	"unicode"

	episodelabel "magicpodcast/internal/episode"
	"magicpodcast/internal/models"
	"magicpodcast/internal/utils"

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

// 同一期上下集可以同时发布。主订阅和备选源混用时，旧行未保留 GUID 来源。
// 只有当原链接或 GUID 是平台单集 URL，才用其编号否定跨源同一期匹配。
// 无充分证据区分多个候选时返回歧义，不能让数据库行顺序决定归属。
func numberedEpisodeMatch(candidates []models.Episode, item *gofeed.Item) (match *models.Episode, ambiguous bool) {
	if len(candidates) == 0 {
		return nil, false
	}
	incoming := xiaoyuzhouEpisodeURLID(item.Link, item.GUID)
	for i := range candidates {
		row := &candidates[i]
		id := xiaoyuzhouEpisodeURLID(row.Link, row.GUID)
		if incoming != "" && id == incoming {
			if match != nil {
				return nil, true
			}
			match = row
		}
		if incoming == "" || id == "" {
			if len(candidates) == 1 {
				return row, false
			}
			ambiguous = true
		}
	}
	if match != nil {
		return match, false
	}
	return nil, ambiguous
}

// removeEpisodeFromIndex 维护批内链接及期号索引：行被更新后先移除旧记录。
func removeEpisodeFromIndex(index map[string][]models.Episode, key string, episodeID uint) {
	if key == "" {
		return
	}
	entries := index[key]
	for i, candidate := range entries {
		if candidate.ID == episodeID {
			index[key] = append(entries[:i], entries[i+1:]...)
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
	reuse bool
	// ambiguous 表示链接为多集共用且来条与其中至少一条在标题/发布时间/时长上
	// 一致：无法确认是哪一集，不新增也不覆盖。共用链接但与所有候选都不一致
	// 的条目是另一集，按新单集处理（ambiguous=false）。
	ambiguous bool
	reason    string
	existing  *models.Episode
}

// linkReuseMismatch 返回候选与来条在强证据上的第一处不一致；一致时返回空串。
func linkReuseMismatch(candidate *models.Episode, incoming *models.Episode) string {
	if candidate.PodcastID != incoming.PodcastID {
		return "命中单集归属其他播客"
	}
	if candidate.Title != incoming.Title {
		return "标题不一致"
	}
	if !candidate.PublishedDate.Equal(incoming.PublishedDate) {
		return "发布时间不一致"
	}
	if candidate.Duration != incoming.Duration {
		return "时长不一致"
	}
	return ""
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
		// 复用链接不能作为身份证据。只有来条与某个候选强证据一致时才是
		// 「可能是同一集但无法确认」的歧义；否则它是共用链接的另一集。
		for i := range candidates {
			if linkReuseMismatch(&candidates[i], incoming) == "" {
				return linkReuseVerdict{ambiguous: true,
					reason: fmt.Sprintf("链接命中 %d 条既有单集，疑似复用链接，不自动合并", len(candidates))}
			}
		}
		return linkReuseVerdict{reason: fmt.Sprintf("链接为 %d 条既有单集共用，且与其均不一致，按新单集处理", len(candidates))}
	}
	if mismatch := linkReuseMismatch(&candidates[0], incoming); mismatch != "" {
		return linkReuseVerdict{reason: mismatch}
	}
	return linkReuseVerdict{reuse: true, reason: "稳定链接、标题、发布时间与时长一致，复用原单集", existing: &candidates[0]}
}

// Earlier imports stored the enclosure URL verbatim or, without audio,
// hashed the title alone. A shared show link is handled by safeLinkReuse.
// Only use this key for lookup, never as a new episode identity.
func legacyFallbackGUID(podcastID uint, item *gofeed.Item) string {
	if item.GUID != "" || item.Link != "" || strings.TrimSpace(item.Title) == "" {
		return ""
	}
	if len(item.Enclosures) > 0 && item.Enclosures[0] != nil && item.Enclosures[0].URL != "" {
		return item.Enclosures[0].URL
	}
	return generateHashID(fmt.Sprintf("%d-%s", podcastID, item.Title))
}

func matchesLegacyFallback(previous, incoming *models.Episode) bool {
	// A generic enclosure can be reused for different episodes, too.
	return previous.PodcastID == incoming.PodcastID &&
		previous.Title == incoming.Title &&
		previous.PublishedDate.Equal(incoming.PublishedDate)
}

// Without a source GUID the title and timestamp can collide, even
// within one show. A new signature on the same media path is a refresh;
// a different recording needs review before taking over the existing ID.
func conflictingFallbackAudio(previous, incoming *models.Episode) bool {
	if previous.MediumURL == "" || incoming.MediumURL == "" || previous.MediumURL == incoming.MediumURL {
		return false
	}
	left, err := url.Parse(previous.MediumURL)
	if err != nil {
		return true
	}
	right, err := url.Parse(incoming.MediumURL)
	if err != nil {
		return true
	}
	return !strings.EqualFold(left.Host, right.Host) || left.EscapedPath() != right.EscapedPath()
}

func sourceEpisodeGUID(podcastID uint, item *gofeed.Item) string {
	if item.GUID != "" {
		return item.GUID
	}
	if id := xiaoyuzhouEpisodePathSegment(item.Link); id != "" {
		return publicLinkGUID(podcastID, id)
	}
	return fallbackEpisodeGUID(podcastID, item)
}

func publicLinkGUID(podcastID uint, id string) string {
	return generateHashID(fmt.Sprintf("xyz:%d:%s", podcastID, id))
}

// A later feed may omit a previously verified link. Keep this alias in
// the window index, not in the unique GUID column: two rows may share it.
func episodeLookupKeys(row *models.Episode, verifiedAlternative bool) []string {
	var keys []string
	id := xiaoyuzhouEpisodePathSegment(row.Link)
	if verifiedAlternative && id != "" {
		if key := alternativeReviewKey(row); key != "" {
			keys = append(keys, key)
		}
	}
	if k, ok := episodeIdentityKey(row); ok {
		keys = append(keys, k)
	}
	if id != "" && row.GUID == publicLinkGUID(row.PodcastID, id) {
		keys = append(keys, fallbackEpisodeGUID(row.PodcastID, &gofeed.Item{Title: row.Title, PublishedParsed: &row.PublishedDate}))
	}
	return keys
}

// 备用源的编号和音频可能同时换掉。此键只查待核实候选，绝不据此复用原行。
func alternativeReviewKey(row *models.Episode) string {
	if row.PodcastID == 0 || row.Duration <= 0 || row.PublishedDate.IsZero() || strings.TrimSpace(row.Title) == "" {
		return ""
	}
	return fmt.Sprintf("alternative:%d:%d", row.PodcastID, row.Duration)
}

// 备用平台可能只保留正文标题，原平台在前面附加期号。
// 两边都有不同编号时，不用共同标题或节目片尾把两次发行当成同一集。
func alternativeReviewTitle(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == b {
		return true
	}
	if len(a) < len(b) {
		a, b = b, a
	}
	prefix, ends := strings.CutSuffix(a, b)
	if !ends || episodelabel.FromTitle(b) != "" {
		return false
	}
	n := episodelabel.FromTitle(a)
	return n != "" && strings.TrimLeft(string(alternativeReviewLetters(prefix)), "0") == n
}

// 疑似镜像只计入冲突。它的公开链接、来源编号和用户资料不能自动并入另一集。
func alternativeReviewCandidate(rows []models.Episode, incoming *models.Episode, incomingLink string) *models.Episode {
	if len(rows) == 0 || xiaoyuzhouEpisodeID(incomingLink, incoming.GUID) != "" {
		return nil
	}
	var text []rune
	for i := range rows {
		prior := &rows[i]
		if prior.GUID == incoming.GUID || !alternativeReviewTitle(prior.Title, incoming.Title) {
			continue
		}
		delta := prior.PublishedDate.Sub(incoming.PublishedDate).Abs()
		if delta > alternativeClockTolerance {
			continue
		}
		if text == nil {
			text = alternativeReviewText(incoming.ShowNotes)
		}
		if len(text) < alternativeExcerpt {
			return nil
		}
		original := alternativeReviewText(prior.ShowNotes)
		needed := driftEvidence
		if delta == 0 && strings.TrimSpace(prior.Title) == strings.TrimSpace(incoming.Title) {
			needed = 1
		}
		if alternativeReviewOverlap(text, original, needed) {
			return prior
		}
	}
	return nil
}

const (
	alternativeExcerpt        = 64
	driftEvidence             = 3
	alternativeClockTolerance = time.Hour
)

// 同名、同时、同长也要有正文支持。时间或期号前缀变化时，单段公用说明
// 不足以拦下新集，要求三段互不重叠的不同正文，两个来源中顺序一致。
func alternativeReviewOverlap(text, old []rune, needed int) bool {
	const excerpt = alternativeExcerpt
	if min(len(text), len(old)) < excerpt*needed {
		return false
	}
	source := string(old)
	hits := make(map[string]bool)
	// 限制长简介的取样次数。
	for start := 0; start+excerpt <= len(text); {
		block := string(text[start : start+excerpt])
		at := strings.Index(source, block)
		if at < 0 || hits[block] {
			start += max(1, len(text)/128)
			continue
		}
		hits[block] = true
		if len(hits) == needed {
			return true
		}
		source = source[at+len(block):]
		start += excerpt
	}
	return false
}

func alternativeReviewText(notes string) []rune {
	return alternativeReviewLetters(utils.ShowNotesPlainText(notes))
}

func alternativeReviewLetters(s string) []rune {
	var result []rune
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			result = append(result, unicode.ToLower(r))
		}
	}
	return result
}

// Before public links supplied an identity, a title and timestamp could
// stand for two releases. Reuse a stored key only for its original episode.
func fallbackEpisodeGUID(podcastID uint, item *gofeed.Item) string {
	var published int64
	if item.PublishedParsed != nil {
		published = item.PublishedParsed.UnixNano()
	}
	if published != 0 && strings.TrimSpace(item.Title) != "" {
		return generateHashID(fmt.Sprintf("feed:%d:%d:%s", podcastID, published, strings.TrimSpace(item.Title)))
	}
	if len(item.Enclosures) > 0 && item.Enclosures[0] != nil && item.Enclosures[0].URL != "" {
		return generateHashID(fmt.Sprintf("audio:%d:%s:%s", podcastID, item.Enclosures[0].URL, strings.TrimSpace(item.Title)))
	}
	return generateHashID(fmt.Sprintf("feed:%d:%d:%s:%s", podcastID, published, item.Link, item.Title))
}

// 只以当前节目仍有效的备用订阅快照为佐证，换站、改绑或快照失效后不猜测归属。
// GUID 和音频地址用于核对旧行的来源，不作为两条跨平台录音的合并依据。
type capturedMirror map[string]string

func needsMirrorCheck(row *models.Episode, recovering bool) bool {
	return row.Duration > 0 && (recovering && row.MediumURL != "" || len(row.ShowNotes) >= alternativeExcerpt*driftEvidence)
}

func (s *Service) priorMirror(ctx context.Context, podcast *models.Podcast) capturedMirror {
	binding := alternativeIdentity{itunesID: parseITunesID(podcast.ITunesID), podcastGUID: normalizeIdentity(podcast.PodcastGUID)}
	if binding.itunesID == 0 && binding.podcastGUID == "" {
		return nil
	}
	current, ok := s.readMatchingAlternative(ctx, podcast, binding)
	if !ok || current.Status != models.AlternativeCacheVerified ||
		(current.Verification != feed.IdentityVerificationVerifiedMetadata && current.Verification != feed.IdentityVerificationVerifiedEpisode) {
		return nil
	}
	if ctx.Err() != nil || feed.CanonicalizeURL(current.AlternativeFeedURL) == feed.CanonicalizeURL(podcast.FeedURL) {
		return nil
	}
	prior := s.feedFetcher.CapturedAlternative(current.AlternativeFeedURL)
	if prior == nil {
		return nil
	}
	audio := make(capturedMirror)
	for _, item := range prior.Items {
		if item == nil || item.GUID == "" || xiaoyuzhouEpisodeID(item.Link, item.GUID) != "" {
			continue
		}
		if _, repeat := audio[item.GUID]; repeat {
			audio[item.GUID] = ""
			continue
		}
		audio[item.GUID] = ""
		if len(item.Enclosures) > 0 && item.Enclosures[0] != nil {
			audio[item.GUID] = item.Enclosures[0].URL
		}
	}
	return audio
}

func (a capturedMirror) matches(ep *models.Episode) bool {
	return ep.MediumURL != "" && a[ep.GUID] == ep.MediumURL && xiaoyuzhouEpisodeID(ep.Link, ep.GUID) == ""
}

// 主源恢复后只把曾在备用源出现且仍有相同媒体的旧行标为待核；
// 两条都带明确公开单集链接时，仍各自独立。
func recoveredMirrorCandidate(rows []models.Episode, incoming *models.Episode, link string) *models.Episode {
	if len(rows) == 0 || xiaoyuzhouEpisodeID(link, incoming.GUID) == "" {
		return nil
	}
	for i := range rows {
		// 备用源可能没有简介。仅在主源也给出相同的完整音频地址、原题、
		// 正时长和相近时间时登记，下载签名、路径片段或时长单独都不能推断。
		prior := &rows[i]
		if prior.MediumURL != "" && prior.MediumURL == incoming.MediumURL && strings.TrimSpace(prior.Title) != "" &&
			prior.Title == incoming.Title && prior.PublishedDate.Sub(incoming.PublishedDate).Abs() <= alternativeClockTolerance {
			return prior
		}
		if alternativeReviewCandidate([]models.Episode{*incoming}, prior, prior.Link) != nil {
			return &rows[i]
		}
	}
	return nil
}
