package handlers

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"magicpodcast/internal/experts"
	"magicpodcast/internal/middleware"
)

type publicExpertModule interface {
	Public(experts.Ctx, uint) (experts.PublicDetail, error)
	RefreshPublic(experts.Ctx, uint) (experts.PublicDetail, error)
	ExcludePublic(experts.Ctx, uint, uint) (experts.PublicDetail, error)
}

func (h *ExpertHandler) publicAction(c *gin.Context, action func(publicExpertModule, uint) (experts.PublicDetail, error)) {
	m, ok := h.module.(publicExpertModule)
	if !ok {
		middleware.ServiceUnavailableResponse(c, "EXPERT_UNAVAILABLE", "公开资料暂不可用")
		return
	}
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	result, err := action(m, id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	middleware.SuccessResponse(c, result)
}

func (h *ExpertHandler) Public(c *gin.Context) {
	h.publicAction(c, func(m publicExpertModule, id uint) (experts.PublicDetail, error) {
		return m.Public(c.Request.Context(), id)
	})
}

func (h *ExpertHandler) RefreshPublic(c *gin.Context) {
	h.publicAction(c, func(m publicExpertModule, id uint) (experts.PublicDetail, error) {
		return m.RefreshPublic(c.Request.Context(), id)
	})
}

func (h *ExpertHandler) ExcludePublic(c *gin.Context) {
	source, err := strconv.ParseUint(c.Param("source"), 10, 64)
	if err != nil || source == 0 {
		middleware.BadRequestResponse(c, "INVALID_EXPERT_REQUEST", "公开来源 ID 不合法")
		return
	}
	h.publicAction(c, func(m publicExpertModule, id uint) (experts.PublicDetail, error) {
		return m.ExcludePublic(c.Request.Context(), id, uint(source))
	})
}
