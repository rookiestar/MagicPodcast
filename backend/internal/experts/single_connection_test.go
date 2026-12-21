package experts

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

// txPeople 模拟真实 personidentity.ListEpisodePeople：内部自带事务。
// 生产运行时 SQLite 连接池被钳制为 1，专家服务若在自身事务内再调用人物模块，
// 嵌套事务会等不到连接而自我死锁（#768 隔离栈实测）。
type txPeople struct {
	db *gorm.DB
}

func (f *txPeople) ListEpisodePeople(_ context.Context, episodeID uint) (personidentity.EpisodePeople, error) {
	var view personidentity.EpisodePeople
	err := f.db.Transaction(func(tx *gorm.DB) error {
		row := struct {
			SourceVersion string
		}{}
		if err := tx.Table("episodes").Select("'' AS source_version").Where("id = ?", episodeID).Scan(&row).Error; err != nil {
			return err
		}
		view = confirmedView("fixture-v1", personView(3, "李四", personidentity.StatusConfirmed, 1, 0))
		view.EpisodeID = episodeID
		return nil
	})
	return view, err
}

func (f *txPeople) ReliableSpeech(_ context.Context, _, _ uint) ([]personidentity.AttributionFact, error) {
	return []personidentity.AttributionFact{fact(2, 30_000, "样本发言。")}, nil
}

// TestCreateWithSingleConnectionAndTransactionalPeople 复现并钉住 pool=1 死锁。
func TestCreateWithSingleConnectionAndTransactionalPeople(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:singleconn_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(
		&models.Podcast{}, &models.Episode{},
		&models.Expert{}, &models.ExpertAlias{}, &models.ExpertAppearance{}, &models.ExpertOperation{},
	))
	podcast := models.Podcast{Title: "节目", XYZID: "x-sc", FeedURL: "f-sc"}
	require.NoError(t, db.Create(&podcast).Error)
	episode := models.Episode{PodcastID: podcast.ID, Title: "单集", GUID: "g-sc"}
	require.NoError(t, db.Create(&episode).Error)
	require.NoError(t, db.Model(&episode).Update("id", 1).Error)

	svc, err := NewService(db, &txPeople{db: db})
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := svc.Create(context.Background(), CreateRequest{
			DisplayName: "李四",
			Appearances: []AppearanceSeed{{EpisodeID: 1, PersonID: 3}},
		})
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		buf := make([]byte, 128<<10)
		n := runtime.Stack(buf, true)
		t.Fatalf("pool=1 且人物模块自带事务时建档死锁\n%s", buf[:n])
	}

	// 追加出场同样不得死锁。
	done = make(chan error, 1)
	go func() {
		detail, err := svc.Get(context.Background(), 1)
		if err != nil {
			done <- err
			return
		}
		_, err = svc.AddAppearances(context.Background(), detail.ID, []AppearanceSeed{{EpisodeID: 1, PersonID: 3}})
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		buf := make([]byte, 128<<10)
		n := runtime.Stack(buf, true)
		t.Fatalf("pool=1 追加出场死锁\n%s", buf[:n])
	}
}
