package originallink

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/width"
)

const (
	SourceOfficial   Source = "official"
	SourceXiaoyuzhou Source = "xiaoyuzhou"
	SourceApple      Source = "apple"
	SourceConflict   Source = "conflict"
	SourceFailed     Source = "failed"
)

// Target describes a stored episode. MatchBatch never edits it.
type Target struct {
	NullLink     bool
	ID           uint
	Input        Input
	Title, Audio string
	Published    time.Time
	Duration     int
}

type Candidate struct {
	ShowID, EpisodeID, URL, GUID, Title, Audio string
	Published                                  time.Time
	Duration                                   int
}

type Candidates struct {
	ShowID string
	Items  []Candidate
	Err    error
	// ByID carries verified publisher pages, direct references and per-row failures.
	ByID map[uint]Decision
}

type Lookup func(context.Context, Source, []Target) Candidates

// MatchBatch resolves one show's gaps. Only unresolved rows reach the next provider.
func MatchBatch(ctx context.Context, targets []Target, lookup Lookup) map[uint]Decision {
	out := make(map[uint]Decision, len(targets))
	pending := make([]Target, 0, len(targets))
	for _, t := range targets {
		if strings.TrimSpace(t.Input.ExistingLink) != "" {
			out[t.ID] = Decision{Source: SourceExisting, Reason: "已有链接，跳过"}
			continue
		}
		d := Resolve(t.Input)
		out[t.ID] = d
		if d.URL == "" {
			pending = append(pending, t)
		}
	}
	rejectSharedLinks(targets, out)
	for _, source := range []Source{SourceOfficial, SourceXiaoyuzhou, SourceApple} {
		if len(pending) == 0 {
			break
		}
		set := lookup(ctx, source, pending)
		next := make([]Target, 0, len(pending))
		for _, t := range pending {
			d := matchSource(t, source, set)
			if d.Source == SourceNone || d.Source == SourceFailed {
				prior := out[t.ID]
				if prior.Source == SourceFailed {
					d.Permanent = prior.Permanent && (d.Source == SourceNone || d.Permanent)
					d.Source = SourceFailed
				}
				d.Reason = prior.Reason + "；" + string(source) + " " + d.Reason
				next = append(next, t)
			}
			out[t.ID] = d
		}
		rejectSharedLinks(targets, out)
		pending = next
	}
	return out
}

func conflict(reason string) Decision { return Decision{Source: SourceConflict, Reason: reason} }

func matchSource(t Target, source Source, set Candidates) Decision {
	if d, ok := set.ByID[t.ID]; ok {
		if d.Source == SourceConflict || d.Source == SourceNone || d.Source == SourceFailed {
			d.URL = ""
			return d
		}
		if d.Source != source || !usableWebURL(d.URL) || d.Reason == "" || source == SourceApple ||
			(source == SourceXiaoyuzhou && !xyzURL.MatchString(d.URL)) {
			return conflict("单集引用与来源不符")
		}
		return d
	}
	if set.Err != nil {
		return lookupFailure(set.Err)
	}
	if source == SourceOfficial || set.ShowID == "" || len(set.Items) == 0 {
		return Decision{Source: SourceNone, Reason: "未找到已验证候选"}
	}
	var hit Decision
	for _, c := range set.Items {
		if !candidateIdentity(t, c, source) {
			continue
		}
		if c.ShowID == "" || c.EpisodeID == "" {
			continue
		}
		if c.ShowID != set.ShowID || !validPlatformURL(source, c) {
			return conflict("节目或单集编号与候选地址冲突")
		}
		if hit.URL != "" {
			return conflict("同一来源存在多个候选")
		}
		reason := "节目、标识、标题、发布时间一致"
		if source == SourceXiaoyuzhou {
			reason = "节目、音频、标题、发布时间、时长一致"
		} else if t.Audio != "" && t.Audio == c.Audio {
			reason += "，音频一致"
		}
		hit = Decision{URL: c.URL, Source: source, Reason: reason}
	}
	if hit.URL == "" {
		return Decision{Source: SourceNone, Reason: "缺少匹配依据或列表未覆盖"}
	}
	return hit
}

func normalizedTitle(s string) string {
	return strings.Join(strings.Fields(norm.NFC.String(width.Fold.String(s))), " ")
}

func candidateIdentity(t Target, c Candidate, source Source) bool {
	if t.Published.IsZero() || c.Published.IsZero() || t.Published.Unix() != c.Published.Unix() {
		return false
	}
	if title := normalizedTitle(t.Title); title == "" || title != normalizedTitle(c.Title) {
		return false
	}
	switch source {
	case SourceXiaoyuzhou:
		return t.Duration > 0 && t.Duration == c.Duration && usableWebURL(t.Audio) && t.Audio == c.Audio
	case SourceApple:
		return strings.TrimSpace(t.Input.GUID) != "" && t.Input.GUID == c.GUID
	}
	return false
}

var xyzURL = regexp.MustCompile(`^https://(www\.|web\.)?xiaoyuzhoufm\.com/episode/([a-f0-9]{24})/?$`)
var applePath = regexp.MustCompile(`^/(?:[a-z]{2}/)?podcast/(?:[^/]+/)?id([0-9]+)/?$`)

func validPlatformURL(source Source, c Candidate) bool {
	if source == SourceXiaoyuzhou {
		parts := xyzURL.FindStringSubmatch(c.URL)
		return parts != nil && parts[2] == c.EpisodeID
	}
	u, err := url.Parse(c.URL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host != "podcasts.apple.com" || u.Fragment != "" {
		return false
	}
	parts := applePath.FindStringSubmatch(u.Path)
	q, err := url.ParseQuery(u.RawQuery)
	return err == nil && parts != nil && parts[1] == c.ShowID && decimalPathSegment(c.EpisodeID) && len(q["i"]) == 1 && q.Get("i") == c.EpisodeID
}

func rejectSharedLinks(targets []Target, out map[uint]Decision) {
	owners := make(map[string]uint)
	for _, t := range targets {
		d := out[t.ID]
		raw := d.URL
		if d.Source == SourceExisting {
			raw = strings.TrimSpace(t.Input.ExistingLink)
		}
		if raw == "" {
			continue
		}
		key := raw
		if u, err := url.Parse(raw); err == nil {
			if parts := xyzURL.FindStringSubmatch("https://" + strings.ToLower(u.Hostname()) + u.Path); parts != nil {
				key = "xyz:" + parts[2]
			} else if strings.EqualFold(u.Hostname(), "podcasts.apple.com") && u.Query().Get("i") != "" {
				key = "apple:" + u.Query().Get("i")
			}
		}
		prev, ok := owners[key]
		if !ok {
			owners[key] = t.ID
			continue
		}
		if prev != t.ID {
			for _, id := range []uint{prev, t.ID} {
				if out[id].Source != SourceExisting {
					out[id] = conflict(fmt.Sprintf("同一单集页关联多条记录 %d、%d", prev, t.ID))
				}
			}
		}
	}
}

// RejectSharedRecords checks the entire frozen plan before any show is written.
// Different shows may carry links to the same syndicated episode.
func RejectSharedRecords(rows []Record) {
	targets := make([]Target, len(rows))
	decisions := make(map[uint]Decision, len(rows))
	for i, r := range rows {
		targets[i].ID = r.EpisodeID
		decisions[r.EpisodeID] = r.Decision
	}
	rejectSharedLinks(targets, decisions)
	for i, r := range rows {
		rows[i].Decision = decisions[r.EpisodeID]
	}
}
