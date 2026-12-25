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

package httpui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
	ygrpc "github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestExtensionsMetadata(t *testing.T) {
	oldAvailable, hadOldAvailable := gp.GetCachedItem(gp.AvailableExtensionsConfig)
	t.Cleanup(func() {
		if hadOldAvailable {
			gp.SetCachedItem(gp.AvailableExtensionsConfig, oldAvailable)
		} else {
			gp.DeleteCachedItem(gp.AvailableExtensionsConfig)
		}
	})
	gp.SetCachedItem(gp.AvailableExtensionsConfig, &gp.CacheItem{
		Status: gp.CacheOk, RefreshDate: time.Now(),
		ItemValue: []gp.PgAvailableExtension{
			{Name: "hstore", DefaultVersion: "1.8", Comment: "key-value pairs"},
			{Name: "pgcrypto", DefaultVersion: "1.3", Comment: "cryptographic functions"},
		},
	})
	old, hadOld := gp.GetCachedItem(gp.ExtensionsConfig)
	t.Cleanup(func() {
		if hadOld {
			gp.SetCachedItem(gp.ExtensionsConfig, old)
		} else {
			gp.DeleteCachedItem(gp.ExtensionsConfig)
		}
	})
	gp.SetCachedItem(gp.ExtensionsConfig, &gp.CacheItem{
		Status: gp.CacheOk, RefreshDate: time.Now(),
		ItemValue: gp.AllDatabaseExtensions{
			"postgres": {Extensions: []gp.PgExtension{
				{ExtName: "available", ExtVersion: "1.0", DefaultVersion: "2.0", Comment: "Extension description"},
				{ExtName: "missing-control-file", ExtVersion: "1.0"},
			}},
		},
	})
	server, mux := newTestMux()
	server.grpcServer = ygrpc.NewGetCoordinatorInfoServer("test", zap.NewNop().Sugar(), 0, nil, time.Minute, false)
	for _, path := range []string{"/api/extensions", "/api/extensions?database_name=postgres"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, w.Code)
		var body struct {
			Databases []struct {
				DatabaseName string
				Extensions   []struct {
					Name, InstalledVersion, DefaultVersion, Comment string
				}
			}
			Available []struct {
				Name, DefaultVersion, Comment string
			}
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Len(t, body.Databases, 1)
		require.Equal(t, "postgres", body.Databases[0].DatabaseName)
		extensions := body.Databases[0].Extensions
		require.Len(t, extensions, 2)
		require.Equal(t, "1.0", extensions[0].InstalledVersion)
		require.Equal(t, "2.0", extensions[0].DefaultVersion)
		require.Equal(t, "Extension description", extensions[0].Comment)
		require.Equal(t, "missing-control-file", extensions[1].Name)
		require.Empty(t, extensions[1].DefaultVersion)
		require.Empty(t, extensions[1].Comment)
		require.Len(t, body.Available, 2)
		require.Equal(t, "hstore", body.Available[0].Name)
		require.Equal(t, "1.8", body.Available[0].DefaultVersion)
		require.Equal(t, "key-value pairs", body.Available[0].Comment)
	}
}

func TestExtensionsRefreshSkipsTheCache(t *testing.T) {
	keys := []string{gp.ExtensionsConfig, gp.AvailableExtensionsConfig}
	for _, key := range keys {
		old, had := gp.GetCachedItem(key)
		t.Cleanup(func() {
			gp.DeleteCachedItem(key)
			if had {
				gp.SetCachedItem(key, old)
			}
		})
	}
	gp.SetCachedItem(gp.ExtensionsConfig, &gp.CacheItem{
		Status: gp.CacheOk, RefreshDate: time.Now(), ItemValue: gp.AllDatabaseExtensions{},
	})
	gp.SetCachedItem(gp.AvailableExtensionsConfig, &gp.CacheItem{
		Status: gp.CacheOk, RefreshDate: time.Now(), ItemValue: []gp.PgAvailableExtension{},
	})
	server, mux := newTestMux()
	server.grpcServer = ygrpc.NewGetCoordinatorInfoServer("test", zap.NewNop().Sugar(), 0, nil, time.Minute, false)
	get := func(path string) int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Code
	}
	require.Equal(t, http.StatusOK, get("/api/extensions"))
	// There is no database here, so a request that skips the cache fails.
	require.Equal(t, http.StatusInternalServerError, get("/api/extensions?refresh=true"))
	for _, key := range keys {
		_, cached := gp.GetCachedItem(key)
		require.False(t, cached, key)
	}
}

func TestExtensionConsistencyResponse(t *testing.T) {
	got := extensionConsistencyResponse(&gp.ExtensionConsistency{Extensions: []gp.ExtensionCheck{
		{Name: "a"},
		{Name: "b", Problems: []gp.ExtensionProblem{{Host: "sdw1", Message: "extension files are missing"}}},
	}})
	require.True(t, got.Checked)
	require.Equal(t, "consistent", got.Results[0].CheckStatus)
	require.NotNil(t, got.Results[0].Problems)
	require.Equal(t, "inconsistent", got.Results[1].CheckStatus)
	require.False(t, got.Results[1].IsConsistent)
	require.Equal(t, 1, got.Summary.ConsistentCount)
	require.Equal(t, 1, got.Summary.InconsistentCount)
}
