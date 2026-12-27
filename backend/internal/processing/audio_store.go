package processing

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"magicpodcast/internal/logger"
	"magicpodcast/internal/models"

	"gorm.io/gorm"
)

const (
	MaxManagedAudioBytes int64 = 6 * 1024 * 1024 * 1024

	defaultAudioDownloadTimeout = 30 * time.Minute
	defaultAudioClaimTTL        = 35 * time.Minute
	defaultAudioMaxRedirects    = 5
)

const (
	AudioErrorAssetNotFound      = "audio_asset_not_found"
	AudioErrorClaimLimitInvalid  = "audio_claim_limit_invalid"
	AudioErrorNotReady           = "audio_not_ready"
	AudioErrorClaimLost          = "audio_claim_lost"
	AudioErrorSourceMissing      = "audio_source_missing"
	AudioErrorSourceInvalid      = "audio_source_invalid"
	AudioErrorSourceBlocked      = "audio_source_blocked"
	AudioErrorSourceChanged      = "audio_source_changed"
	AudioErrorSourceUnavailable  = "audio_source_unavailable"
	AudioErrorDurationInvalid    = "audio_duration_invalid"
	AudioErrorFormatUnsupported  = "audio_format_unsupported"
	AudioErrorContentTypeInvalid = "audio_content_type_invalid"
	AudioErrorRedirectBlocked    = "audio_redirect_blocked"
	AudioErrorHTTPStatus         = "audio_http_status"
	AudioErrorHTTPTemporary      = "audio_http_temporary"
	AudioErrorTooLarge           = "audio_too_large"
	AudioErrorEmpty              = "audio_empty"
	AudioErrorDownloadTimeout    = "audio_download_timeout"
	AudioErrorDownloadFailed     = "audio_download_failed"
	AudioErrorStorageFailed      = "audio_storage_failed"
	AudioErrorReadyFileInvalid   = "audio_ready_file_invalid"
	AudioErrorReadyFileMismatch  = "audio_ready_file_digest_mismatch"
	AudioErrorBadContentRepeated = "audio_bad_content_repeated"
	// AudioReusedExistingArtifactCode 预检查运行因内容一致复用既有成果而收尾。
	AudioReusedExistingArtifactCode = "audio_reused_existing_artifact"
)

// ReadyAudio is the process-local handoff to transcription and processing.
// Path is an absolute path verified to remain inside the managed audio root.
// It is deliberately absent from EpisodeAudioAsset's JSON representation.
type ReadyAudio struct {
	Path            string
	SHA256          string
	SizeBytes       int64
	DurationSeconds int
	MediaType       string
}

type AudioEnqueueResult struct {
	Asset       models.EpisodeAudioAsset
	ReusedReady bool
}

// AudioClaim proves ownership of one bounded preparation attempt.
// Token is secret process state and must not be logged or serialized.
type AudioClaim struct {
	AssetID   uint   `json:"-"`
	EpisodeID uint   `json:"-"`
	Token     string `json:"-"`
}

type AudioPreparer interface {
	Enqueue(context.Context, uint) (AudioEnqueueResult, error)
	ListClaimable(context.Context, int) ([]uint, error)
	Claim(context.Context, uint) (AudioClaim, bool, error)
	Prepare(context.Context, AudioClaim) (ReadyAudio, error)
	GetReady(context.Context, uint) (models.EpisodeAudioAsset, error)
	ResolveReadyAudio(context.Context, uint) (ReadyAudio, error)
	ResolveReadyAudioByDigest(context.Context, uint, string) (ReadyAudio, error)
}

// AudioStoreError carries a stable code and a source-safe message. The
// original URL, response URL, and managed path are never included.
type AudioStoreError struct {
	Code        string
	SafeMessage string
	Retryable   bool
	failedHost  string
	// RetryAfterSeconds 携带服务端 Retry-After 提示（429/503），0 表示无提示。
	RetryAfterSeconds int64
}

func (e *AudioStoreError) Error() string {
	if e == nil {
		return ""
	}
	return e.SafeMessage
}

func newAudioStoreError(code, message string, retryable bool) *AudioStoreError {
	return &AudioStoreError{Code: code, SafeMessage: message, Retryable: retryable}
}

func newAudioStoreErrorWithRetryAfter(code, message string, retryable bool, retryAfterSeconds int64) *AudioStoreError {
	return &AudioStoreError{Code: code, SafeMessage: message, Retryable: retryable, RetryAfterSeconds: retryAfterSeconds}
}

type audioDNSResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

type audioStoreOption func(*DiskAudioStore)

func withAudioResolver(resolver audioDNSResolver) audioStoreOption {
	return func(store *DiskAudioStore) {
		if resolver != nil {
			store.resolver = resolver
		}
	}
}

func withAudioDialIP(
	dial func(context.Context, string, string) (net.Conn, error),
) audioStoreOption {
	return func(store *DiskAudioStore) {
		if dial != nil {
			store.dialIP = dial
		}
	}
}

// WithAudioDurationCheckMode 设置偏短分级处置（#670）：
// off 不判定；log 只记录（缺省，未校准前生产姿态）；block 先复核再上传。
func WithAudioDurationCheckMode(mode string) audioStoreOption {
	return func(store *DiskAudioStore) {
		store.durationCheckMode = mode
	}
}

// WithAudioAutoRecovery 控制「坏缓存自动重取」：开启时解码失败的托管文件
// 退出本次复用并允许自动重取一次（同内容再次出现即停止）；关闭即恢复
// 旧行为（解码失败直接失败，缓存保留）。
func WithAudioAutoRecovery(enabled bool) audioStoreOption {
	return func(store *DiskAudioStore) {
		store.autoRecovery = enabled
	}
}

// WithAudioSourceCompat 允许缺失、通用或误标的 Content-Type 与无后缀地址继续
// 走「按实际音轨识别」验证（#667/#668）。关闭即恢复严格声明校验的旧行为。
func WithAudioSourceCompat(enabled bool) audioStoreOption {
	return func(store *DiskAudioStore) {
		store.sourceCompat = enabled
	}
}

func withAudioLimits(maxBytes int64, timeout, claimTTL time.Duration) audioStoreOption {
	return func(store *DiskAudioStore) {
		if maxBytes > 0 {
			store.maxBytes = maxBytes
		}
		if timeout > 0 {
			store.timeout = timeout
		}
		if claimTTL > 0 {
			store.claimTTL = claimTTL
		}
	}
}

func withAudioClock(now func() time.Time) audioStoreOption {
	return func(store *DiskAudioStore) {
		if now != nil {
			store.now = now
		}
	}
}

type DiskAudioStore struct {
	db           *gorm.DB
	root         string
	resolver     audioDNSResolver
	dialIP       func(context.Context, string, string) (net.Conn, error)
	maxBytes     int64
	timeout      time.Duration
	claimTTL     time.Duration
	maxRedirects int
	now          func() time.Time
	sourceCompat bool
	autoRecovery bool
	// durationCheckMode：#670 偏短分级处置（off/log/block）。
	durationCheckMode string
	client            *http.Client
	verified          sync.Map
}

type verifiedAudioDigest struct {
	info   os.FileInfo
	digest string
}

func NewDiskAudioStore(db *gorm.DB, root string, options ...audioStoreOption) (*DiskAudioStore, error) {
	return newDiskAudioStore(db, root, options...)
}

// isolationAudioResolver 把指定主机静态解析到声明的 IP，其余主机回落默认解析。
type isolationAudioResolver struct {
	answers map[string][]net.IP
}

func (r *isolationAudioResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if ips, ok := r.answers[strings.ToLower(host)]; ok {
		result := make([]net.IPAddr, 0, len(ips))
		for _, ip := range ips {
			result = append(result, net.IPAddr{IP: ip})
		}
		return result, nil
	}
	return net.DefaultResolver.LookupIPAddr(context.Background(), host)
}

// NewDiskAudioStoreForIsolation 构造接入受控音频源的隔离验证实例。
//
// spec 形如 "resolve=<host>=<公网IP>[,<host>=<公网IP>...];dial=<host>:<port>"。
// 主机仍解析到声明的「公网」IP（协议、凭据、端口、受限主机与解析目标检查全部
// 照常执行），仅实际 TCP 连接改拨 dial 目标——供隔离验证栈把真实下载路径指向
// 本机受控音频源。生产部署不得设置对应环境变量。
func NewDiskAudioStoreForIsolation(db *gorm.DB, root, spec string, compat bool, options ...audioStoreOption) (*DiskAudioStore, error) {
	trimmed := strings.TrimSpace(spec)
	segments := strings.Split(trimmed, ";")
	var (
		resolveSegment string
		dialSegment    string
	)
	for _, segment := range segments {
		segment = strings.TrimSpace(segment)
		switch {
		case strings.HasPrefix(segment, "resolve="):
			resolveSegment = strings.TrimPrefix(segment, "resolve=")
		case strings.HasPrefix(segment, "dial="):
			dialSegment = strings.TrimPrefix(segment, "dial=")
		}
	}
	if resolveSegment == "" || dialSegment == "" {
		return nil, fmt.Errorf("audio isolation spec requires resolve= and dial= segments")
	}
	answers := make(map[string][]net.IP)
	for _, entry := range strings.Split(resolveSegment, ",") {
		entry = strings.TrimSpace(entry)
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("audio isolation resolve entry must be <host>=<ip>, got %q", entry)
		}
		ip := net.ParseIP(strings.TrimSpace(parts[1]))
		if ip == nil {
			return nil, fmt.Errorf("audio isolation resolve entry %q has invalid ip", entry)
		}
		answers[strings.ToLower(strings.TrimSpace(parts[0]))] = []net.IP{ip}
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	dialTarget := dialSegment
	baseOptions := []audioStoreOption{
		withAudioResolver(&isolationAudioResolver{answers: answers}),
		withAudioDialIP(func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, dialTarget)
		}),
		WithAudioSourceCompat(compat),
	}
	baseOptions = append(baseOptions, options...)
	return newDiskAudioStore(db, root, baseOptions...)
}

func newDiskAudioStore(
	db *gorm.DB,
	root string,
	options ...audioStoreOption,
) (*DiskAudioStore, error) {
	if db == nil {
		return nil, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio storage is unavailable",
			true,
		)
	}
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio storage is unavailable",
			false,
		)
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio storage is unavailable",
			false,
		)
	}
	if err := ensureProtectedDirectory(absolute); err != nil {
		return nil, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio storage is unavailable",
			true,
		)
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio storage is unavailable",
			false,
		)
	}

	netDialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	store := &DiskAudioStore{
		db:           db,
		root:         filepath.Clean(canonical),
		resolver:     net.DefaultResolver,
		dialIP:       netDialer.DialContext,
		maxBytes:     MaxManagedAudioBytes,
		timeout:      defaultAudioDownloadTimeout,
		claimTTL:     defaultAudioClaimTTL,
		maxRedirects: defaultAudioMaxRedirects,
		now:          time.Now,
	}
	for _, option := range options {
		option(store)
	}
	if store.claimTTL <= store.timeout {
		store.claimTTL = store.timeout + 5*time.Minute
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           store.dialContext,
		ForceAttemptHTTP2:     true,
		DisableCompression:    true,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	}
	store.client = &http.Client{
		Transport: transport,
		Timeout:   store.timeout,
		CheckRedirect: func(request *http.Request, via []*http.Request) error {
			if len(via) > store.maxRedirects {
				return newAudioStoreError(
					AudioErrorRedirectBlocked,
					"audio source exceeded the redirect limit",
					false,
				)
			}
			if _, err := store.validateRemoteURL(request.Context(), request.URL); err != nil {
				if failure := classifyAudioRequestError(err); failure.Code == AudioErrorSourceUnavailable {
					return failure
				}
				return newAudioStoreError(
					AudioErrorRedirectBlocked,
					"audio source redirect was blocked",
					false,
				)
			}
			return nil
		},
	}
	return store, nil
}

func (s *DiskAudioStore) Enqueue(
	ctx context.Context,
	episodeID uint,
) (AudioEnqueueResult, error) {
	if err := ctx.Err(); err != nil {
		return AudioEnqueueResult{}, err
	}
	episode, sourceDigest, err := s.loadAndValidateEpisode(ctx, episodeID)
	if err != nil {
		return AudioEnqueueResult{}, err
	}

	if ready, found, findErr := s.findReadyAsset(ctx, episodeID, sourceDigest); findErr != nil {
		return AudioEnqueueResult{}, findErr
	} else if found {
		if _, resolveErr := s.resolveReadyAsset(ready); resolveErr == nil {
			return AudioEnqueueResult{Asset: ready, ReusedReady: true}, nil
		}
		if err := s.invalidateReadyAsset(ctx, ready); err != nil {
			return AudioEnqueueResult{}, err
		}
	}

	var active models.EpisodeAudioAsset
	err = s.db.WithContext(ctx).
		Where("episode_id = ? AND status IN ?", episodeID, []string{
			models.EpisodeAudioAssetStatusQueued,
			models.EpisodeAudioAssetStatusDownloading,
		}).
		Order("id DESC").
		First(&active).Error
	if err == nil {
		return AudioEnqueueResult{Asset: active}, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return AudioEnqueueResult{}, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio state is unavailable",
			true,
		)
	}

	now := s.now().UTC()
	asset := models.EpisodeAudioAsset{
		EpisodeID:       episode.ID,
		SourceDigest:    sourceDigest,
		Status:          models.EpisodeAudioAssetStatusQueued,
		DurationSeconds: max(0, episode.Duration),
		QueuedAt:        now,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.db.WithContext(ctx).Create(&asset).Error; err == nil {
		return AudioEnqueueResult{Asset: asset}, nil
	}

	// A concurrent enqueue may have won either partial unique index.
	if ready, found, findErr := s.findReadyAsset(ctx, episodeID, sourceDigest); findErr == nil && found {
		if _, resolveErr := s.resolveReadyAsset(ready); resolveErr == nil {
			return AudioEnqueueResult{Asset: ready, ReusedReady: true}, nil
		}
	}
	err = s.db.WithContext(ctx).
		Where("episode_id = ? AND status IN ?", episodeID, []string{
			models.EpisodeAudioAssetStatusQueued,
			models.EpisodeAudioAssetStatusDownloading,
		}).
		Order("id DESC").
		First(&active).Error
	if err == nil {
		return AudioEnqueueResult{Asset: active}, nil
	}
	return AudioEnqueueResult{}, newAudioStoreError(
		AudioErrorStorageFailed,
		"managed audio state could not be queued",
		true,
	)
}

func (s *DiskAudioStore) ListClaimable(
	ctx context.Context,
	limit int,
) ([]uint, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		return nil, newAudioStoreError(
			AudioErrorClaimLimitInvalid,
			"managed audio claim batch limit must be between 1 and 1000",
			false,
		)
	}
	now := s.now().UTC()
	ids := make([]uint, 0, limit)
	err := s.db.WithContext(ctx).
		Model(&models.EpisodeAudioAsset{}).
		Where(
			"status = ? OR (status = ? AND (claim_expires_at IS NULL OR claim_expires_at <= ?))",
			models.EpisodeAudioAssetStatusQueued,
			models.EpisodeAudioAssetStatusDownloading,
			now,
		).
		Order("queued_at ASC").
		Order("id ASC").
		Limit(limit).
		Pluck("id", &ids).Error
	if err != nil {
		return nil, newAudioStoreError(
			AudioErrorStorageFailed,
			"claimable managed audio state is unavailable",
			true,
		)
	}
	return ids, nil
}

func (s *DiskAudioStore) Claim(
	ctx context.Context,
	assetID uint,
) (AudioClaim, bool, error) {
	if err := ctx.Err(); err != nil {
		return AudioClaim{}, false, err
	}
	if assetID == 0 {
		return AudioClaim{}, false, newAudioStoreError(
			AudioErrorAssetNotFound,
			"managed audio asset was not found",
			false,
		)
	}
	token, err := randomAudioClaimToken()
	if err != nil {
		return AudioClaim{}, false, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio claim could not be created",
			true,
		)
	}
	now := s.now().UTC()
	expiresAt := now.Add(s.claimTTL)
	update := s.db.WithContext(ctx).
		Model(&models.EpisodeAudioAsset{}).
		Where(
			"id = ? AND (status = ? OR (status = ? AND (claim_expires_at IS NULL OR claim_expires_at <= ?)))",
			assetID,
			models.EpisodeAudioAssetStatusQueued,
			models.EpisodeAudioAssetStatusDownloading,
			now,
		).
		Updates(map[string]any{
			"status":           models.EpisodeAudioAssetStatusDownloading,
			"claim_token":      token,
			"claim_expires_at": expiresAt,
			"downloading_at":   now,
			"error_code":       "",
			"error_message":    "",
			"failed_at":        nil,
			"updated_at":       now,
		})
	if update.Error != nil {
		return AudioClaim{}, false, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio claim could not be stored",
			true,
		)
	}
	if update.RowsAffected == 0 {
		var existing models.EpisodeAudioAsset
		err := s.db.WithContext(ctx).First(&existing, assetID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AudioClaim{}, false, newAudioStoreError(
				AudioErrorAssetNotFound,
				"managed audio asset was not found",
				false,
			)
		}
		if err != nil {
			return AudioClaim{}, false, newAudioStoreError(
				AudioErrorStorageFailed,
				"managed audio state is unavailable",
				true,
			)
		}
		return AudioClaim{}, false, nil
	}

	var claimed models.EpisodeAudioAsset
	if err := s.db.WithContext(ctx).
		Where("id = ? AND claim_token = ?", assetID, token).
		First(&claimed).Error; err != nil {
		return AudioClaim{}, false, newAudioStoreError(
			AudioErrorClaimLost,
			"managed audio claim was lost",
			true,
		)
	}
	return AudioClaim{
		AssetID:   claimed.ID,
		EpisodeID: claimed.EpisodeID,
		Token:     token,
	}, true, nil
}

func (s *DiskAudioStore) Prepare(
	ctx context.Context,
	claim AudioClaim,
) (ReadyAudio, error) {
	if claim.AssetID == 0 || claim.EpisodeID == 0 || len(claim.Token) != sha256.Size*2 {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorClaimLost,
			"managed audio claim is invalid",
			false,
		)
	}
	if err := ctx.Err(); err != nil {
		return ReadyAudio{}, s.releasePreparationClaim(ctx, claim, err)
	}
	var asset models.EpisodeAudioAsset
	err := s.db.WithContext(ctx).
		Where(
			"id = ? AND episode_id = ? AND status = ? AND claim_token = ?",
			claim.AssetID,
			claim.EpisodeID,
			models.EpisodeAudioAssetStatusDownloading,
			claim.Token,
		).
		First(&asset).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorClaimLost,
			"managed audio claim was lost",
			true,
		)
	}
	if err != nil {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio state is unavailable",
			true,
		)
	}

	episode, sourceDigest, err := s.loadAndValidateEpisode(ctx, asset.EpisodeID)
	if err != nil {
		return ReadyAudio{}, s.failPreparation(ctx, claim, err)
	}
	if sourceDigest != asset.SourceDigest {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			newAudioStoreError(
				AudioErrorSourceChanged,
				"episode audio source changed before preparation",
				false,
			),
		)
	}
	sourceURL, err := parseEpisodeAudioURL(episode.MediumURL)
	if err != nil {
		return ReadyAudio{}, s.failPreparation(ctx, claim, err)
	}
	if _, err := s.validateRemoteURL(ctx, sourceURL); err != nil {
		return ReadyAudio{}, s.failPreparation(ctx, claim, audioFailureAt(err, sourceURL))
	}

	downloadContext, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(downloadContext, http.MethodGet, sourceURL.String(), nil)
	if err != nil {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			newAudioStoreError(
				AudioErrorSourceInvalid,
				"episode audio source is invalid",
				false,
			),
		)
	}
	request.Header.Set("Accept", strings.Join(allowedAudioMediaTypes(), ", "))
	request.Header.Set("User-Agent", "MagicPodcast/managed-audio")

	response, err := s.client.Do(request)
	if err != nil {
		var requestError *url.Error
		if errors.As(err, &requestError) {
			if failedURL, parseErr := url.Parse(requestError.URL); parseErr == nil && failedURL.Hostname() != "" {
				sourceURL = failedURL
			}
		}
		return ReadyAudio{}, s.failPreparation(ctx, claim, audioFailureAt(err, sourceURL))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		code := AudioErrorHTTPStatus
		retryable := response.StatusCode >= 500 ||
			response.StatusCode == http.StatusRequestTimeout ||
			response.StatusCode == http.StatusTooManyRequests
		if retryable {
			code = AudioErrorHTTPTemporary
		}
		// #669：429/503 的 Retry-After 提示优先于固定退避（reconcile 取两者较大值，
		// 上限 60s），尊重限流等待提示。
		var retryAfter int64
		if retryable {
			if seconds, parseErr := parseRetryAfterSeconds(
				response.Header.Get("Retry-After"), response.StatusCode,
			); parseErr == nil {
				retryAfter = seconds
			}
		}
		failure := newAudioStoreErrorWithRetryAfter(
			code, fmt.Sprintf("audio source returned HTTP %d", response.StatusCode), retryable, retryAfter,
		)
		return ReadyAudio{}, s.failPreparation(ctx, claim, audioFailureAt(failure, response.Request.URL))
	}
	extension, extErr := audioExtension(response.Request.URL)
	if extErr != nil && !s.sourceCompat {
		return ReadyAudio{}, s.failPreparation(ctx, claim, audioFailureAt(extErr, response.Request.URL))
	}
	// #668：兼容路径允许最终地址无后缀——extension 此时为空占位，
	// 由下载后的实际音轨识别覆盖；识别失败按可区分类别拒绝。
	var mediaType string
	declaredContentType := response.Header.Get("Content-Type")
	if s.sourceCompat {
		// #667：声明类型缺失、通用二进制或与后缀不符不再直接拒绝；
		// 实际容器与音轨以下载后的受限探测为准（见下）。
		mediaType = declaredContentType
	} else {
		mediaType, err = validateAudioContentType(declaredContentType, extension)
		if err != nil {
			return ReadyAudio{}, s.failPreparation(ctx, claim, audioFailureAt(err, response.Request.URL))
		}
	}
	if response.ContentLength > s.maxBytes {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			newAudioStoreError(
				AudioErrorTooLarge,
				"episode audio exceeds the managed size limit",
				false,
			),
		)
	}

	destinationDirectory, err := s.episodeDirectory(asset.EpisodeID)
	if err != nil {
		return ReadyAudio{}, s.failPreparation(ctx, claim, err)
	}
	temporary, err := os.CreateTemp(
		destinationDirectory,
		fmt.Sprintf(".asset-%d-*", asset.ID),
	)
	if err != nil {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			newAudioStoreError(
				AudioErrorStorageFailed,
				"managed audio file could not be created",
				true,
			),
		)
	}
	temporaryPath := temporary.Name()
	keepFile := false
	defer func() {
		_ = temporary.Close()
		if !keepFile {
			_ = os.Remove(temporaryPath)
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			newAudioStoreError(
				AudioErrorStorageFailed,
				"managed audio file could not be protected",
				true,
			),
		)
	}

	hasher := sha256.New()
	written, copyErr := io.Copy(
		io.MultiWriter(temporary, hasher),
		io.LimitReader(response.Body, s.maxBytes+1),
	)
	if copyErr != nil {
		var pathErr *os.PathError
		if errors.As(copyErr, &pathErr) {
			copyErr = newAudioStoreError(AudioErrorStorageFailed, "managed audio file could not be written", true)
		}
		return ReadyAudio{}, s.failPreparation(ctx, claim, audioFailureAt(copyErr, response.Request.URL))
	}
	if written > s.maxBytes {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			newAudioStoreError(
				AudioErrorTooLarge,
				"episode audio exceeds the managed size limit",
				false,
			),
		)
	}
	if written == 0 {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			audioFailureAt(newAudioStoreError(
				AudioErrorEmpty,
				"episode audio response was empty",
				true,
			), response.Request.URL),
		)
	}
	if response.ContentLength >= 0 && written != response.ContentLength {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			audioFailureAt(newAudioStoreError(
				AudioErrorDownloadFailed,
				"episode audio download was incomplete",
				true,
			), response.Request.URL),
		)
	}
	if err := temporary.Close(); err != nil {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			newAudioStoreError(
				AudioErrorStorageFailed,
				"managed audio file could not be finalized",
				true,
			),
		)
	}

	digest := hex.EncodeToString(hasher.Sum(nil))
	// #669：同内容停止——先于内容识别。上一份失败产物若为「解码失败」且内容
	// 校验值与本次一致，说明重取后仍是同一份坏内容：不再重取，以可区类别终止。
	if repeated := s.findRepeatedBadContent(ctx, asset.EpisodeID, digest); repeated {
		return ReadyAudio{}, s.failPreparationWithDigest(ctx, claim, newAudioStoreError(
			AudioErrorBadContentRepeated,
			"两次获取的音频内容相同且都无法使用，请检查来源后重试。",
			false,
		), digest)
	}
	if s.sourceCompat {
		// #667：按实际音轨识别容器与格式；识别结论决定保存扩展名与媒体类型，
		// 校验值仍来自下载流本身。识别失败按可区分类别拒绝，不进入上传。
		if rejected := rejectTextContentFile(temporaryPath); rejected != nil {
			return ReadyAudio{}, s.failPreparation(ctx, claim, rejected)
		}
		identifiedExtension, identifiedType, identifyErr := identifyAudioFromProbe(ctx, temporaryPath)
		if identifyErr != nil {
			// 识别失败属内容类：保留内容校验值供「同内容停止」判定。
			return ReadyAudio{}, s.failPreparationWithDigest(ctx, claim,
				classifyAudioRequestError(identifyErr), digest)
		}
		if identifiedExtension != extension || identifiedType != declaredContentType {
			logger.Infof("audio format identified from content asset=%d episode=%d "+
				"declared=%q detected=%s/%s", asset.ID, asset.EpisodeID,
				declaredContentType, identifiedType, identifiedExtension)
		}
		extension = identifiedExtension
		mediaType = identifiedType
	}

	relativePath := filepath.Join(
		"episodes",
		strconv.FormatUint(uint64(asset.EpisodeID), 10),
		fmt.Sprintf("asset-%d-%s.%s", asset.ID, claim.Token[:16], extension),
	)
	finalPath, err := s.managedPath(relativePath)
	if err != nil {
		return ReadyAudio{}, s.failPreparation(ctx, claim, err)
	}
	if err := os.Rename(temporaryPath, finalPath); err != nil {
		return ReadyAudio{}, s.failPreparation(
			ctx,
			claim,
			newAudioStoreError(
				AudioErrorStorageFailed,
				"managed audio file could not be published",
				true,
			),
		)
	}
	temporaryPath = finalPath
	now := s.now().UTC()
	update := s.db.WithContext(ctx).
		Model(&models.EpisodeAudioAsset{}).
		Where(
			"id = ? AND status = ? AND claim_token = ?",
			asset.ID,
			models.EpisodeAudioAssetStatusDownloading,
			claim.Token,
		).
		Updates(map[string]any{
			"status":           models.EpisodeAudioAssetStatusReady,
			"relative_path":    filepath.ToSlash(relativePath),
			"sha256":           digest,
			"size_bytes":       written,
			"duration_seconds": max(0, episode.Duration),
			"media_type":       mediaType,
			"extension":        extension,
			// 内容校验值已换成当前成功内容：旧的解码失败标记不再对应，
			// 清除以免后续重取同内容被误判为「同内容重复失败」。
			"decode_failed_at": nil,
			"error_code":       "",
			"error_message":    "",
			"claim_token":      "",
			"claim_expires_at": nil,
			"ready_at":         now,
			"failed_at":        nil,
			"updated_at":       now,
		})
	if update.Error != nil || update.RowsAffected != 1 {
		_ = os.Remove(finalPath)
		code := AudioErrorStorageFailed
		message := "managed audio state could not be finalized"
		if update.Error == nil {
			code = AudioErrorClaimLost
			message = "managed audio claim was lost"
		}
		return ReadyAudio{}, newAudioStoreError(code, message, true)
	}
	keepFile = true
	return ReadyAudio{
		Path:            finalPath,
		SHA256:          digest,
		SizeBytes:       written,
		DurationSeconds: max(0, episode.Duration),
		MediaType:       mediaType,
	}, nil
}

func (s *DiskAudioStore) GetReady(
	ctx context.Context,
	episodeID uint,
) (models.EpisodeAudioAsset, error) {
	_, sourceDigest, err := s.loadAndValidateEpisode(ctx, episodeID)
	if err != nil {
		return models.EpisodeAudioAsset{}, err
	}
	asset, found, err := s.findReadyAsset(ctx, episodeID, sourceDigest)
	if err != nil {
		return models.EpisodeAudioAsset{}, err
	}
	if !found {
		return models.EpisodeAudioAsset{}, newAudioStoreError(
			AudioErrorNotReady,
			"managed episode audio is not ready",
			true,
		)
	}
	if _, err := s.resolveReadyAsset(asset); err != nil {
		return models.EpisodeAudioAsset{}, err
	}
	return asset, nil
}

func (s *DiskAudioStore) ResolveReadyAudio(
	ctx context.Context,
	episodeID uint,
) (ReadyAudio, error) {
	asset, err := s.GetReady(ctx, episodeID)
	if err != nil {
		return ReadyAudio{}, err
	}
	return s.resolveReadyAsset(asset)
}

func (s *DiskAudioStore) ResolveReadyAudioByDigest(
	ctx context.Context,
	episodeID uint,
	audioDigest string,
) (ReadyAudio, error) {
	if episodeID == 0 ||
		len(audioDigest) != sha256.Size*2 ||
		strings.ToLower(audioDigest) != audioDigest {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio identity is invalid",
			false,
		)
	}
	if _, err := hex.DecodeString(audioDigest); err != nil {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio identity is invalid",
			false,
		)
	}
	var asset models.EpisodeAudioAsset
	err := s.db.WithContext(ctx).
		Where(
			"episode_id = ? AND sha256 = ? AND status = ?",
			episodeID,
			audioDigest,
			models.EpisodeAudioAssetStatusReady,
		).
		Order("id DESC").
		First(&asset).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorNotReady,
			"matching managed episode audio is not ready",
			true,
		)
	}
	if err != nil {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed episode audio state is unavailable",
			true,
		)
	}
	return s.resolveReadyAsset(asset)
}

func (s *DiskAudioStore) loadAndValidateEpisode(
	ctx context.Context,
	episodeID uint,
) (models.Episode, string, error) {
	if episodeID == 0 {
		return models.Episode{}, "", newAudioStoreError(
			AudioErrorAssetNotFound,
			"episode was not found",
			false,
		)
	}
	var episode models.Episode
	err := s.db.WithContext(ctx).First(&episode, episodeID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.Episode{}, "", newAudioStoreError(
			AudioErrorAssetNotFound,
			"episode was not found",
			false,
		)
	}
	if err != nil {
		return models.Episode{}, "", newAudioStoreError(
			AudioErrorStorageFailed,
			"episode audio state is unavailable",
			true,
		)
	}
	// Feed duration is only an estimate. The Feishu planner measures decoded audio before upload.
	sourceURL, err := parseEpisodeAudioURL(episode.MediumURL)
	if err != nil {
		return models.Episode{}, "", err
	}
	if _, err := audioExtension(sourceURL); err != nil && !s.sourceCompat {
		// #668：兼容路径允许无后缀/未登记后缀地址——安全检查照常执行，
		// 最终格式由下载后的实际音轨识别决定；严格路径保持旧行为。
		return models.Episode{}, "", err
	}
	sourceURL.Fragment = ""
	sum := sha256.Sum256([]byte(sourceURL.String()))
	return episode, hex.EncodeToString(sum[:]), nil
}

func parseEpisodeAudioURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, newAudioStoreError(
			AudioErrorSourceMissing,
			"episode audio source is missing",
			false,
		)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.Opaque != "" {
		return nil, newAudioStoreError(
			AudioErrorSourceInvalid,
			"episode audio source is invalid",
			false,
		)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, newAudioStoreError(
			AudioErrorSourceInvalid,
			"episode audio source must use HTTP or HTTPS",
			false,
		)
	}
	parsed.Scheme = scheme
	if parsed.User != nil {
		return nil, newAudioStoreError(
			AudioErrorSourceBlocked,
			"episode audio source credentials are not allowed",
			false,
		)
	}
	host := parsed.Hostname()
	if host == "" || net.ParseIP(strings.Trim(host, "[]")) != nil {
		return nil, newAudioStoreError(
			AudioErrorSourceBlocked,
			"episode audio source host is not allowed",
			false,
		)
	}
	if port := parsed.Port(); port != "" {
		expected := "80"
		if scheme == "https" {
			expected = "443"
		}
		if port != expected {
			return nil, newAudioStoreError(
				AudioErrorSourceBlocked,
				"episode audio source port is not allowed",
				false,
			)
		}
	}
	return parsed, nil
}

func (s *DiskAudioStore) validateRemoteURL(
	ctx context.Context,
	candidate *url.URL,
) ([]net.IP, error) {
	parsed, err := parseEpisodeAudioURL(candidate.String())
	if err != nil {
		return nil, err
	}
	if _, err := audioExtension(parsed); err != nil && !s.sourceCompat {
		// #668：兼容路径每一跳仍执行协议/凭据/端口/受限主机/解析目标检查，
		// 仅不再以后缀拒绝；严格路径保持旧行为。
		return nil, err
	}
	return s.safeHostIPs(ctx, parsed.Hostname())
}

func (s *DiskAudioStore) safeHostIPs(
	ctx context.Context,
	host string,
) ([]net.IP, error) {
	addresses, err := s.resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, newAudioStoreError(
			AudioErrorSourceUnavailable,
			"episode audio source could not be resolved",
			true,
		)
	}
	if len(addresses) == 0 {
		return nil, newAudioStoreError(
			AudioErrorSourceUnavailable,
			"episode audio source did not resolve to an address",
			true,
		)
	}
	ips := make([]net.IP, 0, len(addresses))
	for _, address := range addresses {
		if !isPublicAudioIP(address.IP) {
			return nil, newAudioStoreError(
				AudioErrorSourceBlocked,
				"episode audio source resolved to a blocked network",
				false,
			)
		}
		ips = append(ips, append(net.IP(nil), address.IP...))
	}
	return ips, nil
}

func (s *DiskAudioStore) dialContext(
	ctx context.Context,
	network string,
	address string,
) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || host == "" || port == "" {
		return nil, newAudioStoreError(
			AudioErrorSourceInvalid,
			"episode audio source address is invalid",
			false,
		)
	}
	if net.ParseIP(strings.Trim(host, "[]")) != nil {
		return nil, newAudioStoreError(
			AudioErrorSourceBlocked,
			"episode audio source host is not allowed",
			false,
		)
	}
	ips, err := s.safeHostIPs(ctx, host)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, ip := range ips {
		connection, dialErr := s.dialIP(
			ctx,
			network,
			net.JoinHostPort(ip.String(), port),
		)
		if dialErr == nil {
			return connection, nil
		}
		lastErr = dialErr
	}
	_ = lastErr
	return nil, newAudioStoreError(
		AudioErrorSourceUnavailable,
		"episode audio source could not be reached",
		true,
	)
}

func isPublicAudioIP(ip net.IP) bool {
	address, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	address = address.Unmap()
	if address.IsUnspecified() ||
		address.IsLoopback() ||
		address.IsPrivate() ||
		address.IsLinkLocalUnicast() ||
		address.IsLinkLocalMulticast() ||
		address.IsMulticast() {
		return false
	}
	cgnat := netip.MustParsePrefix("100.64.0.0/10")
	return !cgnat.Contains(address)
}

func audioExtension(sourceURL *url.URL) (string, error) {
	extension := strings.TrimPrefix(
		strings.ToLower(filepath.Ext(sourceURL.Path)),
		".",
	)
	if _, found := audioContentTypesByExtension[extension]; !found {
		return "", newAudioStoreError(
			AudioErrorFormatUnsupported,
			"episode audio URL has an unsupported format",
			false,
		)
	}
	return extension, nil
}

var audioContentTypesByExtension = map[string]map[string]struct{}{
	"wav": {
		"audio/wav": {}, "audio/wave": {}, "audio/x-wav": {}, "audio/vnd.wave": {},
	},
	"mp3": {
		"audio/mpeg": {}, "audio/mp3": {}, "audio/x-mp3": {},
	},
	"m4a": {
		"audio/mp4": {}, "audio/x-m4a": {},
	},
	"aac": {
		"audio/aac": {}, "audio/x-aac": {},
	},
	"ogg": {
		"audio/ogg": {}, "application/ogg": {}, "video/ogg": {},
	},
	"wma": {
		"audio/x-ms-wma": {}, "video/x-ms-asf": {},
	},
	"amr": {
		"audio/amr": {}, "audio/amr-wb": {},
	},
	"avi": {
		"video/x-msvideo": {}, "video/avi": {},
	},
	"wmv": {
		"video/x-ms-wmv": {},
	},
	"mov": {
		"video/quicktime": {},
	},
	"mp4": {
		"audio/mp4": {}, "video/mp4": {},
	},
	"m4v": {
		"video/mp4": {}, "video/x-m4v": {},
	},
	"mpeg": {
		"audio/mpeg": {}, "video/mpeg": {},
	},
	"flv": {
		"video/x-flv": {},
	},
}

func allowedAudioMediaTypes() []string {
	seen := make(map[string]struct{})
	var mediaTypes []string
	for _, byMediaType := range audioContentTypesByExtension {
		for mediaType := range byMediaType {
			if _, found := seen[mediaType]; found {
				continue
			}
			seen[mediaType] = struct{}{}
			mediaTypes = append(mediaTypes, mediaType)
		}
	}
	return mediaTypes
}

func validateAudioContentType(header string, extension string) (string, error) {
	mediaType, _, err := mime.ParseMediaType(strings.TrimSpace(header))
	if err != nil || mediaType == "" {
		return "", newAudioStoreError(
			AudioErrorContentTypeInvalid,
			"audio response Content-Type is missing or invalid",
			false,
		)
	}
	mediaType = strings.ToLower(mediaType)
	allowed, found := audioContentTypesByExtension[extension]
	if !found {
		return "", newAudioStoreError(
			AudioErrorFormatUnsupported,
			"episode audio format is unsupported",
			false,
		)
	}
	if _, found := allowed[mediaType]; !found {
		return "", newAudioStoreError(
			AudioErrorContentTypeInvalid,
			"audio response Content-Type does not match the URL format",
			false,
		)
	}
	return mediaType, nil
}

func audioFailureAt(err error, source *url.URL) *AudioStoreError {
	failure := *classifyAudioRequestError(err)
	failure.failedHost = source.Hostname()
	return &failure
}

// findRepeatedBadContent 判断该单集是否已有「同一内容校验值 + 解码失败」的
// 记录。重取复用同一资产行（状态在 queued/downloading 间轮转，error_code
// 与 sha256 保留上一轮失败痕迹），因此不按状态过滤；仅匹配解码失败类别：
// 网络/环境失败不参与（#669 不误伤）。
func (s *DiskAudioStore) findRepeatedBadContent(ctx context.Context, episodeID uint, digest string) bool {
	if digest == "" {
		return false
	}
	var count int64
	if err := s.db.WithContext(ctx).Model(&models.EpisodeAudioAsset{}).
		Where("episode_id = ? AND sha256 = ? AND decode_failed_at IS NOT NULL",
			episodeID, digest,
		).Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// parseRetryAfterSeconds 解析 HTTP Retry-After（秒数形式）。超出 [1,600] 的
// 声明不采纳（防倒打一耙的无限等待），退避仍保底 2s/8s。
func parseRetryAfterSeconds(header string, statusCode int) (int64, error) {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0, fmt.Errorf("no retry-after header")
	}
	seconds, err := strconv.ParseInt(header, 10, 64)
	if err != nil || seconds <= 0 {
		return 0, fmt.Errorf("unsupported retry-after value %q", header)
	}
	if seconds > 600 {
		seconds = 600
	}
	return seconds, nil
}

func classifyAudioRequestError(err error) *AudioStoreError {
	var storeError *AudioStoreError
	if errors.As(err, &storeError) {
		return storeError
	}
	var certificateErr *tls.CertificateVerificationError
	if errors.As(err, &certificateErr) {
		return newAudioStoreError(AudioErrorSourceInvalid, "audio source certificate could not be verified", false)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return newAudioStoreError(
			AudioErrorDownloadTimeout,
			"episode audio download timed out",
			true,
		)
	}
	return newAudioStoreError(
		AudioErrorDownloadFailed,
		"episode audio download failed",
		true,
	)
}

func (s *DiskAudioStore) findReadyAsset(
	ctx context.Context,
	episodeID uint,
	sourceDigest string,
) (models.EpisodeAudioAsset, bool, error) {
	var asset models.EpisodeAudioAsset
	err := s.db.WithContext(ctx).
		Where(
			"episode_id = ? AND source_digest = ? AND status = ?",
			episodeID,
			sourceDigest,
			models.EpisodeAudioAssetStatusReady,
		).
		Order("id DESC").
		First(&asset).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return models.EpisodeAudioAsset{}, false, nil
	}
	if err != nil {
		return models.EpisodeAudioAsset{}, false, newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio state is unavailable",
			true,
		)
	}
	return asset, true, nil
}

func (s *DiskAudioStore) resolveReadyAsset(
	asset models.EpisodeAudioAsset,
) (ReadyAudio, error) {
	extension := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(asset.Extension)), ".")
	mediaType := strings.ToLower(strings.TrimSpace(asset.MediaType))
	allowedMediaTypes, extensionAllowed := audioContentTypesByExtension[extension]
	_, mediaTypeAllowed := allowedMediaTypes[mediaType]
	if asset.Status != models.EpisodeAudioAssetStatusReady ||
		len(asset.SHA256) != sha256.Size*2 ||
		asset.SizeBytes <= 0 ||
		asset.SizeBytes > s.maxBytes ||
		!extensionAllowed ||
		!mediaTypeAllowed {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio metadata is invalid",
			false,
		)
	}
	if _, err := hex.DecodeString(asset.SHA256); err != nil {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio digest is invalid",
			false,
		)
	}
	path, err := s.managedPath(filepath.FromSlash(asset.RelativePath))
	if err != nil {
		return ReadyAudio{}, err
	}
	info, err := os.Lstat(path)
	if err != nil ||
		!info.Mode().IsRegular() ||
		info.Mode()&os.ModeSymlink != 0 ||
		info.Mode().Perm() != 0o600 ||
		info.Size() != asset.SizeBytes {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio file is unavailable",
			true,
		)
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Clean(canonical) != filepath.Clean(path) {
		return ReadyAudio{}, newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio file is unavailable",
			false,
		)
	}
	if err := s.verifyReadyAssetDigest(path, info, asset.SHA256); err != nil {
		return ReadyAudio{}, err
	}
	return ReadyAudio{
		Path:            path,
		SHA256:          asset.SHA256,
		SizeBytes:       asset.SizeBytes,
		DurationSeconds: asset.DurationSeconds,
		MediaType:       mediaType,
	}, nil
}

func (s *DiskAudioStore) verifyReadyAssetDigest(
	path string,
	info os.FileInfo,
	expectedDigest string,
) error {
	if cachedValue, ok := s.verified.Load(path); ok {
		cached := cachedValue.(verifiedAudioDigest)
		if cached.digest == expectedDigest &&
			cached.info.Size() == info.Size() &&
			cached.info.ModTime().Equal(info.ModTime()) &&
			os.SameFile(cached.info, info) {
			return nil
		}
	}

	file, err := os.OpenFile(
		path,
		os.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW,
		0,
	)
	if err != nil {
		return newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio file is unavailable",
			true,
		)
	}
	defer file.Close()

	openedInfo, fileErr := file.Stat()
	pathInfo, pathErr := os.Lstat(path)
	if fileErr != nil ||
		pathErr != nil ||
		!openedInfo.Mode().IsRegular() ||
		!pathInfo.Mode().IsRegular() ||
		pathInfo.Mode()&os.ModeSymlink != 0 ||
		openedInfo.Mode().Perm() != 0o600 ||
		pathInfo.Mode().Perm() != 0o600 ||
		openedInfo.Size() != info.Size() ||
		pathInfo.Size() != info.Size() ||
		!openedInfo.ModTime().Equal(info.ModTime()) ||
		!pathInfo.ModTime().Equal(info.ModTime()) ||
		!os.SameFile(openedInfo, pathInfo) ||
		!os.SameFile(openedInfo, info) {
		return newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio file changed before it could be verified",
			true,
		)
	}

	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio file could not be verified",
			true,
		)
	}
	if hex.EncodeToString(hasher.Sum(nil)) != expectedDigest {
		s.verified.Delete(path)
		return newAudioStoreError(
			AudioErrorReadyFileMismatch,
			"managed episode audio digest does not match its recorded identity",
			false,
		)
	}

	verifiedInfo, fileErr := file.Stat()
	verifiedPathInfo, pathErr := os.Lstat(path)
	if fileErr != nil ||
		pathErr != nil ||
		verifiedInfo.Size() != openedInfo.Size() ||
		!verifiedInfo.ModTime().Equal(openedInfo.ModTime()) ||
		!verifiedPathInfo.ModTime().Equal(openedInfo.ModTime()) ||
		!os.SameFile(verifiedInfo, openedInfo) ||
		!os.SameFile(verifiedInfo, verifiedPathInfo) {
		return newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio file changed while it was being verified",
			true,
		)
	}
	s.verified.Store(path, verifiedAudioDigest{
		info:   verifiedInfo,
		digest: expectedDigest,
	})
	return nil
}

func (s *DiskAudioStore) invalidateReadyAsset(
	ctx context.Context,
	asset models.EpisodeAudioAsset,
) error {
	now := s.now().UTC()
	relative := ""
	if _, _, ok := monoOrigin(asset); ok {
		relative = asset.RelativePath
	}
	update := s.db.WithContext(ctx).
		Model(&models.EpisodeAudioAsset{}).
		Where("id = ? AND status = ? AND sha256 = ? AND relative_path = ?", asset.ID, models.EpisodeAudioAssetStatusReady, asset.SHA256, asset.RelativePath).
		Updates(map[string]any{
			"status":        models.EpisodeAudioAssetStatusFailed,
			"relative_path": relative,
			"error_code":    AudioErrorReadyFileInvalid,
			"error_message": "managed episode audio file is unavailable",
			"failed_at":     now,
			"updated_at":    now,
		})
	if update.Error != nil {
		return newAudioStoreError(
			AudioErrorStorageFailed,
			"invalid managed audio state could not be recorded",
			true,
		)
	}
	return nil
}

func (s *DiskAudioStore) failPreparation(
	ctx context.Context,
	claim AudioClaim,
	cause error,
) error {
	if contextError := ctx.Err(); contextError != nil {
		return s.releasePreparationClaim(ctx, claim, contextError)
	}
	storeError := classifyAudioRequestError(cause)
	return s.failPreparationWithDigest(ctx, claim, storeError, "")
}

// failPreparationWithDigest 在失败行上保留内容校验值：解码类失败携带
// sha256 并打解码失败历史标记（独立于 error_code——Claim 会清错误字段），
// 供「同内容停止」判定；其余失败（下载/网络）不记录摘要。
func (s *DiskAudioStore) failPreparationWithDigest(
	ctx context.Context,
	claim AudioClaim,
	storeError *AudioStoreError,
	digest string,
) error {
	durableContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	now := s.now().UTC()
	updates := map[string]any{
		"status":              models.EpisodeAudioAssetStatusFailed,
		"relative_path":       "",
		"sha256":              digest,
		"size_bytes":          0,
		"media_type":          "",
		"extension":           "",
		"error_code":          storeError.Code,
		"error_message":       storeError.SafeMessage,
		"retry_after_seconds": storeError.RetryAfterSeconds,
		"claim_token":         "",
		"claim_expires_at":    nil,
		"failed_at":           now,
		"updated_at":          now,
	}
	if digest != "" && (storeError.Code == "audio_decode_failed" ||
		storeError.Code == AudioErrorBadContentRepeated) {
		// 解码失败历史标记：Claim 清错误字段后仍可判定「同一内容曾失败」。
		updates["decode_failed_at"] = now
	}
	update := s.db.WithContext(durableContext).
		Model(&models.EpisodeAudioAsset{}).
		Where(
			"id = ? AND status = ? AND claim_token = ?",
			claim.AssetID,
			models.EpisodeAudioAssetStatusDownloading,
			claim.Token,
		).
		Updates(updates)
	if update.Error != nil {
		return newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio failure state could not be recorded",
			true,
		)
	}
	if update.RowsAffected == 0 {
		return newAudioStoreError(
			AudioErrorClaimLost,
			"managed audio claim was lost",
			true,
		)
	}
	return storeError
}

func (s *DiskAudioStore) releasePreparationClaim(
	ctx context.Context,
	claim AudioClaim,
	contextError error,
) error {
	durableContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	now := s.now().UTC()
	update := s.db.WithContext(durableContext).
		Model(&models.EpisodeAudioAsset{}).
		Where(
			"id = ? AND status = ? AND claim_token = ?",
			claim.AssetID,
			models.EpisodeAudioAssetStatusDownloading,
			claim.Token,
		).
		Updates(map[string]any{
			"status":           models.EpisodeAudioAssetStatusQueued,
			"claim_token":      "",
			"claim_expires_at": nil,
			"updated_at":       now,
		})
	if update.Error != nil {
		return errors.Join(
			contextError,
			newAudioStoreError(
				AudioErrorStorageFailed,
				"managed audio claim could not be released",
				true,
			),
		)
	}
	return contextError
}

func (s *DiskAudioStore) episodeDirectory(episodeID uint) (string, error) {
	episodesRoot := filepath.Join(s.root, "episodes")
	if err := ensureProtectedDirectory(episodesRoot); err != nil {
		return "", newAudioStoreError(
			AudioErrorStorageFailed,
			"managed audio directory is unavailable",
			true,
		)
	}
	directory := filepath.Join(episodesRoot, strconv.FormatUint(uint64(episodeID), 10))
	if err := ensureProtectedDirectory(directory); err != nil {
		return "", newAudioStoreError(
			AudioErrorStorageFailed,
			"managed episode audio directory is unavailable",
			true,
		)
	}
	return directory, nil
}

func ensureProtectedDirectory(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("managed path is not a directory")
	}
	return os.Chmod(path, 0o700)
}

func (s *DiskAudioStore) managedPath(relativePath string) (string, error) {
	if relativePath == "" || filepath.IsAbs(relativePath) {
		return "", newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio path is invalid",
			false,
		)
	}
	cleanRelative := filepath.Clean(relativePath)
	if cleanRelative == "." ||
		cleanRelative == ".." ||
		strings.HasPrefix(cleanRelative, ".."+string(filepath.Separator)) {
		return "", newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio path is invalid",
			false,
		)
	}
	fullPath := filepath.Join(s.root, cleanRelative)
	relativeToRoot, err := filepath.Rel(s.root, fullPath)
	if err != nil ||
		relativeToRoot == "." ||
		relativeToRoot == ".." ||
		strings.HasPrefix(relativeToRoot, ".."+string(filepath.Separator)) {
		return "", newAudioStoreError(
			AudioErrorReadyFileInvalid,
			"managed episode audio path is invalid",
			false,
		)
	}
	return filepath.Clean(fullPath), nil
}

func randomAudioClaimToken() (string, error) {
	value := make([]byte, sha256.Size)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return hex.EncodeToString(value), nil
}
