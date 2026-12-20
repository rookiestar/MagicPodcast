package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"magicpodcast/internal/aibudget"
)

// 本机回环管理监听（#732）：免管理口令，但保留 Host 限定、
// 预检强制（自定义头）、CORS 读取限制与请求形态校验。
func localGrantHandler(t *testing.T) (*grantAdmin, *gin.Engine) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := grantDB(t)
	a := &grantAdmin{ledger: aibudget.Ledger{DB: db, Org: "org-test", Project: "proj_test"}, secret: strings.Repeat("x", 32), local: true}
	r := gin.New()
	r.Use(a.localAccessGuard)
	a.register(r.Group("/api/v1"))
	return a, r
}

func localRequest(r *gin.Engine, method, path, host, origin string, localHeader bool, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if localHeader {
		req.Header.Set("X-MagicPodcast-Local", "1")
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestGrantLocalAllowsWithoutToken(t *testing.T) {
	_, r := localGrantHandler(t)
	w := localRequest(r, "GET", "/api/v1/admin/grant", "127.0.0.1:18093", "", false, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"snapshot":null`)
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	// POST 校准同样免口令（合法载荷）
	const ok = `{"remaining":"29","expires":"2099-01-01T00:00:00+08:00"}`
	time.Sleep(2 * time.Millisecond)
	w = localRequest(r, "POST", "/api/v1/admin/grant/calibrate", "localhost:18093", "", true, ok)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"Manual":true`)
}

func TestGrantLocalRejectsForeignHost(t *testing.T) {
	_, r := localGrantHandler(t)
	// DNS 重绑定：Host 指向攻击者域名
	w := localRequest(r, "GET", "/api/v1/admin/grant", "evil.example.com", "", false, "")
	require.Equal(t, http.StatusForbidden, w.Code)
	// LAN 来源伪装的 Host 同样拒绝
	w = localRequest(r, "GET", "/api/v1/admin/grant", "192.168.1.5:18093", "", false, "")
	require.Equal(t, http.StatusForbidden, w.Code)
}

func TestGrantLocalRequiresLocalHeaderForMutations(t *testing.T) {
	_, r := localGrantHandler(t)
	// 无自定义头的变更请求（本地恶意网页的 no-cors 简单请求形态）拒绝
	const ok = `{"remaining":"29","expires":"2099-01-01T00:00:00+08:00"}`
	w := localRequest(r, "POST", "/api/v1/admin/grant/calibrate", "127.0.0.1:18093", "", false, ok)
	require.Equal(t, http.StatusForbidden, w.Code)
	w = localRequest(r, "POST", "/api/v1/admin/grant/stop", "127.0.0.1:18093", "", false, "")
	require.Equal(t, http.StatusForbidden, w.Code)
	// 带自定义头 → 放行
	w = localRequest(r, "POST", "/api/v1/admin/grant/stop", "127.0.0.1:18093", "", true, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}

func TestGrantLocalCrossSiteWithHeaderAccepted(t *testing.T) {
	_, r := localGrantHandler(t)
	// 页面端口 → 监听端口在本机属跨源：Sec-Fetch-Site=cross-site 但
	// 携带自定义头（已通过预检）的变更请求正是真实页面的形态，放行；
	// 无自定义头的同形态请求在上一用例已被拒绝。
	req := httptest.NewRequest("POST", "/api/v1/admin/grant/stop", nil)
	req.Host = "127.0.0.1:18093"
	req.Header.Set("X-MagicPodcast-Local", "1")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
}

func TestGrantLocalCORSGating(t *testing.T) {
	_, r := localGrantHandler(t)
	// 回环来源：预检放行并回显许可
	w := localRequest(r, "OPTIONS", "/api/v1/admin/grant", "127.0.0.1:18093", "http://127.0.0.1:18089", false, "")
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Equal(t, "http://127.0.0.1:18089", w.Header().Get("Access-Control-Allow-Origin"))
	require.Contains(t, w.Header().Get("Access-Control-Allow-Headers"), "X-MagicPodcast-Local")
	// 非回环来源：预检拒绝、响应不带许可
	w = localRequest(r, "OPTIONS", "/api/v1/admin/grant", "127.0.0.1:18093", "https://rookiestar.cn", false, "")
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
	// 非回环来源的普通 GET：可执行但响应不带 CORS 许可（浏览器不可读）
	w = localRequest(r, "GET", "/api/v1/admin/grant", "127.0.0.1:18093", "https://rookiestar.cn", false, "")
	require.Equal(t, http.StatusOK, w.Code)
	require.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
}

func TestGrantLocalStillReportsUnconfigured(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := grantDB(t)
	// 本机监听不放宽配置要求：无 org/project 时仍如实报未配置
	a := &grantAdmin{ledger: aibudget.Ledger{DB: db}, secret: "", local: true}
	r := gin.New()
	r.Use(a.localAccessGuard)
	a.register(r.Group("/api/v1"))
	w := localRequest(r, "GET", "/api/v1/admin/grant", "127.0.0.1:18093", "", false, "")
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "unconfigured")
}

func TestLocalPortHandler(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/v1/admin/grant/local-port", LocalPortHandler(18093))
	req := httptest.NewRequest("GET", "/api/v1/admin/grant/local-port", nil)
	req.Host = "127.0.0.1"
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, `{"port":18093}`, w.Body.String())
	// 未启用（0）如实公示，前端据此回退口令模式
	r2 := gin.New()
	r2.GET("/api/v1/admin/grant/local-port", LocalPortHandler(0))
	w2 := httptest.NewRecorder()
	r2.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x", nil))
	_ = w2
	w3 := httptest.NewRecorder()
	r2.ServeHTTP(w3, httptest.NewRequest("GET", "/api/v1/admin/grant/local-port", nil))
	require.JSONEq(t, `{"port":0}`, w3.Body.String())
}
