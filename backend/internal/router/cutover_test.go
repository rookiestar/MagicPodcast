package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/services"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestCutoverDuringHomepageSnapshot(t *testing.T) {
	configureReviewRouter(t)
	path := filepath.Join(t.TempDir(), "cutover.sqlite")
	db, err := gorm.Open(sqlite.Open(path+"?_journal_mode=WAL"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	require.NoError(t, database.ApplyMigrations(db))
	database.SetTestDB(db)
	defer database.ResetDB()
	reader, err := database.OpenReadOnly(path)
	require.NoError(t, err)
	readerPool, err := reader.DB()
	require.NoError(t, err)
	defer readerPool.Close()
	require.Error(t, reader.Exec("DELETE FROM reports WHERE 0").Error)
	r := SetupRouter(WithReportReader(reader))

	// Pause the actual report transaction after it acquires its connection.
	entered, resume := make(chan struct{}), make(chan struct{})
	hold := func(tx *gorm.DB) {
		if tx.Statement.Table == "reports" {
			select {
			case <-entered:
				return
			default:
				close(entered)
			}
			<-resume
		}
	}
	for _, d := range []*gorm.DB{db, reader} {
		require.NoError(t, d.Callback().Query().Before("gorm:query").Register("test:hold_report", hold))
	}
	done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/discovery/reports?view=initial", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		done <- w.Code
	}()
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	// Bound the baseline failure even on an old handler ignoring cancellation.
	safety := time.AfterFunc(3*time.Second, release)
	defer safety.Stop()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("report snapshot did not start")
	}
	for _, route := range []string{"/ready", "/api/v1/consumption/summary", "/api/v1/discovery/candidates?view=summary&limit=5"} {
		req := httptest.NewRequest(http.MethodGet, route, nil)
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req.WithContext(ctx))
		err := ctx.Err()
		cancel()
		require.NoError(t, err, route)
		require.Equal(t, http.StatusOK, w.Code, route)
	}
	// A client that left while queued must not run a second report transaction.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = services.NewHomepageReportService(reader).WithContext(ctx).ListInitial()
	require.ErrorIs(t, err, context.Canceled)
	require.True(t, safety.Stop(), "another request waited for the snapshot to finish")
	release()
	require.Equal(t, http.StatusOK, <-done)
}
