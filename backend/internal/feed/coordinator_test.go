package feed

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const coordinatorTestFeed = `<?xml version="1.0"?><rss version="2.0"><channel><title>Coordinator Feed</title><item><title>Episode</title><guid>coordinator-episode</guid><pubDate>Tue, 14 Jul 2026 08:00:00 GMT</pubDate><description>Details</description></item></channel></rss>`

func TestCoordinatorCoalescesConcurrentRequestsAndHonorsRefreshInterval(t *testing.T) {
	var requestCount int32
	var current int32
	var maxConcurrent int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFound(w, r) {
			return
		}
		atomic.AddInt32(&requestCount, 1)
		active := atomic.AddInt32(&current, 1)
		updateMaxConcurrent(&maxConcurrent, active)
		time.Sleep(60 * time.Millisecond)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(coordinatorTestFeed))
		atomic.AddInt32(&current, -1)
	}))
	t.Cleanup(server.Close)

	coordinator := NewCoordinator(CoordinatorConfig{DomainPolicies: map[string]DomainPolicy{
		"127.0.0.1": {MaxConcurrency: 1, MinRefreshInterval: 150 * time.Millisecond},
	}})
	fetcherA := NewFetcherWithCoordinator(2*time.Second, coordinator)
	fetcherB := NewFetcherWithCoordinator(2*time.Second, coordinator)
	feedURL := server.URL + "/feed.xml#same-resource"

	start := make(chan struct{})
	results := make(chan *FetchResult, 2)
	errors := make(chan error, 2)
	for _, fetcher := range []*Fetcher{fetcherA, fetcherB} {
		go func(fetcher *Fetcher) {
			<-start
			result, err := fetcher.FetchFeedWithContextDetailed(context.Background(), feedURL)
			results <- result
			errors <- err
		}(fetcher)
	}
	close(start)

	var sharedCount int
	for i := 0; i < 2; i++ {
		if err := <-errors; err != nil {
			t.Fatalf("coalesced request failed: %v", err)
		}
		result := <-results
		if result == nil || result.Feed == nil {
			t.Fatal("coalesced request did not return a parsed feed")
		}
		if result.Access.SourceType == AccessSourceSharedCache {
			sharedCount++
		}
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("expected one upstream request for overlapping workflows, got %d", got)
	}
	if got := atomic.LoadInt32(&maxConcurrent); got != 1 {
		t.Fatalf("expected domain concurrency 1, got %d", got)
	}
	if sharedCount != 1 {
		t.Fatalf("expected one waiter to be marked shared_cache, got %d", sharedCount)
	}

	cached, err := fetcherA.FetchFeedWithContextDetailed(context.Background(), server.URL+"/feed.xml")
	if err != nil || cached.Access.SourceType != AccessSourceSharedCache || cached.Access.CacheStatus != CacheStatusHit {
		t.Fatalf("expected the minimum interval to reuse shared data, result=%#v err=%v", cached, err)
	}
	if cached.Access.Admission != (AdmissionTiming{}) {
		t.Fatalf("cache hit inherited the original admission: %+v", cached.Access.Admission)
	}
	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Fatalf("minimum refresh interval caused an extra request: %d", got)
	}

	time.Sleep(170 * time.Millisecond)
	if _, err := fetcherA.FetchFeedWithContextDetailed(context.Background(), server.URL+"/feed.xml"); err != nil {
		t.Fatalf("request after refresh interval failed: %v", err)
	}
	if got := atomic.LoadInt32(&requestCount); got != 2 {
		t.Fatalf("expected a new request after refresh interval, got %d", got)
	}
}

func TestCoordinatorUnconfiguredDomainHonorsRefreshHints(t *testing.T) {
	var feedRequests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		atomic.AddInt32(&feedRequests, 1)
		w.Header().Set("Cache-Control", "public, max-age=600")
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(coordinatorTestFeed))
	}))
	t.Cleanup(server.Close)

	// 127.0.0.1 is not in DefaultCoordinatorConfig, so this exercises the
	// upstream-hint-only refresh gate rather than a local MinRefreshInterval.
	coordinator := NewCoordinator(DefaultCoordinatorConfig())
	fetcher := NewFetcherWithCoordinator(2*time.Second, coordinator)
	feedURL := server.URL + "/feed.xml"

	first, err := fetcher.FetchFeedWithContextDetailed(context.Background(), feedURL)
	if err != nil || first == nil || first.Feed == nil {
		t.Fatalf("initial hinted fetch failed: result=%#v err=%v", first, err)
	}
	second, err := fetcher.FetchFeedWithContextDetailed(context.Background(), feedURL)
	if err != nil || second == nil || second.Feed == nil {
		t.Fatalf("shared hinted fetch failed: result=%#v err=%v", second, err)
	}
	if got := atomic.LoadInt32(&feedRequests); got != 1 {
		t.Fatalf("upstream Cache-Control hint was ignored for an unconfigured domain: feed requests=%d", got)
	}
	if second.Access.SourceType != AccessSourceSharedCache || second.Access.CacheStatus != CacheStatusHit {
		t.Fatalf("expected a shared hinted result, got source=%q cache=%q", second.Access.SourceType, second.Access.CacheStatus)
	}
}

func TestSharedSubscriberKeepsOnlyOwnWait(t *testing.T) {
	c := NewCoordinator(DefaultCoordinatorConfig())
	const url = "https://example.test/podcast.xml"
	leader := &FetchResult{Access: AccessOutcome{SourceType: AccessSourcePrimary,
		Admission: AdmissionTiming{Observed: true, Spacing: time.Second}, ResponseTimeMs: 210}}
	joined := &inFlightFetch{done: make(chan struct{}), result: leader}
	c.inFlight[CanonicalizeURL(url)] = joined
	close(joined.done)
	got, err := c.Do(t.Context(), url, func(context.Context, RequestValidators) (*FetchResult, error) {
		t.Fatal("subscriber started a second request")
		return nil, nil
	})
	if err != nil || got == nil || got.Access.SourceType != AccessSourceSharedCache || !got.Access.Admission.Observed || got.Access.Admission.Spacing != 0 || got.Access.ResponseTimeMs != 0 {
		t.Fatalf("unexpected subscriber evidence: %+v, %v", got, err)
	}
	if leader.Access.Admission.Spacing != time.Second || leader.Access.ResponseTimeMs != 210 {
		t.Fatal("subscriber changed leader timing")
	}
}

func TestCoordinatorUnconfiguredDomainWithoutHintsRemainsOnDemand(t *testing.T) {
	var feedRequests int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		atomic.AddInt32(&feedRequests, 1)
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(coordinatorTestFeed))
	}))
	t.Cleanup(server.Close)

	coordinator := NewCoordinator(DefaultCoordinatorConfig())
	fetcher := NewFetcherWithCoordinator(2*time.Second, coordinator)
	feedURL := server.URL + "/feed.xml"

	for i := 0; i < 2; i++ {
		if result, err := fetcher.FetchFeedWithContextDetailed(context.Background(), feedURL); err != nil || result == nil || result.Feed == nil {
			t.Fatalf("on-demand fetch %d failed: result=%#v err=%v", i+1, result, err)
		} else if !result.Access.Admission.Observed || result.Access.Admission.Queue != 0 || result.Access.Admission.Spacing != 0 {
			t.Fatalf("unlimited source should record zero waits: %+v", result.Access.Admission)
		}
	}
	if got := atomic.LoadInt32(&feedRequests); got != 2 {
		t.Fatalf("a feed without local or upstream refresh policy was unexpectedly shared: feed requests=%d", got)
	}
}

func TestCoordinatorDoesNotSerializeDifferentUnconfiguredDomains(t *testing.T) {
	arrived := make(chan string, 2)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFound(w, r) {
			return
		}
		select {
		case arrived <- r.URL.Path:
		case <-r.Context().Done():
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(coordinatorTestFeed))
	}))
	t.Cleanup(server.Close)

	fetcher := NewFetcherWithCoordinator(2*time.Second, NewCoordinator(DefaultCoordinatorConfig()))
	var wg sync.WaitGroup
	for _, path := range []string{"/one.xml", "/two.xml"} {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			if _, err := fetcher.FetchFeedWithContextDetailed(context.Background(), server.URL+path); err != nil {
				t.Errorf("unconfigured domain request failed: %v", err)
			}
		}(path)
	}

	// Neither handler can respond until both distinct requests have arrived.
	defer wg.Wait()
	defer close(release)
	timeout := time.NewTimer(time.Second)
	defer timeout.Stop()
	paths := make(map[string]bool)
	for len(paths) < 2 {
		select {
		case path := <-arrived:
			paths[path] = true
		case <-timeout.C:
			t.Fatalf("expected concurrent Feed requests, received %v", paths)
		}
	}
}

func TestCoordinatorReleasesFailedInflightRequest(t *testing.T) {
	var requestCount int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRobotsNotFound(w, r) {
			return
		}
		if atomic.AddInt32(&requestCount, 1) == 1 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(coordinatorTestFeed))
	}))
	t.Cleanup(server.Close)

	fetcher := NewFetcherWithCoordinator(2*time.Second, NewCoordinator(DefaultCoordinatorConfig()))
	if _, err := fetcher.FetchFeedWithContextDetailed(context.Background(), server.URL+"/feed.xml"); err == nil {
		t.Fatal("expected the first request to fail")
	}
	if _, err := fetcher.FetchFeedWithContextDetailed(context.Background(), server.URL+"/feed.xml"); err != nil {
		t.Fatalf("failed inflight state permanently blocked the next request: %v", err)
	}
	if got := atomic.LoadInt32(&requestCount); got != 2 {
		t.Fatalf("expected a second upstream attempt after failure, got %d", got)
	}
}

func TestCanonicalizeURLKeepsFeedIdentityWhileNormalizingRepresentation(t *testing.T) {
	got := CanonicalizeURL("HTTP://Example.COM:80/feed.xml?b=2&a=1#ignored")
	if got != "http://example.com/feed.xml?b=2&a=1" {
		t.Fatalf("unexpected canonical URL: %q", got)
	}
	if strings.Contains(got, "ignored") {
		t.Fatal("URL fragments must not affect Feed identity")
	}
}

func updateMaxConcurrent(max *int32, current int32) {
	for {
		previous := atomic.LoadInt32(max)
		if current <= previous || atomic.CompareAndSwapInt32(max, previous, current) {
			return
		}
	}
}
