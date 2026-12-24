// Licensed to the Apache Software Foundation (ASF) under one or more
// contributor license agreements. See the NOTICE file distributed
// with this work for additional information regarding copyright
// ownership. The ASF licenses this file to You under the Apache
// License, Version 2.0 (the "License"); you may not use this file
// except in compliance with the License. You may obtain a copy of the
// License at
//
//    http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
// implied. See the License for the specific language governing
// permissions and limitations under the License.

package gp

import (
	"context"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// SnapshotLoader computes a fresh snapshot. It gets its own context with the
// cache's load timeout, not the caller's request context, so a slow load
// keeps running after the HTTP request that started it has timed out and the
// next request can use the result.
type SnapshotLoader[T any] func(ctx context.Context) (T, error)

// SnapshotResult is a value read from a SnapshotCache.
type SnapshotResult[T any] struct {
	Value    T
	LoadedAt time.Time
	// FromCache is true when the value was not computed for this call.
	FromCache bool
	// Stale is true when the value is older than the TTL; a background
	// refresh has been started.
	Stale bool
}

// SnapshotCache keeps the last good result of an expensive, read-only query
// (TTL cache). Concurrent loads share one call (single-flight). When the
// cached value has expired it is still returned at once while a refresh runs
// in the background (stale-while-revalidate). Errors are not cached.
type SnapshotCache[T any] struct {
	ttl         time.Duration
	loadTimeout time.Duration
	load        SnapshotLoader[T]
	now         func() time.Time

	group singleflight.Group
	mu    sync.Mutex
	value T
	at    time.Time
	has   bool
	// invalidated counts the calls of Invalidate.
	invalidated int
}

// NewSnapshotCache returns a cache that reloads values older than ttl. Each
// load may run for at most loadTimeout.
func NewSnapshotCache[T any](ttl, loadTimeout time.Duration, load SnapshotLoader[T]) *SnapshotCache[T] {
	return &SnapshotCache[T]{ttl: ttl, loadTimeout: loadTimeout, load: load, now: time.Now}
}

// Get returns the cached value. A fresh value is returned as is; an expired
// value is returned as stale and refreshed in the background. Without any
// value, or with force set, Get waits for a load (or for ctx to end).
func (c *SnapshotCache[T]) Get(ctx context.Context, force bool) (SnapshotResult[T], error) {
	if !force {
		if result, ok := c.Peek(); ok {
			return result, nil
		}
	}
	select {
	case res := <-c.refresh():
		if res.Err != nil {
			var zero SnapshotResult[T]
			return zero, res.Err
		}
		return res.Val.(SnapshotResult[T]), nil
	case <-ctx.Done():
		var zero SnapshotResult[T]
		return zero, ctx.Err()
	}
}

// Peek returns the cached value without waiting. When the value is missing
// or expired it starts a background refresh. ok is false when there is no
// value yet.
func (c *SnapshotCache[T]) Peek() (SnapshotResult[T], bool) {
	c.mu.Lock()
	value, at, has := c.value, c.at, c.has
	c.mu.Unlock()
	expired := !has || c.now().Sub(at) >= c.ttl
	if expired {
		c.refresh()
	}
	if !has {
		return SnapshotResult[T]{}, false
	}
	return SnapshotResult[T]{Value: value, LoadedAt: at, FromCache: true, Stale: expired}, true
}

// Invalidate drops the cached value. The result of a load that is running now
// is not kept, and the next reader starts a new one.
func (c *SnapshotCache[T]) Invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	var zero T
	c.value, c.at, c.has = zero, time.Time{}, false
	c.invalidated++
	c.group.Forget("load")
}

func (c *SnapshotCache[T]) refresh() <-chan singleflight.Result {
	return c.group.DoChan("load", func() (interface{}, error) {
		ctx, cancel := context.WithTimeout(context.Background(), c.loadTimeout)
		defer cancel()
		c.mu.Lock()
		invalidated := c.invalidated
		c.mu.Unlock()
		value, err := c.load(ctx)
		if err != nil {
			return nil, err
		}
		at := c.now()
		c.mu.Lock()
		if invalidated == c.invalidated {
			c.value, c.at, c.has = value, at, true
		}
		c.mu.Unlock()
		return SnapshotResult[T]{Value: value, LoadedAt: at}, nil
	})
}
