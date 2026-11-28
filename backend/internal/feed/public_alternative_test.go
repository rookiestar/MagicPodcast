package feed

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAlternativePublicAddressAllowsPublicCDNAndRejectsPrivateTargets(t *testing.T) {
	for _, address := range []string{
		"https://d3ctxlq1ktw2nl.cloudfront.net/audio.m4a",
		"https://media.xyzcdn.net/audio",
		"http://www.ximalaya.com/album/1.xml",
	} {
		require.True(t, IsPublicAlternativeURL(address), address)
	}
	for _, address := range []string{
		"http://localhost/audio", "http://127.0.0.1/audio", "http://[::1]/",
		"http://198.18.0.62/audio", "http://10.0.0.1/", "http://foo.internal/",
		"https://foo.example.org:8888/rss", "https://user@foo.example.org/rss",
		"https://feed.xyzfm.space/original", "https://feed.xyzfm.space./original",
	} {
		require.False(t, IsPublicAlternativeURL(address), address)
	}
}
