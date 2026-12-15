package cache

import (
	"context"
	"sync"
	"time"
)

type flightCall[T any] struct {
	done chan struct{}
	val  T
	err  error
}

type flightGroup[T any] struct {
	mu    sync.Mutex
	calls map[string]*flightCall[T]
}

// Do deduplicates concurrent work for the same key. The shared task creates and
// cancels its own timeout context derived from baseCtx so an early caller
// disconnect only ends that caller's wait without aborting peers.
func (g *flightGroup[T]) Do(callerCtx, baseCtx context.Context, timeout time.Duration, key string, fn func(context.Context) (T, error)) (T, error) {
	if err := callerCtx.Err(); err != nil {
		var zero T
		return zero, err
	}
	g.mu.Lock()
	if g.calls == nil {
		g.calls = make(map[string]*flightCall[T])
	}
	if c, ok := g.calls[key]; ok {
		g.mu.Unlock()
		return waitCall(callerCtx, c)
	}
	c := &flightCall[T]{done: make(chan struct{})}
	g.calls[key] = c
	g.mu.Unlock()

	go func() {
		runCtx, cancel := context.WithTimeout(baseCtx, timeout)
		defer cancel()
		defer func() {
			g.mu.Lock()
			delete(g.calls, key)
			g.mu.Unlock()
			close(c.done)
		}()
		c.val, c.err = fn(runCtx)
	}()

	return waitCall(callerCtx, c)
}

func waitCall[T any](ctx context.Context, c *flightCall[T]) (T, error) {
	select {
	case <-c.done:
		return c.val, c.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}
