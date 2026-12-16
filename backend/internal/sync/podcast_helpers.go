package sync

import (
	"fmt"
	"magicpodcast/internal/cache"
	"strconv"
	"strings"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
	"magicpodcast/internal/opml"
	"magicpodcast/internal/podcastindex"

	"github.com/mmcdole/gofeed"
	"gorm.io/gorm"
)

// saveImportPodcast 保存或更新导入的播客，返回本次是否产生资料变化。
// resolved 是写入前核对的身份：精确 URL 命中走更新；清单收录/已删除记录
// 在用户确认后复用本地 ID 并（需要时）绑定订阅地址；无候选才新建。更新
// 走字段白名单，避免覆盖 CustomCoverURL、备注、评分等用户字段（#401）。
func (s *Service) saveImportPodcast(podcast *models.Podcast, resolved resolvedPodcastIdentity, recordCreated ...func(*gorm.DB, uint) error) (bool, error) {
	var existing *models.Podcast

	switch resolved.kind {
	case identityByFeedURL, identityByXyzID, identityDeleted:
		if resolved.podcast != nil {
			existing = resolved.podcast
		}
	}

	if existing == nil {
		// 新播客，检查xyz_id是否为空
		if podcast.XYZID == "" {
			// 如果xyz_id为空，生成一个临时的唯一ID
			podcast.XYZID = "temp_" + feedURLToID(podcast.FeedURL)
		}
		podcast.AddedDate = time.Now()
		pending := isImportStub(podcast)
		err := s.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(podcast).Error; err != nil {
				return err
			}
			if pending {
				if err := tx.Model(podcast).Update("feed_url_valid", false).Error; err != nil {
					return err
				}
			}
			for _, record := range recordCreated {
				if record != nil {
					if err := record(tx, podcast.ID); err != nil {
						return err
					}
				}
			}
			// #604 T6：订阅保存与历史补录意图原子登记——同一事务内写入
			// 导入触发的历史同步任务，网络抓取随后异步执行。stub（源暂不可
			// 访问）同样登记，来源恢复后由任务重试继续。
			if _, err := EnsureHistoryTasks(tx, []uint{podcast.ID},
				models.HistorySyncTriggerImport, false); err != nil {
				return err
			}
			return nil
		})
		if err == nil {
			cache.InvalidatePodcastDetail(podcast.ID)
			if s.feedReviewsEnabled {
				s.ensureFeedReview(podcast.ID)
			}
		}
		return err == nil, err
	}

	pending := isImportStub(podcast)
	podcast.ID = existing.ID
	podcast.XYZID = existing.XYZID
	podcast.Notes = existing.Notes
	podcast.MyRate = existing.MyRate
	podcast.CreatedAt = existing.CreatedAt
	podcast.AddedDate = existing.AddedDate
	podcast.CustomCoverURL = existing.CustomCoverURL
	// Missing source fields do not erase known metadata or personal preferences.
	if podcast.Title == "" {
		podcast.Title = existing.Title
	}
	if podcast.Description == "" {
		podcast.Description = existing.Description
	}
	if podcast.Author == "" {
		podcast.Author = existing.Author
	}
	if podcast.CoverURL == "" {
		podcast.CoverURL = existing.CoverURL
	}
	if podcast.Link == "" {
		podcast.Link = existing.Link
	}
	if podcast.ITunesID == "" {
		podcast.ITunesID = existing.ITunesID
	}
	if podcast.PodcastGUID == "" {
		podcast.PodcastGUID = existing.PodcastGUID
	}
	podcast.Priority = existing.Priority
	podcast.UpdateFrequency = existing.UpdateFrequency

	feedChanged := feed.CanonicalizeURL(existing.FeedURL) != feed.CanonicalizeURL(podcast.FeedURL)
	identityChanged := parseITunesID(existing.ITunesID) != parseITunesID(podcast.ITunesID) ||
		normalizeIdentity(existing.PodcastGUID) != normalizeIdentity(podcast.PodcastGUID)

	// 已删除记录的显式恢复：不静默——只有调用方传入了确认后的 identityDeleted
	// 才会走到这里；恢复本身算一次变化。
	restore := resolved.kind == identityDeleted && existing.DeletedAt.Valid

	// 订阅地址与已解析记录不一致：只有在用户确认的身份绑定/换址合并路径
	// 才可能发生（预览与确认都基于该地址），确认后允许更新 feed_url。
	bindChanged := feedChanged

	if pending {
		// Re-import confirms the subscription; keep all previously fetched content
		// while recording that this attempt still needs a successful RSS fetch.
		updates := map[string]interface{}{
			"is_subscribed":  true,
			"feed_url_valid": false,
		}
		if bindChanged {
			updates["feed_url"] = podcast.FeedURL
		}
		if restore {
			updates["deleted_at"] = nil
		}
		converted := !existing.IsSubscribed // 非订阅 → 订阅：转为完整订阅（#604）
		changed := !existing.IsSubscribed || existing.FeedURLValid || bindChanged || restore
		err := s.db.Unscoped().Model(&models.Podcast{}).Where("id = ?", existing.ID).Updates(updates).Error
		if err == nil {
			cache.InvalidatePodcastDetail(existing.ID)
			if bindChanged {
				s.InvalidateAlternativeCache(existing.ID)
			}
			if s.feedReviewsEnabled {
				s.ensureFeedReview(existing.ID)
			}
			if converted {
				// 仅收录单集/未订阅节目经导入确认转为完整订阅：登记补录意图。
				if _, regErr := EnsureHistoryTasks(s.db, []uint{existing.ID},
					models.HistorySyncTriggerImport, false); regErr != nil {
					logger.Warnf("导入转换节目登记补录意图失败: %d %v", existing.ID, regErr)
				} else {
					NotifyHistoryTasksEnqueued([]uint{existing.ID})
				}
			}
		}
		return changed, err
	}

	changed := podcastImportHasChanges(existing, podcast) || identityChanged || bindChanged || restore
	updates := podcastImportUpdates(podcast)
	if restore {
		updates["deleted_at"] = nil
	}
	if bindChanged {
		updates["feed_url"] = podcast.FeedURL
	}
	if err := s.db.Unscoped().Model(&models.Podcast{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
		return changed, err
	}
	if feedChanged || identityChanged {
		s.InvalidateAlternativeCache(podcast.ID)
	}
	// 写入成功后定向失效该节目的详情/列表缓存：前端在刷新结果可用前
	// 仍可继续使用有效旧内容，但不做全局清缓存（#398 R9）。
	cache.InvalidatePodcastDetail(podcast.ID)
	if s.feedReviewsEnabled {
		s.ensureFeedReview(podcast.ID)
	}
	// #604 T6：既有非订阅（含仅收录单集）节目经导入转为完整订阅——
	// 登记补录意图；已是订阅的资料刷新不触发（旧订阅重导不暗中回填）。
	if !existing.IsSubscribed {
		if _, regErr := EnsureHistoryTasks(s.db, []uint{existing.ID},
			models.HistorySyncTriggerImport, false); regErr != nil {
			logger.Warnf("导入转换节目登记补录意图失败: %d %v", existing.ID, regErr)
		} else {
			NotifyHistoryTasksEnqueued([]uint{existing.ID})
		}
	}
	return changed, nil
}

// podcastImportHasChanges 比较白名单字段，判断导入是否真的带来资料变化。
// 用于区分「更新」与「未变化」，不从写入动作推断。
func podcastImportHasChanges(existing *models.Podcast, incoming *models.Podcast) bool {
	return existing.Title != incoming.Title ||
		existing.Description != incoming.Description ||
		existing.Author != incoming.Author ||
		existing.CoverURL != incoming.CoverURL ||
		existing.Link != incoming.Link ||
		existing.NewestEnclosureURL != incoming.NewestEnclosureURL ||
		existing.NewestEnclosureDuration != incoming.NewestEnclosureDuration ||
		existing.EpisodeCount != incoming.EpisodeCount ||
		!existing.NewestEpisodeDate.Equal(incoming.NewestEpisodeDate) ||
		existing.DataSource != incoming.DataSource ||
		existing.IsSubscribed != incoming.IsSubscribed ||
		existing.FeedURLValid != incoming.FeedURLValid ||
		existing.FetchErrorCount != incoming.FetchErrorCount ||
		existing.PopularityScore != incoming.PopularityScore ||
		existing.Priority != incoming.Priority ||
		existing.UpdateFrequency != incoming.UpdateFrequency ||
		parseITunesID(existing.ITunesID) != parseITunesID(incoming.ITunesID) ||
		normalizeIdentity(existing.PodcastGUID) != normalizeIdentity(incoming.PodcastGUID) ||
		!sameTimePtr(existing.LastUpdate, incoming.LastUpdate) ||
		!sameTimePtr(existing.OldestEpisodeDate, incoming.OldestEpisodeDate)
}

func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func isImportStub(podcast *models.Podcast) bool {
	return podcast != nil && !podcast.FeedURLValid && podcast.EpisodeCount == 0 && podcast.CoverURL == ""
}

func podcastImportUpdates(incoming *models.Podcast) map[string]interface{} {
	updates := map[string]interface{}{
		"title":                     incoming.Title,
		"description":               incoming.Description,
		"author":                    incoming.Author,
		"cover_url":                 incoming.CoverURL,
		"link":                      incoming.Link,
		"newest_enclosure_url":      incoming.NewestEnclosureURL,
		"newest_enclosure_duration": incoming.NewestEnclosureDuration,
		"episode_count":             incoming.EpisodeCount,
		"newest_episode_date":       incoming.NewestEpisodeDate,
		"data_source":               incoming.DataSource,
		"is_subscribed":             incoming.IsSubscribed,
		"feed_url_valid":            incoming.FeedURLValid,
		"fetch_error_count":         incoming.FetchErrorCount,
		"popularity_score":          incoming.PopularityScore,
		"priority":                  incoming.Priority,
		"update_frequency":          incoming.UpdateFrequency,
	}
	if incoming.ITunesID != "" {
		updates["i_tunes_id"] = incoming.ITunesID
	}
	if incoming.PodcastGUID != "" {
		updates["podcast_guid"] = incoming.PodcastGUID
	}
	if incoming.LastFetchedAt != nil {
		updates["last_fetched_at"] = incoming.LastFetchedAt
	}
	if incoming.LastUpdate != nil {
		updates["last_update"] = incoming.LastUpdate
	}
	if incoming.OldestEpisodeDate != nil {
		updates["oldest_episode_date"] = incoming.OldestEpisodeDate
	}
	return updates
}

// feedURLToID 从feed URL生成唯一ID
func feedURLToID(feedURL string) string {
	// 使用简单的hash算法生成唯一ID
	hash := 5381
	for _, c := range feedURL {
		hash = ((hash << 5) + hash) + int(c)
	}
	return fmt.Sprintf("opml_%d", hash)
}

// saveEpisode 保存单集
func (s *Service) saveEpisode(podcast *models.Podcast, item *gofeed.Item) error {
	// 检查是否已存在（通过GUID）
	if item.GUID != "" {
		var count int64
		s.db.Model(&models.Episode{}).Where("guid = ?", item.GUID).Count(&count)
		if count > 0 {
			return nil // 已存在，跳过
		}
	}

	episode := &models.Episode{
		PodcastID: podcast.ID,
		Title:     item.Title,
		EpisodeNo: episodeNoFromItem(item),
		ShowNotes: item.Description,
		GUID:      item.GUID,
	}

	// 获取音频URL（从enclosures数组）
	if len(item.Enclosures) > 0 {
		episode.MediumURL = item.Enclosures[0].URL
	}

	if item.PublishedParsed != nil {
		episode.PublishedDate = *item.PublishedParsed
	}

	now := time.Now()
	episode.FetchedAt = &now

	return s.db.Create(episode).Error
}

// createEnhancedPodcastFromOPML 从 PodcastIndex 和 OPML 创建播客
// 策略：只保留 OPML 的核心字段（title, description, feed_url）
//
//	所有其他元数据从 PodcastIndex 获取
func (s *Service) createEnhancedPodcastFromOPML(
	piInfo *podcastindex.PodcastInfo,
	outline *opml.Outline,
) *models.Podcast {
	podcast := &models.Podcast{}

	// === 从 OPML 保留（仅核心字段） ===
	podcast.Title = outline.GetTitle()
	podcast.FeedURL = outline.XMLURL

	// description：保留 OPML 的（来自 text），如果为空则用 PodcastIndex 的
	if outline.GetDescription() != "" {
		podcast.Description = outline.GetDescription()
	} else {
		podcast.Description = piInfo.Description
	}

	// === 从 PodcastIndex 获取（所有其他字段） ===
	// link（即使 OPML 有 htmlUrl，也用 PodcastIndex 的）
	podcast.Link = piInfo.WebsiteURL

	// author
	podcast.Author = piInfo.Author

	// cover_url
	podcast.CoverURL = piInfo.CoverURL

	// iTunes ID
	if piInfo.ITunesID > 0 {
		podcast.ITunesID = fmt.Sprintf("%d", piInfo.ITunesID)
	}

	// PodcastIndex 特有字段
	podcast.NewestEnclosureURL = piInfo.NewestEnclosureURL
	podcast.NewestEnclosureDuration = piInfo.NewestEnclosureDuration
	podcast.EpisodeCount = piInfo.EpisodeCount

	// 时间戳字段
	if piInfo.NewestItemPubdate > 0 {
		t := time.Unix(piInfo.NewestItemPubdate, 0)
		podcast.NewestEpisodeDate = t
	}

	if piInfo.LastUpdate > 0 {
		t := time.Unix(piInfo.LastUpdate, 0)
		podcast.LastUpdate = &t
	}

	if piInfo.OldestItemPubdate > 0 {
		t := time.Unix(piInfo.OldestItemPubdate, 0)
		podcast.OldestEpisodeDate = &t
	}

	// 评分字段
	if piInfo.PopularityScore > 0 {
		podcast.PopularityScore = piInfo.PopularityScore
	}

	if piInfo.Priority >= -1 {
		podcast.Priority = piInfo.Priority
	}

	if piInfo.UpdateFrequency >= 0 {
		podcast.UpdateFrequency = piInfo.UpdateFrequency
	}

	// 元数据
	podcast.DataSource = "podcastindex"
	podcast.IsSubscribed = true
	podcast.FeedURLValid = true

	return podcast
}

// convertPodcastIndexToModel 将PodcastIndex信息转换为模型
func (s *Service) convertPodcastIndexToModel(info *podcastindex.PodcastInfo) *models.Podcast {
	podcast := &models.Podcast{
		Title:              info.Title,
		Author:             info.Author,
		Description:        info.Description,
		CoverURL:           info.CoverURL,
		FeedURL:            info.FeedURL,
		ITunesID:           fmt.Sprintf("%d", info.ITunesID),
		Link:               info.WebsiteURL,         // 🆕 播客网站链接
		NewestEnclosureURL: info.NewestEnclosureURL, // 🆕 最新单集音频URL
		EpisodeCount:       info.EpisodeCount,       // 🆕 单集总数
		IsSubscribed:       true,
		DataSource:         "podcastindex",
	}

	// 🆕 处理时间戳字段
	if info.NewestItemPubdate > 0 {
		t := time.Unix(info.NewestItemPubdate, 0)
		podcast.NewestEpisodeDate = t
	}

	if info.LastUpdate > 0 {
		t := time.Unix(info.LastUpdate, 0)
		podcast.LastUpdate = &t
	}

	if info.OldestItemPubdate > 0 {
		t := time.Unix(info.OldestItemPubdate, 0)
		podcast.OldestEpisodeDate = &t
	}

	// 🆕 处理评分字段
	if info.PopularityScore > 0 {
		podcast.PopularityScore = info.PopularityScore
	}

	// 🆕 处理优先级（允许 -1 表示暂停）
	if info.Priority >= -1 {
		podcast.Priority = info.Priority
	}

	// 🆕 处理更新频率
	if info.UpdateFrequency >= 0 {
		podcast.UpdateFrequency = info.UpdateFrequency
	}

	// 🆕 处理最新单集时长
	if info.NewestEnclosureDuration > 0 {
		podcast.NewestEnclosureDuration = info.NewestEnclosureDuration
	}

	return podcast
}

// convertGofeedToModel 将gofeed转换为模型
func (s *Service) convertGofeedToModel(feed *gofeed.Feed, dataSource string, feedURL string) *models.Podcast {
	podcast := &models.Podcast{
		Title:        feed.Title,
		Description:  feed.Description,
		Link:         feed.Link,
		FeedURL:      feedURL, // 使用传入的feedURL
		ITunesID:     extractITunesID(feed),
		PodcastGUID:  extractPodcastGUID(feed),
		IsSubscribed: true,
		DataSource:   dataSource,
	}

	if feed.Author != nil {
		podcast.Author = feed.Author.Name
	}

	if feed.Image != nil {
		podcast.CoverURL = feed.Image.URL
	}

	if feed.ITunesExt != nil {
		if feed.ITunesExt.Author != "" {
			podcast.Author = feed.ITunesExt.Author
		}
		if feed.ITunesExt.Image != "" {
			podcast.CoverURL = feed.ITunesExt.Image
		}
	}

	// 提取单集统计信息和最新单集数据
	if len(feed.Items) > 0 {
		podcast.EpisodeCount = len(feed.Items)

		// 查找最新单集（按发布时间排序；不使用 RSS 更新时间或抓取时间）
		var newestItem *gofeed.Item
		var newestTime time.Time

		for i, item := range feed.Items {
			var itemTime time.Time
			if item.PublishedParsed != nil {
				itemTime = *item.PublishedParsed
			} else if item.UpdatedParsed != nil {
				// 少数 feed 缺少发布时间时保留可用的时间兜底，但正常排序
				// 永远以发布时间为准。
				itemTime = *item.UpdatedParsed
			}

			if newestItem == nil || (i == 0 && newestTime.IsZero()) || itemTime.After(newestTime) {
				newestTime = itemTime
				newestItem = item
			}
		}

		// 设置最新单集信息
		if newestItem != nil {
			if !newestTime.IsZero() {
				podcast.NewestEpisodeDate = newestTime
			}

			// 获取最新单集的音频URL
			if len(newestItem.Enclosures) > 0 {
				podcast.NewestEnclosureURL = newestItem.Enclosures[0].URL
			}

			// 尝试从iTunes扩展获取时长（格式为HH:MM:SS或MM:SS或秒数）
			if newestItem.ITunesExt != nil && newestItem.ITunesExt.Duration != "" {
				podcast.NewestEnclosureDuration = parseITunesDuration(newestItem.ITunesExt.Duration)
			}
		}
	}

	return podcast
}

// extractPodcastGUID reads the standard Podcast Namespace GUID when the RSS
// publisher provides it. gofeed keeps less common namespace fields in the
// generic extension map, so this helper also tolerates common capitalization
// variants without treating a title or URL as an identity.
func extractPodcastGUID(parsedFeed *gofeed.Feed) string {
	if parsedFeed == nil {
		return ""
	}
	for namespace, fields := range parsedFeed.Extensions {
		if !strings.EqualFold(namespace, "podcast") {
			continue
		}
		for field, values := range fields {
			if !strings.EqualFold(field, "guid") && !strings.EqualFold(field, "podcastGuid") {
				continue
			}
			if len(values) > 0 {
				return strings.TrimSpace(values[0].Value)
			}
		}
	}
	return ""
}

func extractITunesID(parsedFeed *gofeed.Feed) string {
	if parsedFeed == nil {
		return ""
	}
	for namespace, fields := range parsedFeed.Extensions {
		if !strings.EqualFold(namespace, "itunes") {
			continue
		}
		for field, values := range fields {
			if !strings.EqualFold(field, "id") || len(values) == 0 {
				continue
			}
			value := strings.TrimSpace(values[0].Value)
			if parseITunesID(value) > 0 {
				return strconv.Itoa(parseITunesID(value))
			}
		}
	}
	return ""
}

// parseITunesDuration 解析iTunes时长格式为秒数
// 支持格式：HH:MM:SS, MM:SS, 或纯数字秒数
func parseITunesDuration(duration string) int {
	if duration == "" {
		return 0
	}

	// 尝试按冒号分割
	parts := strings.Split(duration, ":")
	seconds := 0

	switch len(parts) {
	case 3: // HH:MM:SS
		if h, err := strconv.Atoi(parts[0]); err == nil {
			seconds += h * 3600
		}
		if m, err := strconv.Atoi(parts[1]); err == nil {
			seconds += m * 60
		}
		if s, err := strconv.Atoi(parts[2]); err == nil {
			seconds += s
		}
	case 2: // MM:SS
		if m, err := strconv.Atoi(parts[0]); err == nil {
			seconds += m * 60
		}
		if s, err := strconv.Atoi(parts[1]); err == nil {
			seconds += s
		}
	case 1: // 纯数字秒数
		if s, err := strconv.Atoi(parts[0]); err == nil {
			seconds = s
		}
	}

	return seconds
}

// convertGofeedItemToEpisode 将gofeed.Item转换为Episode模型
// Link 不在这里取值：原节目链接由同步写入路径统一调用
// originallink.Resolve 决定，避免不同步模式各自直取 RSS 字段。
func (s *Service) convertGofeedItemToEpisode(podcast *models.Podcast, item *gofeed.Item) *models.Episode {
	episode := &models.Episode{
		PodcastID: podcast.ID,
		Title:     item.Title,
		EpisodeNo: episodeNoFromItem(item),
		ShowNotes: item.Description,
		Content:   item.Content,
	}

	// 设置GUID：优先使用RSS GUID，其次Link，最后EnclosureURL或Hash
	// GUID用于唯一标识和去重
	if item.GUID != "" {
		episode.GUID = item.GUID
	} else if item.Link != "" {
		episode.GUID = item.Link
	} else if len(item.Enclosures) > 0 && item.Enclosures[0].URL != "" {
		episode.GUID = item.Enclosures[0].URL
	} else {
		// 极少数情况：都没有，使用hash生成唯一ID
		episode.GUID = generateHashID(fmt.Sprintf("%d-%s", podcast.ID, item.Title))
	}

	// 音频信息
	if len(item.Enclosures) > 0 {
		episode.MediumURL = item.Enclosures[0].URL
		episode.EnclosureType = item.Enclosures[0].Type
		if item.Enclosures[0].Length != "" {
			if length, err := strconv.ParseInt(item.Enclosures[0].Length, 10, 64); err == nil {
				episode.EnclosureLength = length
			}
		}
	}

	// 时间信息
	if item.PublishedParsed != nil {
		episode.PublishedDate = *item.PublishedParsed
	}
	if item.UpdatedParsed != nil {
		episode.UpdatedDate = item.UpdatedParsed
	}

	// iTunes扩展 - 解析时长
	if item.ITunesExt != nil && item.ITunesExt.Duration != "" {
		episode.Duration = parseITunesDuration(item.ITunesExt.Duration)
	}

	// 图片
	if item.Image != nil {
		episode.ImageURL = item.Image.URL
	}

	now := time.Now()
	episode.FetchedAt = &now

	return episode
}

// generateHashID 生成基于字符串的hash ID（用于GUID的兜底方案）
func generateHashID(input string) string {
	hash := 5381
	for _, c := range input {
		hash = ((hash << 5) + hash) + int(c)
	}
	return fmt.Sprintf("ep_%d", hash)
}
