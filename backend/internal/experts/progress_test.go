package experts

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestReview766(t *testing.T) {
	for _, mode := range []string{"first", "reassigned", "removed", "career", "withdrawn", "version"} {
		t.Run(mode, func(t *testing.T) {
			c := context.Background()
			e, x := extractTestEnv(t)
			d, err := e.svc.Create(c, CreateRequest{DisplayName: "李四", Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}}})
			require.NoError(t, err)
			if mode == "first" {
				tl, err := e.svc.Timeline(c, d.ID)
				require.NoError(t, err)
				t.Logf("new: appearances=%d rows=%d pendingRebuild=%d", len(d.Appearances), len(tl.Extractions), tl.NeedsRecompute)
				require.NotEmpty(t, tl.Extractions)
				return
			}
			out := statementOutput("扩张节奏", "验证需求之前不要急着扩招。", "验证需求之前不要急着扩招。", []int{4})
			if mode == "career" {
				out.Career = []ExtractedCareer{{Title: "产品经理", Org: "案例公司", SourceNote: "无原文支持"}}
			}
			x.outputs = []ExtractOutput{out, out}
			_, err = e.svc.ExtractStatements(c, d.ID, 2)
			require.NoError(t, err)
			tl, err := e.svc.Timeline(c, d.ID)
			require.NoError(t, err)
			require.Len(t, tl.Topics, 1)
			switch mode {
			case "reassigned":
				e.setSpeech(2, 3, fact(9, 95000, "很多公司把工程效率误解为人数问题。"))
				e.svc.PersonFactsChanged(2)
			case "removed", "career":
				_, err = e.svc.RemoveAppearance(c, d.ID, d.Appearances[0].ID, "移出")
				require.NoError(t, err)
			case "withdrawn", "version":
				if mode == "withdrawn" {
					tl, err = e.svc.WithdrawStatement(c, d.ID, tl.Topics[0].Statements[0].ID, "撤销")
					require.NoError(t, err)
					require.Empty(t, tl.Topics)
				}
				f := fact(4, 40000, "我认为验证需求之前不要急着扩招。特别是现金流紧张时。")
				if mode == "version" {
					v := e.people.episodes[2]
					v.SourceVersion = "artifact-2"
					e.people.episodes[2] = v
					f.SourceVersion = "artifact-2"
				}
				e.setSpeech(2, 3, f)
				e.svc.PersonFactsChanged(2)
				_, err = e.svc.RebuildStatements(c, d.ID)
				require.NoError(t, err)
			}
			tl, err = e.svc.Timeline(c, d.ID)
			require.NoError(t, err)
			t.Logf("topics=%d career=%d calls=%d", len(tl.Topics), len(tl.Career), x.calls)
			if mode == "version" {
				require.Len(t, tl.Topics, 1)
			} else if mode == "career" {
				require.Empty(t, tl.Career)
			} else {
				require.Empty(t, tl.Topics)
			}
		})
	}
}

func TestRepostedExcerptIsNotAnIndependentComparison(t *testing.T) {
	e := chatEvidence{sources: []ChatSource{{EpisodeID: 1, Quote: "先验证，再扩招。"}, {EpisodeID: 2, Quote: "先验证 再扩招！"}}}
	require.Len(t, e.selectSources("扩招", "", time.Time{}), 1)
}

func TestTopicSearchDropsReassignedSpeech(t *testing.T) {
	env, ext := extractTestEnv(t)
	id := prepareExtractedExpert(t, env, ext)
	reads := 0
	failRead := false
	require.NoError(t, env.db.Callback().Query().After("gorm:query").Register("audit_topic_reads", func(db *gorm.DB) {
		if db.Statement.Table == "expert_statements" && db.Statement.SQL.String() != "" && strings.Contains(db.Statement.SQL.String(), "published_at ASC") {
			reads++
			if failRead {
				db.AddError(context.DeadlineExceeded)
			}
		}
	}))
	start := time.Now()
	results, err := env.svc.List(t.Context(), ListQuery{Query: "扩张节奏", Topic: "扩张节奏"})
	t.Logf("combined filter: %d timeline reads in %v", reads, time.Since(start))
	require.Equal(t, 1, reads)
	require.NoError(t, err)
	require.Len(t, results.Items, 1)
	require.Equal(t, id, results.Items[0].ID)
	require.EqualValues(t, 1, results.Total)
	require.Contains(t, results.Items[0].Topics, "扩张节奏")
	reads = 0
	next, err := env.svc.List(t.Context(), ListQuery{Topic: "扩张节奏", Offset: 1, Limit: 1})
	require.NoError(t, err)
	require.Empty(t, next.Items)
	require.EqualValues(t, 1, next.Total)
	require.Equal(t, 1, reads)
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = env.svc.List(cancelled, ListQuery{Topic: "扩张节奏"})
	require.ErrorIs(t, err, context.Canceled)
	failRead = true
	_, err = env.svc.List(t.Context(), ListQuery{Topic: "扩张节奏"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	failRead = false
	reads = 0
	res, err := env.svc.List(t.Context(), ListQuery{Topic: "扩张节奏"})
	require.NoError(t, err)
	require.Len(t, res.Items, 1)
	require.Equal(t, 1, reads)
	env.setSpeech(2, 3, fact(9, 95000, "很多公司把工程效率误解为人数问题。"))
	results, err = env.svc.List(t.Context(), ListQuery{Query: "扩张节奏"})
	require.NoError(t, err)
	require.Empty(t, results.Items)
}
