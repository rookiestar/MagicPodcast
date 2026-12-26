package services

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/config"
	"magicpodcast/internal/database"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

// SearchService 搜索服务
type SearchService struct {
	db      *gorm.DB
	config  config.SearchConfig
	indexes map[string]*searchIndexHealth
	timings *searchTimings
}

// NewSearchService 创建搜索服务
func NewSearchService() *SearchService {
	return NewConfiguredSearchService(database.GetDB())
}

func NewConfiguredSearchService(db *gorm.DB) *SearchService {
	searchConfig := defaultSearchConfig()
	if cfg := config.Get(); cfg != nil {
		searchConfig = cfg.Search
		defaults := defaultSearchConfig()
		// Profile configurations may only specify pagination. Missing scoring
		// sections must not silently disable exact-title and body matches.
		if searchConfig.Weights == (config.SearchWeights{}) {
			searchConfig.Weights = defaults.Weights
		}
		if searchConfig.MatchMultipliers == (config.SearchMatchMultipliers{}) {
			searchConfig.MatchMultipliers = defaults.MatchMultipliers
		}
	}

	return NewSearchServiceWithDB(db, searchConfig)
}

func NewSearchServiceWithDB(db *gorm.DB, searchConfig config.SearchConfig) *SearchService {
	service := &SearchService{
		db:      db,
		config:  searchConfig,
		indexes: map[string]*searchIndexHealth{},
	}
	for index := range indexSources {
		service.indexes[index] = &searchIndexHealth{reason: "pending verification"}
		service.checkIndex(index)
	}
	return service
}

func defaultSearchConfig() config.SearchConfig {
	return config.SearchConfig{
		Weights: config.SearchWeights{
			PodcastTitle:   1.0,
			EpisodeTitle:   1.0,
			Author:         0.8,
			PodcastDesc:    0.7,
			EpisodeContent: 0.7,
		},
		MatchMultipliers: config.SearchMatchMultipliers{
			Exact:      1.5,
			Prefix:     1.2,
			Contains:   1.0,
			Occurrence: 0.1,
		},
		DefaultPageSize: 20,
		MaxPageSize:     100,
	}
}

// SearchRequest 搜索请求
type SearchRequest struct {
	Query           string `json:"query" binding:"required"` // 搜索关键词
	Type            string `json:"type"`                     // 搜索类型：all/podcasts/episodes
	TagIDs          []uint `json:"tag_ids"`                  // 标签筛选
	Page            int    `json:"page"`                     // 播客页码
	PageSize        int    `json:"page_size"`                // 播客每页数量
	EpisodePage     int    `json:"episode_page"`             // 单集页码
	EpisodePageSize int    `json:"episode_page_size"`        // 单集每页数量
	SkipTotals      bool   `json:"skip_totals"`              // 跳过精确总数统计
}

// SearchResponse 搜索响应
type SearchResponse struct {
	Podcasts   []models.PodcastSearchResult `json:"podcasts"`
	Episodes   []models.EpisodeSearchResult `json:"episodes"`
	Pagination models.SearchPagination      `json:"pagination"`
}

// Search 执行搜索
func (s *SearchService) search(req SearchRequest) (*SearchResponse, error) {
	var (
		podcasts []models.PodcastSearchResult
		episodes []models.EpisodeSearchResult
		podTotal int64
		epiTotal int64
		err      error
	)

	if req.Type == "all" {
		var (
			wg     sync.WaitGroup
			podErr error
			epiErr error
		)

		wg.Add(2)
		go func() {
			defer wg.Done()
			podcasts, podTotal, podErr = s.searchPodcasts(req)
		}()
		go func() {
			defer wg.Done()
			episodes, epiTotal, epiErr = s.searchEpisodes(req)
		}()
		wg.Wait()

		if podErr != nil {
			return nil, fmt.Errorf("search podcasts failed: %w", podErr)
		}
		if epiErr != nil {
			return nil, fmt.Errorf("search episodes failed: %w", epiErr)
		}

		return buildSearchResponse(podcasts, episodes, podTotal, epiTotal, req), nil
	}

	// 搜索播客
	if req.Type == "podcasts" {
		podcasts, podTotal, err = s.searchPodcasts(req)
		if err != nil {
			return nil, fmt.Errorf("search podcasts failed: %w", err)
		}
	}

	// 搜索单集
	if req.Type == "episodes" {
		episodes, epiTotal, err = s.searchEpisodes(req)
		if err != nil {
			return nil, fmt.Errorf("search episodes failed: %w", err)
		}
	}

	return buildSearchResponse(podcasts, episodes, podTotal, epiTotal, req), nil
}

func buildSearchResponse(
	podcasts []models.PodcastSearchResult,
	episodes []models.EpisodeSearchResult,
	podTotal int64,
	epiTotal int64,
	req SearchRequest,
) *SearchResponse {
	return &SearchResponse{
		Podcasts: podcasts,
		Episodes: episodes,
		Pagination: models.SearchPagination{
			Podcasts: buildPaginationInfo(podTotal, req.Page, req.PageSize),
			Episodes: buildPaginationInfo(epiTotal, req.EpisodePage, req.EpisodePageSize),
		},
	}
}

type podcastWithScore struct {
	Podcast        models.Podcast
	RelevanceScore float64
}

type episodeResult struct {
	models.Episode
	PodcastTitle    string
	PodcastCoverURL string
}

type episodeWithScore struct {
	Episode        episodeResult
	RelevanceScore float64
}

// searchPodcasts 搜索播客
func (s *SearchService) searchPodcasts(req SearchRequest) ([]models.PodcastSearchResult, int64, error) {
	ctx := s.db.Statement.Context
	phases := &s.timings.podcasts
	keyword := req.Query
	useFTS := s.canUseFTS(podcastSearchFTSTable, keyword)
	candidateLimit := buildSearchCandidateLimit(req.Page, req.PageSize)

	query := buildPodcastQuery(s.db, keyword, req.TagIDs)
	if useFTS {
		query = buildPodcastFTSQuery(s.db, keyword, req.TagIDs)
	}
	var total int64
	if !req.SkipTotals {
		started := time.Now()
		err := query.Session(&gorm.Session{}).Count(&total).Error
		phases.count = time.Since(started)
		if err != nil {
			return nil, 0, err
		}
	}
	optimizedQuery := buildPodcastOptimizedQuery(s.db, keyword, req.TagIDs, candidateLimit)
	if useFTS {
		optimizedQuery = buildPodcastFTSOptimizedQuery(s.db, keyword, req.TagIDs, candidateLimit)
	} else if tokenQuery(keyword) {
		optimizedQuery = query.Order("podcasts.id DESC").Limit(candidateLimit)
	}

	allPodcasts, err := readSearchCandidates(
		optimizedQuery, s.db.Model(&models.Podcast{}).
			Select("podcasts.id, podcasts.title, podcasts.author, podcasts.description, podcasts.cover_url, podcasts.custom_cover_url, podcasts.episode_count, podcasts.newest_episode_date"),
		"podcasts.id", func(row models.Podcast) uint { return row.ID }, phases,
	)
	started := time.Now()
	if err != nil {
		return nil, 0, err
	}

	started = time.Now()
	// 计算相关性得分
	results := make([]podcastWithScore, len(allPodcasts))
	for i, p := range allPodcasts {
		if err := ctx.Err(); err != nil {
			phases.scoring = time.Since(started)
			return nil, 0, err
		}
		score := calculatePodcastRelevance(p.Title, p.Author, p.Description, keyword, s.config)
		// MATCH already proved all prefixes. A multi-term query can span
		// separate fields and therefore have no literal phrase bonus.
		if score == 0 && tokenQuery(keyword) && strings.Contains(buildFTSMatchQuery(keyword), " ") {
			score = s.config.MatchMultipliers.Contains
		}
		results[i] = podcastWithScore{
			Podcast:        p,
			RelevanceScore: score,
		}
	}

	phases.scoring = time.Since(started)
	started = time.Now()
	// 按相关性得分排序
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].RelevanceScore > results[j].RelevanceScore
	})

	phases.sort = time.Since(started)
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	// 过滤低相关性结果
	filteredResults := make([]podcastWithScore, 0)
	for _, r := range results {
		if r.RelevanceScore > 0 {
			filteredResults = append(filteredResults, r)
		}
	}
	if req.SkipTotals {
		total = int64(len(filteredResults))
	}

	// 手动分页
	offset := (req.Page - 1) * req.PageSize
	end := offset + req.PageSize
	if end > len(filteredResults) {
		end = len(filteredResults)
	}
	if offset > len(filteredResults) {
		return []models.PodcastSearchResult{}, total, nil
	}

	// 转换为响应格式
	podcasts := make([]models.PodcastSearchResult, 0, end-offset)
	started = time.Now()
	for i := offset; i < end; i++ {
		if err := ctx.Err(); err != nil {
			phases.summaries = time.Since(started)
			return nil, 0, err
		}
		r := filteredResults[i]

		matchedFields := extractMatchedFields(r.Podcast.Title, r.Podcast.Author, r.Podcast.Description, keyword, s.config)
		if matchedFields == nil {
			matchedFields = []models.MatchedField{}
		}

		podcasts = append(podcasts, models.PodcastSearchResult{
			ID:                r.Podcast.ID,
			Title:             r.Podcast.Title,
			Author:            r.Podcast.Author,
			Description:       generateSnippet(r.Podcast.Description, keyword),
			CoverURL:          r.Podcast.CoverURL,
			CustomCoverURL:    r.Podcast.CustomCoverURL,
			EpisodeCount:      r.Podcast.EpisodeCount,
			NewestEpisodeDate: r.Podcast.NewestEpisodeDate,
			RelevanceScore:    r.RelevanceScore,
			MatchedFields:     matchedFields,
		})
	}

	phases.summaries = time.Since(started)
	return podcasts, total, nil
}

// searchEpisodes 搜索单集
func (s *SearchService) searchEpisodes(req SearchRequest) ([]models.EpisodeSearchResult, int64, error) {
	ctx := s.db.Statement.Context
	phases := &s.timings.episodes
	keyword := req.Query
	useFTS := s.canUseFTS(episodeSearchFTSTable, keyword)
	candidateLimit := buildSearchCandidateLimit(req.EpisodePage, req.EpisodePageSize)

	query := buildEpisodeQuery(s.db, keyword, req.TagIDs)
	if useFTS {
		query = buildEpisodeFTSQuery(s.db, keyword, req.TagIDs)
	}
	var total int64
	if !req.SkipTotals {
		started := time.Now()
		err := query.Session(&gorm.Session{}).Count(&total).Error
		phases.count = time.Since(started)
		if err != nil {
			return nil, 0, err
		}
	}
	optimizedQuery := buildEpisodeOptimizedQuery(s.db, keyword, req.TagIDs, candidateLimit)
	if useFTS {
		optimizedQuery = buildEpisodeFTSOptimizedQuery(s.db, keyword, req.TagIDs, candidateLimit)
	} else if tokenQuery(keyword) {
		optimizedQuery = query.Order("episodes.id DESC").Limit(candidateLimit)
	}

	allEpisodes, err := readSearchCandidates(
		optimizedQuery, s.db.Model(&models.Episode{}).
			Joins("JOIN podcasts ON podcasts.id = episodes.podcast_id").
			Select("episodes.id, episodes.podcast_id, episodes.title, episodes.show_notes, episodes.published_date, episodes.duration, podcasts.title AS podcast_title, podcasts.cover_url AS podcast_cover_url"),
		"episodes.id", func(row episodeResult) uint { return row.ID }, phases,
	)
	started := time.Now()
	if err != nil {
		return nil, 0, err
	}

	started = time.Now()
	// 计算相关性得分
	results := make([]episodeWithScore, len(allEpisodes))
	for i := range allEpisodes {
		if err := ctx.Err(); err != nil {
			phases.scoring = time.Since(started)
			return nil, 0, err
		}
		score := calculateEpisodeRelevance(allEpisodes[i].Title, allEpisodes[i].ShowNotes, keyword, s.config)
		// MATCH already proved all prefixes. A multi-term query can span
		// separate fields and therefore have no literal phrase bonus.
		if score == 0 && tokenQuery(keyword) && strings.Contains(buildFTSMatchQuery(keyword), " ") {
			score = s.config.MatchMultipliers.Contains
		}
		results[i] = episodeWithScore{
			Episode:        allEpisodes[i],
			RelevanceScore: score,
		}
	}

	phases.scoring = time.Since(started)
	started = time.Now()
	// 按相关性得分排序
	sort.SliceStable(results, func(i, j int) bool {
		return results[i].RelevanceScore > results[j].RelevanceScore
	})

	phases.sort = time.Since(started)
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	// 过滤低相关性结果
	filteredResults := make([]episodeWithScore, 0)
	for _, r := range results {
		if r.RelevanceScore > 0 {
			filteredResults = append(filteredResults, r)
		}
	}
	if req.SkipTotals {
		total = int64(len(filteredResults))
	}

	// 手动分页
	offset := (req.EpisodePage - 1) * req.EpisodePageSize
	end := offset + req.EpisodePageSize
	if end > len(filteredResults) {
		end = len(filteredResults)
	}
	if offset > len(filteredResults) {
		return []models.EpisodeSearchResult{}, total, nil
	}

	// 转换为响应格式
	episodes := make([]models.EpisodeSearchResult, 0, end-offset)
	started = time.Now()
	for i := offset; i < end; i++ {
		if err := ctx.Err(); err != nil {
			phases.summaries = time.Since(started)
			return nil, 0, err
		}
		r := filteredResults[i]
		var publishedDate *time.Time
		if !r.Episode.PublishedDate.IsZero() {
			publishedDate = &r.Episode.PublishedDate
		}

		matchedFields := extractMatchedFieldsFromEpisode(r.Episode.Title, r.Episode.ShowNotes, keyword, s.config)
		if matchedFields == nil {
			matchedFields = []models.MatchedField{}
		}

		episodes = append(episodes, models.EpisodeSearchResult{
			ID:              r.Episode.ID,
			PodcastID:       r.Episode.PodcastID,
			PodcastTitle:    r.Episode.PodcastTitle,
			PodcastCoverURL: r.Episode.PodcastCoverURL,
			Title:           r.Episode.Title,
			ShowNotes:       generateShowNotesSnippet(r.Episode.ShowNotes, keyword),
			PublishedDate:   publishedDate,
			Duration:        r.Episode.Duration,
			RelevanceScore:  r.RelevanceScore,
			MatchedFields:   matchedFields,
		})
	}

	phases.summaries = time.Since(started)
	return episodes, total, nil
}

// Rank and limit IDs before loading payload columns, keeping the SQLite sort
// narrow and retaining its order for Go's stable relevance sort.
func readSearchCandidates[T any](rank, payload *gorm.DB, column string, id func(T) uint, phases *searchBranchTimings) ([]T, error) {
	var ids []uint
	started := time.Now()
	err := rank.Select(column).Scan(&ids).Error
	phases.candidateRead = time.Since(started)
	if err != nil {
		return nil, err
	}
	started = time.Now()
	result := make([]T, 0, len(ids))
	const chunkSize = 500
	for start := 0; start < len(ids); start += chunkSize {
		batch := ids[start:min(start+chunkSize, len(ids))]
		var rows []T
		batchQuery := payload.Session(&gorm.Session{}).Where(column+" IN ?", batch)
		if err := batchQuery.Find(&rows).Error; err != nil {
			phases.hydration = time.Since(started)
			return nil, err
		}
		byID := make(map[uint]T, len(rows))
		for _, row := range rows {
			byID[id(row)] = row
		}
		for _, key := range batch {
			if row, ok := byID[key]; ok {
				result = append(result, row)
			}
		}
	}
	phases.hydration = time.Since(started)
	return result, nil
}
