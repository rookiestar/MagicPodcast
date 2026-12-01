package handlers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/episodecopilot"
	"magicpodcast/internal/handlers"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestEpisodeCopilotHandlerExposesScopeAndStreamsAnswers(t *testing.T) {
	module := &fakeEpisodeCopilotModule{
		scope: episodecopilot.ContextScope{
			EpisodeID:            71,
			ShowNotesAvailable:   true,
			TranscriptAvailable:  false,
			PrivateNoteAvailable: true,
		},
		events: []episodecopilot.StreamEvent{
			{
				Type:           episodecopilot.EventTypeContext,
				Message:        "未使用逐字稿",
				TranscriptUsed: false,
			},
			{
				Type:    episodecopilot.EventTypeAnswerDelta,
				Message: "## 回答\n\n基于 Show Notes。",
			},
			{
				Type:           episodecopilot.EventTypeComplete,
				Message:        "回答完成",
				FirstContentMS: 120,
				TotalMS:        420,
			},
		},
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.GET("/api/v1/episodes/:id/copilot/context", handler.Context)
	router.POST("/api/v1/episodes/:id/copilot/questions", handler.Ask)

	scopeResponse := performEpisodeCopilotRequest(
		router,
		http.MethodGet,
		"/api/v1/episodes/71/copilot/context",
		"",
	)
	require.Equal(t, http.StatusOK, scopeResponse.Code)
	require.Contains(t, scopeResponse.Body.String(), `"transcript_available":false`)
	require.NotContains(t, scopeResponse.Body.String(), "private launch note")

	answerResponse := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		`{
			"question":"解释这段内容",
			"selection":"selected text",
			"selection_source":"show_notes",
			"include_private_note":true
		}`,
	)
	require.Equal(t, http.StatusOK, answerResponse.Code)
	require.Equal(
		t,
		"text/event-stream",
		answerResponse.Header().Get("Content-Type"),
	)
	require.Contains(t, answerResponse.Body.String(), `"type":"answer_delta"`)
	require.Contains(t, answerResponse.Body.String(), `"first_content_ms":120`)
	require.Equal(t, episodecopilot.QuestionRequest{
		EpisodeID:          71,
		Question:           "解释这段内容",
		Selection:          "selected text",
		SelectionSource:    episodecopilot.SelectionSourceShowNotes,
		IncludePrivateNote: true,
	}, module.request)
}

func TestEpisodeCopilotHandlerRejectsUnknownFieldsBeforeRuntime(t *testing.T) {
	module := &fakeEpisodeCopilotModule{}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.POST("/api/v1/episodes/:id/copilot/questions", handler.Ask)

	response := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		`{"question":"hello","runtime_url":"http://127.0.0.1:9999"}`,
	)
	require.Equal(t, http.StatusBadRequest, response.Code)
	require.Contains(t, response.Body.String(), "INVALID_COPILOT_REQUEST")
	require.Zero(t, module.askCalls)
}

func TestEpisodeCopilotHandlerPassesProfileIDThrough(t *testing.T) {
	module := &fakeEpisodeCopilotModule{
		events: []episodecopilot.StreamEvent{
			{
				Type:      episodecopilot.EventTypeComplete,
				Message:   "回答完成",
				ProfileID: "balanced",
			},
		},
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.POST("/api/v1/episodes/:id/copilot/questions", handler.Ask)

	response := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		`{"question":"这次用哪个档位？","profile_id":"balanced"}`,
	)
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(
		t,
		response.Body.String(),
		`"profile_id":"balanced"`,
	)
	require.Equal(t, "balanced", module.request.ProfileID)

	legacy := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		`{"question":"旧页面没有档位字段"}`,
	)
	require.Equal(t, http.StatusOK, legacy.Code)
	require.Empty(t, module.request.ProfileID)
}

func TestEpisodeCopilotHandlerPassesStructuredTargetPersonID(t *testing.T) {
	module := &fakeEpisodeCopilotModule{
		events: []episodecopilot.StreamEvent{
			{Type: episodecopilot.EventTypeComplete, Message: "回答完成"},
		},
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.POST("/api/v1/episodes/:id/copilot/questions", handler.Ask)
	response := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		`{"question":"加班怎么看？","target_person_id":9}`,
	)
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, uint(9), module.request.TargetPersonID)
}

func TestEpisodeCopilotHandlerRejectsUnsupportedProfileStably(t *testing.T) {
	module := &fakeEpisodeCopilotModule{
		err: episodecopilot.ErrUnsupportedProfile,
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.POST("/api/v1/episodes/:id/copilot/questions", handler.Ask)

	response := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		`{"question":"不要静默换模型","profile_id":"turbo"}`,
	)
	require.Equal(t, http.StatusBadRequest, response.Code)
	require.Contains(
		t,
		response.Body.String(),
		"UNSUPPORTED_COPILOT_PROFILE",
	)
	require.Equal(t, 1, module.askCalls)
}

func TestEpisodeCopilotHandlerExposesProfileMeaningInContext(t *testing.T) {
	module := &fakeEpisodeCopilotModule{
		scope: episodecopilot.ContextScope{
			EpisodeID:        71,
			DefaultProfileID: "balanced",
			Profiles: []episodecopilot.ProfileDescriptor{
				{
					ID:              "balanced",
					Model:           "gpt-6.2-sol",
					Effort:          "medium",
					ServiceTier:     "priority",
					ServiceTierName: "Fast",
					Default:         true,
				},
			},
		},
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.GET("/api/v1/episodes/:id/copilot/context", handler.Context)

	response := performEpisodeCopilotRequest(
		router,
		http.MethodGet,
		"/api/v1/episodes/71/copilot/context",
		"",
	)
	require.Equal(t, http.StatusOK, response.Code)
	body := response.Body.String()
	require.Contains(t, body, `"default_profile_id":"balanced"`)
	require.Contains(t, body, `"model":"gpt-6.2-sol"`)
	require.Contains(t, body, `"effort":"medium"`)
	require.Contains(t, body, `"service_tier":"priority"`)
	require.Contains(t, body, `"service_tier_name":"Fast"`)
	require.Contains(t, body, `"is_default":true`)
}

func TestEpisodeCopilotHandlerAcceptsMaximumMultibyteSelection(t *testing.T) {
	module := &fakeEpisodeCopilotModule{}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.POST("/api/v1/episodes/:id/copilot/questions", handler.Ask)
	body, err := json.Marshal(map[string]any{
		"question":             "解释选区",
		"selection":            strings.Repeat("播", 12_000),
		"selection_source":     "show_notes",
		"include_private_note": false,
	})
	require.NoError(t, err)
	require.Less(t, len(body), 256<<10)

	response := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		string(body),
	)
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, 1, module.askCalls)
	require.Len(t, []rune(module.request.Selection), 12_000)
}

func TestEpisodeCopilotHandlerRejectsOversizedBodyBeforeRuntime(t *testing.T) {
	module := &fakeEpisodeCopilotModule{}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.POST("/api/v1/episodes/:id/copilot/questions", handler.Ask)

	response := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		`{"question":"hello","selection":"`+
			strings.Repeat("a", (256<<10)+1)+
			`","selection_source":"show_notes","include_private_note":false}`,
	)
	require.Equal(t, http.StatusBadRequest, response.Code)
	require.Contains(t, response.Body.String(), "INVALID_COPILOT_REQUEST")
	require.Zero(t, module.askCalls)
}

func TestEpisodeCopilotHandlerStreamsActivityAndStageTimingsOverSSE(
	t *testing.T,
) {
	module := &fakeEpisodeCopilotModule{
		events: []episodecopilot.StreamEvent{
			{
				Type:  episodecopilot.EventTypeStatus,
				Stage: episodecopilot.StagePublicResearch,
				Activity: &episodecopilot.Activity{
					ID:         "research:a1",
					Ordinal:    3,
					Stage:      episodecopilot.StagePublicResearch,
					Category:   "web_search",
					State:      "completed",
					Text:       "公开资料主题",
					ObservedAt: time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC),
					ElapsedMS:  1500,
					Metadata: map[string]string{
						"candidate_domains": "authority.example.com",
					},
				},
			},
			{
				Type:    episodecopilot.EventTypeComplete,
				Message: "回答完成",
				StageTimings: &episodecopilot.StageTimings{
					ResearchRuntimeReadyMS: 800,
					PublicResearchMS:       1500,
					SourceValidationMS:     40,
					AnswerRuntimeReadyMS:   900,
					CitationValidationMS:   60,
				},
			},
		},
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := handlers.NewEpisodeCopilotHandler(module)
	router.POST("/api/v1/episodes/:id/copilot/questions", handler.Ask)

	response := performEpisodeCopilotRequest(
		router,
		http.MethodPost,
		"/api/v1/episodes/71/copilot/questions",
		`{"question":"这次执行做了什么？"}`,
	)
	require.Equal(t, http.StatusOK, response.Code)
	body := response.Body.String()
	require.Contains(t, body, `"activity":{"id":"research:a1"`)
	require.Contains(t, body, `"ordinal":3`)
	require.Contains(t, body, `"stage":"public_research"`)
	require.Contains(t, body, `"category":"web_search"`)
	require.Contains(t, body, `"state":"completed"`)
	require.Contains(t, body, `"candidate_domains":"authority.example.com"`)
	require.Contains(t, body, `"stage_timings":{`)
	require.Contains(t, body, `"research_runtime_ready_ms":800`)
	require.Contains(t, body, `"public_research_ms":1500`)
	require.Contains(t, body, `"source_validation_ms":40`)
	require.Contains(t, body, `"answer_runtime_ready_ms":900`)
	require.Contains(t, body, `"citation_validation_ms":60`)
}

func performEpisodeCopilotRequest(
	router *gin.Engine,
	method string,
	path string,
	body string,
) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	router.ServeHTTP(recorder, request)
	return recorder
}

type fakeEpisodeCopilotModule struct {
	scope    episodecopilot.ContextScope
	events   []episodecopilot.StreamEvent
	request  episodecopilot.QuestionRequest
	askCalls int
	err      error
}

func (f *fakeEpisodeCopilotModule) ContextScope(
	context.Context,
	uint,
) (episodecopilot.ContextScope, error) {
	return f.scope, f.err
}

func (f *fakeEpisodeCopilotModule) Ask(
	_ context.Context,
	request episodecopilot.QuestionRequest,
) (<-chan episodecopilot.StreamEvent, error) {
	f.askCalls++
	f.request = request
	if f.err != nil {
		return nil, f.err
	}
	events := make(chan episodecopilot.StreamEvent, len(f.events))
	for _, event := range f.events {
		events <- event
	}
	close(events)
	return events, nil
}
