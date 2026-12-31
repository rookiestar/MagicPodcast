package sync

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"magicpodcast/internal/episodesource"
	"maps"
	"slices"
	"strings"
	"time"

	"magicpodcast/internal/cache"
	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"
	ol "magicpodcast/internal/originallink"

	"gorm.io/gorm"
)

// One key per missing episode. pending survives restarts. wait becomes retry
// only on another sync of this show. gap is terminal and remains auditable.
const (
	linkPrefix  = "original-link:"
	linkPending = "pending"
	linkWait    = "wait"
	linkRetry   = "retry"
	linkGap     = "gap:"
)

type linkWorker struct {
	svc        *Service
	lookup     func(ol.Show) ol.Lookup
	ctx        context.Context
	cancel     context.CancelFunc
	wake, done chan struct{}
}

// StartOriginalLinkWorker runs once during online router assembly, before sync starts.
func (s *Service) StartOriginalLinkWorker() {
	if s.links != nil || s.db == nil || !s.db.Migrator().HasTable(&models.SyncConfig{}) {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	dir := ol.NewDirectory(s.feedFetcher)
	w := &linkWorker{svc: s, lookup: dir.Lookup, ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
	s.links = w
	go w.run()
	w.signal()
}

func linkKey(pid, id uint) string { return fmt.Sprintf("%s%d:%d", linkPrefix, pid, id) }

func (s *Service) createEpisodeWithLinkTask(p *models.Podcast, ep *models.Episode) error {
	var cfg EpisodeSyncConfig
	cfg.startObservation(s.db.NowFunc(), nil)
	return s.insertObservedEpisode(context.Background(), p, ep, cfg.observation, workflowProgress{})
}

func (s *Service) insertObservedEpisode(ctx context.Context, p *models.Podcast, ep *models.Episode, obs episodesource.Observation, progress workflowProgress) error {
	// Once the episode write starts, finish its observation and change log
	// together. The caller checks cancellation again before cursor advancement.
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := obs.Insert(tx, ep); err != nil {
			return err
		}
		if err := progress.record(tx, ep.PodcastID, true); err != nil {
			return err
		}
		if s.links == nil || !p.IsSubscribed || strings.TrimSpace(ep.Link) != "" || ep.CollectionOnly {
			return nil
		}
		job := models.SyncConfig{ConfigKey: linkKey(p.ID, ep.ID), ConfigValue: linkPending}
		if err := tx.Create(&job).Error; err != nil {
			logger.Infof("原节目补链登记失败 podcast=%d episode=%d: %v", p.ID, ep.ID, err)
		}
		return nil
	})
}

func (w *linkWorker) activate(pid uint) error {
	return w.svc.db.Model(&models.SyncConfig{}).Where("config_key LIKE ? AND config_value = ?", fmt.Sprintf("%s%d:%%", linkPrefix, pid), linkWait).UpdateColumn("config_value", linkRetry).Error
}

func (w *linkWorker) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *linkWorker) run() {
	defer close(w.done)
	for {
		select {
		case <-w.ctx.Done():
			return
		case <-w.wake:
			if err := w.drain(); err != nil && w.ctx.Err() == nil {
				logger.Infof("补链待续：%v", err)
			}
		}
	}
}

func (w *linkWorker) due() *gorm.DB {
	return w.svc.db.WithContext(w.ctx).Model(&models.SyncConfig{}).Where("config_value IN ?", []string{linkPending, linkRetry})
}

func (w *linkWorker) drain() error {
	var keys []string
	if err := w.due().Where("config_key LIKE ?", linkPrefix+"%").Pluck("config_key", &keys).Error; err != nil {
		return err
	}
	shows := map[uint]bool{}
	for _, key := range keys {
		var pid, id uint
		if _, err := fmt.Sscanf(key, linkPrefix+"%d:%d", &pid, &id); err == nil && linkKey(pid, id) == key {
			shows[pid] = true
		}
	}
	for _, pid := range slices.Sorted(maps.Keys(shows)) {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if err := w.process(pid); err != nil {
			logger.Infof("补链播客 %d 待续：%v", pid, err)
		}
	}
	return nil
}

// A wake from another show can arrive halfway through a sync. Re-read the
// complete batch under the sync slot, then release it before any HTTP calls.
func (w *linkWorker) readJobs(pid uint) (map[uint]models.SyncConfig, error) {
	release, err := w.svc.AcquirePodcastEpisodeSync(w.ctx, pid)
	if err != nil {
		return nil, err
	}
	defer release()
	var due []models.SyncConfig
	if err := w.due().Where("config_key LIKE ?", fmt.Sprintf("%s%d:%%", linkPrefix, pid)).Find(&due).Error; err != nil {
		return nil, err
	}
	jobs := map[uint]models.SyncConfig{}
	for _, j := range due {
		var show, id uint
		if _, err := fmt.Sscanf(j.ConfigKey, linkPrefix+"%d:%d", &show, &id); err == nil && linkKey(pid, id) == j.ConfigKey {
			jobs[id] = j
		}
	}
	return jobs, nil
}

func (w *linkWorker) process(pid uint) error {
	jobs, err := w.readJobs(pid)
	if err != nil || len(jobs) == 0 {
		return err
	}
	db, err := w.svc.db.DB()
	if err != nil {
		return err
	}
	ids := map[uint]bool{}
	for id := range jobs {
		ids[id] = true
	}
	b, err := ol.ReadBatch(db, pid, ids)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	show := ol.ShowFor(b.Feed)
	if err == nil && (show.Apple == "" || show.XYZ == "") {
		var podcast models.Podcast
		if e := w.svc.db.First(&podcast, pid).Error; e != nil {
			return e
		}
		if show.XYZ == "" {
			show.XYZ = w.svc.publicFallbackID(w.ctx, &podcast)
		}
		if show.Apple == "" && podcast.ITunesID != "" {
			// Only accept a new directory ID when the returned feed agrees.
			show.Apple = podcast.ITunesID
			show.RequireFeed = true
		}
	}
	decisions := b.Plan(w.ctx, w.lookup(show))
	if w.ctx.Err() != nil {
		return w.ctx.Err()
	}
	release, err := w.svc.AcquirePodcastEpisodeSync(w.ctx, pid)
	if err != nil {
		return err
	}
	defer release()
	failed := 0
	for _, r := range decisions {
		j := jobs[r.EpisodeID]
		delete(jobs, r.EpisodeID)
		if err := w.finish(db, j, r); err != nil {
			return err
		}
		if r.URL == "" {
			failed++
		}
	}
	for _, j := range jobs {
		if err := w.svc.db.Delete(&j).Error; err != nil {
			return err
		}
	}
	if len(decisions) > 0 {
		logger.Infof("原节目补链 podcast=%d 处理=%d 缺口=%d", pid, len(decisions), failed)
	}
	return nil
}

func (w *linkWorker) finish(db *sql.DB, j models.SyncConfig, r ol.Record) error {
	tx, err := db.BeginTx(w.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	state := ""
	if r.URL != "" {
		ok, err := ol.SetLink(tx, r, false)
		if err != nil {
			return err
		}
		if ok {
			// A resolved URL is metadata, not evidence of a new feed check.
			_, err = tx.ExecContext(w.ctx, `INSERT INTO episode_changes
                (episode_id,podcast_id,batch,source,changed_ms,fields,triggers,reason,rule_version,before_ms,after_ms)
                SELECT id,podcast_id,?,'original_link',?,'link','','metadata',1,discovery_recent_ms,discovery_recent_ms
                FROM episodes WHERE id=? AND podcast_id=?`, j.ConfigKey, time.Now().UnixMilli(), r.EpisodeID, r.PodcastID)
			if err != nil {
				return err
			}
		} else {
			state = linkGap + "写前身份或链接变化"
		}
	} else if j.ConfigValue == linkPending && r.Source != ol.SourceConflict && !r.Permanent {
		state = linkWait
	} else {
		state = linkGap + string(r.Source) + ":" + r.Reason
	}
	if state == "" {
		_, err = tx.Exec("DELETE FROM sync_configs WHERE id=? AND config_value=?", j.ID, j.ConfigValue)
	} else {
		_, err = tx.Exec("UPDATE sync_configs SET config_value=? WHERE id=? AND config_value=?", state, j.ID, j.ConfigValue)
	}
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if state == "" {
		cache.InvalidateEpisodeList(r.PodcastID)
	}
	return nil
}

func (s *Service) finishLinkBatch(p *models.Podcast) {
	if s.links == nil || !p.IsSubscribed {
		return
	}
	if err := s.links.activate(p.ID); err != nil {
		logger.Infof("补链重试登记失败 %d: %v", p.ID, err)
	}
	s.links.signal()
}
