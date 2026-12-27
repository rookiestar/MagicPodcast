package originallink

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"magicpodcast/internal/feed"

	"golang.org/x/net/html"
)

//go:embed shows.json
var showData []byte

type Show struct {
	Feed, XYZ, Apple, Wav, Evidence string
	RequireFeed                     bool
}

func VerifiedShows() ([]Show, error) {
	var shows []Show
	err := json.Unmarshal(showData, &shows)
	return shows, err
}

type Directory struct {
	Fetcher *feed.Fetcher
	client  *http.Client
	mu      sync.Mutex
	next    map[string]time.Time
	// SavePage is set only by the offline reviewer. Persist evidence before advancing.
	SavePage    func(Target, Decision) error
	Archive     *ArchiveProgress
	SaveArchive func() error
}

func NewDirectory(f *feed.Fetcher) *Directory {
	return &Directory{Fetcher: f, client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: checkPageRedirect}, next: make(map[string]time.Time)}
}

var errShowMismatch = errors.New("节目订阅地址或编号发生变化")
var errDenied = errors.New("站点明确拒绝访问")
var publisherPath = regexp.MustCompile(`^[0-9]{4}/[0-9]{2}/[0-9]{2}/[^/]+/$`)
var errPageMissing = errors.New("找不到单集页面")
var wavQuery = regexp.MustCompile(`^p=[0-9]+$`)

func checkPageRedirect(req *http.Request, via []*http.Request) error {
	first := via[0].URL
	u := req.URL
	if len(via) > 2 || first.Host != WavPubHost || u.Host != first.Host || u.Scheme != "https" || u.User != nil || !strings.HasPrefix(u.Path, first.Path) || !publisherPath.MatchString(strings.TrimPrefix(u.Path, first.Path)) || u.RawQuery != "" || u.Fragment != "" || strings.Contains(u.Path, "..") || strings.Contains(u.Path, "\\") {
		return fmt.Errorf("%w：跳转目标超出单集路径", errShowMismatch)
	}
	return nil
}

func (d *Directory) read(ctx context.Context, address string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	host := req.URL.Host
	delay := 500 * time.Millisecond
	if host == "itunes.apple.com" {
		delay = 3200 * time.Millisecond
	}
	d.mu.Lock()
	if time.Until(d.next[host]) > delay {
		d.mu.Unlock()
		return nil, errors.New("站点限流")
	}
	start := time.Now()
	if start.Before(d.next[host]) {
		start = d.next[host]
	}
	d.next[host] = start.Add(delay)
	d.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Until(start)):
	}
	d.mu.Lock()
	limited := time.Until(d.next[host]) > delay+time.Second
	d.mu.Unlock()
	if limited {
		return nil, errors.New("站点限流")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || resp.StatusCode == 503 {
		now := time.Now()
		delay, ok := feed.ParseRetryAfter(resp.Header.Get("Retry-After"), now)
		if !ok {
			delay = time.Minute
		}
		until := now.Add(delay)
		d.mu.Lock()
		if until.After(d.next[host]) {
			d.next[host] = until
		}
		d.mu.Unlock()
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, errDenied
	}
	if resp.StatusCode == 404 || resp.StatusCode == 410 {
		return nil, errPageMissing
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if content := resp.Header.Get("Content-Type"); strings.HasPrefix(content, "audio/") || strings.HasPrefix(content, "video/") {
		return nil, errShowMismatch
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("响应超过大小限制")
	}
	return data, err
}

func lookupFailure(err error) Decision {
	switch {
	case errors.Is(err, errShowMismatch), errors.Is(err, feed.ErrPublicShowMismatch):
		return conflict(err.Error())
	case errors.Is(err, errDenied), errors.Is(err, feed.ErrPublicListDenied):
		return Decision{Source: SourceFailed, Reason: err.Error(), Permanent: true}
	default:
		return Decision{Source: SourceFailed, Reason: err.Error()}
	}
}

func (d *Directory) Lookup(show Show) Lookup {
	return func(ctx context.Context, source Source, pending []Target) Candidates {
		switch source {
		case SourceOfficial:
			if show.Feed == timFeed {
				return d.timArchive(ctx, pending)
			}
			out := Candidates{ByID: map[uint]Decision{}}
			titles := map[string]int{}
			for _, t := range pending {
				titles[normalizedTitle(t.Title)]++
			}
			for _, t := range pending {
				if !allowedPage(show, t.Input.GUID) {
					continue
				}
				if titles[normalizedTitle(t.Title)] > 1 {
					out.ByID[t.ID] = conflict("同档重名")
					continue
				}
				data, err := d.read(ctx, t.Input.GUID, 2<<20)
				switch {
				case errors.Is(err, errPageMissing):
					out.ByID[t.ID] = Decision{Source: SourceNone, Reason: "页面已失效"}
				case err != nil:
					out.ByID[t.ID] = lookupFailure(err)
				default:
					out.ByID[t.ID] = verifyTitle(t, pageTitle(data))
				}
				if d.SavePage != nil {
					if err := d.SavePage(t, out.ByID[t.ID]); err != nil {
						return Candidates{Err: err}
					}
				}
			}
			return out
		case SourceXiaoyuzhou:
			if show.XYZ == "" {
				return Candidates{}
			}
			if d.Fetcher == nil {
				return Candidates{Err: errors.New("小宇宙公开列表不可用")}
			}
			result, err := d.Fetcher.FetchXiaoyuzhouPublicList(ctx, show.XYZ)
			if err != nil {
				return Candidates{Err: err}
			}
			return PublicCandidates(show.XYZ, result.PublicReferences)
		case SourceApple:
			if !decimalPathSegment(show.Apple) {
				return Candidates{}
			}
			raw, err := d.read(ctx, "https://itunes.apple.com/lookup?id="+show.Apple+"&country=cn&media=podcast&entity=podcastEpisode&limit=200", 12<<20)
			if err != nil {
				return Candidates{Err: err}
			}
			return appleCandidates(show, raw)
		}
		return Candidates{}
	}
}

func allowedPage(show Show, address string) bool {
	u, e := url.Parse(address)
	return e == nil && u.Scheme == "https" && u.Host == WavPubHost && u.User == nil && u.Fragment == "" && u.RawPath == "" && len(u.Path) > 2 && slices.Contains(strings.Split(show.Wav, ","), u.Path) && wavQuery.MatchString(u.RawQuery)
}

func pageTitle(data []byte) string {
	z := html.NewTokenizer(strings.NewReader(string(data)))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken:
			name, _ := z.TagName()
			if string(name) == "title" && z.Next() == html.TextToken {
				return string(z.Text())
			}
		}
	}
}

func verifyTitle(t Target, title string) Decision {
	actual, expected := normalizedTitle(title), normalizedTitle(t.Title)
	if actual == "" || expected == "" {
		return Decision{Source: SourceNone, Reason: "网页缺少标题"}
	}
	if actual != expected && !strings.HasPrefix(actual, expected+" | ") {
		return conflict("节目方页面标题冲突")
	}
	return Decision{URL: t.Input.GUID, Source: SourceOfficial, Reason: "已核实节目路径、单集标识及最终页面标题"}
}

func PublicCandidates(id string, items []feed.PublicReference) Candidates {
	out := Candidates{ShowID: id}
	for _, e := range items {
		out.Items = append(out.Items, Candidate{ShowID: id, EpisodeID: e.ID, Title: e.Title, Published: e.Published, Duration: e.Duration, Audio: e.Audio, URL: "https://www.xiaoyuzhoufm.com/episode/" + e.ID})
	}
	return out
}

func appleCandidates(show Show, data []byte) Candidates {
	var page struct {
		Results []struct {
			Kind, TrackName, TrackViewURL, EpisodeGUID, EpisodeURL, FeedURL string
			CollectionID, TrackID                                           json.Number
			ReleaseDate                                                     time.Time
		}
	}
	if err := json.Unmarshal(data, &page); err != nil {
		return Candidates{Err: err}
	}
	out := Candidates{ShowID: show.Apple}
	verified := !show.RequireFeed
	for _, e := range page.Results {
		if e.Kind == "podcast" && e.FeedURL == show.Feed && e.CollectionID.String() == show.Apple {
			verified = true
		}
		if e.Kind == "podcast" && (e.CollectionID.String() != show.Apple || (show.RequireFeed && e.FeedURL != "" && e.FeedURL != show.Feed)) {
			return Candidates{Err: errShowMismatch}
		}
		if e.Kind != "podcast-episode" {
			continue
		}
		out.Items = append(out.Items, Candidate{ShowID: e.CollectionID.String(), EpisodeID: e.TrackID.String(), URL: e.TrackViewURL, Title: e.TrackName, GUID: e.EpisodeGUID, Audio: e.EpisodeURL, Published: e.ReleaseDate})
	}
	if !verified {
		return Candidates{Err: errors.New("订阅来源未核实")}
	}
	return out
}
