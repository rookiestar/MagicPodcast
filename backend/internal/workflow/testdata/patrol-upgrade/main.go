// Build in each source tree; this fixture only opens its isolated working directory.
package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/models"
	"magicpodcast/internal/workflow"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func main() {
	if len(os.Args) != 2 {
		panic("仅通过隔离演练脚本启动")
	}
	if _, err := os.Stat(".patrol-fixture-root"); err != nil {
		panic("缺少隔离演练标记")
	}
	day, err := strconv.Atoi(os.Args[1])
	check(err)
	if day == 0 {
		if _, err := os.Lstat("isolated.db"); !os.IsNotExist(err) {
			panic("演练起点必须是空库")
		}
	}
	at := time.Date(2026, 11, 1+day, 9, 0, 0, 0, time.UTC)
	db, err := gorm.Open(sqlite.Open("isolated.db"), &gorm.Config{})
	check(err)
	conn, err := db.DB()
	check(err)
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	check(database.ApplyMigrations(db))
	if day == 0 {
		wf := models.Workflow{Name: "离线往返", Schedule: "0 0 7 * * *", IsEnabled: true, ScopeType: models.ScopeTypeAllSubscribed, RulesConfig: models.RulesConfig{TimeRange: 1}}
		check(db.Create(&wf).Error)
		check(db.Model(&wf).Update("created_at", at.Add(-90*24*time.Hour)).Error)
		// An independent series with a real job and report for every slot.
		normal := models.Workflow{Name: "按期执行", Schedule: wf.Schedule, IsEnabled: true, ScopeType: wf.ScopeType, RulesConfig: wf.RulesConfig}
		check(db.Create(&normal).Error)
		check(db.Model(&normal).Update("created_at", at.Add(-24*time.Hour)).Error)
		for n := 0; n <= 6; n++ {
			planned := time.Date(2026, 11, 1+n, 7, 0, 0, 0, time.Local).UTC()
			end := planned.Add(time.Minute)
			job := models.Job{WorkflowID: normal.ID, Status: models.JobStatusCompleted, TriggeredBy: "cron", PlannedAt: &planned, StartTime: &planned, EndTime: &end}
			job.CreatedAt = planned
			check(db.Create(&job).Error)
			check(db.Model(&job).UpdateColumn("created_at", planned).Error)
			check(db.Create(&models.Report{JobID: job.ID, Title: "按期生成", GeneratedAt: end, TimeRangeStart: planned.AddDate(0, 0, -1), TimeRangeEnd: planned}).Error)
		}
	}
	_, err = workflow.RunScheduledPatrol(context.Background(), db, at)
	check(err)
	var slots, once, jobs, reports, ledger int64
	check(db.Model(&models.WorkflowPatrolFinding{}).Where("kind=?", models.PatrolKindMissedRun).Count(&slots).Error)
	check(db.Model(&models.WorkflowPatrolFinding{}).Where("kind=? AND occurrences=1", models.PatrolKindMissedRun).Count(&once).Error)
	check(db.Model(&models.Job{}).Count(&jobs).Error)
	check(db.Model(&models.Report{}).Count(&reports).Error)
	check(db.Model(&models.SyncConfig{}).Where("config_key=?", "workflow.patrol.continuous.v1").Count(&ledger).Error)
	var integrity string
	check(db.Raw("PRAGMA integrity_check").Scan(&integrity).Error)
	fmt.Printf("proof day=%d periods=%d first_seen_once=%d jobs=%d reports=%d durable=%d check=%s\n", day, slots, once, jobs, reports, ledger, integrity)
	want := map[int][]int{0: {0}, 2: {0, 1, 2}, 5: {0, 1, 2, 5}, 6: {0, 1, 2, 3, 4, 5, 6}}[day]
	if day == 2 && os.Getenv("PATROL_COMPARE_OLD") == "1" {
		want = []int{0, 2}
	}
	var gaps []models.WorkflowPatrolFinding
	check(db.Where("kind IN ?", []string{models.PatrolKindMissedRun, models.PatrolKindDuplicateRun}).Order("cycle_key").Find(&gaps).Error)
	if len(gaps) != len(want) {
		panic("缺口数量不符")
	}
	for i, offset := range want {
		slot := time.Date(2026, 11, 1+offset, 7, 0, 0, 0, time.Local).UTC().Format(time.RFC3339)
		if gaps[i].CycleKey != slot || gaps[i].WorkflowID != 1 {
			panic("正常计划被误报或缺口归属错误")
		}
	}
	fmt.Printf("comparison day=%d gaps=%v normal_false_positives=0\n", day, want)
	if slots != once || jobs != 7 || reports != 7 || integrity != "ok" || (day == 0 && ledger != 0) || (day >= 2 && os.Getenv("PATROL_COMPARE_OLD") != "1" && ledger != 1) {
		panic("不符合预期")
	}
}
