package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/experts"
	"magicpodcast/internal/models"
)

func TestExpertChatUsesPrivateCookieAndExplicitWrites(t *testing.T) {
	env := setupExpertAPI(t)
	require.NoError(t, env.db.AutoMigrate(&models.ExpertChatWorkspace{}, &models.ExpertStatement{}))
	expert := models.Expert{DisplayName: "李四"}
	require.NoError(t, env.db.Create(&expert).Error)
	svc, err := experts.NewService(env.db, env.people)
	require.NoError(t, err)
	h := NewExpertHandler(svc)
	path := "/api/v1/experts/:id/chat"
	env.router.GET(path, h.Chat)
	env.router.POST(path, h.ChatAction)
	send := func(method, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/v1/experts/1/chat", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		env.router.ServeHTTP(out, req)
		return out
	}
	get := send("GET", "", nil)
	require.Equal(t, http.StatusOK, get.Code)
	require.Contains(t, get.Header().Get("Cache-Control"), "no-store")
	require.Len(t, get.Result().Cookies(), 1)
	cookie := get.Result().Cookies()[0]
	require.True(t, cookie.HttpOnly)
	require.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
	question := `{"action":"ask","question":"我的第一条私密问题"}`
	require.Equal(t, http.StatusConflict, send("POST", question, nil).Code)
	require.Equal(t, http.StatusBadRequest, send("POST", `{"owner":"alice","action":"ask"}`, cookie).Code)
	require.Equal(t, http.StatusOK, send("POST", question, cookie).Code)
	require.Contains(t, send("GET", "", cookie).Body.String(), "我的第一条私密问题")
	require.NotContains(t, send("GET", "", nil).Body.String(), "我的第一条私密问题")
	var row models.ExpertChatWorkspace
	require.NoError(t, env.db.First(&row).Error)
	require.NotEqual(t, cookie.Value, row.Owner)
}
