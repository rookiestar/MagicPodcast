package sync

import (
	"context"
	"time"

	"magicpodcast/internal/feed"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Service) ensureFeedReview(id uint) {
	now := time.Now().UTC()
	row := models.PodcastFeedReview{PodcastID: id, CheckAfter: &now}
	if err := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		logger.Warnf("queue feed review for podcast %d: %v", id, err)
	}
}

// StartFeedReviews is called once by the router, only when background
// scheduling is enabled. Unfinished rows remain due across restarts.
func (s *Service) StartFeedReviews() {
	if !s.feedReviewsEnabled {
		return
	}
	s.alternativePrewarmMu.Lock()
	defer s.alternativePrewarmMu.Unlock()
	if s.alternativePrewarmClosed || s.stopFeedReviews != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.stopFeedReviews = cancel
	if s.podcastIndexQuery != nil {
		s.podcastIndexQuery.EnableBackgroundDiscovery()
	}
	s.alternativePrewarmWG.Add(1)
	go func() {
		defer s.alternativePrewarmWG.Done()
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			if s.podcastIndexQuery != nil {
				s.runFeedReviews(ctx)
			}
			s.runPrimaryProbes(ctx, s.feedFetcher.FetchFeedWithContextDetailed)
			if s.db.Migrator().HasTable(&models.FeedGap{}) {
				s.reconcileRecoveredGaps(ctx, time.Now().UTC())
				s.runDueFeedGaps(ctx, time.Now().UTC())
			}
			s.runEpisodeRecoveries(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) runFeedReviews(ctx context.Context) {
	probe, cancel := context.WithTimeout(ctx, AlternativeLiveQueryTimeout)
	revision := s.podcastIndexQuery.CatalogRevision(probe)
	cancel()
	if revision == "" {
		return
	}
	db := s.db.WithContext(ctx)
	now := time.Now().UTC()
	// Bring forward pre-existing negative results after the first healthy
	// directory open. Registered, verified alternatives keep their binding.
	if err := db.Exec(`INSERT INTO podcast_feed_reviews (podcast_id, check_after)
		SELECT a.podcast_id, ? FROM podcast_alternative_feeds a
		JOIN podcasts p ON p.id = a.podcast_id
		WHERE a.deleted_at IS NULL AND a.status = ? AND p.deleted_at IS NULL AND p.is_subscribed
		ON CONFLICT(podcast_id) DO NOTHING`, now, models.AlternativeCacheUnavailable).Error; err != nil {
		logger.Warnf("seed fallback reviews: %v", err)
		return
	}
	var due []models.PodcastFeedReview
	err := db.Table("podcast_feed_reviews AS r").Select("r.*").
		Joins("JOIN podcasts p ON p.id = r.podcast_id AND p.deleted_at IS NULL AND p.is_subscribed").
		Where("(r.check_after <= ? OR (COALESCE(r.outcome, '') <> 'verified' AND COALESCE(r.catalog_revision, '') <> ?))", now, revision).
		Order("r.check_after IS NULL, r.check_after, r.podcast_id").Limit(6).Find(&due).Error
	if err != nil {
		logger.Warnf("load due fallback reviews: %v", err)
		return
	}
	for _, review := range due {
		if ctx.Err() != nil {
			return
		}
		s.reviewPodcastFeed(ctx, review, revision)
	}
}

func (s *Service) reviewPodcastFeed(ctx context.Context, review models.PodcastFeedReview, revision string) {
	// Name-only fallback can scan a cold local directory. This budget is
	// independent of the workflow's short foreground lookup.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var podcast models.Podcast
	if s.db.WithContext(ctx).Where("is_subscribed").First(&podcast, review.PodcastID).Error != nil {
		return
	}
	identity, err := s.resolveAlternativeIdentityWithContext(ctx, &podcast)
	var candidate, verification, reason string
	var reviewedBinding *models.PodcastAlternativeFeed
	reusedVerification := false
	if err != nil {
		reason = "candidate_query_error"
	} else {
		cached, _ := s.readMatchingAlternative(ctx, &podcast, identity)
		reviewedBinding = cached
		if cached != nil && cached.Status == models.AlternativeCacheVerified && review.AlternativeFailures < 2 {
			candidate, verification = cached.AlternativeFeedURL, cached.Verification
			reusedVerification = true
		} else {
			var oldURL string
			if cached != nil {
				oldURL = cached.AlternativeFeedURL
			}
			candidate, verification, reason = s.discoverAlternative(ctx, &podcast, identity, oldURL)
		}
	}
	// Use the parent-independent database operation only after the bounded lookup
	// finished, so timeouts get a durable retry date. Compare against any newer
	// queue state or import before publishing this result.
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var current models.Podcast
		if tx.First(&current, podcast.ID).Error != nil || !current.IsSubscribed ||
			current.FeedURL != podcast.FeedURL || current.ITunesID != podcast.ITunesID ||
			current.PodcastGUID != podcast.PodcastGUID || current.XYZID != podcast.XYZID ||
			current.Title != podcast.Title || current.Author != podcast.Author || current.Link != podcast.Link {
			return nil
		}
		var latest models.PodcastFeedReview
		if err := tx.First(&latest, podcast.ID).Error; err != nil {
			return err
		}
		if !sameReviewRequest(latest.CheckAfter, review.CheckAfter) ||
			latest.AlternativeCycle != review.AlternativeCycle || latest.CatalogRevision != review.CatalogRevision {
			return nil
		}
		updates := map[string]any{"catalog_revision": revision, "outcome": reason, "check_after": nil}
		if candidate != "" {
			if !reusedVerification {
				if err := saveAlternative(tx, &podcast, identity, models.AlternativeCacheVerified, candidate, verification, ""); err != nil {
					return err
				}
			}
			updates["outcome"] = "verified"
			updates["alternative_key"] = feed.UserAgentGateFeedFingerprint(candidate)
			if review.AlternativeFailures >= 2 {
				updates["alternative_failures"] = 0
			}
		} else if reason == "previous_identity_rejected" && reviewedBinding != nil {
			// Keep the old address and evidence for diagnostics, but stop
			// serving it when its current contents no longer verify.
			updated := tx.Model(&models.PodcastAlternativeFeed{}).
				Where("id = ? AND alternative_feed_url = ? AND status = ? AND verified_at = ?",
					reviewedBinding.ID, reviewedBinding.AlternativeFeedURL, reviewedBinding.Status, reviewedBinding.VerifiedAt).
				Updates(map[string]any{"status": models.AlternativeCacheSuspended, "unavailable_reason": reason})
			if updated.Error != nil || updated.RowsAffected == 0 {
				return updated.Error
			}
			updates["check_after"] = time.Now().UTC().Add(24 * time.Hour)
		} else if isTransientAlternativeUnavailable(reason) || review.AlternativeFailures >= 2 {
			// Keep the last verified address and its evidence while it is down.
			delay := 30 * time.Minute
			if review.AlternativeFailures >= 2 {
				delay = 24 * time.Hour
			}
			updates["check_after"] = time.Now().UTC().Add(delay)
		}
		return tx.Model(&latest).Updates(updates).Error
	})
	if err != nil {
		logger.Warnf("save fallback review for podcast %d: %v", podcast.ID, err)
	}
}

func (s *Service) readMatchingAlternative(ctx context.Context, podcast *models.Podcast, identity alternativeIdentity) (*models.PodcastAlternativeFeed, bool) {
	var cached models.PodcastAlternativeFeed
	if err := s.db.WithContext(ctx).Where("podcast_id = ?", podcast.ID).First(&cached).Error; err != nil ||
		feed.CanonicalizeURL(cached.MainFeedURL) != feed.CanonicalizeURL(podcast.FeedURL) ||
		cached.IdentityKey != identity.key() {
		return nil, false
	}
	return &cached, true
}

func sameReviewRequest(left, right *time.Time) bool {
	if left == nil || right == nil {
		return left == right
	}
	return left.Equal(*right)
}

type missedFeedWindowKey struct{}
type missedFeedWindow struct{ from, until time.Time }

// WithMissedFeedWindow passes the scheduler's known downtime bounds to the
// ordinary episode sync entry point.
func WithMissedFeedWindow(ctx context.Context, from, until time.Time) context.Context {
	if from.IsZero() || !until.After(from) {
		return ctx
	}
	return context.WithValue(ctx, missedFeedWindowKey{}, missedFeedWindow{from.UTC(), until.UTC()})
}

func (s *Service) queueMissedEpisodeWindow(ctx context.Context, podcast *models.Podcast) {
	window, found := ctx.Value(missedFeedWindowKey{}).(missedFeedWindow)
	if !s.feedReviewsEnabled || !found || !podcast.IsSubscribed || xiaoyuzhouSubscribedPodcastID(podcast) == "" {
		return
	}
	if podcast.LastEpisodeSyncAt != nil && podcast.LastEpisodeSyncAt.After(window.from) {
		window.from = podcast.LastEpisodeSyncAt.UTC()
	}
	s.queueRecoveryWindow(ctx, podcast, window)
}

func (s *Service) queueRecoveryWindow(ctx context.Context, podcast *models.Podcast, window missedFeedWindow) {
	if !s.feedReviewsEnabled || !podcast.IsSubscribed || window.from.IsZero() || !window.until.After(window.from) {
		return
	}
	if jobID, _ := ctx.Value(workflowWindowKey{}).(uint); jobID != 0 && s.db.Migrator().HasTable(&models.FeedGap{}) {
		var job models.Job
		if err := s.db.WithContext(ctx).First(&job, jobID).Error; err != nil {
			logger.Warnf("核实缺口任务失败 job=%d: %v", jobID, err)
			return
		}
		if job.TriggeredBy == "cron" || job.TriggeredBy == "cron-catchup" {
			exec := models.JobExecution{JobID: jobID, PodcastID: &podcast.ID, PodcastFeedURL: podcast.FeedURL}
			if err := RegisterReportGap(s.db.WithContext(ctx), &job, nil, exec); err != nil {
				logger.Warnf("暂存部分覆盖失败 job=%d: %v", jobID, err)
			}
			return
		}
	}
	s.ensureFeedReview(podcast.ID)
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return extendRecoveryWindow(tx, podcast.ID, window)
	}); err != nil {
		logger.Warnf("queue recovery for podcast %d: %v", podcast.ID, err)
	}
}

// QueueVerifiedRecovery 由巡检在同一事务中复核来源及订阅状态后登记，
// 只允许曾通过核实且仍与当前订阅匹配的小宇宙节目，绝不触发历史报告改写。
func QueueVerifiedRecovery(tx *gorm.DB, id uint, address string, from, until time.Time) error {
	if address == "" || from.IsZero() || !until.After(from) || !tx.Migrator().HasTable(&models.PodcastFeedReview{}) {
		return nil
	}
	var podcast models.Podcast
	q := tx.Where("id=? AND is_subscribed AND feed_url=?", id, address).Limit(1).Find(&podcast)
	if q.Error != nil || q.RowsAffected != 1 || xiaoyuzhouSubscribedPodcastID(&podcast) == "" {
		return q.Error
	}
	var count int64
	if err := tx.Model(&models.PodcastFeedReview{}).Where("podcast_id=? AND public_success_at IS NOT NULL", id).Count(&count).Error; err != nil || count == 0 {
		return err
	}
	return extendRecoveryWindow(tx, id, missedFeedWindow{from: from, until: until})
}

func extendRecoveryWindow(tx *gorm.DB, id uint, window missedFeedWindow) error {
	var row models.PodcastFeedReview
	if err := tx.First(&row, id).Error; err != nil {
		return err
	}
	if row.RecoveryFrom != nil && row.RecoveryUntil != nil {
		if !window.until.After(*row.RecoveryUntil) && !window.from.Before(*row.RecoveryFrom) {
			return nil
		}
		if row.RecoveryOutcome != "covered" {
			// 扩展未处理区间不能重置冷却时间或重试预算。
			updates := map[string]any{}
			if window.from.Before(*row.RecoveryFrom) {
				updates["recovery_from"] = window.from
			}
			if window.until.After(*row.RecoveryUntil) {
				updates["recovery_until"] = window.until
			}
			return tx.Model(&row).Updates(updates).Error
		}
	}
	return tx.Model(&row).Updates(map[string]any{"recovery_from": window.from, "recovery_until": window.until,
		"recovery_covered_from": nil, "recovery_next": time.Now().UTC(), "recovery_outcome": "pending", "recovery_attempts": 0}).Error
}

func (s *Service) runEpisodeRecoveries(ctx context.Context) {
	var due []models.PodcastFeedReview
	db := s.db.WithContext(ctx)
	// 最后一次复查期间崩溃时，租约到期也要可见，不再无限重发。
	if err := db.Model(&models.PodcastFeedReview{}).Where("recovery_attempts>=3 AND recovery_next<=?", time.Now().UTC()).Updates(map[string]any{"recovery_outcome": "manual_review", "recovery_next": nil}).Error; err != nil {
		logger.Warnf("settle interrupted recovery: %v", err)
		return
	}
	queue := db
	if db.Migrator().HasTable(&models.FeedGap{}) {
		queue = queue.Where("NOT EXISTS (SELECT 1 FROM feed_gaps AS g WHERE g.podcast_id=r.podcast_id AND (g.due_at IS NOT NULL OR g.recovered_at IS NOT NULL) AND julianday(g.[from])<=julianday(r.recovery_from) AND julianday(g.until)>=julianday(r.recovery_until))")
	}
	err := queue.Table("podcast_feed_reviews AS r").Select("r.*").
		Joins("JOIN podcasts p ON p.id = r.podcast_id AND p.deleted_at IS NULL AND p.is_subscribed").
		Where("COALESCE(r.recovery_attempts,0)<3 AND r.recovery_next <= ? AND r.recovery_from IS NOT NULL AND r.recovery_until IS NOT NULL", time.Now().UTC()).
		Order("r.recovery_next, r.podcast_id").Limit(2).Find(&due).Error
	if err != nil {
		logger.Warnf("load due episode recoveries: %v", err)
		return
	}
	for _, row := range due {
		if ctx.Err() != nil {
			return
		}
		lease := time.Now().UTC().Add(2 * time.Minute)
		claim := db.Model(&models.PodcastFeedReview{}).Where("podcast_id=? AND recovery_next=? AND recovery_from=? AND recovery_until=? AND COALESCE(recovery_attempts,0)<3", row.PodcastID, row.RecoveryNext, row.RecoveryFrom, row.RecoveryUntil).Updates(map[string]any{"recovery_next": lease, "recovery_attempts": gorm.Expr("COALESCE(recovery_attempts,0)+1")})
		if claim.Error != nil || claim.RowsAffected != 1 {
			continue
		}
		row.RecoveryNext = &lease
		run, cancel := context.WithTimeout(feed.WithRequestPriority(ctx, feed.RecoveryAccess), 90*time.Second)
		result, err := s.RecoverPodcastEpisodeWindow(run, row.PodcastID, *row.RecoveryFrom, *row.RecoveryUntil, nil)
		cancel()
		if ctx.Err() != nil {
			return
		}
		updates := map[string]any{"recovery_next": time.Now().UTC().Add(24 * time.Hour), "recovery_outcome": "source_unavailable"}
		if result != nil {
			updates["recovery_covered_from"] = result.CoveredFrom
			switch {
			case err != nil:
				updates["recovery_outcome"] = "retry"
			case len(result.Unplayable) > 0:
				updates["recovery_outcome"] = "audio_unavailable"
			case result.CoveredFrom != nil && !result.CoveredFrom.After(*row.RecoveryFrom):
				updates["recovery_outcome"], updates["recovery_next"] = "covered", nil
			case len(result.Sources) > 0:
				updates["recovery_outcome"] = "partial_coverage"
			}
			logger.Infof("episode recovery: podcast=%d added=%d outcome=%s", row.PodcastID, result.Created, updates["recovery_outcome"])
		}
		if row.RecoveryAttempts >= 2 && updates["recovery_outcome"] != "covered" {
			updates["recovery_next"] = nil
			updates["recovery_outcome"] = "manual_review"
		}
		if err := db.Model(&models.PodcastFeedReview{}).
			Where("podcast_id = ? AND recovery_from = ? AND recovery_until = ? AND recovery_next = ?",
				row.PodcastID, row.RecoveryFrom, row.RecoveryUntil, row.RecoveryNext).Updates(updates).Error; err != nil {
			logger.Warnf("save episode recovery for podcast %d: %v", row.PodcastID, err)
		}
	}
}

type scheduledFeedCycleKey struct{}

// WithScheduledFeedCycle groups batch retries and overlapping workflows at
// the same scheduled minute into one independent observation.
func WithScheduledFeedCycle(ctx context.Context, started time.Time) context.Context {
	return context.WithValue(ctx, scheduledFeedCycleKey{}, started.Unix()/60)
}

func scheduledFeedCycle(ctx context.Context) int64 {
	cycle, _ := ctx.Value(scheduledFeedCycleKey{}).(int64)
	return cycle
}

func (s *Service) observeAlternative(ctx context.Context, id uint, address string, result *feed.FetchResult, err error) {
	cycle := scheduledFeedCycle(ctx)
	if !s.feedReviewsEnabled || cycle == 0 || ctx.Err() != nil {
		return
	}
	if err != nil && (result == nil || result.Access.ErrorCategory == feed.ErrorCategoryRateLimited ||
		result.Access.ErrorCategory == feed.ErrorCategoryCancelled) {
		return
	}
	s.ensureFeedReview(id)
	fetchErr := err
	addressKey := feed.UserAgentGateFeedFingerprint(address)
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var row models.PodcastFeedReview
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		if cycle < row.AlternativeCycle || (fetchErr != nil && cycle == row.AlternativeCycle && row.AlternativeKey == addressKey) {
			return nil
		}
		failures := row.AlternativeFailures
		updates := map[string]any{"alternative_cycle": cycle, "alternative_key": addressKey}
		if fetchErr == nil {
			now := time.Now().UTC()
			updates["last_alternative_success"] = now
			failures = 0
		} else {
			if row.AlternativeKey != addressKey {
				failures = 0
			}
			failures++
			if failures == 2 {
				updates["check_after"] = time.Now().UTC()
			}
		}
		updates["alternative_failures"] = failures
		return tx.Model(&row).Updates(updates).Error
	})
	if err != nil {
		logger.Warnf("record fallback observation for podcast %d: %v", id, err)
	}
}

// primaryRecheckDelay 按连续明确拒绝的周期数升级复查间隔：
// 第 2 次拒绝后 24 小时，第 3 次后 72 小时，其后 7 天封顶。
func primaryRecheckDelay(denials int) time.Duration {
	switch {
	case denials <= 2:
		return 24 * time.Hour
	case denials == 3:
		return 72 * time.Hour
	default:
		return 7 * 24 * time.Hour
	}
}

func (s *Service) primaryProbePlan(id uint) (repeatedlyDenied, verified bool) {
	var row models.PodcastFeedReview
	if !s.feedReviewsEnabled || s.db.First(&row, id).Error != nil {
		return false, false
	}
	return row.PrimaryDenials >= 2, row.PublicSuccessAt != nil || (row.LastAlternativeSuccess != nil && row.AlternativeFailures == 0)
}

func (s *Service) observePrimary(ctx context.Context, id uint, result *feed.FetchResult, fetchErr error) {
	cycle := scheduledFeedCycle(ctx)
	if !s.feedReviewsEnabled || cycle == 0 || ctx.Err() != nil || result == nil {
		return
	}
	s.ensureFeedReview(id)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row models.PodcastFeedReview
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		if cycle < row.PrimaryCycle || (fetchErr != nil && cycle == row.PrimaryCycle) {
			return nil
		}
		updates := map[string]any{"primary_cycle": cycle}
		if fetchErr == nil {
			updates["primary_denials"], updates["primary_probe_after"] = 0, nil
		} else if result.Access.ErrorCategory == feed.ErrorCategoryAccessDenied {
			updates["primary_denials"] = row.PrimaryDenials + 1
			if row.PrimaryDenials >= 1 {
				// 复查错峰升级（#756 §03）：连续拒绝后按 24 小时 → 72 小时 →
				// 7 天封顶安排复查，独立于定时抓取；分针按节目 ID 错峰。
				updates["primary_probe_after"] = nextPrimaryProbe(id, row.PrimaryDenials+1)
			}
		} else {
			return nil
		}
		return tx.Model(&row).Updates(updates).Error
	})
	if err != nil {
		logger.Warnf("record primary observation for podcast %d: %v", id, err)
	}
}

// 回切需核对节目和最近三集的身份，禁止仅凭同名或空基线回切。
func (s *Service) verifyPrimaryRecovery(podcast *models.Podcast, result *feed.FetchResult) bool {
	if result == nil || result.Feed == nil || len(result.Feed.Items) == 0 || !equalIdentityText(podcast.Title, result.Feed.Title) {
		return false
	}
	var local []models.Episode
	if err := s.db.Where("podcast_id=? AND collection_only=0", podcast.ID).Order("julianday(published_date) DESC,id DESC").Limit(3).Find(&local).Error; err != nil || len(local) == 0 {
		return false
	}
	seen := map[string]bool{}
	matched := map[uint]bool{}
	for _, item := range result.Feed.Items {
		if item == nil || item.GUID == "" || seen[item.GUID] || item.PublishedParsed == nil {
			return false
		}
		seen[item.GUID] = true
		for _, ep := range local {
			if ep.GUID != item.GUID && (ep.Link == "" || ep.Link != item.Link) {
				continue
			}
			if matched[ep.ID] || !ep.PublishedDate.Equal(*item.PublishedParsed) {
				return false
			}
			matched[ep.ID] = true
		}
	}
	return len(matched) == len(local)
}

// 到期复查复用同一抓取器和来源限流。短租约随库持久化，退出后可重领。
func (s *Service) runPrimaryProbes(ctx context.Context, fetch func(context.Context, string) (*feed.FetchResult, error)) {
	db := s.db.WithContext(ctx)
	now := time.Now().UTC()
	var due []models.PodcastFeedReview
	if err := db.Table("podcast_feed_reviews AS r").Select("r.*").Joins("JOIN podcasts p ON p.id=r.podcast_id AND p.deleted_at IS NULL AND p.is_subscribed").Where("r.primary_denials>=2 AND r.primary_probe_after<=?", now).Order("r.primary_probe_after,r.podcast_id").Limit(2).Find(&due).Error; err != nil {
		logger.Warnf("load primary probes: %v", err)
		return
	}
	for _, row := range due {
		if !s.TryAcquirePodcastEpisodeSync(row.PodcastID) {
			continue
		}
		s.probePrimary(ctx, db, row, fetch)
	}
}

func (s *Service) probePrimary(ctx context.Context, db *gorm.DB, row models.PodcastFeedReview, fetch func(context.Context, string) (*feed.FetchResult, error)) {
	defer s.ReleasePodcastEpisodeSync(row.PodcastID)
	var podcast models.Podcast
	if db.Where("is_subscribed = ?", true).First(&podcast, row.PodcastID).Error != nil {
		return
	}
	lease := time.Now().UTC().Add(2 * time.Minute)
	claim := db.Model(&models.PodcastFeedReview{}).Where("podcast_id=? AND primary_probe_after=? AND primary_denials=?", row.PodcastID, row.PrimaryProbeAfter, row.PrimaryDenials).Update("primary_probe_after", lease)
	if claim.Error != nil || claim.RowsAffected != 1 {
		return
	}
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	res, err := fetch(probe, podcast.FeedURL)
	cancel()
	if ctx.Err() != nil {
		return
	}
	count := row.PrimaryDenials
	updates := map[string]any{}
	if err == nil && s.verifyPrimaryRecovery(&podcast, res) {
		updates["primary_probe_after"] = nil
		updates["primary_denials"] = 0
	} else {
		if err != nil && res != nil && res.Access.ErrorCategory == feed.ErrorCategoryAccessDenied && row.PrimaryCycle != time.Now().Unix()/60 {
			updates["primary_cycle"] = time.Now().Unix() / 60
			count++
		}
		next := nextPrimaryProbe(row.PodcastID, count)
		if res != nil {
			if delay, ok := feed.ParseRetryAfter(res.Access.RetryAfter, time.Now()); ok && time.Now().Add(delay).After(next) {
				next = time.Now().UTC().Add(delay)
			}
		}
		updates["primary_probe_after"] = next
		updates["primary_denials"] = count
	}
	current := db.Model(&models.Podcast{}).Select("1").Where("id=? AND is_subscribed AND feed_url=? AND updated_at=?", podcast.ID, podcast.FeedURL, podcast.UpdatedAt)
	if err := db.Model(&models.PodcastFeedReview{}).Where("podcast_id=? AND primary_probe_after=? AND EXISTS (?)", row.PodcastID, lease, current).Updates(updates).Error; err != nil {
		logger.Warnf("save primary probe %d: %v", row.PodcastID, err)
	}
}

func nextPrimaryProbe(id uint, denials int) time.Time {
	delay := primaryRecheckDelay(denials)
	jitter := time.Duration(id%60) * time.Minute
	if delay >= 7*24*time.Hour {
		jitter = -jitter
	}
	return time.Now().UTC().Add(delay + jitter)
}

// observePrimaryRecoveryRejected 记录恢复核对未通过：不恢复优先级，
// 按升级节奏继续复查。
func (s *Service) observePrimaryRecoveryRejected(ctx context.Context, id uint) {
	cycle := scheduledFeedCycle(ctx)
	if !s.feedReviewsEnabled || cycle == 0 {
		return
	}
	s.ensureFeedReview(id)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var row models.PodcastFeedReview
		if err := tx.First(&row, id).Error; err != nil {
			return err
		}
		if cycle <= row.PrimaryCycle {
			return nil
		}
		recheck := nextPrimaryProbe(id, row.PrimaryDenials)
		return tx.Model(&row).Updates(map[string]any{
			"primary_cycle":       cycle,
			"primary_probe_after": recheck,
		}).Error
	})
	if err != nil {
		logger.Warnf("record primary recovery rejection for podcast %d: %v", id, err)
	}
}
