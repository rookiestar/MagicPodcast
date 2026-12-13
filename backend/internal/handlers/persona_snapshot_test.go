package handlers_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/config"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/database"
	"magicpodcast/internal/episodecopilot"
	"magicpodcast/internal/personidentity"
	"magicpodcast/internal/processing"
	"magicpodcast/internal/router"
)

// Serve the real episode UI against frozen transcripts and the normal answering
// model. The frozen input is always read-only. Mutation tests only write a fresh
// APFS clone in the test-owned directory and start no scheduler or processing worker.
func TestPersonaFrozenSnapshotBrowser(t *testing.T) {
	root := os.Getenv("PERSONA_FROZEN_DIR")
	if root == "" {
		t.Skip("set PERSONA_FROZEN_DIR to an isolated replay directory")
	}
	t.Setenv("MAGICPODCAST_DISABLE_SCHEDULER", "1")
	_, here, _, _ := runtime.Caller(0)
	backend := filepath.Join(filepath.Dir(here), "..", "..")
	_, err := config.Load(filepath.Join(backend, "configs", "config.example.yaml"))
	require.NoError(t, err)
	databasePath := filepath.Join(root, "replay.sqlite")
	params := "mode=ro&_query_only=on&_foreign_keys=on"
	if os.Getenv("PERSONA_MUTATION_REPLAY") == "1" {
		databasePath = clonePersonaInput(t, databasePath)
		params = "mode=rw&_foreign_keys=on&_busy_timeout=5000&_journal_mode=WAL"
	}
	dbURI := url.URL{Scheme: "file", Path: databasePath, RawQuery: params}
	db, err := gorm.Open(sqlite.Open(dbURI.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	conn.SetMaxOpenConns(1)
	require.NoError(t, database.RequireSchemaReady(db))
	store, err := processing.NewDiskArtifactStore(filepath.Join(root, "artifacts"))
	require.NoError(t, err)
	work, err := os.MkdirTemp(root, "answer-runtime-")
	require.NoError(t, err)
	python := os.Getenv("PERSONA_RUNTIME_PYTHON")
	require.FileExists(t, python)
	host, err := codexruntime.NewProcessHost(codexruntime.ProcessHostConfig{
		Command:    []string{python, filepath.Join(backend, "internal", "codexruntime", "runtime_host.py")},
		HTTPSProxy: os.Getenv("MAGICPODCAST_PROCESSING_RUNTIME_HTTPS_PROXY"),
		WorkRoot:   work, Profiles: codexruntime.DefaultProfiles(),
		Environment: map[string]string{"PATH": filepath.Dir(python) + string(os.PathListSeparator) + os.Getenv("PATH")},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = host.Close(context.Background()) })
	search, err := contentsearch.NewService(db)
	require.NoError(t, err)
	people, err := personidentity.NewService(db, nil, search)
	require.NoError(t, err)
	people.WithArtifactReader(store)
	loader, err := episodecopilot.NewGORMContextLoader(db, store)
	require.NoError(t, err)
	copilot, err := episodecopilot.NewService(loader, host, work, episodecopilot.WithLibrary(people, search))
	require.NoError(t, err)
	database.SetTestDB(db)
	t.Cleanup(database.ResetDB)
	reader, err := database.OpenSearchReader(databasePath)
	require.NoError(t, err)
	readerConn, err := reader.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = readerConn.Close() })
	engine := router.SetupRouter(router.WithSearchReader(reader), router.WithEpisodeCopilotModule(copilot), router.WithPersonIdentityModule(people), router.WithProcessingModule(processing.NewService(db, processing.WithArtifactReader(store)), nil))
	server := httptest.NewUnstartedServer(engine)
	port := os.Getenv("PERSONA_BROWSER_PORT")
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", port))
	require.NoError(t, err)
	require.NoError(t, server.Listener.Close())
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	if os.Getenv("PERSONA_MUTATION_REPLAY") == "1" {
		require.NoError(t, os.WriteFile(filepath.Join(work, "test-database-path"), []byte(databasePath), 0600))
	}
	t.Logf("frozen persona browser server ready at %s", server.URL)
	stop := filepath.Join(work, "stop")
	for {
		if _, err := os.Stat(stop); err == nil {
			return
		}
		time.Sleep(time.Second)
	}
}

func clonePersonaInput(t *testing.T, path string) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("mutation replay requires the target Mac")
	}
	clone := filepath.Join(t.TempDir(), "copy.sqlite")
	require.NoError(t, exec.Command("/bin/cp", "-c", path, clone).Run())
	require.NoError(t, os.Chmod(clone, 0600))
	return clone
}

// Reconfirm a real, previously applied attribution, and query it through the
// same content service used by the assistant. User labels never leave the clone.
func TestPersonaConfirmedUpdatesBecomeSearchable(t *testing.T) {
	root := os.Getenv("PERSONA_FROZEN_DIR")
	refsPath := os.Getenv("PERSONA_UPDATE_CASES")
	if root == "" || refsPath == "" {
		t.Skip("requires an isolated frozen library, source labels and the local encoder")
	}
	var refs []contentsearch.Hit
	raw, err := os.ReadFile(refsPath)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &refs))
	require.GreaterOrEqual(t, len(refs), 20)
	databasePath := clonePersonaInput(t, filepath.Join(root, "replay.sqlite"))
	uri := url.URL{Scheme: "file", Path: databasePath, RawQuery: "mode=rw&_foreign_keys=on&_busy_timeout=5000&_journal_mode=WAL"}
	db, err := gorm.Open(sqlite.Open(uri.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	search, err := contentsearch.NewService(db)
	require.NoError(t, err)
	people, err := personidentity.NewService(db, nil, search)
	require.NoError(t, err)
	store, err := processing.NewDiskArtifactStore(filepath.Join(root, "artifacts"))
	require.NoError(t, err)
	people.WithArtifactReader(store)
	find := func(ctx context.Context, want contentsearch.Hit, person *uint) []contentsearch.Hit {
		result, err := search.Search(ctx, contentsearch.Request{Query: want.Text, Mode: contentsearch.Vector, Limit: 10, Scope: contentsearch.Scope{EpisodeIDs: []uint{want.EpisodeID}}, Filter: contentsearch.Filter{PersonID: person, SourceKind: contentsearch.SourceTranscript}})
		require.NoError(t, err)
		require.Equal(t, "ready", result.Coverage.Semantic)
		var matches []contentsearch.Hit
		for _, h := range result.Hits {
			if h.EpisodeID == want.EpisodeID && h.SourceVersion == want.SourceVersion && h.FragmentOrder == want.FragmentOrder && h.Text == want.Text {
				matches = append(matches, h)
			}
		}
		return matches
	}
	seen := map[[2]int]bool{}
	ctx := context.Background()
	var delays []int64
	for _, ref := range refs {
		require.NotNil(t, ref.PersonID)
		key := [2]int{int(ref.EpisodeID), ref.FragmentOrder}
		require.False(t, seen[key])
		seen[key] = true
		c := personidentity.AttributionCorrection{SourceVersion: ref.SourceVersion, SourceKind: contentsearch.SourceTranscript, FragmentOrder: ref.FragmentOrder, Status: personidentity.StatusPending}
		_, err := people.CorrectAttribution(ctx, ref.EpisodeID, c)
		require.NoError(t, err)
		require.Empty(t, find(ctx, ref, ref.PersonID), "revocation must affect the very next search")
		general := find(ctx, ref, nil)
		require.Len(t, general, 1)
		require.Nil(t, general[0].PersonID)
		c.AssignedPersonID = ref.PersonID
		c.Status = personidentity.StatusConfirmed
		_, err = people.CorrectAttribution(ctx, ref.EpisodeID, c)
		require.NoError(t, err)
		start := time.Now()
		require.Eventually(t, func() bool {
			hits := find(ctx, ref, ref.PersonID)
			return len(hits) == 1 && hits[0].PersonID != nil && *hits[0].PersonID == *ref.PersonID
		}, 60*time.Second, 20*time.Millisecond)
		delays = append(delays, time.Since(start).Milliseconds())
	}
	sorted := append([]int64(nil), delays...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	p95 := sorted[(95*len(sorted)+99)/100-1]
	require.LessOrEqual(t, p95, int64(60000))
	t.Logf("person-filtered semantic updates=%d update_ms=%v p95_ms=%d", len(delays), delays, p95)
}
