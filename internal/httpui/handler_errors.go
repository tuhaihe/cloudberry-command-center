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
	"context"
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

	errorSourceMemory  = "memory"
	errorSourceArchive = "archive"

	// errorMemorySlack is for the time between choosing a range and the request.
	errorMemorySlack = 5 * time.Minute

	errorArchiveUnavailable = "Older errors need the archive in ClickHouse. Add a type: clickhouse target to writers.targets, run --migrate-only and restart the coordinator."
)

// logErrorArchive reads errors that are not in memory any more.
type logErrorArchive interface {
	GetLogErrors(ctx context.Context, filter logerrors.Filter, page logerrors.Page) (*logerrors.Result, error)
}

// errorLongRange tells the UI which ranges it can offer.
type errorLongRange struct {
	Available     bool    `json:"available"`
	Reason        string  `json:"reason,omitempty"`
	MemorySeconds float64 `json:"memorySeconds"`
}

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
	// Source is memory or archive. The hosts are always from memory.
	Source    string         `json:"source"`
	LongRange errorLongRange `json:"longRange"`
	// Counts holds the log records per severity. It ignores the severity
	// filter, so that the choice shows what else there is.
	Counts        map[string]int64 `json:"counts"`
	TotalGroups   int              `json:"totalGroups"`
	Groups        []errorGroup     `json:"groups"` // one page
	DroppedGroups uint64           `json:"droppedGroups"`
	Hosts         []errorHost      `json:"hosts"`
}

func parseErrorPage(params url.Values) (logerrors.Page, error) {
	page := logerrors.Page{Number: 1, Size: defaultErrorPageSize, Severity: strings.ToUpper(params.Get("severity"))}
	for name, value := range map[string]*int{"page": &page.Number, "page_size": &page.Size} {
		if raw := params.Get(name); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return page, fmt.Errorf("invalid %s", name)
			}
			*value = n
		}
	}
	page.Size = min(page.Size, maxErrorPageSize)
	switch params.Get("sort") {
	case "", "time":
	case "count":
		page.ByCount = true
	default:
		return page, fmt.Errorf("invalid sort: use time or count")
	}
	return page, nil
}

func parseErrorFilter(params url.Values) (logerrors.Filter, error) {
	filter := logerrors.Filter{
		Host: params.Get("host"), SQLState: strings.ToUpper(params.Get("sqlstate")), Scope: params.Get("scope"),
	}
	for name, value := range map[string]**int32{"segment": &filter.Segment, "ssid": &filter.SSID, "ccnt": &filter.CCNT} {
		if raw := params.Get(name); raw != "" {
			n, err := strconv.ParseInt(raw, 10, 32)
			if err != nil {
				return filter, fmt.Errorf("invalid %s", name)
			}
			number := int32(n)
			*value = &number
		}
	}
	for name, value := range map[string]*time.Time{"from": &filter.From, "to": &filter.To} {
		if raw := params.Get(name); raw != "" {
			t, err := time.Parse(time.RFC3339, raw)
			if err != nil {
				return filter, fmt.Errorf("invalid %s: use RFC 3339", name)
			}
			*value = t
		}
	}
	if filter.Scope != "" && filter.Scope != logerrors.ScopeQuery && filter.Scope != logerrors.ScopeServer {
		return filter, fmt.Errorf("invalid scope: use query or server")
	}
	return filter, nil
}

// logErrorsInMemory answers from what the coordinator collected.
func logErrorsInMemory(cluster *logerrors.Cluster, filter logerrors.Filter, page logerrors.Page) *logerrors.Result {
	groups := cluster.Find(filter.Match)
	result := &logerrors.Result{Counts: map[string]int64{}}
	for _, group := range groups {
		result.Counts[group.Severity] += group.Count
	}
	if page.Severity != "" {
		groups = slices.DeleteFunc(groups, func(g logerrors.HostGroup) bool { return g.Severity != page.Severity })
	}
	if page.ByCount {
		// The groups are sorted by time.
		slices.SortStableFunc(groups, func(a, b logerrors.HostGroup) int { return cmp.Compare(b.Count, a.Count) })
	}
	result.Total = len(groups)
	start := page.Offset(len(groups))
	result.Groups = groups[start:min(start+page.Size, len(groups))]
	return result
}

// needsErrorArchive reports whether memory cannot answer. found says that it has
// a matching group, complete that no limit or host kept errors out of it.
func needsErrorArchive(filter logerrors.Filter, holdsSince time.Time, found, complete bool) bool {
	oldest := holdsSince.Add(-errorMemorySlack)
	if !filter.From.IsZero() && filter.From.Before(oldest) || !filter.To.IsZero() && filter.To.Before(holdsSince) {
		return true
	}
	// The time of a query that has left the memory of Command Center is not known.
	return filter.SSID != nil && !found && (filter.From.IsZero() || !complete)
}

func toErrorGroup(g logerrors.HostGroup) errorGroup {
	id := fmt.Sprintf("%s/%d", g.Host, g.Id)
	if g.Epoch != "" {
		id = fmt.Sprintf("%s/%s/%d", g.Host, g.Epoch, g.Id)
	}
	group := errorGroup{
		ID:        id,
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
func ownErrorHost(host errorHost, droppedInCluster uint64) errorHost {
	lost := droppedInCluster > 0 || host.DroppedGroups > 0 ||
		slices.ContainsFunc(host.Sources, func(s errorSource) bool { return s.SkippedBytes > 0 || s.MalformedRecords > 0 })
	if host.State == logerrors.HostOK && lost {
		host.State = logerrors.HostProblem
	}
	return errorHost{Host: host.Host, State: host.State, PulledAt: host.PulledAt, Sources: []errorSource{}}
}

// handleGetErrors handles GET /api/errors: the errors from the server logs of
// all hosts, and for every host whether its logs can be read. Errors that are
// not in memory any more come from the archive in ClickHouse, if there is one. A
// user limited to own data gets the errors of the own queries.
func (s *Server) handleGetErrors(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	filter, err := parseErrorFilter(r.URL.Query())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	filter.Owner = requestOwner(r)
	page, err := parseErrorPage(r.URL.Query())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UTC()
	response := errorsResponse{
		GeneratedAt: now,
		Enabled:     s.logErrors != nil,
		Source:      errorSourceMemory,
		Counts:      map[string]int64{},
		Groups:      []errorGroup{},
		Hosts:       []errorHost{},
	}
	if s.logErrors == nil {
		writeJSON(w, http.StatusOK, response)
		return
	}

	hosts, dropped := s.logErrors.Hosts()
	complete := dropped == 0
	if filter.Owner == "" {
		response.DroppedGroups = dropped
	}
	for _, status := range hosts {
		complete = complete && status.State == logerrors.HostOK && status.DroppedGroups == 0
		host := toErrorHost(status)
		if filter.Owner != "" {
			host = ownErrorHost(host, dropped)
		}
		response.Hosts = append(response.Hosts, host)
	}

	holdsSince := s.logErrors.HoldsSince(now)
	response.LongRange = errorLongRange{Available: s.logErrorArchive != nil, MemorySeconds: now.Sub(holdsSince).Seconds()}
	if s.logErrorArchive == nil {
		response.LongRange.Reason = errorArchiveUnavailable
	}
	result := logErrorsInMemory(s.logErrors, filter, page)
	if s.logErrorArchive != nil && needsErrorArchive(filter, holdsSince, len(result.Counts) > 0, complete) {
		response.Source = errorSourceArchive
		if result, err = s.logErrorArchive.GetLogErrors(r.Context(), filter, page); err != nil {
			s.logger.Errorf("UI log errors archive error: %v", err)
			writeJSONError(w, http.StatusBadGateway, "cannot read the archived errors from ClickHouse; see the service log")
			return
		}
	}
	response.Counts = result.Counts
	response.TotalGroups = result.Total
	for _, group := range result.Groups {
		response.Groups = append(response.Groups, toErrorGroup(group))
	}
	writeJSON(w, http.StatusOK, response)
}
