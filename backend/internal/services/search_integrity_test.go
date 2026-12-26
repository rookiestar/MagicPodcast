package services

import (
	"fmt"
	"os"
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
