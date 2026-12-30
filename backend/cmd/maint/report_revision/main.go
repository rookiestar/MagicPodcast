// Inspect a single publication. Writes require an exact, reviewed plan or
// the exact rollback version and an explicitly selected existing file.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"magicpodcast/internal/database"
	"magicpodcast/internal/workflow"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("report_revision", flag.ContinueOnError)
	file := flags.String("db", "", "数据库绝对路径")
	id := flags.Uint("report", 0, "报告编号")
	planFile := flags.String("approved-plan", "", "已核准的单期差异文件")
	revert := flags.Int("rollback", 0, "待撤销的当前版号")
	confirm := flags.String("confirm", "", "明确确认本次操作")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || !filepath.IsAbs(*file) || *id == 0 || *revert < 0 || (*planFile != "" && *revert != 0) {
		return errors.New("请指定 -db 绝对路径和 -report 编号，每次只处理一期和一种操作")
	}
	if *planFile == "" && *revert == 0 {
		if *confirm != "" {
			return errors.New("预览无需确认")
		}
		db, err := database.OpenSearchReader(*file)
		if err != nil {
			return err
		}
		pool, err := db.DB()
		if err != nil {
			return err
		}
		defer pool.Close()
		var preview *workflow.RevisionPreview
		var plan *workflow.HistoricalPlan
		err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var err error
			now := time.Now().UTC()
			preview, err = workflow.PreviewReportRevision(tx, *id, now)
			if err != nil {
				return err
			}
			if preview.Version != 0 {
				return nil
			}
			history, err := workflow.PreviewHistoricalRevision(tx, *id, now)
			if errors.Is(err, workflow.ErrReportReview) {
				return nil
			}
			if err != nil {
				return err
			}
			plan = &history
			return nil
		})
		if err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(struct {
			Preview    *workflow.RevisionPreview `json:"preview"`
			Historical *workflow.HistoricalPlan  `json:"historical,omitempty"`
		}{preview, plan})
	}

	var approved workflow.HistoricalPlan
	if *planFile != "" {
		input, err := os.Open(*planFile)
		if err != nil {
			return err
		}
		defer input.Close()
		decoder := json.NewDecoder(input)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&approved); err != nil {
			return err
		}
		if decoder.Decode(new(any)) != io.EOF || approved.ReportID != *id || len(approved.Add) == 0 || len(approved.Digest) != 64 || *confirm != fmt.Sprintf("APPEND %d %s", *id, approved.Digest) {
			return workflow.ErrReportReview
		}
	} else if *revert < 2 || *confirm != fmt.Sprintf("ROLLBACK %d %d", *id, *revert) {
		return workflow.ErrReportReview
	}
	// mode=rw refuses to create a new database. Never run migrations here.
	target := url.URL{Scheme: "file", Path: *file, RawQuery: "mode=rw&_txlock=immediate&_busy_timeout=3000&_foreign_keys=on"}
	db, err := gorm.Open(sqlite.Open(target.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return err
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	db = db.WithContext(ctx)
	if *revert > 0 {
		if err := workflow.RollbackReportRevision(db, *id, *revert); err != nil {
			return err
		}
		return json.NewEncoder(out).Encode(map[string]any{"report_id": *id, "reverted_version": *revert})
	}
	n, err := workflow.NewReportGenerator(db, nil).PublishReviewedHistory(ctx, approved)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(map[string]any{"report_id": *id, "added": n})
}
