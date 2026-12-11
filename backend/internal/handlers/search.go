package handlers

import (
	"magicpodcast/internal/database"
	"magicpodcast/internal/middleware"
	"magicpodcast/internal/services"
	"magicpodcast/internal/validation"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SearchHandler 搜索处理器
type SearchHandler struct {
	searchService *services.SearchService
}

// NewSearchHandler 创建搜索处理器
func NewSearchHandler(reader *gorm.DB) *SearchHandler {
	if reader == nil {
		reader = database.GetDB()
	}
	return &SearchHandler{
		searchService: services.NewConfiguredSearchService(reader),
	}
}

// Search 全局搜索
// @Summary 全局搜索
// @Description 搜索播客和单集，支持关键词检索、标签筛选和分页
// @Tags Search
// @Accept json
// @Produce json
// @Param q query string true "搜索关键词"
// @Param type query string false "搜索类型" Enums(all, podcasts, episodes)
// @Param tag_id query []int false "标签ID列表"
// @Param page query int false "播客页码（默认1）"
// @Param page_size query int false "播客每页数量（默认20）"
// @Param episode_page query int false "单集页码（默认1）"
// @Param episode_page_size query int false "单集每页数量（默认20）"
// @Param include_totals query bool false "是否计算精确总数（默认true）"
// @Success 200 {object} map[string]interface{}
// @Router /api/v1/search [get]
func (h *SearchHandler) Search(c *gin.Context) {
	// 获取搜索关键词
	query := strings.TrimSpace(c.Query("q"))

	// 输入验证
	v := validation.New()
	v.ValidateRequired("q", query).
		ValidateStringLength("q", query, 1, 200)

	// 获取搜索类型
	searchType := c.DefaultQuery("type", "all")
	v.ValidateEnum("type", searchType, []string{"all", "podcasts", "episodes"})

	if v.HasErrors() {
		middleware.BadRequestResponse(c, "VALIDATION_ERROR", v.Error())
		return
	}

	// 获取标签筛选（使用辅助函数）
	tagIDs := ParseUintSliceQueryParam(c, "tag_id")

	// 分页参数（使用辅助函数）
	podcastPagination := ParsePaginationParams(c, 20)
	episodePagination := ParsePaginationParamsWithKeys(c, "episode_page", "episode_page_size", 20)
	includeTotals := parseSearchIncludeTotals(c.DefaultQuery("include_totals", "true"))

	// 构建请求
	req := services.SearchRequest{
		Query:           query,
		Type:            searchType,
		TagIDs:          tagIDs,
		Page:            podcastPagination.Page,
		PageSize:        podcastPagination.PageSize,
		EpisodePage:     episodePagination.Page,
		EpisodePageSize: episodePagination.PageSize,
		SkipTotals:      !includeTotals,
	}

	// 执行搜索
	result, err := h.searchService.SearchContext(c.Request.Context(), req)
	if c.Request.Context().Err() != nil {
		return
	}
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "SEARCH_ERROR", err.Error())
		return
	}

	middleware.SuccessResponse(c, result)
}

func parseSearchIncludeTotals(value string) bool {
	normalized := strings.TrimSpace(strings.ToLower(value))
	return normalized != "false" && normalized != "0"
}
