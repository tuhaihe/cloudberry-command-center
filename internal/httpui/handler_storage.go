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
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/metricshistory"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

const (
	storageTableLimit = 50
	// storageSkewLimit is per database.
	storageSkewLimit = 20
	forecastTimeout  = 3 * time.Second
)

type storageTable struct {
	Database string `json:"database"`
	*gp.TableInfo
}

type storageResponse struct {
	*gp.StorageOverview
	// Schemas, Tables and Skew come from the last maintenance scan.
	Schemas []gp.StorageSchema `json:"schemas"`
	Tables  []storageTable     `json:"tables"`
	Skew    []gp.StorageSkew   `json:"skew"`
	// ScannedAt is the oldest scan among the databases, nil without a scan.
	ScannedAt      *time.Time         `json:"scannedAt"`
	SkewCheckedAt  *time.Time         `json:"skewCheckedAt"`
	SkewMaxTables  int                `json:"skewMaxTables"`
	DatabaseErrors []gp.DatabaseError `json:"databaseErrors"`

	HostDisks      []*storage.HostFilesystemInfo `json:"hostDisks"`
	HostDisksError string                        `json:"hostDisksError,omitempty"`
	// Forecasts needs the filesystem history in ClickHouse.
	Forecasts      []metricshistory.DiskForecast `json:"forecasts"`
	ForecastsError string                        `json:"forecastsError,omitempty"`
}

// older returns the earlier of two times; nil is unknown.
func older(a, b *time.Time) *time.Time {
	if a == nil || (b != nil && b.Before(*a)) {
		return b
	}
	return a
}

func (response *storageResponse) addScans(scans []*gp.DatabaseScan) {
	for _, scan := range scans {
		response.ScannedAt = older(response.ScannedAt, &scan.ScannedAt)
		response.SkewCheckedAt = older(response.SkewCheckedAt, scan.SkewCheckedAt)
		response.Schemas = append(response.Schemas, scan.SchemaSizes()...)
		for i := range scan.Tables[:min(len(scan.Tables), storageTableLimit)] {
			response.Tables = append(response.Tables, storageTable{Database: scan.Database, TableInfo: &scan.Tables[i]})
		}
		// The most uneven tables come first; 0 is an even or empty table.
		for _, skew := range scan.Skew[:min(len(scan.Skew), storageSkewLimit)] {
			if skew.Coefficient > 0 {
				response.Skew = append(response.Skew, skew)
			}
		}
	}
	slices.SortStableFunc(response.Schemas, func(a, b gp.StorageSchema) int {
		return int(b.TableBytes+b.IndexBytes) - int(a.TableBytes+a.IndexBytes)
	})
	slices.SortStableFunc(response.Tables, func(a, b storageTable) int { return int(b.SizeBytes() - a.SizeBytes()) })
	response.Tables = response.Tables[:min(len(response.Tables), storageTableLimit)]
}

// diskForecasts gives up early: the page is useful without them.
func (s *Server) diskForecasts(ctx context.Context) ([]metricshistory.DiskForecast, error) {
	ctx, cancel := context.WithTimeout(ctx, forecastTimeout)
	defer cancel()
	return s.tableHistory.DiskForecasts(ctx)
}

// handleGetStorage handles GET /api/storage. Add ?refresh=true to reload the
// sizes of the databases and the spill files. Sizes of tables are as of the
// last maintenance scan.
func (s *Server) handleGetStorage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.grpcServerReady(w) {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	refresh := r.URL.Query().Get("refresh") == "true" || r.URL.Query().Get("refresh") == "1"
	overview, err := gp.GetStorageOverview(ctx, refresh)
	if errors.Is(err, context.DeadlineExceeded) {
		// The snapshot keeps loading in the background; a retry picks it up.
		writeJSONError(w, http.StatusServiceUnavailable, "storage overview is still being collected; retry in a moment")
		return
	}
	if err != nil {
		s.logger.Errorf("UI GetStorageOverview error: %v", err)
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("error: %v", err))
		return
	}

	response := storageResponse{
		StorageOverview: overview,
		Schemas:         make([]gp.StorageSchema, 0),
		Tables:          make([]storageTable, 0),
		Skew:            make([]gp.StorageSkew, 0),
		DatabaseErrors:  make([]gp.DatabaseError, 0),
		HostDisks:       make([]*storage.HostFilesystemInfo, 0),
		Forecasts:       make([]metricshistory.DiskForecast, 0),
	}
	if s.recommendationService != nil {
		scans, failures := s.recommendationService.Databases()
		response.SkewMaxTables = s.recommendationService.Config().SkewMaxTables
		response.DatabaseErrors = append(response.DatabaseErrors, failures...)
		response.addScans(scans)
	}
	hostDisks, err := s.grpcServer.GetHostFilesystems()
	if err != nil {
		s.logger.Warnf("UI GetHostFilesystems error (storage queries still available): %v", err)
		response.HostDisksError = err.Error()
	} else if hostDisks != nil {
		response.HostDisks = hostDisks
	}
	if s.tableHistory == nil {
		response.ForecastsError = "A forecast needs the metric history in ClickHouse."
	} else if forecasts, err := s.diskForecasts(ctx); err != nil {
		s.logger.Warnf("UI disk forecast error: %v", err)
		response.ForecastsError = "The history in ClickHouse could not be read; see the service log."
	} else {
		response.Forecasts = forecasts
	}

	writeJSON(w, http.StatusOK, response)
}
