package sievecache

import (
	"context"
	"time"
)

// flight is one running load. All fields except done are written before done
// is closed and are read only after it.
type flight[V any] struct {
	done  chan struct{}
	value V
	err   error
	retry bool // the outcome belongs to the loading caller only
}

// GetOrLoad returns the cached value for key, or runs load to obtain it.
// Concurrent misses for the same key share one load, which runs with the
// context of the caller that started it and without the cache lock held.
//
// The TTL returned by load behaves as in Set, except that a negative TTL
// returns the value without storing it. Errors are never stored.
//
// A waiter whose context ends returns ctx.Err() while the load continues. If
// the load fails after its caller's context ended, or panics, a remaining
// waiter runs load again.
//
// The loaded value replaces whatever was stored or deleted while load ran.
// load must not call GetOrLoad for the same key: it would wait for itself.
func (c *Cache[K, V]) GetOrLoad(
	ctx context.Context,
	key K,
	load func(ctx context.Context) (value V, ttl time.Duration, err error),
) (V, error) {
	var zero V

	for {
		if value, ok := c.Get(key); ok {
			return value, nil
		}

		f, leader := c.joinFlight(key)
		if f == nil {
			continue
		}

		if leader {
			return c.runFlight(ctx, key, f, load)
		}

		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-f.done:
		}

		if !f.retry {
			return f.value, f.err
		}

		if err := ctx.Err(); err != nil {
			return zero, err
		}
	}
}

// joinFlight returns the running flight for key, or registers a new one and
// reports the caller as its leader. It returns nil if the value was stored
// since the caller's lookup: a flight stores its value before it is removed,
// so checking again here prevents a second load.
func (c *Cache[K, V]) joinFlight(key K) (*flight[V], bool) {
	c.flightMu.Lock()
	defer c.flightMu.Unlock()

	if f, ok := c.flights[key]; ok {
		return f, false
	}

	if _, ok := c.Get(key); ok {
		return nil, false
	}

	f := &flight[V]{done: make(chan struct{})}
	c.flights[key] = f

	return f, true
}

func (c *Cache[K, V]) runFlight(
	ctx context.Context,
	key K,
	f *flight[V],
	load func(ctx context.Context) (V, time.Duration, error),
) (V, error) {
	// Stays set if load panics or exits the goroutine.
	f.retry = true

	defer func() {
		c.flightMu.Lock()
		delete(c.flights, key)
		c.flightMu.Unlock()

		close(f.done)
	}()

	value, ttl, err := load(ctx)
	if err == nil && ttl >= 0 {
		c.Set(key, value, ttl)
	}

	f.value = value
	f.err = err
	f.retry = err != nil && ctx.Err() != nil

	return value, err
}
