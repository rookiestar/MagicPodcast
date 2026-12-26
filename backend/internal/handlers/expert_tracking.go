package handlers

import (
	"context"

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
