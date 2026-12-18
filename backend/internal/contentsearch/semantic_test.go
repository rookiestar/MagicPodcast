package contentsearch

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/models"
)

func TestHybridLimitsVectorCandidatesToAuthoritativeFacts(t *testing.T) {
	ctx := context.Background()
	db := openSearchDB(t)
	s, err := NewService(db)
	require.NoError(t, err)
	lib := indexBaseline(t, db, s)
	person := lib.people["person-zhangsan-tech"]
	request := Request{Query: "加班", Scope: Scope{EpisodeIDs: lib.allEpisodeIDs}, Filter: Filter{PersonID: &person, SourceKind: SourceTranscript}, Mode: Lexical, Limit: 50}
	base, err := s.Search(ctx, request)
	require.NoError(t, err)
	require.NotEmpty(t, base.Hits)
	corpus, err := s.ComparisonCorpus(ctx, person, request.Scope)
	require.NoError(t, err)
	require.NotEmpty(t, corpus.Locations())
	for _, h := range corpus.documents {
		require.NotNil(t, h.PersonID)
		require.Equal(t, person, *h.PersonID)
		require.Equal(t, "confirmed", h.AttributionStatus)
	}
	want := base.Hits[0]
	wantKey := hashText(want.Text)
	// macOS limits Unix socket paths to 104 bytes.
	dir, err := os.MkdirTemp("/tmp", "mp-vec-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s.semanticSocket = filepath.Join(dir, "s")
	listener, err := net.Listen("unix", s.semanticSocket)
	require.NoError(t, err)
	defer listener.Close()
	keys := make(chan []string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req struct{ Keys []string }
		if json.NewDecoder(conn).Decode(&req) != nil {
			return
		}
		keys <- req.Keys
		// Even a misbehaving worker cannot introduce an out-of-scope document.
		_ = json.NewEncoder(conn).Encode(semanticReply{Generation: "test", ShortlistReranker: true, Scores: map[string]float64{wantKey: .95, hashText("未确认的消息"): 1}})
	}()
	request.Query = "不出现相同词的问法"
	request.Mode = Vector
	resp, err := s.Search(ctx, request)
	require.NoError(t, err)
	require.Equal(t, "partial", resp.Coverage.Semantic)
	require.True(t, resp.Coverage.CanRefineComparison)
	require.Len(t, resp.Hits, 1)
	require.Equal(t, want, resp.Hits[0])
	require.Contains(t, <-keys, wantKey)
	ok, err := s.EvidenceCurrent(ctx, person, resp.Hits)
	require.NoError(t, err)
	require.True(t, ok)
	// A fragment that was previewed and then cited reaches the check twice.
	ok, err = s.EvidenceCurrent(ctx, person, append(append([]Hit(nil), resp.Hits...), resp.Hits...))
	require.NoError(t, err)
	require.True(t, ok, "a repeated fragment is still one current fragment")
	// Leave the search and vector rows intact. Revocation alone must remove authority.
	require.NoError(t, db.Where("episode_id=? AND kind=? AND fragment_order=?", want.EpisodeID, "fragment_attribution", want.FragmentOrder).Delete(&models.PersonUserConfirmation{}).Error)
	ok, err = s.EvidenceCurrent(ctx, person, resp.Hits)
	require.NoError(t, err)
	require.False(t, ok)
	request.Mode = Hybrid
	request.Query = "加班"
	s.semanticSocket = filepath.Join(dir, "offline")
	fallback, err := s.Search(ctx, request)
	require.NoError(t, err)
	require.Equal(t, "unavailable", fallback.Coverage.Semantic)
	for _, hit := range fallback.Hits {
		require.False(t, hit.EpisodeID == want.EpisodeID && hit.FragmentOrder == want.FragmentOrder)
	}
}

func TestLocalSemanticRequestHonorsCancellation(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mp-vec-")
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	require.NoError(t, err)
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		conn, e := listener.Accept()
		if e == nil {
			defer conn.Close()
			cancel()
			_, _ = conn.Read(make([]byte, 1))
		}
	}()
	start := time.Now()
	_, err = semanticScores(ctx, path, "查询", nil, false)
	require.Error(t, err)
	require.Less(t, time.Since(start), 500*time.Millisecond)
}

func TestLocalSearchRPCPreservesDeadlineWhenSocketCloses(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mp-vec-")
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	require.NoError(t, err)
	defer listener.Close()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		var request json.RawMessage
		if json.NewDecoder(conn).Decode(&request) == nil {
			_, _ = conn.Read(make([]byte, 1))
		}
	}()
	err = localSearchRPC(context.Background(), path, 50*time.Millisecond, struct{}{}, func(decoder *json.Decoder) error {
		// Wait for deadline-driven closure before reading the response.
		<-closed
		var reply json.RawMessage
		return decoder.Decode(&reply)
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestEmptyGenerationIsDifferentFromAnEmptyAuthoritativeScope(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "mp-vec-")
	require.NoError(t, err)
	defer os.RemoveAll(root)
	socket := filepath.Join(root, "i")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	defer listener.Close()
	go func() {
		for i := 0; i < 2; i++ {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			var request map[string]any
			if json.NewDecoder(conn).Decode(&request) == nil {
				_ = json.NewEncoder(conn).Encode(map[string]any{"generation": "empty", "scores": map[string]float64{}})
			}
			_ = conn.Close()
		}
	}()
	row := searchRow{ContentSearchFragment: models.ContentSearchFragment{SourceKind: SourceTranscript, Text: "新的发言", Tokens: "新的 发言"}}
	for _, tc := range []struct {
		rows []searchRow
		want string
	}{{[]searchRow{row}, "not_ready"}, {nil, "ready"}} {
		coverage := Coverage{Complete: true}
		got, err := rankCandidates(context.Background(), tc.rows, Request{Query: "发言", Mode: Vector}, socket, &coverage, nil)
		require.NoError(t, err)
		require.Empty(t, got)
		require.Equal(t, tc.want, coverage.Semantic)
		if tc.want == "not_ready" {
			require.False(t, coverage.Complete)
			require.Equal(t, CoverageIndexNotReady, coverage.Reason)
		}
	}
}

func TestOneEnglishWordCannotReserveTwoIndependentConcepts(t *testing.T) {
	rows := make([]searchRow, 12)
	for i := range rows {
		rows[i].ID = uint(i + 1)
	}
	rows[0].Tokens = "finance"
	rows[1].Tokens = "finance trading"
	hits, aliases := bilingualMatches(rows, map[string][]string{
		"金融": {"finance"}, "财务": {"finance"}, "交易": {"trading"},
	})
	require.Len(t, hits, 2)
	require.Equal(t, uint(2), hits[0].id)
	require.GreaterOrEqual(t, hits[0].concepts, 2)
	require.Equal(t, 1, hits[1].concepts)
	require.Equal(t, []string{"finance"}, aliases["金融"])
}

func TestComparisonPairsOnlyDistinctEpisodesAndPreservesTies(t *testing.T) {
	pool := make([]candidate, 4)
	for i, ep := range []uint{2, 2, 5, 5} {
		pool[i].row.EpisodeID = ep
	}
	facets := [][]float64{{9, 8, 6, 5}, {9, 8, 7, 6}}
	pair := pairedFacetPassages(facets, pool, 2)
	require.Len(t, pair, 2)
	require.Equal(t, []int{0, 1}, pair[0])
	require.Equal(t, []int{2, 3}, pair[1])
	// Neither side was evaluated in episode 5, so no pair can be selected.
	require.Empty(t, pairedFacetPassages([][]float64{
		{7, 6, unscoredFacet, unscoredFacet},
		{8, 4, unscoredFacet, unscoredFacet},
	}, pool, 2))
	for i := range pool {
		pool[i].row.EpisodeID = 2
	}
	require.Empty(t, pairedFacetPassages(facets, pool, 2))
}

func TestRefinePassageOrderKeepsExactHeadAndValidatesIDs(t *testing.T) {
	native := []int{0, 1, 2, 3, 4, 5}
	out, err := refinePassageOrder(native, []int{4, 3, 5, 2})
	require.NoError(t, err)
	require.Equal(t, []int{4, 0, 3, 5, 1, 2}, out)
	out, err = refinePassageOrder(native, nil)
	require.NoError(t, err)
	require.Equal(t, native, out)
	for _, positions := range [][]int{{9}, {1, 1}, {-1}} {
		_, err = refinePassageOrder(native, positions)
		require.Error(t, err)
	}
}

func TestLocalRerankingPreviewUsesOnlyNominatedPassages(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mp-preview-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for _, tc := range []struct {
		name        string
		position    int
		failPreview bool
		wantError   bool
	}{
		{"valid", 1, false, false}, {"outside pool", 3, false, true}, {"reader canceled", 1, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(dir, "worker")
			server, err := net.Listen("unix", path)
			require.NoError(t, err)
			defer server.Close()
			done := make(chan bool, 1)
			go func() {
				conn, err := server.Accept()
				if err != nil {
					done <- false
					return
				}
				defer conn.Close()
				var msg struct {
					Streaming bool `json:"stream_previews"`
				}
				if err = json.NewDecoder(conn).Decode(&msg); err != nil {
					done <- false
					return
				}
				enc := json.NewEncoder(conn)
				_ = enc.Encode(map[string]int{"preview_index": tc.position})
				_ = enc.Encode(map[string]any{"scores": []float64{.9, .5}, "refined_order": []int{1, 0}})
				done <- msg.Streaming
			}()
			got := -1
			order, err := rerankPassages(context.Background(), path, Request{Query: "例子"}, []Hit{{Text: "甲"}, {Text: "乙"}}, make([]candidate, 2), nil, func(i int) error {
				got = i
				if tc.failPreview {
					return context.Canceled
				}
				return nil
			})
			require.True(t, <-done)
			if tc.wantError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, []int{1, 0}, order)
			}
			if tc.position < 2 {
				require.Equal(t, tc.position, got)
			} else {
				require.Equal(t, -1, got)
			}
			if tc.failPreview {
				require.ErrorIs(t, err, context.Canceled)
			}
		})
	}
}

func TestHybridPublishesLexicalEvidenceWhileWaitingForSemanticScores(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "mp-slow-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	db := openSearchDB(t)
	service, err := NewService(db)
	require.NoError(t, err)
	library := indexBaseline(t, db, service)
	person := library.people["person-zhangsan-tech"]
	request := Request{Query: "加班", Scope: Scope{EpisodeIDs: library.allEpisodeIDs}, Filter: Filter{PersonID: &person, SourceKind: SourceTranscript}, Mode: Hybrid}
	service.semanticSocket = filepath.Join(dir, "s")
	listener, err := net.Listen("unix", service.semanticSocket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	published := make(chan struct{})
	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		var req struct{ Keys []string }
		if json.NewDecoder(conn).Decode(&req) != nil {
			return
		}
		select {
		case <-published:
		case <-time.After(3 * time.Second):
			return
		}
		// The complete response intentionally arrives after the former 750 ms cutoff.
		time.Sleep(550 * time.Millisecond)
		scores := map[string]float64{}
		for _, key := range req.Keys {
			scores[key] = 1
		}
		_ = json.NewEncoder(conn).Encode(semanticReply{Generation: "slow", Scores: scores})
	}()
	request.Preview = func(hit Hit, coverage Coverage) error {
		require.Equal(t, &person, hit.PersonID)
		require.NotEmpty(t, hit.EpisodeTitle)
		require.NotEmpty(t, hit.Text)
		require.Empty(t, coverage.Semantic)
		close(published)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result, err := service.Search(ctx, request)
	require.NoError(t, err)
	require.Equal(t, "ready", result.Coverage.Semantic)
	require.NotEmpty(t, result.Hits)
	<-serverDone
}

func TestFailedEarlyQuotationCancelsTheSemanticRequest(t *testing.T) {
	stopped := make(chan struct{})
	_, err := awaitSemantic(context.Background(), func(ctx context.Context) semanticReply {
		<-ctx.Done()
		close(stopped)
		return semanticReply{}
	}, func() error { return ErrStaleDocument })
	require.ErrorIs(t, err, ErrStaleDocument)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("semantic lookup continued after the preview lost its source")
	}
}

func TestAnchoredTranscriptPreviewPrecedesSemanticSearch(t *testing.T) {
	for _, tc := range []struct {
		name, query string
		compare     bool
		wantEarly   bool
	}{
		{"two matched terms", "他为什么反对长期靠加班？", false, true},
		{"single common term", "加班", false, false},
		{"comparison waits for ranking", "他为什么反对长期靠加班？", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "mp-preview-")
			require.NoError(t, err)
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			path := filepath.Join(dir, "s")
			local, err := net.Listen("unix", path)
			require.NoError(t, err)
			defer local.Close()
			person := uint(42)
			rows := []searchRow{
				{ContentSearchFragment: models.ContentSearchFragment{ID: 1, EpisodeID: 5, PersonID: &person, SourceKind: SourceTranscript, AttributionStatus: "confirmed", Text: "长期靠加班堆产出会把团队拖垮。"}, ReliableAttribution: true},
				{ContentSearchFragment: models.ContentSearchFragment{ID: 2, EpisodeID: 5, PersonID: &person, SourceKind: SourceTranscript, AttributionStatus: "confirmed", Text: "加班并不是唯一出路。"}, ReliableAttribution: true},
			}
			for i := range rows {
				rows[i].Tokens = tokenString(tokenize(rows[i].Text))
			}
			previewed := make(chan uint, 1)
			probed := make(chan bool, 1)
			go func() {
				client, err := local.Accept()
				if err != nil {
					return
				}
				defer client.Close()
				_ = client.SetDeadline(time.Now().Add(time.Second))
				var payload map[string]any
				if json.NewDecoder(client).Decode(&payload) != nil {
					return
				}
				probed <- len(previewed) > 0
				_ = json.NewEncoder(client).Encode(semanticReply{
					Generation: "test", Scores: map[string]float64{
						hashText(rows[0].Text): .8, hashText(rows[1].Text): .2,
					},
				})
			}()
			req := Request{Mode: Hybrid, Query: tc.query, CompareEpisodes: tc.compare, AnchorEpisodeID: 5,
				Filter: Filter{PersonID: &person, SourceKind: SourceTranscript}}
			var coverage Coverage
			ordered, err := rankCandidates(context.Background(), rows, req, path, &coverage, func(c candidate) error {
				previewed <- c.row.ID
				return nil
			})
			require.NoError(t, err)
			require.Equal(t, "ready", coverage.Semantic)
			require.Equal(t, tc.wantEarly, <-probed)
			require.Len(t, ordered, 2)
			require.Positive(t, ordered[0].vectorRank)
			if tc.wantEarly {
				require.EqualValues(t, 1, <-previewed)
			}
		})
	}
}
