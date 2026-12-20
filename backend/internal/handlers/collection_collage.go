package handlers

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/collection"
	"magicpodcast/internal/logger"

	"github.com/gin-gonic/gin"
)

const (
	collageMaxBatch     = 24
	collageMaxQueued    = 128
	collageMaxWorkers   = 2
	collageSourceBudget = 4 * time.Second
	collageRetryDelay   = 10 * time.Second
	collageMaxMetadata  = 1024
)

type collectionCollageView struct {
	ExpectedVersion string   `json:"expected_version"`
	State           string   `json:"state"`
	URL             string   `json:"url,omitempty"`
	Colors          []string `json:"colors,omitempty"`
	CellCount       int      `json:"cell_count,omitempty"`
}

type collageArtifact struct {
	SourceVersion string
	ImageVersion  string
	Complete      bool
	Colors        []string
}

type collageRetry struct {
	version string
	after   time.Time
}

// CollectionCollages stores one derived artifact per collection, outside the
// database. Requests return stored metadata and enqueue bounded background work.
type CollectionCollages struct {
	service *collection.Service
	images  *ImageHandler
	dir     string

	mu       sync.Mutex
	pending  []uint
	active   map[uint]bool
	retrying map[uint]collageRetry
}

func NewCollectionCollages(service *collection.Service, images *ImageHandler, dir string) *CollectionCollages {
	return &CollectionCollages{
		service: service, images: images, dir: dir,
		active: make(map[uint]bool), retrying: make(map[uint]collageRetry),
	}
}

func collageSourceVersion(sources []string) string {
	raw, _ := json.Marshal(sources)
	// The recipe version invalidates saved files when the geometry changes.
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("collage-jpeg-palette-v2:"), raw...)))
}

func (h *CollectionCollages) path(id uint) string {
	return filepath.Join(h.dir, strconv.FormatUint(uint64(id), 10)+".cover")
}

// The header and raster share one atomic file. Summary reads only the header.
func openCollage(path string) (*os.File, *bufio.Reader, collageArtifact, error) {
	var artifact collageArtifact
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, artifact, err
	}
	reader := bufio.NewReaderSize(file, collageMaxMetadata)
	header, err := reader.ReadSlice('\n')
	if err == nil {
		err = json.Unmarshal(header, &artifact)
	}
	if err != nil {
		file.Close()
		return nil, nil, artifact, err
	}
	return file, reader, artifact, nil
}

func (h *CollectionCollages) state(id uint, sources []string, priority bool) collectionCollageView {
	if len(sources) == 0 {
		return collectionCollageView{State: "empty"}
	}
	version := collageSourceVersion(sources)
	view := collectionCollageView{ExpectedVersion: version, State: "pending", CellCount: len(sources)}
	if file, _, artifact, err := openCollage(h.path(id)); err == nil {
		file.Close()
		view.Colors = artifact.Colors
		if len(artifact.Colors) > 0 {
			view.CellCount = len(artifact.Colors)
		}
		view.URL = fmt.Sprintf("/api/v1/collections/cover-image/%d/%s.jpg", id, artifact.ImageVersion)
		if artifact.SourceVersion == version && artifact.Complete {
			view.State = "ready"
			return view
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if retry := h.retrying[id]; retry.version == version && time.Now().Before(retry.after) {
		return view
	}
	if !h.active[id] {
		h.scheduleLocked(id, priority)
	}
	return view
}

// scheduleLocked promotes visible work ahead of the background batch. Keep the
// queue bounded and allow visible work to displace its least urgent entry.
func (h *CollectionCollages) scheduleLocked(id uint, priority bool) {
	if index := slices.Index(h.pending, id); index >= 0 {
		if !priority {
			return
		}
		h.pending = slices.Delete(h.pending, index, index+1)
	}
	if len(h.pending) >= collageMaxQueued {
		if !priority {
			return
		}
		h.pending = h.pending[:len(h.pending)-1]
	}
	if priority {
		h.pending = slices.Insert(h.pending, 0, id)
	} else {
		h.pending = append(h.pending, id)
	}
	h.startLocked()
}

func (h *CollectionCollages) startLocked() {
	for len(h.active) < collageMaxWorkers {
		index := slices.IndexFunc(h.pending, func(id uint) bool { return !h.active[id] })
		if index < 0 {
			return
		}
		id := h.pending[index]
		h.pending = slices.Delete(h.pending, index, index+1)
		h.active[id] = true
		go h.prepare(id)
	}
}

// Schedule is called only after a successful import or refresh commit.
func (h *CollectionCollages) Schedule(id uint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.retrying, id)
	h.scheduleLocked(id, true)
}

func (h *CollectionCollages) forget(id uint) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pending = slices.DeleteFunc(h.pending, func(queued uint) bool { return queued == id })
	delete(h.retrying, id)
	if err := os.Remove(h.path(id)); err != nil && !os.IsNotExist(err) {
		logger.Warnf("remove collection collage %d: %v", id, err)
	}
}

func (h *CollectionCollages) prepare(id uint) {
	defer func() {
		h.mu.Lock()
		delete(h.active, id)
		h.startLocked()
		h.mu.Unlock()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 4*collageSourceBudget+time.Second)
	defer cancel()

	current, err := h.service.CoverSources(ctx, []uint{id})
	sources := current[id]
	if err != nil || len(sources) == 0 {
		return
	}
	version := collageSourceVersion(sources)
	if file, _, existing, err := openCollage(h.path(id)); err == nil {
		file.Close()
		if existing.SourceVersion == version && existing.Complete {
			return
		}
	}
	data, colors, complete := h.images.renderCollectionCollage(ctx, sources)

	// Serialize publication with post-delete invalidation. Re-read the
	// committed selection after network work, before replacing an artifact.
	h.mu.Lock()
	defer h.mu.Unlock()
	verifyCtx, stopVerify := context.WithTimeout(context.Background(), time.Second)
	defer stopVerify()
	current, err = h.service.CoverSources(verifyCtx, []uint{id})
	if err != nil || len(current[id]) == 0 || collageSourceVersion(current[id]) != version {
		return
	}
	if !complete {
		for key, retry := range h.retrying {
			if time.Now().After(retry.after) {
				delete(h.retrying, key)
			}
		}
		h.retrying[id] = collageRetry{version: version, after: time.Now().Add(collageRetryDelay)}
		if file, _, existing, err := openCollage(h.path(id)); err == nil {
			file.Close()
			if existing.Complete {
				return
			}
		}
	}
	if len(data) > 0 {
		if err := h.save(id, version, data, colors, complete); err != nil {
			logger.Warnf("save collection collage %d: %v", id, err)
			h.retrying[id] = collageRetry{version: version, after: time.Now().Add(collageRetryDelay)}
		}
	}
}

func (h *CollectionCollages) save(id uint, sourceVersion string, data []byte, colors []string, complete bool) error {
	if err := os.MkdirAll(h.dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(h.dir, ".collage-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	artifact := collageArtifact{
		SourceVersion: sourceVersion,
		ImageVersion:  fmt.Sprintf("%x", sha256.Sum256(data)),
		Complete:      complete,
		Colors:        colors,
	}
	if err := json.NewEncoder(file).Encode(artifact); err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), h.path(id))
}

func (h *CollectionCollages) Status(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	parts := strings.Split(c.Query("ids"), ",")
	if len(parts) > collageMaxBatch {
		badRequest(c, "INVALID_IDS", "一次最多读取 24 份清单封面")
		return
	}
	ids := make([]uint, 0, len(parts))
	for _, part := range parts {
		id, err := strconv.ParseUint(part, 10, strconv.IntSize)
		if err != nil || id == 0 {
			badRequest(c, "INVALID_IDS", "清单 ID 必须是正整数")
			return
		}
		ids = append(ids, uint(id))
	}
	current, err := h.service.CoverSources(c.Request.Context(), ids)
	if err != nil {
		internalError(c, "DATABASE_ERROR", "读取清单封面失败")
		return
	}
	views := make(map[uint]collectionCollageView, len(current))
	// Preserve viewport order when promoting the batch to the queue head.
	for _, id := range slices.Backward(ids) {
		if sources, ok := current[id]; ok {
			views[id] = h.state(id, sources, true)
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": views})
}

func (h *CollectionCollages) Image(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := strconv.ParseUint(c.Param("id"), 10, strconv.IntSize)
	if err != nil || id == 0 || c.Request.URL.RawQuery != "" {
		c.Status(http.StatusNotFound)
		return
	}
	file, reader, artifact, err := openCollage(h.path(uint(id)))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	defer file.Close()
	if c.Param("file") != artifact.ImageVersion+".jpg" {
		c.Status(http.StatusNotFound)
		return
	}
	// Deletion removes the artifact under the publication lock.
	data, err := io.ReadAll(io.LimitReader(reader, 128*1024))
	if err != nil || len(data) == 0 {
		c.Status(http.StatusNotFound)
		return
	}
	if artifact.Complete {
		c.Header("Cache-Control", "private, max-age=86400, immutable")
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "image/jpeg", data)
}
