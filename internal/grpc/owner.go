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

package grpc

import (
	"time"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// hiddenBlocker replaces the ID of a blocking session the caller may not see.
const hiddenBlocker = -1

// sessionLogin returns the user who logged in to a session and when, as listed
// in pg_stat_activity. The user is empty for a session that is not listed yet.
func (s *GetCoordinatorInfoServer) sessionLogin(sessID int) (user string, since time.Time) {
	info, ok := s.backgroundStorage.SessionStorage.GetSession(gp.SessionKey{SessID: sessID})
	if !ok {
		return "", time.Time{}
	}
	info.SessionLock.RLock()
	defer info.SessionLock.RUnlock()
	if stat := info.SessionData.GpStatInfo; stat != nil && stat.BackendStart != nil {
		since = *stat.BackendStart
	}
	return info.SessionData.LoginUser, since
}

func (s *GetCoordinatorInfoServer) ownsSession(owner string, sessID int) bool {
	user, _ := s.sessionLogin(sessID)
	return user != "" && user == owner
}

// ownsQueryInfo reports whether a query may be shown to owner. The session
// check alone is not enough: until the session list is refreshed after a
// database restart, a session number can stand for an older session.
func ownsQueryInfo(owner string, info *pbc.QueryInfo) bool {
	if user := info.GetUserName(); user != "" {
		return user == owner
	}
	// The collector names the user in every message that has a text or a plan.
	return info.GetQueryText() == "" && info.GetPlanText() == "" && info.GetPlanJson() == "" &&
		info.GetAnalyzeText() == "" && info.GetAnalyzeJson() == ""
}

// ownsState reports whether the session and every query in state are owner's.
func (s *GetCoordinatorInfoServer) ownsState(owner string, state *pbc.SessionState) bool {
	if !s.ownsSession(owner, int(state.GetSessionKey().GetSessId())) || state.GetSessionInfo().GetUser() != owner {
		return false
	}
	if !ownsQueryInfo(owner, state.GetRunningQueryInfo()) {
		return false
	}
	for _, query := range state.GetRunningQueriesStack() {
		if !ownsQueryInfo(owner, query.GetQueryInfo()) {
			return false
		}
	}
	return true
}

// OwnsQuery reports whether the query belongs to a listed session of owner. It
// also returns the start of that session: older data with the same query key is
// not from it.
//
// A query without a record passes: the record of a finished query is soon
// deleted, but its snapshots stay. They are safe to show only from a known start
// of the session, and only for one command: 0 stands for every command, so
// there would be no record to check.
func (s *GetCoordinatorInfoServer) OwnsQuery(owner string, key *pbc.QueryKey) (since time.Time, ok bool) {
	user, since := s.sessionLogin(int(key.GetSsid()))
	if owner == "" || user != owner || since.IsZero() || key.GetCcnt() == 0 {
		return time.Time{}, false
	}
	data, err := s.backgroundStorage.RQStorage.GetQueryInfo(storage.QueryKey{Ssid: key.GetSsid(), Ccnt: key.GetCcnt()}, 0)
	if err != nil || !ownsQueryInfo(owner, data.GetQueryStat().GetQueryInfo()) {
		return time.Time{}, false
	}
	return since, true
}

// hideOthers removes what a state says about sessions of other users.
func hideOthers(state *pbc.SessionState) {
	info := state.GetSessionInfo()
	if info == nil {
		return
	}
	if info.GetBlockedBySessId() != 0 {
		info.BlockedBySessId = hiddenBlocker
	}
	info.LockedMode = "" // the mode held by the blocking session
	state.BlockedSessionLevel = 0
}

// withoutUserFilter drops the user filters of a request that has an owner.
// Filters on the same field are alternatives, so they cannot be used for the
// owner itself.
func withoutUserFilter(filters []*pbm.SessionFilter, owner string) []*pbm.SessionFilter {
	if owner == "" {
		return filters
	}
	kept := make([]*pbm.SessionFilter, 0, len(filters))
	for _, filter := range filters {
		if filter.GetFieldName() != pbm.SessionFilterEnum_SESSION_FILTER_USER {
			kept = append(kept, filter)
		}
	}
	return kept
}
