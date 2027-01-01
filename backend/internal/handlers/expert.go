package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"magicpodcast/internal/experts"
	"magicpodcast/internal/middleware"
)

// ExpertHandler 专家库 HTTP 入口（#766 #768）。
type ExpertHandler struct {
	module experts.Module
}

// NewExpertHandler 构建处理器。
func NewExpertHandler(module experts.Module) *ExpertHandler {
	return &ExpertHandler{module: module}
}

type expertSeedsRequest struct {
	ExpertID    uint                     `json:"expert_id"`
	Appearances []experts.AppearanceSeed `json:"appearances"`
}

type expertCreateRequest struct {
	DisplayName        string                   `json:"display_name"`
	Affiliation        string                   `json:"affiliation"`
	DisambiguationNote string                   `json:"disambiguation_note"`
	Aliases            []string                 `json:"aliases"`
	Appearances        []experts.AppearanceSeed `json:"appearances"`
	Entry              string                   `json:"entry"`
}

type expertUpdateRequest struct {
	DisplayName        *string   `json:"display_name"`
	Affiliation        *string   `json:"affiliation"`
	DisambiguationNote *string   `json:"disambiguation_note"`
	Aliases            *[]string `json:"aliases"`
}

type expertStatusRequest struct {
	Status string `json:"status"`
}

type expertRemoveAppearanceRequest struct {
	Reason string `json:"reason"`
}

type expertMergeRequest struct {
	SourceExpertID uint `json:"source_expert_id"`
}

type expertSplitRequest struct {
	AppearanceIDs  []uint               `json:"appearance_ids"`
	TargetExpertID uint                 `json:"target_expert_id"`
	NewExpert      *expertCreateRequest `json:"new_expert"`
}

func (h *ExpertHandler) writeError(c *gin.Context, err error) {
	var seedsInvalid *experts.SeedInvalidError
	switch {
	case errors.As(err, &seedsInvalid):
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error": gin.H{
				"code":    "EXPERT_SEEDS_NEED_REVIEW",
				"message": seedsInvalid.Error(),
			},
			"data": gin.H{"previews": seedsInvalid.Previews},
		})
	case errors.Is(err, experts.ErrExpertNotFound):
		middleware.NotFoundResponse(c, "EXPERT_NOT_FOUND", "专家档案不存在")
	case errors.Is(err, experts.ErrInvalidExpertRequest):
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", err.Error())
	case errors.Is(err, experts.ErrExpertConflict):
		middleware.ConflictResponse(c, "EXPERT_CONFLICT", err.Error())
	case errors.Is(err, experts.ErrSourcesChanged):
		middleware.ConflictResponse(c, "EXPERT_SOURCES_CHANGED", "人物、资料或归属已变化，请重新预览并核对本人")
	default:
		middleware.InternalErrorResponseWithCode(c, "EXPERT_REQUEST_FAILED", "专家库操作失败")
	}
}

// available 未注入专家库模块时统一 503（路由合同保持稳定）。
func (h *ExpertHandler) available(c *gin.Context) bool {
	if h.module == nil {
		middleware.ServiceUnavailableResponse(c, "EXPERT_UNAVAILABLE", "专家库暂不可用")
		return false
	}
	return true
}

func (h *ExpertHandler) expertID(c *gin.Context) (uint, bool) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || id == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "档案 ID 不合法")
		return 0, false
	}
	return uint(id), true
}

func decodeExpertBody(c *gin.Context, target any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "请求体不合法："+err.Error())
		return false
	}
	return true
}

// List 专家列表。
func (h *ExpertHandler) List(c *gin.Context) {
	if !h.available(c) {
		return
	}
	query := experts.ListQuery{
		Picker: c.Query("picker") == "1",
		Topic:  c.Query("topic"),
		Query:  c.Query("q"),
		Status: c.Query("status"),
	}
	if limit, err := strconv.Atoi(c.DefaultQuery("limit", "50")); err == nil {
		query.Limit = limit
	}
	if offset, err := strconv.Atoi(c.DefaultQuery("offset", "0")); err == nil {
		query.Offset = offset
	}
	result, err := h.module.List(c.Request.Context(), query)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, result)
}

// PreviewSeeds 建档/加出场预览。
func (h *ExpertHandler) PreviewSeeds(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var body expertSeedsRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	if len(body.Appearances) > 0 {
		body.Appearances[0].PreviewTarget = body.ExpertID
	}
	previews, err := h.module.PreviewSeeds(c.Request.Context(), body.Appearances)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, gin.H{"previews": previews})
}

// Create 建档。
func (h *ExpertHandler) Create(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var body expertCreateRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	entry := body.Entry
	if entry != "" && entry != "single_episode" && entry != "expert_list" {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "未知建档入口")
		return
	}
	detail, err := h.module.Create(c.Request.Context(), experts.CreateRequest{
		DisplayName:        body.DisplayName,
		Affiliation:        body.Affiliation,
		DisambiguationNote: body.DisambiguationNote,
		Aliases:            body.Aliases,
		Appearances:        body.Appearances,
		AddedVia:           entry,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.CreatedResponse(c, detail)
}

// Get 档案详情。
func (h *ExpertHandler) Get(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	detail, err := h.module.Get(c.Request.Context(), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// Update 修改资料。
func (h *ExpertHandler) Update(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var body expertUpdateRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	request := experts.UpdateRequest{
		DisplayName:        body.DisplayName,
		Affiliation:        body.Affiliation,
		DisambiguationNote: body.DisambiguationNote,
	}
	if body.Aliases != nil {
		request.Aliases = *body.Aliases
	} else {
		request.Aliases = nil
	}
	detail, err := h.module.Update(c.Request.Context(), id, request)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// SetStatus 暂停/恢复追踪。
func (h *ExpertHandler) SetStatus(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var body expertStatusRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	detail, err := h.module.SetStatus(c.Request.Context(), id, strings.TrimSpace(body.Status))
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// AddAppearances 追加出场。
func (h *ExpertHandler) AddAppearances(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var body expertSeedsRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	detail, err := h.module.AddAppearances(c.Request.Context(), id, body.Appearances)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// RemoveAppearance 移出出场。
func (h *ExpertHandler) RemoveAppearance(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	appearanceID, err := strconv.ParseUint(c.Param("appearanceId"), 10, 64)
	if err != nil || appearanceID == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "出场 ID 不合法")
		return
	}
	var body expertRemoveAppearanceRequest
	if c.Request.ContentLength > 0 && !decodeExpertBody(c, &body) {
		return
	}
	detail, err := h.module.RemoveAppearance(c.Request.Context(), id, uint(appearanceID), body.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// MergePreview 合并预览。
func (h *ExpertHandler) MergePreview(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var body expertMergeRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	preview, err := h.module.PreviewMerge(c.Request.Context(), id, body.SourceExpertID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, preview)
}

// Merge 合并档案。
func (h *ExpertHandler) Merge(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var body expertMergeRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	detail, err := h.module.Merge(c.Request.Context(), id, body.SourceExpertID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// SplitPreview 拆分预览。
func (h *ExpertHandler) SplitPreview(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var body expertSplitRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	request := experts.SplitRequest{
		AppearanceIDs:  body.AppearanceIDs,
		TargetExpertID: body.TargetExpertID,
	}
	if body.NewExpert != nil {
		request.NewExpert = &experts.CreateRequest{
			DisplayName:        body.NewExpert.DisplayName,
			Affiliation:        body.NewExpert.Affiliation,
			DisambiguationNote: body.NewExpert.DisambiguationNote,
			Aliases:            body.NewExpert.Aliases,
		}
	}
	preview, err := h.module.PreviewSplit(c.Request.Context(), id, request)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, preview)
}

// Split 拆分。
func (h *ExpertHandler) Split(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var body expertSplitRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	request := experts.SplitRequest{
		AppearanceIDs:  body.AppearanceIDs,
		TargetExpertID: body.TargetExpertID,
	}
	if body.NewExpert != nil {
		request.NewExpert = &experts.CreateRequest{
			DisplayName:        body.NewExpert.DisplayName,
			Affiliation:        body.NewExpert.Affiliation,
			DisambiguationNote: body.NewExpert.DisambiguationNote,
			Aliases:            body.NewExpert.Aliases,
		}
	}
	detail, err := h.module.Split(c.Request.Context(), id, request)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// Operations 变更台账。
func (h *ExpertHandler) Operations(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	operations, err := h.module.Operations(c.Request.Context(), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, gin.H{"operations": operations})
}

// UndoPreview 撤销预览。
func (h *ExpertHandler) UndoPreview(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	preview, err := h.module.PreviewUndo(c.Request.Context(), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, preview)
}

// Undo 撤销最近一次变更。
func (h *ExpertHandler) Undo(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var request struct {
		OperationID uint `json:"operation_id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		middleware.BadRequestResponse(c, "EXPERT_PREVIEW_REQUIRED", "请重新预览后确认撤销")
		return
	}
	detail, err := h.module.Undo(c.Request.Context(), id, request.OperationID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// Delete 删除档案。
func (h *ExpertHandler) Delete(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	if err := h.module.Delete(c.Request.Context(), id); err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponseWithMessage(c, "档案已删除；原节目与人物确认保留", gin.H{"deleted": true})
}

// ByPerson 查询持有该出场（单集, 人物）的档案（人物面板联动）。
// episode_id 必填：同一人物编号可跨集复用，必须按精确配对判定本集是否已关联。
func (h *ExpertHandler) ByPerson(c *gin.Context) {
	if !h.available(c) {
		return
	}
	personID, err := strconv.ParseUint(c.Param("personId"), 10, 64)
	if err != nil || personID == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "人物 ID 不合法")
		return
	}
	episodeID, err := strconv.ParseUint(c.Query("episode_id"), 10, 64)
	if err != nil || episodeID == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "缺少 episode_id：必须按（单集, 人物）配对查询")
		return
	}
	ref, err := h.module.ExpertForPerson(c.Request.Context(), uint(personID), uint(episodeID))
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, gin.H{"expert": ref})
}

// —— 观点与履历时间线（#766 #769）——

type expertExtractRequest struct {
	EpisodeID uint `json:"episode_id"`
}

// Timeline 档案观点与履历时间线。
func (h *ExpertHandler) Timeline(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	timeline, err := h.module.Timeline(c.Request.Context(), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, timeline)
}

// ExtractStatements 整理一次出场的观点（幂等；失败可重试）。
func (h *ExpertHandler) ExtractStatements(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var body expertExtractRequest
	if !decodeExpertBody(c, &body) {
		return
	}
	if body.EpisodeID == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "缺少 episode_id")
		return
	}
	detail, err := h.module.ExtractStatements(c.Request.Context(), id, body.EpisodeID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, detail)
}

// RebuildStatements 从有效来源重建（只重算受影响内容；保留用户撤销）。
func (h *ExpertHandler) RebuildStatements(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	timeline, err := h.module.RebuildStatements(c.Request.Context(), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, timeline)
}

type expertWithdrawStatementRequest struct {
	Reason string `json:"reason"`
}

// WithdrawStatement 撤销一条观点（重建不复活）。
func (h *ExpertHandler) WithdrawStatement(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	statementID, err := strconv.ParseUint(c.Param("statementId"), 10, 64)
	if err != nil || statementID == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "观点 ID 不合法")
		return
	}
	var body expertWithdrawStatementRequest
	if c.Request.ContentLength > 0 && !decodeExpertBody(c, &body) {
		return
	}
	timeline, err := h.module.WithdrawStatement(c.Request.Context(), id, uint(statementID), body.Reason)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, timeline)
}

// RestoreStatement 恢复一条已撤销的观点。
func (h *ExpertHandler) RestoreStatement(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	statementID, err := strconv.ParseUint(c.Param("statementId"), 10, 64)
	if err != nil || statementID == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "观点 ID 不合法")
		return
	}
	timeline, err := h.module.RestoreStatement(c.Request.Context(), id, uint(statementID))
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, timeline)
}

func (h *ExpertHandler) Discover(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var query experts.DiscoveryQuery
	if !decodeExpertBody(c, &query) {
		return
	}
	result, err := h.module.Discover(c.Request.Context(), query)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, result)
}

func (h *ExpertHandler) CheckSeed(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var req experts.IdentityRequest
	if !decodeExpertBody(c, &req) {
		return
	}
	result, err := h.module.CheckSeed(c.Request.Context(), req)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, result)
}
