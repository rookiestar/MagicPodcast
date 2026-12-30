package feed

import (
	"crypto/tls"
	"net/http/httptrace"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

// newFeedFetchTrace returns an httptrace.ClientTrace that advances the shared
// failure-phase pointer as the request progresses: dns -> connect -> tls ->
// response_header. The body_read phase is set by the Fetcher once it begins
// reading/parsing the response. The phase is only stamped onto the outcome and
// the structured failure log when the request fails, so a status-level refusal
// (e.g. 403) — which always follows GotFirstResponseByte — is reported as
// response_header/body_read, never connect.
func newFeedFetchTrace(phase *FailurePhase) *httptrace.ClientTrace {
	return &httptrace.ClientTrace{
		DNSStart:             func(httptrace.DNSStartInfo) { *phase = FailurePhaseDNS },
		ConnectStart:         func(string, string) { *phase = FailurePhaseConnect },
		TLSHandshakeStart:    func() { *phase = FailurePhaseTLS },
		TLSHandshakeDone:     func(tls.ConnectionState, error) {},
		GotFirstResponseByte: func() { *phase = FailurePhaseResponseHeader },
	}
}

// httptrace callbacks can race with cancellation and even outlive Do.
// Snapshot once. Never expose a pointer to the persisted attempt.
func traceStages(start time.Time, phase *FailurePhase) (*httptrace.ClientTrace, func(*AccessOutcome)) {
	var mu sync.Mutex
	networkPhase := *phase
	trace := newFeedFetchTrace(&networkPhase)
	dns, connect, tlsStart, header := trace.DNSStart, trace.ConnectStart, trace.TLSHandshakeStart, trace.GotFirstResponseByte
	var ready, first time.Time
	trace.DNSStart = func(info httptrace.DNSStartInfo) { mu.Lock(); defer mu.Unlock(); dns(info) }
	trace.ConnectStart = func(network, addr string) { mu.Lock(); defer mu.Unlock(); connect(network, addr) }
	trace.TLSHandshakeStart = func() { mu.Lock(); defer mu.Unlock(); tlsStart() }
	trace.GotConn = func(httptrace.GotConnInfo) {
		mu.Lock()
		defer mu.Unlock()
		if ready.IsZero() {
			ready = time.Now()
		}
	}
	trace.WroteRequest = func(info httptrace.WroteRequestInfo) {
		mu.Lock()
		defer mu.Unlock()
		if info.Err == nil && first.IsZero() {
			networkPhase = FailurePhaseSent
		}
	}
	trace.GotFirstResponseByte = func() {
		mu.Lock()
		defer mu.Unlock()
		header()
		if first.IsZero() {
			first = time.Now()
		}
	}
	return trace, func(out *AccessOutcome) {
		mu.Lock()
		defer mu.Unlock()
		*phase = networkPhase
		if !ready.IsZero() {
			ms := ready.Sub(start).Milliseconds()
			out.ConnectMs = &ms
			if !first.Before(ready) {
				wait := first.Sub(ready).Milliseconds()
				out.FirstByteMs = &wait
			}
		}
	}
}

// feedFailureLogFields returns the bounded, whitelisted structured-log fields
// for a Feed fetch failure. It deliberately contains no response body, cookies,
// credentials, or arbitrary response headers — only the diagnostic metadata
// needed to classify and aggregate the failure.
func feedFailureLogFields(result *FetchResult, safeURL string) logrus.Fields {
	fields := logrus.Fields{
		"feed_url": safeURL,
		// One structured event represents one Fetcher invocation. Outer workflow
		// retry loops emit a separate event for each invocation.
		"attempt":                 1,
		"retry_count":             0,
		"target_domain":           result.Access.TargetDomain,
		"error_category":          string(result.Access.ErrorCategory),
		"failure_phase":           string(result.Access.FailurePhase),
		"configured_egress_label": result.Access.EgressID,
		"circuit_state":           string(result.Access.CircuitState),
		"response_time_ms":        result.Access.ResponseTimeMs,
		"response_bytes":          result.Access.ResponseBytes,
		"cache_status":            string(result.Access.CacheStatus),
		"freshness":               string(result.Access.Freshness),
	}
	if result.Access.HTTPStatus != nil {
		fields["http_status"] = *result.Access.HTTPStatus
	}
	if result.Access.RetryAfter != "" {
		fields["retry_after"] = result.Access.RetryAfter
	}
	if result.Access.RetrievedAt != nil {
		fields["snapshot_retrieved_at"] = *result.Access.RetrievedAt
	}
	return fields
}
