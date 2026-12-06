package handlers

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestStoredCoverResolvesOnlyCurrentRecordSources(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	for _, statement := range []string{
		"CREATE TABLE podcasts (id INTEGER PRIMARY KEY, cover_url TEXT, custom_cover_url TEXT, deleted_at DATETIME)",
		"CREATE TABLE episodes (id INTEGER PRIMARY KEY, image_url TEXT, deleted_at DATETIME)",
		"CREATE TABLE episode_collection_items (id INTEGER PRIMARY KEY, image_url TEXT, podcast_cover_url TEXT, deleted_at DATETIME)",
		"INSERT INTO podcasts VALUES (1, 'https://feeds.example.com/original.png', 'https://covers.example.com/custom.png', NULL)",
		"INSERT INTO podcasts VALUES (2, 'https://feeds.example.com/default.png', '', NULL)",
		"INSERT INTO podcasts VALUES (3, 'http://localhost/cover.png', '', NULL)",
		"INSERT INTO podcasts VALUES (4, 'https://feeds.example.com/deleted.png', '', CURRENT_TIMESTAMP)",
		"INSERT INTO episodes VALUES (1, 'https://covers.example.com/episode.png', NULL)",
		"INSERT INTO episodes VALUES (2, '', NULL)",
		"INSERT INTO episode_collection_items VALUES (1, '', 'https://covers.example.com/collection.png', NULL)",
	} {
		require.NoError(t, db.Exec(statement).Error)
	}

	var requests []string
	handler := NewImageHandler()
	handler.coverClient.Transport = imageRoundTripper(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.URL.String())
		return pngCoverResponse(), nil
	})
	router := gin.New()
	router.GET("/images/covers/:kind/:id/:version", handler.StoredCover(db))
	for _, check := range []struct {
		path   string
		status int
		source string
	}{
		{"podcasts/1/00000000", http.StatusOK, "https://covers.example.com/custom.png"},
		{"podcasts/2/00000000", http.StatusOK, "https://feeds.example.com/default.png"},
		{"episodes/1/00000000", http.StatusOK, "https://covers.example.com/episode.png"},
		{"collection-items/1/00000000", http.StatusOK, "https://covers.example.com/collection.png"},
		{"podcasts/3/00000000", http.StatusForbidden, ""},
		{"podcasts/4/00000000", http.StatusNotFound, ""},
		{"episodes/2/00000000", http.StatusNotFound, ""},
		{"podcasts/5/00000000", http.StatusNotFound, ""},
		{"podcasts/1/00000000?url=https://example.com/other.png", http.StatusBadRequest, ""},
	} {
		t.Run(check.path, func(t *testing.T) {
			before := len(requests)
			result := httptest.NewRecorder()
			router.ServeHTTP(result, httptest.NewRequest(http.MethodGet, "/images/covers/"+check.path, nil))
			require.Equal(t, check.status, result.Code)
			if check.source == "" {
				require.Len(t, requests, before)
			} else {
				require.Equal(t, []string{check.source}, requests[before:])
				require.Equal(t, "image/png", result.Header().Get("Content-Type"))
			}
		})
	}
}

func TestStoredCoverValidatesRedirectsWithoutUsingTheLegacyAllowlist(t *testing.T) {
	h := NewImageHandler()
	origin := httptest.NewRequest(http.MethodGet, "https://i.typlog.com/cover.png", nil)
	publicRedirect := httptest.NewRequest(http.MethodGet, "https://new-cdn.example.com/cover.png", nil)
	require.NoError(t, h.coverClient.CheckRedirect(publicRedirect, []*http.Request{origin}))
	require.Error(t, h.httpClient.CheckRedirect(publicRedirect, []*http.Request{origin}))

	for _, destination := range []string{
		"http://127.0.0.1/cover.png",
		"http://[::1]/cover.png",
		"http://speaker.local/cover.png",
		"https://new-cdn.example.com:8443/cover.png",
	} {
		req := httptest.NewRequest(http.MethodGet, destination, nil)
		require.Error(t, h.coverClient.CheckRedirect(req, []*http.Request{origin}), destination)
	}
}

func pngCoverResponse() *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"image/png"}},
		Body:       io.NopCloser(bytes.NewReader([]byte("\x89PNG\r\n\x1a\n"))),
	}
}

func TestStoredCoverPrefersXiaoyuzhouThumbnailAndFallsBackToOriginal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.Exec("CREATE TABLE episodes (id INTEGER PRIMARY KEY, image_url TEXT, deleted_at DATETIME)").Error)
	require.NoError(t, db.Exec(`INSERT INTO episodes (id, image_url) VALUES
		(1, 'https://image.xyzcdn.net/cover.jpg'),
		(2, 'https://image.xyzcdn.net/missing-thumbnail.png'),
		(3, 'https://another.example.com/original.png'),
		(4, 'https://image.xyzcdn.net/existing.png@thumbnail'),
		(5, 'https://image.xyzcdn.net/signed.png?token=example')`).Error)

	handler := NewImageHandler()
	var requests []string
	handler.coverClient.Transport = imageRoundTripper(func(req *http.Request) (*http.Response, error) {
		requests = append(requests, req.URL.String())
		res := pngCoverResponse()
		if req.URL.Path == "/missing-thumbnail.png@small" {
			res.StatusCode = http.StatusNotFound
		}
		return res, nil
	})
	router := gin.New()
	router.GET("/images/covers/:kind/:id/:version/:size", handler.StoredCover(db))
	for _, test := range []struct {
		path string
		want []string
	}{
		{"1", []string{"https://image.xyzcdn.net/cover.jpg@small"}},
		{"2", []string{"https://image.xyzcdn.net/missing-thumbnail.png@small", "https://image.xyzcdn.net/missing-thumbnail.png"}},
		{"3", []string{"https://another.example.com/original.png"}},
		{"4", []string{"https://image.xyzcdn.net/existing.png@thumbnail"}},
		{"5", []string{"https://image.xyzcdn.net/signed.png?token=example"}},
	} {
		t.Run(test.path, func(t *testing.T) {
			requests = nil
			result := httptest.NewRecorder()
			router.ServeHTTP(result, httptest.NewRequest(http.MethodGet, "/images/covers/episodes/"+test.path+"/00000000/small", nil))
			require.Equal(t, http.StatusOK, result.Code)
			require.Equal(t, test.want, requests)
		})
	}
}
