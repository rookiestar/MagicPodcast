package handlers

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"magicpodcast/internal/experts"
	"magicpodcast/internal/middleware"
)

type expertChatModule interface {
	Chat(ctx context.Context, owner string, expertID uint, request experts.ChatRequest) (experts.ChatWorkspace, error)
}

func (h *ExpertHandler) Chat(c *gin.Context)       { h.serveChat(c, false) }
func (h *ExpertHandler) ChatAction(c *gin.Context) { h.serveChat(c, true) }

func (h *ExpertHandler) serveChat(c *gin.Context, post bool) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Cookie")
	id, ok := h.expertID(c)
	if !ok {
		return
	}
	mod, ok := h.module.(expertChatModule)
	if !ok {
		middleware.ServiceUnavailableResponse(c, "EXPERT_CHAT_UNAVAILABLE", "专家对话暂不可用")
		return
	}
	// The application doesn't have accounts. Use a long-lived browser secret,
	// never a caller-supplied user ID, and persist only its digest.
	const cookie = "expert_chat"
	secret, _ := c.Cookie(cookie)
	raw, err := hex.DecodeString(secret)
	if err != nil || len(raw) != 32 {
		if post {
			middleware.ConflictResponse(c, "EXPERT_CHAT_SESSION", "请刷新页面后重试，尚未写入")
			return
		}
		raw = make([]byte, 32)
		_, _ = rand.Read(raw)
		http.SetCookie(c.Writer, &http.Cookie{Name: cookie, Value: hex.EncodeToString(raw), Path: "/api/v1/experts", MaxAge: 365 * 24 * 3600, HttpOnly: true, Secure: c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https", SameSite: http.SameSiteStrictMode})
	}
	hash := sha256.Sum256(raw)
	var req experts.ChatRequest
	if post {
		if c.ContentType() != "application/json" || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
			middleware.BadRequestResponse(c, "INVALID_EXPERT_CHAT", "请从专家页操作")
			return
		}
		if !decodeExpertBody(c, &req) {
			return
		}
		if req.Action == "" {
			middleware.BadRequestResponse(c, "INVALID_EXPERT_CHAT", "缺少操作")
			return
		}
	}
	result, err := mod.Chat(c.Request.Context(), hex.EncodeToString(hash[:]), id, req)
	switch {
	case errors.Is(err, experts.ErrChatConflict):
		middleware.ConflictResponse(c, "EXPERT_CHAT_CONFLICT", err.Error())
	case errors.Is(err, experts.ErrChatUnavailable):
		middleware.ServiceUnavailableResponse(c, "EXPERT_CHAT_UNAVAILABLE", err.Error())
	case errors.Is(err, experts.ErrInvalidExpertRequest):
		message := strings.TrimPrefix(err.Error(), experts.ErrInvalidExpertRequest.Error()+"：")
		if message == err.Error() {
			message = "请检查对话内容、长度和选取的消息后重试。"
		}
		middleware.BadRequestResponse(c, "INVALID_EXPERT_CHAT", message)
	case err != nil:
		h.writeError(c, err)
	default:
		middleware.SuccessResponse(c, result)
	}
}
