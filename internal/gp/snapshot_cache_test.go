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
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSnapshotCacheReturnsFreshValue(t *testing.T) {
	var loads atomic.Int32
	cache := NewSnapshotCache(time.Minute, time.Second, func(context.Context) (int, error) {
		return int(loads.Add(1)), nil
	})
	first, err := cache.Get(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, 1, first.Value)
	assert.False(t, first.FromCache)

	second, err := cache.Get(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, 1, second.Value)
	assert.True(t, second.FromCache)
	assert.False(t, second.Stale)
	assert.Equal(t, int32(1), loads.Load())

	forced, err := cache.Get(context.Background(), true)
	require.NoError(t, err)
	assert.Equal(t, 2, forced.Value)
	assert.False(t, forced.FromCache)
}

func TestSnapshotCacheServesStaleValueWhileRefreshing(t *testing.T) {
	var loads atomic.Int32
	release := make(chan struct{})
	cache := NewSnapshotCache(time.Minute, time.Second, func(context.Context) (int, error) {
		n := loads.Add(1)
		if n > 1 {
			<-release
		}
		return int(n), nil
	})
	now := time.Now()
	cache.now = func() time.Time { return now }
	_, err := cache.Get(context.Background(), false)
	require.NoError(t, err)

	now = now.Add(2 * time.Minute)
	stale, err := cache.Get(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, 1, stale.Value)
	assert.True(t, stale.Stale)

	close(release)
	require.Eventually(t, func() bool {
		result, ok := cache.Peek()
		return ok && result.Value == 2
	}, time.Second, 5*time.Millisecond)
}

func TestSnapshotCacheSharesConcurrentLoads(t *testing.T) {
	var loads atomic.Int32
	release := make(chan struct{})
	cache := NewSnapshotCache(time.Minute, time.Second, func(context.Context) (int, error) {
		loads.Add(1)
		<-release
		return 7, nil
	})
	var wg sync.WaitGroup
	results := make(chan int, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := cache.Get(context.Background(), false)
			if err == nil {
				results <- result.Value
			}
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(results)
	count := 0
	for value := range results {
		assert.Equal(t, 7, value)
		count++
	}
	assert.Equal(t, 10, count)
	assert.Equal(t, int32(1), loads.Load())
}

func TestSnapshotCacheInvalidateDropsRunningLoad(t *testing.T) {
	var loads atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	cache := NewSnapshotCache(time.Minute, time.Second, func(context.Context) (int32, error) {
		load := loads.Add(1)
		if load == 1 {
			close(started)
			<-release
		}
		return load, nil
	})
	old := make(chan int32)
	go func() {
		result, _ := cache.Get(context.Background(), false)
		old <- result.Value
	}()
	<-started
	cache.Invalidate()

	result, err := cache.Get(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, int32(2), result.Value, "a reader after Invalidate must not get the old load")

	close(release)
	assert.Equal(t, int32(1), <-old)
	result, err = cache.Get(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, int32(2), result.Value, "the old load must not replace the new value")
}

func TestSnapshotCacheDoesNotCacheErrors(t *testing.T) {
	var loads atomic.Int32
	cache := NewSnapshotCache(time.Minute, time.Second, func(context.Context) (int, error) {
		if loads.Add(1) == 1 {
			return 0, errors.New("boom")
		}
		return 3, nil
	})
	_, err := cache.Get(context.Background(), false)
	require.EqualError(t, err, "boom")
	result, err := cache.Get(context.Background(), false)
	require.NoError(t, err)
	assert.Equal(t, 3, result.Value)
}

func TestSnapshotCacheWaitHonoursContext(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	cache := NewSnapshotCache(time.Minute, time.Second, func(context.Context) (int, error) {
		<-release
		return 1, nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err := cache.Get(ctx, false)
	require.ErrorIs(t, err, context.DeadlineExceeded)
}
