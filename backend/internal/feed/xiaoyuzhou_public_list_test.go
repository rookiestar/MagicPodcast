package feed

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const publicListTestID = "5e285856418a84a04627b7be"

func TestFetchXiaoyuzhouPublicList(t *testing.T) {
	const episode = `"eid":"6b02d28377e5b18a33310446","pid":"5e285856418a84a04627b7be",
		"title":"Verified episode","status":"NORMAL","payType":"FREE","isPrivateMedia":false,
		"pubDate":"2026-11-27T00:00:00.000Z","duration":3457,
		"enclosure":{"url":"https://media.xyzcdn.net/public.m4a"},
		"media":{"size":55961630,"mimeType":"audio/mp4"}`
	paid := strings.Replace(episode, "FREE", "PAY_EPISODE", 1)
	paid = strings.Replace(paid, "6b02d28377e5b18a33310446", "6b02f0cb6f7bbb70cd59449a", 1)
	private := strings.Replace(episode, "false", "true", 1)
	private = strings.Replace(private, "6b02d28377e5b18a33310446", "6b02f0cb6f7bbb70cd59449b", 1)
	unrelated := strings.Replace(episode, publicListTestID, "6543750424e7ad2107e8b0b5", 1)
	unrelated = strings.Replace(unrelated, "6b02d28377e5b18a33310446", "6b0747fad234c4df10071d7a", 1)
	coProduction := unrelated + `,"coPodcasts":[{"pid":"` + publicListTestID + `"}]`
	body := fmt.Sprintf(`<script id="__NEXT_DATA__" type="application/json">{
		"props":{"pageProps":{"podcast":{"pid":"%s","status":"NORMAL","title":"Sample",
		"episodes":[{%s},{%s},{%s},{%s},{%s}]}}}}</script>`, publicListTestID, episode, paid, private, unrelated, coProduction)
	fetcher := NewFetcherWithCoordinator(0, nil)
	var blocked bool
	fetcher.httpClient.Transport = feedTestTransport(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "www.xiaoyuzhoufm.com", req.URL.Host)
		response := &http.Response{Request: req, Header: make(http.Header), StatusCode: http.StatusOK}
		if req.URL.Path == "/robots.txt" {
			content := "User-agent: *\nDisallow: /www\n"
			if blocked {
				content = "User-agent: *\nDisallow: /podcast\n"
			}
			response.Body = io.NopCloser(strings.NewReader(content))
			return response, nil
		}
		require.Equal(t, "/podcast/"+publicListTestID, req.URL.Path)
		require.Equal(t, "text/html", req.Header.Get("Accept"))
		require.Empty(t, req.Header.Get("Cookie"))
		response.Body = io.NopCloser(strings.NewReader(body))
		return response, nil
	})
	recorder := &AttemptCollector{}
	ctx := WithAttemptRecorder(t.Context(), recorder.Record)
	result, err := fetcher.FetchXiaoyuzhouPublicList(ctx, publicListTestID)
	require.NoError(t, err)
	require.Equal(t, AccessSourceAlternative, result.Access.SourceType)
	require.Len(t, result.Feed.Items, 2)
	external := strings.Replace(body, "https://media.xyzcdn.net/public.m4a", "https://tk.wavpub.com/audio.m4a?token=public", 1)
	var refs []PublicReference
	parsed, err := parsePublicReferences([]byte(external), publicListTestID, &refs)
	require.NoError(t, err)
	require.Len(t, refs, 1)
	require.Equal(t, "https://tk.wavpub.com/audio.m4a?token=public", refs[0].Audio)
	require.Len(t, parsed.Items, 1)
	require.NotEqual(t, refs[0].Audio, parsed.Items[0].Enclosures[0].URL)
	require.Equal(t, "6b02d28377e5b18a33310446", result.Feed.Items[0].GUID)
	require.Equal(t, "3457", result.Feed.Items[0].ITunesExt.Duration)
	require.Equal(t, XiaoyuzhouCoProductionGUID(publicListTestID, "6b0747fad234c4df10071d7a"), result.Feed.Items[1].GUID)
	require.Empty(t, result.RawContent)
	require.Len(t, recorder.Outcomes(), 1)
	require.Equal(t, result.Access, recorder.Outcomes()[0])

	_, err = parsePublicReferences([]byte(body), "6543750424e7ad2107e8b0b5", nil)
	require.ErrorIs(t, err, ErrPublicShowMismatch)
	_, err = parsePublicReferences([]byte("<html>Login required</html>"), publicListTestID, nil)
	require.Error(t, err)

	blocked = true
	fetcher.robotsGate = NewRobotsGate(fetcher.httpConfig.UserAgent, fetcher.fetchRobotsTXT)
	_, err = fetcher.FetchXiaoyuzhouPublicList(ctx, publicListTestID)
	require.ErrorContains(t, err, "robots.txt")
	require.Len(t, recorder.Outcomes(), 2)
	require.Equal(t, ErrorCategoryPolicyRejected, recorder.Outcomes()[1].ErrorCategory)
	require.Nil(t, recorder.Outcomes()[1].HTTPStatus)
}
