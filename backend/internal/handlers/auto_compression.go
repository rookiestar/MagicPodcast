package handlers

import (
	"encoding/json"
	"io"
	"net/http"

	"magicpodcast/internal/processing"

	"github.com/gin-gonic/gin"
)

func registerAutoCompression(routes *gin.RouterGroup, service *processing.Service) {
	routes.GET("/auto", func(c *gin.Context) {
		enabled, err := service.AutoCompressionEnabled()
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "暂时无法读取压缩设置"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"enabled": enabled})
	})
	routes.POST("/auto", func(c *gin.Context) {
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 512))
		dec.DisallowUnknownFields()
		if c.ContentType() != "application/json" || c.Request.URL.RawQuery != "" || dec.Decode(&input) != nil || dec.Decode(&struct{}{}) != io.EOF || input.Enabled == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请指定是否开启转写前自动压缩"})
			return
		}
		if err := service.SetAutoCompression(*input.Enabled); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "暂时无法保存压缩设置"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"enabled": *input.Enabled})
	})
}
