package experts

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"magicpodcast/internal/models"
	"magicpodcast/internal/personidentity"
)

// fakePeople 可控的人物事实来源。
type fakePeople struct {
	episodes    map[uint]personidentity.EpisodePeople
	speech      map[string][]personidentity.AttributionFact
	listCalls   int
	speechCalls int
}

func (f *fakePeople) ListEpisodePeople(_ context.Context, episodeID uint) (personidentity.EpisodePeople, error) {
	f.listCalls++
	view, ok := f.episodes[episodeID]
	if !ok {
		return personidentity.EpisodePeople{}, personidentity.ErrTranscriptRequired
	}
	return view, nil
}

func (f *fakePeople) ReliableSpeech(_ context.Context, episodeID, personID uint) ([]personidentity.AttributionFact, error) {
	f.speechCalls++
	return f.speech[fmt.Sprintf("%d:%d", episodeID, personID)], nil
}

func confirmedView(version string, people ...personidentity.PersonView) personidentity.EpisodePeople {
	return personidentity.EpisodePeople{
		EpisodeID:      0,
		SourceVersion:  version,
		People:         people,
		ExcludedPeople: []personidentity.PersonView{},
	}
}

func personView(id uint, name string, status string, confirmed, pending int) personidentity.PersonView {
	return personidentity.PersonView{
		ID:              id,
		DisplayName:     name,
		Status:          status,
		Role:            "guest",
		ConfirmedSpeech: confirmed,
		PendingSpeech:   pending,
	}
}

type testEnv struct {
	db     *gorm.DB
	people *fakePeople
	svc    *Service
}

func setup(t *testing.T) *testEnv {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:experts_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&models.Podcast{}, &models.Episode{},
		&models.Expert{}, &models.ExpertAlias{}, &models.ExpertAppearance{}, &models.ExpertOperation{},
		&models.ExpertStatement{}, &models.ExpertCareerEvent{}, &models.ExpertExtraction{},
		&models.ExpertSeedCheck{}, &models.ExpertTracking{}, &models.ExpertPublicCheck{}, &models.ExpertPublicSource{}, &models.ExpertChatWorkspace{},
	))
	people := &fakePeople{
		episodes: map[uint]personidentity.EpisodePeople{},
		speech:   map[string][]personidentity.AttributionFact{},
	}
	svc, err := NewService(db, people)
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return &testEnv{db: db, people: people, svc: svc}
}

// seedEpisode 建一个带人物的单集。
func (e *testEnv) seedEpisode(t *testing.T, episodeID uint, version string, people ...personidentity.PersonView) uint {
	t.Helper()
	podcast := models.Podcast{
		Title:   fmt.Sprintf("节目%d", episodeID),
		XYZID:   fmt.Sprintf("xyz-%d", episodeID),
		FeedURL: fmt.Sprintf("https://example.com/feed%d.xml", episodeID),
	}
	require.NoError(t, e.db.Create(&podcast).Error)
	episode := models.Episode{
		PodcastID: podcast.ID,
		Title:     fmt.Sprintf("单集%d", episodeID),
		GUID:      fmt.Sprintf("guid-%d", episodeID),
	}
	require.NoError(t, e.db.Create(&episode).Error)
	// 用固定 ID 需要显式更新（AutoMigrate 自增不可控）。
	require.NoError(t, e.db.Model(&episode).Update("id", episodeID).Error)
	view := confirmedView(version, people...)
	view.EpisodeID = episodeID
	e.people.episodes[episodeID] = view
	return episodeID
}

func (e *testEnv) setSpeech(episodeID, personID uint, facts ...personidentity.AttributionFact) {
	key := fmt.Sprintf("%d:%d", episodeID, personID)
	e.people.speech[key] = facts
}

func fact(order int, startMS int64, text string) personidentity.AttributionFact {
	return personidentity.AttributionFact{
		EpisodeID: 0, PersonID: nil, SourceKind: "transcript",
		SourceVersion: "artifact-1", FragmentOrder: order, StartMS: startMS, Text: text,
		Status: "confirmed", Current: true,
	}
}

func TestCreateRequiresConfirmedAppearance(t *testing.T) {
	env := setup(t)
	pending := personView(7, "待核对", personidentity.StatusPending, 0, 2)
	env.seedEpisode(t, 1, "artifact-1", pending)

	_, err := env.svc.Create(context.Background(), CreateRequest{
		Appearances: []AppearanceSeed{{EpisodeID: 1, PersonID: 7}},
	})
	var seedsErr *SeedInvalidError
	require.ErrorAs(t, err, &seedsErr)
	require.Len(t, seedsErr.Previews, 1)
	require.Equal(t, "person_pending", seedsErr.Previews[0].Reason)

	// 未选定任何出场不建档。
	_, err = env.svc.Create(context.Background(), CreateRequest{DisplayName: "张三"})
	require.ErrorIs(t, err, ErrInvalidExpertRequest)
	var count int64
	require.NoError(t, env.db.Model(&models.Expert{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestCreateMissingEpisodeAndParticipant(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 4, 0)
	env.seedEpisode(t, 2, "artifact-1", known)

	_, err := env.svc.Create(context.Background(), CreateRequest{
		Appearances: []AppearanceSeed{{EpisodeID: 999, PersonID: 3}},
	})
	var seedsErr *SeedInvalidError
	require.ErrorAs(t, err, &seedsErr)
	require.Equal(t, "episode_missing", seedsErr.Previews[0].Reason)

	_, err = env.svc.Create(context.Background(), CreateRequest{
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 42}},
	})
	require.ErrorAs(t, err, &seedsErr)
	require.Equal(t, "not_participant", seedsErr.Previews[0].Reason)
}

func TestCreateSingleEpisodeWithSamples(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 2, 1)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.setSpeech(2, 3,
		fact(5, 61_000, "我认为验证需求前不要扩招。"),
		fact(9, 122_000, "条件变化时要重新评估。"),
	)

	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Affiliation: "甲公司",
		Aliases:     []string{"老李"},
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	require.Equal(t, "李四", detail.DisplayName)
	require.Equal(t, "甲公司", detail.Affiliation)
	require.Equal(t, []string{"老李"}, detail.Aliases)
	require.Len(t, detail.Appearances, 1)
	appearance := detail.Appearances[0]
	require.Equal(t, AppearanceValidityValid, appearance.Validity)
	require.True(t, appearance.Valid)
	require.Equal(t, "artifact-1", appearance.SourceVersion)
	require.Equal(t, 2, appearance.ConfirmedSpeech)
	require.Len(t, appearance.Samples, 2)
	require.Equal(t, int64(61_000), appearance.Samples[0].StartMS)
	require.Equal(t, int64(1), detail.Stats.EpisodeCount)
	require.Equal(t, int64(1), detail.Stats.ValidCount)

	// 未指定展示名时取人物名。
	detail2, err := env.svc.Create(context.Background(), CreateRequest{
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	require.Equal(t, detail.ID, detail2.ID, "重复建档应幂等返回同一档案")
	var count int64
	require.NoError(t, env.db.Model(&models.Expert{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
	var appearanceCount int64
	require.NoError(t, env.db.Model(&models.ExpertAppearance{}).Count(&appearanceCount).Error)
	require.Equal(t, int64(1), appearanceCount)
}

func TestListSearchByAliasAffiliationAndName(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	_, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Affiliation: "乙大学",
		Aliases:     []string{"Lao Li"},
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	for query, want := range map[string]bool{
		"李四": true, "乙大学": true, "lao li": true, "不存在": false,
	} {
		list, err := env.svc.List(context.Background(), ListQuery{Query: query})
		require.NoError(t, err)
		if want {
			require.EqualValues(t, 1, list.Total, "查询 %q 应命中", query)
		} else {
			require.Zero(t, list.Total, "查询 %q 不应命中", query)
		}
	}
}

func TestAppearanceValidityStates(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	pending := personView(4, "王五", personidentity.StatusPending, 0, 3)
	excluded := personView(5, "赵六", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known, pending, excluded)
	view := env.people.episodes[2]
	view.ExcludedPeople = []personidentity.PersonView{excluded}
	env.people.episodes[2] = view

	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	// version_drifted：链接版本 ≠ 当前版本。
	require.NoError(t, env.db.Model(&models.ExpertAppearance{}).
		Where("expert_id = ?", detail.ID).Update("source_version", "artifact-0").Error)
	detail, err = env.svc.Get(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, AppearanceValidityVersionDrifted, detail.Appearances[0].Validity)
	require.True(t, detail.Appearances[0].Valid)

	// attribution_changed：人物确认失效。
	view = env.people.episodes[2]
	view.People[0].Status = personidentity.StatusPending
	env.people.episodes[2] = view
	detail, err = env.svc.Get(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, AppearanceValidityAttributionChanged, detail.Appearances[0].Validity)
	require.False(t, detail.Appearances[0].Valid)
	require.Empty(t, detail.Appearances[0].Samples)
	require.EqualValues(t, 1, detail.Stats.NeedsReviewCount)

	// excluded。
	view = env.people.episodes[2]
	view.People[0].Status = personidentity.StatusConfirmed
	env.people.episodes[2] = view
	detail, err = env.svc.Get(context.Background(), detail.ID)
	require.NoError(t, err)
	require.True(t, detail.Appearances[0].Valid)

	// episode_deleted：软删单集。
	require.NoError(t, env.db.Delete(&models.Episode{}, uint(2)).Error)
	detail, err = env.svc.Get(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, AppearanceValidityEpisodeDeleted, detail.Appearances[0].Validity)
	require.False(t, detail.Appearances[0].Valid)
}

func TestAddAppearancesIdempotentAndConflict(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	known2 := personView(8, "孙七", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.seedEpisode(t, 3, "artifact-2", known2)
	env.setSpeech(3, 8, fact(2, 30_000, "第二次出场发言。"))

	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	detail, err = env.svc.AddAppearances(context.Background(), detail.ID, env.reviewTarget(t, detail.ID, AppearanceSeed{EpisodeID: 3, PersonID: 8}))
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 2)

	// 幂等：重复添加同一配对无变化。
	detailAgain, err := env.svc.AddAppearances(context.Background(), detail.ID, env.reviewTarget(t, detail.ID, AppearanceSeed{EpisodeID: 3, PersonID: 8}))
	require.NoError(t, err)
	require.Len(t, detailAgain.Appearances, 2)

	// 被其他档案持有 → 冲突。
	other := personView(4, "王五", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 4, "artifact-3", other)
	otherDetail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "王五",
		Appearances: []AppearanceSeed{{EpisodeID: 4, PersonID: 4}},
	})
	require.NoError(t, err)
	_, err = env.svc.AddAppearances(context.Background(), detail.ID, []AppearanceSeed{{EpisodeID: 4, PersonID: 4}})
	require.ErrorIs(t, err, ErrExpertConflict)
	_ = otherDetail
}

func TestRemoveAppearanceAndUndo(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	appearanceID := detail.Appearances[0].ID

	detail, err = env.svc.RemoveAppearance(context.Background(), detail.ID, appearanceID, "认错人了")
	require.NoError(t, err)
	require.Empty(t, detail.Appearances)

	preview, err := env.svc.PreviewUndo(context.Background(), detail.ID)
	require.NoError(t, err)
	require.NotNil(t, preview.Operation)
	require.Equal(t, models.ExpertOperationRemoveAppearance, preview.Operation.Kind)
	require.Contains(t, preview.Effect, "恢复")

	afterUndo, err := undoCurrent(t, env.svc, context.Background(), detail.ID)
	require.NoError(t, err)
	require.Len(t, afterUndo.Appearances, 1)
	require.Equal(t, appearanceID, afterUndo.Appearances[0].ID)

	operations, err := env.svc.Operations(context.Background(), detail.ID)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(operations), 3)
	require.Equal(t, models.ExpertOperationUndo, operations[0].Kind)
}

func TestMergeAndUndoMerge(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	known2 := personView(8, "李四", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.seedEpisode(t, 3, "artifact-2", known2)
	env.setSpeech(3, 8, fact(2, 30_000, "同一人另一集发言。"))

	source, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四（乙节目）",
		Aliases:     []string{"老李"},
		Appearances: []AppearanceSeed{{EpisodeID: 3, PersonID: 8}},
	})
	require.NoError(t, err)
	target, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	preview, err := env.svc.PreviewMerge(context.Background(), target.ID, source.ID)
	require.NoError(t, err)
	require.Len(t, preview.Move, 1)
	require.Empty(t, preview.Duplicated)
	require.True(t, preview.NameConflict)
	require.Contains(t, preview.Aliases, "老李")
	require.Contains(t, preview.Aliases, "李四（乙节目）")

	detail, err := env.svc.Merge(context.Background(), target.ID, source.ID)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 2)
	require.Contains(t, detail.Aliases, "老李")
	require.Contains(t, detail.Aliases, "李四（乙节目）")

	// 来源档案已停用。
	_, err = env.svc.Get(context.Background(), source.ID)
	require.ErrorIs(t, err, ErrExpertNotFound)

	// 撤销合并：出场移回、来源恢复、复制的别名移除。
	undoPreview, err := env.svc.PreviewUndo(context.Background(), target.ID)
	require.NoError(t, err)
	require.NotNil(t, undoPreview.Operation)
	require.Equal(t, models.ExpertOperationMergeExperts, undoPreview.Operation.Kind)

	afterUndo, err := undoCurrent(t, env.svc, context.Background(), target.ID)
	require.NoError(t, err)
	require.Len(t, afterUndo.Appearances, 1)
	require.NotContains(t, afterUndo.Aliases, "老李")
	require.NotContains(t, afterUndo.Aliases, "李四（乙节目）")

	restored, err := env.svc.Get(context.Background(), source.ID)
	require.NoError(t, err)
	require.Len(t, restored.Appearances, 1)
	require.Equal(t, uint(3), restored.Appearances[0].EpisodeID)
}

func TestMergeDropsDuplicatePairs(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	known2 := personView(8, "李四", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.seedEpisode(t, 4, "artifact-3", known2)
	source, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四（乙节目）",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	target, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 4, PersonID: 8}},
	})
	require.NoError(t, err)
	require.NotEqual(t, source.ID, target.ID)

	preview, err := env.svc.PreviewMerge(context.Background(), target.ID, source.ID)
	require.NoError(t, err)
	require.Len(t, preview.Move, 1)
	require.Empty(t, preview.Duplicated)

	detail, err := env.svc.Merge(context.Background(), target.ID, source.ID)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 2)
	_, err = env.svc.Get(context.Background(), source.ID)
	require.ErrorIs(t, err, ErrExpertNotFound)
}

// TestMergeDropsPreexistingDuplicatePairs 防御路径：来源档案因历史数据已持有与目标
// 相同的配对（正常路径不会发生，配对持有是排他的）时合并不产生重复行。
func TestMergeDropsPreexistingDuplicatePairs(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	known2 := personView(8, "李四", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.seedEpisode(t, 4, "artifact-3", known2)
	source, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四（乙节目）",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	target, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四（同名）",
		Appearances: []AppearanceSeed{{EpisodeID: 4, PersonID: 8}},
	})
	require.NoError(t, err)
	// 直接构造脏数据：来源也持有目标的那组配对。
	var targetRow models.ExpertAppearance
	require.NoError(t, env.db.Where("expert_id = ?", target.ID).First(&targetRow).Error)
	dirty := models.ExpertAppearance{
		ExpertID: source.ID, EpisodeID: targetRow.EpisodeID, PersonID: targetRow.PersonID,
		SourceVersion: targetRow.SourceVersion, Basis: targetRow.Basis,
		Status: models.ExpertAppearanceActive, AddedVia: "merge",
	}
	require.NoError(t, env.db.Create(&dirty).Error)

	preview, err := env.svc.PreviewMerge(context.Background(), target.ID, source.ID)
	require.NoError(t, err)
	require.Len(t, preview.Move, 1, "来源自有配对应移动")
	require.Len(t, preview.Duplicated, 1, "来源脏数据配对应丢弃")

	detail, err := env.svc.Merge(context.Background(), target.ID, source.ID)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 2)
	var sourceActive int64
	require.NoError(t, env.db.Model(&models.ExpertAppearance{}).
		Where("expert_id = ? AND status = ?", source.ID, models.ExpertAppearanceActive).
		Count(&sourceActive).Error)
	require.Zero(t, sourceActive)
}

func TestSplitToNewExpertAndUndo(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	known2 := personView(8, "李四", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.seedEpisode(t, 3, "artifact-2", known2)

	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: env.reviewed(t, AppearanceSeed{EpisodeID: 2, PersonID: 3}, AppearanceSeed{EpisodeID: 3, PersonID: 8}),
	})
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 2)

	splitID := detail.Appearances[1].ID
	preview, err := env.svc.PreviewSplit(context.Background(), detail.ID, SplitRequest{
		AppearanceIDs: []uint{splitID},
		NewExpert:     &CreateRequest{DisplayName: "李四（同名）"},
	})
	require.NoError(t, err)
	require.True(t, preview.CreateTarget)
	require.Len(t, preview.Move, 1)

	detail, err = env.svc.Split(context.Background(), detail.ID, SplitRequest{
		AppearanceIDs: []uint{splitID},
		NewExpert:     &CreateRequest{DisplayName: "李四（同名）"},
	})
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 1)

	// 拆分出的档案存在。
	list, err := env.svc.List(context.Background(), ListQuery{Query: "同名"})
	require.NoError(t, err)
	require.EqualValues(t, 1, list.Total)
	splitTargetID := list.Items[0].ID

	// 撤销拆分：出场移回，未动过的目标档案一并移除。
	_, err = undoCurrent(t, env.svc, context.Background(), detail.ID)
	require.NoError(t, err)
	detail, err = env.svc.Get(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Len(t, detail.Appearances, 2)
	_, err = env.svc.Get(context.Background(), splitTargetID)
	require.ErrorIs(t, err, ErrExpertNotFound)
}

func TestSplitToExistingExpert(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	known2 := personView(8, "李四", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.seedEpisode(t, 3, "artifact-2", known2)

	source, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: env.reviewed(t, AppearanceSeed{EpisodeID: 2, PersonID: 3}, AppearanceSeed{EpisodeID: 3, PersonID: 8}),
	})
	require.NoError(t, err)
	known3 := personView(9, "李四", personidentity.StatusConfirmed, 3, 0)
	env.seedEpisode(t, 4, "artifact-3", known3)
	target, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四（同名）",
		Appearances: []AppearanceSeed{{EpisodeID: 4, PersonID: 9}},
	})
	require.NoError(t, err)

	// 目标已持有同配对（脏数据模拟）→ 拆分冲突，原状保留。
	dirty := models.ExpertAppearance{
		ExpertID: target.ID, EpisodeID: 2, PersonID: 3,
		SourceVersion: "artifact-1", Basis: models.ExpertBasisUserConfirmed,
		Status: models.ExpertAppearanceActive, AddedVia: "merge",
	}
	require.NoError(t, env.db.Create(&dirty).Error)
	var sourceEpisode2ID uint
	for _, view := range source.Appearances {
		if view.EpisodeID == 2 {
			sourceEpisode2ID = view.ID
		}
	}
	require.NotZero(t, sourceEpisode2ID)
	_, err = env.svc.Split(context.Background(), source.ID, SplitRequest{
		AppearanceIDs:  []uint{sourceEpisode2ID},
		TargetExpertID: target.ID,
	})
	require.ErrorIs(t, err, ErrExpertConflict)
	sourceDetail, err := env.svc.Get(context.Background(), source.ID)
	require.NoError(t, err)
	require.Len(t, sourceDetail.Appearances, 2, "冲突时拆分不生效")

	// 拆分第二集出场到目标（清掉脏数据后）。
	require.NoError(t, env.db.Unscoped().Delete(&dirty).Error)
	var sourceEpisode3ID uint
	for _, view := range sourceDetail.Appearances {
		if view.EpisodeID == 3 {
			sourceEpisode3ID = view.ID
		}
	}
	require.NotZero(t, sourceEpisode3ID)
	_, err = env.svc.Split(context.Background(), source.ID, SplitRequest{
		AppearanceIDs:  []uint{sourceEpisode3ID},
		TargetExpertID: target.ID,
	})
	require.NoError(t, err)
	targetDetail, err := env.svc.Get(context.Background(), target.ID)
	require.NoError(t, err)
	require.Len(t, targetDetail.Appearances, 2)
	sourceDetail, err = env.svc.Get(context.Background(), source.ID)
	require.NoError(t, err)
	require.Len(t, sourceDetail.Appearances, 1)
}

func TestUpdateProfileAndUndo(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Affiliation: "甲公司",
		Aliases:     []string{"老李"},
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	newName := "李四（更新）"
	updated, err := env.svc.Update(context.Background(), detail.ID, UpdateRequest{
		DisplayName: &newName,
		Affiliation: ptrString("乙大学"),
		Aliases:     []string{"Old Li"},
	})
	require.NoError(t, err)
	require.Equal(t, newName, updated.DisplayName)
	require.Equal(t, "乙大学", updated.Affiliation)
	require.Equal(t, []string{"Old Li"}, updated.Aliases)

	restored, err := undoCurrent(t, env.svc, context.Background(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, "李四", restored.DisplayName)
	require.Equal(t, "甲公司", restored.Affiliation)
	require.Equal(t, []string{"老李"}, restored.Aliases)
}

func ptrString(value string) *string { return &value }

func TestSetStatusPauseAndResume(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	paused, err := env.svc.SetStatus(context.Background(), detail.ID, models.ExpertStatusPaused)
	require.NoError(t, err)
	require.Equal(t, models.ExpertStatusPaused, paused.Status)

	resumed, err := undoCurrent(t, env.svc, context.Background(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, models.ExpertStatusActive, resumed.Status)
}

func TestDeleteExpertKeepsEpisodeData(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	episodeID := env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	require.NoError(t, env.svc.Delete(context.Background(), detail.ID))
	_, err = env.svc.Get(context.Background(), detail.ID)
	require.ErrorIs(t, err, ErrExpertNotFound)

	// 原节目与人物事实不受影响。
	var episode models.Episode
	require.NoError(t, env.db.First(&episode, episodeID).Error)
	require.NoError(t, env.db.First(&models.Podcast{}).Error)
	ref, err := env.svc.ExpertForPerson(context.Background(), 3, 2)
	require.NoError(t, err)
	require.Nil(t, ref, "档案删除后人物不再关联任何专家")
}

func TestUndoCreateDeletesProfile(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	after, err := undoCurrent(t, env.svc, context.Background(), detail.ID)
	require.NoError(t, err)
	require.Nil(t, after)
	_, err = env.svc.Get(context.Background(), detail.ID)
	require.ErrorIs(t, err, ErrExpertNotFound)
	list, err := env.svc.List(context.Background(), ListQuery{})
	require.NoError(t, err)
	require.Zero(t, list.Total)
}

func TestExpertForPerson(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	ref, err := env.svc.ExpertForPerson(context.Background(), 3, 2)
	require.NoError(t, err)
	require.NotNil(t, ref)
	require.Equal(t, detail.ID, ref.ID)
	require.Equal(t, "李四", ref.DisplayName)

	ref, err = env.svc.ExpertForPerson(context.Background(), 999, 2)
	require.NoError(t, err)
	require.Nil(t, ref)
}

func TestPreviewSeedsReturnsHolder(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	previews, err := env.svc.PreviewSeeds(context.Background(), []AppearanceSeed{{EpisodeID: 2, PersonID: 3}})
	require.NoError(t, err)
	require.Len(t, previews, 1)
	require.NotNil(t, previews[0].Holder)
	require.Equal(t, detail.ID, previews[0].Holder.ID)
}

func TestPeopleUnavailableMarksAttributionChanged(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	delete(env.people.episodes, 2)
	detail, err = env.svc.Get(context.Background(), detail.ID)
	require.NoError(t, err)
	require.Equal(t, AppearanceValidityAttributionChanged, detail.Appearances[0].Validity)
	require.False(t, detail.Appearances[0].Valid)
}

func TestMergeRequiresDistinctExperts(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	_, err = env.svc.Merge(context.Background(), detail.ID, detail.ID)
	require.ErrorIs(t, err, ErrInvalidExpertRequest)
	_, err = env.svc.Merge(context.Background(), detail.ID, 9999)
	require.ErrorIs(t, err, ErrExpertNotFound)
}

func TestPeopleModuleErrorSurfaces(t *testing.T) {
	env := setup(t)
	podcast := models.Podcast{Title: "节目1"}
	require.NoError(t, env.db.Create(&podcast).Error)
	episode := models.Episode{PodcastID: podcast.ID, Title: "单集1"}
	require.NoError(t, env.db.Create(&episode).Error)
	// ListEpisodePeople 报错时建档引导核对。
	broken := &errorPeople{}
	svc, err := NewService(env.db, broken)
	require.NoError(t, err)
	_, err = svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: episode.ID, PersonID: 3}},
	})
	var seedsErr *SeedInvalidError
	require.ErrorAs(t, err, &seedsErr)
	require.Equal(t, "person_facts_unavailable", seedsErr.Previews[0].Reason)
}

type errorPeople struct{}

func (e *errorPeople) ListEpisodePeople(_ context.Context, _ uint) (personidentity.EpisodePeople, error) {
	return personidentity.EpisodePeople{}, errors.New("boom")
}

func (e *errorPeople) ReliableSpeech(_ context.Context, _, _ uint) ([]personidentity.AttributionFact, error) {
	return nil, errors.New("boom")
}

// —— 评审回归（#774 Codex 审查）——

// P1：移出后配对被其他档案接管时，撤销移出必须回滚并报来源变化，不得造成双重归属。
func TestUndoRemoveConflictsWhenPairTakenByOther(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	first, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四甲",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)
	_, err = env.svc.RemoveAppearance(context.Background(), first.ID, first.Appearances[0].ID, "误移出")
	require.NoError(t, err)

	// 另一档案接管同一配对。
	_, err = env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四乙",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	_, err = undoCurrent(t, env.svc, context.Background(), first.ID)
	require.ErrorIs(t, err, ErrSourcesChanged)
	// 原状保持：甲档案仍无出场，乙档案持有配对，操作未被标记撤销。
	detail, err := env.svc.Get(context.Background(), first.ID)
	require.NoError(t, err)
	require.Empty(t, detail.Appearances)
	preview, err := env.svc.PreviewUndo(context.Background(), first.ID)
	require.NoError(t, err)
	require.NotNil(t, preview.Operation, "撤销失败后操作仍可重试")
}

// P2：撤销拆分时目标出场已被移动，必须回滚并报来源变化，不得静默空转。
func TestUndoSplitFailsWhenTargetAppearanceMoved(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	known2 := personView(8, "李四", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.seedEpisode(t, 3, "artifact-2", known2)
	source, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: env.reviewed(t, AppearanceSeed{EpisodeID: 2, PersonID: 3}, AppearanceSeed{EpisodeID: 3, PersonID: 8}),
	})
	require.NoError(t, err)
	var episode3ID uint
	for _, view := range source.Appearances {
		if view.EpisodeID == 3 {
			episode3ID = view.ID
		}
	}
	_, err = env.svc.Split(context.Background(), source.ID, SplitRequest{
		AppearanceIDs: []uint{episode3ID},
		NewExpert:     &CreateRequest{DisplayName: "李四（同名）"},
	})
	require.NoError(t, err)
	list, err := env.svc.List(context.Background(), ListQuery{Query: "同名"})
	require.NoError(t, err)
	targetID := list.Items[0].ID
	target, err := env.svc.Get(context.Background(), targetID)
	require.NoError(t, err)
	// 拆分目标上的出场被移出 → 撤销拆分无法恢复原状。
	_, err = env.svc.RemoveAppearance(context.Background(), targetID, target.Appearances[0].ID, "验收")
	require.NoError(t, err)
	_, err = undoCurrent(t, env.svc, context.Background(), source.ID)
	require.ErrorIs(t, err, ErrSourcesChanged)
	// 原状保持：来源仍无该出场，撤销未标记完成。
	preview, err := env.svc.PreviewUndo(context.Background(), source.ID)
	require.NoError(t, err)
	require.NotNil(t, preview.Operation)
}

// P2：ExpertForPerson 带单集时按精确配对；跨集不误判。
func TestExpertForPersonPairPrecise(t *testing.T) {
	env := setup(t)
	known := personView(3, "李四", personidentity.StatusConfirmed, 1, 0)
	known2 := personView(8, "李四", personidentity.StatusConfirmed, 2, 0)
	env.seedEpisode(t, 2, "artifact-1", known)
	env.seedEpisode(t, 3, "artifact-2", known2)
	detail, err := env.svc.Create(context.Background(), CreateRequest{
		DisplayName: "李四",
		Appearances: []AppearanceSeed{{EpisodeID: 2, PersonID: 3}},
	})
	require.NoError(t, err)

	// 本集配对已关联 → 返回档案；同一人物在未关联的单集 → nil。
	ref, err := env.svc.ExpertForPerson(context.Background(), 3, 2)
	require.NoError(t, err)
	require.NotNil(t, ref)
	require.Equal(t, detail.ID, ref.ID)
	ref, err = env.svc.ExpertForPerson(context.Background(), 3, 3)
	require.NoError(t, err)
	require.Nil(t, ref, "同一人物在未关联单集不应视为已关联")
}

func (e *testEnv) reviewed(t *testing.T, seeds ...AppearanceSeed) []AppearanceSeed {
	t.Helper()
	return e.reviewTarget(t, 0, seeds...)
}

func (e *testEnv) reviewTarget(t *testing.T, id uint, seeds ...AppearanceSeed) []AppearanceSeed {
	t.Helper()
	rows, err := e.svc.previewSelections(t.Context(), seeds, id, true)
	require.NoError(t, err)
	for i, row := range rows {
		seeds[i].Reviewed = row.Revision
	}
	return seeds
}

func TestReviewDistinctPeopleBeforeCreate(t *testing.T) {
	for _, name := range []string{"周宁", "陈远"} {
		env := setup(t)
		env.seedEpisode(t, 1, "v1", personView(12, "周宁", personidentity.StatusConfirmed, 1, 0))
		env.seedEpisode(t, 2, "v1", personView(34, name, personidentity.StatusConfirmed, 1, 0))
		seeds := []AppearanceSeed{{EpisodeID: 1, PersonID: 12}, {EpisodeID: 2, PersonID: 34}}
		_, err := env.svc.Create(t.Context(), CreateRequest{Appearances: seeds})
		require.ErrorIs(t, err, ErrInvalidExpertRequest)
		reviewed := env.reviewed(t, seeds...)
		env.people.episodes[2] = confirmedView("v2", personView(34, name, personidentity.StatusConfirmed, 1, 0))
		_, err = env.svc.Create(t.Context(), CreateRequest{Appearances: reviewed})
		require.ErrorIs(t, err, ErrSourcesChanged)
	}
}
