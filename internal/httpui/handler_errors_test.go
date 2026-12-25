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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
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
	assert.Equal(t, "memory", response.Source)
	assert.False(t, response.LongRange.Available)
	assert.NotEmpty(t, response.LongRange.Reason)
	assert.Equal(t, 86400.0, response.LongRange.MemorySeconds)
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

// fakeErrorArchive has one group, and remembers the last request.
type fakeErrorArchive struct {
	err    error
	calls  int
	filter logerrors.Filter
	page   logerrors.Page
}

func (a *fakeErrorArchive) GetLogErrors(_ context.Context, filter logerrors.Filter, page logerrors.Page) (*logerrors.Result, error) {
	a.calls++
	a.filter, a.page = filter, page
	return &logerrors.Result{Counts: map[string]int64{"ERROR": 5}, Total: 1, Groups: []logerrors.HostGroup{
		{Host: "sdw1", Epoch: "old", LogErrorGroup: &pb.LogErrorGroup{Id: 1, Severity: "ERROR", Count: 5}},
	}}, a.err
}

func TestErrorsFromTheArchive(t *testing.T) {
	now := time.Now()
	ago := func(age time.Duration) string { return now.Add(-age).UTC().Format(time.RFC3339) }
	memory := func(dropped uint64) *logerrors.Cluster {
		cluster := logerrors.NewCluster(5000, 24*time.Hour)
		stamp := timestamppb.New(now)
		cluster.Apply("sdw1", &pb.GetLogErrorsResponse{Enabled: true, DroppedGroups: dropped, Groups: []*pb.LogErrorGroup{
			{Id: 1, Ssid: 16, Ccnt: 1, Severity: "ERROR", Count: 1, FirstTime: stamp, LastTime: stamp},
		}}, nil, now)
		return cluster
	}
	for _, test := range []struct {
		name, query string
		dropped     uint64
		archive     bool
	}{
		{"no range", "", 0, false},
		{"the default range of the UI", "from=" + ago(24*time.Hour+time.Minute), 0, false},
		{"a longer range", "from=" + ago(3*24*time.Hour), 0, true},
		{"a range that ends before memory starts", "to=" + ago(3*24*time.Hour), 0, true},
		{"a range that ends just before memory starts", "to=" + ago(24*time.Hour+time.Minute), 0, true},
		{"a query in memory", "ssid=16&ccnt=1", 0, false},
		{"a query in memory without this severity", "ssid=16&ccnt=1&severity=FATAL", 0, false},
		{"an unknown query", "ssid=17&ccnt=1", 0, true},
		{"a recent query without errors", "ssid=17&ccnt=1&from=" + ago(time.Hour), 0, false},
		{"a recent query whose errors were perhaps removed", "ssid=17&ccnt=1&from=" + ago(time.Hour), 3, true},
		{"an old query with the session number of a new one", "ssid=16&ccnt=1&from=" + ago(48*time.Hour) + "&to=" + ago(47*time.Hour), 0, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			archive := &fakeErrorArchive{}
			response := getErrors(t, &Server{logErrors: memory(test.dropped), logErrorArchive: archive}, test.query, http.StatusOK)
			assert.True(t, response.LongRange.Available)
			assert.Empty(t, response.LongRange.Reason)
			assert.Len(t, response.Hosts, 1)
			if !test.archive {
				assert.Zero(t, archive.calls)
				assert.Equal(t, "memory", response.Source)
				return
			}
			assert.Equal(t, 1, archive.calls)
			assert.Equal(t, "archive", response.Source)
			assert.Equal(t, map[string]int64{"ERROR": 5}, response.Counts)
			assert.Equal(t, 1, response.TotalGroups)
			assert.Equal(t, "sdw1/old/1", response.Groups[0].ID, "ids can repeat in another epoch")

			response = getErrors(t, &Server{logErrors: memory(test.dropped)}, test.query, http.StatusOK)
			assert.Equal(t, "memory", response.Source, "without an archive")
		})
	}
}

func TestErrorsArchiveFails(t *testing.T) {
	archive := &fakeErrorArchive{err: errors.New("dial tcp secret-host:9000: refused")}
	server := &Server{logger: zap.NewNop().Sugar(), logErrors: logerrors.NewCluster(100, time.Hour), logErrorArchive: archive}
	recorder := httptest.NewRecorder()
	server.handleGetErrors(recorder, httptest.NewRequest(http.MethodGet, "/api/errors?ssid=1&ccnt=1", nil))
	assert.Equal(t, http.StatusBadGateway, recorder.Code)
	assert.NotContains(t, recorder.Body.String(), "secret-host")
}

func TestOwnErrorHostSaysWhetherErrorsCanBeMissing(t *testing.T) {
	for _, test := range []struct {
		name    string
		host    errorHost
		dropped uint64
		want    logerrors.HostState
	}{
		{"complete", errorHost{State: logerrors.HostOK, Sources: []errorSource{{}}}, 0, logerrors.HostOK},
		{"groups dropped on the host", errorHost{State: logerrors.HostOK, DroppedGroups: 1}, 0, logerrors.HostProblem},
		{"groups dropped on the coordinator", errorHost{State: logerrors.HostOK}, 1, logerrors.HostProblem},
		{"skipped", errorHost{State: logerrors.HostOK, Sources: []errorSource{{SkippedBytes: 1}}}, 0, logerrors.HostProblem},
		{"damaged", errorHost{State: logerrors.HostOK, Sources: []errorSource{{MalformedRecords: 1}}}, 0, logerrors.HostProblem},
		{"unreachable", errorHost{State: logerrors.HostUnreachable, DroppedGroups: 1}, 0, logerrors.HostUnreachable},
	} {
		got := ownErrorHost(test.host, test.dropped)
		assert.Equal(t, test.want, got.State, test.name)
		assert.Empty(t, got.Sources, test.name)
		assert.Zero(t, got.DroppedGroups, test.name)
	}
}
