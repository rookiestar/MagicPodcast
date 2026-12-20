package database

import (
	"fmt"
	"testing"
	"time"

	"magicpodcast/internal/models"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestApplyMigrationsUpgradesSchema44To45WithOfficialInclusions 验证迁移 45：
// 旧官方报告的结构化单集回填为正式收录；手动报告与无结构化条目的旧报告不
// 登记；升级与重复运行幂等。
func TestApplyMigrationsUpgradesSchema44To45WithOfficialInclusions(t *testing.T) {
	db := openMigrationTestDB(t, defaultSQLiteBusyTimeoutMS)
	// migrationRegistry()[:44] 按版本排序覆盖 1..44（注册表源码顺序中
	// 43 在 44 之后，applyMigrationSet 内部排序）。
	require.NoError(t, applyMigrationSet(db, migrationRegistry()[:44]))
	require.Equal(t, 44, mustSchemaStatus(t, db).CurrentVersion)
	// 注意：夹具从零建库时，迁移 16 的 AutoMigrate 使用当前模型定义，
	// 会提前带上 selected_at 列；真实旧库（v44 快照）无该列，由迁移 45 补齐。

	workflow := models.Workflow{
		Name: "科技日报", Schedule: "0 30 7 * * *", ScopeType: models.ScopeTypeAllSubscribed,
		IsEnabled: true, RulesConfig: models.RulesConfig{TimeRange: 1},
	}
	require.NoError(t, db.Create(&workflow).Error)
	podcast := models.Podcast{
		Title: "科技早谈", FeedURL: "https://example.com/m45.xml", XYZID: "m45-podcast", IsSubscribed: true,
	}
	require.NoError(t, db.Create(&podcast).Error)
	officialEpisode := models.Episode{
		PodcastID: podcast.ID, GUID: "m45-official", Title: "官方已收录", PublishedDate: time.Now().Add(-2 * time.Hour),
	}
	manualEpisode := models.Episode{
		PodcastID: podcast.ID, GUID: "m45-manual", Title: "手动已收录", PublishedDate: time.Now().Add(-3 * time.Hour),
	}
	require.NoError(t, db.Create(&officialEpisode).Error)
	require.NoError(t, db.Create(&manualEpisode).Error)

	officialJob := models.Job{
		WorkflowID: workflow.ID, Status: models.JobStatusCompleted, TriggeredBy: "cron",
		StartTime: ptrTime(time.Now().Add(-time.Hour)), PodcastsProcessed: 1,
	}
	require.NoError(t, db.Create(&officialJob).Error)
	require.NoError(t, db.Create(&models.Report{
		JobID: officialJob.ID, Title: "官方报告", Content: "official", GeneratedAt: time.Now(),
		WorkflowName: workflow.Name, ReportType: "daily",
		StructuredEpisodes: models.ReportEpisodeList{{
			EpisodeID: officialEpisode.ID, Order: 1, PodcastID: podcast.ID, EpisodeTitle: officialEpisode.Title,
		}},
	}).Error)

	manualJob := models.Job{
		WorkflowID: workflow.ID, Status: models.JobStatusCompleted, TriggeredBy: "manual",
		StartTime: ptrTime(time.Now().Add(-30 * time.Minute)), PodcastsProcessed: 1,
	}
	require.NoError(t, db.Create(&manualJob).Error)
	require.NoError(t, db.Create(&models.Report{
		JobID: manualJob.ID, Title: "手动报告", Content: "manual", GeneratedAt: time.Now(),
		WorkflowName: workflow.Name,
		StructuredEpisodes: models.ReportEpisodeList{{
			EpisodeID: manualEpisode.ID, Order: 1, PodcastID: podcast.ID, EpisodeTitle: manualEpisode.Title,
		}},
	}).Error)

	legacyJob := models.Job{
		WorkflowID: workflow.ID, Status: models.JobStatusCompleted, TriggeredBy: "cron",
		StartTime: ptrTime(time.Now().Add(-2 * time.Hour)), PodcastsProcessed: 1,
	}
	require.NoError(t, db.Create(&legacyJob).Error)
	// 旧报告：无结构化条目（证据不足），不登记。
	require.NoError(t, db.Create(&models.Report{
		JobID: legacyJob.ID, Title: "旧版报告", Content: "legacy", GeneratedAt: time.Now(),
		WorkflowName: workflow.Name,
	}).Error)

	require.NoError(t, ApplyMigrations(db))
	require.Equal(t, CurrentSchemaVersion, mustSchemaStatus(t, db).CurrentVersion)
	require.True(t, db.Migrator().HasColumn(&models.Report{}, "SelectedAt"))
	require.True(t, db.Migrator().HasTable(&models.ReportEpisodeInclusion{}))

	var inclusions []models.ReportEpisodeInclusion
	require.NoError(t, db.Find(&inclusions).Error)
	require.Len(t, inclusions, 1, "仅官方报告登记；手动报告与无结构化条目的旧报告不登记")
	require.Equal(t, officialEpisode.ID, inclusions[0].EpisodeID)
	require.Equal(t, workflow.ID, inclusions[0].WorkflowID)
	require.Equal(t, "cron", inclusions[0].Trigger)
	require.Equal(t, officialJob.ID, inclusions[0].JobID)

	// The regular runner does not enforce the production migration contract.
	// Exercise that gate with a populated derived table as well.
	snapshot, err := captureMigrationDatabaseSnapshot(db)
	require.NoError(t, err)
	table := (models.ReportEpisodeInclusion{}).TableName()
	registered := migrationRegistry()
	var contract MigrationContract
	for _, migration := range registered {
		if migration.Version == 45 {
			contract = migration.Contract
			break
		}
	}
	require.Empty(t, validateMigrationTableData(table, migrationTableSnapshot{}, snapshot.Tables[table], contract.DataChanges))
	require.NotEmpty(t, validateMigrationTableData(table, migrationTableSnapshot{}, snapshot.Tables[table], nil))

	// 重复运行：不再新增。
	require.NoError(t, ApplyMigrations(db))
	var after []models.ReportEpisodeInclusion
	require.NoError(t, db.Find(&after).Error)
	require.Len(t, after, 1)

	// 从同一份报告在不同运行时重新登记，生产预检和正式应用的摘要必须一致。
	expected := snapshot.Tables[table].Summary
	rolledBack := fmt.Errorf("discard replay")
	err = db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec("DELETE FROM report_episode_inclusions").Error)
		require.NoError(t, tx.Exec("DELETE FROM sqlite_sequence WHERE name = 'report_episode_inclusions'").Error)
		replayDB := tx.Session(&gorm.Session{NowFunc: func() time.Time { return time.Now().Add(time.Hour) }})
		require.NoError(t, seedOfficialReportEpisodeInclusions(replayDB))
		actual, snapshotErr := captureMigrationDatabaseSnapshot(tx)
		require.NoError(t, snapshotErr)
		require.Equal(t, expected, actual.Tables[table].Summary)
		return rolledBack
	})
	require.ErrorIs(t, err, rolledBack)
}

// TestApplyMigrationsBackfillsCompensationInclusions 补偿轮次的正式报告同样登记。
func TestApplyMigrationsBackfillsCompensationInclusions(t *testing.T) {
	db := openMigrationTestDB(t, defaultSQLiteBusyTimeoutMS)
	require.NoError(t, applyMigrationSet(db, migrationRegistry()[:44]))

	workflow := models.Workflow{
		Name: "周报", Schedule: "0 30 7 * * MON", ScopeType: models.ScopeTypeAllSubscribed,
		IsEnabled: true, RulesConfig: models.RulesConfig{TimeRange: 7},
	}
	require.NoError(t, db.Create(&workflow).Error)
	podcast := models.Podcast{
		Title: "早谈周更", FeedURL: "https://example.com/m45b.xml", XYZID: "m45b-podcast", IsSubscribed: true,
	}
	require.NoError(t, db.Create(&podcast).Error)
	episode := models.Episode{
		PodcastID: podcast.ID, GUID: "m45b-ep", Title: "补偿收录", PublishedDate: time.Now().Add(-2 * time.Hour),
	}
	require.NoError(t, db.Create(&episode).Error)
	compensationJob := models.Job{
		WorkflowID: workflow.ID, Status: models.JobStatusCompleted, TriggeredBy: "compensation",
		StartTime: ptrTime(time.Now().Add(-time.Hour)), PodcastsProcessed: 1,
	}
	require.NoError(t, db.Create(&compensationJob).Error)
	require.NoError(t, db.Create(&models.Report{
		JobID: compensationJob.ID, Title: "补偿报告", Content: "compensation", GeneratedAt: time.Now(),
		WorkflowName: workflow.Name,
		StructuredEpisodes: models.ReportEpisodeList{{
			EpisodeID: episode.ID, Order: 1, PodcastID: podcast.ID, EpisodeTitle: episode.Title,
		}},
	}).Error)

	require.NoError(t, ApplyMigrations(db))
	var inclusions []models.ReportEpisodeInclusion
	require.NoError(t, db.Find(&inclusions).Error)
	require.Len(t, inclusions, 1)
	require.Equal(t, "compensation", inclusions[0].Trigger)
}

func ptrTime(value time.Time) *time.Time {
	return &value
}
