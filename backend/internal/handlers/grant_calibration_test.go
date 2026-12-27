package handlers

import (
	"context"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"magicpodcast/internal/aibudget"
	"magicpodcast/internal/database"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func grantDB(t *testing.T) *gorm.DB {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "isolated.db")+"?_busy_timeout=5000&_journal_mode=WAL"), &gorm.Config{})
	require.NoError(t, err)
	conn, _ := db.DB()
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, database.ApplyMigrations(db))
	return db
}
func TestGrantAdminOnlyExplicitCalibration(t *testing.T) {
	db := grantDB(t)
	a := &grantAdmin{ledger: aibudget.Ledger{DB: db, Org: "org-test", Project: "proj_test"}, secret: strings.Repeat("x", 32)}
	r := gin.New()
	a.register(r.Group("/api/v1"))
	call := func(post bool, key, body string, status int) string {
		path, method := "/api/v1/admin/grant", "GET"
		if post {
			method = "POST"
			path += "/calibrate"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-MagicPodcast-Admin", key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		return w.Body.String()
	}
	call(false, "", "", 403)
	call(true, "", "", 403)
	call(true, a.secret, `{"remaining":999}`, 400)
	require.Contains(t, call(false, a.secret, "", 200), `"snapshot":null`)
	a.lock.Lock()
	call(true, a.secret, "", 409)
	a.lock.Unlock()
	const ok = `{"remaining":"29","expires":"2099-01-01T00:00:00+08:00"}`
	for _, bad := range []string{"", "-1", "1e2", "0.0000001", "NaN", "29."} {
		call(true, a.secret, strings.Replace(ok, "29", bad, 1), 400)
	}
	call(true, a.secret, strings.Replace(ok, "+08:00", "", 1), 400)
	call(true, a.secret, strings.Replace(ok, "2099", "2000", 1), 400)
	call(true, a.secret, strings.Replace(ok, "{", `{"verified":true,`, 1), 400)
	require.Contains(t, call(true, a.secret, ok, 200), `"Manual":true`)
	require.Contains(t, call(true, a.secret, ok, 200), `"Available":28710000`)
	call(true, a.secret, strings.Replace(ok, "2099", "2100", 1), 409)
	time.Sleep(2 * time.Millisecond)
	require.Contains(t, call(true, a.secret, strings.Replace(ok, "29", "12", 1), 200), `"Available":11710000`)
	call(true, a.secret, ok, 409)
	require.Contains(t, call(false, a.secret, "", 200), `"Remaining":12000000`)
	for _, invalid := range []string{"101", "-1", "1.5", `"99"`} {
		call(true, a.secret, strings.Replace(ok, "{", `{"budgetPercent":`+invalid+",", 1), 400)
	}
	var g aibudget.Grant
	require.NoError(t, db.Table("ai_grants").Take(&g).Error)
	require.False(t, g.Verified)
	stamp, err := a.ledger.Latest(context.Background())
	require.NoError(t, err)
	time.Sleep(2 * time.Millisecond)
	body := strings.Replace(ok, "29", "12", 1)
	changed := strings.Replace(body, "{", fmt.Sprintf(`{"previousObserved":%d,"budgetPercent":90,`, stamp.Observed), 1)
	require.Contains(t, call(true, a.secret, changed, 200), `"Ceiling":26100000`)
	require.Contains(t, call(true, a.secret, strings.Replace(changed, `"budgetPercent":90,`, `"budgetPercent":100,`, 1), 409), "budget_changed")
	require.Contains(t, call(false, a.secret, "", 200), `"BudgetPercent":90`)
	require.ErrorIs(t, a.ledger.Reserve(context.Background(), aibudget.Request{Grant: g.ID, ID: "test", Step: "test", Model: "gpt-6.1-terra", InputLimit: 100, OutputLimit: 100}), aibudget.ErrDenied)
}

// Explicit integration harness for a loopback-only temporary ledger.
// No production DB, scheduler, subscriptions or model clients are initialized.
func TestGrantBrowserHarness(t *testing.T) {
	if os.Getenv("MP_GRANT_BROWSER_TEST") != "1" {
		t.Skip("opt in")
	}
	r := gin.New()
	db := grantDB(t)
	a := grantAdmin{ledger: aibudget.Ledger{DB: db, Org: "org-test", Project: "proj_test", TrialKey: "fake"}, secret: os.Getenv("MAGICPODCAST_GRANT_ADMIN_TOKEN")}
	a.register(r.Group("/api/v1"))
	registerCandidateFixture(t, r, db)
	srv := &http.Server{Addr: "127.0.0.1:18149", Handler: r, ReadHeaderTimeout: 3 * time.Second}
	go func() { time.Sleep(3 * time.Minute); _ = srv.Close() }()
	require.ErrorIs(t, srv.ListenAndServe(), http.ErrServerClosed)
}

func TestGrantAdminStopWithoutReader(t *testing.T) {
	a := &grantAdmin{ledger: aibudget.Ledger{DB: grantDB(t), Org: "org-test", Project: "proj_test"}, secret: strings.Repeat("x", 32)}
	r := gin.New()
	a.register(r.Group("/api/v1"))
	for _, tc := range []struct {
		token, site string
		status      int
	}{{"", "", 403}, {a.secret, "cross-site", 400}, {a.secret, "same-origin", 200}, {a.secret, "same-origin", 200}} {
		req := httptest.NewRequest("POST", "/api/v1/admin/grant/stop", nil)
		req.Header.Set("X-MagicPodcast-Admin", tc.token)
		req.Header.Set("Sec-Fetch-Site", tc.site)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, tc.status, w.Code)
		st, err := a.ledger.Stops(context.Background())
		require.NoError(t, err)
		require.Equal(t, tc.status == 200, st.Operator)
	}
}
