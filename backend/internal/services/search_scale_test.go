package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
)

func TestSearchScale802(t *testing.T) {
	if os.Getenv("MP802_SCALE") == "" {
		t.Skip("isolated performance exercise")
	}
	s := newSearchServiceForAllEquivalenceTest(t)

	require.NoError(t, s.db.Exec("ALTER TABLE episodes ADD COLUMN discovery_recent_ms integer").Error)
	require.NoError(t, s.db.Exec(models.EpisodeDiscoveryRecentIndexSQL).Error)
	require.NoError(t, s.db.Exec("UPDATE podcasts SET is_subscribed=1").Error)
	home := NewDiscoveryService(s.db)
	for _, size := range []int{26340, 79020} {
		require.NoError(t, s.db.Exec(`WITH RECURSIVE nums(n) AS (SELECT (SELECT max(id)+1 FROM episodes) UNION ALL SELECT n+1 FROM nums WHERE n<?)
 INSERT INTO episodes(id,podcast_id,title,guid,show_notes) SELECT n,1,'访谈'||n,'scale'||n,?||CASE WHEN n%5=0 THEN 'daily AI 科技 podcast 人工智能' ELSE '其他' END FROM nums`, size, strings.Repeat("这是一段访谈 关于科学、文化、经济。", 40)).Error)
		require.NoError(t, s.db.Exec("UPDATE episodes SET discovery_recent_ms=?", time.Now().UnixMilli()).Error)
		path := filepath.Join(t.TempDir(), "isolated.sqlite")
		require.NoError(t, s.db.Exec("VACUUM INTO ?", path).Error)
		reader, err := database.OpenSearchReader(path)
		require.NoError(t, err)
		pool, err := reader.DB()
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, pool.Close()) })
		search := NewSearchServiceWithDB(reader, defaultSearchConfig())
		for _, word := range []string{"AI", "podcast", "科技", "人工智能", "AI科技", "AI!", "daily", "无结果文本"} {
			samples := []time.Duration{}
			var reads []time.Duration
			for n := 0; n < 20; n++ {
				start := time.Now()
				// Issue a separate five-item read while the search holds a snapshot.
				type recentSample struct {
					latency time.Duration
					err     error
				}
				recent := make(chan recentSample, 1)
				go func() {
					time.Sleep(120 * time.Millisecond)
					started := time.Now()
					items, err := home.ListRecentCandidateSummaries(5)
					if err == nil && len(items) != 5 {
						err = fmt.Errorf("recent results: %d", len(items))
					}
					recent <- recentSample{time.Since(started), err}
				}()
				result, err := search.Search(SearchRequest{Query: word, Type: "episodes", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20, SkipTotals: true})
				elapsed := time.Since(start)
				homeRead := <-recent
				require.NoError(t, homeRead.err)
				reads = append(reads, homeRead.latency)
				require.NoError(t, err)
				if word == "无结果文本" || word == "AI!" {
					require.Empty(t, result.Episodes)
				} else {
					require.Len(t, result.Episodes, 20)
				}
				samples = append(samples, elapsed)
			}
			sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
			sort.Slice(reads, func(i, j int) bool { return reads[i] < reads[j] })
			t.Log(size, word, "p95", samples[18], "max", samples[19], "parallel-read", reads[18])
		}
	}
}

func TestSearchFastRankingMatchesFullNormalization(t *testing.T) {
	cfg := defaultSearchConfig()
	for _, query := range []string{"AI科技", "科技", "AI 科技", "AI\t科技", "Ai　科技", "AI  科技", "AI科技 科技", "2026话题", "AI科技科技", "AI人工智能"} {
		for _, title := range []string{"科技", "AI 科技", "AI科技 访谈", "访谈"} {
			for _, notes := range []string{"", "科技科技", "AI 科技", "AI\t科技 aI科技", "科技AI科技科技", "2AI  科技", "ai人工智能", "2026 话题", "Aİ科技", "AI科技 AI   科技", "AI　科技ai科技", "aI  科技", "AI\n科技", "Aİ 科技"} {
				raw := calculateEpisodeRelevanceRaw(normalizeSearchText(title), normalizeSearchText(notes), normalizeSearchText(query), cfg)
				want := searchTitlePriority(title, query, raw, strings.Contains(strings.ToLower(notes), strings.ToLower(query)))
				require.Equal(t, want, calculateEpisodeRelevance(title, notes, query, cfg), query, title, notes)
			}
		}
	}
}

// The runtime search reader is opened independently from the writer that
// migrated the schema. Its first mixed request initializes both related
// models on a fresh ORM cache. Exercise that path under go test -race.
func TestSearchAllFreshReader(t *testing.T) {
	fixture := newSearchServiceForAllEquivalenceTest(t)
	path := filepath.Join(t.TempDir(), "fresh.sqlite")
	require.NoError(t, fixture.db.Exec("VACUUM INTO ?", path).Error)
	reader, err := database.OpenSearchReader(path)
	require.NoError(t, err)
	pool, err := reader.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	service := NewSearchServiceWithDB(reader, defaultSearchConfig())
	for _, word := range []string{"podcast", "AI", "podcast"} {
		result, err := service.SearchContext(t.Context(), SearchRequest{Query: word, Type: "all", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20, SkipTotals: true})
		require.NoError(t, err)
		if word == "podcast" {
			require.NotEmpty(t, result.Podcasts)
			require.NotEmpty(t, result.Episodes)
		}
	}
}

func TestSearchCancelReleasesConnection(t *testing.T) {
	service := newSearchServiceForAllEquivalenceTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := SearchRequest{Query: "AI", Type: "episodes", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20, SkipTotals: true}
	_, err := service.SearchContext(ctx, req)
	require.ErrorIs(t, err, context.Canceled)
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	_, err = service.SearchContext(ctx, req)
	require.NoError(t, err)
}

func TestSearchReaderReopensAndSeesWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reader #802.sqlite")
	writer, err := gorm.Open(sqlite.Open(path+"?_journal_mode=WAL"), &gorm.Config{})
	require.NoError(t, err)
	sqlWriter, err := writer.DB()
	require.NoError(t, err)
	defer sqlWriter.Close()
	require.NoError(t, writer.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	require.NoError(t, writer.Exec("INSERT INTO podcasts(id,title,feed_url)VALUES(1,'Sample','https://fixture.invalid/rss')").Error)
	require.NoError(t, writer.Exec("INSERT INTO episodes(id,podcast_id,title,guid,show_notes)VALUES(1,1,'First','persisted','hidden')").Error)
	reader, err := database.OpenSearchReader(path)
	require.NoError(t, err)
	pool, err := reader.DB()
	require.NoError(t, err)
	defer pool.Close()
	svc := NewSearchServiceWithDB(reader, defaultSearchConfig())
	req := SearchRequest{Query: "AI", Type: "episodes", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20}
	for _, total := range []int{0, 1, 0} {
		resp, err := svc.SearchContext(t.Context(), req)
		require.NoError(t, err)
		require.Len(t, resp.Episodes, total)
		var readOnly int
		require.NoError(t, pool.QueryRow("PRAGMA query_only").Scan(&readOnly))
		require.Equal(t, 1, readOnly)
		var n int64
		err = pool.QueryRow("PRAGMA mmap_size").Scan(&n)
		if !errors.Is(err, sql.ErrNoRows) {
			require.NoError(t, err)
			var disabled int
			require.NoError(t, pool.QueryRow("SELECT count(*) FROM pragma_compile_options WHERE compile_options='MAX_MMAP_SIZE=0'").Scan(&disabled))
			if disabled == 0 {
				require.Positive(t, n)
				require.LessOrEqual(t, n, int64(512<<20))
			}
		}
		_, err = pool.Exec("UPDATE episodes SET title='wrong'")
		require.Error(t, err)
		if total == 0 {
			require.NoError(t, writer.Exec("UPDATE episodes SET show_notes='MAINTAIN' WHERE id=1").Error)
		} else {
			require.NoError(t, writer.Exec("UPDATE episodes SET show_notes='hidden' WHERE id=1").Error)
		}
		pool.SetMaxIdleConns(0)
		pool.SetMaxIdleConns(1)
	}
	var title string
	require.NoError(t, sqlWriter.QueryRow("SELECT title FROM episodes WHERE id=1").Scan(&title))
	require.Equal(t, "First", title)
}
