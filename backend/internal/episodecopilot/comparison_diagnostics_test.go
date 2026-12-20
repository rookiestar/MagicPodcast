package episodecopilot

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
)

type diagnosticCatalog struct{ fakeContextLoader }

func (*diagnosticCatalog) comparisonTopics(context.Context, []contentsearch.ComparisonLocation) ([]episodeTopics, error) {
	return []episodeTopics{{ID: 1}, {ID: 2}}, nil
}

type diagnosticSearch struct {
	fakeSearchModule
	failure error
}

func (*diagnosticSearch) ComparisonCorpus(context.Context, uint, contentsearch.Scope) (contentsearch.ComparisonCorpus, error) {
	return contentsearch.ComparisonCorpus{}, nil
}
func (s *diagnosticSearch) ComparisonSources(context.Context, contentsearch.ComparisonCorpus, []contentsearch.ComparisonSide) ([][]contentsearch.Hit, error) {
	return [][]contentsearch.Hit{{{EpisodeID: 2, Text: "第二期本人发言"}}}, s.failure
}

func TestComparisonFailureRetainsInitialEvidence(t *testing.T) {
	initial := []contentsearch.Hit{{EpisodeID: 1, Text: "第一期本人发言"}}
	for _, profile := range []string{"balanced", "deep"} {
		valid := json.RawMessage(`{"supported_sources":[1],"missing":[{"episode":2,"query":"另一方"}],"fully_supported":false}`)
		if profile == "balanced" {
			valid = json.RawMessage(`{"sides":[{"episode":1,"query":"第一期","source":1,"quote":"第一期本人发言"},{"episode":2,"query":"另一方","source":0,"quote":""}],"complete":false,"answer":""}`)
		}
		for _, tt := range []struct {
			reason, status string
			raw            json.RawMessage
			model, rank    error
		}{
			{"model_timeout", "unavailable", nil, context.DeadlineExceeded, nil},
			{"parse_failed", "unavailable", json.RawMessage("{"), nil, nil},
			{"invalid_plan", "unavailable", json.RawMessage("{}"), nil, nil},
			{"ranking_timeout", "busy", valid, nil, context.DeadlineExceeded},
			{"ranker_busy", "busy", valid, nil, contentsearch.ErrRankerBusy},
			{"request_too_large", "oversized", valid, nil, contentsearch.ErrComparisonOversized},
			{"index_incomplete", "unavailable", valid, nil, contentsearch.ErrComparisonIncomplete},
			{"", "refined", valid, nil, nil},
		} {
			t.Run(profile+"/"+tt.status+"_"+tt.reason, func(t *testing.T) {
				rt := newFakeRuntime(fakeExecution{result: tt.raw, createErr: tt.model})
				search := &diagnosticSearch{failure: tt.rank}
				search.result.Hits = []contentsearch.Hit{initial[0], {EpisodeID: 2}}
				s := Service{search: search, loader: &diagnosticCatalog{}, runtime: rt, workRoot: t.TempDir()}
				got, err := s.refineComparison(context.Background(), QuestionRequest{ProfileID: profile, TargetPersonID: 1}, contentsearch.Scope{EpisodeIDs: []uint{1, 2}}, initial, nil)
				require.NoError(t, err)
				require.Equal(t, tt.status, got.status)
				require.Equal(t, tt.reason, got.diagnostics.Reason)
				if tt.reason != "" {
					require.Equal(t, initial, got.hits)
				} else {
					require.Len(t, got.hits, 2)
				}
			})
		}
	}
	parent, cancel := context.WithCancel(context.Background())
	cancel()
	expired, stop := context.WithTimeout(context.Background(), -time.Second)
	defer stop()
	require.Equal(t, "caller_cancelled", comparisonFailure(parent, expired, context.DeadlineExceeded))
	require.Equal(t, "model_timeout", comparisonFailure(context.Background(), expired, context.Canceled))
}

func TestComparisonTargetQuotas(t *testing.T) {
	type hit = contentsearch.Hit
	original := make([]hit, 10)
	for i := range original {
		original[i] = hit{EpisodeID: 3, Text: string(rune('a' + i))}
	}
	a := []hit{{EpisodeID: 4, Text: "other"}, {EpisodeID: 1, Text: "甲一"}, {EpisodeID: 1, Text: "甲二"}, {EpisodeID: 1, Text: "甲三"}}
	b := []hit{{EpisodeID: 2, Text: "乙一"}, {EpisodeID: 2, Text: "乙二"}, {EpisodeID: 2, Text: "乙三"}}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 2}}}
	for _, q := range []int{2, 3} {
		out := mergeComparisonHits(original, plan, [][]hit{a, b}, 10, q)
		require.Len(t, out, 10)
		require.Contains(t, out[2*q:], a[0])
		for i := range q {
			require.Contains(t, out, a[i+1])
			require.Contains(t, out, b[i])
		}
	}
	plan.Supported = []int{10, 9, 8, 7, 6, 5, 4, 3}
	out := mergeComparisonHits(original, plan, [][]hit{a, b}, 10, 3)
	require.ElementsMatch(t, append([]hit{a[1], b[0]}, original[2:]...), out)
	original[9] = a[1]
	plan.Supported = []int{10}
	b = append([]hit{{EpisodeID: 2, Text: a[1].Text}, b[0]}, b...)
	out = mergeComparisonHits(original, plan, [][]hit{a, b}, 10, 3)
	require.Len(t, out, 10)
	require.Equal(t, a[1], out[0])
	require.Contains(t, out, b[len(b)-1])
	require.NotContains(t, out, b[0])
	plan.Missing[0].Episode = 0
	out = mergeComparisonHits(original, plan, [][]hit{a, b}, 10, 3)
	require.Contains(t, out, a[0])
	require.Contains(t, out, b[len(b)-1])
}

func TestComparisonRuntimeFailureCodeSurvivesExecution(t *testing.T) {
	for _, test := range []struct{ code, reason string }{
		{"structured_parse_failed", "parse_failed"},
		{"structured_not_object", "invalid_plan"},
		{"runtime_protocol_error", "execution_failed"},
	} {
		rt := newFakeRuntime(fakeExecution{status: codexruntime.StatusFailed, errorCode: test.code})
		s := Service{runtime: rt}
		ctx := context.Background()
		_, _, err := s.execute(ctx, "comparison", codexruntime.ExecutionRequest{}, nil, nil)
		require.Error(t, err)
		require.Equal(t, test.reason, comparisonFailure(ctx, ctx, err))
	}
}

func TestComparisonSameTargetCannotProveTwoEpisodes(t *testing.T) {
	sides := [][]contentsearch.Hit{
		{{EpisodeID: 1, Text: "相同开头，过去的条件。"}, {EpisodeID: 2, Text: "其他期"}},
		{{EpisodeID: 1, Text: "相同开头，现在的条件。"}},
	}
	p := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 1}}}
	out := mergeComparisonHits(nil, p, sides, 10, 3)
	require.Equal(t, []contentsearch.Hit{sides[0][0], sides[1][0], sides[0][1]}, out)
	verdict := comparisonPlan{FullySupported: true, Missing: []contentsearch.ComparisonSide{}, Supported: []int{1, 2}}
	require.False(t, verdict.coversComparison(out))
}

func TestComparisonInvalidatedEvidenceStopsBeforeModel(t *testing.T) {
	search := &diagnosticSearch{}
	search.fragmentBroken = true
	rt := newFakeRuntime()
	s := Service{search: search, loader: &diagnosticCatalog{}, runtime: rt}
	got, err := s.refineComparison(context.Background(), QuestionRequest{TargetPersonID: 1}, contentsearch.Scope{EpisodeIDs: []uint{1, 2}}, []contentsearch.Hit{{EpisodeID: 1, Text: "已撤销"}}, nil)
	require.ErrorIs(t, err, contentsearch.ErrStaleDocument)
	require.Empty(t, got.hits)
	require.Equal(t, "stale", got.diagnostics.Reason)
	require.Empty(t, rt.Requests())
}

func TestComparisonWrongHintOnlyCompetesAfterProtectedSources(t *testing.T) {
	type hit = contentsearch.Hit
	original := []hit{{EpisodeID: 1, Text: "original"}, {EpisodeID: 1, Text: "supported"}}
	plan := comparisonPlan{Supported: []int{2}, Missing: []contentsearch.ComparisonSide{{Episode: 2}}}
	side := []hit{{EpisodeID: 3, Text: "better match"}, {EpisodeID: 2, Text: "first"}, {EpisodeID: 2, Text: "second"}, {EpisodeID: 2, Text: "third"}}
	out := mergeComparisonHits(original, plan, [][]hit{side}, 6, 3)
	require.Equal(t, []hit{original[1], side[1], side[2], side[3], original[0], side[0]}, out)
	require.Equal(t, out[:4], mergeComparisonHits(original, plan, [][]hit{side}, 4, 3))
}

func TestSharedEpisodeHintUsesOnlySpareSeatsForCorroboratedEpisodes(t *testing.T) {
	type hit = contentsearch.Hit
	original := []hit{{EpisodeID: 2, Text: "first mention"}, {EpisodeID: 1, Text: "initial topic"}}
	sides := [][]hit{
		{{EpisodeID: 1, Text: "a1"}, {EpisodeID: 1, Text: "a2"}, {EpisodeID: 1, Text: "a3"}},
		{{EpisodeID: 1, Text: "b1"}, {EpisodeID: 3, Text: "unrelated"}, {EpisodeID: 1, Text: "b2"}, {EpisodeID: 1, Text: "b3"}, {EpisodeID: 2, Text: "other perspective"}},
	}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 1}}}
	protected := []hit{sides[0][0], sides[1][0], sides[0][1], sides[1][2], sides[0][2], sides[1][3]}
	require.Equal(t, protected, mergeComparisonHits(original, plan, sides, 6, 3))
	out := mergeComparisonHits(original, plan, sides, 8, 3)
	require.Equal(t, protected, out[:6])
	require.ElementsMatch(t, []hit{original[0], sides[1][4]}, out[6:])
}

func TestDifferentHintsAllowAnAlternativeOnlyAfterBothReserves(t *testing.T) {
	type hit = contentsearch.Hit
	original := []hit{{EpisodeID: 3, Text: "initial"}, {EpisodeID: 1, Text: "another"}}
	sides := [][]hit{
		{{EpisodeID: 1, Text: "a1"}, {EpisodeID: 1, Text: "a2"}, {EpisodeID: 1, Text: "a3"}},
		{{EpisodeID: 2, Text: "b1"}, {EpisodeID: 4, Text: "unrelated"}, {EpisodeID: 2, Text: "b2"}, {EpisodeID: 3, Text: "stronger evidence"}, {EpisodeID: 2, Text: "b3"}},
	}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 2}}}
	out := mergeComparisonHits(original, plan, sides, 8, 3)
	require.Equal(t, []hit{sides[0][0], sides[1][0], sides[0][1], sides[1][2], sides[0][2], sides[1][4]}, out[:6])
	require.ElementsMatch(t, []hit{original[0], sides[1][3]}, out[6:])
}

func TestUnknownSideKeepsItsBestHitEvenWhenOtherSideTargetsThatEpisode(t *testing.T) {
	type hit = contentsearch.Hit
	original := []hit{{EpisodeID: 2, Text: "earlier"}}
	sides := [][]hit{{{EpisodeID: 1, Text: "best for first"}}, {{EpisodeID: 1, Text: "best for second"}, {EpisodeID: 2, Text: "other"}}}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{}, {Episode: 1}}}
	require.Equal(t, []hit{sides[1][0], sides[0][0]}, mergeComparisonHits(original, plan, sides, 2, 1))
}

func TestMixedHintsCompeteBeyondReservedPlaces(t *testing.T) {
	type hit = contentsearch.Hit
	initial := []hit{{EpisodeID: 1, Text: "prior"}, {EpisodeID: 2, Text: "lead"}, {EpisodeID: 3, Text: "extra"}, {EpisodeID: 4, Text: "more"}, {EpisodeID: 5, Text: "last"}}
	named := []hit{{EpisodeID: 1, Text: "one"}, {EpisodeID: 1, Text: "two"}, {EpisodeID: 1, Text: "three"}, {EpisodeID: 3, Text: "mixed"}, {EpisodeID: 1, Text: "four"}, {EpisodeID: 4, Text: "mixed2"}, {EpisodeID: 1, Text: "five"}}
	unknown := []hit{{EpisodeID: 2, Text: "unnamed"}, {EpisodeID: 5, Text: "alternative"}}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {}}}
	out := mergeComparisonHits(initial, plan, [][]hit{named, unknown}, 10, 3)
	require.Equal(t, named[:3], out[:3])
	require.Contains(t, out, unknown[0])
	require.Contains(t, out, unknown[1])
	require.Contains(t, out, named[6])
}

func TestMixedHintsRetainCorroboratedAlternativeWhenOneTargetIsWrong(t *testing.T) {
	type hit = contentsearch.Hit
	original := []hit{{EpisodeID: 2, Text: "alternative"}}
	sides := [][]hit{
		{{EpisodeID: 1, Text: "first side"}, {EpisodeID: 3, Text: "other"}},
		{{EpisodeID: 1, Text: "a"}, {EpisodeID: 1, Text: "b"}, {EpisodeID: 1, Text: "c"}, {EpisodeID: 1, Text: "d"}, {EpisodeID: 2, Text: "second side"}},
	}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{}, {Episode: 1}}}
	out := mergeComparisonHits(original, plan, sides, 6, 3)
	require.Equal(t, sides[1][:3], out[:3])
	require.Contains(t, out, sides[0][0])
	require.Contains(t, out, sides[1][4])
}

func TestSharedTargetAllowsEachQueryItsOwnAlternative(t *testing.T) {
	type hit = contentsearch.Hit
	initial := []hit{{EpisodeID: 2, Text: "lead"}}
	sides := [][]hit{
		{{EpisodeID: 1, Text: "first"}, {EpisodeID: 2, Text: "related"}},
		{{EpisodeID: 1, Text: "second"}, {EpisodeID: 3, Text: "noise"}, {EpisodeID: 2, Text: "answer"}},
	}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 1}}}
	out := mergeComparisonHits(initial, plan, sides, 5, 1)
	require.Equal(t, []hit{sides[0][0], sides[1][0]}, out[:2])
	require.Contains(t, out, sides[1][2])
	require.Contains(t, out, sides[0][1])
}

func TestMixedHintsProtectEachQueryWhenBothLeadWithSameEpisode(t *testing.T) {
	type hit = contentsearch.Hit
	initial := []hit{{EpisodeID: 2, Text: "lead"}, {EpisodeID: 1, Text: "a"}}
	unnamed := []hit{{EpisodeID: 1, Text: "first"}, {EpisodeID: 2, Text: "background"}, {EpisodeID: 3, Text: "noise"}, {EpisodeID: 1, Text: "first detail"}}
	named := []hit{{EpisodeID: 1, Text: "a"}, {EpisodeID: 2, Text: "second detail"}, {EpisodeID: 1, Text: "b"}, {EpisodeID: 1, Text: "c"}, {EpisodeID: 1, Text: "d"}, {EpisodeID: 1, Text: "e"}, {EpisodeID: 1, Text: "f"}}
	for _, reverse := range []bool{true, false} {
		plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{}, {Episode: 1}}}
		sides := [][]hit{unnamed, named}
		if reverse {
			plan.Missing[0], plan.Missing[1] = plan.Missing[1], plan.Missing[0]
			sides[0], sides[1] = sides[1], sides[0]
		}
		out := mergeComparisonHits(initial, plan, sides, 10, 3)
		require.Len(t, out, 10)
		require.Equal(t, []hit{named[0], named[2], named[3]}, out[:3])
		require.Contains(t, out, unnamed[3])
		require.Contains(t, out, named[1])
	}
}

func TestMixedHintsWithDistinctLeadsKeepUnnamedTopRanks(t *testing.T) {
	type hit = contentsearch.Hit
	initial := []hit{{EpisodeID: 2, Text: "lead"}, {EpisodeID: 1, Text: "a"}}
	unnamed := []hit{{EpisodeID: 3, Text: "different lead"}, {EpisodeID: 1, Text: "one"}, {EpisodeID: 1, Text: "two"}, {EpisodeID: 2, Text: "weak alternative"}}
	named := []hit{{EpisodeID: 1, Text: "a"}, {EpisodeID: 2, Text: "second detail"}, {EpisodeID: 1, Text: "b"}, {EpisodeID: 1, Text: "c"}, {EpisodeID: 1, Text: "d"}, {EpisodeID: 1, Text: "e"}}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{}, {Episode: 1}}}
	out := mergeComparisonHits(initial, plan, [][]hit{unnamed, named}, 10, 3)
	require.Contains(t, out, unnamed[2])
	require.Contains(t, out, named[1])
}

type queryRecorder struct {
	diagnosticSearch
	sides []contentsearch.ComparisonSide
}

func (s *queryRecorder) ComparisonSources(_ context.Context, _ contentsearch.ComparisonCorpus, sides []contentsearch.ComparisonSide) ([][]contentsearch.Hit, error) {
	s.sides = sides
	return make([][]contentsearch.Hit, len(sides)), nil
}

func TestComparisonPreservesSeparatedQuestionsWhenRewritesLoseDetails(t *testing.T) {
	for _, tt := range []struct {
		q          string
		supplement bool
	}{
		{"你说工具能跨界做哪些事；另一集怎样追问即将推出的服务？请给出处。", true},
		{"你说工具能跨界做哪些事，怎样追问即将推出的服务？", false},
		{"比较；例子；结论", false},
	} {
		raw := json.RawMessage(`{"sides":[{"episode":0,"query":"应用场景","source":0,"quote":""},{"episode":2,"query":"问产品","source":0,"quote":""}],"complete":false,"answer":""}`)
		search := &queryRecorder{}
		search.result.Hits = []contentsearch.Hit{{EpisodeID: 1, Text: "背景"}, {EpisodeID: 2}}
		rt := newFakeRuntime(fakeExecution{result: raw})
		s := Service{search: search, loader: &diagnosticCatalog{}, runtime: rt, workRoot: t.TempDir()}
		_, err := s.refineComparison(context.Background(), QuestionRequest{ProfileID: "balanced", TargetPersonID: 1, Question: tt.q}, contentsearch.Scope{EpisodeIDs: []uint{1, 2}}, search.result.Hits, nil)
		require.NoError(t, err)
		require.Len(t, search.sides, 2)
		require.Len(t, rt.Requests(), 1)
		prompt := rt.Requests()[0].Prompt
		require.Equal(t, tt.supplement, strings.Contains(prompt, "每方只写一个"))
		require.Equal(t, !tt.supplement, strings.Contains(prompt, comparisonSearchGuidance))
		require.Contains(t, prompt, tt.q)
		a, b := search.sides[0].Query, search.sides[1].Query
		if tt.supplement {
			require.Contains(t, a, "跨界")
			require.Contains(t, b, "马上要推出")
			require.Contains(t, b, "问产品")
			require.NotContains(t, b, "出处")
			require.NotContains(t, b, "跨界")
			require.NotContains(t, a, "服务")
		} else {
			require.Equal(t, "应用场景", a)
			require.Equal(t, "问产品", b)
		}
	}
}

func TestMixedHintsKeepStrongAlternativeFromNamedSearch(t *testing.T) {
	type hit = contentsearch.Hit
	initial := []hit{{EpisodeID: 2, Text: "lead"}, {EpisodeID: 1, Text: "a"}}
	unnamed := []hit{{EpisodeID: 3, Text: "unrelated"}, {EpisodeID: 4, Text: "topic"}, {EpisodeID: 2, Text: "aside"}}
	named := []hit{{EpisodeID: 1, Text: "a"}, {EpisodeID: 2, Text: "context"}, {EpisodeID: 2, Text: "answer"}, {EpisodeID: 1, Text: "b"}, {EpisodeID: 1, Text: "c"}, {EpisodeID: 1, Text: "d"}, {EpisodeID: 1, Text: "e"}}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{}, {Episode: 1}}}
	out := mergeComparisonHits(initial, plan, [][]hit{unnamed, named}, 10, 3)
	require.Len(t, out, 10)
	require.Equal(t, []hit{named[0], named[3], named[4]}, out[:3])
	require.Contains(t, out, named[2])
}

func TestMixedHintsKeepIndependentLocalRanksAfterDifferentLead(t *testing.T) {
	type hit = contentsearch.Hit
	initial := []hit{{EpisodeID: 2, Text: "initial"}, {EpisodeID: 1, Text: "a"}}
	unnamed := []hit{{EpisodeID: 3, Text: "lead"}, {EpisodeID: 1, Text: "one"}, {EpisodeID: 1, Text: "two"}, {EpisodeID: 1, Text: "three"}}
	named := []hit{{EpisodeID: 1, Text: "a"}, {EpisodeID: 2, Text: "alternative"}, {EpisodeID: 1, Text: "b"}, {EpisodeID: 1, Text: "c"}, {EpisodeID: 1, Text: "d"}, {EpisodeID: 1, Text: "e"}}
	for _, rev := range []bool{false, true} {
		plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{}, {Episode: 1}}}
		sides := [][]hit{unnamed, named}
		if rev {
			plan.Missing[0], plan.Missing[1] = plan.Missing[1], plan.Missing[0]
			sides[0], sides[1] = sides[1], sides[0]
		}
		out := mergeComparisonHits(initial, plan, sides, 10, 3)
		require.Len(t, out, 10)
		require.Equal(t, []hit{named[0], named[2], named[3]}, out[:3])
		for _, h := range append(unnamed, initial[0], named[1]) {
			require.Contains(t, out, h)
		}
	}
}

func TestComparisonFullSupportStillAdmitsMissingSides(t *testing.T) {
	type hit = contentsearch.Hit
	var original []hit
	var supported []int
	for i := range 10 {
		original = append(original, hit{EpisodeID: 1, Text: string(rune('a' + i))})
		supported = append(supported, i+1)
	}
	a, b := hit{EpisodeID: 2, Text: "第二期"}, hit{EpisodeID: 3, Text: "第三期"}
	plan := comparisonPlan{Supported: supported, Missing: []contentsearch.ComparisonSide{{Episode: 2}}}
	for _, target := range []uint{2, 0} {
		plan.Missing[0].Episode = target
		for _, side := range [][]hit{nil, {original[0]}, {original[0], a}} {
			out := mergeComparisonHits(original, plan, [][]hit{side}, 10, 3)
			if len(side) < 2 {
				require.Equal(t, original, out)
				continue
			}
			require.Len(t, out, 10)
			require.Equal(t, original[:9], out[:9])
			require.Equal(t, a, out[9])
		}
	}
	plan.Missing = []contentsearch.ComparisonSide{{Episode: 2}, {Episode: 3}}
	out := mergeComparisonHits(original, plan, [][]hit{{b, a}, {b}}, 10, 3)
	require.Equal(t, original[:8], out[:8])
	require.Equal(t, []hit{a, b}, out[8:])
}

func TestDifferentHintsKeepDistinctLeadsFromSameEpisodeAfterReserves(t *testing.T) {
	type hit = contentsearch.Hit
	initial := []hit{{EpisodeID: 3, Text: "third initial"}, {EpisodeID: 4, Text: "fourth initial"}}
	sides := [][]hit{
		{{EpisodeID: 2, Text: "first clue"}, {EpisodeID: 1, Text: "a"}, {EpisodeID: 2, Text: "supporting detail"}, {EpisodeID: 1, Text: "b"}, {EpisodeID: 1, Text: "c"}},
		{{EpisodeID: 2, Text: "second clue"}, {EpisodeID: 3, Text: "alternative"}, {EpisodeID: 4, Text: "more"}, {EpisodeID: 2, Text: "d"}, {EpisodeID: 2, Text: "e"}},
	}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 2}}}
	for _, reverse := range []bool{false, true} {
		if reverse {
			sides[0], sides[1] = sides[1], sides[0]
			plan.Missing[0], plan.Missing[1] = plan.Missing[1], plan.Missing[0]
		}
		out := mergeComparisonHits(initial, plan, sides, 10, 3)
		require.Len(t, out, 10)
		for i, side := range sides {
			require.Contains(t, out, side[0])
			for _, candidate := range side {
				if candidate.EpisodeID == plan.Missing[i].Episode {
					require.Contains(t, out[:6], candidate)
				}
			}
		}
		require.Contains(t, out, hit{EpisodeID: 3, Text: "alternative"})
		require.Contains(t, out, hit{EpisodeID: 2, Text: "supporting detail"})
		tight := mergeComparisonHits(initial, plan, sides, 9, 3)
		require.Contains(t, tight, hit{EpisodeID: 3, Text: "alternative"})
	}
}

func TestDifferentHintsCompeteForOtherTargetEvenWhenLeadsDiffer(t *testing.T) {
	type hit = contentsearch.Hit
	initial := []hit{{EpisodeID: 3, Text: "initial alternative"}, {EpisodeID: 4, Text: "unrelated"}}
	sides := [][]hit{
		{{EpisodeID: 1, Text: "a"}, {EpisodeID: 2, Text: "setup"}, {EpisodeID: 2, Text: "detail"}, {EpisodeID: 1, Text: "b"}, {EpisodeID: 1, Text: "c"}},
		{{EpisodeID: 2, Text: "d"}, {EpisodeID: 3, Text: "alternative"}, {EpisodeID: 2, Text: "e"}, {EpisodeID: 2, Text: "f"}, {EpisodeID: 4, Text: "unrelated again"}},
	}
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 2}}}
	for range 2 {
		out := mergeComparisonHits(initial, plan, sides, 10, 3)
		require.Len(t, out, 10)
		require.Contains(t, out, hit{EpisodeID: 2, Text: "detail"})
		require.Contains(t, out, hit{EpisodeID: 2, Text: "setup"})
		require.Contains(t, out, hit{EpisodeID: 3, Text: "alternative"})
		sides[0], sides[1] = sides[1], sides[0]
		plan.Missing[0], plan.Missing[1] = plan.Missing[1], plan.Missing[0]
	}
}

func TestCrossTargetPrefersAnAnswerToTheInterviewQuestion(t *testing.T) {
	type hit = contentsearch.Hit
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 2}}}
	setup := hit{EpisodeID: 2, Text: "你觉得怎样才能做好？"}
	claim := hit{EpisodeID: 2, Text: "关键在于能不能做好。"}
	detail := hit{EpisodeID: 2, Text: "具体要看判断力和执行速度。"}
	for _, sameLead := range []bool{true, false} {
		a := []hit{setup, {EpisodeID: 1, Text: "a1"}, claim, detail, {EpisodeID: 1, Text: "a2"}, {EpisodeID: 1, Text: "a3"}}
		if !sameLead {
			a[0], a[1] = a[1], a[0]
		}
		b := []hit{{EpisodeID: 2, Text: "b1"}, {EpisodeID: 2, Text: "b2"}, {EpisodeID: 2, Text: "b3"}, {EpisodeID: 3, Text: "alternative"}}
		out := mergeComparisonHits([]hit{{EpisodeID: 3, Text: "initial"}}, plan, [][]hit{a, b}, 10, 3)
		require.Len(t, out, 10)
		require.Contains(t, out, claim)
		require.Contains(t, out, detail)
		require.NotContains(t, out, setup)
		require.Contains(t, out, b[3])
	}
}

func TestCrossTargetDoesNotDisplaceStrongAlternativeWithLowRankedHits(t *testing.T) {
	type hit = contentsearch.Hit
	plan := comparisonPlan{Missing: []contentsearch.ComparisonSide{{Episode: 1}, {Episode: 2}}}
	question := hit{EpisodeID: 3, Text: "能举个例子吗？"}
	answer := hit{EpisodeID: 3, Text: "我举一个例子。"}
	side := []hit{question, answer, {EpisodeID: 3, Text: "接下来呢？"}, {EpisodeID: 3, Text: "还有呢？"}, {EpisodeID: 2, Text: "weak"}, {EpisodeID: 2, Text: "weaker"}, {EpisodeID: 2, Text: "weakest"}, {EpisodeID: 1, Text: "a1"}, {EpisodeID: 1, Text: "a2"}, {EpisodeID: 1, Text: "a3"}}
	other := []hit{{EpisodeID: 2, Text: "b1"}, {EpisodeID: 2, Text: "b2"}, {EpisodeID: 2, Text: "b3"}}
	initial := []hit{other[0], question, {EpisodeID: 4, Text: "other"}, {EpisodeID: 5, Text: "unrelated"}}
	side = append(side, hit{EpisodeID: 4, Text: "alternative"}, hit{EpisodeID: 5, Text: "more"})
	out := mergeComparisonHits(initial, plan, [][]hit{side, other}, 10, 3)
	require.Contains(t, out, answer)
}

func TestAlternativeEpisodePrefersStatementOverSecondQuestion(t *testing.T) {
	type hit = contentsearch.Hit
	first := hit{EpisodeID: 3, Text: "你怎么看？"}
	followup := hit{EpisodeID: 3, Text: "为什么呢？"}
	answer := hit{EpisodeID: 3, Text: "我们需要先了解用户。"}
	sides := [][]hit{{{EpisodeID: 1, Text: "其他内容"}, followup, answer}}
	best, ok := bestSupplementForEpisode(sides, first, 3)
	require.True(t, ok)
	require.Equal(t, answer, best)
	best, ok = bestSupplementForEpisode(sides, first, 2)
	require.True(t, ok)
	require.Equal(t, followup, best)
}
