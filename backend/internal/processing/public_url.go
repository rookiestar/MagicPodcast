package processing

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

const (
	maxNestedURLDepth  = 4
	maxURLDecodePasses = 8
)

var (
	httpURLPattern           = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
	schemeRelativeURLPattern = regexp.MustCompile(`(?i)(?:^|[\s=("''])//[^\s<>"']+`)
	legacyIPv4HostPattern    = regexp.MustCompile(`(?i)^(?:0x[0-9a-f]+|[0-9]+)(?:\.(?:0x[0-9a-f]+|[0-9]+)){0,3}$`)
)

func validateSafeHTTPURL(raw string) error {
	return validateSafeHTTPURLDepth(raw, 0)
}

func validateSafeHTTPURLDepth(raw string, depth int) error {
	if depth > maxNestedURLDepth {
		return fmt.Errorf("URL nesting exceeds the safety limit")
	}
	raw = strings.TrimSpace(raw)
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return fmt.Errorf("URL must be valid")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if (scheme != "http" && scheme != "https") ||
		parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("URL must be HTTP(S) without credentials")
	}
	hostname := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if hostname == "" ||
		hostname == "localhost" ||
		strings.HasSuffix(hostname, ".localhost") ||
		strings.HasSuffix(hostname, ".local") ||
		strings.HasSuffix(hostname, ".internal") ||
		strings.HasSuffix(hostname, ".home.arpa") {
		return fmt.Errorf("URL host must be public")
	}
	if address, parseErr := netip.ParseAddr(hostname); parseErr == nil {
		if !address.IsGlobalUnicast() ||
			address.IsPrivate() ||
			address.IsLoopback() ||
			address.IsLinkLocalUnicast() ||
			address.IsLinkLocalMulticast() ||
			address.IsUnspecified() {
			return fmt.Errorf("URL address must be public")
		}
	} else if legacyIPv4HostPattern.MatchString(hostname) {
		return fmt.Errorf("URL host uses a non-canonical numeric address")
	}
	for _, privateHost := range []string{
		"feishu.cn",
		"larkoffice.com",
		"larksuite.com",
	} {
		if hostname == privateHost || strings.HasSuffix(hostname, "."+privateHost) {
			return fmt.Errorf("URL host may expose a Feishu token")
		}
	}
	query, err := url.ParseQuery(parsed.RawQuery)
	if err != nil {
		return fmt.Errorf("URL query must be valid")
	}
	for key, values := range query {
		if sensitiveURLKey(key) {
			return fmt.Errorf("URL query contains credentials")
		}
		for _, value := range values {
			if err := validateNestedHTTPURLs(value, depth+1); err != nil {
				return err
			}
		}
	}
	if parsed.Fragment != "" {
		if err := validateNestedHTTPURLs(parsed.Fragment, depth+1); err != nil {
			return err
		}
		fragment, err := url.ParseQuery(parsed.Fragment)
		if err != nil {
			return fmt.Errorf("URL fragment must be valid")
		}
		for key, values := range fragment {
			if sensitiveURLKey(key) {
				return fmt.Errorf("URL fragment contains credentials")
			}
			for _, value := range values {
				if err := validateNestedHTTPURLs(value, depth+1); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateNestedHTTPURLs(value string, depth int) error {
	decodedValues := []string{value}
	for range maxURLDecodePasses {
		decoded, err := url.QueryUnescape(decodedValues[len(decodedValues)-1])
		if err != nil {
			return fmt.Errorf("nested URL encoding must be valid")
		}
		if decoded == decodedValues[len(decodedValues)-1] {
			break
		}
		decodedValues = append(decodedValues, decoded)
	}
	lastDecoded := decodedValues[len(decodedValues)-1]
	if decoded, err := url.QueryUnescape(lastDecoded); err != nil {
		return fmt.Errorf("nested URL encoding must be valid")
	} else if decoded != lastDecoded {
		return fmt.Errorf("nested URL encoding exceeds the safety limit")
	}
	for _, decoded := range decodedValues {
		for _, raw := range httpURLPattern.FindAllString(decoded, -1) {
			candidate := strings.TrimRight(raw, ".,;:!?)]}")
			if err := validateSafeHTTPURLDepth(candidate, depth); err != nil {
				return fmt.Errorf("nested URL is unsafe: %w", err)
			}
		}
		for _, raw := range schemeRelativeURLPattern.FindAllString(decoded, -1) {
			candidate := strings.TrimLeft(raw, " \t\r\n=(\"'")
			candidate = strings.TrimRight(candidate, ".,;:!?)]}")
			if err := validateSafeHTTPURLDepth("https:"+candidate, depth); err != nil {
				return fmt.Errorf("nested URL is unsafe: %w", err)
			}
		}
	}
	return nil
}

func sensitiveURLKey(key string) bool {
	normalized := strings.ToLower(strings.TrimSpace(key))
	if strings.HasPrefix(normalized, "x-amz-") ||
		strings.HasPrefix(normalized, "x-goog-") {
		return true
	}
	compact := strings.Map(func(character rune) rune {
		if character >= 'a' && character <= 'z' {
			return character
		}
		return -1
	}, normalized)
	for _, marker := range []string{
		"accesstoken", "apikey", "accesskey", "signature", "credential",
		"password", "sessionid", "authkey",
	} {
		if strings.Contains(compact, marker) {
			return true
		}
	}
	parts := strings.FieldsFunc(normalized, func(character rune) bool {
		return character < 'a' || character > 'z'
	})
	for _, part := range parts {
		switch part {
		case "token", "key", "secret", "signature", "sig", "auth",
			"authorization", "credential", "password", "passwd", "cookie",
			"session", "jwt":
			return true
		}
	}
	return false
}
