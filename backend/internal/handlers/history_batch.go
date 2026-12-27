package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"magicpodcast/internal/processing"

	"github.com/gin-gonic/gin"
)

func registerHistoryBatch(routes *gin.RouterGroup, service *processing.Service) {
	routes.GET("", func(c *gin.Context) {
		items, err := service.PlaybackCandidates(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "暂时无法读取转写音频"})
			return
		}
		c.JSON(http.StatusOK, items)
	})
	routes.GET("/:id", func(c *gin.Context) {
		id, err := strconv.ParseUint(c.Param("id"), 10, 32)
		if err != nil || id == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的单集"})
			return
		}
		c.JSON(http.StatusOK, service.PlaybackPreview(c.Request.Context(), uint(id)))
	})
	status := func(read func() (processing.HistoryReport, error)) gin.HandlerFunc {
		return func(c *gin.Context) {
			report, err := read()
			if err != nil {
				c.JSON(http.StatusServiceUnavailable, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusOK, report)
		}
	}
	routes.GET("/batch", status(service.HistoryBatch))
	routes.POST("/batch/stop", status(service.StopHistoryBatch))
	routes.POST("/batch", func(c *gin.Context) {
		var request struct {
			Items []processing.HistorySelection `json:"items"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&request) != nil || decoder.Decode(&struct{}{}) != io.EOF {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请确认选中的转写音频"})
			return
		}
		report, err := service.StartHistoryBatch(c.Request.Context(), request.Items)
		if err != nil {
			code := http.StatusServiceUnavailable
			switch {
			case errors.Is(err, processing.ErrHistorySelection):
				code = http.StatusBadRequest
			case errors.Is(err, processing.ErrHistoryBusy):
				code = http.StatusConflict
			}
			c.JSON(code, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusAccepted, report)
	})
}
