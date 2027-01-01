package services

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
	"magicpodcast/internal/testdb"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"path/filepath"
)

func TestConfiguredSearchDefersAuditUntilFirstSearch(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES(1,'Jeremy Stern','test')").Error)
	svc := NewConfiguredSearchService(db)
	for _, health := range svc.indexes {
		health.mu.RLock()
		idle := !health.running && health.checked.IsZero()
		health.mu.RUnlock()
		require.True(t, idle)
	}
	require.False(t, svc.canUseFTS(podcastSearchFTSTable, "Jeremy"))
	got, err := svc.Search(SearchRequest{Query: "Jeremy", Type: "podcasts", Page: 1, PageSize: 5, EpisodePage: 1, EpisodePageSize: 5})
	require.NoError(t, err)
	require.Len(t, got.Podcasts, 1)
	require.Eventually(t, func() bool {
		return svc.canUseFTS(episodeSearchFTSTable, "Jeremy") && svc.canUseFTS(podcastSearchFTSTable, "Jeremy")
	}, time.Second, 5*time.Millisecond)
}

func TestSearchMissingMaintenance(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES(1,'Jeremy Stern','test')").Error)
	service := NewSearchServiceWithDB(db, defaultSearchConfig())
	// Each index finishes its own background check before the trigger is dropped.
	require.Eventually(t, func() bool {
		return service.canUseFTS(episodeSearchFTSTable, "Jeremy") && service.canUseFTS(podcastSearchFTSTable, "Jeremy")
	}, time.Second, 5*time.Millisecond)
	require.True(t, service.canUseFTS(podcastSearchFTSTable, "Jeremy"))

	require.NoError(t, db.Exec("DROP TRIGGER episode_search_fts_ai").Error)
	require.NoError(t, db.Exec("INSERT INTO episodes(id,podcast_id,title,guid) VALUES(78454,1,'Birdwatching weekly','a'),(78463,1,'Jeremy Stern','b'),(78464,1,'Blackbirdwatching','c')").Error)
	require.False(t, service.canUseFTS(episodeSearchFTSTable, "Jeremy"))
	require.True(t, service.canUseFTS(podcastSearchFTSTable, "Jeremy"))
	for q, id := range map[string]uint{"birdwatching": 78454, "Jeremy Stern": 78463} {
		response, err := service.Search(SearchRequest{Query: q, Type: "episodes", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20})
		require.NoError(t, err)
		require.Equal(t, 1, response.Pagination.Episodes.Total)
		require.Len(t, response.Episodes, 1)
		require.Equal(t, id, response.Episodes[0].ID)
	}
	require.NoError(t, db.Exec("UPDATE episodes SET title='Jeremy About', show_notes='Stern' WHERE id=78463").Error)
	response, err := service.Search(SearchRequest{Query: "Jeremy Stern", Type: "episodes", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 1, response.Pagination.Episodes.Total)
	require.Len(t, response.Episodes, 1)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.False(t, service.canUseFTS(episodeSearchFTSTable, "Jeremy"), "restored trigger alone does not establish coverage")
	h := service.indexes[episodeSearchFTSTable]
	h.mu.Lock()
	h.checked = time.Time{}
	h.mu.Unlock()
	service.checkIndex(episodeSearchFTSTable)
	require.Eventually(t, func() bool { return service.canUseFTS(episodeSearchFTSTable, "Jeremy") }, time.Second, 5*time.Millisecond)
	for _, q := range []string{"birdwatching", "Jeremy Stern"} {
		response, err := service.Search(SearchRequest{Query: q, Type: "episodes", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20})
		require.NoError(t, err)
		require.Len(t, response.Episodes, 1)
	}
}

func TestSearchIndexAudit(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES(1,'Podcast','test')").Error)
	require.NoError(t, db.Exec("INSERT INTO episodes(id,podcast_id,title,guid) VALUES(1,1,'Birdwatching weekly','a')").Error)
	for _, idx := range []string{episodeSearchFTSTable, podcastSearchFTSTable} {
		require.NoError(t, auditIndex(db, idx))
		for _, suffix := range []string{"ai", "au", "ad"} {
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
				require.NoError(t, tx.Exec("DROP TRIGGER "+idx+"_"+suffix).Error)
				require.Error(t, auditIndex(tx, idx))
				// Rule names alone do not prove that new writes are indexed.
				source := indexSources[idx].table
				require.NoError(t, tx.Exec("CREATE TRIGGER "+idx+"_"+suffix+" AFTER INSERT ON "+source+" BEGIN SELECT 1; END").Error)
				require.Error(t, auditIndex(tx, idx))
				return tx.Exec(string(ddl)).Error
			}))
		}
	}
	for _, sql := range []string{"UPDATE episode_search_fts SET title='old' WHERE rowid=1", "UPDATE episode_search_fts SET show_notes='old' WHERE rowid=1", "DELETE FROM episode_search_fts WHERE rowid=1", "INSERT INTO episode_search_fts(rowid,title) VALUES(2,'ghost')"} {
		require.NoError(t, db.Exec(sql).Error)
		require.Error(t, auditIndex(db, episodeSearchFTSTable))
		require.NoError(t, auditIndex(db, podcastSearchFTSTable))
		require.NoError(t, db.Exec(string(ddl)).Error)
		require.NoError(t, auditIndex(db, episodeSearchFTSTable))
	}
}

func TestSearchStableAcrossPageSizes(t *testing.T) {
	s := newSearchServiceForAllEquivalenceTest(t)
	var pod models.Podcast
	require.NoError(t, s.db.First(&pod).Error)
	at := time.Now()
	for i := 0; i <= 80; i++ {
		ep := models.Episode{PodcastID: pod.ID, GUID: fmt.Sprintf("ranking-%d", i), Title: "其他", ShowNotes: "科技", PublishedDate: at}
		if i == 80 {
			ep.Title = "科技"
		}
		require.NoError(t, s.db.Create(&ep).Error)
	}
	page := func(n, size int) []uint {
		response, err := s.Search(SearchRequest{Query: "科技", Type: "episodes", Page: 1, PageSize: 20, EpisodePage: n, EpisodePageSize: size})
		require.NoError(t, err)
		var ids []uint
		for _, ep := range response.Episodes {
			ids = append(ids, ep.ID)
		}
		if n == 1 {
			require.Equal(t, "科技", response.Episodes[0].Title)
		}
		return ids
	}
	require.Equal(t, page(1, 40), append(page(1, 20), page(2, 20)...))
}

func TestSearchFallbackPreservesIndexedPrefixes(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES(1,'Café 2026','test')").Error)
	require.NoError(t, db.Exec(`INSERT INTO episodes(id,podcast_id,title,guid,show_notes) VALUES
	(1,1,'Café','a','2026'), (2,1,'2026','b','CAFÉ'),
	(3,1,'Cafeteria','c','2026'), (4,1,'Decafeteria','d','2026')`).Error)
	s := NewSearchServiceWithDB(db, defaultSearchConfig())
	q := SearchRequest{Query: "cafe 2026", Type: "all", Page: 1, PageSize: 1, EpisodePage: 1, EpisodePageSize: 2}
	require.Eventually(t, func() bool {
		return s.canUseFTS(episodeSearchFTSTable, q.Query) && s.canUseFTS(podcastSearchFTSTable, q.Query)
	}, time.Second, 5*time.Millisecond)
	first, err := s.Search(q)
	require.NoError(t, err)
	require.Len(t, first.Podcasts, 1)
	require.Equal(t, 3, first.Pagination.Episodes.Total)
	q.EpisodePage = 2
	second, err := s.Search(q)
	require.NoError(t, err)
	require.Len(t, second.Episodes, 1)
	require.NoError(t, db.Exec("DROP TRIGGER episode_search_fts_au").Error)
	require.NoError(t, db.Exec("DROP TRIGGER podcast_search_fts_ai").Error)
	for page, want := range []*SearchResponse{first, second} {
		q.EpisodePage = page + 1
		got, err := s.Search(q)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

// Check both forms against the tokenizer used by this build. The fallback
// path cannot depend on a tokenizer table being available at runtime.
func TestSearchPrefixMatchesUnicode61(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.Exec("CREATE VIRTUAL TABLE words USING fts4(content, tokenize=unicode61)").Error)
	words := []string{"Café", "CAFE", "caféine", "decafé", "ai-cafe", "英cafe", "x̅cafe", "câfe", "cafễ", "cafe中", "cafe42", "ca_fe", "ſample", "ẛample", "résumé", "résumé", "résumé", "Kelvin", "Åland", "ộasis", "Òasis", "１２３ abc", "好。PÓDCAST", "测试——Daily", "半角 123", "😀daily", "🎙daily", "👍🏽daily", "🔥daily", "x\u1885daily", "x\u19b0daily", "x\u1cf3daily", "x\uffffdaily", "ẛummer", "Åland", "英İstanbul", "İstanbul", "あCAFÉ", "中、Ｄaily"}
	for i, word := range words {
		require.NoError(t, db.Exec("INSERT INTO words(rowid,content) VALUES(?,?)", i+1, word).Error)
	}
	for _, term := range []string{"cafe", "cafe42", "sample", "resume", "kelvin", "aland", "oas", "123", "daily", "podcast", "istan", "summer"} {
		var ids []int
		require.NoError(t, db.Raw("SELECT rowid FROM words WHERE words MATCH ?", term+"*").Scan(&ids).Error)
		var candidates []int
		require.NoError(t, db.Raw("SELECT rowid FROM words WHERE content GLOB ?", prefixCandidateGlob(term)).Scan(&candidates).Error)
		for i, word := range words {
			if slices.Contains(ids, i+1) {
				require.Contains(t, candidates, i+1, "%s / %s", word, term)
			}
			require.Equal(t, slices.Contains(ids, i+1), searchPrefix(word, term), "%s / %s", word, term)
		}
	}
}

// A complete set of triggers does not prove that the pre-existing data is
// current. Advance the check clock instead of sleeping through the audit TTL.
func TestSearchMaintenanceRechecksBeforeAndDuringUse(t *testing.T) {
	for _, index := range []string{podcastSearchFTSTable, episodeSearchFTSTable} {
		for _, damage := range []string{"ai", "au", "ad", "missing", "title", "description"} {
			t.Run(index+"/"+damage, func(t *testing.T) {
				db := testdb.Open(t)
				require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
				ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
				require.NoError(t, err)
				require.NoError(t, db.Exec(string(ddl)).Error)
				require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url,description) VALUES(1,'Monitor','test','Sample')").Error)
				require.NoError(t, db.Exec("INSERT INTO episodes(id,podcast_id,title,guid,show_notes) VALUES(1,1,'Monitor','a','Sample')").Error)
				s := NewSearchServiceWithDB(db, defaultSearchConfig())
				other := podcastSearchFTSTable
				if index == other {
					other = episodeSearchFTSTable
				}
				ready := func(s *SearchService) bool { return s.canUseFTS(index, "monitor") && s.canUseFTS(other, "monitor") }
				require.Eventually(t, func() bool { return ready(s) }, time.Second, 5*time.Millisecond)
				switch damage {
				case "missing":
					err = db.Exec("DELETE FROM " + index + " WHERE rowid=1").Error
				case "title":
					err = db.Exec("UPDATE " + index + " SET title='old' WHERE rowid=1").Error
				case "description":
					field := "description"
					if index == episodeSearchFTSTable {
						field = "show_notes"
					}
					err = db.Exec("UPDATE " + index + " SET " + field + "='old' WHERE rowid=1").Error
				default:
					err = db.Exec("DROP TRIGGER " + index + "_" + damage).Error
					require.False(t, s.canUseFTS(index, "monitor"))
				}
				require.NoError(t, err)
				for _, reader := range []*SearchService{s, NewSearchServiceWithDB(db, defaultSearchConfig())} {
					h := reader.indexes[index]
					if reader == s {
						h.mu.Lock()
						h.checked = time.Now().Add(-indexAuditLifetime)
						h.mu.Unlock()
						require.False(t, reader.canUseFTS(index, "monitor"))
						reader.checkIndex(index)
					}
					require.Eventually(t, func() bool {
						h.mu.RLock()
						defer h.mu.RUnlock()
						return !h.running && !h.checked.IsZero() && h.reason != ""
					}, time.Second, 5*time.Millisecond)
					require.False(t, reader.canUseFTS(index, "monitor"))
					require.Eventually(t, func() bool { return reader.canUseFTS(other, "monitor") }, time.Second, 5*time.Millisecond)
					res, err := reader.Search(SearchRequest{Query: "monitor sample", Type: "all", Page: 1, PageSize: 2, EpisodePage: 1, EpisodePageSize: 2})
					require.NoError(t, err)
					require.Len(t, res.Podcasts, 1)
					require.Len(t, res.Episodes, 1)
				}
			})
		}
	}
}

// FTS4 can still return the right rowids and original text while MATCH
// silently loses the corresponding posting lists.
func TestSearchMissingPostings(t *testing.T) {
	for _, index := range []string{episodeSearchFTSTable, podcastSearchFTSTable} {
		t.Run(index, func(t *testing.T) {
			db := testdb.Open(t)
			require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
			ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
			require.NoError(t, err)
			require.NoError(t, db.Exec(string(ddl)).Error)
			require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url,description) VALUES (1,'birdwatching','test','Jeremy Stern')").Error)
			require.NoError(t, db.Exec("INSERT INTO episodes(id,podcast_id,title,guid,show_notes) VALUES (78454,1,'birdwatching','a',''), (78463,1,'原始内容','b','Jeremy Stern')").Error)
			other := podcastSearchFTSTable
			if index == other {
				other = episodeSearchFTSTable
			}
			warm := NewSearchServiceWithDB(db, defaultSearchConfig())
			ready := func(s *SearchService) bool {
				return s.canUseFTS(index, "birdwatching") && s.canUseFTS(other, "birdwatching")
			}
			require.Eventually(t, func() bool { return ready(warm) }, time.Second, 5*time.Millisecond)

			require.NoError(t, db.Exec("DELETE FROM "+index+"_segdir").Error)
			// A warm reader must reject total loss before its next periodic audit.
			require.False(t, warm.canUseFTS(index, "birdwatching"))
			// A fresh segment exists, so checking that the directory is nonempty
			// would now incorrectly re-enable the affected collection.
			if index == episodeSearchFTSTable {
				require.NoError(t, db.Exec("INSERT INTO episodes(id,podcast_id,title,guid) VALUES (78465,1,'Freshterm','clean')").Error)
			} else {
				require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES (2,'Freshterm','test2')").Error)
			}
			require.NoError(t, indexStructure(db, index))
			var present, matched int
			require.NoError(t, db.Raw("SELECT count(*) FROM "+index+" WHERE title='birdwatching'").Row().Scan(&present))
			require.NoError(t, db.Raw("SELECT count(*) FROM "+index+" WHERE "+index+" MATCH 'birdwatching'").Row().Scan(&matched))
			require.Equal(t, 1, present)
			require.Zero(t, matched)
			require.NoError(t, db.Raw("SELECT count(*) FROM "+index+" WHERE "+index+" MATCH 'freshterm'").Row().Scan(&matched))
			require.EqualValues(t, 1, matched)

			h := warm.indexes[index]
			h.mu.Lock()
			h.checked = time.Now().Add(-indexAuditLifetime)
			h.mu.Unlock()
			warm.checkIndex(index)
			cold := NewSearchServiceWithDB(db, defaultSearchConfig())
			for _, reader := range []*SearchService{warm, cold} {
				state := reader.indexes[index]
				require.Eventually(t, func() bool {
					state.mu.RLock()
					defer state.mu.RUnlock()
					return !state.running && !state.checked.IsZero()
				}, time.Second, 5*time.Millisecond)
				require.False(t, reader.canUseFTS(index, "birdwatching"))
				require.Eventually(t, func() bool { return reader.canUseFTS(other, "birdwatching") }, time.Second, 5*time.Millisecond)
				for word, id := range map[string]uint{"birdwatching": 78454, "Jeremy Stern": 78463} {
					result, e := reader.Search(SearchRequest{Query: word, Type: "all", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20})
					require.NoError(t, e)
					require.Equal(t, 1, result.Pagination.Episodes.Total)
					require.Equal(t, 1, result.Pagination.Podcasts.Total)
					require.Len(t, result.Episodes, 1)
					require.Equal(t, id, result.Episodes[0].ID)
					require.Len(t, result.Podcasts, 1)
					require.EqualValues(t, 1, result.Podcasts[0].ID)
				}
			}
			require.NoError(t, db.Exec(string(ddl)).Error)
			h.mu.Lock()
			h.checked = time.Now().Add(-indexAuditLifetime)
			h.mu.Unlock()
			warm.checkIndex(index)
			require.Eventually(t, func() bool { return ready(warm) }, time.Second, 5*time.Millisecond)
		})
	}
}

func TestSearchPostingsHealthyText(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES(1,'AND','test')").Error)
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	for i, title := range []string{"", "，。！？", "AND", "OR NEAR NOT", "a'b", "*", "😀ok", "e\u0301cole", "Été", "«2026»", strings.Repeat("科学", 60), strings.Repeat("document", 90), "01-20消息"} {
		id := int64(i + 1)
		require.NoError(t, db.Exec("INSERT INTO episodes(id,podcast_id,title,guid,show_notes) VALUES(?,1,?,?,?)", id, title, fmt.Sprint(i), title).Error)
	}
	require.NoError(t, auditIndex(db, episodeSearchFTSTable))
	require.NoError(t, auditIndex(db, podcastSearchFTSTable))
}

func TestSearchInteriorPostingLoss(t *testing.T) {
	p := filepath.Join(t.TempDir(), "inner-fault.sqlite")
	writer, err := gorm.Open(sqlite.Open(p), &gorm.Config{})
	require.NoError(t, err)
	pool, err := writer.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, writer.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	require.NoError(t, writer.Exec("INSERT INTO podcasts(id,title,feed_url)VALUES(1,'healthy','test')").Error)
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, writer.Exec(string(ddl)).Error)
	reader, err := database.OpenSearchReader(p)
	require.NoError(t, err)
	readPool, err := reader.DB()
	require.NoError(t, err)
	defer readPool.Close()
	for i, title := range []string{"Start", "Center Needle", "End"} {
		require.NoError(t, writer.Exec("INSERT INTO episodes(id,podcast_id,title,guid,show_notes) VALUES(?,1,?,?,?)", i+1, title, fmt.Sprint(i), "record").Error)
	}

	require.NoError(t, auditIndex(reader, episodeSearchFTSTable))
	// Three committed inserts make separate FTS4 segments. Leave the two
	// boundary rows searchable and remove only the middle segment.
	require.NoError(t, writer.Exec("DELETE FROM episode_search_fts_segdir WHERE level=0 AND idx=1").Error)

	var n int
	require.NoError(t, reader.Raw("SELECT count(*) FROM episode_search_fts WHERE episode_search_fts MATCH 'needle'").Row().Scan(&n))
	require.Zero(t, n)
	require.NoError(t, reader.Raw("SELECT count(*) FROM episode_search_fts WHERE rowid=2 AND title LIKE '%Needle%'").Row().Scan(&n))
	require.Equal(t, 1, n)
	require.NoError(t, reader.Raw("SELECT count(*) FROM episode_search_fts WHERE episode_search_fts MATCH 'start OR end'").Row().Scan(&n))
	require.Equal(t, 2, n)
	svc := NewSearchServiceWithDB(reader, defaultSearchConfig())
	h := svc.indexes[episodeSearchFTSTable]
	require.Eventually(t, func() bool {
		h.mu.RLock()
		defer h.mu.RUnlock()
		return !h.running && !h.checked.IsZero()
	}, 3*time.Second, 5*time.Millisecond)
	res, err := svc.Search(SearchRequest{Query: "needle", Type: "episodes", EpisodePage: 1, EpisodePageSize: 20, Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.False(t, svc.canUseFTS(episodeSearchFTSTable, "needle"))
	require.Eventually(t, func() bool { return svc.canUseFTS(podcastSearchFTSTable, "healthy") }, time.Second, 5*time.Millisecond)
	require.Equal(t, 1, res.Pagination.Episodes.Total)
	require.Len(t, res.Episodes, 1)
	require.EqualValues(t, 2, res.Episodes[0].ID)
}

// A lookup after a long idle period can race the first audit. A formerly
// successful check must not keep serving the stale path while it is repeated.
func TestSearchAuditCannotServeExpiredProof(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES (1,'Visible','probe')").Error)
	for i, title := range []string{"first", "unseen needle", "final"} {
		require.NoError(t, db.Exec("INSERT INTO episodes(id,podcast_id,title,guid) VALUES(?,1,?,?)", i+1, title, fmt.Sprint(i)).Error)
	}
	s := NewSearchServiceWithDB(db, defaultSearchConfig())
	ready := func() bool {
		return s.canUseFTS(episodeSearchFTSTable, "needle") && s.canUseFTS(podcastSearchFTSTable, "visible")
	}
	require.Eventually(t, ready, 2*time.Second, 5*time.Millisecond)
	require.NoError(t, db.Exec("DELETE FROM episode_search_fts_segdir WHERE level=0 AND idx=1").Error)
	h := s.indexes[episodeSearchFTSTable]
	h.mu.Lock()
	h.checked = time.Now().Add(-6 * time.Minute)
	h.mu.Unlock()
	require.False(t, s.canUseFTS(episodeSearchFTSTable, "needle"), "expired proof allowed an empty indexed answer")
	verify := func() {
		t.Helper()
		r, e := s.Search(SearchRequest{Query: "needle", Type: "episodes", Page: 1, PageSize: 20, EpisodePage: 1, EpisodePageSize: 20})
		require.NoError(t, e)
		require.Equal(t, 1, r.Pagination.Episodes.Total)
		require.Len(t, r.Episodes, 1)
		require.EqualValues(t, 2, r.Episodes[0].ID)
		require.True(t, s.canUseFTS(podcastSearchFTSTable, "visible"))
	}
	verify()
	require.Eventually(t, func() bool {
		h.mu.RLock()
		defer h.mu.RUnlock()
		return !h.running && h.reason != "" && !h.checked.IsZero()
	}, 2*time.Second, time.Millisecond*5)
	verify()
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.False(t, s.canUseFTS(episodeSearchFTSTable, "needle"))
	h.mu.Lock()
	h.checked = time.Now().Add(-6 * time.Minute)
	h.mu.Unlock()
	verify()
	require.Eventually(t, ready, 2*time.Second, time.Millisecond*5)
	verify()
}
