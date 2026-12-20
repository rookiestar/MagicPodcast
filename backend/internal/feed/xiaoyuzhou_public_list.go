package feed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mmcdole/gofeed"
	ext "github.com/mmcdole/gofeed/extensions"
)

const (
	xiaoyuzhouPublicOrigin = "https://www.xiaoyuzhoufm.com"
	maxPublicListBytes     = 4 << 20
)

var (
	publicPageData = regexp.MustCompile(`(?is)<script[^>]*\bid="__NEXT_DATA__"[^>]*>(.*?)</script>`)
	publicXYZID    = regexp.MustCompile(`^[a-f0-9]{24}$`)
)

type xyzPublicEpisode struct {
	ID          string    `json:"eid"`
	PodcastID   string    `json:"pid"`
	Title       string    `json:"title"`
	Status      string    `json:"status"`
	PayType     string    `json:"payType"`
	Private     *bool     `json:"isPrivateMedia"`
	Published   time.Time `json:"pubDate"`
	Duration    int       `json:"duration"`
	Description string    `json:"description"`
	Image       struct {
		URL string `json:"picUrl"`
	}
	Enclosure struct{ URL string }
	Media     struct {
		Size int64
		MIME string `json:"mimeType"`
	}
	CoPodcasts []struct {
		ID string `json:"pid"`
	}
}

// FetchXiaoyuzhouPublicList reads the recent episodes rendered on the public
// podcast page. It shares the existing domain queue and robots admission
// without writing public HTML to the RSS cache.
func (f *Fetcher) FetchXiaoyuzhouPublicList(ctx context.Context, podcastID string) (*FetchResult, error) {
	if !publicXYZID.MatchString(podcastID) {
		return nil, fmt.Errorf("invalid Xiaoyuzhou podcast ID")
	}
	rawURL := xiaoyuzhouPublicOrigin + "/podcast/" + podcastID
	observation := &FetchResult{Access: newPrimaryAccessOutcome(rawURL)}
	access := &observation.Access
	access.SourceType = AccessSourceAlternative
	access.EgressID = f.configuredEgressLabel()
	defer recordAttempt(ctx, observation)
	if !f.checkRobots(ctx, rawURL).Allowed {
		access.ErrorCategory = ErrorCategoryPolicyRejected
		return nil, fmt.Errorf("Xiaoyuzhou public page disallowed by robots.txt")
	}
	release, err := f.coordinator.AcquireDomainSlot(ctx, rawURL)
	if err != nil {
		access.ErrorCategory = publicListRequestCategory(err)
		return nil, err
	}
	defer release()
	requestCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		access.ErrorCategory = ErrorCategoryInvalidRequest
		return nil, err
	}
	request.Header.Set("Accept", "text/html")
	request.Header.Set("User-Agent", f.httpConfig.UserAgent)
	client := *f.httpClient
	client.CheckRedirect = func(redirect *http.Request, via []*http.Request) error {
		if len(via) >= 3 || redirect.URL.Scheme != "https" || redirect.URL.Host != request.URL.Host ||
			strings.TrimSuffix(redirect.URL.Path, "/") != request.URL.Path || redirect.URL.User != nil {
			return http.ErrUseLastResponse
		}
		return nil
	}
	var phase FailurePhase
	request = request.WithContext(httptrace.WithClientTrace(requestCtx, newFeedFetchTrace(&phase)))
	started := time.Now()
	defer func() {
		access.ResponseTimeMs = int(time.Since(started).Milliseconds())
		if access.ErrorCategory != ErrorCategoryNone {
			access.FailurePhase = phase
		}
	}()
	response, err := client.Do(request)
	if err != nil {
		f.coordinator.ObserveDomainProbe(rawURL, 0, err)
		access.ErrorCategory = publicListRequestCategory(err)
		return nil, err
	}
	defer response.Body.Close()
	phase = FailurePhaseResponseHeader
	access.HTTPStatus = &response.StatusCode
	access.RetryAfter = response.Header.Get("Retry-After")
	if response.StatusCode != http.StatusOK {
		f.coordinator.ObserveDomainProbe(rawURL, response.StatusCode, nil)
		access.ErrorCategory = errorCategoryForStatus(response.StatusCode)
		return nil, fmt.Errorf("Xiaoyuzhou public page returned HTTP %d", response.StatusCode)
	}
	phase = FailurePhaseBodyRead
	body, err := io.ReadAll(io.LimitReader(response.Body, maxPublicListBytes+1))
	access.ResponseBytes = int64(len(body))
	f.coordinator.ObserveDomainProbe(rawURL, response.StatusCode, err)
	if err != nil {
		access.ErrorCategory = publicListRequestCategory(err)
		return nil, err
	}
	access.ErrorCategory = ErrorCategoryParse
	if len(body) > maxPublicListBytes {
		return nil, fmt.Errorf("Xiaoyuzhou public page exceeded size limit")
	}
	parsed, err := parseXiaoyuzhouPublicList(body, podcastID)
	if err != nil {
		return nil, err
	}
	access.IdentityVerification = IdentityVerificationVerifiedMetadata
	access.ErrorCategory = ErrorCategoryNone
	access.Freshness = FreshnessLive
	retrieved := time.Now()
	access.RetrievedAt = &retrieved
	observation.Feed = parsed
	return observation, nil
}

func publicListRequestCategory(err error) ErrorCategory {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return ErrorCategoryTimeout
	case errors.Is(err, context.Canceled):
		return ErrorCategoryCancelled
	default:
		return ErrorCategoryNetwork
	}
}

func parseXiaoyuzhouPublicList(body []byte, podcastID string) (*gofeed.Feed, error) {
	data := publicPageData.FindSubmatch(body)
	if len(data) != 2 {
		return nil, fmt.Errorf("Xiaoyuzhou public page has no episode data")
	}
	var page struct {
		Props struct {
			PageProps struct {
				Podcast struct {
					ID           string `json:"pid"`
					Title        string
					Author       string
					Status       string
					EpisodeCount *int `json:"episodeCount"`
					Episodes     []xyzPublicEpisode
				}
			}
		}
	}
	if err := json.Unmarshal(data[1], &page); err != nil {
		return nil, fmt.Errorf("decode Xiaoyuzhou public list: %w", err)
	}
	show := page.Props.PageProps.Podcast
	if show.ID != podcastID || show.Title == "" || show.Status != "NORMAL" || show.Episodes == nil {
		return nil, fmt.Errorf("Xiaoyuzhou public list did not verify the requested show")
	}
	result := &gofeed.Feed{Title: show.Title}
	if show.Author != "" {
		result.Author = &gofeed.Person{Name: show.Author}
	}
	seen := make(map[string]bool)
	for _, episode := range show.Episodes {
		if seen[episode.ID] {
			continue
		}
		if item := episode.feedItem(podcastID); item != nil {
			result.Items = append(result.Items, item)
			seen[episode.ID] = true
		}
	}
	if show.EpisodeCount != nil && *show.EpisodeCount == len(result.Items) && len(show.Episodes) == len(result.Items) {
		result.Custom = map[string]string{"xyz_complete": "true"}
	}
	sort.SliceStable(result.Items, func(i, j int) bool {
		return result.Items[i].PublishedParsed.After(*result.Items[j].PublishedParsed)
	})
	return result, nil
}

func (episode xyzPublicEpisode) feedItem(podcastID string) *gofeed.Item {
	if episode.Status != "NORMAL" || episode.PayType != "FREE" || episode.Private == nil || *episode.Private ||
		!publicXYZID.MatchString(episode.ID) || !publicXYZID.MatchString(episode.PodcastID) ||
		strings.TrimSpace(episode.Title) == "" || episode.Published.IsZero() {
		return nil
	}
	guid := episode.ID
	if episode.PodcastID != podcastID {
		credited := false
		for _, show := range episode.CoPodcasts {
			if show.ID == podcastID {
				credited = true
				break
			}
		}
		if !credited {
			return nil
		}
		guid = XiaoyuzhouCoProductionGUID(podcastID, episode.ID)
	}
	media, err := url.Parse(episode.Enclosure.URL)
	if err != nil || media.Scheme != "https" || media.Host != "media.xyzcdn.net" || media.User != nil ||
		media.Path == "" || media.RawQuery != "" || !strings.HasPrefix(episode.Media.MIME, "audio/") {
		return nil
	}
	item := &gofeed.Item{
		GUID:            guid,
		Link:            xiaoyuzhouPublicOrigin + "/episode/" + episode.ID,
		Title:           episode.Title,
		PublishedParsed: &episode.Published,
		// The listing's HTML notes can end in the middle of an element.
		Description: episode.Description,
		Enclosures: []*gofeed.Enclosure{{
			URL: media.String(), Type: episode.Media.MIME, Length: strconv.FormatInt(episode.Media.Size, 10),
		}},
		ITunesExt: &ext.ITunesItemExtension{Duration: strconv.Itoa(episode.Duration)},
	}
	if episode.Image.URL != "" {
		item.Image = &gofeed.Image{URL: episode.Image.URL}
	}
	return item
}

// XiaoyuzhouCoProductionGUID identifies a credited show listing without using
// the original publisher's globally unique RSS GUID.
func XiaoyuzhouCoProductionGUID(podcastID, episodeID string) string {
	return "xiaoyuzhoufm:co:" + podcastID + ":" + episodeID
}
