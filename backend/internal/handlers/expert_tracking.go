package handlers

import (
	"context"
	"magicpodcast/internal/personidentity"
	"strconv"

	"github.com/gin-gonic/gin"

	"magicpodcast/internal/experts"
	"magicpodcast/internal/middleware"
)

type trackingModule interface {
	Tracking(context.Context, uint) (experts.TrackingOverview, error)
	ReviewTracking(context.Context, uint, experts.TrackingReview) (experts.TrackingOverview, error)
}

func (h *ExpertHandler) Tracking(c *gin.Context)       { h.tracking(c, false) }
func (h *ExpertHandler) ReviewTracking(c *gin.Context) { h.tracking(c, true) }

func (h *ExpertHandler) tracking(c *gin.Context, write bool) {
	module, ok := h.module.(trackingModule)
	if !ok {
		middleware.ServiceUnavailableResponse(c, "EXPERT_TRACKING_UNAVAILABLE", "专家追踪暂不可用")
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	var result experts.TrackingOverview
	var err error
	if write {
		var req experts.TrackingReview
		if !decodeExpertBody(c, &req) {
			return
		}
		result, err = module.ReviewTracking(c.Request.Context(), id, req)
	} else {
		result, err = module.Tracking(c.Request.Context(), id)
	}
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, result)
}

func (h *ExpertHandler) EvidencePeople(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	episode, err := strconv.ParseUint(c.Param("episodeId"), 10, 64)
	if err != nil || episode == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "单集 ID 不合法")
		return
	}
	module, ok := h.module.(interface {
		EvidencePeople(context.Context, uint, uint) (personidentity.EpisodePeople, error)
	})
	if !ok {
		middleware.ServiceUnavailableResponse(c, "EXPERT_UNAVAILABLE", "专家资料暂不可用")
		return
	}
	view, err := module.EvidencePeople(c.Request.Context(), id, uint(episode))
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, view)
}
