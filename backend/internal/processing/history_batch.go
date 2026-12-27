package processing

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"

	"magicpodcast/internal/models"
)

type historyStatus string

const (
	historyPending historyStatus = "pending"
	historyRunning historyStatus = "running"
	historySkipped historyStatus = "skipped"
	historyDone    historyStatus = "done"
	historyFailed  historyStatus = "failed"
)

type HistorySelection struct {
	Version string `json:"version"`
	ID      uint   `json:"id"`
	AssetID uint   `json:"assetId"`
}

type HistoryBatchItem struct {
	CompressionItem
	Status historyStatus `json:"status"`
}

type HistoryReport struct {
	Items    []HistoryBatchItem `json:"items"`
	Running  bool               `json:"running"`
	Stopping bool               `json:"stopping,omitempty"`
	Message  string             `json:"message,omitempty"`
}

// Both administration listeners share one batch. Only the latest report
// persists. It is never consumed as a queue after a restart.
type historyBatch struct {
	mu          sync.Mutex
	report      HistoryReport
	allowSecond func(string) bool
}

var (
	ErrHistoryBusy      = errors.New("已有批次正在处理")
	ErrHistorySelection = errors.New("请选择不同的单集和对应音频")
	errHistoryStorage   = errors.New("批次记录不可用，请检查本机存储")
)

const historyReportFile = ".audio-history.json"

func (b *historyBatch) snapshot() HistoryReport {
	out := b.report
	out.Items = slices.Clone(out.Items)
	return out
}

func saveHistoryReport(root string, report HistoryReport) error {
	f, err := os.CreateTemp(root, ".audio-history-*.tmp")
	if err != nil {
		return errHistoryStorage
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(report)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || os.Rename(f.Name(), filepath.Join(root, historyReportFile)) != nil {
		return errHistoryStorage
	}
	return nil
}

// Only count an interrupted replacement when the registered compressed file
// is intact and its specific original has actually disappeared.
func (s *Service) reconcileHistoryItem(store *DiskAudioStore, item *HistoryBatchItem) {
	item.Status = historyFailed
	item.Failure = "上次处理被中断，请重新预览"
	item.Saved = 0
	var a models.EpisodeAudioAsset
	if s.db.Where("id = ? AND status = ?", item.AssetID, models.EpisodeAudioAssetStatusReady).First(&a).Error != nil {
		return
	}
	digest, relative, ok := monoOrigin(a)
	expected := digest
	if item.Cleanup {
		expected = a.SHA256
	}
	if !ok || item.Version != recordingVersion(item.ID, expected) || item.Bytes <= a.SizeBytes {
		return
	}
	var matches int64
	if s.db.Model(&models.EpisodeArtifactSet{}).Where("id = ? AND episode_id = ? AND audio_sha256 IN ?", item.ID, a.EpisodeID, []string{digest, a.SHA256}).Count(&matches).Error != nil || matches != 1 {
		return
	}
	if _, err := store.resolveReadyAsset(a); err != nil {
		return
	}
	path, err := store.managedPath(relative)
	if err != nil {
		return
	}
	if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		item.Status, item.Failure, item.Saved = historyDone, "", item.Bytes-a.SizeBytes
	}
}

func (s *Service) HistoryBatch() (HistoryReport, error) {
	b := &s.history
	b.mu.Lock()
	defer b.mu.Unlock()
	return s.historyReportLocked()
}

func (s *Service) StopHistoryBatch() (HistoryReport, error) {
	b := &s.history
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.report.Running {
		b.report.Stopping = true
	}
	return s.historyReportLocked()
}

func (s *Service) historyReportLocked() (HistoryReport, error) {
	b := &s.history
	if b.report.Items == nil {
		store, ok := s.audioPreparer.(*DiskAudioStore)
		if !ok {
			return HistoryReport{}, errHistoryStorage
		}
		path := filepath.Join(store.root, historyReportFile)
		report := HistoryReport{Items: []HistoryBatchItem{}}
		file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err == nil {
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !singleAudioFile(info) || info.Mode().Perm() != 0600 || json.NewDecoder(file).Decode(&report) != nil || report.Items == nil {
				return HistoryReport{}, errHistoryStorage
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return HistoryReport{}, errHistoryStorage
		}
		if report.Running {
			report.Running, report.Stopping = false, false
			report.Message = "上次批次被中断，未处理项需重新确认"
			for i := range report.Items {
				if report.Items[i].Status == historyRunning {
					s.reconcileHistoryItem(store, &report.Items[i])
				}
			}
		}
		b.report = report
	}
	return b.snapshot(), nil
}

func (s *Service) StartHistoryBatch(ctx context.Context, selection []HistorySelection) (HistoryReport, error) {
	store, ok := s.audioPreparer.(*DiskAudioStore)
	if !ok {
		return HistoryReport{}, errHistoryStorage
	}
	if len(selection) == 0 {
		return HistoryReport{}, ErrHistorySelection
	}
	ids, assets := map[uint]bool{}, map[uint]bool{}
	for _, sel := range selection {
		if len(sel.Version) != 32 || sel.ID == 0 || sel.AssetID == 0 || ids[sel.ID] || assets[sel.AssetID] {
			return HistoryReport{}, ErrHistorySelection
		}
		ids[sel.ID], assets[sel.AssetID] = true, true
	}
	candidates, err := s.PlaybackCandidates(ctx)
	if err != nil {
		return HistoryReport{}, errHistoryStorage
	}
	titles := make(map[uint]string, len(selection))
	for _, candidate := range candidates {
		if ids[candidate.ID] {
			titles[candidate.ID] = candidate.Title
		}
	}
	report := HistoryReport{Running: true, Items: make([]HistoryBatchItem, len(selection))}
	for i, sel := range selection {
		report.Items[i] = HistoryBatchItem{CompressionItem: CompressionItem{ID: sel.ID, AssetID: sel.AssetID, Version: sel.Version, Title: titles[sel.ID]}, Status: historyPending}
	}
	b := &s.history
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.report.Running {
		return HistoryReport{}, ErrHistoryBusy
	}
	lock, err := os.Open(store.root)
	if err != nil {
		return HistoryReport{}, errHistoryStorage
	}
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		lock.Close()
		return HistoryReport{}, ErrHistoryBusy
	}
	if err := saveHistoryReport(store.root, report); err != nil {
		lock.Close()
		return HistoryReport{}, err
	}
	b.report = report
	go s.runHistoryBatch(lock)
	return b.snapshot(), nil
}

const historyParallelThreshold = 2 << 30

func historyParallelFits(root string) bool {
	var stat syscall.Statfs_t
	return syscall.Statfs(root, &stat) == nil && uint64(stat.Bavail)*uint64(stat.Bsize) >= historyParallelThreshold
}

func (s *Service) runHistoryBatch(lock *os.File) {
	b := &s.history
	report := &b.report
	root := lock.Name()
	fits := b.allowSecond
	if fits == nil {
		fits = historyParallelFits
	}
	// Only the scheduler admits work. A completion may arrive during preview,
	// so check for a stop or space failure again before committing the next item.
	available := sync.NewCond(&b.mu)
	active := 0
	b.mu.Lock()
	defer b.mu.Unlock()
	defer lock.Close()
	for i := range report.Items {
		for !report.Stopping && (active == 2 || (active == 1 && !fits(root))) {
			available.Wait()
		}
		if report.Stopping {
			break
		}
		item := &report.Items[i]
		selection := item.Selection()
		b.mu.Unlock()
		preview, asset := s.compressionInput(context.Background(), selection.ID)
		b.mu.Lock()
		for !report.Stopping && active == 1 && !fits(root) {
			available.Wait()
		}
		if report.Stopping {
			break
		}
		item.Bytes, item.Cleanup = preview.Bytes, preview.Cleanup
		item.Status = historyRunning
		if err := saveHistoryReport(root, *report); err != nil {
			item.Status = historyPending
			report.Stopping = true
			report.Message = err.Error()
			break
		}
		active++
		go func() {
			result := s.applyHistory(context.Background(), selection, preview, asset)
			b.mu.Lock()
			if report.record(i, result) {
				report.Stopping = true
			}
			// Persist out-of-order completions even while a longer episode is active.
			if err := saveHistoryReport(root, *report); err != nil {
				report.Stopping = true
				report.Message = err.Error()
			}
			active--
			available.Signal()
			b.mu.Unlock()
		}()
	}
	for active > 0 {
		available.Wait()
	}
	if report.Stopping && report.Message == "" {
		for _, item := range report.Items {
			if item.Status == historyPending {
				report.Message = "已停止，未处理项需重新确认"
				break
			}
		}
	}
	report.Running, report.Stopping = false, false
	if err := saveHistoryReport(root, *report); err != nil {
		report.Message = err.Error()
	}
}

// record returns true if the worker must leave all later selections pending.
func (report *HistoryReport) record(index int, result CompressionItem) bool {
	item := &report.Items[index]
	// Retain the confirmed pair even if a newer download now exists.
	result.AssetID, result.Title = item.AssetID, item.Title
	item.CompressionItem = result
	switch {
	case result.Failure != "":
		item.Status = historyFailed
	case result.Reason != "":
		item.Status = historySkipped
	default:
		item.Status = historyDone
	}
	if result.outOfSpace {
		report.Message = "临时空间不足，已暂停后续处理"
		return true
	}
	return false
}
