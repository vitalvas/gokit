package arccache

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type loadResult struct {
	value int
	err   error
}

func startGetOrLoad(
	ctx context.Context,
	c *ARC[string, int],
	key string,
	load func(context.Context) (int, time.Duration, error),
) <-chan loadResult {
	result := make(chan loadResult, 1)

	go func() {
		value, err := c.GetOrLoad(ctx, key, load)
		result <- loadResult{value: value, err: err}
	}()

	return result
}

func TestGetOrLoad(t *testing.T) {
	t.Run("hit does not call load", func(t *testing.T) {
		c := New[string, int](10)
		defer c.Stop()

		c.Set("key", 42, 0)

		value, err := c.GetOrLoad(t.Context(), "key", func(context.Context) (int, time.Duration, error) {
			t.Error("load called on a hit")
			return 0, 0, nil
		})
		require.NoError(t, err)
		assert.Equal(t, 42, value)
	})

	t.Run("load receives the caller context", func(t *testing.T) {
		c := New[string, int](10)
		defer c.Stop()

		type ctxKey struct{}
		ctx := context.WithValue(t.Context(), ctxKey{}, 7)

		value, err := c.GetOrLoad(ctx, "key", func(ctx context.Context) (int, time.Duration, error) {
			return ctx.Value(ctxKey{}).(int), 0, nil
		})
		require.NoError(t, err)
		assert.Equal(t, 7, value)
	})

	t.Run("concurrent misses load once", func(t *testing.T) {
		c := New[string, int](10)
		defer c.Stop()

		var calls atomic.Int32
		var wg sync.WaitGroup
		start := make(chan struct{})

		for range 100 {
			wg.Go(func() {
				<-start
				value, err := c.GetOrLoad(t.Context(), "key", func(context.Context) (int, time.Duration, error) {
					calls.Add(1)
					time.Sleep(10 * time.Millisecond)
					return 42, time.Hour, nil
				})
				assert.NoError(t, err)
				assert.Equal(t, 42, value)
			})
		}

		close(start)
		wg.Wait()

		assert.Equal(t, int32(1), calls.Load())
		assert.Empty(t, c.flights)
	})

	t.Run("different keys do not block each other", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := New[string, int](10)
			defer c.Stop()

			release := make(chan struct{})
			slow := startGetOrLoad(t.Context(), c, "slow", func(context.Context) (int, time.Duration, error) {
				<-release
				return 1, 0, nil
			})
			synctest.Wait()

			value, err := c.GetOrLoad(t.Context(), "fast", func(context.Context) (int, time.Duration, error) {
				c.Set("from-load", 3, 0)
				return 2, 0, nil
			})
			require.NoError(t, err)
			assert.Equal(t, 2, value)

			close(release)
			assert.Equal(t, loadResult{value: 1}, <-slow)
		})
	})
}

func TestGetOrLoadTTL(t *testing.T) {
	t.Run("positive ttl expires and reloads", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := New[string, int](10)
			defer c.Stop()

			calls := 0
			load := func(context.Context) (int, time.Duration, error) {
				calls++
				return calls, time.Minute, nil
			}

			for _, want := range []int{1, 1} {
				value, err := c.GetOrLoad(t.Context(), "key", load)
				require.NoError(t, err)
				assert.Equal(t, want, value)
			}

			time.Sleep(2 * time.Minute)

			value, err := c.GetOrLoad(t.Context(), "key", load)
			require.NoError(t, err)
			assert.Equal(t, 2, value)
		})
	})

	t.Run("zero ttl behaves as in Set", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := NewWithOptions(Options[string, int]{MaxItems: 10, DefaultTTL: time.Minute})
			defer c.Stop()

			_, err := c.GetOrLoad(t.Context(), "key", func(context.Context) (int, time.Duration, error) {
				return 42, 0, nil
			})
			require.NoError(t, err)

			_, ok := c.Get("key")
			assert.True(t, ok)

			time.Sleep(2 * time.Minute)

			_, ok = c.Get("key")
			assert.False(t, ok)
		})
	})

	t.Run("negative ttl is shared but not stored", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := New[string, int](10)
			defer c.Stop()

			release := make(chan struct{})
			calls := 0
			load := func(context.Context) (int, time.Duration, error) {
				calls++
				<-release
				return 42, -1, nil
			}

			leader := startGetOrLoad(t.Context(), c, "key", load)
			synctest.Wait()
			waiter := startGetOrLoad(t.Context(), c, "key", load)
			synctest.Wait()
			close(release)

			assert.Equal(t, loadResult{value: 42}, <-leader)
			assert.Equal(t, loadResult{value: 42}, <-waiter)
			assert.Equal(t, 1, calls)
			assert.Equal(t, 0, c.Len())
		})
	})
}

func TestGetOrLoadError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New[string, int](10)
		defer c.Stop()

		errLoad := errors.New("load failed")
		release := make(chan struct{})
		calls := 0
		load := func(context.Context) (int, time.Duration, error) {
			calls++
			<-release
			return 0, time.Hour, errLoad
		}

		leader := startGetOrLoad(t.Context(), c, "key", load)
		synctest.Wait()
		waiter := startGetOrLoad(t.Context(), c, "key", load)
		synctest.Wait()
		close(release)

		assert.Equal(t, errLoad, (<-leader).err)
		assert.Equal(t, errLoad, (<-waiter).err)
		assert.Equal(t, 1, calls)
		assert.Equal(t, 0, c.Len())

		_, err := c.GetOrLoad(t.Context(), "key", load)
		assert.Equal(t, errLoad, err)
		assert.Equal(t, 2, calls)
	})
}

func TestGetOrLoadCancellation(t *testing.T) {
	t.Run("canceled waiter leaves while the load continues", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := New[string, int](10)
			defer c.Stop()

			release := make(chan struct{})
			load := func(context.Context) (int, time.Duration, error) {
				<-release
				return 42, 0, nil
			}

			leader := startGetOrLoad(t.Context(), c, "key", load)
			synctest.Wait()

			ctx, cancel := context.WithCancel(t.Context())
			waiter := startGetOrLoad(ctx, c, "key", load)
			synctest.Wait()

			cancel()
			assert.Equal(t, loadResult{err: context.Canceled}, <-waiter)

			close(release)
			assert.Equal(t, loadResult{value: 42}, <-leader)

			value, ok := c.Get("key")
			assert.True(t, ok)
			assert.Equal(t, 42, value)
		})
	})

	t.Run("live waiters load again after the loader is canceled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := New[string, int](10)
			defer c.Stop()

			ctx, cancel := context.WithCancel(t.Context())
			leader := startGetOrLoad(ctx, c, "key", func(ctx context.Context) (int, time.Duration, error) {
				<-ctx.Done()
				return 0, 0, ctx.Err()
			})
			synctest.Wait()

			var calls atomic.Int32
			waiters := make([]<-chan loadResult, 10)
			for i := range waiters {
				waiters[i] = startGetOrLoad(t.Context(), c, "key", func(context.Context) (int, time.Duration, error) {
					calls.Add(1)
					time.Sleep(time.Second)
					return 42, 0, nil
				})
			}
			synctest.Wait()

			cancel()
			assert.Equal(t, loadResult{err: context.Canceled}, <-leader)

			for _, waiter := range waiters {
				assert.Equal(t, loadResult{value: 42}, <-waiter)
			}
			assert.Equal(t, int32(1), calls.Load())
		})
	})

	t.Run("waiter sharing the canceled context does not load", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c := New[string, int](10)
			defer c.Stop()

			ctx, cancel := context.WithCancel(t.Context())
			calls := 0
			load := func(ctx context.Context) (int, time.Duration, error) {
				calls++
				<-ctx.Done()
				return 0, 0, ctx.Err()
			}

			leader := startGetOrLoad(ctx, c, "key", load)
			synctest.Wait()
			waiter := startGetOrLoad(ctx, c, "key", load)
			synctest.Wait()
			cancel()

			assert.Equal(t, loadResult{err: context.Canceled}, <-leader)
			assert.Equal(t, loadResult{err: context.Canceled}, <-waiter)
			assert.Equal(t, 1, calls)
		})
	})

	t.Run("successful load is kept when the loader is canceled", func(t *testing.T) {
		c := New[string, int](10)
		defer c.Stop()

		ctx, cancel := context.WithCancel(t.Context())
		value, err := c.GetOrLoad(ctx, "key", func(context.Context) (int, time.Duration, error) {
			cancel()
			return 42, 0, nil
		})
		require.NoError(t, err)
		assert.Equal(t, 42, value)
		assert.Equal(t, 1, c.Len())
	})
}

func TestGetOrLoadAbort(t *testing.T) {
	tests := []struct {
		name          string
		abort         func()
		wantRecovered any
	}{
		{name: "panic", abort: func() { panic("boom") }, wantRecovered: "boom"},
		{name: "goexit", abort: runtime.Goexit, wantRecovered: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := New[string, int](10)
				defer c.Stop()

				release := make(chan struct{})
				recovered := make(chan any, 1)

				go func() {
					defer func() { recovered <- recover() }()

					_, _ = c.GetOrLoad(t.Context(), "key", func(context.Context) (int, time.Duration, error) {
						<-release
						tt.abort()
						return 0, 0, nil
					})
				}()
				synctest.Wait()

				waiter := startGetOrLoad(t.Context(), c, "key", func(context.Context) (int, time.Duration, error) {
					return 42, 0, nil
				})
				synctest.Wait()
				close(release)

				assert.Equal(t, tt.wantRecovered, <-recovered)
				assert.Equal(t, loadResult{value: 42}, <-waiter)
				assert.Empty(t, c.flights)
			})
		})
	}
}

func TestGetOrLoadConcurrentWrites(t *testing.T) {
	t.Run("loaded value overwrites writes made during the load", func(t *testing.T) {
		c := New[string, int](10)
		defer c.Stop()

		_, err := c.GetOrLoad(t.Context(), "key", func(context.Context) (int, time.Duration, error) {
			c.Set("key", 1, 0)
			c.Delete("key")
			c.Set("key", 2, 0)
			return 3, 0, nil
		})
		require.NoError(t, err)

		value, ok := c.Get("key")
		assert.True(t, ok)
		assert.Equal(t, 3, value)
	})

	t.Run("negative ttl leaves a value set during the load", func(t *testing.T) {
		c := New[string, int](10)
		defer c.Stop()

		loaded, err := c.GetOrLoad(t.Context(), "key", func(context.Context) (int, time.Duration, error) {
			c.Set("key", 1, 0)
			return 2, -1, nil
		})
		require.NoError(t, err)
		assert.Equal(t, 2, loaded)

		value, ok := c.Get("key")
		assert.True(t, ok)
		assert.Equal(t, 1, value)
	})
}

func TestJoinFlight(t *testing.T) {
	t.Run("value stored since the first lookup starts no flight", func(t *testing.T) {
		c := New[string, int](10)
		defer c.Stop()

		c.Set("key", 42, 0)

		f, leader := c.joinFlight("key")
		assert.Nil(t, f)
		assert.False(t, leader)
		assert.Empty(t, c.flights)
	})
}

func TestGetOrLoadHitAllocations(t *testing.T) {
	c := New[string, int](10)
	defer c.Stop()

	c.Set("key", 42, 0)
	ctx := t.Context()
	load := func(context.Context) (int, time.Duration, error) { return 0, 0, nil }

	getAllocs := testing.AllocsPerRun(1000, func() {
		c.Get("key")
	})
	loadAllocs := testing.AllocsPerRun(1000, func() {
		_, _ = c.GetOrLoad(ctx, "key", load)
	})

	assert.Equal(t, getAllocs, loadAllocs)
}

func BenchmarkGetOrLoad(b *testing.B) {
	load := func(context.Context) (int, time.Duration, error) { return 42, 0, nil }

	b.Run("hit", func(b *testing.B) {
		c := New[string, int](1000)
		defer c.Stop()

		c.Set("key", 42, 0)
		ctx := b.Context()

		b.ReportAllocs()
		for b.Loop() {
			_, _ = c.GetOrLoad(ctx, "key", load)
		}
	})

	b.Run("miss", func(b *testing.B) {
		c := New[int, int](1000)
		defer c.Stop()

		ctx := b.Context()
		key := 0

		b.ReportAllocs()
		for b.Loop() {
			_, _ = c.GetOrLoad(ctx, key, load)
			key++
		}
	})
}
