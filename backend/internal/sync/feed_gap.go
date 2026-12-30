package sync

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type workflowWindowKey struct{}

func FeedBinding(p *models.Podcast) string {
	binding := fmt.Sprintf("%d\x00%s\x00%s\x00%s\x00%s\x00%s", p.ID, p.FeedURL, p.XYZID, p.Link, p.PodcastGUID, p.ITunesID)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(binding)))
}

// RegisterReportGap is called in the report transaction and again when
// reconciling historical failures. A trusted source is required to fetch,
// but an outage must be durable even before discovery succeeds.
func RegisterReportGap(tx *gorm.DB, job *models.Job, report *models.Report, exec models.JobExecution) error {
	if exec.PodcastID == nil || (job.TriggeredBy != "cron" && job.TriggeredBy != "cron-catchup") || exec.JobID != job.ID || job.ID == 0 {
		return nil
	}
	gap := models.FeedGap{JobID: job.ID, PodcastID: *exec.PodcastID, WorkflowID: job.WorkflowID, State: models.GapUnknown, Evidence: "原报告核对范围待确认"}
	if report != nil && report.JobID == job.ID && report.TimeRangeEnd.After(report.TimeRangeStart) && (!report.TimeRangeStart.IsZero() || job.Selection != nil) {
		gap.ReportID, gap.From, gap.Until = report.ID, job.Selection.ReportStart(gap.PodcastID, report.TimeRangeStart.UTC()), report.TimeRangeEnd.UTC()
	}
	var p models.Podcast
	row := tx.Where("id=? AND is_subscribed AND feed_url=?", gap.PodcastID, exec.PodcastFeedURL).Limit(1).Find(&p)
	if row.Error != nil {
		return row.Error
	}
	if row.RowsAffected == 1 && p.FeedURL != "" && (job.Selection == nil || job.Selection.Targets[p.ID].Identity == FeedBinding(&p)) {
		gap.Identity = FeedBinding(&p)
	} else {
		gap.Evidence = "请核实订阅地址和节目身份"
	}
	if gap.Identity != "" && gap.ReportID != 0 && gap.From.IsZero() {
		gap.State, gap.Evidence = models.GapManual, "全量历史起点缺少覆盖证据，需核实完整来源列表"
	}
	if gap.Identity != "" && !gap.From.IsZero() && gap.Until.After(gap.From) {
		when := job.EndTime
		if when == nil {
			when = &report.GeneratedAt
		}
		if !when.IsZero() {
			gap.ScheduledAt = when.UTC()
			due := gap.ScheduledAt.Add(15 * time.Minute)
			gap.DueAt = &due
			gap.State = models.GapPending
			gap.Evidence = "等待核对原期节目列表"
		}
	}
	insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&gap)
	if insert.Error != nil || insert.RowsAffected != 0 || gap.ReportID == 0 {
		return insert.Error
	}
	// Attach a late report once without replacing the original binding or budget.
	return tx.Model(&models.FeedGap{}).Where("job_id=? AND podcast_id=? AND report_id=0 AND identity=? AND attempts=0", gap.JobID, gap.PodcastID, gap.Identity).Updates(map[string]any{"report_id": gap.ReportID, "from": gap.From, "until": gap.Until, "scheduled_at": gap.ScheduledAt, "due_at": gap.DueAt, "state": gap.State, "evidence": gap.Evidence}).Error
}

// SetReportGapReviewer binds the same report checks used by patrol before
// starting sync workers. This keeps the feed reader independent of rendering.
func (s *Service) SetReportGapReviewer(review func(*gorm.DB, *models.FeedGap, time.Time) error) {
	s.reviewReportGap = review
}

// RecoveredAt records source proof. A missing/older CheckedAt is durable
// work, even after a crash between saving the proof and inspecting the report.
func (s *Service) reconcileRecoveredGaps(ctx context.Context, now time.Time) {
	if s.reviewReportGap == nil {
		return
	}
	db := s.db.WithContext(ctx)
	var rows []models.FeedGap
	err := db.Select("job_id,podcast_id").Where("recovered_at IS NOT NULL AND (checked_at IS NULL OR checked_at<recovered_at) AND (lease_until IS NULL OR lease_until<=?)", now).
		Order("recovered_at,job_id,podcast_id").Limit(32).Find(&rows).Error
	if err != nil {
		logger.Warnf("读取待核对报告失败: %v", err)
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		s.reconcileRecoveredGap(db, row.JobID, row.PodcastID, now)
	}
}

func (s *Service) reconcileRecoveredGap(db *gorm.DB, job, show uint, now time.Time) {
	if s.reviewReportGap == nil {
		return
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		var row models.FeedGap
		q := tx.Where("job_id=? AND podcast_id=? AND recovered_at IS NOT NULL AND (checked_at IS NULL OR checked_at<recovered_at) AND (lease_until IS NULL OR lease_until<=?)", job, show, now).Limit(1).Find(&row)
		if q.Error != nil || q.RowsAffected == 0 {
			return q.Error
		}
		if err := s.reviewReportGap(tx, &row, now); err != nil {
			return err
		}
		return tx.Model(&row).Where("identity=? AND report_id=? AND recovered_at=? AND (checked_at IS NULL OR checked_at<recovered_at)", row.Identity, row.ReportID, row.RecoveredAt).
			Updates(map[string]any{"state": row.State, "evidence": row.Evidence, "pending": row.Pending, "included_report_id": row.IncludedReportID, "checked_at": now, "lease_until": nil}).Error
	})
	if err != nil {
		logger.Warnf("核对补入内容失败 job=%d podcast=%d，保留待复核记录: %v", job, show, err)
	}
}

var gapOffsets = []time.Duration{15 * time.Minute, 2 * time.Hour, 24 * time.Hour}

func nextGapDue(row models.FeedGap, now time.Time) *time.Time {
	if row.Attempts >= len(gapOffsets) {
		return nil
	}
	due := row.ScheduledAt.Add(gapOffsets[row.Attempts])
	if due.Before(now.Add(15 * time.Minute)) {
		due = now.Add(15 * time.Minute)
	}
	return &due
}

func (s *Service) runDueFeedGaps(ctx context.Context, now time.Time) {
	// Keep review bounded even when all scheduling windows expired offline.
	ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
	defer cancel()
	for i := 0; i < 16 && ctx.Err() == nil; i++ {
		var next models.FeedGap
		q := s.db.WithContext(ctx).Select("job_id").Where("attempts<? AND due_at<=? AND (lease_until IS NULL OR lease_until<=?) AND state=? AND report_id>0 AND until<=?", len(gapOffsets), now, now, models.GapPending, now).Limit(1).Find(&next)
		if q.Error != nil || q.RowsAffected == 0 {
			return
		}
		if err := s.reviewDueGaps(ctx, now, s.recoverBoundWindow); err != nil {
			if ctx.Err() == nil {
				logger.Warnf("后台报告缺口核对失败，等待下轮重试")
			}
			return
		}
		now = time.Now().UTC()
	}
}

type recoveryProbe func(context.Context, uint, time.Time, time.Time, func(context.Context, string) error, string) (*EpisodeRecoveryResult, error)

// Keep the original windows separate. Only overlapping, due subscribers
// share one request. A stale owner cannot publish after a new claim.
func (s *Service) reviewDueGaps(ctx context.Context, now time.Time, recoverWindow recoveryProbe) error {
	db := s.db.WithContext(ctx)
	var due []models.FeedGap
	if err := db.Where("attempts<? AND due_at<=? AND (lease_until IS NULL OR lease_until<=?) AND state=? AND report_id>0 AND until<=?", len(gapOffsets), now, now, models.GapPending, now).Order("due_at,job_id,podcast_id").Limit(16).Find(&due).Error; err != nil {
		return err
	}
	if len(due) == 0 {
		return nil
	}
	// Intersecting a stale interval with a valid interval must never widen a fetch.
	first := due[0]
	lease := now.Add(2 * time.Minute)
	var group []models.FeedGap
	from, until := first.From, first.Until
	checkReports := db.Migrator().HasTable(&models.Report{})
	err := db.Transaction(func(tx *gorm.DB) error {
		for _, g := range due {
			if g.State != models.GapPending || g.ReportID == 0 || g.Until.After(now) || g.From.IsZero() || !g.Until.After(g.From) {
				continue
			}
			if g.PodcastID != first.PodcastID || g.Identity != first.Identity || g.From.After(until) || g.Until.Before(from) {
				continue
			}
			if checkReports {
				var ref models.Report
				if err := tx.Select("id,job_id,time_range_start,time_range_end").Where("id=? AND job_id=?", g.ReportID, g.JobID).Limit(1).Find(&ref).Error; err != nil {
					return err
				}
				valid, err := SameReportWindow(tx, &g, &ref)
				if err != nil {
					return err
				}
				if !valid {
					if err := tx.Model(&models.FeedGap{}).Where("job_id=? AND podcast_id=? AND identity=? AND due_at=? AND attempts=? AND (lease_until IS NULL OR lease_until<=?)", g.JobID, g.PodcastID, g.Identity, g.DueAt, g.Attempts, now).Updates(map[string]any{"state": models.GapManual, "evidence": "原报告证据有变化，请先核实", "due_at": nil}).Error; err != nil {
						return err
					}
					if len(group) == 0 {
						return nil
					}
					continue
				}
			}
			if g.Attempts >= len(gapOffsets) {
				continue
			}
			op := tx.Model(&models.FeedGap{}).Where("job_id=? AND podcast_id=? AND identity=? AND due_at=? AND attempts=? AND (lease_until IS NULL OR lease_until<=?)", g.JobID, g.PodcastID, g.Identity, g.DueAt, g.Attempts, now).Update("lease_until", lease)
			if op.Error != nil {
				return op.Error
			}
			if op.RowsAffected == 0 {
				if len(group) == 0 {
					return nil
				}
				continue
			}
			group = append(group, g)
			if g.From.Before(from) {
				from = g.From
			}
			if g.Until.After(until) {
				until = g.Until
			}
		}
		return nil
	})
	if err != nil || len(group) == 0 {
		return err
	}
	started := time.Now()
	run, cancel := context.WithTimeout(feed.WithRequestPriority(ctx, feed.RecoveryAccess), 90*time.Second)
	defer cancel()
	var podcast models.Podcast
	available, err := s.gapSource(run, first, &podcast)
	if err != nil {
		return err
	}
	var result *EpisodeRecoveryResult
	var failure error
	if available {
		result, failure = recoverWindow(run, first.PodcastID, from, until.Add(time.Nanosecond), nil, first.Identity)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	finished := now.Add(time.Since(started))
	if !finished.Before(lease) {
		return nil
	}
	var verified []uint
	err = db.Transaction(func(tx *gorm.DB) error {
		for _, row := range group {
			updates := map[string]any{"lease_until": nil, "checked_at": finished}
			state, reason := models.GapPending, "来源暂不可用，等待下次复查"
			row.Attempts++
			next := nextGapDue(row, finished)
			if checkReports {
				var report models.Report
				if err := tx.Select("id,job_id,time_range_start,time_range_end").Where("id=? AND job_id=?", row.ReportID, row.JobID).Limit(1).Find(&report).Error; err != nil {
					return err
				}
				valid, err := SameReportWindow(tx, &row, &report)
				if err != nil {
					return err
				}
				if !valid {
					if err := tx.Model(&models.FeedGap{}).Where("job_id=? AND podcast_id=? AND lease_until=? AND attempts=? AND identity=? AND report_id=? AND [from]=? AND until=?", row.JobID, row.PodcastID, lease, row.Attempts-1, row.Identity, row.ReportID, row.From, row.Until).Updates(map[string]any{"state": models.GapManual, "lease_until": nil, "due_at": nil, "evidence": "原期报告证据变化，需重新核对"}).Error; err != nil {
						return err
					}
					continue
				}
			}
			var current models.Podcast
			if err := tx.Where("id=?", row.PodcastID).Limit(1).Find(&current).Error; err != nil {
				return err
			}
			switch {
			case !current.IsSubscribed || FeedBinding(&current) != row.Identity:
				state, reason, next = models.GapManual, "订阅或来源身份已变化，请核实", nil
			case !available:
				reason = "等待确认可信来源"
			case failure != nil || result == nil:
				reason = "来源复查中断，保留已核实的单集"
				if result != nil && len(result.Unplayable) > 0 {
					reason = "存在暂时无法播放的单集，来源复查中断"
				}
			case result.VerifiedFrom == nil || result.VerifiedFrom.After(row.From):
				reason = "可见列表未完整覆盖原报告范围"
			case len(result.Unplayable) > 0:
				reason = "存在暂时无法播放的单集"
			default:
				updates["recovered_at"] = finished
				updates["checked_at"] = nil
				state, reason, next = models.GapAwaitReport, "已核对来源范围，等待正式收录证据", nil
			}
			if next == nil && state == models.GapPending {
				state = models.GapManual
				reason += "，三次复查已用完"
			}
			updates["state"], updates["evidence"], updates["due_at"], updates["attempts"] = state, reason, next, row.Attempts
			r := tx.Model(&models.FeedGap{}).Where("job_id=? AND podcast_id=? AND identity=? AND attempts=? AND lease_until=? AND state=? AND due_at=? AND report_id=? AND [from]=? AND until=?", row.JobID, row.PodcastID, row.Identity, row.Attempts-1, lease, row.State, row.DueAt, row.ReportID, row.From, row.Until).Updates(updates)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected == 1 && state == models.GapAwaitReport {
				verified = append(verified, row.JobID)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, id := range verified {
		s.reconcileRecoveredGap(db, id, first.PodcastID, finished)
	}
	return nil
}

func (s *Service) gapSource(ctx context.Context, row models.FeedGap, p *models.Podcast) (bool, error) {
	err := s.db.WithContext(ctx).First(p, row.PodcastID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil || !p.IsSubscribed || FeedBinding(p) != row.Identity {
		return false, err
	}
	if xiaoyuzhouSubscribedPodcastID(p) != "" {
		return true, nil
	}
	if !s.db.Migrator().HasTable(&models.PodcastAlternativeFeed{}) {
		return false, nil
	}
	key := alternativeIdentity{itunesID: parseITunesID(p.ITunesID), podcastGUID: normalizeIdentity(p.PodcastGUID)}
	cached, hit := s.readMatchingAlternative(ctx, p, key)
	return hit && cached.Status == models.AlternativeCacheVerified && cached.Verification == feed.IdentityVerificationVerifiedEpisode && feed.IsPublicAlternativeURL(cached.AlternativeFeedURL), ctx.Err()
}

// A later ordinary, verified read can settle a window even after the three
// scheduled probes were used. Never send another feed request from this path.
// Each original range must be supported by this one live observation.
func (s *Service) noteScheduledCoverage(ctx context.Context, p *models.Podcast, job uint, source *feed.FetchResult) {
	var audioProbe func(context.Context, string) error
	if s.publicAlternativeFetcher != nil {
		audioProbe = s.publicAlternativeFetcher.CheckPublicAudio
	}
	s.noteScheduledCoverageWithProbe(ctx, p, job, source, audioProbe)
}

func (s *Service) noteScheduledCoverageWithProbe(ctx context.Context, p *models.Podcast, job uint, source *feed.FetchResult, audioProbe func(context.Context, string) error) {
	if !s.feedReviewsEnabled || source == nil || source.Feed == nil || source.Access.Freshness != feed.FreshnessLive || !p.IsSubscribed || !s.db.Migrator().HasTable(&models.FeedGap{}) {
		return
	}
	if source.Access.SourceType != feed.AccessSourcePrimary && source.Access.IdentityVerification != feed.IdentityVerificationVerifiedEpisode && source.Access.IdentityVerification != feed.IdentityVerificationVerifiedMetadata {
		return
	}
	now := time.Now().UTC()
	identity := FeedBinding(p)
	db := s.db.WithContext(ctx)
	var windows []models.FeedGap
	query := db.Where("podcast_id=? AND identity=? AND recovered_at IS NULL AND report_id<>0 AND until<=? AND (lease_until IS NULL OR lease_until<=?)", p.ID, identity, now, now)
	if job != 0 {
		query = query.Where("job_id<?", job)
	}
	if err := query.Where("state IN ?", []string{models.GapPending, models.GapManual, models.GapUnknown}).Order("job_id").Limit(16).Find(&windows).Error; err != nil {
		logger.Warnf("读取待核对的原期列表失败 podcast=%d", p.ID)
		return
	}
	// Keep the normal workflow on its own deadline; unconfirmed items stay pending.
	probe, cancel := context.WithTimeout(feed.WithRequestPriority(ctx, feed.RecoveryAccess), 3*time.Second)
	defer cancel()
	playableByURL := map[string]bool{}
	for _, window := range windows {
		if window.From.IsZero() || !window.Until.After(window.From) || probe.Err() != nil {
			continue
		}
		episodes, proof := verifiedRecoveryList(source, window.From, window.Until.Add(time.Nanosecond), now)
		reason := "可见列表未完整覆盖原报告范围"
		complete := proof != nil
		for _, item := range episodes {
			if !complete {
				break
			}
			audio := item.Enclosures[0].URL
			// Cache only the audio check. Two different releases may use one URL,
			// and each release still needs its own stored episode.
			episode := s.convertGofeedItemToEpisode(p, item)
			var matches []models.Episode
			if err := db.Where("podcast_id=? AND collection_only=0 AND COALESCE(history_import,0)=0 AND ((guid<>'' AND guid=?) OR julianday(published_date)=julianday(?))", p.ID, episode.GUID, *item.PublishedParsed).Limit(5).Find(&matches).Error; err != nil {
				return
			}
			if !existingRecoveryEpisode(item, episode, matches) {
				reason = "来源有单集尚未核实入库"
				complete = false
				break
			}
			playable, seen := playableByURL[audio]
			if !seen {
				playable = audioProbe != nil && audioProbe(probe, audio) == nil
				playableByURL[audio] = playable
			}
			if !playable {
				reason = "存在暂时无法播放的单集"
				complete = false
				break
			}
		}
		if probe.Err() != nil {
			return
		}
		if !complete {
			if window.State == models.GapManual && window.Evidence != reason {
				if err := db.Model(&models.FeedGap{}).Where("job_id=? AND podcast_id=? AND identity=? AND report_id=? AND state=? AND evidence=? AND recovered_at IS NULL AND (lease_until IS NULL OR lease_until<=?)", window.JobID, p.ID, identity, window.ReportID, window.State, window.Evidence, now).Update("evidence", reason).Error; err != nil {
					logger.Warnf("保存来源覆盖依据失败 job=%d", window.JobID)
				}
			}
			continue
		}
		changed := false
		err := db.Transaction(func(tx *gorm.DB) error {
			var current models.Podcast
			if err := tx.Where("id=?", p.ID).Limit(1).Find(&current).Error; err != nil {
				return err
			}
			if !current.IsSubscribed || FeedBinding(&current) != identity {
				return nil
			}
			op := tx.Model(&models.FeedGap{}).Where("podcast_id=? AND job_id=? AND attempts=? AND identity=? AND report_id=? AND [from]=? AND until=? AND state=? AND (lease_until IS NULL OR lease_until<=?) AND recovered_at IS NULL", window.PodcastID, window.JobID, window.Attempts, identity, window.ReportID, window.From, window.Until, window.State, now).Updates(map[string]any{"state": models.GapAwaitReport, "due_at": nil, "lease_until": nil, "checked_at": nil, "recovered_at": now, "evidence": "后续同步已核实来源范围，等待核对收录"})
			changed = op.RowsAffected == 1
			return op.Error
		})
		if err != nil {
			logger.Warnf("保存原期核对结果失败 job=%d", window.JobID)
			return
		}
		if changed {
			s.reconcileRecoveredGap(db, window.JobID, window.PodcastID, now)
		}
	}
}

// SameReportWindow confirms that a recovered window still belongs to this
// report. Only incremental runs may have a narrower per-podcast lower bound.
func SameReportWindow(db *gorm.DB, gap *models.FeedGap, report *models.Report) (bool, error) {
	if report.ID == 0 || !report.TimeRangeEnd.Equal(gap.Until) {
		return false, nil
	}
	if report.TimeRangeStart.Equal(gap.From) {
		return true, nil
	}
	var job models.Job
	if err := db.Select("selection").Where("id=?", gap.JobID).Limit(1).Find(&job).Error; err != nil {
		return false, err
	}
	return job.Selection != nil && job.Selection.From.Equal(report.TimeRangeStart) && job.Selection.Until.Equal(report.TimeRangeEnd) && job.Selection.ReportStart(gap.PodcastID, report.TimeRangeStart).Equal(gap.From), nil
}
