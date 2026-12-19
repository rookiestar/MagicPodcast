package codexruntime

import (
	"context"
	"encoding/json"
	"sync/atomic"
)

// AssistantPreparation belongs to one step of one request. Only the account
// and catalog checks may overlap retrieval. No thread or turn exists until Start.
type AssistantPreparation struct {
	host     *ProcessHost
	request  ExecutionRequest
	input    chan ExecutionRequest
	done     chan struct{}
	cancel   context.CancelFunc
	used     atomic.Bool
	snapshot ExecutionSnapshot
	err      error
}

func (h *ProcessHost) PrepareAssistant(parent context.Context, dir string, model ModelProfileID) *AssistantPreparation {
	ctx, cancel := context.WithCancel(parent)
	p := &AssistantPreparation{
		host: h, cancel: cancel, input: make(chan ExecutionRequest), done: make(chan struct{}),
		request: ExecutionRequest{Kind: ExecutionKindAssistant, WorkingDirectory: dir, ModelProfile: model, ToolRestriction: &ToolRestriction{}},
	}
	go func() {
		defer close(p.done)
		defer cancel()
		p.snapshot, p.err = h.createExecution(ctx, p.request, p.input)
	}()
	return p
}

func (p *AssistantPreparation) Close() {
	p.cancel()
	<-p.done
}

func (p *AssistantPreparation) Start(ctx context.Context, prompt string, schema json.RawMessage) (ExecutionSnapshot, error) {
	if !p.used.CompareAndSwap(false, true) {
		return ExecutionSnapshot{}, newRuntimeError(ErrorInvalidRequest, "assistant preparation was already consumed", false)
	}
	defer p.Close()
	req := p.request
	req.Prompt, req.OutputSchema = prompt, cloneRawMessage(schema)
	if _, _, err := p.host.validateExecutionRequest(req, false); err != nil {
		return ExecutionSnapshot{}, err
	}
	if err := ctx.Err(); err != nil {
		return ExecutionSnapshot{}, err
	}
	stop := context.AfterFunc(ctx, p.cancel)
	defer stop()
	select {
	case p.input <- req:
		<-p.done
	case <-p.done:
	}
	if p.err != nil && ctx.Err() != nil {
		return ExecutionSnapshot{}, ctx.Err()
	}
	return p.snapshot, p.err
}
