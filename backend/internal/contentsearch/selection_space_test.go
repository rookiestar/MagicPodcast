package contentsearch

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// #587: the question and the reader's selection keep separate spaces in the
// rerank request. A long selection must not crowd the candidate passages out
// of the worker's model input, so the question field carries the question
// only and the selection rides in its own field for the worker to bound.
func TestRankPayloadKeepsQuestionAndSelectionSeparate(t *testing.T) {
	question := "他为什么反对无限制加班？"
	selection := strings.Repeat("这里指他谈到加班制度的那一段，", 40) + "请结合这段语境回答。"
	payload := rankPayload(
		Request{Query: question, QueryContext: selection},
		[]string{"候选原话甲", "候选原话乙"},
		map[string][]string{},
		[2][]int{},
	)
	require.Equal(t, "rerank", payload["op"])
	require.Equal(t, question, payload["query"])
	require.Equal(t, selection, payload["query_context"])
	require.NotContains(t, payload["query"], "这里指他谈到加班制度")
	require.Contains(t, payload["query_context"], "这里指他谈到加班制度")
}

func TestRankPayloadWithoutSelectionOmitsContextFieldContent(t *testing.T) {
	payload := rankPayload(Request{Query: "加班"}, []string{"原话"}, map[string][]string{}, [2][]int{})
	require.Equal(t, "加班", payload["query"])
	require.Empty(t, payload["query_context"])
}

// The citation gate appends inline-cited sources to the participating list
// without deduplication; a repeated fragment must not make the row-count
// comparison fall short and retract a healthy answer.
func TestEvidenceCurrentIgnoresDuplicateHits(t *testing.T) {
	db := openSearchDB(t)
	service, err := NewService(db)
	require.NoError(t, err)
	library := indexBaseline(t, db, service)
	person := library.people["person-zhangsan-tech"]
	hits, err := service.Search(context.Background(), Request{
		Query:  "不加班就没有产出",
		Scope:  Scope{EpisodeIDs: library.allEpisodeIDs},
		Filter: Filter{PersonID: &person, SourceKind: SourceTranscript},
		Limit:  8,
	})
	require.NoError(t, err)
	require.NotEmpty(t, hits.Hits)
	// The same fragment twice: once as participating evidence, once cited.
	duplicated := append(append([]Hit(nil), hits.Hits...), hits.Hits[0])
	current, err := service.EvidenceCurrent(context.Background(), person, duplicated)
	require.NoError(t, err)
	require.True(t, current)
}

// #587: the vector worker derives comparison facets by splitting the text it
// receives. Recall still merges the selection, but the facets must come from
// the question alone, or a selection's trailing clauses replace the two sides
// being compared.
func TestVectorRankRequestKeepsComparisonFacetsOnTheQuestion(t *testing.T) {
	ctx := context.Background()
	db := openSearchDB(t)
	s, err := NewService(db)
	require.NoError(t, err)
	lib := indexBaseline(t, db, s)
	person := lib.people["person-zhangsan-tech"]
	dir, err := os.MkdirTemp("/tmp", "mp-vec-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	s.semanticSocket = filepath.Join(dir, "s")
	listener, err := net.Listen("unix", s.semanticSocket)
	require.NoError(t, err)
	defer listener.Close()
	sent := make(chan map[string]any, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req map[string]any
		if json.NewDecoder(conn).Decode(&req) != nil {
			return
		}
		sent <- req
		_ = json.NewEncoder(conn).Encode(semanticReply{Generation: "test", Scores: map[string]float64{}})
	}()
	question := "他以前怎么看加班，现在又怎么看招聘？"
	selection := "这一段他讲到团队扩张，后来很多岗位开始外包。最后他提到用户留存比拉新更重要"
	_, err = s.Search(ctx, Request{
		Query: question, QueryContext: selection, Mode: Vector, CompareEpisodes: true,
		Scope:  Scope{EpisodeIDs: lib.allEpisodeIDs},
		Filter: Filter{PersonID: &person, SourceKind: SourceTranscript}, Limit: 10,
	})
	require.NoError(t, err)
	req := <-sent
	require.Equal(t, "rank", req["op"])
	require.Equal(t, question+"\n"+selection, req["query"], "recall keeps the selection's terms")
	require.Equal(t, question, req["facet_query"], "facets come from the question alone")
}
