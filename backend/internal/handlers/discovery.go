package handlers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"magicpodcast/internal/middleware"
	"magicpodcast/internal/services"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type DiscoveryHandler struct {
	service               *services.DiscoveryService
	triageService         *services.TriageService
	consumptionService    *services.ConsumptionService
	homepageReportService *services.HomepageReportService
}

func NewDiscoveryHandler(
	service *services.DiscoveryService,
	triageService *services.TriageService,
	homepageReportService ...*services.HomepageReportService,
) *DiscoveryHandler {
	var reports *services.HomepageReportService
	if len(homepageReportService) > 0 {
		reports = homepageReportService[0]
	}
	return &DiscoveryHandler{
		service:               service,
		triageService:         triageService,
		consumptionService:    triageService.Consumption(),
		homepageReportService: reports,
	}
}

func (h *DiscoveryHandler) ListCandidates(c *gin.Context) {
	limit := 0
	if rawLimit := c.Query("limit"); rawLimit != "" {
		parsedLimit, err := strconv.Atoi(rawLimit)
		if err != nil || parsedLimit < 1 {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"error": gin.H{
					"code":    "INVALID_LIMIT",
					"message": "limit must be a positive integer",
				},
			})
			return
		}
		limit = parsedLimit
	}

	ctx := c.Request.Context()
	service := h.service.WithContext(ctx)
	view := c.Query("view")
	var window services.RecentWindow
	if c.Query("paged") == "1" {
		if capText, exists := c.GetQuery("through_id"); exists {
			high, parseErr := strconv.ParseInt(capText, 10, 64)
			if parseErr != nil || high < 0 || c.Query("until") == "" {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			window.ThroughID = &high
			window.Until = service.RecentBoundary()
		} else {
			first, err := service.RecentReadWindow()
			if err != nil {
				middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to start recent window")
				return
			}
			window = first
		}
		if c.Query("until") != "" {
			until, parseErr := strconv.ParseInt(c.Query("until"), 10, 64)
			if parseErr != nil || until <= 0 || until > window.Until {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			window.Until = until
		}
		offset, parseErr := strconv.Atoi(c.DefaultQuery("offset", "0"))
		window.Filter = c.DefaultQuery("filter", "all")
		if parseErr != nil || offset < 0 || (window.Filter != "all" && window.Filter != "unread" && window.Filter != "uncollected") {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		window.Offset = offset
		bound, after := c.GetQuery("after")
		start, before := c.GetQuery("before")
		if before && after {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if before {
			bound = start
		}
		if before || after {
			beforeMS, tail, cut := strings.Cut(bound, ":")
			stamp, stampErr := strconv.ParseInt(beforeMS, 10, 64)
			num, idErr := strconv.ParseInt(tail, 10, 64)
			if !cut || stampErr != nil || stamp <= 0 || stamp > window.Until || idErr != nil || num <= 0 || num > *window.ThroughID || view != "summary" || c.Query("through_id") == "" || (after && offset == 0) {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			edge := &services.RecentCursor{Millis: stamp, EpisodeID: num}
			if before {
				window.Before = edge
			} else {
				window.After = edge
			}
		}

		if view == "counts" {
			var focus int64
			if txt, found := c.GetQuery("focus_id"); found {
				n, parseErr := strconv.ParseInt(txt, 10, 64)
				if parseErr != nil || n <= 0 {
					c.AbortWithStatus(http.StatusBadRequest)
					return
				}
				focus = n
			}
			counts, pos, err := service.RecentCountsWithFocus(window, focus)
			if err != nil {
				middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to count recent episodes")
				return
			}
			out := gin.H{"success": true, "counts": counts, "until": window.Until, "through_id": strconv.FormatInt(*window.ThroughID, 10)}
			if focus > 0 {
				out["position"] = pos
			}
			c.JSON(http.StatusOK, out)
			return
		}
		if view != "summary" || limit < 1 || limit > 100 {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
	}
	var candidates []services.DiscoveryCandidate
	var err error
	switch view {
	case "":
		candidates, err = service.ListRecentCandidates(limit)
	case "summary":
		candidates, err = service.RecentPage(window, limit)
	default:
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error": gin.H{
				"code":    "INVALID_VIEW",
				"message": "view must be summary when provided",
			},
		})
		return
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch discovery candidates")
		return
	}

	episodeIDs := make([]uint, len(candidates))
	for index := range candidates {
		episodeIDs[index] = candidates[index].EpisodeID
	}
	decisions, err := h.consumptionService.StatesForEpisodesContext(ctx, episodeIDs)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch triage decisions")
		return
	}
	for index := range candidates {
		if decision, exists := decisions[candidates[index].EpisodeID]; exists {
			services.AttachConsumptionStateToCandidate(&candidates[index], decision)
		}
	}

	response := gin.H{"success": true, "data": candidates}
	if window.Until > 0 {
		response["until"] = window.Until
		response["through_id"] = strconv.FormatInt(*window.ThroughID, 10)
	}
	c.JSON(http.StatusOK, response)
}

func (h *DiscoveryHandler) GetCandidate(c *gin.Context) {
	episodeID, err := strconv.ParseUint(c.Param("episodeID"), 10, 64)
	if err != nil || episodeID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error": gin.H{
				"code":    "INVALID_EPISODE_ID",
				"message": "invalid episode id",
			},
		})
		return
	}

	candidate, err := h.service.GetCandidate(uint(episodeID))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"error": gin.H{
					"code":    "CANDIDATE_NOT_FOUND",
					"message": "discovery candidate not found",
				},
			})
			return
		}
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch discovery candidate")
		return
	}

	decisions, err := h.triageService.DecisionsForEpisodes([]uint{candidate.EpisodeID})
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch triage decision")
		return
	}
	if decision, exists := decisions[candidate.EpisodeID]; exists {
		services.AttachConsumptionStateToCandidate(candidate, decision)
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    candidate,
	})
}

// ListHomepageReports returns today's publishable workflow reports plus optional history.
// Empty today is a success with an empty list — not an error — so the homepage can hide the region (#90/#92).
// History rows are metadata-only; full body is loaded via GetHomepageReport (#95).
func (h *DiscoveryHandler) ListHomepageReports(c *gin.Context) {
	if h.homepageReportService == nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Homepage report service unavailable")
		return
	}

	historyLimit := 0
	if raw := c.Query("history_limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"error": gin.H{
					"code":    "INVALID_HISTORY_LIMIT",
					"message": "history_limit must be a non-negative integer",
				},
			})
			return
		}
		historyLimit = parsed
	}

	ctx := c.Request.Context()
	reports := h.homepageReportService.WithContext(ctx)
	var payload services.HomepageReportsPayload
	var err error
	switch c.Query("view") {
	case "initial":
		payload, err = reports.ListInitial()
	case "history":
		payload, err = reports.ListHistoryDirectory(historyLimit)
	default:
		payload, err = reports.ListTodayAndHistory(historyLimit)
	}
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch homepage reports")
		return
	}

	episodeIDs := services.CollectHomepageEpisodeIDs(payload.Today, payload.History, payload.Latest)
	decisions, err := h.consumptionService.StatesForEpisodesContext(ctx, episodeIDs)
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch triage decisions")
		return
	}
	services.AttachHomepageReportDecisions(payload.Today, decisions)
	services.AttachHomepageReportDecisions(payload.History, decisions)
	services.AttachHomepageReportDecisions(payload.Latest, decisions)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    payload,
	})
}

// GetHomepageReport returns one publishable report with full Markdown for on-demand history reading (#95).
func (h *DiscoveryHandler) GetHomepageReport(c *gin.Context) {
	if h.homepageReportService == nil {
		middleware.InternalErrorResponseWithCode(c, "INTERNAL_ERROR", "Homepage report service unavailable")
		return
	}
	reportID, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || reportID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_REPORT_ID", "message": "invalid report id"},
		})
		return
	}

	c.Header("Cache-Control", "no-store")
	report, err := h.homepageReportService.GetPublishedReport(uint(reportID))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || report == nil {
			c.JSON(http.StatusNotFound, gin.H{
				"success": false,
				"error":   gin.H{"code": "REPORT_NOT_FOUND", "message": "homepage report not found"},
			})
			return
		}
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch homepage report")
		return
	}
	if report == nil {
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"error":   gin.H{"code": "REPORT_NOT_FOUND", "message": "homepage report not found"},
		})
		return
	}

	episodeIDs := services.CollectHomepageEpisodeIDs([]services.HomepageReport{*report})
	decisions, err := h.triageService.DecisionsForEpisodes(episodeIDs)
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch triage decisions")
		return
	}
	slice := []services.HomepageReport{*report}
	services.AttachHomepageReportDecisions(slice, decisions)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    slice[0],
	})
}

type putQueueRequest struct {
	QueueState            string `json:"queue_state"`
	AcknowledgeFocusLimit bool   `json:"acknowledge_focus_limit"`
}

type putPlacementRequest struct {
	QueueState            string           `json:"queue_state"`
	BeforeEpisodeID       *uint            `json:"before_episode_id"`
	ExpectedRevisions     map[string]int64 `json:"expected_revisions"`
	AcknowledgeFocusLimit bool             `json:"acknowledge_focus_limit"`
}

type putDismissedRequest struct {
	Dismissed bool `json:"dismissed"`
}

type undoCompletionRequest struct {
	Token string `json:"token" binding:"required"`
}

func (h *DiscoveryHandler) ListQueue(c *gin.Context) {
	queueState := c.Param("queue")
	list := h.consumptionService.ListQueue
	if c.Query("view") == "summary" {
		list = h.consumptionService.ListQueueRows
	}
	snapshot, err := list(queueState)
	if errors.Is(err, services.ErrInvalidQueueState) {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_QUEUE_STATE", "message": "invalid queue state"},
		})
		return
	}
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch consumption queue")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    snapshot,
	})
}

func (h *DiscoveryHandler) ListCompletionHistory(c *gin.Context) {
	limit := services.CompletionHistoryDefaultLimit
	if rawLimit := c.Query("limit"); rawLimit != "" {
		parsedLimit, err := strconv.Atoi(rawLimit)
		if err != nil || parsedLimit < 1 || parsedLimit > services.CompletionHistoryMaxLimit {
			c.JSON(http.StatusBadRequest, gin.H{
				"success": false,
				"error": gin.H{
					"code":    "INVALID_LIMIT",
					"message": "limit must be between 1 and 50",
				},
			})
			return
		}
		limit = parsedLimit
	}
	transcript := c.Query("transcript")
	snapshot, err := h.consumptionService.ListCompletionHistory(
		services.CompletionHistoryOptions{
			Query:             c.Query("q"),
			Cursor:            c.Query("cursor"),
			Limit:             limit,
			TranscriptOnly:    transcript == "1",
			UntranscribedOnly: transcript == "0",
		},
	)
	if errors.Is(err, services.ErrInvalidCompletionHistoryCursor) {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error": gin.H{
				"code":    "INVALID_CURSOR",
				"message": "completion history cursor is invalid",
			},
		})
		return
	}
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch completion history")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    snapshot,
	})
}

func (h *DiscoveryHandler) GetQueueSummary(c *gin.Context) {
	summary, err := h.consumptionService.QueueSummaryContext(c.Request.Context())
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch queue summary")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": summary})
}

func (h *DiscoveryHandler) GetConsumptionItem(c *gin.Context) {
	episodeID, ok := parseConsumptionEpisodeID(c)
	if !ok {
		return
	}
	item, err := h.consumptionService.GetItem(episodeID)
	if errors.Is(err, services.ErrConsumptionEpisodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"error":   gin.H{"code": "EPISODE_NOT_FOUND", "message": "episode not found"},
		})
		return
	}
	if err != nil {
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to fetch consumption state")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": item})
}

func (h *DiscoveryHandler) PutQueue(c *gin.Context) {
	episodeID, ok := parseConsumptionEpisodeID(c)
	if !ok {
		return
	}
	var request putQueueRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_REQUEST", "message": "invalid queue request"},
		})
		return
	}
	result, err := h.consumptionService.SetQueueWithResult(
		episodeID,
		request.QueueState,
		services.QueueWriteOptions{AcknowledgeFocusLimit: request.AcknowledgeFocusLimit},
	)
	var focusErr *services.FocusLimitConfirmationError
	switch {
	case errors.Is(err, services.ErrInvalidQueueState):
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_QUEUE_STATE", "message": "invalid queue state"},
		})
		return
	case errors.Is(err, services.ErrConsumptionEpisodeNotFound):
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"error":   gin.H{"code": "EPISODE_NOT_FOUND", "message": "episode not found"},
		})
		return
	case errors.As(err, &focusErr):
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"error": gin.H{
				"code":          "FOCUS_LIMIT_CONFIRMATION_REQUIRED",
				"message":       "Focus soft limit confirmation required",
				"current_count": focusErr.CurrentCount,
				"focus_limit":   services.FocusSoftLimit,
			},
		})
		return
	case err != nil:
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to update queue state")
		return
	}
	h.writeConsumptionItemWithUndo(c, episodeID, result.CompletionUndo)
}

func (h *DiscoveryHandler) PutPlacement(c *gin.Context) {
	episodeID, ok := parseConsumptionEpisodeID(c)
	if !ok {
		return
	}
	var request putPlacementRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_REQUEST", "message": "invalid queue placement request"},
		})
		return
	}
	result, err := h.consumptionService.PlaceQueue(
		episodeID,
		request.QueueState,
		services.QueuePlacementOptions{
			BeforeEpisodeID:       request.BeforeEpisodeID,
			ExpectedRevisions:     request.ExpectedRevisions,
			AcknowledgeFocusLimit: request.AcknowledgeFocusLimit,
		},
	)
	var focusErr *services.FocusLimitConfirmationError
	switch {
	case errors.Is(err, services.ErrInvalidQueueState):
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_QUEUE_STATE", "message": "invalid queue state"},
		})
		return
	case errors.Is(err, services.ErrInvalidQueuePlacement):
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_QUEUE_PLACEMENT", "message": "invalid queue placement"},
		})
		return
	case errors.Is(err, services.ErrConsumptionEpisodeNotFound):
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"error":   gin.H{"code": "EPISODE_NOT_FOUND", "message": "episode not found"},
		})
		return
	case errors.Is(err, services.ErrQueueOrderConflict):
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"error": gin.H{
				"code":    "QUEUE_ORDER_CONFLICT",
				"message": "Consumption queue order changed; reload and try again",
			},
		})
		return
	case errors.As(err, &focusErr):
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"error": gin.H{
				"code":          "FOCUS_LIMIT_CONFIRMATION_REQUIRED",
				"message":       "Focus soft limit confirmation required",
				"current_count": focusErr.CurrentCount,
				"focus_limit":   services.FocusSoftLimit,
			},
		})
		return
	case err != nil:
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to place consumption episode")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func (h *DiscoveryHandler) DeleteQueue(c *gin.Context) {
	episodeID, ok := parseConsumptionEpisodeID(c)
	if !ok {
		return
	}
	if _, err := h.consumptionService.ClearQueue(episodeID); err != nil {
		h.writeConsumptionError(c, err, "Failed to clear queue state")
		return
	}
	h.writeConsumptionItem(c, episodeID)
}

func (h *DiscoveryHandler) PutDismissed(c *gin.Context) {
	episodeID, ok := parseConsumptionEpisodeID(c)
	if !ok {
		return
	}
	var request putDismissedRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_REQUEST", "message": "invalid dismissed request"},
		})
		return
	}
	if _, err := h.consumptionService.SetDismissed(episodeID, request.Dismissed); err != nil {
		h.writeConsumptionError(c, err, "Failed to update dismissed state")
		return
	}
	h.writeConsumptionItem(c, episodeID)
}

func (h *DiscoveryHandler) MarkRead(c *gin.Context) {
	episodeID, ok := parseConsumptionEpisodeID(c)
	if !ok {
		return
	}
	if _, err := h.consumptionService.MarkRead(episodeID); err != nil {
		h.writeConsumptionError(c, err, "Failed to mark episode as read")
		return
	}
	h.writeConsumptionItem(c, episodeID)
}

func (h *DiscoveryHandler) MarkInProgress(c *gin.Context) {
	episodeID, ok := parseConsumptionEpisodeID(c)
	if !ok {
		return
	}
	if _, err := h.consumptionService.MarkInProgress(episodeID); err != nil {
		h.writeConsumptionError(c, err, "Failed to mark episode in progress")
		return
	}
	h.writeConsumptionItem(c, episodeID)
}

func (h *DiscoveryHandler) UndoCompletion(c *gin.Context) {
	episodeID, ok := parseConsumptionEpisodeID(c)
	if !ok {
		return
	}
	var request undoCompletionRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_REQUEST", "message": "invalid completion undo request"},
		})
		return
	}
	result, err := h.consumptionService.UndoCompletion(episodeID, request.Token)
	switch {
	case errors.Is(err, services.ErrInvalidCompletionUndo):
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_COMPLETION_UNDO", "message": "completion undo token is invalid"},
		})
		return
	case errors.Is(err, services.ErrCompletionUndoExpired):
		c.JSON(http.StatusGone, gin.H{
			"success": false,
			"error":   gin.H{"code": "COMPLETION_UNDO_EXPIRED", "message": "completion undo has expired"},
		})
		return
	case errors.Is(err, services.ErrCompletionUndoConflict),
		errors.Is(err, services.ErrQueueOrderConflict):
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"error": gin.H{
				"code":    "COMPLETION_UNDO_CONFLICT",
				"message": "Consumption state changed; reload and reprocess the episode",
			},
		})
		return
	case errors.Is(err, services.ErrConsumptionEpisodeNotFound):
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"error":   gin.H{"code": "EPISODE_NOT_FOUND", "message": "episode not found"},
		})
		return
	case err != nil:
		middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", "Failed to undo completion")
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func parseConsumptionEpisodeID(c *gin.Context) (uint, bool) {
	episodeID, err := strconv.ParseUint(c.Param("episodeID"), 10, 64)
	if err != nil || episodeID == 0 {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"error":   gin.H{"code": "INVALID_EPISODE_ID", "message": "invalid episode id"},
		})
		return 0, false
	}
	return uint(episodeID), true
}

func (h *DiscoveryHandler) writeConsumptionItem(c *gin.Context, episodeID uint) {
	h.writeConsumptionItemWithUndo(c, episodeID, nil)
}

func (h *DiscoveryHandler) writeConsumptionItemWithUndo(
	c *gin.Context,
	episodeID uint,
	undo *services.CompletionUndo,
) {
	item, err := h.consumptionService.GetItem(episodeID)
	if err != nil {
		h.writeConsumptionError(c, err, "Failed to read updated consumption state")
		return
	}
	item.CompletionUndo = undo
	c.JSON(http.StatusOK, gin.H{"success": true, "data": item})
}

func (h *DiscoveryHandler) writeConsumptionError(c *gin.Context, err error, message string) {
	if errors.Is(err, services.ErrConsumptionEpisodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"error":   gin.H{"code": "EPISODE_NOT_FOUND", "message": "episode not found"},
		})
		return
	}
	middleware.InternalErrorResponseWithCode(c, "DATABASE_ERROR", message)
}
