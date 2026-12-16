package airouting

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"magicpodcast/internal/codexruntime"
)

type fakeRuntime struct {
	codexruntime.Runtime
	events    chan codexruntime.Event
	cancelled bool
}

func (f *fakeRuntime) CreateExecution(context.Context, codexruntime.ExecutionRequest) (codexruntime.ExecutionSnapshot, error) {
	return codexruntime.ExecutionSnapshot{ID: "s"}, nil
}
func (f *fakeRuntime) SubscribeExecution(context.Context, codexruntime.ExecutionID) (<-chan codexruntime.Event, error) {
	return f.events, nil
}
func (f *fakeRuntime) GetExecution(context.Context, codexruntime.ExecutionID) (codexruntime.ExecutionSnapshot, error) {
	return codexruntime.ExecutionSnapshot{ID: "s", Status: codexruntime.StatusCompleted, Result: []byte(`{"text":"OK"}`)}, nil
}
func (f *fakeRuntime) CancelExecution(context.Context, codexruntime.ExecutionID) (codexruntime.CancellationResult, error) {
	f.cancelled = true
	return codexruntime.CancellationResult{}, nil
}
func TestSubscriptionStream(t *testing.T) {
	for _, stop := range []bool{true, false} {
		f := &fakeRuntime{events: make(chan codexruntime.Event, 2)}
		f.events <- codexruntime.Event{Type: codexruntime.EventOutputDelta, Text: "OK"}
		f.events <- codexruntime.Event{Type: codexruntime.EventTerminal}
		c, cancel := context.WithCancel(context.Background())
		out, e := (Subscription{f}).Run(c, codexruntime.ExecutionRequest{Selection: &codexruntime.Selection{ID: "quick"}}, func(v string) error {
			require.Equal(t, "OK", v)
			if stop {
				cancel()
			}
			return nil
		})
		cancel()
		if stop {
			require.ErrorIs(t, e, context.Canceled)
			require.Empty(t, out.Data)
		} else {
			require.NoError(t, e)
			require.NotEmpty(t, out.Data)
			require.Nil(t, out.Usage)
			require.Empty(t, out.Tier)
		}
		require.Equal(t, stop, f.cancelled)
	}
}
