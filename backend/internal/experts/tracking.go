package experts

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"

	"strconv"
	"time"

	"gorm.io/gorm"

	"magicpodcast/internal/airouting"
	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
)

const trackWaiting = "waiting"

// The counter intentionally rounds up: re-edited records retain their earlier
// attempts. Each job covers one episode; the subscription router additionally
// enforces per-request limits, including retries and multi-part extraction.
func (s *Service) trackingAllowance(ctx Ctx) (int, error) {
	balance, err := s.trackingBalance(ctx)
	return max(0, balance), err
}

// 三类任务先在同一事务内记账，余额为负则回滚。事务提交后才允许发起调用。
var errTrackingLimit = errors.New("专家核验额度已用完")

func (s *Service) checkTrackingReservation(ctx Ctx, tx *gorm.DB) error {
	scoped := *s
	scoped.db = tx
	balance, err := scoped.trackingBalance(ctx)
	if err != nil {
		return err
	}
	if balance < 0 {
		return errTrackingLimit
	}
	return nil
}

func (s *Service) trackingBalance(ctx Ctx) (int, error) {
	limit := 3
	if raw, ok := os.LookupEnv("MAGIC_EXPERT_TRACKING_LIMIT"); ok {
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			return -1, nil
		}
		limit = n
	}
	since := s.now().Add(-24 * time.Hour)
	var used int
	err := s.db.WithContext(ctx).Raw(`SELECT
		(SELECT coalesce(sum(requests),0) FROM expert_tracking WHERE updated_at>=?) +
		(SELECT coalesce(sum(attempts),0) FROM expert_extractions WHERE updated_at>=?) +
		(SELECT count(*) FROM expert_seed_checks WHERE started_at>=?)`, since, since, since).Scan(&used).Error
	return limit - used, err
}

// RunTracking is a single low-priority worker. Polling the current publication
// also catches imports and missed notifications after restart. Never call it
// from the transcription transaction or hold a connection across model work.
func (s *Service) RunTracking(ctx context.Context) {
	ctx = airouting.SubscriptionOnly(ctx)
	for ctx.Err() == nil {
		if err := s.trackBatch(ctx); err != nil && ctx.Err() == nil {
			log.Printf("expert tracking: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(30 * time.Second):
		}
	}
}

func (s *Service) trackBatch(ctx Ctx) error {
	p, ok := s.people.(*trackedPeople)
	if !ok {
		return errors.New("expert tracking needs a scoped people source")
	}
	db := s.db.WithContext(ctx)
	var ids []uint
	if err := db.Model(&models.Expert{}).Where("status=?", models.ExpertStatusActive).Order("id").Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return err
	}
	episodes, err := trackingEpisodes(db, 0)
	if err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		profile, err := p.profile(ctx, id)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		// Give a new seed its first Wiki before spending the last slot on history.
		allowance, err := s.trackingAllowance(ctx)
		if err != nil {
			return err
		}
		if s.extractor != nil && allowance > 0 {
			if err := s.extractNext(ctx, id); err != nil {
				failures = append(failures, err)
			}
		}
		if err := s.scanTracking(ctx, p, profile, episodes); err != nil {
			failures = append(failures, err)
		}

	}
	return errors.Join(failures...)
}

func (s *Service) scanTracking(ctx Ctx, p *trackedPeople, profile trackingProfile, episodes []trackingEpisode) error {
	db := s.db.WithContext(ctx)
	var saved []models.ExpertTracking
	if err := db.Where("expert_id=?", profile.ExpertID).Find(&saved).Error; err != nil {
		return err
	}
	rows := map[uint]models.ExpertTracking{}
	for _, row := range saved {
		rows[row.EpisodeID] = row
	}
	var links []models.ExpertAppearance
	if err := db.Where("expert_id=?", profile.ExpertID).Find(&links).Error; err != nil {
		return err
	}
	blocked := trackingBlocks(links, rows)
	hash := trackingDigest(profile)
	remaining := 8
	allowance, err := s.trackingAllowance(ctx)
	if err != nil {
		return err
	}
	for _, ep := range episodes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		row := rows[ep.ID]
		if blocked[ep.ID] || row.Status == trackRejected || awaitingManualDecision(row) {
			continue
		}
		snapshot := trackingDigest(ep)
		if row.Snapshot == snapshot && row.Profile == hash && row.Status != "" && !(row.Status == trackWaiting && allowance > 0) {
			// An interrupted call has unknown cost. Recover the queue without
			// silently issuing the same billed request twice.
			if row.Status == trackRunning && s.now().Sub(row.UpdatedAt) > 5*time.Minute {
				return s.saveTracking(ctx, &row, trackFailed, trackingDecision{Reason: "上次核验未完成，可手动重试。"}, false)
			}
			continue
		}
		if remaining == 0 {
			break
		}
		remaining--
		row.ExpertID, row.EpisodeID, row.Profile, row.Snapshot = profile.ExpertID, ep.ID, hash, snapshot
		if err := s.checkTracking(ctx, p, profile, ep, &row); err != nil {
			return err
		}
		if row.Requests > rows[ep.ID].Requests {
			break
		}
	}
	return nil
}

func (s *Service) checkTracking(ctx Ctx, p *trackedPeople, profile trackingProfile, ep trackingEpisode, row *models.ExpertTracking) error {
	failed := func(reason string) error {
		return s.saveTracking(ctx, row, trackFailed, trackingDecision{Reason: reason, Version: ep.version()}, false)
	}
	view, err := p.base.ListEpisodePeople(ctx, ep.ID)
	if err != nil {
		return failed("人物记录暂不可用。")
	}
	if view.SourceVersion != ep.version() {
		return ErrSourcesChanged
	}
	status, d := decideTracking(profile, view, nil)
	if status != trackScanned || len(profile.Seeds) == 0 {
		return s.saveTracking(ctx, row, status, d, false)
	}
	var matches []pi.ReviewMatch
	if view.Draft != nil && !view.Draft.Outdated && view.Draft.SourceVersion == view.SourceVersion {
		matches = view.Draft.Matches
		if len(view.Attributions) == 0 {
			if _, err := p.sources(ctx, &view); err != nil {
				return failed("无法核对逐字稿。")
			}
		}
	} else if reader, ok := p.base.(trackingReader); ok {
		src, err := p.sources(ctx, &view)
		if err != nil {
			return failed("逐字稿暂时无法读取。")
		}
		if profile.relevant(ep, view.Attributions) {
			reserved := *row
			reserved.Requests++
			start := trackingDecision{Version: view.SourceVersion}
			err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if err := s.writeTracking(tx, &reserved, trackRunning, start, false); err != nil {
					return err
				}
				return s.checkTrackingReservation(ctx, tx)
			})
			if errors.Is(err, errTrackingLimit) {
				return s.saveTracking(ctx, row, trackWaiting, start, false)
			}
			if err != nil {
				return err
			}
			*row = reserved
			matches, err = reader.TrackingSuggest(airouting.SubscriptionOnly(ctx), src)
			if err != nil {
				return failed("订阅识别未完成，检查额度及可用性后重试。")
			}
		}
	}
	status, d = decideTracking(profile, view, matches)
	if row.Status == trackDeferred && status == trackVerified {
		status = trackDeferred
	}
	return s.saveTracking(ctx, row, status, d, false)
}

func trackingAccepted(status string) bool { return status == trackConfirmed || status == trackVerified }

// saveTracking fences background calls and review buttons by row revision,
// source fingerprint and current expert state. Verify and link atomically.
func (s *Service) saveTracking(ctx Ctx, row *models.ExpertTracking, status string, d trackingDecision, manual bool) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.writeTracking(tx, row, status, d, manual)
	})
}

func (s *Service) writeTracking(tx *gorm.DB, row *models.ExpertTracking, status string, d trackingDecision, manual bool) error {
	var expert models.Expert
	if err := tx.First(&expert, row.ExpertID).Error; err != nil {
		return err
	}
	if !manual && expert.Status != models.ExpertStatusActive {
		return ErrSourcesChanged
	}
	if _, err := currentTrackingEpisode(tx, row.EpisodeID, row.Snapshot); err != nil {
		return err
	}
	if row.AppearanceID != 0 {
		r := tx.Model(&models.ExpertAppearance{}).
			Where("id=? AND expert_id=? AND status='active' AND added_via='tracking'", row.AppearanceID, row.ExpertID).
			Updates(map[string]any{"status": models.ExpertAppearanceWithdrawn, "withdrawn_reason": "tracking:invalidated"})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return ErrSourcesChanged
		}
		row.AppearanceID = 0
	}
	if trackingAccepted(status) {
		// A same-speaker proposal in another expert must not claim the
		// same words. Review resolves collisions at the episode level.
		var holders []models.ExpertAppearance
		if err := tx.Where("episode_id=? AND status='active'", row.EpisodeID).Find(&holders).Error; err != nil {
			return err
		}
		for _, holder := range holders {
			collision := holder.PersonID == d.PersonID || holder.ExpertID == row.ExpertID
			if !collision && holder.AddedVia == "tracking" && d.Speaker != "" {
				var other models.ExpertTracking
				if err := tx.Where("appearance_id=?", holder.ID).Find(&other).Error; err != nil {
					return err
				}
				collision = decisionOf(other).Speaker == d.Speaker
			}
			if collision {
				if manual {
					return fmt.Errorf("%w: 本集发言已关联其他档案，请先核对。", ErrExpertConflict)
				}
				status, d = conflictDecision(d, "本集已有出场关联，请先核对所属档案。")
				break
			}
		}
	}
	if trackingAccepted(status) {
		basis := models.ExpertBasisUserConfirmed
		if status == trackVerified {
			basis = models.ExpertBasisSystemVerified
		}
		a := models.ExpertAppearance{ExpertID: row.ExpertID, EpisodeID: row.EpisodeID, PersonID: d.PersonID,
			SourceVersion: d.Version, Status: models.ExpertAppearanceActive, Basis: basis, AddedVia: "tracking"}
		if err := tx.Create(&a).Error; err != nil {
			return err
		}
		row.AppearanceID = a.ID
	}
	old := row.Revision
	row.Status, row.Decision, row.Revision, row.UpdatedAt = status, d.encode(), old+1, s.now()
	if row.ID == 0 {
		return tx.Create(row).Error
	}
	r := tx.Model(&models.ExpertTracking{}).Where("id=? AND revision=?", row.ID, old).Select("*").Updates(row)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrSourcesChanged
	}
	return nil
}

// At most one extraction per expert per pass. Failed or interrupted model calls
// wait for explicit retry via the existing timeline controls.
func (s *Service) extractNext(ctx Ctx, id uint) error {
	links, err := s.activeAppearances(id)
	if err != nil {
		return err
	}
	for _, link := range links {
		version := s.currentSourceVersion(ctx, link.EpisodeID)
		var ledger models.ExpertExtraction
		if err := s.db.WithContext(ctx).Where("expert_id=? AND episode_id=? AND person_id=? AND source_version=?", id, link.EpisodeID, link.PersonID, version).Find(&ledger).Error; err != nil {
			return err
		}
		if ledger.ID != 0 && ledger.Status != models.ExpertExtractionStale && ledger.Status != models.ExpertExtractionPending {
			continue
		}
		facts, err := s.people.ReliableSpeech(ctx, link.EpisodeID, link.PersonID)
		if err != nil || len(facts) == 0 {
			continue
		}
		var active int64
		if err := s.db.WithContext(ctx).Model(&models.Expert{}).Where("id=? AND status='active'", id).Count(&active).Error; err != nil || active == 0 {
			return err
		}
		if err := s.runExtraction(airouting.SubscriptionOnly(ctx), id, &link, true); err != nil {
			if errors.Is(err, errTrackingLimit) {
				return nil
			}
			return fmt.Errorf("expert %d episode %d: wiki extraction failed; see timeline", id, link.EpisodeID)
		}
		return nil
	}
	return nil
}

// Decisions made only within one expert must not follow a move or become
// evidence for a second person. Fully applied local speech can be transferred.
// Recheck under the move transaction to fence a concurrent rescind or re-scan.
func ensureMovableTracking(db *gorm.DB, links []models.ExpertAppearance) error {
	for _, a := range links {
		if a.AddedVia != "tracking" {
			continue
		}
		var row models.ExpertTracking
		if err := db.Where("expert_id=? AND episode_id=? AND appearance_id=?", a.ExpertID, a.EpisodeID, a.ID).Find(&row).Error; err != nil {
			return err
		}
		d := decisionOf(row)
		if row.Status != trackConfirmed || !d.Existing || d.PersonID != a.PersonID {
			return fmt.Errorf("%w: 追踪结果仅对当前档案有效，请先在单集「人物与发言」确认，或移出这次出场", ErrExpertConflict)
		}
		if _, err := currentTrackingEpisode(db, a.EpisodeID, row.Snapshot); err != nil {
			return err
		}
	}
	return nil
}

// Keep the old decision dormant while a link is moved so undo can restore
// it. A moved or manually removed link must not get scanned back into scope.
func trackingBlocks(links []models.ExpertAppearance, rows map[uint]models.ExpertTracking) map[uint]bool {
	blocked, active := map[uint]bool{}, map[uint]bool{}
	activeEpisode := map[uint]bool{}
	for _, a := range links {
		if a.Status == models.ExpertAppearanceActive {
			active[a.ID] = true
			activeEpisode[a.EpisodeID] = true
			if a.AddedVia != "tracking" {
				blocked[a.EpisodeID] = true
			}
		} else if a.WithdrawnReason != "tracking:invalidated" {
			blocked[a.EpisodeID] = true
		}
	}
	// 显式重新暂留只开放人工待办，后台仍跳过这些单集。
	for _, r := range rows {
		if r.AppearanceID == 0 && decisionOf(r).Reopened && !activeEpisode[r.EpisodeID] {
			delete(blocked, r.EpisodeID)
		}
		if r.AppearanceID != 0 && !active[r.AppearanceID] {
			blocked[r.EpisodeID] = true
		}
	}
	return blocked
}
