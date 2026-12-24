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

package recommendations

import (
	"context"
	"sync"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"go.uber.org/zap"
)

// loadTimeout bounds one background snapshot run. It is longer than any
// HTTP request timeout on purpose: a slow scan keeps going after the request
// that started it gives up, and the next request gets the result.
const loadTimeout = 10 * time.Minute

// Service caches the last recommendation snapshot. The catalog scan runs at
// most once at a time; while a snapshot is older than the TTL, callers get
// the old one at once and a refresh runs in the background. Only the first
// call (or a forced refresh) waits for the scan.
type Service struct {
	log  *zap.SugaredLogger
	load loader

	mu sync.Mutex
	// base holds the limits of the config file, cfg the ones in use.
	base, cfg config.RecommendationsConfig
	cache     *gp.SnapshotCache[*gp.RecommendationSnapshot]
	saved     savedLimits
	savedErr  error
}

type loader func(context.Context, config.RecommendationsConfig) (*gp.RecommendationSnapshot, error)

func NewService(cfg config.RecommendationsConfig, log *zap.SugaredLogger) *Service {
	return newService(cfg, log, gp.GetRecommendations)
}

func newService(cfg config.RecommendationsConfig, log *zap.SugaredLogger, load loader) *Service {
	s := &Service{base: cfg, log: log, load: load}
	if s.saved, s.savedErr = loadLimits(cfg.SettingsFile); s.savedErr != nil {
		log.Errorf("recommendations: using the limits of the config file, could not load %s: %v", cfg.SettingsFile, s.savedErr)
	}
	s.applyLocked()
	return s
}

// applyLocked puts the limits into use. The new cache is empty, so no result of
// the old limits is served, not even from a scan that still runs.
func (s *Service) applyLocked() {
	cfg := s.base
	if s.saved.Limits != nil {
		s.saved.Limits.applyTo(&cfg)
	}
	s.cfg = cfg
	s.cache = gp.NewSnapshotCache(cfg.CacheTTL, loadTimeout, func(ctx context.Context) (*gp.RecommendationSnapshot, error) {
		snapshot, err := s.load(ctx, cfg)
		if err != nil {
			s.log.Warnf("recommendations snapshot failed: %v", err)
			return nil, err
		}
		s.log.Debugf("recommendations snapshot generated in %dms with %d items", snapshot.DurationMs, len(snapshot.Recommendations))
		return snapshot, nil
	})
}

// Config returns the thresholds in use.
func (s *Service) Config() config.RecommendationsConfig {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// Result is a snapshot with the state of the limits it was made with.
type Result struct {
	Snapshot  *gp.RecommendationSnapshot
	FromCache bool
	Limits    LimitsState
}

// Get returns the cached snapshot, or waits for the first one. force waits
// for a new snapshot.
func (s *Service) Get(ctx context.Context, force bool) (Result, error) {
	s.mu.Lock()
	cache, limits := s.cache, s.limitsStateLocked()
	s.mu.Unlock()
	result, err := cache.Get(ctx, force)
	if err != nil {
		return Result{}, err
	}
	return Result{Snapshot: result.Value, FromCache: result.FromCache, Limits: limits}, nil
}
