package database

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"magicpodcast/internal/models"
)

// TestExpertLibraryMigrationCreatesPairUniqueness 验证迁移 48 的部分唯一索引：
// 同一（专家, 单集, 人物）只允许一条生效出场；移出后的行不阻塞再次关联。
func TestExpertLibraryMigrationCreatesPairUniqueness(t *testing.T) {
	db := openMigrationTestDB(t, 5000)
	require.NoError(t, ApplyMigrations(db))

	verifiedAt := time.Now()
	expert := models.Expert{DisplayName: "李四", Status: models.ExpertStatusActive}
	require.NoError(t, db.Create(&expert).Error)
	// 迁移库与 AutoMigrate 时间戳合同不同，此处显式固定时间。
	require.NoError(t, db.Model(&expert).Update("created_at", verifiedAt).Error)

	other := models.Expert{DisplayName: "李四（同名）"}
	require.NoError(t, db.Create(&other).Error)

	first := models.ExpertAppearance{
		ExpertID: expert.ID, EpisodeID: 2, PersonID: 3,
		SourceVersion: "artifact-1", Basis: models.ExpertBasisUserConfirmed,
		Status: models.ExpertAppearanceActive, AddedVia: "single_episode",
	}
	require.NoError(t, db.Create(&first).Error)

	// 同档案重复同配对 → 唯一索引拒绝。
	duplicate := first
	duplicate.ID = 0
	err := db.Create(&duplicate).Error
	require.Error(t, err, "同一配对应被部分唯一索引拒绝")

	// 移出（withdrawn）后不阻塞同配对新关联。
	require.NoError(t, db.Model(&models.ExpertAppearance{}).Where("id = ?", first.ID).
		Update("status", models.ExpertAppearanceWithdrawn).Error)
	reAdded := first
	reAdded.ID = 0
	require.NoError(t, db.Create(&reAdded).Error, "移出后可再次关联同一配对")

	// 另一档案持有同配对不受影响。
	duplicateOnOther := first
	duplicateOnOther.ID = 0
	duplicateOnOther.ExpertID = other.ID
	require.NoError(t, db.Create(&duplicateOnOther).Error)

	// 软删行不阻塞。
	require.NoError(t, db.Delete(&models.ExpertAppearance{}, reAdded.ID).Error)
	afterDelete := first
	afterDelete.ID = 0
	require.NoError(t, db.Create(&afterDelete).Error)

	var aliasCount int64
	require.NoError(t, db.Model(&models.ExpertAlias{}).Where("expert_id = ?", expert.ID).Count(&aliasCount).Error)
	require.Zero(t, aliasCount)
	require.NoError(t, db.Create(&models.ExpertAlias{ExpertID: expert.ID, Alias: "老李", CreatedAt: time.Now()}).Error)
	var repeat int64
	require.NoError(t, db.Model(&models.ExpertAlias{}).Where("expert_id = ? AND alias = ?", expert.ID, "老李").Count(&repeat).Error)
	require.EqualValues(t, 1, repeat, "别名唯一约束生效")
}
