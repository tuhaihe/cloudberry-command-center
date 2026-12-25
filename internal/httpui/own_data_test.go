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
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/protobuf/types/known/timestamppb"

	segpb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/audit"
	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/gp"
	ygrpc "github.com/apache/cloudberry-command-center/internal/grpc"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
	"github.com/apache/cloudberry-command-center/internal/queryhistory"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// Sessions of ownDataServer. Everything that belongs to someone other than bob
// contains the word "secret".
const (
	aliceSession  = 1
	bobFirst      = 2 // blocked by aliceSession
	bobbySession  = 3
	bobSecond     = 4
	systemSession = 5
	reusedSession = 6 // bob's session with a query record of alice
	upperSession  = 7 // of the user "Bob"
	missing       = 99
)

func ownDataServer(t *testing.T) (*Server, *http.ServeMux) {
	t.Helper()
	return ownDataServerWithProcfs(t, storage.NewProcfsStorage())
}

func ownDataServerWithProcfs(t *testing.T, procfs *storage.ProcfsStorage) (*Server, *http.ServeMux) {
	t.Helper()
	logger := zap.NewNop().Sugar()
	rq := storage.NewRunningQueriesStorage()
	lister := &fakeActivityLister{}
	active, started := "active", time.Now().Add(-time.Hour)
	for _, session := range []struct {
		id          int
		login, user string
		oid, block  int
	}{
		{id: aliceSession, login: "alice", user: "alice", oid: 101},
		{id: bobFirst, login: "bob", user: "bob", oid: 102, block: aliceSession},
		{id: bobbySession, login: "bobby", user: "bobby", oid: 103},
		{id: bobSecond, login: "bob", user: "bob", oid: 102},
		{id: systemSession, login: "system"},
		{id: reusedSession, login: "bob", user: "alice", oid: 102},
		{id: upperSession, login: "Bob", user: "Bob", oid: 104},
	} {
		application, text := "psql", fmt.Sprintf("select %d", session.id)
		if session.login != "bob" {
			application = "secret"
		}
		if session.user != "bob" {
			text = "select 'secret'"
		}
		activity := &gp.GpStatActivity{
			SessID: session.id, Pid: 1000 + session.id, Usename: session.login, ApplicationName: &application,
			State: &active, BackendStart: &started,
		}
		activity.UsesysID = session.oid
		if session.block != 0 {
			mode, waiting := "secretLock", true
			activity.BlockedBySessID, activity.LockedMode, activity.Waiting = &session.block, &mode, &waiting
		}
		lister.sessions = append(lister.sessions, activity)
		_, err := rq.StoreInfoInStorage(
			storage.NewQueryKey(&pbc.QueryKey{Ssid: int32(session.id), Ccnt: 1}, &pbc.SegmentKey{Dbid: 1, Segindex: -1}, storage.UnsetSliceId),
			int32(pbc.QueryStatus_QUERY_STATUS_START), storage.MeasuredQueryTimes{},
			&pbc.QueryInfo{QueryText: text, UserName: session.user},
			&pbc.AdditionalQueryInfo{SliceId: storage.UnsetSliceId}, &pbc.GPMetrics{})
		require.NoError(t, err)
	}
	sessions := gp.NewSessionsStorage(logger, rq, nil)
	require.NoError(t, sessions.RefreshSessionList(lister.sessions, true))
	for id, info := range sessions.GetSessions() {
		if id.SessID != systemSession {
			sessions.RegisterNewSessionQuery(info, true, &pbc.QueryKey{Ssid: int32(id.SessID), Ccnt: 1}, nil, 0)
			info.SessionData.LastQuery = 1
		}
	}
	bg := coordinator.NewBackgroundStorage(logger, sessions, rq, storage.NewAggregatedStorage(logger), procfs, lister, nil)
	server := authTestServer(t, "")
	server.auditLog = audit.NewLogger("", 100)
	server.grpcServer = ygrpc.NewGetCoordinatorInfoServer("test", logger, 1<<20, bg, time.Minute, false)
	server.actionServer = &ygrpc.ActionsServer{Logger: logger, Timeout: time.Second, BackgroundStorage: bg}
	mux := http.NewServeMux()
	server.RegisterRoutes(mux)
	return server, mux
}

func TestSelfSeesOnlyOwnLiveData(t *testing.T) {
	server, mux := ownDataServer(t)
	get := func(path string, role authn.Role) string {
		w := serveAs(t, server, server.authMiddleware(mux), http.MethodGet, path, role)
		require.Equal(t, http.StatusOK, w.Code, "%s: %s", path, w.Body)
		return w.Body.String()
	}
	rows := func(path, field string) []map[string]any {
		var body map[string]json.RawMessage
		require.NoError(t, json.Unmarshal([]byte(get(path, authn.RoleSelf)), &body))
		var list []map[string]any
		require.NoError(t, json.Unmarshal(body[field], &list), path)
		return list
	}

	for _, list := range []struct{ path, field string }{
		{"/api/queries?", "queries"},
		{"/api/sessions?show_system=true&", "sessions"},
		{"/api/sessions?hide_empty_queries=true&", "sessions"},
		{"/api/queries/export?format=json&", "rows"},
		{"/api/sessions/export?format=json&show_system=true&", "rows"},
	} {
		// The client cannot widen the result, or empty it, with a user filter.
		for _, filter := range []string{"", "filter_user=alice", "filter_user=bobby", "filter_user="} {
			got := rows(list.path+filter, list.field)
			assert.Len(t, got, 2, list.path+filter)
			for _, row := range got {
				assert.Equal(t, "bob", row["user"], list.path+filter)
			}
			assert.NotContains(t, get(list.path+filter, authn.RoleSelf), "secret", list.path+filter)
		}
		assert.Contains(t, get(list.path, authn.RoleBasic), "secret", "basic still sees everything")
	}

	// Pages are cut after the owner filter: no short or empty page shows that
	// there are more sessions.
	var page struct {
		Queries       []map[string]any
		NextPageToken string
		TotalCount    string
	}
	require.NoError(t, json.Unmarshal([]byte(get("/api/queries?page_size=2", authn.RoleSelf)), &page))
	assert.Len(t, page.Queries, 2)
	assert.Equal(t, "2", page.TotalCount)
	assert.Empty(t, page.NextPageToken)

	for _, path := range []string{"/api/queries/export", "/api/sessions/export"} {
		records := csvRecords(t, get(path, authn.RoleSelf))
		assert.Len(t, records, 2, path)
		for _, record := range records {
			assert.Equal(t, "bob", record["user"], path)
		}
	}

	var stats struct{ Stats []struct{ Count float64 } }
	require.NoError(t, json.Unmarshal([]byte(get("/api/stats/sessions", authn.RoleSelf)), &stats))
	total := 0.0
	for _, stat := range stats.Stats {
		total += stat.Count
	}
	assert.Equal(t, 3.0, total, "bob's three sessions")
}

func TestSelfDoesNotSeeTheBlockingSession(t *testing.T) {
	server, mux := ownDataServer(t)
	detail := func(role authn.Role) map[string]any {
		w := serveAs(t, server, server.authMiddleware(mux), http.MethodGet, fmt.Sprintf("/api/session/%d", bobFirst), role)
		require.Equal(t, http.StatusOK, w.Code)
		var body struct{ Session map[string]any }
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		return body.Session
	}
	assert.EqualValues(t, aliceSession, detail(authn.RoleBasic)["blockedBySessId"])
	assert.Equal(t, "secretLock", detail(authn.RoleBasic)["lockedMode"])
	assert.EqualValues(t, -1, detail(authn.RoleSelf)["blockedBySessId"])
	assert.Equal(t, "", detail(authn.RoleSelf)["lockedMode"])

	w := serveAs(t, server, server.authMiddleware(mux), http.MethodGet, "/api/queries?activity=blocked", authn.RoleSelf)
	assert.Contains(t, w.Body.String(), `"totalCount":"1"`, "bob can still find blocked queries")
	assert.Contains(t, w.Body.String(), `"blockedBySessId":-1`)
}

func TestSelfCannotTellOthersFromMissing(t *testing.T) {
	server, mux := ownDataServer(t)
	get := func(path string, role authn.Role) (int, string) {
		w := serveAs(t, server, server.authMiddleware(mux), http.MethodGet, path, role)
		return w.Code, w.Body.String()
	}
	for _, format := range []string{"/api/session/%d", "/api/query/%d/1", "/api/query/%d/1/running-metrics", "/api/query/%d/1/replay"} {
		code, notFound := get(fmt.Sprintf(format, missing), authn.RoleSelf)
		assert.Equal(t, http.StatusNotFound, code, format)
		for _, ssid := range []int{aliceSession, bobbySession, systemSession, upperSession, reusedSession} {
			path := fmt.Sprintf(format, ssid)
			code, body := get(path, authn.RoleSelf)
			assert.Equal(t, http.StatusNotFound, code, path)
			assert.Equal(t, notFound, body, path)
			code, _ = get(path, authn.RoleBasic)
			assert.Equal(t, http.StatusOK, code, path)
		}
		code, _ = get(fmt.Sprintf(format, bobSecond), authn.RoleSelf)
		assert.Equal(t, http.StatusOK, code, format)
	}
}

// The sessions of ownDataServer started an hour ago. A snapshot from before that
// is of an older session with the same number.
func TestSelfDoesNotSeeMetricsOfAnOlderSession(t *testing.T) {
	for _, test := range []struct {
		name string
		age  time.Duration
		seen bool
	}{{"older session", 2 * time.Hour, false}, {"own session", time.Minute, true}} {
		t.Run(test.name, func(t *testing.T) {
			procfs := storage.NewProcfsStorage()
			for i, utime := range []int64{0, 4242} {
				procfs.RegisterProcfsStat(time.Now().Add(time.Duration(i)*time.Second-test.age), []*pbc.GpPidProcInfo{{
					SessId: bobSecond, Pid: 10, Ccnt: 7, SliceId: 1, Cmdline: "postgres: con4 cmd7 SELECT",
					ProcStat: &pbc.ProcStat{Utime: utime}, ProcStatus: &pbc.ProcStatus{}, ProcIo: &pbc.ProcIO{},
				}})
			}
			server, mux := ownDataServerWithProcfs(t, procfs)
			for _, view := range []string{"running-metrics", "replay"} {
				get := func(ccnt int, role authn.Role) (int, string) {
					path := fmt.Sprintf("/api/query/%d/%d/%s", bobSecond, ccnt, view)
					w := serveAs(t, server, server.authMiddleware(mux), http.MethodGet, path, role)
					return w.Code, w.Body.String()
				}
				// Command 7 has no query record, like one that has finished.
				code, body := get(7, authn.RoleSelf)
				assert.Equal(t, http.StatusOK, code, view)
				assert.Equal(t, test.seen, strings.Contains(body, "4242"), "%s: %s", view, body)
				code, _ = get(0, authn.RoleSelf)
				assert.Equal(t, http.StatusNotFound, code, "%s of every command", view)

				_, body = get(0, authn.RoleBasic)
				assert.Contains(t, body, "4242", "basic still sees everything")
			}
		})
	}
}

func TestCancelIsLimitedToOwnQueries(t *testing.T) {
	for _, role := range []authn.Role{authn.RoleSelf, authn.RoleBasic} {
		t.Run(string(role), func(t *testing.T) { testCancelOnlyOwnQueries(t, role) })
	}
}

func testCancelOnlyOwnQueries(t *testing.T, role authn.Role) {
	server, mux := ownDataServer(t)
	owners := map[int]string{aliceSession: "alice", bobbySession: "bobby", bobSecond: "bob"}
	var cancelled []int
	server.actionServer.SessionBackend = func(_ context.Context, ssid int, owner string) (gp.SessionBackend, error) {
		// What the database does with the owner condition.
		if user, ok := owners[ssid]; !ok || (owner != "" && user != owner) {
			return gp.SessionBackend{}, fmt.Errorf("%w: %d", gp.ErrSessionNotFound, ssid)
		}
		return gp.SessionBackend{Pid: ssid, Owner: owner}, nil
	}
	server.actionServer.CancelBackend = func(_ context.Context, ssid int, backend gp.SessionBackend, _ string) error {
		assert.Equal(t, "bob", backend.Owner, "the cancel statement checks the owner again")
		cancelled = append(cancelled, ssid)
		return nil
	}
	token, err := server.authManager.Issue("bob", role)
	require.NoError(t, err)
	header := map[string]string{"Cookie": "cc_session=" + token}
	handler := server.authMiddleware(mux)

	for _, ssid := range []int{aliceSession, bobbySession, missing} {
		w := postAction(handler, "/api/action/terminate-query", fmt.Sprintf(`{"ssid":%d,"ccnt":1}`, ssid), header)
		assert.Equal(t, http.StatusNotFound, w.Code)
		assert.JSONEq(t, fmt.Sprintf(`{"error":"session not found: %d"}`, ssid), w.Body.String())
	}
	assert.Empty(t, cancelled)
	w := postAction(handler, "/api/action/terminate-query", fmt.Sprintf(`{"ssid":%d,"ccnt":1}`, bobSecond), header)
	assert.Equal(t, http.StatusOK, w.Code)
	w = postAction(handler, "/api/action/terminate-query", fmt.Sprintf(`{"ssid":%d,"ccnt":2}`, bobSecond), header)
	assert.Equal(t, http.StatusConflict, w.Code, "the check of ccnt stays")

	w = postAction(handler, "/api/action/terminate-queries",
		`{"queries":[{"ssid":1,"ccnt":1},{"ssid":4,"ccnt":1},{"ssid":99,"ccnt":1}]}`, header)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"results":[
		{"ssid":1,"ccnt":1,"status":"not_found","message":"session not found: 1"},
		{"ssid":4,"ccnt":1,"status":"cancelled"},
		{"ssid":99,"ccnt":1,"status":"not_found","message":"session not found: 99"}]}`, w.Body.String())
	assert.Equal(t, []int{bobSecond, bobSecond}, cancelled)
}

func TestSelfHistoryIsLimitedToTheUser(t *testing.T) {
	server, mux := ownDataServer(t)
	var got queryhistory.SearchParams
	fail := errors.New("dial tcp secret-host:9000: refused")
	server.exportHistory = func(_ context.Context, params queryhistory.SearchParams, _ int) (*queryhistory.Export, error) {
		got = params
		return nil, fail
	}
	w := serveAs(t, server, server.authMiddleware(mux), http.MethodGet, "/api/history/export?user=alice", authn.RoleSelf)
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	assert.Equal(t, "bob", got.Owner)
	assert.NotContains(t, w.Body.String(), "secret", "error details are only in the log")

	// The user can act on these errors, and their texts name no object.
	fail = queryhistory.ErrSearchTimeout
	w = serveAs(t, server, server.authMiddleware(mux), http.MethodGet, "/api/history/export?q_regex=.*", authn.RoleSelf)
	assert.Equal(t, http.StatusGatewayTimeout, w.Code)
	assert.Equal(t, "bob", got.Owner)
	assert.Contains(t, w.Body.String(), "shorter time range")

	fail = errors.New("dial tcp secret-host:9000: refused")
	w = serveAs(t, server, server.authMiddleware(mux), http.MethodGet, "/api/history/export?user=alice", authn.RoleBasic)
	assert.Empty(t, got.Owner)
	assert.True(t, strings.Contains(w.Body.String(), "secret-host"), "other roles get the details as before")

	// The search and the detail read the owner in the same way.
	for _, path := range []string{"/api/history/queries", "/api/history/query"} {
		probe := server.guard(path, func(_ http.ResponseWriter, r *http.Request) {
			search, err := parseHistorySearchParams(r)
			require.NoError(t, err)
			detail, _ := parseHistoryDetailParams(r)
			assert.Equal(t, "bob", search.Owner)
			assert.Equal(t, "bob", detail.Owner)
		})
		serveAs(t, server, server.authMiddleware(probe), http.MethodGet, path+"?user=alice&owner=alice", authn.RoleSelf)
	}
}

// logErrorGroup is a group with one sample per user.
func logErrorGroup(id uint64, ssid int32, users ...string) *segpb.LogErrorGroup {
	stamp := timestamppb.Now()
	group := &segpb.LogErrorGroup{Id: id, Ssid: ssid, Ccnt: ssid, Severity: "ERROR", Sqlstate: "22012", Count: 5, FirstTime: stamp, LastTime: stamp}
	for _, user := range users {
		message := "division by zero"
		if user != "bob" {
			message = "secret"
		}
		group.Samples = append(group.Samples, &segpb.LogErrorSample{Time: stamp, Message: message, User: user})
	}
	return group
}

func TestSelfSeesOnlyOwnErrors(t *testing.T) {
	server, mux := ownDataServer(t)
	server.logErrors = logerrors.NewCluster(100, time.Hour)
	server.logErrors.Apply("sdw1", &segpb.GetLogErrorsResponse{
		Enabled: true, DroppedGroups: 7,
		Sources: []*segpb.LogErrorSource{{DataDir: "/secret/gpseg0", LogFile: "/secret/gpseg0/log/a.csv", Error: "secret: permission denied"}},
		Groups: []*segpb.LogErrorGroup{
			logErrorGroup(1, 4, "bob"),
			logErrorGroup(2, 1, "alice"),
			logErrorGroup(3, 6, "bob", "alice"),
			logErrorGroup(4, 7, "Bob"),
			logErrorGroup(5, 3, "bobby"),
			logErrorGroup(6, 0, "bob"), // a failed login
			logErrorGroup(7, 8),
			logErrorGroup(8, 9, ""),
		},
	}, nil, time.Now())
	server.logErrors.SetFailed("sdw2", logerrors.HostUnreachable, "secret-address: refused")
	get := func(query string, role authn.Role) (response errorsResponse, body string) {
		w := serveAs(t, server, server.authMiddleware(mux), http.MethodGet, "/api/errors?"+query, role)
		require.Equal(t, http.StatusOK, w.Code)
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
		return response, w.Body.String()
	}

	response, body := get("", authn.RoleSelf)
	assert.NotContains(t, body, "secret")
	assert.Equal(t, 1, response.TotalGroups)
	assert.Equal(t, map[string]int64{"ERROR": 5}, response.Counts)
	require.Len(t, response.Groups, 1)
	assert.Equal(t, "sdw1/1", response.Groups[0].ID)
	require.Len(t, response.Hosts, 2)
	assert.Equal(t, logerrors.HostProblem, response.Hosts[0].State, "errors can be missing")
	assert.Zero(t, response.Hosts[0].DroppedGroups)
	assert.Equal(t, logerrors.HostUnreachable, response.Hosts[1].State)

	for _, query := range []string{"ssid=1&ccnt=1", "ssid=99&ccnt=1", "scope=server", "user=alice&ssid=1"} {
		response, _ = get(query, authn.RoleSelf)
		assert.Zero(t, response.TotalGroups, query)
		assert.Empty(t, response.Counts, query)
	}
	response, body = get("", authn.RoleBasic)
	assert.Equal(t, 8, response.TotalGroups)
	assert.Contains(t, body, "/secret/gpseg0", "the other roles still see everything")

	// The archive gets the owner, whatever the request says.
	archive := &fakeErrorArchive{}
	server.logErrorArchive = archive
	response, _ = get("ssid=1&ccnt=1&owner=alice&user=alice", authn.RoleSelf)
	assert.Equal(t, "archive", response.Source)
	assert.Equal(t, "bob", archive.filter.Owner)
	assert.Zero(t, response.Hosts[0].DroppedGroups)
	get("ssid=99&ccnt=1", authn.RoleBasic)
	assert.Empty(t, archive.filter.Owner)
}
