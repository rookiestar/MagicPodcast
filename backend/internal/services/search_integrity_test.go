package services

import (
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"magicpodcast/internal/models"
	"magicpodcast/internal/testdb"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSearchMissingMaintenance(t *testing.T) {
	db := testdb.Open(t)
	require.NoError(t, db.AutoMigrate(&models.Podcast{}, &models.Episode{}))
	ddl, err := os.ReadFile("../../scripts/migrations/add_search_fts.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(ddl)).Error)
	require.NoError(t, db.Exec("INSERT INTO podcasts(id,title,feed_url) VALUES(1,'Jeremy Stern','test')").Error)
	service := NewSearchServiceWithDB(db, defaultSearchConfig())
	require.Eventually(t, func() bool { return service.canUseFTS(episodeSearchFTSTable, "Jeremy") }, time.Second, 5*time.Millisecond)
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
