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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
)

func getErrors(t *testing.T, server *Server, query string, wantStatus int) errorsResponse {
	t.Helper()
	recorder := httptest.NewRecorder()
	server.handleGetErrors(recorder, httptest.NewRequest(http.MethodGet, "/api/errors?"+query, nil))
	require.Equal(t, wantStatus, recorder.Code, recorder.Body.String())
	var response errorsResponse
	if wantStatus == http.StatusOK {
		require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	}
	return response
}

func TestHandleGetErrors(t *testing.T) {
	at := time.Now().UTC().Truncate(time.Hour)
	cluster := logerrors.NewCluster(5000, 24*time.Hour)
	group := func(id uint64, segindex, ssid int32, severity, state string, count int64, age time.Duration) *pb.LogErrorGroup {
		stamp := timestamppb.New(at.Add(-age))
		return &pb.LogErrorGroup{
			Id: id, Segindex: segindex, Ssid: ssid, Ccnt: ssid, Severity: severity, Sqlstate: state, Count: count,
			FirstTime: stamp, LastTime: stamp, Samples: []*pb.LogErrorSample{{Time: stamp, Message: "m"}},
		}
	}
	cluster.Apply("sdw1", &pb.GetLogErrorsResponse{Enabled: true, Groups: []*pb.LogErrorGroup{
		group(1, 0, 16, "ERROR", "22012", 2, time.Minute),
		group(2, 1, 16, "ERROR", "22012", 2, time.Minute),
		group(3, 1, 0, "FATAL", "28P01", 3, 3*time.Hour),
	}, Sources: []*pb.LogErrorSource{{DataDir: "/d", Error: "permission denied"}}}, nil, at)
	cluster.Apply("cdw", &pb.GetLogErrorsResponse{Enabled: true, Groups: []*pb.LogErrorGroup{
		group(1, -1, 17, "WARNING", "01000", 2, 0),
	}}, nil, at)
	server := &Server{logErrors: cluster}

	response := getErrors(t, server, "", http.StatusOK)
	assert.True(t, response.Enabled)
	assert.Equal(t, 4, response.TotalGroups)
	assert.Equal(t, map[string]int64{"ERROR": 4, "FATAL": 3, "WARNING": 2}, response.Counts)
	assert.Equal(t, "cdw/1", response.Groups[0].ID, "newest first")
	require.Len(t, response.Hosts, 2)
	assert.Equal(t, logerrors.HostProblem, response.Hosts[1].State)
	assert.Equal(t, "permission denied", response.Hosts[1].Sources[0].Error)

	for query, want := range map[string]int{
		"host=sdw1":           3,
		"segment=1":           2,
		"segment=-1":          1,
		"severity=error":      2,
		"sqlstate=22012":      2,
		"sqlstate=28":         1,
		"scope=query":         3,
		"scope=server":        1,
		"ssid=16&ccnt=16":     2,
		"host=sdw1&segment=0": 1,
		"from=" + at.Add(-time.Hour).Format(time.RFC3339): 3,
		"to=" + at.Add(-time.Hour).Format(time.RFC3339):   1,
	} {
		assert.Equal(t, want, getErrors(t, server, query, http.StatusOK).TotalGroups, query)
	}

	response = getErrors(t, server, "severity=FATAL", http.StatusOK)
	assert.Equal(t, map[string]int64{"ERROR": 4, "FATAL": 3, "WARNING": 2}, response.Counts, "all severities")

	ids := func(query string) (ids []string) {
		response := getErrors(t, server, query, http.StatusOK)
		assert.Equal(t, 4, response.TotalGroups, query)
		for _, g := range response.Groups {
			ids = append(ids, g.ID)
		}
		return ids
	}
	assert.Equal(t, []string{"cdw/1", "sdw1/1", "sdw1/2"}, ids("page_size=3"))
	assert.Equal(t, []string{"sdw1/3"}, ids("page_size=3&page=2"))
	assert.Equal(t, []string{"sdw1/3"}, ids("page_size=3&page=9"), "the last page")
	assert.Equal(t, []string{"sdw1/3"}, ids("page_size=1&sort=count"))

	for _, query := range []string{"page=0", "page_size=x", "sort=name", "segment=x", "ssid=99999999999", "from=yesterday", "scope=all"} {
		getErrors(t, server, query, http.StatusBadRequest)
	}
}

func TestHandleGetErrorsDisabled(t *testing.T) {
	response := getErrors(t, &Server{}, "", http.StatusOK)
	assert.False(t, response.Enabled)
	assert.Empty(t, response.Groups)
}
