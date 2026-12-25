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

package httpcsv

import (
	"context"
	"encoding/csv"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/gp/stat_activity"
	ygrpc "github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// ownActivity lists one session of Command Center itself and one of a user.
type ownActivity struct{}

func (ownActivity) Start(context.Context) error { return nil }
func (ownActivity) Stop()                       {}
func (ownActivity) ListAllSessions(context.Context) ([]stat_activity.SessionPid, error) {
	return nil, nil
}
func (ownActivity) List(context.Context) ([]*gp.GpStatActivity, error) {
	own, psql := config.OwnApplicationName, "psql"
	return []*gp.GpStatActivity{
		{SessID: 1, Usename: "cc", Datname: "db", ApplicationName: &own},
		{SessID: 2, Usename: "cc", Datname: "db", ApplicationName: &psql},
	}, nil
}

func newOwnActivityServer() *ygrpc.GetCoordinatorInfoServer {
	log := zap.NewNop().Sugar()
	queries := storage.NewRunningQueriesStorage()
	background := coordinator.NewBackgroundStorage(log, gp.NewSessionsStorage(log, queries, nil), queries,
		storage.NewAggregatedStorage(log), nil, ownActivity{}, nil)
	server := ygrpc.NewGetCoordinatorInfoServer("test", log, 0, background, time.Minute, false)
	server.SetServiceRole("cc")
	return server
}

func TestShowOwn(t *testing.T) {
	mux := http.NewServeMux()
	NewHandler(zap.NewNop().Sugar(), newOwnActivityServer()).RegisterRoutes(mux)

	for _, test := range []struct {
		query  string
		rows   int
		hidden string
	}{
		{query: "", rows: 1, hidden: "1"},
		{query: "?show_own=true", rows: 2, hidden: ""},
	} {
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/csv/sessions"+test.query, nil))
		require.Equal(t, http.StatusOK, recorder.Code)
		records, err := csv.NewReader(recorder.Body).ReadAll()
		require.NoError(t, err)
		assert.Len(t, records, test.rows+1) // header row
		assert.Equal(t, test.hidden, recorder.Header().Get("X-Hidden-Own-Count"))
	}
}
