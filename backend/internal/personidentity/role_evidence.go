package personidentity

import (
	"regexp"
	"strings"
)

// Accept a complete roster entry, not a substring of a longer name or a
// sentence about a different episode. Keep the original span for review.
// Keep automatic inference to short names. Longer spans may include a verb.
var rosterEntry = regexp.MustCompile(`^(?:本期|本集)?(主持人|主播|嘉宾)[：: \t]*([\p{Han}·]{2,4})$`)

func roleClauses(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("，,。、；;\n", r) })
}

func rosterEvidence(notes, name string) (string, identityEvidence) {
	var role string
	var evidence identityEvidence
	for _, part := range roleClauses(notes) {
		prefix, _, _ := strings.Cut(part, "（")
		prefix, _, _ = strings.Cut(prefix, "(")
		entry := strings.TrimSpace(prefix)
		m := rosterEntry.FindStringSubmatch(entry)
		if m == nil || m[2] != name {
			continue
		}
		next := RoleHost
		if m[1] == "嘉宾" {
			next = RoleGuest
		}
		if role != "" && role != next {
			return RoleUnknown, identityEvidence{}
		}
		role, evidence = next, identityEvidence{Source: SourceShowNotes, Quote: entry}
	}
	return role, evidence
}

// Check the surrounding clause as well. A short quote can omit a time
// qualifier, a negation or the last character of another person's name.
func roleSupportedByNotes(notes, quote, name, role string) bool {
	for _, clause := range roleClauses(notes) {
		clause = strings.TrimSpace(clause)
		if !strings.Contains(clause, name) || strings.HasPrefix(clause, "上期") || strings.HasPrefix(clause, "上集") ||
			strings.Contains(clause, "没有邀请") || strings.Contains(clause, "未邀请") {
			continue
		}
		if m := rosterEntry.FindStringSubmatch(clause); m != nil && m[2] != name && strings.HasPrefix(m[2], name) {
			continue
		}
		if quotedRole(clause, quote, name, role) {
			return true
		}
	}
	return false
}

func quotedRole(clause, quote, name, role string) bool {
	for _, part := range roleClauses(quote) {
		before, after, found := strings.Cut(strings.TrimSpace(part), name)
		if !found || !strings.Contains(clause, strings.TrimSpace(part)) {
			continue
		}
		before = strings.TrimRight(before, "：: \t")
		after = strings.TrimSpace(after)
		switch role {
		case RoleHost:
			if strings.HasSuffix(before, "主持人") || strings.HasSuffix(before, "主播") ||
				strings.HasPrefix(after, "担任主持") || strings.HasPrefix(after, "主持") || strings.HasPrefix(after, "是主持人") || strings.HasPrefix(after, "是主播") {
				return true
			}
		case RoleGuest:
			if strings.HasSuffix(before, "嘉宾") || strings.Contains(before, "邀请") ||
				strings.Contains(before, "请来") || strings.HasPrefix(after, "是嘉宾") {
				return true
			}
		}
	}
	return false
}

func roleContradicted(notes, name, role string) bool {
	for _, suffix := range strings.Split(notes, name)[1:] {
		suffix = strings.TrimSpace(suffix)
		if (role == RoleHost && (strings.HasPrefix(suffix, "不是主持人") || strings.HasPrefix(suffix, "不是主播"))) ||
			(role == RoleGuest && strings.HasPrefix(suffix, "不是嘉宾")) {
			return true
		}
	}
	return false
}

func verifyRole(p *identityProposal, notes string) {
	if p.Status != StatusConfirmed {
		return
	}
	role, proof := rosterEvidence(notes, p.Name)
	if role != "" {
		if p.Role != RoleUnknown && p.Role != role && p.RoleEvidence.Source == SourceTranscript {
			role, proof = RoleUnknown, identityEvidence{}
		}
		p.Role, p.RoleEvidence = role, proof
	} else if p.RoleEvidence.Source == SourceShowNotes && !roleSupportedByNotes(notes, p.RoleEvidence.Quote, p.Name, p.Role) {
		p.Role = RoleUnknown
	}
	if p.Role == RoleUnknown || roleContradicted(notes, p.Name, p.Role) {
		p.Role = RoleUnknown
		p.RoleEvidence = identityEvidence{}
	}
}
