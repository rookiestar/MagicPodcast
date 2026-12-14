package episodecopilot

// Phase-three baselines against the isolated frozen library. Env-gated like
// TestPersonaFrozenRankings; writes metrics JSON to PERSONA_BASELINE_OUT.
// Run before and after each optimization with identical inputs.

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"
)

type baselineReport struct {
	People              []personLoad `json:"people"`
	SnapshotPhase       snapshotLoad `json:"snapshot_phase_heaviest_person"`
	ComparisonCorpus    corpusLoad   `json:"comparison_corpus_heaviest_person"`
	ComparisonMisdetect struct {
		StrongOnly int `json:"strong_only"`
		Current    int `json:"current_rule"`
	} `json:"comparison_misdetect"`
}

type personLoad struct {
	PersonID   uint    `json:"person_id"`
	Episodes   int     `json:"episodes"`
	Queries    int64   `json:"queries"`
	Millis     float64 `json:"millis"`
	SampleText int     `json:"sample_total_chars"`
}

type snapshotLoad struct {
	PersonID uint        `json:"person_id"`
	Episodes int         `json:"episodes"`
	PerCall  personLoad  `json:"per_episode_average"`
	Total    personLoad  `json:"total"`
	Timeline []timeMilli `json:"timeline"`
}

type timeMilli struct {
	Episode uint    `json:"episode"`
	Millis  float64 `json:"millis"`
	Queries int64   `json:"queries"`
}

type corpusLoad struct {
	PersonID   uint    `json:"person_id"`
	Documents  int     `json:"documents"`
	TotalChars int     `json:"total_chars"`
	JSONBytes  int     `json:"json_payload_bytes"`
	Millis     float64 `json:"millis"`
	Queries    int64   `json:"queries"`
}

func TestPersonaPhaseThreeBaseline(t *testing.T) {
	root := os.Getenv("PERSONA_FROZEN_DIR")
	if root == "" || os.Getenv("PERSONA_BASELINE_OUT") == "" {
		t.Skip("requires PERSONA_FROZEN_DIR and PERSONA_BASELINE_OUT")
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(root, "replay.sqlite"), RawQuery: "mode=ro&_foreign_keys=on&_query_only=on"}
	db, err := gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)

	// Count statements through a registered callback.
	var queries int64
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("phase3:count", func(fc *gorm.DB) {
		queries++
	}))
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("phase3:count-raw", func(fc *gorm.DB) {
		queries++
	}))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("phase3:count-row", func(fc *gorm.DB) {
		queries++
	}))
	countIn := func(fn func()) (int64, float64) {
		queries = 0
		start := time.Now()
		fn()
		return queries, float64(time.Since(start).Microseconds()) / 1000
	}

	people, err := personidentity.NewService(db, nil, nil)
	require.NoError(t, err)

	// Every person with appearances, and their accessible episode counts.
	var appearances []struct {
		PersonID uint
		Episodes int64
	}
	require.NoError(t, db.Raw(`SELECT ap.person_id AS person_id, count(DISTINCT ap.episode_id) AS episodes
		FROM episode_appearances ap
		JOIN episodes e ON e.id = ap.episode_id AND e.deleted_at IS NULL
		JOIN podcasts p ON p.id = e.podcast_id AND p.deleted_at IS NULL
		WHERE NOT EXISTS (SELECT 1 FROM person_appearance_overrides o
			WHERE o.episode_id = ap.episode_id AND o.person_id = ap.person_id AND o.excluded = 1)
		GROUP BY ap.person_id ORDER BY episodes DESC, person_id ASC`).Scan(&appearances).Error)
	require.NotEmpty(t, appearances)

	ctx := context.Background()
	report := baselineReport{}
	for _, row := range appearances {
		ids, err := people.AccessiblePersonEpisodes(ctx, row.PersonID)
		require.NoError(t, err)
		load := personLoad{PersonID: row.PersonID, Episodes: len(ids)}
		load.Queries, load.Millis = countIn(func() {
			for _, id := range ids {
				if _, err := people.ListEpisodePeople(ctx, id); err != nil {
					t.Logf("episode %d: %v", id, err)
				}
			}
		})
		report.People = append(report.People, load)
	}
	sort.Slice(report.People, func(i, j int) bool {
		if report.People[i].Episodes != report.People[j].Episodes {
			return report.People[i].Episodes > report.People[j].Episodes
		}
		return report.People[i].Millis > report.People[j].Millis
	})
	require.NotEmpty(t, report.People)
	heaviest := report.People[0]
	heaviestIDs, err := people.AccessiblePersonEpisodes(ctx, heaviest.PersonID)
	require.NoError(t, err)

	timeline := []timeMilli{}
	total := personLoad{PersonID: heaviest.PersonID, Episodes: len(heaviestIDs)}
	perCall := personLoad{}
	for _, id := range heaviestIDs {
		var n int64
		var millis float64
		n, millis = countIn(func() {
			_, err := people.ListEpisodePeople(ctx, id)
			require.NoError(t, err)
		})
		perCall.Episodes = 1
		perCall.Millis = millis
		timeline = append(timeline, timeMilli{Episode: id, Millis: perCall.Millis, Queries: n})
		total.Queries += n
		total.Millis += perCall.Millis
	}
	perCall.Queries = total.Queries / int64(len(heaviestIDs))
	perCall.SampleText = 0
	report.SnapshotPhase = snapshotLoad{
		PersonID: heaviest.PersonID, Episodes: len(heaviestIDs),
		PerCall: perCall, Total: total, Timeline: timeline,
	}

	// Comparison corpus for the same person: rows, payload size, timing.
	search, err := contentsearch.NewService(db)
	require.NoError(t, err)
	scope := contentsearch.Scope{EpisodeIDs: heaviestIDs}
	corpusQueries, corpusMillis := countIn(func() {
		corpus, corrErr := search.ComparisonCorpus(ctx, heaviest.PersonID, scope)
		require.NoError(t, corrErr)
		report.ComparisonCorpus.Documents = len(corpus.Locations())
	})
	report.ComparisonCorpus.Queries = corpusQueries
	report.ComparisonCorpus.Millis = corpusMillis
	report.ComparisonCorpus.PersonID = heaviest.PersonID

	// Total chars of that person's current confirmed transcript texts.
	var chars struct {
		Total *int `gorm:"column:total"`
	}
	require.NoError(t, db.Raw(`SELECT sum(length(f.text)) AS total FROM content_search_fragments f
		JOIN episodes e ON e.id=f.episode_id AND e.deleted_at IS NULL
		WHERE f.current=1 AND f.source_kind='transcript' AND f.person_id=?
		AND f.attribution_status='confirmed'`, heaviest.PersonID).Scan(&chars).Error)
	if chars.Total != nil {
		report.ComparisonCorpus.TotalChars = *chars.Total
	}

	// comparisonQuestion misjudgments on the frozen suite (read-only count).
	if raw := os.Getenv("PERSONA_QUESTIONS"); raw != "" {
		var questions []struct {
			ID       string `json:"id"`
			Category string `json:"category"`
			Question string `json:"question"`
		}
		data, err := os.ReadFile(raw)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &questions))
		for _, q := range questions {
			hitsCross := comparisonQuestion(q.Question)
			if q.Category != "cross" && hitsCross {
				report.ComparisonMisdetect.Current++
			}
			if q.Category == "cross" && !hitsCross {
				// cross-08 carries no lexical cross-episode cue at all and is
				// already missed by the pre-change rule; report, don't fail.
				t.Logf("frozen cross question %s has no lexical cue (pre-existing miss)", q.ID)
			}
		}
	}

	output, err := os.OpenFile(os.Getenv("PERSONA_BASELINE_OUT"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, err)
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	require.NoError(t, encoder.Encode(report))
	require.NoError(t, output.Close())
}
