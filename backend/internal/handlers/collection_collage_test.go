package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"magicpodcast/internal/collection"
	"magicpodcast/internal/models"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func collageTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "collections.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}, &models.EpisodeTriageDecision{},
		&models.EpisodeCollection{}, &models.EpisodeCollectionItem{}, &models.EpisodeExternalRef{},
		&models.EpisodeCollectionAdoption{}))
	return db
}

func collageTestRoutes(service *collection.Service, images *ImageHandler, db *gorm.DB, cache string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	list := NewCollectionHandler(service)
	if cache != "" {
		collages := NewCollectionCollages(service, images, cache)
		list.WithCollages(collages)
		router.GET("/api/v1/collections/cover-status", collages.Status)
		router.GET("/api/v1/collections/cover-image/:id/:file", collages.Image)
	}
	router.GET("/api/v1/collections", list.List)
	router.GET("/api/v1/collections/:id", list.Get)
	router.POST("/api/v1/collections/preview", list.Preview)
	router.POST("/api/v1/collections", list.ConfirmImport)
	router.POST("/api/v1/collections/:id/refresh-preview", list.RefreshPreview)
	router.POST("/api/v1/collections/:id/apply-refresh", list.ApplyRefresh)
	router.DELETE("/api/v1/collections/:id", list.Delete)
	router.GET("/images/covers/:kind/:id/:version", images.StoredCover(db))
	router.GET("/api/v1/consumption/summary", func(c *gin.Context) {
		c.JSON(200, gin.H{"success": true, "data": gin.H{"counts": gin.H{"inbox": 0}}})
	})
	return router
}

func seedCollageCollection(t *testing.T, db *gorm.DB, name string, sources ...string) uint {
	t.Helper()
	c := models.EpisodeCollection{SourcePlatform: "xiaoyuzhoufm", ExternalID: name, Title: name,
		Description: "由不同播客单集组成，涵盖文化、科学和城市生活。",
		SourceURL:   "https://www.xiaoyuzhoufm.com/collection/episode/example", TotalKnown: true}
	require.NoError(t, db.Create(&c).Error)
	for index, url := range sources {
		row := models.EpisodeCollectionItem{CollectionID: c.ID, Position: index,
			ExternalEpisodeID: fmt.Sprintf("episode-%d", index), EpisodeTitle: "一期播客"}
		if index == 1 {
			row.PodcastCoverURL = url
		} else {
			row.ImageURL = url
		}
		require.NoError(t, db.Create(&row).Error)
	}
	return c.ID
}

func collageRequest(router http.Handler, method, path string, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	router.ServeHTTP(recorder, req)
	return recorder
}

func preparedCollage(t *testing.T, router http.Handler, id uint, state string) collectionCollageView {
	t.Helper()
	var views struct {
		Data map[uint]collectionCollageView
	}
	require.Eventually(t, func() bool {
		r := collageRequest(router, "GET", fmt.Sprintf("/api/v1/collections/cover-status?ids=%d", id), "")
		return r.Code == 200 && json.Unmarshal(r.Body.Bytes(), &views) == nil && views.Data[id].State == state && views.Data[id].URL != ""
	}, 15*time.Second, 20*time.Millisecond)
	return views.Data[id]
}

func testCoverJPEG(t *testing.T, seed int) []byte {
	t.Helper()
	const size = 280
	canvas := image.NewRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if seed < 3 {
				c := uint8(25)
				palette := [3]color.RGBA{{224, c, c, 255}, {c, 200, c, 255}, {c, c, 224, 255}}
				canvas.SetRGBA(x, y, palette[seed])
				continue
			}
			r := uint8((x/8*17 + y/15*3 + seed*31) % 255)
			g := uint8((y/6*3 + x/18*18 + seed*19) % 255)
			b := uint8((y/11*14 + x/12*9 + seed*51) % 255)
			if (x-size/2)*(x-size/2)+(y-size/2)*(y-size/2) < 72*72 {
				r, g, b = b, r, g
			}
			canvas.SetRGBA(x, y, color.RGBA{r, g, b, 255})
		}
	}
	var result bytes.Buffer
	require.NoError(t, jpeg.Encode(&result, canvas, &jpeg.Options{Quality: 88}))
	return result.Bytes()
}

func jpegResponse(data []byte) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"image/jpeg"}},
		ContentLength: int64(len(data)), Body: io.NopCloser(bytes.NewReader(data))}
}

func TestCollectionCollagesReusesVersionAndPreservesSelection(t *testing.T) {
	db := collageTestDB(t)
	id := seedCollageCollection(t, db, "原顺序",
		"https://covers.example.com/red", "https://covers.example.com/green", "",
		"https://covers.example.com/blue", "https://covers.example.com/fifth")
	seedCollageCollection(t, db, "无封面", "", "", "", "", "https://covers.example.com/fifth")
	images := NewImageHandler()
	colors := map[string][]byte{"/red": testCoverJPEG(t, 0), "/green": testCoverJPEG(t, 1), "/blue": testCoverJPEG(t, 2)}
	var fetched, unexpected atomic.Int32
	images.coverClient.Transport = imageRoundTripper(func(req *http.Request) (*http.Response, error) {
		fetched.Add(1)
		data, ok := colors[req.URL.Path]
		if !ok {
			unexpected.Add(1)
		}
		return jpegResponse(data), nil
	})
	cache := t.TempDir()
	service := collection.NewService(db)
	router := collageTestRoutes(service, images, db, cache)
	r := collageRequest(router, "GET", "/api/v1/collections", "")
	require.Equal(t, 200, r.Code)
	require.Contains(t, r.Body.String(), `"state":"empty"`)

	cover := preparedCollage(t, router, id, "ready")
	require.Equal(t, int32(3), fetched.Load())
	require.Len(t, cover.Colors, 3)
	for i, expected := range [][3]int{{224, 25, 25}, {25, 200, 25}, {25, 25, 224}} {
		var channels [3]int
		_, err := fmt.Sscanf(cover.Colors[i], "#%2x%2x%2x", &channels[0], &channels[1], &channels[2])
		require.NoError(t, err)
		for j, channel := range channels {
			require.InDelta(t, expected[j], channel, 3, "JPEG rounding may vary by a few values")
		}
	}
	require.Zero(t, unexpected.Load())
	img := collageRequest(router, "GET", cover.URL, "")
	require.Equal(t, 200, img.Code)
	require.Equal(t, "private, max-age=86400, immutable", img.Header().Get("Cache-Control"))
	raster, err := jpeg.Decode(img.Body)
	require.NoError(t, err)
	require.Equal(t, image.Rect(0, 0, 204, 204), raster.Bounds())
	r1, g1, b1, _ := raster.At(48, 148).RGBA()
	r2, g2, b2, _ := raster.At(153, 48).RGBA()
	r3, g3, b3, _ := raster.At(153, 153).RGBA()
	require.True(t, r1 > 4*g1 && r1 > 4*b1)
	require.True(t, g2 > 4*r2 && g2 > 4*b2)
	require.True(t, b3 > 4*r3 && b3 > 4*g3)

	reopened := collageTestRoutes(service, images, db, cache)
	require.Equal(t, cover, preparedCollage(t, reopened, id, "ready"))
	require.Equal(t, int32(3), fetched.Load())
	require.Equal(t, 200, collageRequest(reopened, "DELETE", fmt.Sprintf("/api/v1/collections/%d", id), "").Code)
	deleted := collageRequest(reopened, "GET", cover.URL, "")
	require.Equal(t, 404, deleted.Code)
	require.Equal(t, "no-store", deleted.Header().Get("Cache-Control"))
	require.NotContains(t, collageRequest(reopened, "GET", "/api/v1/collections", "").Body.String(), "原顺序")
}

func TestCollectionListCompactCoverFields(t *testing.T) {
	db := collageTestDB(t)
	sources := []string{"https://covers.example.com/first", "https://covers.example.com/second"}
	readyID := seedCollageCollection(t, db, "测试清单已制图", sources...)
	pendingID := seedCollageCollection(t, db, "测试清单待制图", sources...)
	staleID := seedCollageCollection(t, db, "测试清单封面旧版", sources...)
	partialID := seedCollageCollection(t, db, "测试清单封面不完整", sources...)
	emptyID := seedCollageCollection(t, db, "测试清单无封面")
	service := collection.NewService(db)
	cache := NewCollectionCollages(service, NewImageHandler(), t.TempDir())
	image := testCoverJPEG(t, 0)
	colors := []string{"#e01919", "#e01919"}
	version := collageSourceVersion(sources)
	require.NoError(t, cache.save(readyID, version, image, colors, true))
	require.NoError(t, cache.save(staleID, collageSourceVersion(sources[:1]), image, colors, true))
	require.NoError(t, cache.save(partialID, version, image, colors, false))
	// Hold pending work at its current state so the two responses use identical cover data.
	for _, id := range []uint{pendingID, staleID, partialID} {
		cache.active[id] = true
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/v1/collections", NewCollectionHandler(service).WithCollages(cache).List)
	legacyRouter := gin.New()
	legacyRouter.GET("/api/v1/collections", NewCollectionHandler(service).List)

	list := func(handler http.Handler, query string) []map[string]json.RawMessage {
		t.Helper()
		response := collageRequest(handler, http.MethodGet, "/api/v1/collections"+query, "")
		require.Equal(t, http.StatusOK, response.Code)
		var body struct {
			Data []map[string]json.RawMessage
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		return body.Data
	}

	legacy := list(router, "")
	compact := list(router, "?cover_fields=compact")
	require.Len(t, legacy, 5)
	require.Len(t, compact, len(legacy))
	states := map[uint]string{readyID: "ready", pendingID: "pending", staleID: "pending", partialID: "pending", emptyID: "empty"}
	for index, fullRow := range legacy {
		var id uint
		var cover collectionCollageView
		require.NoError(t, json.Unmarshal(fullRow["id"], &id))
		require.NoError(t, json.Unmarshal(fullRow["cover_collage"], &cover))
		require.Equal(t, states[id], cover.State)
		require.Contains(t, fullRow, "covers")
		require.Contains(t, fullRow, "cover_item_ids")
		if id == staleID || id == partialID {
			require.NotEmpty(t, cover.URL, "pending collage can still display the previous image")
		}
		expected := make(map[string]json.RawMessage, len(fullRow))
		for key, value := range fullRow {
			if id == readyID && (key == "covers" || key == "cover_item_ids") {
				continue
			}
			expected[key] = value
		}
		require.Equal(t, expected, compact[index])
	}
	require.Equal(t, legacy, list(router, "?cover_fields=unrecognized"))
	require.Equal(t, list(legacyRouter, ""), list(legacyRouter, "?cover_fields=compact"))

	readyQuery := "?search=%E5%B7%B2%E5%88%B6%E5%9B%BE"
	matches := list(router, readyQuery+"&cover_fields=compact")
	require.Len(t, matches, 1)
	require.NotContains(t, matches[0], "covers")
	require.NotContains(t, matches[0], "cover_item_ids")
	require.Equal(t, list(router, readyQuery)[0]["cover_collage"], matches[0]["cover_collage"])
}

func TestCollectionCollagesDiscardsLateWorkAndRejectsPrivateSources(t *testing.T) {
	db := collageTestDB(t)
	id := seedCollageCollection(t, db, "待更新", "https://covers.example.com/slow", "http://127.0.0.1/private")
	images := NewImageHandler()
	started, release := make(chan struct{}), make(chan struct{})
	var private atomic.Bool
	red, green := testCoverJPEG(t, 0), testCoverJPEG(t, 1)
	images.coverClient.Transport = imageRoundTripper(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/slow":
			close(started)
			select {
			case <-release:
			case <-req.Context().Done():
			}
			return jpegResponse(red), nil
		case "/new":
			return jpegResponse(green), nil
		default:
			private.Store(true)
			return nil, fmt.Errorf("unexpected request")
		}
	})
	router := collageTestRoutes(collection.NewService(db), images, db, t.TempDir())
	require.Equal(t, 200, collageRequest(router, "GET", "/api/v1/collections", "").Code)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("cover preparation did not start")
	}
	require.NoError(t, db.Model(&models.EpisodeCollectionItem{}).
		Where("collection_id = ? AND position = 0", id).Update("image_url", "https://covers.example.com/new").Error)
	close(release)
	cover := preparedCollage(t, router, id, "pending")
	r := collageRequest(router, "GET", cover.URL, "")
	require.Equal(t, 200, r.Code)
	require.Equal(t, "no-store", r.Header().Get("Cache-Control"))
	img, err := jpeg.Decode(r.Body)
	require.NoError(t, err)
	redPixel, greenPixel, _, _ := img.At(45, 105).RGBA()
	require.Greater(t, greenPixel, 4*redPixel, "late red image must not replace new green image")
	require.False(t, private.Load())
}

type collageFixtureSource func() string

func (f collageFixtureSource) FetchCollectionPage(context.Context, string) ([]byte, error) {
	return []byte(f()), nil
}

type collageCollectionSource struct {
	body string
}

func (s *collageCollectionSource) FetchCollectionPage(context.Context, string) ([]byte, error) {
	return []byte(s.body), nil
}

func TestCollectionCollagesFollowsImportAndRefresh(t *testing.T) {
	db := collageTestDB(t)
	const externalID = "6a20323b78a52c96d821a769"
	source := &collageCollectionSource{}
	setSource := func(imageKey string) {
		source.body = fmt.Sprintf(`<script id="__NEXT_DATA__">{"props":{"pageProps":{"collection":{
			"id":%q,"title":"导入与刷新","targetType":"EPISODE","target":[
			{"type":"EPISODE","eid":"episode-a","title":"第一集",
			"image":{"picUrl":"https://covers.example.com/%s"},"podcast":{"title":"节目"}}
			]}}}}</script>`, externalID, imageKey)
	}
	setSource("original")
	images := NewImageHandler()
	var recovered atomic.Bool
	red, blue := testCoverJPEG(t, 0), testCoverJPEG(t, 2)
	images.coverClient.Transport = imageRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/original" {
			return jpegResponse(red), nil
		}
		if !recovered.Load() {
			return jpegResponse([]byte("invalid raster")), nil
		}
		return jpegResponse(blue), nil
	})
	router := collageTestRoutes(collection.NewServiceWithFetcher(db, source), images, db, t.TempDir())
	preview := collageRequest(router, "POST", "/api/v1/collections/preview",
		fmt.Sprintf(`{"url":"https://www.xiaoyuzhoufm.com/collection/episode/%s"}`, externalID))
	var token struct {
		Data struct {
			PreviewID string `json:"preview_id"`
			Revision  int    `json:"base_revision"`
		}
	}
	require.Equal(t, 200, preview.Code, preview.Body.String())
	require.NoError(t, json.Unmarshal(preview.Body.Bytes(), &token))
	result := collageRequest(router, "POST", "/api/v1/collections", fmt.Sprintf(`{"preview_id":%q}`, token.Data.PreviewID))
	require.Equal(t, 200, result.Code, result.Body.String())
	var imported struct{ Data collection.ImportResult }
	require.NoError(t, json.Unmarshal(result.Body.Bytes(), &imported))
	id := imported.Data.CollectionID
	original := preparedCollage(t, router, id, "ready")

	setSource("changed")
	refresh := collageRequest(router, "POST", fmt.Sprintf("/api/v1/collections/%d/refresh-preview", id), "")
	require.Equal(t, 200, refresh.Code, refresh.Body.String())
	require.NoError(t, json.Unmarshal(refresh.Body.Bytes(), &token))
	p := fmt.Sprintf(`{"preview_id":%q,"base_revision":%d}`, token.Data.PreviewID, token.Data.Revision)
	final := collageRequest(router, "POST", fmt.Sprintf("/api/v1/collections/%d/apply-refresh", id), p)
	require.Equal(t, 200, final.Code, final.Body.String())

	pending := preparedCollage(t, router, id, "pending")
	require.NotEqual(t, original.ExpectedVersion, pending.ExpectedVersion)
	require.Equal(t, original.URL, pending.URL, "failed refresh keeps the same collection's working image")
	recovered.Store(true)
	ready := preparedCollage(t, router, id, "ready")
	require.NotEqual(t, original.URL, ready.URL)
	require.Equal(t, pending.ExpectedVersion, ready.ExpectedVersion)
	require.Equal(t, 404, collageRequest(router, "GET", original.URL, "").Code)
	require.Equal(t, 200, collageRequest(router, "GET", ready.URL, "").Code)

	for _, model := range []any{&models.Podcast{}, &models.Episode{}, &models.EpisodeTriageDecision{}} {
		var count int64
		require.NoError(t, db.Model(model).Count(&count).Error)
		require.Zero(t, count, "collection art must not touch the personal library")
	}
}

// An opt-in loopback fixture for browser comparisons against the production
// build. It uses the real collection routes and a deterministic image origin.
func TestServeCollectionCoverFixture(t *testing.T) {
	addr := os.Getenv("MP_COLLAGE_FIXTURE_ADDR")
	if addr == "" {
		t.Skip("browser fixture is opt-in")
	}
	db := collageTestDB(t)
	words := strings.Fields("科技 科幻 历史 阅读 戏剧 职场 女性 建筑 音乐 世界 体育 亲子 海外 智能 城市 人物 电影 故事 财经 料理 自然 艺术 节目 研究 工程 设计 旅行 教育")
	assets := make(map[string][]byte)
	for i := range 16 {
		assets[fmt.Sprintf("/%d.jpg", i)] = testCoverJPEG(t, i+3)
	}
	for i, word := range words {
		urls := make([]string, 0, 4)
		for n := range 4 {
			urls = append(urls, fmt.Sprintf("https://covers.example.com/%d.jpg", (i*3+n)%len(assets)))
		}
		seedCollageCollection(t, db, word+"里的陌生世界与熟悉日常", urls...)
	}
	images := NewImageHandler()
	images.coverClient.Transport = imageRoundTripper(func(req *http.Request) (*http.Response, error) {
		data, ok := assets[req.URL.Path]
		if !ok {
			return nil, fmt.Errorf("unknown fixture image")
		}
		return jpegResponse(data), nil
	})
	cache := t.TempDir()
	if os.Getenv("MP_COLLAGE_FIXTURE_BASELINE") == "1" {
		cache = ""
	}
	var sourceCalls atomic.Int32
	browserSource := collageFixtureSource(func() string {
		image := sourceCalls.Add(1)
		return fmt.Sprintf(`<script id="__NEXT_DATA__">{"props":{"pageProps":{"collection":{
			"id":"6a20323b78a52c96d821a769","title":"验收用单集清单","targetType":"EPISODE","target":[
			{"type":"EPISODE","eid":"browser-episode-a","title":"第一集",
			"image":{"picUrl":"https://covers.example.com/%d.jpg"},"podcast":{"title":"验收节目"}}
			]}}}}</script>`, image%16)
	})
	router := collageTestRoutes(collection.NewServiceWithFetcher(db, browserSource), images, db, cache)
	listener, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	t.Logf("fixture listening on %s", listener.Addr())
	server := &http.Server{Handler: router, ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := context.WithTimeout(context.Background(), 45*time.Minute)
	defer stop()
	go func() {
		<-ctx.Done()
		_ = server.Close()
	}()
	require.ErrorIs(t, server.Serve(listener), http.ErrServerClosed)
}
