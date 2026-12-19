package episodecopilot

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"magicpodcast/internal/codexruntime"
)

// Each preparation is local to this question, step and empty directory. No
// source, question or output is shared between preparations. Only Start can
// submit the prompt, after the usual evidence and routing checks have run.
type preparationKey struct{}
type comparisonPreparation struct {
	host                                 *codexruntime.ProcessHost
	parent                               context.Context
	root                                 string
	comparison, finding, coverage, draft *codexruntime.AssistantPreparation
}

func (s *Service) prepareComparison(ctx context.Context, req QuestionRequest) (context.Context, func()) {
	host, ok := s.runtime.(*codexruntime.ProcessHost)
	if !ok || routed(ctx) || req.TargetPersonID == 0 || req.ProfileID != "balanced" ||
		req.Selection != "" || req.IncludePrivateNote || req.PreviousTurn != nil ||
		!comparisonQuestion(req.Question) || ctx.Err() != nil {
		return ctx, func() {}
	}
	root, err := os.MkdirTemp(s.workRoot, "comparison-checks-")
	if err != nil {
		return ctx, func() {}
	}
	p := &comparisonPreparation{host: host, parent: ctx, root: root}
	p.comparison = p.prepare("comparison")
	p.finding = p.prepare("finding")
	return context.WithValue(ctx, preparationKey{}, p), p.close
}

func (p *comparisonPreparation) prepare(name string) *codexruntime.AssistantPreparation {
	dir := filepath.Join(p.root, name)
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil
	}
	return p.host.PrepareAssistant(p.parent, dir, codexruntime.DefaultModelProfileID)
}

func (p *comparisonPreparation) close() {
	for _, v := range []*codexruntime.AssistantPreparation{p.comparison, p.finding, p.coverage, p.draft} {
		if v != nil {
			v.Close()
		}
	}
	os.RemoveAll(p.root)
}

func prepareComparisonAnswer(ctx context.Context) {
	if p, ok := ctx.Value(preparationKey{}).(*comparisonPreparation); ok && ctx.Err() == nil {
		p.coverage = p.prepare("coverage")
		p.draft = p.prepare("draft")
	}
}

func preparedStep(ctx context.Context, step string, request codexruntime.ExecutionRequest) *codexruntime.AssistantPreparation {
	p, ok := ctx.Value(preparationKey{}).(*comparisonPreparation)
	if !ok || request.Kind != codexruntime.ExecutionKindAssistant || request.ModelProfile != codexruntime.DefaultModelProfileID ||
		request.Selection != nil || len(request.RequiredCapabilities) > 0 ||
		request.ToolRestriction == nil || len(request.ToolRestriction.Allowed) > 0 {
		return nil
	}
	switch step {
	case "comparison":
		return p.comparison
	case "finding":
		return p.finding
	case "coverage":
		return p.coverage
	case "draft":
		return p.draft
	}
	return nil
}

// The finding may still own the single overlap slot while its cancellation
// is being acknowledged. Wait only in the draft goroutine, never on the
// independent coverage path. If still busy, compose normally after coverage.
func (s *Service) acquireComparisonDraft(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case s.comparisonDraft <- struct{}{}:
		return true
	default:
	}
	p, ok := ctx.Value(preparationKey{}).(*comparisonPreparation)
	if !ok || p.draft == nil {
		return false
	}
	timer := time.NewTimer(500 * time.Millisecond)
	defer timer.Stop()
	select {
	case s.comparisonDraft <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	case <-timer.C:
		return false
	}
}
