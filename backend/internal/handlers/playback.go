package handlers

import (
	"net/http"
	"os"

	"magicpodcast/internal/processing"

	"github.com/gin-gonic/gin"
)

// Local registration is behind the same loopback, Host and preflight guard as grant administration.
func RegisterPlaybackAdmin(group *gin.RouterGroup, service *processing.Service, local bool) {
	if service == nil {
		return
	}
	secret := os.Getenv("MAGICPODCAST_GRANT_ADMIN_TOKEN")
	routes := group.Group("/admin/playback", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		if local {
			return
		}
		if !adminSecretConfigured(secret) || !adminTokenMatches(c, secret) || c.GetHeader("Sec-Fetch-Site") == "cross-site" {
			c.AbortWithStatus(http.StatusForbidden)
		}
	})
	registerAutoCompression(routes, service)
	registerHistoryBatch(routes, service)
}
