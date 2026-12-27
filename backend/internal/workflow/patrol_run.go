package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
	syncsvc "magicpodcast/internal/sync"

	"gorm.io/gorm"
)

const patrolPageSize = 64
const patrolStateKey = "workflow.patrol.daily.v1"

type patrolRecovery struct {
	job         models.Job
	report      models.Report
	execution   models.JobExecution
	podcastID   uint
	url         string
	from, until time.Time
}

// Pending 是固定窗口的轮次身份。异常行 last_seen_at 与恢复登记同批提交，
// 进程退出后可重读最新证据，跳过该轮已提交的对象。
type patrolState struct {
	// A rollback can confirm one day but cannot establish continuous coverage.
	LegacyChecked   time.Time `json:",omitempty"`
	Pending         time.Time
	From            time.Time
	Baseline        time.Time
	Cursor          patrolCursor
	Recheck         time.Time
	GraceOnly       bool
	UnknownSchedule bool
	Warning         string
	LastSuccess     time.Time
	LastCheck       time.Time
	Day             string
	RetryAt         time.Time
	Failures        int
}

// 巡检水位与历史同步水位同属现有同步配置。旧程序忽略此键，沿用原表约束。
const confirmedCycleKey = "workflow.patrol.continuous.v1"

// The previous release rewrites the daily JSON as a whole. Keep the last
// complete continuous interval independently. If a rollback has advanced
// the daily marker, validate that interval again with the new rules.
func readPatrolState(db *gorm.DB) (patrolState, error) {
	var row models.SyncConfig
	result := db.Where("config_key=?", patrolStateKey).Limit(1).Find(&row)
	var state patrolState
	if result.Error != nil {
		return state, result.Error
	}
	if result.RowsAffected == 0 {
		var anchor patrolState
		if _, err := readConfig(db, confirmedCycleKey, &anchor); err != nil {
			return state, err
		}
		return anchor, nil
	}
	if err := json.Unmarshal([]byte(row.ConfigValue), &state); err != nil || (state.Pending.IsZero() && state.LastSuccess.IsZero() && state.LastCheck.IsZero()) {
		return patrolState{}, errors.New("每日巡检进度不可读，请复核持久化状态")
	}
	if state.Baseline.IsZero() && state.Cursor.Workflow == 0 {
		var anchor patrolState
		found, err := readConfig(db, confirmedCycleKey, &anchor)
		if err != nil {
			return state, err
		}
		if found {
			if anchor.LastCheck.IsZero() || anchor.LastSuccess.IsZero() || anchor.Baseline.IsZero() || anchor.LastCheck.Before(anchor.Baseline) {
				return state, errors.New("上次连续巡检的区间无法核实")
			}
			if state.LastCheck.After(anchor.LastCheck) || state.LastCheck.IsZero() {
				anchor.LegacyChecked = state.LastCheck
				anchor.Day = ""
				anchor.Warning = "检测到旧版核对记录，已从上次完整核对位置继续"
				anchor.Pending = state.Pending
				anchor.RetryAt = state.RetryAt
				anchor.Failures = state.Failures
				return anchor, nil
			}
			if state.LastCheck.Before(anchor.LastCheck) {
				return state, errors.New("巡检记录与已确认的范围不一致，请核实")
			}
			state.Baseline = anchor.Baseline
			state.Recheck = anchor.Recheck
		}
	}
	if state.LastSuccess.IsZero() || state.LastCheck.IsZero() {
		state.Day = ""
	}
	return state, nil
}

func (s patrolState) validate(now time.Time) error {
	invalid := errors.New("巡检进度异常，请核查系统时间和上次成功记录")
	if s.LastCheck.After(now) || s.LastSuccess.After(now.Add(time.Second)) || s.Pending.After(now) || s.LegacyChecked.After(now) {
		return invalid
	}
	if !s.LastCheck.IsZero() && (s.LastSuccess.Before(s.LastCheck) || s.From.After(s.LastCheck)) {
		return invalid
	}
	end := maxTime(s.LastCheck, s.Pending)
	if s.Baseline.After(end) || s.Recheck.After(end) || (!s.From.IsZero() && s.From.Before(s.Baseline)) {
		return invalid
	}
	if s.Pending.IsZero() {
		if s.GraceOnly || !s.From.IsZero() || s.Cursor.Workflow != 0 || !s.Cursor.Through.IsZero() {
			return invalid
		}
		return nil
	}
	if s.Pending.Before(s.LastCheck) || s.From.After(s.Pending) || (s.GraceOnly && !s.Pending.Equal(s.LastCheck)) {
		return invalid
	}
	if s.Cursor.Workflow == 0 {
		if !s.Cursor.Through.IsZero() {
			return invalid
		}
	} else if s.From.IsZero() || s.Cursor.Through.After(s.Pending) || s.Cursor.Through.Before(s.From) {
		return invalid
	}
	return nil
}

func (s patrolState) save(db *gorm.DB) error {
	return saveConfig(db, patrolStateKey, s)
}

type patrolRun struct {
	version             patrolRevision
	started             time.Time
	trigger             string
	check               time.Time
	stage               string
	since               time.Time
	workflowID          uint
	wait, held, longest time.Duration
	batches             int
}

func patrolReleaseID() string {
	value := os.Getenv("MAGICPODCAST_RELEASE_ID")
	if len(value) > 96 {
		return "invalid"
	}
	for _, c := range value {
		if c != '-' && c != '_' && !(c >= 'a' && c <= 'z') && !(c >= 'A' && c <= 'Z') && !(c >= '0' && c <= '9') {
			return "invalid"
		}
	}
	return value
}

func (r *patrolRun) phase(next string, id uint) {
	if r.stage != "" {
		logger.Infof("patrol release=%s run=%d trigger=%s stage=%s workflow=%d elapsed=%s batches=%d connection_wait=%s held=%s longest=%s",
			patrolReleaseID(), r.check.UnixNano(), r.trigger, r.stage, r.workflowID, time.Since(r.since), r.batches, r.wait, r.held, r.longest)
	}
	r.stage, r.workflowID, r.since = next, id, time.Now()
	r.batches, r.held, r.wait, r.longest = 0, 0, 0, 0
}

// 只在单页或一组原子更新内借用连接。单次等待单独计时，避免误用全局 WaitDuration。
func (r *patrolRun) batch(db *gorm.DB, work func(*gorm.DB) error) error {
	ctx, cancel := context.WithTimeout(db.Statement.Context, 1500*time.Millisecond)
	defer cancel()
	before := time.Now()
	err := db.WithContext(ctx).Connection(func(conn *gorm.DB) error {
		start := time.Now()
		r.wait += start.Sub(before)
		defer func() {
			held := time.Since(start)
			r.held += held
			r.longest = max(r.longest, held)
			r.batches++
		}()
		// Connection 传入的实例会复用同一 Statement。独立 Session 让
		// 多次查询和子查询各自构建条件，同时仍复用此页的物理连接。
		return work(conn.Session(&gorm.Session{}))
	})
	if errors.Is(err, context.DeadlineExceeded) {
		logger.Warnf("patrol run=%d stage=%s workflow=%d batch_deadline=1500ms", r.check.UnixNano(), r.stage, r.workflowID)
	}
	return err
}

type runContextKey struct{}

func patrolRead(db *gorm.DB, read func(*gorm.DB) error) error {
	if run, ok := db.Statement.Context.Value(runContextKey{}).(*patrolRun); ok {
		return run.batch(db, read)
	}
	return read(db)
}

// patrolPages 每页独立借还。按主键翻页，同一时刻生成的不同任务仍各自核对。
// 返回同一工作流需要联合计算的证据，计算时不持有 Rows 或连接。
func patrolPages[T any](query *gorm.DB, id func(T) uint) ([]T, error) {
	var rows []T
	var cursor uint
	for {
		var page []T
		err := patrolRead(query, func(db *gorm.DB) error {
			return db.Where("id > ?", cursor).Order("id ASC").Limit(patrolPageSize).Find(&page).Error
		})
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
		if len(page) < patrolPageSize {
			return rows, nil
		}
		cursor = id(page[len(page)-1])
	}
}

// 滚动环境在接管、双入口验证并发布最终路由后才签发当前 PID 的许可。
// 后台锁由 API 进程持有至退出；预热进程、上次发布的许可均无效。
func PatrolReady() bool {
	path := os.Getenv("MAGICPODCAST_BACKGROUND_ACTIVATION")
	if path == "" {
		return true
	}
	v, err := os.ReadFile(path + ".stable")
	if err != nil || strings.TrimSpace(string(v)) != fmt.Sprint(os.Getpid()) {
		return false
	}
	owner, err := os.ReadFile(path + ".owner")
	return err == nil && strings.TrimSpace(string(owner)) == fmt.Sprint(os.Getpid())
}

func patrolDay(now time.Time) string { return now.In(time.Local).Format(time.DateOnly) }

func nextMidnight(now time.Time) time.Duration {
	local := now.In(time.Local)
	return time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, time.Local).Sub(local)
}

// NextPatrolCheck 使用当地午夜，避免把夏令时切换日当作固定的 24 小时。
func NextPatrolCheck(db *gorm.DB, now time.Time) time.Duration {
	state, err := readPatrolState(db)
	if err != nil {
		return time.Minute
	}
	if !state.Pending.IsZero() && !now.Before(state.RetryAt) {
		return time.Minute
	}
	if state.Day == patrolDay(now) && state.Pending.IsZero() && !now.Before(state.RetryAt) {
		if !state.Recheck.IsZero() {
			return min(nextMidnight(now), max(time.Second, state.Recheck.Add(slotGrace).Sub(now)))
		}
		return nextMidnight(now)
	}
	if now.Before(state.RetryAt) {
		return min(state.RetryAt.Sub(now), 30*time.Minute)
	}
	return time.Minute
}

// RunScheduledPatrol 在取得进程内互斥后重查到期条件，手动成功也能满足当日计划。
func RunScheduledPatrol(ctx context.Context, db *gorm.DB, now time.Time) (PatrolRunSummary, error) {
	return runPatrol(ctx, db, now, true)
}

func runPatrol(ctx context.Context, db *gorm.DB, now time.Time, automatic bool) (summary PatrolRunSummary, err error) {
	if !PatrolReady() {
		logger.Infof("patrol waiting_for_owner scheduled=%t", automatic)
		return summary, ErrPatrolBusy
	}
	if !patrolLock.TryLock() {
		logger.Infof("patrol busy scheduled=%t", automatic)
		return summary, ErrPatrolBusy
	}
	defer patrolLock.Unlock()
	if db == nil {
		return summary, errors.New("database is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	run := &patrolRun{started: time.Now(), check: now, trigger: "manual", stage: "schedule", since: time.Now()}
	if automatic {
		run.trigger = "daily"
	}
	defer func() {
		outcome := "complete"
		if err != nil {
			outcome = "failed"
		} else if summary.CheckedAt.IsZero() {
			outcome = "skip"
		}
		if errors.Is(err, context.Canceled) || ctx.Err() != nil {
			outcome = "cancelled"
		}
		run.phase("", 0)
		logger.Infof("patrol release=%s run=%d trigger=%s result=%s duration=%s", patrolReleaseID(), run.check.UnixNano(), run.trigger, outcome, time.Since(run.started))
	}()
	db = db.WithContext(context.WithValue(ctx, runContextKey{}, run))
	state, err := readPatrolState(db)
	if err != nil {
		return summary, err
	}
	if err := state.validate(now); err != nil {
		return summary, err
	}

	if state.Cursor.Workflow != 0 {
		var exists int64
		if e := db.Unscoped().Model(&models.Workflow{}).Where("id=?", state.Cursor.Workflow).Count(&exists).Error; e != nil {
			return summary, e
		}
		if exists != 1 {
			return summary, errors.New("巡检断点对应的工作流缺失，请核查")
		}
	}

	done := state.Day == patrolDay(now) && state.Pending.IsZero() && (state.Recheck.IsZero() || now.Before(state.Recheck.Add(slotGrace)))
	if automatic && (done || now.Before(state.RetryAt)) {
		if state.Day == patrolDay(now) {
			run.stage = "already_completed"
		} else {
			run.stage = "backoff"
		}
		return summary, nil
	}
	if state.Pending.IsZero() {
		state.Pending = now.UTC()
		// A grace wake owns only the tail of the completed interval. Advancing
		// to now here would create another wake for every high-frequency cron.
		if automatic && state.Day == patrolDay(now) && !state.Recheck.IsZero() {
			state.GraceOnly = true
			state.Pending = state.LastCheck
		}
	}
	run.check = state.Pending
	if state.From.IsZero() {
		state.UnknownSchedule = false
		state.From = state.LastCheck
		if state.From.IsZero() {
			state.From = run.check.Add(-PatrolWindow)
			if !state.LastSuccess.IsZero() {
				state.From = state.LastSuccess.Add(-PatrolWindow)
				state.Warning = "旧记录只有完成时间，已向前重叠核对 24 小时，更早范围待核实"
			} else {
				state.Warning = "首次核对仅覆盖最近 24 小时，更早范围待核实"
			}
		}
		if state.Baseline.IsZero() {
			state.Baseline = state.From
		}
		// 手动复核还可看到最近一天迟到的执行证据，但不会跨过首次基线。
		if !automatic && state.LastCheck.After(run.check.Add(-PatrolWindow)) {
			state.From = maxTime(state.Baseline, run.check.Add(-PatrolWindow))
		}
		if !state.Recheck.IsZero() {
			state.From = maxTime(state.Baseline, minTime(state.From, state.Recheck.Add(-time.Nanosecond)))
			state.Recheck = time.Time{}
		}
		if err = state.save(db); err != nil {
			return summary, err
		}
	}
	// Upgrading an already checkpointed but not yet completed interval
	// may supply From without the optional preview baseline.
	if state.Baseline.IsZero() {
		state.Baseline = state.From
	}
	if state.Baseline.After(state.From) || state.From.After(run.check) {
		return summary, errors.New("巡检断点异常，请核查")
	}

	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		if cleanupErr := patrolEvidenceTriggers(db.WithContext(cleanup), false); cleanupErr != nil {
			logger.Warnf("patrol cleanup failed: %v", cleanupErr)
		}
	}()
	if err = patrolEvidenceTriggers(db, true); err != nil {
		return summary, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		if !PatrolReady() {
			return summary, context.Canceled
		}
		run.phase("read", 0)
		run.version, err = patrolVersion(db)
		if err != nil {
			break
		}
		if state.GraceOnly {
			summary = PatrolRunSummary{CheckedAt: run.check, ByKind: map[string]int{}}
		} else {
			summary, err = run.inspect(ctx, db, state.Pending)
		}
		if err == nil {
			summary.WindowStart = state.From
			err = run.checkCycles(db, &state, now, &summary)
		}
		if err == nil && !PatrolReady() {
			err = context.Canceled
		}
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			run.phase("finish", 0)
			err = run.batch(db, func(conn *gorm.DB) error {
				return conn.Transaction(func(tx *gorm.DB) error {
					current, err := patrolVersion(tx)
					if err != nil {
						return err
					}
					if current != run.version {
						return errPatrolChanged
					}
					if !PatrolReady() {
						return context.Canceled
					}
					success := patrolState{UnknownSchedule: state.UnknownSchedule, Baseline: state.Baseline, Warning: state.Warning, Recheck: state.Recheck, LastCheck: run.check, LastSuccess: now.Add(time.Since(run.started)).UTC(), Day: patrolDay(run.check)}
					if state.GraceOnly {
						success.LastSuccess = state.LastSuccess
						success.Day = state.Day
					}
					if e := saveConfig(tx, confirmedCycleKey, success); e != nil {
						return e
					}
					return success.save(tx)
				})
			})
		}
		if !errors.Is(err, errPatrolChanged) {
			break
		}
	}
	if errors.Is(err, errContinuePatrol) {
		state.RetryAt = now.Add(time.Since(run.started) + time.Minute).UTC()
		return PatrolRunSummary{}, state.save(db)
	}
	if err != nil && !errors.Is(err, context.Canceled) && PatrolReady() {
		state.Failures++
		state.RetryAt = now.Add(time.Since(run.started) + (time.Minute << min(5, state.Failures-1))).UTC()
		saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		err = errors.Join(err, state.save(db.WithContext(saveCtx)))
	}
	return summary, err
}

// 主库只开放一条连接。临时触发器只计算本连接对证据表的写入，
// 与业务事务一起回滚。连接被替换后临时表消失，版本检查会安全失败。
// 其他进程的提交继续用 data_version 保守校验。
func patrolEvidenceTriggers(db *gorm.DB, enable bool) error {
	return db.Connection(func(conn *gorm.DB) error {
		if enable {
			if err := conn.Exec("CREATE TEMP TABLE IF NOT EXISTS patrol_revision AS SELECT 0 AS revision").Error; err != nil {
				return err
			}
		}
		for _, table := range []string{"workflows", "jobs", "job_executions", "reports", "episodes", "podcasts", "podcast_feed_reviews", "report_episode_inclusions", "workflow_patrol_findings", "feed_gaps"} {
			if enable && !conn.Migrator().HasTable(table) {
				continue
			}
			for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
				name := "patrol_" + table + "_" + op
				sql := "DROP TRIGGER IF EXISTS temp." + name
				if enable {
					sql = "CREATE TEMP TRIGGER IF NOT EXISTS " + name + " AFTER " + op + " ON main." + table +
						" BEGIN UPDATE patrol_revision SET revision=revision+1; END"
				}
				if err := conn.Exec(sql).Error; err != nil {
					return err
				}
			}
		}
		if !enable {
			return conn.Exec("DROP TABLE IF EXISTS temp.patrol_revision").Error
		}
		return nil
	})
}

type patrolRevision struct{ Local, External int64 }

var errPatrolChanged = errors.New("巡检证据已变化，需重新核对")

func patrolVersion(db *gorm.DB) (patrolRevision, error) {
	var v patrolRevision
	err := db.Raw("SELECT revision AS local, data_version AS external FROM temp.patrol_revision, pragma_data_version").Scan(&v).Error
	return v, err
}

func (run *patrolRun) commitFindings(db *gorm.DB, open map[string]models.WorkflowPatrolFinding, detected []patrolFinding, summary *PatrolRunSummary) error {
	index := make(map[string]patrolFinding, len(detected))
	keys := make([]string, 0, len(open)+len(detected))
	for key := range open {
		keys = append(keys, key)
	}
	for _, f := range detected {
		key := findingIdentity(f)
		if _, ok := index[key]; !ok {
			if _, exists := open[key]; !exists {
				keys = append(keys, key)
			}
		}
		index[key] = f
	}
	summary.Detected = len(index)
	for _, finding := range index {
		summary.ByKind[finding.Kind]++
	}
	if len(keys) == 0 {
		// 无异常时由最后的成功水位事务核对证据版本。
		return nil
	}
	sort.Strings(keys)
	// 巡检自身失败只在最后一批完成时归档，避免中途崩溃先清掉告警。
	sort.SliceStable(keys, func(i, j int) bool {
		return open[keys[i]].Kind != PatrolKindPatrolFailed && open[keys[j]].Kind == PatrolKindPatrolFailed
	})
	run.phase("verify", 0)
	evaluated := map[string]models.FeedGap{}
	backfill := map[string]*patrolRecovery{}
	for _, key := range keys {
		row := open[key]
		if fresh, ok := index[key]; ok {
			row.Kind, row.ObjectKey, row.WorkflowID = fresh.Kind, fresh.ObjectKey, fresh.WorkflowID
		}
		if row.Kind != models.PatrolKindFeedFailed {
			continue
		}
		podcast, job, ok := gapIdentity(row.ObjectKey)
		if !ok {
			continue
		}
		err := run.batch(db, func(conn *gorm.DB) error {
			if !conn.Migrator().HasTable(&models.FeedGap{}) {
				return nil
			}
			var g models.FeedGap
			if err := conn.Where("job_id=? AND podcast_id=? AND workflow_id=?", job, podcast, row.WorkflowID).Limit(1).Find(&g).Error; err != nil {
				return err
			}
			if g.JobID == 0 || g.ReportID == 0 {
				rec := &patrolRecovery{}
				if err := conn.Where("workflow_id=? AND id=?", row.WorkflowID, job).Limit(1).Find(&rec.job).Error; err != nil {
					return err
				}
				if rec.job.ID == 0 || !models.OfficialReportTrigger(rec.job.TriggeredBy) || models.IsActiveJobStatus(rec.job.Status) {
					return nil
				}
				if err := conn.Where("job_id=? AND podcast_id=? AND status=?", job, podcast, models.ExecutionStatusFailed).Limit(1).Find(&rec.execution).Error; err != nil {
					return err
				}
				if rec.execution.ID == 0 {
					return nil
				}
				if err := conn.Where("job_id=?", job).Limit(1).Find(&rec.report).Error; err != nil {
					return err
				}
				backfill[key] = rec
				return nil
			}
			if g.LeaseUntil != nil && g.LeaseUntil.After(run.check) {
				return nil
			}

			if err := EvaluateGap(conn, &g, run.check); err != nil {
				return err
			}
			if GapComplete(g) {
				delete(index, key)
			}
			evaluated[key] = g
			return nil
		})
		if err != nil {
			return err
		}
	}
	for _, key := range keys {
		if _, ok := index[key]; ok {
			continue
		}
		var resolved bool
		err := run.batch(db, func(conn *gorm.DB) error {
			var err error
			if g, ok := evaluated[key]; ok {
				resolved = GapComplete(g)
				return nil
			}
			if backfill[key] != nil {
				return nil
			}
			resolved, err = patrolResolved(conn, open[key])
			return err
		})
		if err != nil {
			return err
		}
		if !resolved {
			delete(open, key)
		}
	}
	run.phase("write", 0)
	for len(keys) > 0 {
		if !PatrolReady() {
			return context.Canceled
		}
		n := min(len(keys), 8)
		err := run.batch(db, func(conn *gorm.DB) error {
			return conn.Transaction(func(tx *gorm.DB) error {
				v, err := patrolVersion(tx)
				if err != nil {
					return err
				}
				if v != run.version {
					return errPatrolChanged
				}
				for _, key := range keys[:n] {
					existing, seen := open[key]
					if rec := backfill[key]; rec != nil {
						if err := syncsvc.RegisterReportGap(tx, &rec.job, &rec.report, rec.execution); err != nil {
							return err
						}
					}
					if g, ok := evaluated[key]; ok {
						changes := map[string]any{"state": g.State, "evidence": g.Evidence, "pending": g.Pending, "included_report_id": g.IncludedReportID}
						if g.State == models.GapManual || GapComplete(g) {
							changes["due_at"] = nil
						}
						if g.LeaseUntil != nil {
							changes["lease_until"] = nil
						}
						op := tx.Model(&models.FeedGap{}).Where("job_id=? AND podcast_id=? AND (lease_until IS NULL OR lease_until<=?) AND identity=? AND attempts=? AND report_id=? AND [from]=? AND until=?", g.JobID, g.PodcastID, run.check, g.Identity, g.Attempts, g.ReportID, g.From, g.Until).Updates(changes)
						if op.Error != nil {
							return op.Error
						}
						if op.RowsAffected != 1 {
							return errPatrolChanged
						}
					}
					f, positive := index[key]
					if positive && f.historyOnly {
						if !seen {
							history := models.WorkflowPatrolFinding{WorkflowID: f.WorkflowID, Kind: f.Kind, ObjectKey: f.ObjectKey, CycleKey: f.CycleKey, Status: models.PatrolStatusArchived, Impact: f.Impact, Reason: f.Reason, LastAction: "单次偏慢，保留历史", FirstSeenAt: run.check, LastSeenAt: run.check, Occurrences: 1}
							if err := tx.Where("workflow_id=? AND cycle_key=? AND kind=? AND object_key=?", f.WorkflowID, f.CycleKey, f.Kind, f.ObjectKey).FirstOrCreate(&history).Error; err != nil {
								return err
							}
						}
						continue
					}
					if positive && seen && existing.LastSeenAt.Equal(run.check) {
						continue
					}
					switch {
					case positive:
						if rec := f.recovery; rec != nil {
							if tx.Migrator().HasTable(&models.FeedGap{}) {
								if err := syncsvc.RegisterReportGap(tx, &rec.job, &rec.report, rec.execution); err != nil {
									return err
								}
							} else if err := syncsvc.QueueVerifiedRecovery(tx, rec.podcastID, rec.url, rec.from, rec.until); err != nil {
								return err
							}
						}
						if seen {
							updated, err := updateRecurringFinding(tx, existing, f, run.check)
							if err != nil {
								return err
							}
							if updated {
								summary.Updated++
							}
						} else {
							reopened, err := reopenOrCreateFinding(tx, f, run.check)
							if err != nil {
								return err
							}
							if reopened {
								summary.Reopened++
							}
						}
					case seen:
						var archived bool
						var err error
						if g, ok := evaluated[key]; ok {
							plan := ReviewEvidence{Action: "可归档", Evidence: g.Evidence, State: g.State, IncludedReportID: g.IncludedReportID, Releasable: GapComplete(g)}
							archived, err = applyReviewedFinding(tx, existing, plan, run.check)
						} else {
							archived, err = archiveFinding(tx, existing, run.check, "已核实恢复，自动归档")
						}
						if err != nil {
							return err
						}
						if archived {
							summary.Archived++
						}
					}
				}
				if !PatrolReady() {
					return context.Canceled
				}
				run.version, err = patrolVersion(tx)
				return err
			})
		})
		if err != nil {
			return fmt.Errorf("巡检批次提交失败: %w", err)
		}
		keys = keys[n:]
	}
	return nil
}

func patrolReferenceTime(db *gorm.DB) time.Time {
	if run, ok := db.Statement.Context.Value(runContextKey{}).(*patrolRun); ok {
		return run.check
	}
	return time.Now()
}

func PatrolProgress(db *gorm.DB) (check, finished, pending time.Time, err error) {
	if !db.Migrator().HasTable(&models.SyncConfig{}) {
		return
	}
	state, err := readPatrolState(db)
	return state.LastCheck, state.LastSuccess, state.Pending, err
}
