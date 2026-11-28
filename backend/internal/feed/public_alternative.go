package feed

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

// NewPublicAlternativeFetcher applies a public-network boundary to
// automatically discovered destinations, including robots and redirects.
func NewPublicAlternativeFetcher(coordinator *Coordinator) *Fetcher {
	fetcher := NewFetcherWithCoordinator(30*time.Second, coordinator)
	transport := newFeedHTTPTransport(fetcher.httpConfig)
	dialer := &net.Dialer{Timeout: fetcher.httpConfig.ConnectTimeout}
	systemTunnel := hasSyntheticDNSInterface()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || (port != "80" && port != "443") {
			return nil, ErrFeedUnsafeRedirect
		}
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		var dialErr error = ErrFeedUnsafeRedirect
		for _, address := range addresses {
			ip := address.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() ||
				netip.MustParsePrefix("100.64.0.0/10").Contains(ip) ||
				(syntheticDNSRange.Contains(ip) && (!systemTunnel || !isPublicDNSName(host))) ||
				netip.MustParsePrefix("192.0.0.0/24").Contains(ip) ||
				netip.MustParsePrefix("240.0.0.0/4").Contains(ip) ||
				netip.MustParsePrefix("64:ff9b::/96").Contains(ip) ||
				netip.MustParsePrefix("2002::/16").Contains(ip) {
				continue
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			dialErr = err
		}
		return nil, dialErr
	}
	fetcher.httpClient.Transport = transport
	fetcher.httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if !IsPublicAlternativeURL(req.URL.String()) {
			return ErrFeedUnsafeRedirect
		}
		return feedRedirectPolicy(req, via)
	}
	return fetcher
}

func IsPublicAlternativeURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") &&
		u.User == nil && u.Hostname() != "" && u.Port() == "" &&
		strings.TrimSuffix(TargetDomain(raw), ".") != XiaoyuzhouFeedDomain && isPublicDNSName(u.Hostname())
}

var syntheticDNSRange = netip.MustParsePrefix("198.18.0.0/15")

func isPublicDNSName(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	_, literal := netip.ParseAddr(host)
	if literal == nil {
		return false
	}
	dot := strings.LastIndexByte(host, '.')
	if dot <= 0 {
		return false
	}
	_, icann := publicsuffix.PublicSuffix(host[dot+1:])
	return icann
}

// Some hosts use an OS-managed tunnel that resolves public DNS names to a
// virtual address. Only accept that range for DNS answers when the system
// actually has a point-to-point interface allocated from the same range.
// Direct IP URLs and resolved private addresses remain ineligible.
func hasSyntheticDNSInterface() bool {
	interfaces, _ := net.Interfaces()
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagPointToPoint == 0 {
			continue
		}
		addresses, _ := iface.Addrs()
		for _, address := range addresses {
			prefix, err := netip.ParsePrefix(address.String())
			if err == nil && syntheticDNSRange.Contains(prefix.Addr()) {
				return true
			}
		}
	}
	return false
}

func (f *Fetcher) FetchPublicAlternative(ctx context.Context, raw string) (*FetchResult, error) {
	if !IsPublicAlternativeURL(raw) {
		return nil, fmt.Errorf("invalid public alternative address: %w", ErrFeedUnsafeRedirect)
	}
	return f.FetchFeedWithContextDetailedAsSource(ctx, raw, AccessSourceAlternative)
}

// CheckPublicAudio reads a small prefix. Callers separately verify the public
// full-episode listing and reject previews before probing media.
func (f *Fetcher) CheckPublicAudio(ctx context.Context, address string) error {
	if !IsPublicAlternativeURL(address) {
		return ErrFeedUnsafeRedirect
	}
	if !f.checkRobots(ctx, address).Allowed {
		return fmt.Errorf("public audio path disallowed")
	}
	release, err := f.coordinator.AcquireDomainSlot(ctx, address)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", f.userAgent())
	req.Header.Set("Range", "bytes=0-2047")
	response, err := f.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if (response.StatusCode != http.StatusOK && response.StatusCode != http.StatusPartialContent) ||
		!strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "audio/") {
		return fmt.Errorf("public audio unavailable")
	}
	var prefix [64]byte
	if _, err := io.ReadFull(response.Body, prefix[:]); err != nil {
		return fmt.Errorf("read public audio prefix: %w", err)
	}
	return nil
}

// DiscoverWebsiteRSS reads publisher-declared feed links from a public
// website's HTML head. The caller still checks the candidate's show identity.
func (f *Fetcher) DiscoverWebsiteRSS(ctx context.Context, address string) []string {
	if !IsPublicAlternativeURL(address) || TargetDomain(address) == XiaoyuzhouWebDomain {
		return nil
	}
	if !f.checkRobots(ctx, address).Allowed {
		return nil
	}
	release, err := f.coordinator.AcquireDomainSlot(ctx, address)
	if err != nil {
		return nil
	}
	defer release()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil
	}
	request.Header.Set("Accept", "text/html")
	request.Header.Set("User-Agent", f.userAgent())
	response, err := f.httpClient.Do(request)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/html") {
		return nil
	}
	tokens := html.NewTokenizer(io.LimitReader(response.Body, 256<<10))
	var urls []string
	for len(urls) < 3 {
		switch tokens.Next() {
		case html.ErrorToken:
			return urls
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokens.Token()
			if token.Data == "body" {
				return urls
			}
			if token.Data != "link" {
				continue
			}
			fields := make(map[string]string, len(token.Attr))
			for _, attr := range token.Attr {
				fields[attr.Key] = strings.TrimSpace(attr.Val)
			}
			if !slices.Contains(strings.Fields(strings.ToLower(fields["rel"])), "alternate") ||
				(fields["type"] != "application/rss+xml" && fields["type"] != "application/atom+xml") ||
				fields["href"] == "" {
				continue
			}
			candidate, err := response.Request.URL.Parse(fields["href"])
			if err == nil && IsPublicAlternativeURL(candidate.String()) {
				urls = append(urls, candidate.String())
			}
		}
	}
	return urls
}
