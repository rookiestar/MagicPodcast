// expert-eval：专家库 #767 跨集认人能力回放评测（工单 #767）。
//
// 在隔离数据库副本上按发布时间顺序重放人物识别草稿，模拟两种自动采用策略，
// 与人工确认结果对照，输出可复查的组合级报告：
//   - 每类证据组合的正确出场 / 正确片段 / 漏收 / 误收 / 无人工对照，分子分母显式；
//   - 开发 / 验收两个样本分区分别统计（按节目哈希切分）；
//   - 场景覆盖表（同名同集、跨节目、常驻、代班、混声、转述等，按样本实际标记）；
//   - 每 10 集人工处理量。
//
// 只读评测：不写任何业务表。用法：
//
//	expert-eval -dsn "file:...sqlite?mode=ro" -out /path/to/report-dir
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// —— 数据结构 ——

var debugEval bool

type episodeRow struct {
	ID           uint
	PodcastID    uint
	Title        string
	PublishedAt  time.Time
	PodcastTitle string
}

type matchRelation struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
}

type draftMatch struct {
	Relation     *matchRelation `json:"relation"`
	Applied      bool           `json:"applied"`
	IdentityNote string         `json:"identity_note"`
	Key          string         `json:"key"`
	PersonID     uint           `json:"person_id"`
	DisplayName  string         `json:"display_name"`
	SpeakerLabel string         `json:"speaker_label"`
	Orders       []int          `json:"orders"`
	Uncertain    bool           `json:"uncertain"`
}

type draftRow struct {
	ID            uint
	EpisodeID     uint
	Revision      uint
	SourceVersion string
	Matches       []draftMatch
}

type confirmationRow struct {
	EpisodeID     uint
	Kind          string
	PersonID      *uint
	SourceVersion string
	FragmentOrder int
	DisplayName   string
	Status        string
}

type attributionRow struct {
	EpisodeID     uint
	PersonID      *uint
	SourceVersion string
	FragmentOrder int
	Status        string
}

type appearanceRow struct {
	EpisodeID uint
	PersonID  uint
	Status    string
}

// —— 统计 ——

type counters struct {
	Appearances      int `json:"appearances_adopted"`
	Correct          int `json:"correct"`
	Wrong            int `json:"wrong"`
	Unmatched        int `json:"unmatched"`
	Missed           int `json:"missed"`
	Pending          int `json:"pending_review"`
	UncertainFlagged int `json:"uncertain_flagged"`
	Fragments        int `json:"fragments_adopted"`
	FragmentsRight   int `json:"fragments_right"`
	FragmentsWrong   int `json:"fragments_wrong"`
}

func (c counters) accuracy() float64 {
	denom := c.Correct + c.Wrong
	if denom == 0 {
		return -1
	}
	return float64(c.Correct) / float64(denom)
}

type policyStats struct {
	Key        string               `json:"key"`
	Name       string               `json:"name"`
	PerCombo   map[string]*counters `json:"per_combination"`
	PerPart    map[string]*counters `json:"per_partition"`
	All        counters             `json:"overall"`
	PendingSum int                  `json:"-"`
	Episodes   int                  `json:"episodes_with_drafts"`
}

func newPolicyStats(key, name string) *policyStats {
	return &policyStats{
		Key:      key,
		Name:     name,
		PerCombo: map[string]*counters{},
		PerPart:  map[string]*counters{},
	}
}

func (p *policyStats) counter(store map[string]*counters, key string) *counters {
	c, ok := store[key]
	if !ok {
		c = &counters{}
		store[key] = c
	}
	return c
}

// —— 主流程 ——

func main() {
	debug := flag.Bool("debug", false, "print per-match policy decisions")
	dsn := flag.String("dsn", "", "readonly dsn of the isolated replay database")
	out := flag.String("out", "", "output directory for report.md / report.json")
	flag.Parse()
	debugEval = *debug
	if *dsn == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "-dsn 与 -out 必填")
		os.Exit(2)
	}
	db, err := gorm.Open(sqlite.Open(*dsn), &gorm.Config{Logger: logger.Discard})
	exitOn(err)
	exitOn(db.Exec("SELECT 1").Error)

	episodes := loadEpisodes(db)
	drafts := loadDrafts(db)
	confirmations := loadConfirmations(db)
	attributions := loadAttributions(db)
	appearanceRows := loadAppearances(db)

	// 发布时间顺序重放。
	sort.Slice(episodes, func(i, j int) bool {
		if episodes[i].PublishedAt.Equal(episodes[j].PublishedAt) {
			return episodes[i].ID < episodes[j].ID
		}
		return episodes[i].PublishedAt.Before(episodes[j].PublishedAt)
	})
	partition := map[uint]string{}
	for _, ep := range episodes {
		partition[ep.PodcastID] = partitionName(ep.PodcastID)
	}

	policies := []*policyStats{
		newPolicyStats("direct", "直接证据路径（仅 direct）"),
		newPolicyStats("direct_qualified_inferred", "综合证据路径（direct + 往期人工身份支持的 inferred）"),
	}

	// 往期知识：仅由「已重放剧集」的人工确认构成，避免未来信息泄漏。
	priorPersonIDs := map[uint]bool{}
	priorNames := map[string]bool{}

	appearanceIndex := buildAppearanceIndex(appearanceRows)
	// 全局场景标记：personID → 出现过的集合，用于场景覆盖统计。
	personPodcasts := map[uint]map[uint]bool{}
	personIdentityNotes := map[uint]map[string]bool{}

	for _, ep := range episodes {
		draft, hasDraft := drafts[ep.ID]
		confView := confirmationsByEpisode(confirmations, ep.ID)
		attrView := attributionsByEpisode(attributions, ep.ID)
		apcView := appearanceIndex[ep.ID]

		// 场景素材积累（按人物聚合）。
		for personID := range apcView.confirmed {
			if personPodcasts[personID] == nil {
				personPodcasts[personID] = map[uint]bool{}
			}
			personPodcasts[personID][ep.PodcastID] = true
		}
		if hasDraft {
			for _, m := range draft.Matches {
				if m.PersonID != 0 && m.IdentityNote != "" {
					if personIdentityNotes[m.PersonID] == nil {
						personIdentityNotes[m.PersonID] = map[string]bool{}
					}
					personIdentityNotes[m.PersonID][strings.TrimSpace(m.IdentityNote)] = true
				}
			}
		}

		for _, stats := range policies {
			if !hasDraft {
				continue
			}
			stats.Episodes++
			for _, m := range draft.Matches {
				combo := combinationOf(m)
				part := partition[ep.PodcastID]
				adopt := false
				switch stats.Key {
				case "direct":
					adopt = m.Relation != nil && m.Relation.State == "direct" && !m.Uncertain
				case "direct_qualified_inferred":
					if m.Relation != nil && !m.Uncertain && len(m.Orders) > 0 {
						if m.Relation.State == "direct" {
							adopt = true
						} else if m.Relation.State == "inferred" {
							adopt = (m.PersonID != 0 && priorPersonIDs[m.PersonID]) ||
								priorNames[normalizeName(m.DisplayName)]
							if debugEval {
								fmt.Printf("[eval] ep=%d person=%d name=%q priorID=%v priorName=%v -> adopt=%v\n",
									ep.ID, m.PersonID, m.DisplayName, priorPersonIDs[m.PersonID], priorNames[normalizeName(m.DisplayName)], adopt)
							}
						}
					}
				}
				cc := stats.counter(stats.PerCombo, combo)
				pc := stats.counter(stats.PerPart, part)
				if adopt {
					verdict := classifyAdoption(m, apcView, attrView)
					if verdict == "unmatched" {
						cc.Unmatched++
						pc.Unmatched++
						stats.All.Unmatched++
					} else {
						cc.Appearances++
						pc.Appearances++
						stats.All.Appearances++
						score := fragmentScore(m, attrView)
						cc.Fragments += score.total
						cc.FragmentsRight += score.right
						cc.FragmentsWrong += score.wrong
						pc.Fragments += score.total
						pc.FragmentsRight += score.right
						pc.FragmentsWrong += score.wrong
						stats.All.Fragments += score.total
						stats.All.FragmentsRight += score.right
						stats.All.FragmentsWrong += score.wrong
						if verdict == "correct" {
							cc.Correct++
							pc.Correct++
							stats.All.Correct++
						} else {
							cc.Wrong++
							pc.Wrong++
							stats.All.Wrong++
						}
					}
				} else {
					if m.Uncertain {
						cc.UncertainFlagged++
						pc.UncertainFlagged++
						stats.All.UncertainFlagged++
					}
					// 未自动采用：若人工确有确认（用户处理过），记漏收；同时计入人工处理量。
					if hasUserTruth(m, confView) {
						cc.Missed++
						pc.Missed++
						stats.All.Missed++
					}
					cc.Pending++
					pc.Pending++
					stats.All.Pending++
					stats.PendingSum++
				}
			}
		}

		// 重放推进：本集人工结果进入往期知识。
		for personID := range apcView.confirmed {
			priorPersonIDs[personID] = true
			if name := apcView.confirmedNamesByID[personID]; name != "" {
				priorNames[normalizeName(name)] = true
			}
		}
	}

	// 每个人物的确认出场数与所在节目（场景覆盖用）。
	personEpisodeCount := map[uint]int{}
	for _, rows := range buildAppearanceIndex(loadAppearances(db)) {
		for personID := range rows.confirmed {
			personEpisodeCount[personID]++
		}
	}
	// 场景覆盖（按样本实际内容统计）。
	scenes := map[string]int{}
	confirmedNames := map[uint]string{}
	for _, row := range loadConfirmations(db) {
		if row.Kind == "person_name" && row.Status == "confirmed" && row.PersonID != nil && row.DisplayName != "" {
			confirmedNames[*row.PersonID] = row.DisplayName
		}
	}
	nameCountByEpisode := map[uint]map[string]int{}
	for _, row := range loadAppearances(db) {
		if row.Status != "confirmed" {
			continue
		}
		if nameCountByEpisode[row.EpisodeID] == nil {
			nameCountByEpisode[row.EpisodeID] = map[string]int{}
		}
		if name := confirmedNames[row.PersonID]; name != "" {
			nameCountByEpisode[row.EpisodeID][normalizeName(name)]++
		}
	}
	for _, counts := range nameCountByEpisode {
		for _, n := range counts {
			if n > 1 {
				scenes["同名同集(确认出场)"]++
				break
			}
		}
	}
	for _, draft := range drafts {
		for _, m := range draft.Matches {
			if m.Relation == nil {
				continue
			}
			reason := m.Relation.Reason
			switch {
			case strings.Contains(reason, "代班") || strings.Contains(reason, "代播"):
				scenes["代班线索"]++
			case strings.Contains(reason, "混声") || strings.Contains(reason, "混杂"):
				scenes["混声线索"]++
			case strings.Contains(reason, "转述") || strings.Contains(reason, "引用") || strings.Contains(reason, "剪辑"):
				scenes["转述/引用线索"]++
			}
		}
	}

	report := renderReport(episodes, drafts, policies, personPodcasts, personIdentityNotes, partition, personEpisodeCount, scenes)
	exitOn(os.MkdirAll(*out, 0o700))
	exitOn(os.WriteFile(filepath.Join(*out, "report.json"), []byte(report.json), 0o600))
	exitOn(os.WriteFile(filepath.Join(*out, "report.md"), []byte(report.markdown), 0o600))
	fmt.Printf("report written to %s/{report.md,report.json}\n", *out)
	fmt.Print(report.summary)
}

// —— 采用判定 ——

func combinationOf(m draftMatch) string {
	if m.Relation == nil {
		return "no_relation(人工建立)"
	}
	names := map[string]string{
		"direct":           "direct(直接证据)",
		"inferred":         "inferred(综合推断)",
		"insufficient":     "insufficient(证据不足)",
		"invalid_evidence": "invalid_evidence(证据无效)",
		"conflict":         "conflict(冲突)",
		"not_assessed":     "not_assessed(未评估)",
		"unbound":          "unbound(未绑定)",
	}
	if name, ok := names[m.Relation.State]; ok {
		return name
	}
	return m.Relation.State
}

const (
	verdictCorrect   = "correct"
	verdictWrong     = "wrong"
	verdictUnmatched = "unmatched"
)

// classifyAdoption：correct=人物获人工确认且片段归属一致；
// wrong=片段被人工判给他人或人物被排除；unmatched=无人工对照。
func classifyAdoption(m draftMatch, apcs appearanceView, attrs attributionView) string {
	if m.PersonID == 0 {
		return verdictUnmatched
	}
	if apcs.excluded[m.PersonID] {
		return verdictWrong
	}
	if !apcs.confirmed[m.PersonID] {
		score := fragmentScore(m, attrs)
		if score.total > 0 && score.right == 0 && score.wrong > 0 {
			return verdictWrong
		}
		return verdictUnmatched
	}
	score := fragmentScore(m, attrs)
	if score.total > 0 && score.right == 0 && score.wrong > 0 {
		return verdictWrong
	}
	return verdictCorrect
}

type fragScore struct{ total, right, wrong int }

func fragmentScore(m draftMatch, attrs attributionView) fragScore {
	score := fragScore{}
	for _, order := range m.Orders {
		entry, ok := attrs.byOrder[order]
		if !ok {
			continue
		}
		score.total++
		switch {
		case entry.status == "confirmed" && entry.owner != nil && *entry.owner == m.PersonID:
			score.right++
		case entry.owner != nil && *entry.owner != m.PersonID:
			score.wrong++
		}
	}
	return score
}

func hasUserTruth(m draftMatch, confs confirmationView) bool {
	if m.PersonID != 0 && confs.personIDs[m.PersonID] {
		return true
	}
	return confs.names[normalizeName(m.DisplayName)]
}

func normalizeName(name string) string {
	return strings.TrimSpace(strings.ToLower(name))
}

func partitionName(podcastID uint) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(fmt.Sprintf("expert766-partition:%d", podcastID)))
	if h.Sum32()%2 == 0 {
		return "dev"
	}
	return "acceptance"
}

// —— 报告 ——

type reportOut struct{ json, markdown, summary string }

func renderReport(episodes []episodeRow, drafts map[uint]draftRow, policies []*policyStats,
	personPodcasts map[uint]map[uint]bool, personNotes map[uint]map[string]bool, partition map[uint]string,
	personEpisodeCount map[uint]int, scenes map[string]int) reportOut {

	draftEpisodes := 0
	partitionEpisodes := map[string]int{}
	for _, ep := range episodes {
		partitionEpisodes[partition[ep.PodcastID]]++
		if _, ok := drafts[ep.ID]; ok {
			draftEpisodes++
		}
	}

	var md strings.Builder
	md.WriteString("# 专家库 #767 · 跨集认人能力回放报告\n\n")
	md.WriteString(fmt.Sprintf("- 库内副本全集 %d 集（背景）；**评测分母 = 带识别草稿的剧集 %d**（dev %d / acceptance %d，按节目哈希分区）\n",
		len(episodes), draftEpisodes, partitionEpisodes["dev"], partitionEpisodes["acceptance"]))
	md.WriteString("- 判定基准：人工确认（人物确认 + 片段归属，最终状态）。「无人工对照」不计入正确率分母。\n")
	md.WriteString("- 重放纪律：综合路径只允许使用发布顺序更早剧集的人工身份（避免未来信息泄漏）。\n")
	md.WriteString("- **基准局限（重要）**：本样本的人工确认大多来自「应用这些草稿本身」的正确率衡量的是与既往人工决定的一致性，不是独立准确率。独立对照须由父规格验收样本（未来真实出场）承担。\n")
	md.WriteString("- `uncertain_flagged`：识别器将该建议标记为「须人工确认」。按现行合同，综合推断必须主动选择，因此带标记的组合无论策略如何都不自动采用。\n\n")

	type row struct {
		label string
		c     *counters
	}
	for _, stats := range policies {
		md.WriteString(fmt.Sprintf("## 策略：%s\n\n", stats.Name))
		acc := stats.All.accuracy()
		accText := "无有对照样本"
		if acc >= 0 {
			accText = fmt.Sprintf("%.1f%%", acc*100)
		}
		md.WriteString(fmt.Sprintf("总体：采用出场 %d，正确 %d，误收 %d（正确率 %s），无对照 %d，漏收 %d；采用片段 %d（归属正确 %d / 判错 %d）；每 10 集人工处理量 %.1f\n\n",
			stats.All.Appearances, stats.All.Correct, stats.All.Wrong, accText, stats.All.Unmatched,
			stats.All.Missed, stats.All.Fragments, stats.All.FragmentsRight, stats.All.FragmentsWrong,
			pendingPer10(stats.All, stats.Episodes)))
		md.WriteString("| 组合 | 采用出场 | 正确 | 误收 | 无对照 | 漏收 | 待人工 | 须人工标记 | 片段/对/错 |\n")
		md.WriteString("|---|---|---|---|---|---|---|---|---|\n")
		keys := make([]string, 0, len(stats.PerCombo))
		for key := range stats.PerCombo {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			c := stats.PerCombo[key]
			md.WriteString(fmt.Sprintf("| %s | %d | %d | %d | %d | %d | %d | %d | %d/%d/%d |\n",
				key, c.Appearances, c.Correct, c.Wrong, c.Unmatched, c.Missed, c.Pending, c.UncertainFlagged,
				c.Fragments, c.FragmentsRight, c.FragmentsWrong))
		}
		md.WriteString("\n**分区**\n\n| 分区 | 采用 | 正确 | 误收 | 无对照 | 漏收 | 待人工 | 须人工标记 | 片段/对/错 |\n")
		md.WriteString("|---|---|---|---|---|---|---|---|---|\n")
		for _, part := range []string{"dev", "acceptance"} {
			c := stats.PerPart[part]
			if c == nil {
				c = &counters{}
			}
			md.WriteString(fmt.Sprintf("| %s | %d | %d | %d | %d | %d | %d | %d | %d/%d/%d |\n",
				part, c.Appearances, c.Correct, c.Wrong, c.Unmatched, c.Missed, c.Pending, c.UncertainFlagged,
				c.Fragments, c.FragmentsRight, c.FragmentsWrong))
		}
		md.WriteString("\n")
	}

	md.WriteString("## 样本与场景覆盖\n\n")
	md.WriteString("按样本实际内容标记；空缺场景明确列出，不推算。\n\n")
	md.WriteString("| 项目 | 值 |\n|---|---|\n")
	multiPodcast, crossNote, steady := 0, 0, 0
	for personID, podcasts := range personPodcasts {
		if len(podcasts) > 1 {
			multiPodcast++
		}
		if len(personNotes[personID]) > 1 {
			crossNote++
		}
		if personEpisodeCount[personID] >= 3 {
			steady++
		}
	}
	md.WriteString(fmt.Sprintf("| 有确认出场的人物数 | %d |\n", len(personEpisodeCount)))
	md.WriteString(fmt.Sprintf("| 同一人物出现在多个节目（跨节目素材） | %d |\n", multiPodcast))
	md.WriteString(fmt.Sprintf("| 同一人物携带多版身份说明（换职/称谓变化线索） | %d |\n", crossNote))
	md.WriteString(fmt.Sprintf("| 出场≥3 集的人物（常驻素材） | %d |\n", steady))
	md.WriteString(fmt.Sprintf("| 同名同集（同一单集两名同名的已确认出场） | %d 集 |\n", scenes["同名同集(确认出场)"]))
	md.WriteString(fmt.Sprintf("| 草稿理由含代班线索 | %d |\n", scenes["代班线索"]))
	md.WriteString(fmt.Sprintf("| 草稿理由含混声线索 | %d |\n", scenes["混声线索"]))
	md.WriteString(fmt.Sprintf("| 草稿理由含转述/引用线索 | %d |\n", scenes["转述/引用线索"]))
	md.WriteString(fmt.Sprintf("| 带草稿剧集的每 10 集人工处理量（综合路径，分母=带草稿剧集） | %.1f |\n",
		pendingPer10(policies[len(policies)-1].All, maxInt(policies[len(policies)-1].Episodes, 1))))
	md.WriteString("\n样例规模有限：小样本零误收不等于零风险；不足的路径在上线策略中保持待核对。\n")

	summary := fmt.Sprintf("policies=%d draftEpisodes=%d direct_accuracy=%.2f\n",
		len(policies), draftEpisodes, policies[0].All.accuracy())
	if len(policies) > 1 {
		summary = fmt.Sprintf("policies=%d draftEpisodes=%d direct=%.2f qualified_inferred=%.2f\n",
			len(policies), draftEpisodes, policies[0].All.accuracy(), policies[1].All.accuracy())
	}

	jsonBytes, err := json.MarshalIndent(map[string]any{
		"episodes":            len(episodes),
		"episodes_with_draft": draftEpisodes,
		"partitions":          partitionEpisodes,
		"policies":            policies,
	}, "", "  ")
	exitOn(err)
	return reportOut{json: string(jsonBytes), markdown: md.String(), summary: summary}
}

func pendingPer10(c counters, episodes int) float64 {
	if episodes == 0 {
		return 0
	}
	return float64(c.Pending) / float64(episodes) * 10
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// —— 数据装载 ——

func loadEpisodes(db *gorm.DB) []episodeRow {
	var rows []episodeRow
	exitOn(db.Table("episodes").
		Select("episodes.id, episodes.podcast_id, episodes.title, episodes.published_date AS published_at, podcasts.title AS podcast_title").
		Joins("LEFT JOIN podcasts ON podcasts.id = episodes.podcast_id").
		Where("episodes.deleted_at IS NULL").
		Order("episodes.id").
		Scan(&rows).Error)
	return rows
}

func loadDrafts(db *gorm.DB) map[uint]draftRow {
	var rows []struct {
		ID            uint
		EpisodeID     uint
		Revision      uint
		SourceVersion string
		Matches       string
	}
	exitOn(db.Table("person_drafts").Select("id, episode_id, revision, source_version, matches").Order("id").Scan(&rows).Error)
	latest := map[uint]draftRow{}
	for _, row := range rows {
		existing, ok := latest[row.EpisodeID]
		if ok && existing.Revision >= row.Revision {
			continue
		}
		draft := draftRow{ID: row.ID, EpisodeID: row.EpisodeID, Revision: row.Revision, SourceVersion: row.SourceVersion}
		if err := json.Unmarshal([]byte(row.Matches), &draft.Matches); err != nil {
			continue
		}
		latest[row.EpisodeID] = draft
	}
	return latest
}

func loadConfirmations(db *gorm.DB) []confirmationRow {
	var rows []confirmationRow
	exitOn(db.Table("person_user_confirmations").
		Select("episode_id, kind, person_id, source_version, fragment_order, display_name, status").
		Scan(&rows).Error)
	return rows
}

func loadAttributions(db *gorm.DB) []attributionRow {
	var rows []attributionRow
	exitOn(db.Table("speech_attributions").
		Select("episode_id, person_id, source_version, fragment_order, status").
		Scan(&rows).Error)
	return rows
}

func loadAppearances(db *gorm.DB) []appearanceRow {
	var rows []appearanceRow
	exitOn(db.Table("episode_appearances").
		Select("episode_id, person_id, status").
		Scan(&rows).Error)
	return rows
}

type appearanceView struct {
	confirmed          map[uint]bool
	excluded           map[uint]bool
	confirmedNamesByID map[uint]string
}

type confirmationView struct {
	personIDs map[uint]bool
	names     map[string]bool
}

func confirmationsByEpisode(rows []confirmationRow, episodeID uint) confirmationView {
	view := confirmationView{personIDs: map[uint]bool{}, names: map[string]bool{}}
	for _, row := range rows {
		if row.EpisodeID != episodeID || row.Kind != "person_name" || row.Status != "confirmed" {
			continue
		}
		if row.PersonID != nil {
			view.personIDs[*row.PersonID] = true
			if row.DisplayName != "" {
				view.names[normalizeName(row.DisplayName)] = true
			}
		}
	}
	return view
}

type attrEntry struct {
	owner  *uint
	status string
}

type attributionView struct {
	byOrder map[int]attrEntry
}

func attributionsByEpisode(rows []attributionRow, episodeID uint) attributionView {
	view := attributionView{byOrder: map[int]attrEntry{}}
	for _, row := range rows {
		if row.EpisodeID != episodeID || row.Status != "confirmed" {
			continue
		}
		view.byOrder[row.FragmentOrder] = attrEntry{owner: row.PersonID, status: row.Status}
	}
	return view
}

func buildAppearanceIndex(rows []appearanceRow) map[uint]appearanceView {
	index := map[uint]appearanceView{}
	for _, row := range rows {
		view, ok := index[row.EpisodeID]
		if !ok {
			view = appearanceView{
				confirmed:          map[uint]bool{},
				excluded:           map[uint]bool{},
				confirmedNamesByID: map[uint]string{},
			}
			index[row.EpisodeID] = view
		}
		switch row.Status {
		case "confirmed":
			view.confirmed[row.PersonID] = true
		case "rejected":
			view.excluded[row.PersonID] = true
		}
	}
	return index
}

func exitOn(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
