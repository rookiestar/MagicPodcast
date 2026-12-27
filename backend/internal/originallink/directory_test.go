package originallink

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"magicpodcast/internal/feed"

	"github.com/stretchr/testify/require"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDirectoryCandidates(t *testing.T) {
	shows, err := VerifiedShows()
	require.NoError(t, err)
	require.Len(t, shows, 25)
	seen := map[string]bool{}
	for _, s := range shows {
		require.NotEmpty(t, s.Evidence)
		require.False(t, seen[s.Feed])
		seen[s.Feed] = true
		require.Equal(t, s, ShowFor(s.Feed))
		require.Empty(t, ShowFor(s.Feed+"?new").XYZ)
	}
	ep, xyz, apple := sampleEpisode(245)
	raw := []byte(`{"results":[{"kind":"podcast-episode","trackId":245,"collectionId":1612014744,"trackName":"第245期 A!","episodeGuid":"guid-245","releaseDate":"2026-12-26T07:23:01Z","trackViewUrl":"https://podcasts.apple.com/cn/podcast/id1612014744?i=245"}]}`)
	c := appleCandidates(Show{Apple: apple.ShowID}, raw)
	require.NoError(t, c.Err)
	require.Equal(t, SourceApple, matchSource(ep, SourceApple, c).Source)
	require.Error(t, appleCandidates(Show{Apple: apple.ShowID, RequireFeed: true}, raw).Err)
	refs := PublicCandidates(xyz.ShowID, []feed.PublicReference{{ID: xyz.EpisodeID, Title: xyz.Title, Published: xyz.Published, Audio: xyz.Audio, Duration: xyz.Duration}})
	require.Equal(t, SourceXiaoyuzhou, matchSource(ep, SourceXiaoyuzhou, refs).Source)
	require.Error(t, appleCandidates(Show{}, []byte("{")).Err)
}

func TestPublisherBoundariesAndRateLimit(t *testing.T) {
	show := Show{Wav: "/pie/"}
	ep, _, _ := sampleEpisode(236)
	ep.Input.GUID = "https://hosting.wavpub.cn/pie/?p=981"
	require.True(t, allowedPage(show, ep.Input.GUID))
	for _, bad := range []string{"https://hosting.wavpub.cn/pie/", "https://hosting.wavpub.cn/other/?p=981", "https://hosting.wavpub.cn/pie/?p=981&x=1", "https://hosting.wavpub.cn/pie/2.mp3", "https://hosting.wavpub.cn@other.test/pie/?p=981"} {
		require.False(t, allowedPage(show, bad))
	}
	first, _ := url.Parse(ep.Input.GUID)
	for _, dst := range []string{"https://other.test/pie/ep236/", "https://hosting.wavpub.cn/", "https://hosting.wavpub.cn/other/ep236/"} {
		u, _ := url.Parse(dst)
		require.Error(t, checkPageRedirect(&http.Request{URL: u}, []*http.Request{{URL: first}}))
	}
	require.Equal(t, SourceConflict, verifyTitle(ep, "别的节目").Source)
	require.Equal(t, SourceNone, verifyTitle(ep, "").Source)
	dir := NewDirectory(nil)
	n := 0
	dir.client.Transport = transportFunc(func(req *http.Request) (*http.Response, error) {
		n++
		if req.URL.Host != WavPubHost {
			return nil, errors.New("unexpected site")
		}
		return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"60"}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for i := 0; i < 2; i++ {
		require.Equal(t, SourceFailed, dir.Lookup(show)(ctx, SourceOfficial, []Target{ep}).ByID[ep.ID].Source)
	}
	require.Equal(t, 1, n)
}

func TestDirectoryConflictStopsFallback(t *testing.T) {
	ep, _, _ := sampleEpisode(245)
	for _, reason := range []error{feed.ErrPublicShowMismatch, errShowMismatch} {
		result := MatchBatch(t.Context(), []Target{ep}, func(_ context.Context, s Source, _ []Target) Candidates {
			if s == SourceApple {
				t.Fatal("冲突后仍查询 Apple")
			}
			if s == SourceXiaoyuzhou {
				return Candidates{Err: reason}
			}
			return Candidates{}
		})
		require.Equal(t, SourceConflict, result[ep.ID].Source)
	}
	d := MatchBatch(t.Context(), []Target{ep}, func(_ context.Context, s Source, _ []Target) Candidates {
		if s == SourceXiaoyuzhou {
			return Candidates{Err: feed.ErrPublicListDenied}
		}
		return Candidates{}
	})[ep.ID]
	require.True(t, d.Permanent)
	require.Equal(t, SourceFailed, d.Source)
}

func TestTimArchiveResume(t *testing.T) {
	const page = "https://tim.blog/2025/02/26/dr-keith-baar/"
	ep := Target{ID: 11833, Title: "#797: Dr. Keith Baar", Input: Input{Content: `<p>Links to everything discussed: <a href="` + page + `">Link</a></p>`}}
	dir := NewDirectory(nil)
	dir.Archive = &ArchiveProgress{}
	stop := errors.New("stop after first page")
	dir.SaveArchive = func() error { return stop }
	var calls []string
	dir.client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "tim.blog", r.URL.Host)
		calls = append(calls, r.URL.Query().Get("page"))
		body := "[" + strings.Repeat("{},", 99) + "{}]"
		if len(calls) > 1 {
			body = `[{"title":{"rendered":"Dr. Keith Baar (#797)"},"link":"` + page + `"}]`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	fetch := dir.Lookup(Show{Feed: timFeed})
	require.ErrorIs(t, fetch(t.Context(), SourceOfficial, []Target{ep}).Err, stop)
	dir.SaveArchive = func() error { return nil }
	got := fetch(t.Context(), SourceOfficial, []Target{ep})
	require.NoError(t, got.Err)
	require.Equal(t, page, got.ByID[ep.ID].URL)
	for _, title := range []string{"#798: Dr. Keith Baar", "#797: Dr Keith Baar"} {
		ep.Title = title
		require.Empty(t, fetch(t.Context(), SourceOfficial, []Target{ep}).ByID[ep.ID].URL)
	}
	ep.Title = "#797: Dr. Keith Baar"
	ep.Input.Content = page
	require.Empty(t, fetch(t.Context(), SourceOfficial, []Target{ep}).ByID[ep.ID].URL)
	require.Equal(t, []string{"1", "2"}, calls)
}
