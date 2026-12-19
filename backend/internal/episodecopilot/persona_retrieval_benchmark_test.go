package episodecopilot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/personidentity"
	"magicpodcast/internal/processing"
)

// Exercise the same evidence selection that supplies the answering model. Keep
// private inputs, excerpts and raw failures in the caller's protected directory.
func TestPersonaFrozenRankings(t *testing.T) {
	root := os.Getenv("PERSONA_FROZEN_DIR")
	if root == "" {
		t.Skip("requires an isolated frozen library and private evaluation questions")
	}
	var questions []struct {
		ID        string
		PersonID  uint `json:"person_id"`
		EpisodeID uint `json:"episode_id"`
		Question  string
		Selection string
	}
	raw, err := os.ReadFile(os.Getenv("PERSONA_QUESTIONS"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &questions))
	require.NotEmpty(t, questions)
	output, err := os.OpenFile(os.Getenv("PERSONA_RANKINGS"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	require.NoError(t, err)
	defer output.Close()
	u := url.URL{Scheme: "file", Path: filepath.Join(root, "replay.sqlite"), RawQuery: "mode=ro&_foreign_keys=on&_query_only=on"}
	db, err := gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	search, err := contentsearch.NewService(db)
	require.NoError(t, err)
	people, err := personidentity.NewService(db, nil, search)
	require.NoError(t, err)
	service := Service{search: search, people: people, retrievalMode: contentsearch.RetrievalMode(os.Getenv("PERSONA_EVAL_MODE"))}
	if os.Getenv("PERSONA_ENABLE_REWRITE") == "1" {
		store, err := processing.NewDiskArtifactStore(filepath.Join(root, "artifacts"))
		require.NoError(t, err)
		people.WithArtifactReader(store)
		loader, err := NewGORMContextLoader(db, store)
		require.NoError(t, err)
		python := os.Getenv("PERSONA_RUNTIME_PYTHON")
		require.FileExists(t, python)
		work, err := os.MkdirTemp(root, "comparison-rank-")
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(work) })
		script, err := filepath.Abs(filepath.Join("..", "codexruntime", "runtime_host.py"))
		require.NoError(t, err)
		if configured := os.Getenv("PERSONA_RUNTIME_HOST_SCRIPT"); configured != "" {
			script = configured
		}
		require.FileExists(t, script)
		host, err := codexruntime.NewProcessHost(codexruntime.ProcessHostConfig{Command: []string{python, script}, HTTPSProxy: os.Getenv("MAGICPODCAST_PROCESSING_RUNTIME_HTTPS_PROXY"), WorkRoot: work, Profiles: codexruntime.DefaultProfiles(), Environment: map[string]string{"PATH": filepath.Dir(python) + string(os.PathListSeparator) + os.Getenv("PATH")}})
		require.NoError(t, err)
		t.Cleanup(func() { _ = host.Close(context.Background()) })
		service.loader, service.runtime, service.workRoot, service.now = loader, host, work, time.Now
	}
	enc := json.NewEncoder(output)
	for _, q := range questions {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		start := time.Now()
		state, err := people.ListEpisodePeople(ctx, q.EpisodeID)
		require.NoError(t, err)
		var person personidentity.PersonView
		for _, p := range state.People {
			if p.ID == q.PersonID {
				person = p
				break
			}
		}
		require.Equal(t, q.PersonID, person.ID)
		result, _, err := service.searchLibrary(ctx, QuestionRequest{EpisodeID: q.EpisodeID, TargetPersonID: q.PersonID, ProfileID: "balanced", Question: q.Question, Selection: q.Selection}, person, nil)
		cancel()
		line := map[string]any{"id": q.ID, "hits": result.Hits, "coverage": result.Coverage, "duration_ms": time.Since(start).Milliseconds()}
		locators := func(hits []contentsearch.Hit) []string {
			ids := make([]string, 0, len(hits))
			for _, h := range hits {
				ids = append(ids, fmt.Sprintf("%d/%s/%d", h.EpisodeID, h.SourceVersion, h.FragmentOrder))
			}
			return ids
		}
		line["initial_ms"] = result.initialMS
		line["initial"] = locators(result.initial)
		line["diagnostics"] = result.diagnostics
		line["comparison_requested"] = comparisonQuestion(q.Question)
		var ranked [][]string
		for _, side := range result.diagnostics.rankings {
			ranked = append(ranked, locators(side))
		}
		line["rankings"] = ranked
		if err != nil {
			line["error"] = err.Error()
		}
		require.NoError(t, enc.Encode(line))
		require.NoError(t, output.Sync())
	}
}
