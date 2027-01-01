package experts

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
)

const (
	trackScanned   = "scanned"
	trackReview    = "review"
	trackConflict  = "conflict"
	trackDeferred  = "deferred"
	trackRejected  = "rejected"
	trackVerified  = "verified"
	trackConfirmed = "confirmed"
	trackFailed    = "failed"
	trackRunning   = "running"
)

type trackingSeed struct {
	ID, EpisodeID, PersonID, PodcastID uint
	Name, Anchor                       string
}

type trackingProfile struct {
	ExpertID uint
	Names    map[string]bool
	Seeds    []trackingSeed
}

func (p trackingProfile) matches(names ...string) bool {
	for _, name := range names {
		if p.Names[strings.ToLower(strings.TrimSpace(name))] {
			return true
		}
	}
	return false
}

func (p trackingProfile) relevant(ep trackingEpisode, fragments []pi.AttributionView) bool {
	for _, seed := range p.Seeds {
		if seed.PodcastID == ep.PodcastID {
			return true
		}
	}
	for name := range p.Names {
		if strings.Contains(strings.ToLower(ep.Title+" "+ep.ShowNotes), name) {
			return true
		}
		for _, a := range fragments {
			if strings.Contains(strings.ToLower(a.Text), name) {
				return true
			}
		}
	}
	return false
}

type trackingDecision struct {
	PersonID                             uint
	Name, Role, Speaker, Reason, Warning string
	Version, SpeechDigest                string
	Orders                               []int
	// Existing means that the speech belongs to a user-confirmed local
	// person. Never substitute a system proposal for that source of truth.
	Existing bool
	// 移出后由用户主动重新选择的待办允许在档案内处理。
	Reopened bool `json:",omitempty"`
	// 用户留在档案中的待办不允许后台扫描替换为自动收录。
	SelectedForReview bool `json:",omitempty"`
}

func awaitingManualDecision(row models.ExpertTracking) bool {
	switch row.Status {
	case trackReview, trackDeferred, trackConflict:
		return decisionOf(row).SelectedForReview
	}
	return false
}

func trackingDigest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (d trackingDecision) encode() string {
	b, _ := json.Marshal(d)
	return string(b)
}

func decisionOf(row models.ExpertTracking) trackingDecision {
	var d trackingDecision
	_ = json.Unmarshal([]byte(row.Decision), &d)
	return d
}

// Resolve exactly the reviewed labels, orders and version. A new manual
// attribution, speaker split, exclusion or text edit closes this path immediately.
func (d trackingDecision) resolve(view pi.EpisodePeople) []pi.AttributionFact {
	if d.PersonID == 0 || d.Version == "" || d.Version != view.SourceVersion ||
		len(d.Orders) == 0 || view.SplitSpeakers[d.Speaker] {
		return nil
	}
	for _, excluded := range view.ExcludedPeople {
		if excluded.ID == d.PersonID || excluded.DisplayName == d.Name {
			return nil
		}
	}
	byOrder := map[int]pi.AttributionView{}
	for _, a := range view.Attributions {
		if a.SourceKind == pi.SourceTranscript && a.SourceVersion == d.Version {
			byOrder[a.FragmentOrder] = a
		}
	}
	out := make([]pi.AttributionFact, 0, len(d.Orders))
	last := -1
	for _, order := range d.Orders {
		a, ok := byOrder[order]
		if !ok || order <= last || strings.TrimSpace(a.Text) == "" || a.Status == pi.StatusRejected {
			return nil
		}
		if d.Existing {
			if !a.UserConfirmed || a.PersonID == nil || *a.PersonID != d.PersonID || a.Status != pi.StatusConfirmed ||
				view.SplitSpeakers[a.SpeakerLabel] || view.SpeakerExceptions[order] {
				return nil
			}
		} else if a.SpeakerLabel != d.Speaker || a.UserConfirmed || a.PersonID != nil || view.SpeakerExceptions[order] {
			return nil
		}
		last = order
		out = append(out, pi.AttributionFact{EpisodeID: view.EpisodeID, PersonID: &d.PersonID,
			SourceKind: pi.SourceTranscript, SourceVersion: d.Version, FragmentOrder: order,
			SpeakerLabel: a.SpeakerLabel, StartMS: a.StartMS, Text: a.Text, Status: pi.StatusConfirmed, Current: true})
	}
	if d.SpeechDigest != "" && d.SpeechDigest != trackingDigest(out) {
		return nil
	}
	return out
}

func conflictDecision(d trackingDecision, message string) (string, trackingDecision) {
	d.Warning = message
	return trackConflict, d
}

func decideTracking(p trackingProfile, view pi.EpisodePeople, matches []pi.ReviewMatch) (string, trackingDecision) {
	d := trackingDecision{Version: view.SourceVersion}
	if len(p.Seeds) == 0 {
		return trackScanned, d
	}
	for _, x := range view.ExcludedPeople {
		if p.matches(x.DisplayName) {
			return trackScanned, d
		}
		for _, s := range p.Seeds {
			if s.PersonID == x.ID {
				return trackScanned, d
			}
		}
	}
	var known []pi.PersonView
	for _, person := range view.People {
		if person.Status != pi.StatusConfirmed {
			continue
		}
		match := p.matches(person.DisplayName)
		for _, s := range p.Seeds {
			match = match || s.PersonID == person.ID
		}
		if match {
			known = append(known, person)
		}
	}
	if len(known) > 1 {
		return conflictDecision(d, "本集有多位同名人物，请逐一核对。")
	}
	if len(known) == 1 {
		x := known[0]
		d.Existing, d.PersonID, d.Name, d.Role = true, x.ID, x.DisplayName, x.Role
		for _, a := range view.Attributions {
			if a.UserConfirmed && a.PersonID != nil && *a.PersonID == x.ID && a.Status == pi.StatusConfirmed {
				d.Orders = append(d.Orders, a.FragmentOrder)
			}
		}
		facts := d.resolve(view)
		if len(facts) == 0 {
			return conflictDecision(d, "人物已确认，尚无可核对的本人发言。")
		}
		d.SpeechDigest = trackingDigest(facts)
		for _, seed := range p.Seeds {
			if seed.PersonID == x.ID {
				d.Reason = "本集的人物和发言已由你确认，与建档人物编号一致。"
				return trackConfirmed, d
			}
		}
		d.Reason = "本集发言已确认，名字与档案相符。"
		d.Warning = "人物编号不同，请核对是否为同一人。"
		return trackReview, d
	}
	var found []pi.ReviewMatch
	for _, m := range matches {
		match := p.matches(m.DisplayName, m.OriginalName) || p.matches(m.Aliases...)
		if m.Relation != nil {
			for _, c := range m.Relation.Candidates {
				match = match || p.matches(c.DisplayName)
			}
		}
		if match {
			found = append(found, m)
		}
	}
	if len(found) == 0 {
		return trackScanned, d
	}
	m := found[0]
	d.Name, d.Role, d.Speaker, d.Orders = m.DisplayName, m.Role, m.SpeakerLabel, m.Orders
	d.PersonID = p.Seeds[0].PersonID
	if len(found) > 1 || m.Applied || m.SpeakerLabel == "" || m.Relation == nil || len(m.Relation.Candidates) != 1 {
		return conflictDecision(d, "同名、多个说话人或发言范围不明确，请在单集内核对。")
	}
	c := m.Relation.Candidates[0]
	d.Reason = m.Relation.Reason
	if !p.matches(c.DisplayName) || m.DisplayName != c.DisplayName ||
		(m.OriginalName != "" && m.OriginalName != m.DisplayName) || m.PersonID != 0 && m.PersonID != d.PersonID {
		return conflictDecision(d, "候选姓名或身份与当前记录不一致。")
	}
	if len(c.CounterEvidence) > 0 {
		return conflictDecision(d, "存在反证："+c.CounterEvidence[0].Quote)
	}
	if m.Relation.State != "direct" && m.Relation.State != "inferred" {
		return conflictDecision(d, "出场依据有冲突或尚未通过核对。")
	}
	anchor := pi.TrackingAnchor(c.DisplayName, c.EvidenceLocator)
	anchored := false
	for _, seed := range p.Seeds {
		if anchor != "" && anchor == seed.Anchor && seed.Name == c.DisplayName {
			d.PersonID, anchored = seed.PersonID, true
			break
		}
	}
	facts := d.resolve(view)
	if len(facts) == 0 {
		return conflictDecision(d, "发言已被编辑、拆分或重新分配。")
	}
	d.SpeechDigest = trackingDigest(facts)
	// A relation score or a prior host is insufficient. Require a verbatim,
	// current self-introduction and reject material evidence against the group.
	self := false
	for _, fact := range facts {
		if hasTrackingConflict(fact.Text) {
			return conflictDecision(d, "发言中有代班、混声、转述或引用线索。")
		}
		for _, proof := range c.Evidence {
			if proof.Source == pi.SourceTranscript && proof.Fragment == fact.FragmentOrder &&
				strings.Contains(fact.Text, proof.Quote) && strings.Contains(proof.Quote, "我是"+d.Name) {
				self = true
			}
		}
	}
	if hasTrackingConflict(m.Relation.Reason) {
		return conflictDecision(d, "存在代班、混声、转述或引用线索。")
	}
	if anchored && self && m.Relation.State == "direct" && !m.Uncertain && c.Level == "direct" &&
		c.Status == pi.StatusConfirmed && m.Selected {
		d.Reason = "本期本人自我介绍，与已确认出场的独特身份依据一致。" + d.Reason
		return trackVerified, d
	}
	// #767: inferred has no independent positive replay yet. Preserve the
	// composite evidence for review without treating it as manual acceptance.
	d.Warning = "缺少可独立核实的身份或发言依据，请确认本人及整组发言。"
	if m.Relation.State == "inferred" {
		d.Warning = "综合线索需人工核对，本期尚无充分直接依据。"
	}
	return trackReview, d
}

func hasTrackingConflict(text string) bool {
	for _, marker := range []string{"代班", "代播", "代替主持", "混声", "混杂", "转述", "引用", "剪辑片段", "他曾说", "她曾说", "原话是", "模仿", "并非本人", "未出席", "没来", "缺席", "重播", "往期回放", "重放上期", "往期录音", "片头预告", "下期预告", "借用他的话", "借用她的话"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}
