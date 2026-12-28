package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"magicpodcast/internal/experts"
	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

type expertTestEnv struct {
	db     *gorm.DB
	people *fakeExpertPeople
	router *gin.Engine
}

type fakeExpertPeople struct {
	episodes map[uint]personidentity.EpisodePeople
	speech   map[string][]personidentity.AttributionFact
}

func (f *fakeExpertPeople) ListEpisodePeople(_ context.Context, episodeID uint) (personidentity.EpisodePeople, error) {
	view, ok := f.episodes[episodeID]
	if !ok {
		return personidentity.EpisodePeople{}, personidentity.ErrTranscriptRequired
	}
	return view, nil
}

func (f *fakeExpertPeople) ReliableSpeech(_ context.Context, episodeID, personID uint) ([]personidentity.AttributionFact, error) {
	return f.speech[fmt.Sprintf("%d:%d", episodeID, personID)], nil
}

func setupExpertAPI(t *testing.T) *expertTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:expert_api_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&models.Podcast{}, &models.Episode{},
		&models.Expert{}, &models.ExpertAlias{}, &models.ExpertAppearance{}, &models.ExpertOperation{},
		&models.ExpertStatement{}, &models.ExpertCareerEvent{}, &models.ExpertExtraction{}, &models.ExpertTracking{}, &models.ExpertPublicCheck{}, &models.ExpertPublicSource{}, &models.ExpertChatWorkspace{},
	))
	people := &fakeExpertPeople{
		episodes: map[uint]personidentity.EpisodePeople{},
		speech:   map[string][]personidentity.AttributionFact{},
	}
	svc, err := experts.NewService(db, people)
	require.NoError(t, err)
	router := gin.New()
	handler := NewExpertHandler(svc)
	register := func(group *gin.RouterGroup) {
		group.GET("", handler.List)
		group.POST("", handler.Create)
		group.POST("/preview-seeds", handler.PreviewSeeds)
		group.GET("/by-person/:personId", handler.ByPerson)
		group.GET("/:id", handler.Get)
		group.PATCH("/:id", handler.Update)
		group.POST("/:id/status", handler.SetStatus)
		group.POST("/:id/appearances", handler.AddAppearances)
		group.POST("/:id/appearances/:appearanceId/remove", handler.RemoveAppearance)
		group.POST("/:id/merge/preview", handler.MergePreview)
		group.POST("/:id/merge", handler.Merge)
		group.POST("/:id/split/preview", handler.SplitPreview)
		group.POST("/:id/split", handler.Split)
		group.GET("/:id/operations", handler.Operations)
		group.POST("/:id/undo/preview", handler.UndoPreview)
		group.POST("/:id/undo", handler.Undo)
		group.DELETE("/:id", handler.Delete)
	}
	group := router.Group("/api/v1/experts")
	register(group)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return &expertTestEnv{db: db, people: people, router: router}
}

func (e *expertTestEnv) seedEpisode(t *testing.T, episodeID uint, version string, people ...personidentity.PersonView) {
	t.Helper()
	podcast := models.Podcast{
		Title: fmt.Sprintf("节目%d", episodeID), XYZID: fmt.Sprintf("xyz-%d", episodeID),
		FeedURL: fmt.Sprintf("https://example.com/feed%d.xml", episodeID),
	}
	require.NoError(t, e.db.Create(&podcast).Error)
	episode := models.Episode{
		PodcastID: podcast.ID, Title: fmt.Sprintf("单集%d", episodeID), GUID: fmt.Sprintf("guid-%d", episodeID),
	}
	require.NoError(t, e.db.Create(&episode).Error)
	require.NoError(t, e.db.Model(&episode).Update("id", episodeID).Error)
	view := personidentity.EpisodePeople{
		EpisodeID:      episodeID,
		SourceVersion:  version,
		People:         people,
		ExcludedPeople: []personidentity.PersonView{},
	}
	e.people.episodes[episodeID] = view
}

func doExpertJSON(t *testing.T, router *gin.Engine, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	var payload map[string]any
	if recorder.Body.Len() > 0 {
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &payload), "响应应为 JSON: %s", recorder.Body.String())
	}
	return recorder.Code, payload
}

func TestExpertAPIListCreateGet(t *testing.T) {
	env := setupExpertAPI(t)
	env.seedEpisode(t, 2, "artifact-1", personidentity.PersonView{
		ID: 3, DisplayName: "李四", Status: personidentity.StatusConfirmed, Role: "guest", ConfirmedSpeech: 1,
	})

	status, payload := doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"display_name": "李四",
		"affiliation":  "甲公司",
		"aliases":      []string{"老李"},
		"appearances":  []map[string]any{{"episode_id": 2, "person_id": 3}},
		"entry":        "single_episode",
	})
	require.Equal(t, http.StatusCreated, status)
	require.True(t, payload["success"].(bool))
	data := payload["data"].(map[string]any)
	require.Equal(t, "李四", data["display_name"])
	require.EqualValues(t, 1, data["stats"].(map[string]any)["episode_count"])

	id := int(data["id"].(float64))
	status, payload = doExpertJSON(t, env.router, http.MethodGet, fmt.Sprintf("/api/v1/experts/%d", id), nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, payload["data"].(map[string]any)["appearances"].([]any), 1)

	status, payload = doExpertJSON(t, env.router, http.MethodGet, "/api/v1/experts?q=老李", nil)
	require.Equal(t, http.StatusOK, status)
	require.EqualValues(t, 1, payload["data"].(map[string]any)["total"])

	// 幂等：重复建档返回同一档案。
	status, payload = doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances": []map[string]any{{"episode_id": 2, "person_id": 3}},
	})
	require.Equal(t, http.StatusCreated, status)
	require.EqualValues(t, id, payload["data"].(map[string]any)["id"].(float64))
}

func TestExpertAPISeedsNeedReview(t *testing.T) {
	env := setupExpertAPI(t)
	env.seedEpisode(t, 2, "artifact-1", personidentity.PersonView{
		ID: 7, DisplayName: "待核对", Status: personidentity.StatusPending, PendingSpeech: 2,
	})

	status, payload := doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances": []map[string]any{{"episode_id": 2, "person_id": 7}},
	})
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "EXPERT_SEEDS_NEED_REVIEW", payload["error"].(map[string]any)["code"])
	data := payload["data"].(map[string]any)
	previews := data["previews"].([]any)
	require.Len(t, previews, 1)
	require.Equal(t, "person_pending", previews[0].(map[string]any)["reason"])
}

func TestExpertAPIConflictAndNotFound(t *testing.T) {
	env := setupExpertAPI(t)
	env.seedEpisode(t, 2, "artifact-1", personidentity.PersonView{
		ID: 3, DisplayName: "李四", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1,
	})
	env.seedEpisode(t, 3, "artifact-2", personidentity.PersonView{
		ID: 9, DisplayName: "李四", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 2,
	})
	status, first := doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances": []map[string]any{{"episode_id": 2, "person_id": 3}},
	})
	require.Equal(t, http.StatusCreated, status)
	_, second := doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances": []map[string]any{{"episode_id": 3, "person_id": 9}},
	})
	require.Equal(t, http.StatusCreated, status)
	firstID := int(first["data"].(map[string]any)["id"].(float64))
	secondID := int(second["data"].(map[string]any)["id"].(float64))
	require.NotEqual(t, firstID, secondID)

	status, payload := doExpertJSON(t, env.router, http.MethodGet, "/api/v1/experts/9999", nil)
	require.Equal(t, http.StatusNotFound, status)
	require.Equal(t, "EXPERT_NOT_FOUND", payload["error"].(map[string]any)["code"])

	// 未知的出场 → 400。
	status, payload = doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances": []map[string]any{{"episode_id": 999, "person_id": 3}},
	})
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "EXPERT_SEEDS_NEED_REVIEW", payload["error"].(map[string]any)["code"])
}

func TestExpertAPIRemoveUndoOperations(t *testing.T) {
	env := setupExpertAPI(t)
	env.seedEpisode(t, 2, "artifact-1", personidentity.PersonView{
		ID: 3, DisplayName: "李四", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1,
	})
	_, created := doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances": []map[string]any{{"episode_id": 2, "person_id": 3}},
	})
	id := int(created["data"].(map[string]any)["id"].(float64))
	appearanceID := int(created["data"].(map[string]any)["appearances"].([]any)[0].(map[string]any)["id"].(float64))

	status, _ := doExpertJSON(t, env.router, http.MethodPost,
		fmt.Sprintf("/api/v1/experts/%d/appearances/%d/remove", id, appearanceID),
		map[string]any{"reason": "认错人了"})
	require.Equal(t, http.StatusOK, status)

	status, payload := doExpertJSON(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/experts/%d/undo/preview", id), nil)
	require.Equal(t, http.StatusOK, status)
	operation := payload["data"].(map[string]any)["operation"].(map[string]any)
	require.Equal(t, "remove_appearance", operation["kind"])

	status, _ = doExpertJSON(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/experts/%d/undo", id), nil)
	require.Equal(t, http.StatusBadRequest, status)
	status, _ = doExpertJSON(t, env.router, http.MethodPost, fmt.Sprintf("/api/v1/experts/%d/undo", id), map[string]any{"operation_id": operation["id"]})
	require.Equal(t, http.StatusOK, status)

	status, payload = doExpertJSON(t, env.router, http.MethodGet, fmt.Sprintf("/api/v1/experts/%d", id), nil)
	require.Equal(t, http.StatusOK, status)
	require.Len(t, payload["data"].(map[string]any)["appearances"].([]any), 1)

	status, payload = doExpertJSON(t, env.router, http.MethodGet, fmt.Sprintf("/api/v1/experts/%d/operations", id), nil)
	require.Equal(t, http.StatusOK, status)
	require.GreaterOrEqual(t, len(payload["data"].(map[string]any)["operations"].([]any)), 3)
}

func TestExpertAPIDelete(t *testing.T) {
	env := setupExpertAPI(t)
	env.seedEpisode(t, 2, "artifact-1", personidentity.PersonView{
		ID: 3, DisplayName: "李四", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1,
	})
	_, created := doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances": []map[string]any{{"episode_id": 2, "person_id": 3}},
	})
	id := int(created["data"].(map[string]any)["id"].(float64))

	status, payload := doExpertJSON(t, env.router, http.MethodDelete, fmt.Sprintf("/api/v1/experts/%d", id), nil)
	require.Equal(t, http.StatusOK, status)
	require.True(t, payload["data"].(map[string]any)["deleted"].(bool))

	status, _ = doExpertJSON(t, env.router, http.MethodGet, fmt.Sprintf("/api/v1/experts/%d", id), nil)
	require.Equal(t, http.StatusNotFound, status)
}

func TestExpertAPIByPersonAndUnknownField(t *testing.T) {
	env := setupExpertAPI(t)
	env.seedEpisode(t, 2, "artifact-1", personidentity.PersonView{
		ID: 3, DisplayName: "李四", Status: personidentity.StatusConfirmed, ConfirmedSpeech: 1,
	})
	_, created := doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances": []map[string]any{{"episode_id": 2, "person_id": 3}},
	})
	id := int(created["data"].(map[string]any)["id"].(float64))

	status, payload := doExpertJSON(t, env.router, http.MethodGet, "/api/v1/experts/by-person/3?episode_id=2", nil)
	require.Equal(t, http.StatusOK, status)
	require.EqualValues(t, id, payload["data"].(map[string]any)["expert"].(map[string]any)["id"].(float64))

	status, payload = doExpertJSON(t, env.router, http.MethodGet, "/api/v1/experts/by-person/404?episode_id=2", nil)
	require.Equal(t, http.StatusOK, status)
	require.Nil(t, payload["data"].(map[string]any)["expert"])

	// 未知字段拒绝。
	status, payload = doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"appearances":   []map[string]any{{"episode_id": 2, "person_id": 3}},
		"unknown_field": true,
	})
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, "INVALID_EXPERT_REQUEST", payload["error"].(map[string]any)["code"])
}

func TestExpertAPIUnavailableWithoutModule(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	handler := NewExpertHandler(nil)
	router.GET("/api/v1/experts", handler.List)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/experts", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusServiceUnavailable, recorder.Code)
	require.Contains(t, recorder.Body.String(), "EXPERT_UNAVAILABLE")
}

func TestExpertAPIUndoCreateReturnsSuccessWithoutDetail(t *testing.T) {
	env := setupExpertAPI(t)
	env.seedEpisode(t, 2, "artifact-1", personidentity.PersonView{
		ID: 3, DisplayName: "李四", Status: personidentity.StatusConfirmed, Role: "guest", ConfirmedSpeech: 1,
	})

	status, payload := doExpertJSON(t, env.router, http.MethodPost, "/api/v1/experts", map[string]any{
		"display_name": "李四",
		"affiliation":  "甲公司",
		"aliases":      []string{"老李"},
		"appearances":  []map[string]any{{"episode_id": 2, "person_id": 3}},
		"entry":        "single_episode",
	})
	require.Equal(t, http.StatusCreated, status)
	require.True(t, payload["success"].(bool))
	data := payload["data"].(map[string]any)
	require.Equal(t, "李四", data["display_name"])
	require.EqualValues(t, 1, data["stats"].(map[string]any)["episode_count"])

	const path = "/api/v1/experts/"
	root := path + fmt.Sprint(int(data["id"].(float64)))
	status, preview := doExpertJSON(t, env.router, http.MethodPost, root+"/undo/preview", nil)
	require.Equal(t, http.StatusOK, status)
	operation := preview["data"].(map[string]any)["operation"].(map[string]any)
	request := map[string]any{"operation_id": operation["id"]}
	status, result := doExpertJSON(t, env.router, http.MethodPost, root+"/undo", request)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, true, result["success"])
	require.Contains(t, result, "data")
	require.Nil(t, result["data"])
	status, _ = doExpertJSON(t, env.router, http.MethodGet, root, nil)
	require.Equal(t, http.StatusNotFound, status)
	status, _ = doExpertJSON(t, env.router, http.MethodPost, root+"/undo", request)
	require.Equal(t, http.StatusNotFound, status)
}
