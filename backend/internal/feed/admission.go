package feed

import (
	"context"
	"sync"
	"time"
)

// AdmissionTiming separates local waits from time on the wire.
type AdmissionTiming struct {
	// Observed distinguishes immediate admission from an unobserved attempt.
	Observed       bool
	Queue, Spacing time.Duration
	Phase          FailurePhase
}

type admissionKey struct{}
type originTimeKey struct{}

// WithOriginLimit applies the primary recheck limit once the shared domain
// is available. A parent cancellation or batch deadline always wins.
func WithOriginLimit(ctx context.Context, d time.Duration) context.Context {
	return context.WithValue(ctx, originTimeKey{}, d)
}

type admissionBudget struct {
	remaining time.Duration
	started   time.Time
	timer     *time.Timer
	yield     func() func()
}

// WithActiveBudget bounds work within the parent batch. The budget belongs
// to a single serial episode sync. Queue waits keep the caller's cancellation.
func WithActiveBudget(parent context.Context, limit time.Duration, yield func() func()) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	b := &admissionBudget{remaining: limit, started: time.Now(), yield: yield}
	b.timer = time.AfterFunc(limit, func() { cancel(context.DeadlineExceeded) })
	return context.WithValue(ctx, admissionKey{}, b), func() { b.timer.Stop(); cancel(context.Canceled) }
}

func HasActiveBudget(ctx context.Context) bool {
	b, _ := ctx.Value(admissionKey{}).(*admissionBudget)
	return b != nil
}

func pauseAdmission(ctx context.Context) func(AdmissionTiming) error {
	b, _ := ctx.Value(admissionKey{}).(*admissionBudget)
	if b == nil || !b.timer.Stop() {
		return func(AdmissionTiming) error { return ctx.Err() }
	}
	before := time.Now()
	b.remaining -= before.Sub(b.started)
	resume := func() {}
	if b.yield != nil {
		resume = b.yield()
	}
	return func(t AdmissionTiming) error {
		elapsed := time.Since(before)
		b.remaining -= max(0, elapsed-t.Queue-t.Spacing)
		resume()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b.started = time.Now()
		b.timer.Reset(max(0, b.remaining))
		if b.remaining <= 0 {
			return context.DeadlineExceeded
		}
		return nil
	}
}

type publicRequestGroup struct {
	mu    sync.Mutex
	calls map[string]*publicCall
}
type publicResponse struct {
	result *FetchResult
	err    error
}

// A shared call has no individual deadline. Subscribers keep their own batch
// contexts and start charging active time when the network request can begin.
type publicNetworkKey struct{}

func publicNetworkReady(ctx context.Context) {
	if notify, ok := ctx.Value(publicNetworkKey{}).(func()); ok {
		notify()
	}
}

type publicCall struct {
	admitted   chan struct{}
	admittedAt time.Time
	done       chan struct{}
	cancel     context.CancelFunc
	waiting    int
	response   *publicResponse
}

// A subscriber can leave before the shared HTTP call finishes. Snapshot
// only the admission signal, never a concurrently populated FetchResult.
type publicRequestInterrupted struct {
	cause      error
	admittedAt time.Time
}

func (e *publicRequestInterrupted) Error() string { return e.cause.Error() }
func (e *publicRequestInterrupted) Unwrap() error { return e.cause }

// All subscribers use the same verified page identity and recent-list shape.
// Cancellation is local until the final subscriber leaves.
func (g *publicRequestGroup) read(ctx context.Context, id string, fetch func(context.Context) *publicResponse) (*publicResponse, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*publicCall)
	}
	c := g.calls[id]
	if c == nil {
		run, cancel := context.WithCancel(WithRequestPriority(context.Background(), priorityFrom(ctx)))
		c = &publicCall{done: make(chan struct{}), cancel: cancel, admitted: make(chan struct{})}
		run = context.WithValue(run, publicNetworkKey{}, func() {
			c.admittedAt = time.Now()
			close(c.admitted)
		})
		g.calls[id] = c
		go func() {
			defer cancel()
			response := fetch(run)
			g.mu.Lock()
			if g.calls[id] == c {
				delete(g.calls, id)
			}
			c.response = response
			close(c.done)
			g.mu.Unlock()
		}()
	}
	c.waiting++
	g.mu.Unlock()
	if budget, ok := ctx.Value(admissionKey{}).(*admissionBudget); ok {
		select {
		case <-ctx.Done():
		case <-c.done:
			return c.response, c.response.err
		case <-c.admitted:
			active, stop := context.WithTimeout(ctx, max(0, budget.remaining))
			defer stop()
			ctx = active
		}
	}
	select {
	case <-ctx.Done():
		g.mu.Lock()
		c.waiting--
		if c.waiting == 0 && g.calls[id] == c {
			delete(g.calls, id)
			c.cancel()
		}
		g.mu.Unlock()
		select {
		case <-c.admitted:
			return nil, &publicRequestInterrupted{cause: ctx.Err(), admittedAt: c.admittedAt}
		default:
			return nil, ctx.Err()
		}
	case <-c.done:
		return c.response, c.response.err
	}
}

// Permit priorities are local to a single coordinator. A queued retry gains
// one priority level every 15 seconds to keep old requests moving.
type priorityKey struct{}
type RequestPriority int

const (
	InitialAccess RequestPriority = iota
	RetryAccess
	RecoveryAccess
)

func priorityFrom(ctx context.Context) RequestPriority {
	priority, _ := ctx.Value(priorityKey{}).(RequestPriority)
	return priority
}
func WithRequestPriority(ctx context.Context, priority RequestPriority) context.Context {
	return context.WithValue(ctx, priorityKey{}, priority)
}

type domainWaiter struct {
	ready chan struct{}
	due   time.Time
}
type domainLine struct {
	mu    sync.Mutex
	queue []*domainWaiter
	busy  bool
}

func (q *domainLine) enter(ctx context.Context) (func(), error) {
	priority := priorityFrom(ctx)
	w := &domainWaiter{ready: make(chan struct{}), due: time.Now().Add(time.Duration(priority) * 15 * time.Second)}
	q.mu.Lock()
	if ctx.Err() != nil {
		q.mu.Unlock()
		return nil, ctx.Err()
	}
	if !q.busy {
		q.busy = true
		q.mu.Unlock()
		return q.leave, nil
	}
	i := len(q.queue)
	for i > 0 && w.due.Before(q.queue[i-1].due) {
		i--
	}
	q.queue = append(q.queue, nil)
	copy(q.queue[i+1:], q.queue[i:])
	q.queue[i] = w
	q.mu.Unlock()
	select {
	case <-w.ready:
		return q.leave, nil
	case <-ctx.Done():
		q.mu.Lock()
		for i, entry := range q.queue {
			if entry == w {
				q.queue = append(q.queue[:i], q.queue[i+1:]...)
				q.mu.Unlock()
				return nil, ctx.Err()
			}
		}
		q.mu.Unlock()
		// The previous holder transferred its permit concurrently with cancellation.
		q.leave()
		return nil, ctx.Err()
	}
}
func (q *domainLine) leave() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.queue) == 0 {
		q.busy = false
		return
	}
	close(q.queue[0].ready)
	q.queue[0] = nil
	q.queue = q.queue[1:]
}

func (c *Coordinator) enterDomain(ctx context.Context, domain string, limit int) (func(), error) {
	if limit == 1 && domain == XiaoyuzhouFeedDomain {
		return c.sharedQueue.enter(ctx)
	}
	return acquireWorkerPermit(ctx, c.domainSemaphore(domain, limit), nil, FailurePhaseQueue)
}

// A holder waiting for rate or domain admission must be able to reacquire
// its worker. A contended permit never pins a worker or spends active time.
// Leave the fast path in place for serial batches where the next podcast
// must observe any domain-wide denial received by its predecessor.
func acquireWorkerPermit(ctx context.Context, state chan struct{}, timing *AdmissionTiming, phase FailurePhase) (func(), error) {
	release := func() { <-state }
	select {
	case <-ctx.Done():
		if timing != nil {
			timing.Phase = phase
		}
		return nil, ctx.Err()
	case state <- struct{}{}:
		return release, nil
	default:
	}
	start := time.Now()
	resume := pauseAdmission(ctx)
	acquired := false
	select {
	case state <- struct{}{}:
		acquired = true
	case <-ctx.Done():
	}
	wait := AdmissionTiming{Queue: time.Since(start)}
	if timing != nil {
		timing.Queue = wait.Queue
	}
	if err := resume(wait); err != nil {
		if timing != nil {
			timing.Phase = phase
		}
		if acquired {
			release()
		}
		return nil, err
	}
	return release, nil
}

// A locally expired slot is returned to the tail of the line. Only the batch
// deadline and caller cancellation may end all three admission windows early.
func (c *Coordinator) waitForAdmission(ctx context.Context, domain string, timing *AdmissionTiming) (func(), error) {
	for turn := 0; ; turn++ {
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < time.Millisecond {
			timing.Phase = FailurePhaseQueue
			return nil, context.DeadlineExceeded
		}
		window, stop := context.WithTimeout(ctx, time.Minute)
		var current AdmissionTiming
		release, err := c.acquireDomain(window, domain, &current)
		stop()
		timing.Queue += current.Queue
		timing.Spacing += current.Spacing
		timing.Phase = current.Phase
		if err != context.DeadlineExceeded || ctx.Err() != nil || turn == 2 {
			return release, err
		}
	}

}
