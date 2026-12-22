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
	"fmt"
	"net/http"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
)

const (
	maxBatchCancelQueries  = 100
	batchCancelConcurrency = 4

	// batchCancelTimeout bounds the whole batch. Items not finished by then
	// are reported as failed.
	batchCancelTimeout = time.Minute
)

// Outcomes of one query in a batch cancel.
const (
	cancelStatusCancelled = "cancelled"
	cancelStatusChanged   = "changed"
	cancelStatusNotFound  = "not_found"
	cancelStatusFailed    = "failed"
)

type batchCancelKey struct {
	SSID int32 `json:"ssid"`
	CCNT int32 `json:"ccnt"`
}

// terminateQueriesRequest is the JSON request body for POST /api/action/terminate-queries.
type terminateQueriesRequest struct {
	Queries []batchCancelKey `json:"queries"`
	Reason  string           `json:"reason"`
}

type batchCancelResult struct {
	batchCancelKey
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}

// handleTerminateQueries handles POST /api/action/terminate-queries. Every
// query goes through the same check as a single cancel. The response is 200
// with one result per query, in request order without duplicates.
func (s *Server) handleTerminateQueries(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.actionServerReady(w) {
		return
	}
	if !validateActionRequest(w, r) {
		return
	}
	var body terminateQueriesRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if len(body.Queries) == 0 {
		writeJSONError(w, http.StatusBadRequest, "queries is required")
		return
	}
	if len(body.Queries) > maxBatchCancelQueries {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("at most %d queries can be cancelled at once", maxBatchCancelQueries))
		return
	}
	seen := make(map[batchCancelKey]bool, len(body.Queries))
	keys := make([]batchCancelKey, 0, len(body.Queries))
	for _, key := range body.Queries {
		if key.SSID == 0 {
			writeJSONError(w, http.StatusBadRequest, "ssid is required for every query")
			return
		}
		if !seen[key] {
			seen[key] = true
			keys = append(keys, key)
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), batchCancelTimeout)
	defer cancel()
	user, owner := requestUser(r), requestOwner(r)
	results := make([]batchCancelResult, len(keys))
	items := make([]actionItem, len(keys))
	slots := make(chan struct{}, batchCancelConcurrency)
	var wg sync.WaitGroup
	for i, key := range keys {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() {
				<-slots
				wg.Done()
			}()
			result, httpStatus := s.cancelOne(ctx, key, body.Reason, user, owner)
			results[i] = result
			items[i] = actionItem{target: describeQuery(key.SSID, key.CCNT, body.Reason), status: httpStatus}
		}()
	}
	wg.Wait()

	recordActionItems(w, items)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// cancelOne cancels one query of a batch. The returned HTTP status is the one
// a single cancel would have had; it goes to the audit log. With an owner, a
// query of another user has the same result as a missing one.
func (s *Server) cancelOne(ctx context.Context, key batchCancelKey, reason, user, owner string) (batchCancelResult, int) {
	result := batchCancelResult{batchCancelKey: key}
	// Do not start on items that are left after a timeout or a disconnect.
	if ctx.Err() != nil {
		result.Status, result.Message = cancelStatusFailed, "not attempted: the request timed out or was closed"
		return result, http.StatusInternalServerError
	}
	resp, err := s.actionServer.TerminateQuery(ctx, &pbm.TerminateQueryRequest{
		QueryKey:    &pbc.QueryKey{Ssid: key.SSID, Ccnt: key.CCNT},
		Reason:      reason,
		RequestedBy: user,
		Owner:       owner,
	})
	switch {
	case status.Code(err) == codes.FailedPrecondition:
		result.Status, result.Message = cancelStatusChanged, status.Convert(err).Message()
		return result, http.StatusConflict
	case status.Code(err) == codes.NotFound:
		result.Status, result.Message = cancelStatusNotFound, status.Convert(err).Message()
		return result, http.StatusNotFound
	case err != nil:
		s.logger.Errorf("UI batch cancel of query %d/%d failed: %v", key.SSID, key.CCNT, err)
		result.Status, result.Message = cancelStatusFailed, status.Convert(err).Message()
		return result, http.StatusInternalServerError
	case resp.GetStatusCode() != pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_SUCCESS:
		result.Status, result.Message = cancelStatusFailed, resp.GetStatusText()
		return result, http.StatusInternalServerError
	}
	result.Status = cancelStatusCancelled
	return result, http.StatusOK
}
