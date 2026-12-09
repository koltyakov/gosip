package authutil

import (
	"context"
	"sync"
)

// Flows shares an interactive sign-in among callers of one key. A caller may
// leave without cancelling other callers; the last caller closes the prompt.
type Flows struct {
	mu     sync.Mutex
	active map[string]*flow
}

type flow struct {
	done    chan struct{}
	cancel  context.CancelFunc // nil for a cache clear
	waiters int
	value   string
	exp     int64
	err     error
}

func (g *Flows) Do(ctx context.Context, key string, login func(context.Context) (string, int64, error)) (string, int64, error) {
	for {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		g.mu.Lock()
		f := g.active[key]
		if f == nil {
			work, cancel := context.WithCancel(context.WithoutCancel(ctx))
			f = g.start(key)
			f.cancel = cancel
			go func() {
				defer cancel()
				f.value, f.exp, f.err = login(work)
				g.finish(key, f)
			}()
		} else if f.cancel == nil || f.waiters == 0 {
			// Clearing, or the previous sign-in is shutting down.
			g.mu.Unlock()
			select {
			case <-ctx.Done():
				return "", 0, ctx.Err()
			case <-f.done:
				continue
			}
		}
		f.waiters++
		g.mu.Unlock()
		select {
		case <-f.done:
			return f.value, f.exp, f.err
		case <-ctx.Done():
			g.mu.Lock()
			f.waiters--
			if f.waiters == 0 {
				f.cancel()
			}
			g.mu.Unlock()
			return "", 0, ctx.Err()
		}
	}
}

// Clear runs once per call, after all earlier publications for this key.
func (g *Flows) Clear(key string, clearCache func() error) error {
	for {
		g.mu.Lock()
		if f := g.active[key]; f != nil {
			g.mu.Unlock()
			<-f.done
			continue
		}
		f := g.start(key)
		g.mu.Unlock()
		defer g.finish(key, f)
		return clearCache()
	}
}

// start is called with mu held.
func (g *Flows) start(key string) *flow {
	if g.active == nil {
		g.active = make(map[string]*flow)
	}
	f := &flow{done: make(chan struct{})}
	g.active[key] = f
	return f
}

func (g *Flows) finish(key string, f *flow) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.active, key)
	close(f.done)
}
