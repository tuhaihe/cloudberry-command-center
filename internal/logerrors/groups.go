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

package logerrors

import (
	"cmp"
	"slices"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
)

type groupKey struct {
	dataDir         string
	postmasterStart int64
	ssid, ccnt      int32
	minute          int64 // only for records without a query
	severity        string
	sqlState        string
}

func keyOf(g *pb.LogErrorGroup) groupKey {
	key := groupKey{
		dataDir:         g.DataDir,
		postmasterStart: g.PostmasterStart,
		ssid:            g.Ssid,
		ccnt:            g.Ccnt,
		severity:        g.Severity,
		sqlState:        g.Sqlstate,
	}
	if g.Ccnt == 0 {
		key.minute = g.FirstTime.Seconds / 60
	}
	return key
}

// groups is the bounded table of one agent. It is not safe for concurrent use.
type groups struct {
	maxGroups  int
	maxSamples int
	byKey      map[groupKey]*pb.LogErrorGroup
	lastID     uint64
	lastSeq    uint64
	dropped    uint64
}

func newGroups(maxGroups, maxSamples int) *groups {
	return &groups{maxGroups: maxGroups, maxSamples: maxSamples, byKey: make(map[groupKey]*pb.LogErrorGroup)}
}

// add counts the current record of the parser.
func (t *groups) add(in *instance, p *parser, when time.Time, captureStatement bool) {
	stamp := timestamppb.New(when)
	g := &pb.LogErrorGroup{
		DataDir:   in.DataDir,
		Dbid:      in.DBID,
		Segindex:  in.Content,
		Ssid:      int32(p.number(colSession, "con")),
		Ccnt:      int32(p.number(colCommand, "cmd")),
		Severity:  p.text(colSeverity),
		Sqlstate:  p.text(colSQLState),
		FirstTime: stamp,
	}
	if in.started > 0 && when.Unix() >= in.started {
		g.PostmasterStart = in.started
	}
	if g.Ssid <= 0 || g.Ccnt <= 0 {
		// Not part of a query. A failed login has a session number, but one
		// group per attempt would let a login storm push out everything else.
		g.Ssid, g.Ccnt = 0, 0
	}
	key := keyOf(g)
	if known, ok := t.byKey[key]; ok {
		g = known
	} else {
		if len(t.byKey) >= t.maxGroups {
			t.dropped += uint64(evict(t.byKey, t.maxGroups*9/10))
		}
		t.lastID++
		g.Id = t.lastID
		t.byKey[key] = g
	}
	t.lastSeq++
	g.Seq = t.lastSeq
	g.Count++
	g.LastTime = stamp

	message := p.text(colMessage)
	if len(g.Samples) >= t.maxSamples || slices.ContainsFunc(g.Samples, func(s *pb.LogErrorSample) bool { return s.Message == message }) {
		return
	}
	sample := &pb.LogErrorSample{
		Time:       stamp,
		Message:    message,
		Hint:       p.text(colHint),
		User:       p.text(colUser),
		Database:   p.text(colDatabase),
		RemoteHost: p.text(colRemote),
		Pid:        p.number(colPID, "p"),
		SliceId:    int32(p.number(colSlice, "slice")),
	}
	if captureStatement {
		sample.Detail = p.text(colDetail)
		sample.Context = p.text(colContext)
		sample.Statement = p.text(colStatement)
	}
	g.Samples = append(g.Samples, sample)
}

// evict removes the least severe and then the oldest groups until size are
// left, so that a storm of warnings does not push out a PANIC.
func evict[K comparable](table map[K]*pb.LogErrorGroup, size int) int {
	remove := len(table) - size
	if remove <= 0 {
		return 0
	}
	keys := make([]K, 0, len(table))
	for key := range table {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b K) int {
		x, y := table[a], table[b]
		return cmp.Or(
			cmp.Compare(severityRank(x.Severity), severityRank(y.Severity)),
			x.LastTime.AsTime().Compare(y.LastTime.AsTime()),
		)
	})
	for _, key := range keys[:remove] {
		delete(table, key)
	}
	return remove
}

// expire removes the groups that ended before the given time.
func expire[K comparable](table map[K]*pb.LogErrorGroup, before time.Time) {
	for key, g := range table {
		if g.LastTime.AsTime().Before(before) {
			delete(table, key)
		}
	}
}

// after returns copies of the groups that changed after seq, up to maxBytes.
func (t *groups) after(seq uint64, maxBytes int) (result []*pb.LogErrorGroup, more bool) {
	var changed []*pb.LogErrorGroup
	for _, g := range t.byKey {
		if g.Seq > seq {
			changed = append(changed, g)
		}
	}
	slices.SortFunc(changed, func(a, b *pb.LogErrorGroup) int { return cmp.Compare(a.Seq, b.Seq) })
	size := 0
	for _, g := range changed {
		if size += proto.Size(g); size > maxBytes && len(result) > 0 {
			return result, true
		}
		result = append(result, proto.Clone(g).(*pb.LogErrorGroup))
	}
	return result, false
}
