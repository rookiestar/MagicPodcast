package experts

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"magicpodcast/internal/airouting"
	"magicpodcast/internal/models"
	pi "magicpodcast/internal/personidentity"
	"magicpodcast/internal/stance"
)

type IdentityRequest struct {
	Reference AppearanceSeed `json:"reference"`
	Candidate AppearanceSeed `json:"candidate"`
	ExpertID  uint           `json:"expert_id"`
}

type IdentityResult struct {
	Status   string         `json:"status"`
	Reason   string         `json:"reason"`
	Warning  string         `json:"warning"`
	Revision string         `json:"revision"`
	Samples  []SpeechSample `json:"samples"`
	Requests int            `json:"requests"`
}

// 样本满时优先展示疑点，同时保留前面的可靠原话供对照。
func (out *IdentityResult) addSample(speaker, text string, start int64, order int, version string, disputed bool) {
	sample := SpeechSample{Speaker: speaker, Text: text, StartMS: start, FragmentOrder: order, SourceVersion: version}
	if disputed {
		sample.Caution = "归属或表达存疑，不能据此归纳本人立场。"
	}
	if len(out.Samples) < maxSampleCount {
		out.Samples = append(out.Samples, sample)
	} else if disputed {
		out.Samples[len(out.Samples)-1] = sample
	}
}

func (s *Service) reserveSeedCheck(ctx Ctx, snapshot string) (string, string, error) {
	state := "running"
	savedMatches := ""
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 先占用本次快照，再在同一事务内核对额度。未知结果保留，不能自动重发。
		row := models.ExpertSeedCheck{Snapshot: snapshot, StartedAt: s.now(), Status: state}
		r := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected == 0 {
			if err := tx.Where("snapshot=?", snapshot).First(&row).Error; err != nil {
				return err
			}
			state = row.Status
			savedMatches = row.Matches
			return nil
		}
		scoped := *s
		scoped.db = tx
		slots, err := scoped.trackingAllowance(ctx)
		if err != nil {
			return err
		}
		if slots == 0 {
			// 本次预留已计入总数，再核对预留前是否仍有余额。
			if err := tx.Delete(&row).Error; err != nil {
				return err
			}
			slots, err = scoped.trackingAllowance(ctx)
			if err != nil {
				return err
			}
			if slots == 0 {
				state = "waiting"
				return nil
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		state = "reserved"
		return nil
	})
	return state, savedMatches, err
}

// 只核验所选发言人的已确认原文与前后一句。保留原始片段号供回跳，
// 不传简介、原始载荷、用户笔记或其他档案信息。
func seedCheckSources(src pi.EpisodeSources, view pi.EpisodePeople, personID uint) pi.EpisodeSources {
	include := map[int]bool{}
	for _, a := range view.Attributions {
		if a.SourceKind == pi.SourceTranscript && a.SourceVersion == view.SourceVersion && a.PersonID != nil &&
			*a.PersonID == personID && a.UserConfirmed && a.Status == pi.StatusConfirmed {
			include[a.FragmentOrder] = true
		}
	}
	input := pi.EpisodeSources{EpisodeID: src.EpisodeID, SourceVersion: src.SourceVersion, SourceKind: src.SourceKind,
		PodcastTitle: src.PodcastTitle, EpisodeTitle: src.EpisodeTitle, EpisodePublishedDate: src.EpisodePublishedDate}
	for i, seg := range src.Segments {
		if include[seg.Order] || (i > 0 && include[src.Segments[i-1].Order]) || (i+1 < len(src.Segments) && include[src.Segments[i+1].Order]) {
			input.Segments = append(input.Segments, seg)
		}
	}
	return input
}

func (s *Service) CheckSeed(ctx Ctx, req IdentityRequest) (IdentityResult, error) {
	out := IdentityResult{Status: trackConflict, Reason: "需要核对本人和发言。", Samples: []SpeechSample{}}
	p, ok := s.people.(*trackedPeople)
	if !ok {
		return out, ErrInvalidExpertRequest
	}
	seed := req.Candidate
	if seed.EpisodeID == 0 || seed.PersonID == 0 || seed.Reviewed == "" {
		return out, ErrInvalidExpertRequest
	}
	previews, err := s.validateSeeds(ctx, []AppearanceSeed{seed})
	if err != nil {
		return out, err
	}
	row := previews[0]
	out.Revision, out.Samples = row.Revision, row.Samples
	if row.Holder != nil {
		out.Reason = "出场已关联档案，请核对归属。"
		return out, nil
	}
	var profile trackingProfile
	if req.ExpertID != 0 {
		profile, err = p.profile(ctx, req.ExpertID)
		if err != nil {
			return out, err
		}
		var rejected int64
		if err := s.db.Model(&models.ExpertTracking{}).Where("expert_id=? AND episode_id=? AND status IN ?", req.ExpertID, seed.EpisodeID, []string{trackRejected, trackDeferred}).Count(&rejected).Error; err != nil {
			return out, err
		}
		if rejected != 0 {
			out.Reason = "已人工排除或暂缓，请在原档案中核对。"
			return out, nil
		}
	} else {
		ref := req.Reference
		if ref.EpisodeID == 0 || ref.PersonID == 0 || ref.Reviewed == "" || ref.EpisodeID == seed.EpisodeID {
			return out, ErrInvalidExpertRequest
		}
		refs, err := s.validateSeeds(ctx, []AppearanceSeed{ref})
		if err != nil {
			return out, err
		}
		if refs[0].Holder != nil {
			out.Reason = "参照出场已关联档案，请核对归属。"
			return out, nil
		}
		if len(refs[0].Samples) == 0 {
			out.Status = trackReview
			out.Reason = "请选有可靠本人发言的参照出场。"
			return out, nil
		}
		view, err := p.base.ListEpisodePeople(ctx, ref.EpisodeID)
		if err != nil {
			return out, err
		}
		profile.Names = map[string]bool{}
		for _, person := range view.People {
			if person.ID != ref.PersonID || person.Status != pi.StatusConfirmed || person.ConfirmedSpeech == 0 {
				continue
			}
			facts, err := p.base.ReliableSpeech(ctx, ref.EpisodeID, ref.PersonID)
			if err != nil {
				return out, err
			}
			profile.Seeds = append(profile.Seeds, trackingSeed{EpisodeID: ref.EpisodeID, PersonID: ref.PersonID, Name: person.DisplayName, Anchor: pi.SpeechAnchor(person.DisplayName, person.EvidenceLocator, facts)})
			for _, name := range append([]string{person.DisplayName}, person.Aliases...) {
				profile.Names[strings.ToLower(strings.TrimSpace(name))] = true
			}
		}
	}
	if len(profile.Seeds) == 0 {
		out.Status = trackReview
		out.Reason = "缺少有效的人工参照出场。"
		return out, nil
	}
	view, err := p.base.ListEpisodePeople(ctx, seed.EpisodeID)
	if err != nil {
		return out, err
	}
	src, err := p.sources(ctx, &view)
	if err != nil {
		out.Status = trackFailed
		out.Reason = "逐字稿暂不可用，请人工核对。"
		return out, nil
	}
	status, d := decideTracking(profile, view, nil)
	if status == trackConfirmed && d.PersonID == seed.PersonID {
		facts := d.resolve(view)
		if len(facts) == 0 {
			return out, ErrSourcesChanged
		}
		out.Status, out.Reason = trackConfirmed, d.Reason
		out.Samples = nil
		for _, fact := range facts {
			if view.SpeakerExceptions[fact.FragmentOrder] || view.SplitSpeakers[fact.SpeakerLabel] || hasTrackingConflict(fact.Text) {
				out.Status, out.Reason = trackConflict, "发言中有代班、混声或引用线索，请回单集核对。"
				out.addSample(fact.SpeakerLabel, fact.Text, fact.StartMS, fact.FragmentOrder, fact.SourceVersion, true)
				break
			}
			out.addSample(fact.SpeakerLabel, fact.Text, fact.StartMS, fact.FragmentOrder, fact.SourceVersion, false)
		}
		return out, nil
	}
	if status == trackConflict {
		if d.PersonID == seed.PersonID && len(d.Orders) == 0 {
			out.Status = trackReview
			out.Reason = d.Warning
			return out, nil
		}
		if d.Reason != "" {
			out.Reason = d.Reason
		} else if d.Warning != "" {
			out.Reason = d.Warning
		}
		out.Warning = d.Warning
		return out, nil
	}
	var matches []pi.ReviewMatch
	if view.Draft != nil && !view.Draft.Outdated && view.Draft.SourceVersion == view.SourceVersion {
		matches = view.Draft.Matches
	} else if reader, ok := p.base.(trackingReader); ok {
		if src.SourceVersion != view.SourceVersion {
			return out, ErrSourcesChanged
		}
		input := seedCheckSources(src, view, seed.PersonID)
		if len(input.Segments) == 0 {
			out.Status = trackReview
			out.Reason = "缺少有明确归属的本人原话，请先去单集核实发言。"
			return out, nil
		}
		key := trackingDigest([]any{seed.EpisodeID, view.SourceVersion, view.Revision, row.snapshot, seed.PersonID, input.Segments})
		reserved, cachedMatches, err := s.reserveSeedCheck(ctx, key)
		if err != nil {
			return out, err
		}
		if reserved == "finished" {
			if err := json.Unmarshal([]byte(cachedMatches), &matches); err != nil {
				out.Status = trackReview
				out.Reason = "已有核验记录，未重复调用。请对照当前原话人工核对。"
				return out, nil
			}
		} else if reserved != "reserved" {
			out.Status = trackWaiting
			out.Reason = "已有核验请求，保留人工核对。"
			switch reserved {
			case "unknown":
				out.Status = trackFailed
				out.Reason = "上次结果未知，已停止重发。请人工核对。"
			case "waiting":
				out.Reason = "核验额度已用完，仍可人工核对。"
			}
			return out, nil
		} else {
			out.Requests++
			matches, err = reader.TrackingSuggest(airouting.SubscriptionOnly(ctx), input)
			state, encoded := "finished", ""
			if err != nil {
				state = "unknown"
			} else if raw, mErr := json.Marshal(matches); mErr == nil {
				encoded = string(raw)
			}
			finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if e := s.db.WithContext(finish).Model(&models.ExpertSeedCheck{}).Where("snapshot=?", key).Updates(map[string]any{"status": state, "matches": encoded}).Error; e != nil {
				return out, e
			}
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return out, err
				}
				out.Status, out.Reason = trackFailed, "模型核验未完成，可继续人工核对。"
				return out, nil
			}
		}
	}
	latest, err := s.validateSeeds(ctx, []AppearanceSeed{seed})
	if err != nil || len(latest) != 1 || latest[0].Holder != nil {
		return out, ErrSourcesChanged
	}
	if req.ExpertID != 0 {
		latestProfile, e := p.profile(ctx, req.ExpertID)
		if e != nil || trackingDigest(latestProfile) != trackingDigest(profile) {
			return out, ErrSourcesChanged
		}
	} else if _, e := s.validateSeeds(ctx, []AppearanceSeed{req.Reference}); e != nil {
		return out, ErrSourcesChanged
	}
	return compareSelection(profile, view, row, matches, out), nil
}

func compareSelection(profile trackingProfile, view pi.EpisodePeople, row SeedPreview, matches []pi.ReviewMatch, out IdentityResult) IdentityResult {
	out.Status = trackReview
	out.Reason = "本人身份仍需逐集核对。"
	if !profile.matches(row.PersonName) {
		out.Warning = "与参照姓名不同，请核对别名与本人介绍。"
	}
	if len(matches) == 0 {
		out.Warning = "没有可核实的身份建议。"
		return out
	}
	byOrder := map[int]pi.AttributionView{}
	for _, a := range view.Attributions {
		byOrder[a.FragmentOrder] = a
	}
	var relevant []pi.ReviewMatch
	for _, m := range matches {
		if m.DisplayName == row.PersonName || m.PersonID == row.PersonID || profile.matches(m.DisplayName) {
			relevant = append(relevant, m)
		}
	}
	if len(relevant) == 0 {
		out.Warning = "没有可核实的身份建议。"
		return out
	}
	if len(relevant) > 1 {
		out.Status, out.Reason = trackConflict, "未找到唯一的本人发言人，请回单集核对。"
		return out
	}
	m := relevant[0]
	if m.DisplayName != row.PersonName || (m.PersonID != 0 && m.PersonID != row.PersonID) || (m.Relation != nil && len(m.Relation.Candidates) > 1) {
		out.Status, out.Reason = trackConflict, "当期发言人与所选身份存在冲突。"
		return out
	}
	if m.Relation == nil || len(m.Relation.Candidates) == 0 {
		out.Reason = "本集缺少本人直接参与的依据。"
		return out
	}
	c := m.Relation.Candidates[0]
	if len(c.CounterEvidence) > 0 {
		out.Status, out.Reason = trackConflict, "存在尚未核实的反证，请回单集核对。"
		for _, proof := range c.CounterEvidence {
			a, ok := byOrder[proof.Fragment]
			if ok && proof.Source == pi.SourceTranscript && a.SourceKind == pi.SourceTranscript && a.SourceVersion == view.SourceVersion && strings.TrimSpace(proof.Quote) != "" && strings.Contains(a.Text, proof.Quote) {
				out.Reason = "存在反证：" + proof.Quote
				out.Samples = []SpeechSample{{Speaker: a.SpeakerLabel, Text: a.Text, StartMS: a.StartMS, FragmentOrder: a.FragmentOrder, SourceVersion: view.SourceVersion}}
				break
			}
		}
		return out
	}
	if hasTrackingConflict(m.Relation.Reason) {
		out.Status, out.Reason = trackConflict, "说话人信息提示代班、重播或转述，请直接比对当期原话。"
		return out
	}
	if c.DisplayName != row.PersonName || m.SpeakerLabel == "" || m.Relation.State != "direct" || m.Uncertain || len(m.Orders) == 0 {
		out.Reason = "本集缺少本人直接参与的依据。"
		return out
	}
	out.Samples = nil
	var facts []pi.AttributionFact
	last := -1
	for _, order := range m.Orders {
		a, ok := byOrder[order]
		if !ok || order <= last || strings.TrimSpace(a.Text) == "" || a.SourceKind != pi.SourceTranscript || a.SourceVersion != view.SourceVersion {
			out.Status = trackConflict
			out.Reason = "原话缺失、顺序有误或逐字稿版本已变化，请回单集核对。"
			out.Samples = nil
			return out
		}
		if a.PersonID == nil || *a.PersonID != row.PersonID || !a.UserConfirmed || a.Status != pi.StatusConfirmed || a.SpeakerLabel != m.SpeakerLabel ||
			view.SpeakerExceptions[order] || view.SplitSpeakers[a.SpeakerLabel] || hasTrackingConflict(a.Text) {
			out.Status, out.Reason = trackConflict, "这段发言可能混声、代班、转述或已被人工更正。"
			// 已改判为他人的原话不能显示在候选人名下。
			if a.UserConfirmed && a.Status == pi.StatusConfirmed && a.PersonID != nil && *a.PersonID == row.PersonID {
				out.addSample(a.SpeakerLabel, a.Text, a.StartMS, order, a.SourceVersion, true)
			}
			return out
		}
		out.addSample(a.SpeakerLabel, a.Text, a.StartMS, order, a.SourceVersion, false)
		last = order
		facts = append(facts, pi.AttributionFact{SourceKind: a.SourceKind, SourceVersion: a.SourceVersion, FragmentOrder: order, Text: a.Text, Status: a.Status, Current: true})
	}
	introduced := false
	for _, proof := range c.Evidence {
		if proof.Source != pi.SourceTranscript {
			continue
		}
		a, ok := byOrder[proof.Fragment]
		if !ok || a.SourceKind != pi.SourceTranscript || a.SourceVersion != view.SourceVersion || strings.TrimSpace(proof.Quote) == "" || !strings.Contains(a.Text, proof.Quote) {
			out.Reason = "证据与原话或发言范围不一致，请逐段核对。"
			out.Samples = nil
			return out
		}
		if !introduced && slices.Contains(m.Orders, proof.Fragment) && validIntroduction(a.Text, proof.Quote, row.PersonName) {
			introduced = true
			if !slices.ContainsFunc(out.Samples, func(sample SpeechSample) bool { return sample.FragmentOrder == proof.Fragment }) {
				out.Samples[len(out.Samples)-1] = SpeechSample{Speaker: a.SpeakerLabel, Text: a.Text, StartMS: a.StartMS, FragmentOrder: proof.Fragment, SourceVersion: view.SourceVersion}
			}
		}
	}
	if !introduced {
		out.Reason = "找不到对应的本人自我介绍。"
		return out
	}
	out.Reason = "本人在本集自我介绍，发言归属已逐段核对。"
	anchor := pi.SpeechAnchor(c.DisplayName, c.EvidenceLocator, facts)
	for _, seed := range profile.Seeds {
		if anchor != "" && anchor == seed.Anchor && seed.Name == row.PersonName {
			out.Status = trackConfirmed
			out.Warning = "独特身份依据一致，请确认本次收录范围。"
			return out
		}
	}
	out.Warning = "独特身份依据不足，仍需核对是否同一人。"
	return out
}

// “我是李四”不能从“假如我是李四”或更长的同姓姓名中截取。
func validIntroduction(text, quote, name string) bool {
	intro := "我是" + name
	if name == "" || !strings.Contains(quote, intro) || !stance.AttributedClaim(text, quote, intro) {
		return false
	}
	_, suffix, found := strings.Cut(text, intro)
	if !found {
		return false
	}
	return suffix == "" || strings.ContainsAny(string([]rune(suffix)[0]), " ，,．。！!？?、；;：:（(\n\t")
}
