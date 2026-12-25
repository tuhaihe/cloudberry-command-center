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
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
)

// SetLogErrors attaches the errors collected from the server logs. nil means
// that the collection is disabled.
func (s *Server) SetLogErrors(cluster *logerrors.Cluster) {
	s.logErrors = cluster
}

const (
	defaultErrorPageSize = 20
	maxErrorPageSize     = 200
)

type errorSample struct {
	Time       time.Time `json:"time"`
	Message    string    `json:"message"`
	Hint       string    `json:"hint,omitempty"`
	User       string    `json:"user,omitempty"`
	Database   string    `json:"database,omitempty"`
	RemoteHost string    `json:"remoteHost,omitempty"`
	PID        int64     `json:"pid"`
	SliceID    int32     `json:"sliceId"`
	Detail     string    `json:"detail,omitempty"`
	Context    string    `json:"context,omitempty"`
	Statement  string    `json:"statement,omitempty"`
}

type errorGroup struct {
	ID        string        `json:"id"`
	Host      string        `json:"host"`
	Segindex  int32         `json:"segindex"`
	DBID      int32         `json:"dbid"`
	SSID      int32         `json:"ssid"` // 0: not part of a query
	CCNT      int32         `json:"ccnt"`
	Severity  string        `json:"severity"`
	SQLState  string        `json:"sqlstate"`
	Count     int64         `json:"count"`
	FirstTime time.Time     `json:"firstTime"`
	LastTime  time.Time     `json:"lastTime"`
	Samples   []errorSample `json:"samples"`
}

type errorSource struct {
	Segindex         int32  `json:"segindex"`
	DBID             int32  `json:"dbid"`
	DataDir          string `json:"dataDir"`
	LogFile          string `json:"logFile"`
	Error            string `json:"error,omitempty"`
	BacklogBytes     int64  `json:"backlogBytes"`
	SkippedBytes     int64  `json:"skippedBytes"`
	MalformedRecords int64  `json:"malformedRecords"`
}

type errorHost struct {
	Host          string              `json:"host"`
	State         logerrors.HostState `json:"state"`
	Message       string              `json:"message,omitempty"`
	PulledAt      *time.Time          `json:"pulledAt,omitempty"`
	DroppedGroups uint64              `json:"droppedGroups"`
	Sources       []errorSource       `json:"sources"`
}

type errorsResponse struct {
	GeneratedAt time.Time `json:"generatedAt"`
	Enabled     bool      `json:"enabled"`
	// Counts holds the log records per severity. It ignores the severity
	// filter, so that the choice shows what else there is.
	Counts        map[string]int64 `json:"counts"`
	TotalGroups   int              `json:"totalGroups"`
	Groups        []errorGroup     `json:"groups"` // one page
	DroppedGroups uint64           `json:"droppedGroups"`
	Hosts         []errorHost      `json:"hosts"`
}

// errorPage selects a part of the groups.
type errorPage struct {
	number, size int
	byCount      bool
}

func parseErrorPage(params url.Values) (errorPage, error) {
	page := errorPage{number: 1, size: defaultErrorPageSize}
	for name, value := range map[string]*int{"page": &page.number, "page_size": &page.size} {
		if raw := params.Get(name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return page, fmt.Errorf("invalid %s", name)
			}
			*value = n
		}
	}
	page.size = min(page.size, maxErrorPageSize)
	switch params.Get("sort") {
	case "", "time":
	case "count":
		page.byCount = true
	default:
		return page, fmt.Errorf("invalid sort: use time or count")
	}
	return page, nil
}

// of returns the page of the groups, which are sorted by time. After the last
// page comes the last page: the list can shrink while somebody looks at it.
func (p errorPage) of(groups []logerrors.HostGroup) []logerrors.HostGroup {
	if p.byCount {
		slices.SortStableFunc(groups, func(a, b logerrors.HostGroup) int { return cmp.Compare(b.Count, a.Count) })
	}
	last := max(len(groups)-1, 0) / p.size
	start := min(p.number-1, last) * p.size
	return groups[start:min(start+p.size, len(groups))]
}

// errorFilter builds the filter of GET /api/errors from its parameters, but for
// the severity.
func errorFilter(params url.Values) (func(logerrors.HostGroup) bool, error) {
	numbers := make(map[string]int32)
	for _, name := range []string{"segment", "ssid", "ccnt"} {
		if raw := params.Get(name); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("invalid %s", name)
			}
			numbers[name] = int32(n)
		}
	}
	times := make(map[string]time.Time)
	for _, name := range []string{"from", "to"} {
		if raw := params.Get(name); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return nil, fmt.Errorf("invalid %s: use RFC 3339", name)
			}
			times[name] = t
		}
	}
	scope := params.Get("scope")
	if scope != "" && scope != "query" && scope != "server" {
		return nil, fmt.Errorf("invalid scope: use query or server")
	}
	host := params.Get("host")
	sqlState := strings.ToUpper(params.Get("sqlstate"))
	differs := func(name string, value int32) bool {
		want, ok := numbers[name]
		return ok && want != value
	}
	return func(g logerrors.HostGroup) bool {
		if host != "" && g.Host != host ||
			!strings.HasPrefix(g.Sqlstate, sqlState) ||
			scope != "" && (scope == "query") != (g.Ssid > 0) ||
			differs("segment", g.Segindex) || differs("ssid", g.Ssid) || differs("ccnt", g.Ccnt) {
			return false
		}
		from, to := times["from"], times["to"]
		return (from.IsZero() || !g.LastTime.AsTime().Before(from)) && (to.IsZero() || !g.FirstTime.AsTime().After(to))
	}, nil
}

func toErrorGroup(g logerrors.HostGroup) errorGroup {
	group := errorGroup{
		ID:        fmt.Sprintf("%s/%d", g.Host, g.Id),
		Host:      g.Host,
		Segindex:  g.Segindex,
		DBID:      g.Dbid,
		SSID:      g.Ssid,
		CCNT:      g.Ccnt,
		Severity:  g.Severity,
		SQLState:  g.Sqlstate,
		Count:     g.Count,
		FirstTime: g.FirstTime.AsTime(),
		LastTime:  g.LastTime.AsTime(),
		Samples:   make([]errorSample, 0, len(g.Samples)),
	}
	for _, sample := range g.Samples {
		group.Samples = append(group.Samples, toErrorSample(sample))
	}
	return group
}

func toErrorSample(sample *pb.LogErrorSample) errorSample {
	return errorSample{
		Time:       sample.Time.AsTime(),
		Message:    sample.Message,
		Hint:       sample.Hint,
		User:       sample.User,
		Database:   sample.Database,
		RemoteHost: sample.RemoteHost,
		PID:        sample.Pid,
		SliceID:    sample.SliceId,
		Detail:     sample.Detail,
		Context:    sample.Context,
		Statement:  sample.Statement,
	}
}

func toErrorHost(status logerrors.HostStatus) errorHost {
	host := errorHost{
		Host:          status.Host,
		State:         status.State,
		Message:       status.Message,
		DroppedGroups: status.DroppedGroups,
		Sources:       make([]errorSource, 0, len(status.Sources)),
	}
	if !status.PulledAt.IsZero() {
		host.PulledAt = &status.PulledAt
	}
	for _, source := range status.Sources {
		host.Sources = append(host.Sources, errorSource{
			Segindex:         source.Segindex,
			DBID:             source.Dbid,
			DataDir:          source.DataDir,
			LogFile:          source.LogFile,
			Error:            source.Error,
			BacklogBytes:     source.BacklogBytes,
			SkippedBytes:     source.SkippedBytes,
			MalformedRecords: source.MalformedRecords,
		})
	}
	return host
}

// ownErrorHost is what a user limited to own data may know about a host: only
// whether errors can be missing. The rest names files or counts errors of others.
func ownErrorHost(host errorHost) errorHost {
	return errorHost{Host: host.Host, State: host.State, PulledAt: host.PulledAt, Sources: []errorSource{}}
}

// handleGetErrors handles GET /api/errors: the errors from the server logs of
// all hosts, and for every host whether its logs can be read. A user limited to
// own data gets the errors of the own queries.
func (s *Server) handleGetErrors(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	match, err := errorFilter(r.URL.Query())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, err := parseErrorPage(r.URL.Query())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	severity := strings.ToUpper(r.URL.Query().Get("severity"))
	response := errorsResponse{
		GeneratedAt: time.Now().UTC(),
		Enabled:     s.logErrors != nil,
		Counts:      map[string]int64{},
		Groups:      []errorGroup{},
		Hosts:       []errorHost{},
	}
	owner := requestOwner(r)
	if s.logErrors != nil {
		groups := s.logErrors.Find(func(g logerrors.HostGroup) bool {
			return (owner == "" || g.OwnedBy(owner)) && match(g)
		})
		for _, group := range groups {
			response.Counts[group.Severity] += group.Count
		}
		if severity != "" {
			groups = slices.DeleteFunc(groups, func(g logerrors.HostGroup) bool { return g.Severity != severity })
		}
		response.TotalGroups = len(groups)
		for _, group := range page.of(groups) {
			response.Groups = append(response.Groups, toErrorGroup(group))
		}
		hosts, dropped := s.logErrors.Hosts()
		if owner == "" {
			response.DroppedGroups = dropped
		}
		for _, status := range hosts {
			host := toErrorHost(status)
			if owner != "" {
				host = ownErrorHost(host)
			}
			response.Hosts = append(response.Hosts, host)
		}
	}
	writeJSON(w, http.StatusOK, response)
}
