package episodecopilot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"magicpodcast/internal/codexruntime"
	"magicpodcast/internal/contentsearch"
	"magicpodcast/internal/experts"
	"magicpodcast/internal/personidentity"
)

type expertReader interface {
	PersonaSources(context.Context, uint, string, uint) ([]experts.ChatSource, error)
	ExpertForPerson(context.Context, uint, uint) (*experts.ExpertRef, error)
	AnswerPersona(context.Context, uint, string, uint) (string, []experts.ChatSource, error)
	ChatSourcesCurrent(context.Context, uint, []experts.ChatSource) bool
}
type participantReader interface {
	ListEpisodePeople(context.Context, uint) (personidentity.EpisodePeople, error)
}

func WithExperts(wiki expertReader, people participantReader) ServiceOption {
	return func(s *Service) { s.wiki = wiki; s.wikiPeople = people }
}
func (s *Service) participants() participantReader {
	if s.wikiPeople != nil {
		return s.wikiPeople
	}
	return s.people
}

func expertEpisodeScope(r QuestionRequest) uint {
	for _, word := range []string{"本期", "这一期", "这期", "本集", "这集", "这一集", "这档单集", "本次节目"} {
		if strings.Contains(r.Question, word) && !strings.Contains(r.Question, "对比") && !strings.Contains(r.Question, "相比") && !strings.Contains(r.Question, "历次") {
			return r.EpisodeID
		}
	}
	return 0
}

// answerExpert uses only the verified public evidence view. No browser workspace
// identifier, private conclusion, or earlier model response crosses this boundary.
func (s *Service) answerExpert(ctx context.Context, r QuestionRequest, ep EpisodeContext, base StreamEvent, events chan<- StreamEvent, start time.Time) bool {
	if s.wiki == nil {
		return false
	}
	ref, err := s.wiki.ExpertForPerson(ctx, r.TargetPersonID, r.EpisodeID)
	if err != nil {
		emitFailure(ctx, events, base, "expert_lookup", "暂时无法核对专家档案，请稍后重试。", true)
		return true
	}
	if ref == nil {
		return false
	}
	if _, err := s.resolveTargetPerson(ctx, r, ep); err != nil {
		emitFailure(ctx, events, base, "person_attribution_changed", "本集人物归属已变化，请重新选择。", true)
		return true
	}
	base.PrivateNoteIncluded = false
	ctx = experts.WithChatSelection(ctx, codexruntime.Selection{ID: codexruntime.ModelProfileID(r.ProfileID), Fast: r.Fast})
	if !emit(ctx, events, withEvent(base, EventTypeContext, StageReadContext, "使用专家档案中的有效原文进行 AI 模拟，不读取私人对话或备注。")) {
		return true
	}
	if !emit(ctx, events, withEvent(base, EventTypeStatus, StageLibrarySearch, "正在核对专家档案和原文…")) {
		return true
	}
	question := r.Question
	if r.Selection != "" {
		question += "\n本集选段（仅作问题背景） " + r.Selection
	}
	// Publish verifiable excerpts before the model responds. The stream guard
	// checks the exact same episode and publication cutoff on each emission.
	scope := expertEpisodeScope(r)
	preview, err := s.wiki.PersonaSources(ctx, ref.ID, question, scope)
	if err == nil && len(preview) > 0 {
		evidence := s.expertEvidence(r, ep, base, ref, preview)
		if len(evidence.Evidence) > 0 && !emit(ctx, events, evidence) {
			return true
		}
	}
	answer, sources, err := s.wiki.AnswerPersona(ctx, ref.ID, question, scope)
	if errors.Is(err, experts.ErrSourcesChanged) {
		emitFailure(ctx, events, base, "person_attribution_changed", "来源已变化，请重新提问。", true)
		return true
	}
	if err != nil {
		emitFailure(ctx, events, base, "expert_unavailable", "专家资料或订阅暂不可用，请稍后重试。", true)
		return true
	}
	evidence := s.expertEvidence(r, ep, base, ref, sources)
	var library, public strings.Builder
	for i, src := range sources {
		title := cleanAppendixText(src.Title)
		if src.Kind == "podcast" {
			fmt.Fprintf(&library, "- [库内 S%d] 单集 %d · %s · 片段 %d · 版本 %s · 标题 %s\n", i+1, src.EpisodeID, src.PublishedAt, src.FragmentOrder, cleanAppendixText(src.SourceVersion), title)
		} else if src.Kind == "public" {
			fmt.Fprintf(&public, "- [%d] %s · %s · %s\n", i+1, title, src.PublishedAt, src.URL)
		}
	}
	if !emit(ctx, events, evidence) {
		return true
	}
	if library.Len() > 0 {
		answer += "\n\n## 库内来源\n\n" + library.String()
	}
	if public.Len() > 0 {
		answer += "\n\n## 公开外部来源\n\n" + public.String()
	}
	if !emit(ctx, events, withEvent(base, EventTypeAnswerDelta, "answer", answer)) {
		return true
	}
	done := withEvent(base, EventTypeComplete, "complete", "回答完成")
	done.TotalMS = maxMilliseconds(s.now().UTC().Sub(start))
	done.FirstContentMS = done.TotalMS
	emit(ctx, events, done)
	return true
}

func (s *Service) expertEvidence(r QuestionRequest, ep EpisodeContext, base StreamEvent, ref *experts.ExpertRef, sources []experts.ChatSource) StreamEvent {
	evidence := withEvent(base, EventTypeEvidence, StageLibrarySearch, "")
	evidence.verifyEvidence = func(check context.Context) bool {
		current, err := s.wiki.ExpertForPerson(check, r.TargetPersonID, r.EpisodeID)
		if err != nil || current == nil || current.ID != ref.ID {
			return false
		}
		if _, err = s.resolveTargetPerson(check, r, ep); err != nil {
			return false
		}
		return s.wiki.ChatSourcesCurrent(check, ref.ID, sources)
	}
	for _, src := range sources {
		if src.Kind != "podcast" {
			continue
		}
		title := cleanAppendixText(src.Title)
		person := src.PersonID
		evidence.Evidence = append(evidence.Evidence, contentsearch.Hit{ExpertID: ref.ID, EpisodeTitle: title, EpisodeID: src.EpisodeID, SourceKind: "transcript", SourceVersion: src.SourceVersion, FragmentOrder: src.FragmentOrder, StartMS: src.StartMS, Text: src.Quote, PersonID: &person, PublishedAt: src.PublishedAt})

	}
	return evidence
}
