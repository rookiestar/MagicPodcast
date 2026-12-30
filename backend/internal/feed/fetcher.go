package feed

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"magicpodcast/internal/logger"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"time"

	"github.com/mmcdole/gofeed"
	"github.com/mmcdole/gofeed/rss"
)

// Feed HTTP defaults keep the fetcher honest and low-load: a stable product
// User-Agent with a project contact URL, a standard RSS/XML Accept header,
// and layered connect / TLS-handshake / response-header timeouts so a slow
// server cannot consume the whole request budget by trickling bytes.
// Accept-Encoding is intentionally never set, so Go's http.Transport
// transparently negotiates and decompresses gzip responses.
const (
	defaultFeedUserAgent = "MagicPodcast/1.0 (+https://github.com/rookiestar/MagicPodcast)"
	defaultFeedAccept    = "application/rss+xml, application/atom+xml, application/xml;q=0.9, */*;q=0.8"

	defaultFeedConnectTimeout        = 10 * time.Second
	defaultFeedTLSHandshakeTimeout   = 10 * time.Second
	defaultFeedResponseHeaderTimeout = 15 * time.Second
	defaultFeedOverallTimeout        = 30 * time.Second
	art19FeedOverallTimeout          = 90 * time.Second

	// Robots.txt fetch bounds. A robots lookup is a single bounded GET per
	// admission check (the gate's singleflight + cache prevent a Feed storm from
	// becoming a robots storm), capped well under the Feed overall timeout and a
	// generous body ceiling so a hostile robots endpoint cannot stream forever.
	defaultRobotsFetchTimeout = 10 * time.Second
	maxRobotsBodyBytes        = 512 * 1024
)

// FeedHTTPConfig is the single source of truth for outbound Feed HTTP behavior.
type FeedHTTPConfig struct {
	UserAgent             string
	Accept                string
	AcceptLanguage        string
	ConnectTimeout        time.Duration
	TLSHandshakeTimeout   time.Duration
	ResponseHeaderTimeout time.Duration
	OverallTimeout        time.Duration
	art19OverallTimeout   time.Duration
	// ConfiguredEgressLabel records which egress path the application is
	// configured to use. It is a configuration tag ONLY — not proof of the real
	// public egress — and is emitted as configured_egress_label in failure logs
	// and carried on AccessOutcome.EgressID for execution history. Defaults to
	// "direct"; #22/#24 egress experiments must pair it with network-side
	// evidence before drawing any conclusion.
	ConfiguredEgressLabel string
}

// DefaultFeedHTTPConfig returns honest, low-load defaults for the given overall
// timeout. It lets callers keep passing a single timeout while still getting
// layered connect/TLS/response-header behavior.
func DefaultFeedHTTPConfig(overall time.Duration) FeedHTTPConfig {
	var art19Timeout time.Duration
	if overall <= 0 {
		overall = defaultFeedOverallTimeout
		// Large ART19 archives can take longer to receive after timely headers.
		// An explicitly configured overall limit still applies to every host.
		art19Timeout = art19FeedOverallTimeout
	}
	return FeedHTTPConfig{
		UserAgent:             defaultFeedUserAgent,
		Accept:                defaultFeedAccept,
		ConnectTimeout:        defaultFeedConnectTimeout,
		TLSHandshakeTimeout:   defaultFeedTLSHandshakeTimeout,
		ResponseHeaderTimeout: defaultFeedResponseHeaderTimeout,
		OverallTimeout:        overall,
		art19OverallTimeout:   art19Timeout,
		ConfiguredEgressLabel: EgressDirect,
	}
}

// Fetcher RSS Feed抓取器
type Fetcher struct {
	publicRequests publicRequestGroup
	mu             sync.RWMutex
	httpClient     *http.Client
	httpConfig     FeedHTTPConfig
	coordinator    *Coordinator
	clock          func() time.Time
	// userAgentGateStore is optional for legacy/test fetchers. The application
	// wires the already-migrated SQLite store so direct UA ACL refusals survive
	// Jobs and process restarts.
	userAgentGateStore UserAgentGateStore
	// robotsGate enforces advisory robots.txt admission before any upstream Feed
	// request. It is nil only for legacy/test construction paths; every standard
	// constructor wires it so the path-admission policy is honored uniformly.
	robotsGate *RobotsGate
}

// FetchResult 抓取结果
type FetchResult struct {
	// PublicReferences holds public metadata for identity checks only.
	PublicReferences []PublicReference `json:"-"`
	Feed             *gofeed.Feed
	RawContent       []byte
	NewItems         []*gofeed.Item
	Error            error
	IsIncremental    bool // 是否为增量抓取
	Access           AccessOutcome
	// RefreshHints carries the upstream-advised refresh signals learned from this
	// fetch (RSS ttl/skipHours/skipDays, HTTP Cache-Control/Expires). It is zero
	// for non-200 paths. The Coordinator merges it conservatively into the
	// shared-result refresh gate; it never shortens the wait below the policy
	// floor and never alters Conditional GET / last-good / dedup semantics.
	RefreshHints RefreshHints
}

// NewFetcher 创建RSS Feed抓取器
func NewFetcher(timeout time.Duration) *Fetcher {
	return NewFetcherWithCoordinator(timeout, SharedCoordinator())
}

// NewFetcherWithCoordinator is the injection seam for isolated tests and
// staged policies. Normal application code should use NewFetcher so all
// workflow fetches share the process-wide coordinator. It honors the
// startup-loaded FeedConfig (User-Agent, layered timeouts, honest headers,
// configured-egress tag) via SharedHTTPConfig, falling back to the honest
// defaults when no feed section was loaded; the timeout argument only applies
// when no overall timeout has been configured.
func NewFetcherWithCoordinator(timeout time.Duration, coordinator *Coordinator) *Fetcher {
	config := SharedHTTPConfig()
	if config.OverallTimeout <= 0 && timeout > 0 {
		config = DefaultFeedHTTPConfig(timeout)
	}
	return NewFetcherWithHTTPConfig(config, coordinator)
}

// NewFetcherWithHTTPConfig allows tests and staged policies to override the
// layered HTTP timeouts and headers without changing the shared coordinator.
func NewFetcherWithHTTPConfig(config FeedHTTPConfig, coordinator *Coordinator) *Fetcher {
	if config.OverallTimeout <= 0 {
		config.OverallTimeout = defaultFeedOverallTimeout
	}
	if config.ConnectTimeout <= 0 {
		config.ConnectTimeout = defaultFeedConnectTimeout
	}
	if config.TLSHandshakeTimeout <= 0 {
		config.TLSHandshakeTimeout = defaultFeedTLSHandshakeTimeout
	}
	if config.ResponseHeaderTimeout <= 0 {
		config.ResponseHeaderTimeout = defaultFeedResponseHeaderTimeout
	}
	if config.UserAgent == "" {
		config.UserAgent = defaultFeedUserAgent
	}
	if config.Accept == "" {
		config.Accept = defaultFeedAccept
	}
	if config.ConfiguredEgressLabel == "" {
		config.ConfiguredEgressLabel = EgressDirect
	}
	f := &Fetcher{
		httpConfig:  config,
		coordinator: coordinator,
		clock:       time.Now,
		httpClient: &http.Client{
			Timeout:       config.OverallTimeout,
			Transport:     newFeedHTTPTransport(config),
			CheckRedirect: feedRedirectPolicy,
		},
	}
	// Wire the robots gate AFTER the httpClient exists: the gate's fetchRobots
	// closure captures f and reuses f.httpClient so robots requests share the
	// layered timeouts, the bounded redirect policy, and the honest User-Agent.
	// A nil gate (legacy/test builders that skip this constructor) allows every
	// path so the feature stays opt-in via the standard constructors.
	f.robotsGate = NewRobotsGate(config.UserAgent, f.fetchRobotsTXT)
	return f
}

func (f *Fetcher) now() time.Time {
	if f == nil {
		return time.Now().UTC()
	}
	f.mu.RLock()
	clock := f.clock
	f.mu.RUnlock()
	if clock == nil {
		return time.Now().UTC()
	}
	return clock().UTC()
}

// SetClock injects the gate clock used by deterministic recovery tests. It has
// no effect on the HTTP transport's actual timeout measurement.
func (f *Fetcher) SetClock(clock func() time.Time) {
	if f == nil {
		return
	}
	f.mu.Lock()
	if clock == nil {
		f.clock = time.Now
	} else {
		f.clock = clock
	}
	f.mu.Unlock()
}

// newFeedHTTPTransport builds a layered transport: a bounded connect dialer,
// separate TLS-handshake and response-header timeouts, and a conservative
// connection pool. The transport intentionally does not set Accept-Encoding,
// so Go transparently negotiates and decompresses gzip.
func newFeedHTTPTransport(config FeedHTTPConfig) *http.Transport {
	dialer := &net.Dialer{Timeout: config.ConnectTimeout}
	return &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   config.TLSHandshakeTimeout,
		ResponseHeaderTimeout: config.ResponseHeaderTimeout,
		ExpectContinueTimeout: 10 * time.Second,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   10,
		IdleConnTimeout:       90 * time.Second,
		DisableKeepAlives:     false,
		MaxConnsPerHost:       20,
		ForceAttemptHTTP2:     true,
	}
}

func (f *Fetcher) newParser() *gofeed.Parser {
	return gofeed.NewParser()
}

func (f *Fetcher) userAgent() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.httpConfig.UserAgent
}

func (f *Fetcher) accept() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.httpConfig.Accept
}

func (f *Fetcher) acceptLanguage() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.httpConfig.AcceptLanguage
}

// configuredEgressLabel returns the configured egress tag (default "direct").
// It is a configuration label only and must never be presented as proof of the
// real public egress.
func (f *Fetcher) configuredEgressLabel() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.httpConfig.ConfiguredEgressLabel
}

// SetConfiguredEgressLabel overrides the configured egress tag so #22/#24
// egress experiments can label their requests. It does not change any network
// behavior, only the observation tag emitted in logs, execution history, and
// the admin diagnostics view.
func (f *Fetcher) SetConfiguredEgressLabel(label string) {
	f.mu.Lock()
	if label != "" {
		f.httpConfig.ConfiguredEgressLabel = label
	}
	f.mu.Unlock()
	// Mirror the tag onto the process-wide metrics registry so the admin
	// diagnostics view reports the same egress label seen in failure logs.
	if label != "" {
		SharedFeedMetrics().SetConfiguredEgressLabel(label)
	}
}

// FetchFeed 抓取RSS Feed（完整）
func (f *Fetcher) FetchFeed(feedURL string) (*gofeed.Feed, error) {
	return f.FetchFeedWithContext(context.Background(), feedURL)
}

// FetchFeedWithContext 抓取RSS Feed（支持context和超时控制）
func (f *Fetcher) FetchFeedWithContext(ctx context.Context, feedURL string) (*gofeed.Feed, error) {
	result, err := f.FetchFeedWithContextDetailed(ctx, feedURL)
	if result == nil {
		return nil, err
	}
	return result.Feed, err
}

// FetchFeedWithContextDetailed returns the parsed Feed together with a stable,
// bounded access outcome for workflow observability.
func (f *Fetcher) FetchFeedWithContextDetailed(ctx context.Context, feedURL string) (result *FetchResult, err error) {
	return f.fetchFeedWithContextDetailed(ctx, feedURL, AccessSourcePrimary)
}

// FetchFeedWithContextDetailedAsSource is the source-aware seam used by a
// verified alternative Feed. Marking the source before Coordinator.Do returns
// ensures metrics and the returned AccessOutcome agree on the selected source.
func (f *Fetcher) FetchFeedWithContextDetailedAsSource(ctx context.Context, feedURL string, source AccessSource) (result *FetchResult, err error) {
	return f.fetchFeedWithContextDetailed(ctx, feedURL, source)
}

func (f *Fetcher) fetchFeedWithContextDetailed(ctx context.Context, feedURL string, source AccessSource) (result *FetchResult, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	defer func() { recordAttempt(ctx, result) }()
	if source == AccessSourceUnknown || source == "" {
		source = AccessSourcePrimary
	}
	gate := batchAccessGateFromContext(ctx)
	uaFingerprint := UserAgentFingerprint(f.userAgent())
	userAgentGateStore := f.userAgentGateStoreSnapshot()
	var recoveryStore UserAgentGateRecoveryStore
	var recoveryDecision UserAgentGateFetchDecision
	var recoveryAdmission bool
	var releasePersistentGate func()
	if source == AccessSourcePrimary && userAgentGateStore != nil {
		var wait AdmissionTiming
		releasePersistentGate, err = acquirePersistentUserAgentGate(ctx, TargetDomain(feedURL), uaFingerprint, &wait)
		if err != nil {
			return skippedAdmission(ctx, feedURL, wait, err), err
		}
		defer releasePersistentGate()
		defer func() {
			if result != nil {
				result.Access.Admission.Queue += wait.Queue
			}
		}()
		if candidate, ok := userAgentGateStore.(UserAgentGateRecoveryStore); ok {
			recoveryStore = candidate
			decision, gateErr := recoveryStore.PreparePrimaryFetchForFeed(ctx, TargetDomain(feedURL), uaFingerprint, UserAgentGateFeedFingerprint(feedURL), f.now())
			if gateErr != nil {
				// A policy-store read failure fails closed: a durable block must never be bypassed merely because the policy store is temporarily unreadable.
				logger.Warnf("read persistent User-Agent gate failed for %s: %v", TargetDomain(feedURL), gateErr)
				result = f.userAgentBlockedResult(feedURL, UserAgentGateRecord{})
				err = result.Error
				return result, err
			}
			recoveryDecision = decision
			if decision.Mode == UserAgentGateFetchModeBlocked {
				result = f.userAgentBlockedResult(feedURL, decision.Record)
				err = result.Error
				return result, err
			}
			recoveryAdmission = decision.Mode == UserAgentGateFetchModeProbe || decision.Mode == UserAgentGateFetchModeRecovery
		} else {
			decision, gateErr := userAgentGateStore.PreparePrimaryFetch(ctx, TargetDomain(feedURL), uaFingerprint, f.now())
			if gateErr != nil {
				// A policy-store read failure fails closed: a durable block must never
				// be bypassed merely because the policy store is temporarily unreadable.
				logger.Warnf("read persistent User-Agent gate failed for %s: %v", TargetDomain(feedURL), gateErr)
				result = f.userAgentBlockedResult(feedURL, UserAgentGateRecord{})
				err = result.Error
				return result, err
			} else if decision.Mode == UserAgentGateFetchModeBlocked {
				result = f.userAgentBlockedResult(feedURL, decision.Record)
				err = result.Error
				return result, err
			}
		}
	}
	if source == AccessSourcePrimary && gate != nil && gate.IsBlocked(TargetDomain(feedURL), uaFingerprint) {
		result = f.userAgentBlockedResult(feedURL, recoveryDecision.Record)
		err = result.Error
		return result, err
	}
	if f.coordinator == nil {
		result, err = f.fetchFeedWithContextDirect(ctx, feedURL, RequestValidators{})
		if result != nil {
			result.Access.SourceType = source
			if recoveryStore != nil {
				applyUserAgentGateMetadata(&result.Access, recoveryDecision.Record)
			}
		}
		f.updateBatchAccessGate(gate, source, feedURL, uaFingerprint, result)
		if recoveryAdmission {
			result, err = f.completeUserAgentGateRecovery(ctx, recoveryStore, recoveryDecision, feedURL, result, err)
		} else {
			f.updatePersistentUserAgentGate(userAgentGateStore, source, feedURL, uaFingerprint, result)
		}
		return result, err
	}
	coordinatorCtx := ctx
	if recoveryAdmission {
		// The marker must be present on the Coordinator.Do context itself so
		// shared/local success caches are bypassed before admission reaches the
		// callback. Setting it only inside the callback is too late.
		coordinatorCtx = WithForceLiveFeedFetch(ctx)
	}
	result, err = f.coordinator.Do(coordinatorCtx, feedURL, func(operationCtx context.Context, validators RequestValidators) (*FetchResult, error) {
		result, err := f.fetchFeedWithContextDirect(operationCtx, feedURL, validators)
		if result != nil {
			result.Access.SourceType = source
			if recoveryStore != nil {
				applyUserAgentGateMetadata(&result.Access, recoveryDecision.Record)
			}
		}
		return result, err
	})
	f.updateBatchAccessGate(gate, source, feedURL, uaFingerprint, result)
	if recoveryAdmission {
		result, err = f.completeUserAgentGateRecovery(ctx, recoveryStore, recoveryDecision, feedURL, result, err)
	} else {
		f.updatePersistentUserAgentGate(userAgentGateStore, source, feedURL, uaFingerprint, result)
	}
	return result, err
}

func (f *Fetcher) updateBatchAccessGate(gate *BatchAccessGate, source AccessSource, feedURL, uaFingerprint string, result *FetchResult) {
	if gate == nil || source != AccessSourcePrimary || result == nil {
		return
	}
	if result.Access.ErrorCategory == ErrorCategoryUserAgentDenied {
		gate.Block(TargetDomain(feedURL), uaFingerprint)
	}
}

func (f *Fetcher) updatePersistentUserAgentGate(store UserAgentGateStore, source AccessSource, feedURL, uaFingerprint string, result *FetchResult) {
	if store == nil || source != AccessSourcePrimary || result == nil || result.Access.ErrorCategory != ErrorCategoryUserAgentDenied {
		return
	}
	if err := store.Block(context.Background(), TargetDomain(feedURL), uaFingerprint, f.now()); err != nil {
		logger.Warnf("persist User-Agent gate block failed for %s: %v", TargetDomain(feedURL), err)
		return
	}
	if _, record, err := store.IsBlocked(context.Background(), TargetDomain(feedURL), uaFingerprint, f.now()); err == nil {
		applyUserAgentGateMetadata(&result.Access, record)
	}
}

func (f *Fetcher) userAgentBlockedResult(feedURL string, record UserAgentGateRecord) *FetchResult {
	safeURL := SanitizeFeedURL(feedURL)
	access := newPrimaryAccessOutcome(feedURL)
	access.ErrorCategory = ErrorCategoryUserAgentBlocked
	access.Freshness = FreshnessUnknown
	access.EgressID = f.configuredEgressLabel()
	applyUserAgentGateMetadata(&access, record)
	return &FetchResult{
		Error: &FeedError{
			Type:    ErrorTypeUserAgentBlocked,
			FeedURL: safeURL,
			Message: fmt.Sprintf("同域同 User-Agent 请求已被策略阻断: %s", safeURL),
		},
		Access: access,
	}
}

func (f *Fetcher) completeUserAgentGateRecovery(ctx context.Context, store UserAgentGateRecoveryStore, decision UserAgentGateFetchDecision, feedURL string, result *FetchResult, err error) (*FetchResult, error) {
	if store == nil {
		return result, err
	}
	if result == nil {
		result = &FetchResult{Access: newPrimaryAccessOutcome(feedURL), Error: err}
		if errors.Is(ctx.Err(), context.Canceled) {
			result.Access.ErrorCategory = ErrorCategoryCancelled
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Access.ErrorCategory = ErrorCategoryTimeout
		} else {
			result.Access.ErrorCategory = ErrorCategoryNetwork
		}
	}
	updated, recordErr := store.RecordPrimaryFetchResult(ctx, TargetDomain(feedURL), decision.Record.UserAgentFingerprint, decision.FeedFingerprint, result.Access, f.now())
	if recordErr != nil {
		logger.Warnf("record User-Agent recovery result failed for %s: %v", TargetDomain(feedURL), recordErr)
		return result, err
	}
	applyUserAgentGateMetadata(&result.Access, updated)
	return result, err
}

func applyUserAgentGateMetadata(outcome *AccessOutcome, record UserAgentGateRecord) {
	if outcome == nil || record.State == "" {
		return
	}
	outcome.UserAgentGateState = record.State
	outcome.UserAgentProbeResult = record.LastProbeResult
	outcome.UserAgentApprovedBy = record.ApprovedBy
	outcome.UserAgentApprovedAt = record.ApprovedAt
	outcome.UserAgentLastProbeAt = record.LastProbeAt
}

func skippedAdmission(ctx context.Context, rawURL string, timing AdmissionTiming, err error) *FetchResult {
	access := newPrimaryAccessOutcome(rawURL)
	access.ErrorCategory = ErrorCategoryAdmission
	if errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		access.ErrorCategory = ErrorCategoryUnattempted
	} else if ctx.Err() != nil {
		access.ErrorCategory = ErrorCategoryCancelled
	}
	access.FailurePhase = timing.Phase
	access.Admission = timing
	return &FetchResult{Error: err, Access: access}
}

func (f *Fetcher) userAgentGateStoreSnapshot() UserAgentGateStore {
	if f == nil {
		return nil
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.userAgentGateStore
}

// SetUserAgentGateStore wires the durable domain/User-Agent policy store. It is
// deliberately a setter rather than a constructor parameter so existing test
// and maintenance fetcher seams remain source-compatible.
func (f *Fetcher) SetUserAgentGateStore(store UserAgentGateStore) {
	if f == nil {
		return
	}
	f.mu.Lock()
	f.userAgentGateStore = store
	f.mu.Unlock()
}

func (f *Fetcher) fetchFeedWithContextDirect(ctx context.Context, feedURL string, validators RequestValidators) (result *FetchResult, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	startTime := time.Now()
	result = &FetchResult{Access: newPrimaryAccessOutcome(feedURL)}
	result.Access.EgressID = f.configuredEgressLabel()
	safeURL := SanitizeFeedURL(feedURL)
	// phase tracks the connection stage reached so far via httptrace; it is
	// stamped onto the outcome (and the structured failure log) only when err
	// != nil. A status-level refusal (incl. 403) is always response_header or
	// body_read — never connect.
	var phase FailurePhase
	setDuration := func() {
		result.Access.ResponseTimeMs = int(time.Since(startTime).Milliseconds())
		result.Error = err
		if err != nil && !errors.Is(err, ErrFeedNotModified) && result.Access.ErrorCategory != ErrorCategoryPolicyRejected {
			result.Access.FailurePhase = phase
			logger.WithFields(feedFailureLogFields(result, safeURL)).Warn("feed fetch failed")
		}
	}
	defer setDuration()

	logger.Infof("  📡 HTTP GET: %s", safeURL)
	if ctx.Err() != nil {
		result.Access.ErrorCategory = ErrorCategoryCancelled
		return result, ctx.Err()
	}

	// robots.txt admission: an explicit Disallow rule for the Feed path blocks
	// the upstream request before it leaves the process. The decision is
	// advisory ONLY — a robots FETCH failure (timeout/5xx/invalid body) is
	// treated as "allow" for a bounded negative-cache window so a flaky robots
	// endpoint never masquerades as an access-denied upstream. Only a real rule
	// denial surfaces here, as a distinct policy_rejected category (never HTTP
	// 403), and it never retries and never trips a domain circuit. The gate
	// never fetches the Feed upstream when robots forbids the path.
	if decision := f.checkRobots(ctx, feedURL); !decision.Allowed {
		result.Access.ErrorCategory = ErrorCategoryPolicyRejected
		result.Access.Freshness = FreshnessUnknown
		logger.Infof("  🚫 robots.txt 禁止路径 (%s): %s", decision.Reason, safeURL)
		err = &FeedError{Type: ErrorTypePolicyRejected, FeedURL: safeURL, Message: fmt.Sprintf("Feed路径被 robots.txt 禁止: %s", safeURL)}
		return result, err
	}

	client := f.httpClient
	if result.Access.TargetDomain == XiaoyuzhouFeedDomain {
		scoped := *client
		redirect := scoped.CheckRedirect
		scoped.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if req.Response != nil && xiaoyuzhouIPACL(req.Response.Header) {
				return http.ErrUseLastResponse
			}
			if redirect != nil {
				return redirect(req, via)
			}
			return feedRedirectPolicy(req, via)
		}
		client = &scoped
	}
	overallTimeout := f.httpConfig.OverallTimeout
	if result.Access.TargetDomain == "rss.art19.com" && f.httpConfig.art19OverallTimeout > overallTimeout {
		overallTimeout = f.httpConfig.art19OverallTimeout
		// Reuse the same transport and redirect policy with a longer budget.
		extended := *client
		extended.Timeout = overallTimeout
		client = &extended
	}
	requestCtx, cancel := context.WithTimeout(ctx, overallTimeout)
	defer cancel()
	requestInterruption := func() error {
		requestErr := requestCtx.Err()
		switch requestErr {
		case context.DeadlineExceeded:
			result.Access.ErrorCategory = ErrorCategoryTimeout
		case context.Canceled:
			result.Access.ErrorCategory = ErrorCategoryCancelled
		}
		return requestErr
	}

	phase = FailurePhaseRequest
	trace, finishTrace := traceStages(time.Now(), &phase)
	tracedCtx := httptrace.WithClientTrace(requestCtx, trace)
	req, requestErr := http.NewRequestWithContext(tracedCtx, http.MethodGet, feedURL, nil)
	if requestErr != nil {
		err = WrapHTTPError(feedURL, requestErr)
		result.Access.ErrorCategory = ErrorCategoryInvalidRequest
		return result, err
	}
	req.Header.Set("User-Agent", f.userAgent())
	req.Header.Set("Accept", f.accept())
	if language := f.acceptLanguage(); language != "" {
		req.Header.Set("Accept-Language", language)
	}
	// Conditional GET: only attach validators the Coordinator loaded from a
	// fingerprint-validated snapshot, so they describe exactly the content we
	// can recover on a 304.
	if validators.Present() {
		if validators.IfNoneMatch != "" {
			req.Header.Set("If-None-Match", validators.IfNoneMatch)
		}
		if validators.IfModifiedSince != "" {
			req.Header.Set("If-Modified-Since", validators.IfModifiedSince)
		}
	}

	resp, requestErr := client.Do(req)
	finishTrace(&result.Access)
	if requestErr != nil {
		if interruption := requestInterruption(); interruption != nil {
			return result, interruption
		}
		err = WrapHTTPError(feedURL, requestErr)
		if errors.Is(requestErr, ErrFeedUnsafeRedirect) {
			// A redirect was rejected by policy (non-HTTP(S) scheme or hop
			// limit). It is a client-side safety decision, not a transport
			// fault, so classify it distinctly from a network error and never
			// as a retryable/server one. The error carries no target URL.
			result.Access.ErrorCategory = ErrorCategoryInvalidRequest
		} else {
			result.Access.ErrorCategory = ErrorCategoryNetwork
		}
		return result, err
	}
	defer resp.Body.Close()

	status := resp.StatusCode
	// Headers received: any subsequent failure (status refusal, body parse) is
	// by definition response_header or body_read, never connect.
	phase = FailurePhaseResponseHeader
	result.Access.HTTPStatus = &status
	result.Access.RetryAfter = resp.Header.Get("Retry-After")
	result.Access.ETag = resp.Header.Get("ETag")
	result.Access.LastModified = resp.Header.Get("Last-Modified")
	result.Access.CacheControl = resp.Header.Get("Cache-Control")
	result.Access.Expires = resp.Header.Get("Expires")
	result.Access.Age = resp.Header.Get("Age")
	if resp.ContentLength > 0 {
		result.Access.ResponseBytes = resp.ContentLength
	}

	if result.Access.TargetDomain == XiaoyuzhouFeedDomain && xiaoyuzhouIPACL(resp.Header) {
		result.Access.ErrorCategory = ErrorCategoryAccessDenied
		return result, &FeedError{Type: ErrorTypeAccessDenied, FeedURL: safeURL, Message: "小宇宙原 RSS 返回访问限制"}
	}

	if status == http.StatusNotModified {
		// 304 Not Modified: the conditional check succeeded. There is no body
		// to parse; surface the outcome as not_modified and let the Coordinator
		// recover the Feed from the persisted snapshot. ErrFeedNotModified never
		// escapes callers — the Coordinator converts it to a recovered success.
		result.Access.CacheStatus = CacheStatusNotModified
		result.Access.Freshness = FreshnessFresh
		result.Access.ErrorCategory = ErrorCategoryNone
		err = ErrFeedNotModified
		logger.Infof("  ⏭️ HTTP 304 Not Modified: %s (耗时: %v)", safeURL, time.Since(startTime))
		return result, err
	}

	if status < http.StatusOK || status >= http.StatusMultipleChoices {
		err = WrapHTTPError(feedURL, newHTTPStatusError(status))
		// Stamp the upstream Retry-After onto the FeedError so the outer retry
		// loop can honor it without the AccessOutcome. Only set for the status
		// refusal path, where resp.Header is in scope; transport/parse errors
		// have no such header and stay empty.
		if hasExplicitUserAgentACLSignal(status, resp.Header) {
			result.Access.ErrorCategory = ErrorCategoryUserAgentDenied
			err = &FeedError{
				Type:     ErrorTypeUserAgentDenied,
				FeedURL:  safeURL,
				Original: err,
				Message:  fmt.Sprintf("上游拒绝当前 User-Agent: %s", safeURL),
			}
		} else {
			if fe, ok := err.(*FeedError); ok {
				fe.RetryAfter = resp.Header.Get("Retry-After")
			}
			result.Access.ErrorCategory = errorCategoryForStatus(status)
		}
		result.Access.Freshness = FreshnessUnknown
		return result, err
	}

	// The parser reads from the HTTP body, so a transport interruption can
	// arrive here after valid headers or even an initial XML fragment.
	phase = FailurePhaseBodyRead
	var counter byteCounter
	capture := &boundedFeedCapture{maxBytes: maxCapturedFeedSnapshotBytes}
	parsedFeed, parseErr := f.newParser().Parse(io.TeeReader(resp.Body, io.MultiWriter(&counter, capture)))
	result.Access.ResponseBytes = counter.BytesRead
	if parseErr != nil {
		if interruption := requestInterruption(); interruption != nil {
			if ctx.Err() == nil && errors.Is(interruption, context.DeadlineExceeded) {
				interruption = WrapHTTPError(feedURL, interruption)
			}
			return result, interruption
		}
		var transportErr net.Error
		if errors.As(parseErr, &transportErr) && transportErr.Timeout() {
			result.Access.ErrorCategory = ErrorCategoryTimeout
			return result, WrapHTTPError(feedURL, context.DeadlineExceeded)
		}
		err = WrapFeedParseError(feedURL, parseErr)
		result.Access.ErrorCategory = ErrorCategoryParse
		result.Access.Freshness = FreshnessUnknown
		return result, err
	}

	result.Feed = parsedFeed
	result.RawContent = capture.Bytes()
	result.Access.ErrorCategory = ErrorCategoryNone
	result.Access.Freshness = FreshnessLive
	result.Access.EgressID = f.configuredEgressLabel()
	retrievedAt := time.Now()
	result.Access.RetrievedAt = &retrievedAt
	// Learn the upstream refresh signals from the raw RSS body + HTTP cache
	// headers so the Coordinator can conservatively merge them into the
	// shared-result refresh gate. gofeed's generic Feed drops <ttl>/
	// <skipHours>/<skipDays>, so re-parse the captured bytes with the RSS parser
	// to read them. A nil rssFeed (non-RSS or unparseable body) safely yields no
	// duration/skip hints; the HTTP hints still contribute.
	result.RefreshHints = HintsFromFetch(parseRSSForHints(result.RawContent), result.Access.CacheControl, result.Access.Expires, result.Access.Age, retrievedAt)
	logger.Infof("  ✅ HTTP请求成功: %s (耗时: %v, 标题: %s, 单集数: %d)",
		safeURL, time.Since(startTime), parsedFeed.Title, len(parsedFeed.Items))
	return result, nil
}

func xiaoyuzhouIPACL(headers http.Header) bool {
	return strings.Contains(strings.ToLower(headers.Get("X-Tengine-Error")), "denied by ip acl")
}

// FetchLastGoodWithContext returns a validated local snapshot after a live
// request has already failed. It is explicit so a later verified alternative
// Feed can be attempted before stale last-good content.
func (f *Fetcher) FetchLastGoodWithContext(ctx context.Context, feedURL string, failure *FetchResult) (*FetchResult, bool) {
	if f == nil || f.coordinator == nil {
		return nil, false
	}
	return f.coordinator.LastGood(ctx, feedURL, failure)
}

// CapturedAlternative checks local provenance, never fetches a feed or
// advances its freshness. A primary snapshot at the same URL is not proof.
func (f *Fetcher) CapturedAlternative(feedURL string) *gofeed.Feed {
	if f == nil || f.coordinator == nil || feedURL == "" {
		return nil
	}
	c := f.coordinator
	c.mu.Lock()
	store := c.lastGood
	c.mu.Unlock()
	if store == nil {
		return nil
	}
	key := CanonicalizeURL(feedURL)
	snap, ok, err := store.Load(key)
	if err != nil || !ok || snap == nil || snap.SourceAtCapture != string(AccessSourceAlternative) || !snapshotUsable(snap, key, c.maxStaleAge) {
		return nil
	}
	source, err := parseSnapshot(snap)
	if err != nil {
		return nil
	}
	return source
}

// SetIncrementalItems derives the incremental view from an already selected
// Feed, including a local last-good result.
func (r *FetchResult) SetIncrementalItems(lastFetchTime time.Time) {
	if r == nil || r.Feed == nil {
		return
	}
	r.IsIncremental = true
	r.NewItems = r.NewItems[:0]
	for _, item := range r.Feed.Items {
		if item.PublishedParsed != nil && item.PublishedParsed.After(lastFetchTime) {
			r.NewItems = append(r.NewItems, item)
		}
	}
}

// FetchFeedWithClient 使用自定义HTTP客户端抓取
func (f *Fetcher) FetchFeedWithClient(feedURL string, client *http.Client) (*gofeed.Feed, error) {
	// gofeed库不支持自定义HTTP客户端，所以这里我们只使用默认的FetchFeed
	// 如果需要自定义HTTP客户端（如代理、超时等），需要在更高层处理
	return f.FetchFeed(feedURL)
}

// CloseIdleConnections 关闭HTTP连接池中的空闲连接
func (f *Fetcher) CloseIdleConnections() {
	if f.httpClient != nil {
		f.httpClient.CloseIdleConnections()
	}
}

// checkRobots returns the robots.txt admission decision for feedURL. A nil gate
// (legacy/test construction that bypasses NewFetcherWithHTTPConfig) allows
// every path so the feature is opt-in via the standard constructors and never
// changes behavior for hand-built test fetchers.
func (f *Fetcher) checkRobots(ctx context.Context, feedURL string) RobotsDecision {
	if f == nil || f.robotsGate == nil {
		return RobotsDecision{Allowed: true, Reason: "no_gate"}
	}
	return f.robotsGate.Allowed(ctx, feedURL)
}

// fetchRobotsTXT is the single bounded robots.txt GET bound to the gate. It
// reuses the Fetcher's httpClient so robots requests share the layered timeouts
// and the bounded redirect policy; the gate's per-domain singleflight + cache
// ensure a Feed storm never becomes a robots storm. A single attempt respects
// the shared retry budget by never exceeding it, and the gate's negative cache
// bounds how often a failing robots endpoint is re-hit.
func (f *Fetcher) fetchRobotsTXT(ctx context.Context, scheme, authority string) (int, []byte, error) {
	return f.fetchRobotsTXTOnce(ctx, scheme+"://"+authority+"/robots.txt")
}

func (f *Fetcher) fetchRobotsTXTOnce(ctx context.Context, robotsURL string) (int, []byte, error) {
	robotsCtx, cancel := context.WithTimeout(ctx, defaultRobotsFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(robotsCtx, http.MethodGet, robotsURL, nil)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("User-Agent", f.userAgent())
	req.Header.Set("Accept", "text/plain, */*;q=0.8")
	resp, err := f.httpClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	// Bound the body read so a hostile robots endpoint cannot stream forever.
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxRobotsBodyBytes))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

// parseRSSForHints re-parses the captured Feed bytes with the gofeed RSS parser
// to read the channel-level <ttl>/<skipHours>/<skipDays> that gofeed's generic
// Feed drops. It returns nil for an empty or unparseable body, which
// HintsFromFetch treats as "no duration/skip hints" (HTTP hints still apply).
func parseRSSForHints(raw []byte) *rss.Feed {
	if len(raw) == 0 {
		return nil
	}
	parsed, err := (&rss.Parser{}).Parse(bytes.NewReader(raw))
	if err != nil || parsed == nil {
		return nil
	}
	return parsed
}

// FetchIncremental 增量抓取：只获取lastFetchTime之后的新单集
func (f *Fetcher) FetchIncremental(feedURL string, lastFetchTime time.Time) (*FetchResult, error) {
	return f.FetchIncrementalWithContext(context.Background(), feedURL, lastFetchTime)
}

// FetchIncrementalWithContext is the context-aware incremental variant used by
// workflow executions so access metadata survives both success and failure.
func (f *Fetcher) FetchIncrementalWithContext(ctx context.Context, feedURL string, lastFetchTime time.Time) (*FetchResult, error) {
	return f.fetchIncrementalWithContext(ctx, feedURL, lastFetchTime, AccessSourcePrimary)
}

// FetchIncrementalWithContextAsSource preserves the semantic source label for
// verified alternative Feed requests all the way through Coordinator metrics.
func (f *Fetcher) FetchIncrementalWithContextAsSource(ctx context.Context, feedURL string, lastFetchTime time.Time, source AccessSource) (*FetchResult, error) {
	return f.fetchIncrementalWithContext(ctx, feedURL, lastFetchTime, source)
}

func (f *Fetcher) fetchIncrementalWithContext(ctx context.Context, feedURL string, lastFetchTime time.Time, source AccessSource) (*FetchResult, error) {
	result, err := f.FetchFeedWithContextDetailedAsSource(ctx, feedURL, source)
	if result == nil {
		return nil, err
	}
	result.IsIncremental = true
	if err != nil {
		return result, err
	}

	result.SetIncrementalItems(lastFetchTime)
	return result, nil
}

// ValidateFeed 验证RSS Feed是否有效
func (f *Fetcher) ValidateFeed(feedURL string) error {
	_, err := f.FetchFeed(feedURL)
	return err
}

// SetUserAgent overrides the product User-Agent. The override is the single
// source of truth: it flows into every outbound request header and is never
// duplicated onto the parser (gofeed ignores User-Agent on Parse).
func (f *Fetcher) SetUserAgent(userAgent string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if userAgent != "" {
		f.httpConfig.UserAgent = userAgent
	}
}

type byteCounter struct {
	BytesRead int64
}

func (c *byteCounter) Write(p []byte) (int, error) {
	c.BytesRead += int64(len(p))
	return len(p), nil
}
