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

package coordinator

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
)

// logErrorsTarget keeps what it is given, unless it has an error.
type logErrorsTarget struct {
	err     error
	batches [][]logerrors.HostGroup
}

func (w *logErrorsTarget) StoreLogErrors(_ context.Context, _ string, groups []logerrors.HostGroup) error {
	if w.err != nil {
		return w.err
	}
	w.batches = append(w.batches, groups)
	return nil
}

func archivedGroup(id, seq uint64) logerrors.HostGroup {
	return logerrors.HostGroup{Host: "sdw1", Epoch: "a", LogErrorGroup: &pb.LogErrorGroup{Id: id, Seq: seq}}
}

func TestLogErrorsArchiverRetriesTheLatestState(t *testing.T) {
	target := &logErrorsTarget{err: errors.New("connection refused")}
	archiver := newLogErrorsArchiver(testLogger(), "clickhouse", "c1", target, time.Second)
	archiver.add([]logerrors.HostGroup{archivedGroup(1, 1), archivedGroup(2, 2)})
	archiver.flush(context.Background())
	assert.Len(t, archiver.pending, 2, "a failed batch waits")

	batch, _ := archiver.take()
	archiver.add([]logerrors.HostGroup{archivedGroup(1, 3)})
	archiver.add(batch)
	target.err = nil
	archiver.flush(context.Background())
	require.Len(t, target.batches, 1)
	seqs := map[uint64]uint64{}
	for _, g := range target.batches[0] {
		seqs[g.Id] = g.Seq
	}
	assert.Equal(t, map[uint64]uint64{1: 3, 2: 2}, seqs, "an older state does not replace a newer one")
	assert.Empty(t, archiver.pending)
}

func TestLogErrorsArchiverIsBounded(t *testing.T) {
	target := &logErrorsTarget{}
	archiver := newLogErrorsArchiver(testLogger(), "clickhouse", "c1", target, time.Second)
	for id := range uint64(maxPendingLogErrors + 10) {
		archiver.add([]logerrors.HostGroup{archivedGroup(id, 1)})
	}
	archiver.add([]logerrors.HostGroup{archivedGroup(1, 2)})
	assert.Len(t, archiver.pending, maxPendingLogErrors)
	assert.Equal(t, 10, archiver.dropped, "a known group is still updated")
	archiver.flush(context.Background())
	assert.Len(t, target.batches, maxPendingLogErrors/logErrorsBatchSize)
	assert.Empty(t, archiver.pending)
}

func TestLogErrorsReachTheArchiver(t *testing.T) {
	now := time.Now()
	stamp := timestamppb.New(now)
	cluster := logerrors.NewCluster(100, time.Hour)
	apply := func(epoch string, ids ...uint64) {
		response := &pb.GetLogErrorsResponse{Enabled: true, Epoch: epoch}
		for _, id := range ids {
			response.Groups = append(response.Groups,
				&pb.LogErrorGroup{Id: id, DataDir: "/ours", FirstTime: stamp, LastTime: stamp},
				&pb.LogErrorGroup{Id: id + 100, DataDir: "/other", FirstTime: stamp, LastTime: stamp})
		}
		cluster.Apply("sdw1", response, logerrors.Instances{"/ours": 0}, now)
	}
	apply("a", 1) // before the archiver starts
	archiver := newLogErrorsArchiver(testLogger(), "clickhouse", "c1", &logErrorsTarget{}, time.Second)
	cluster.OnChange(archiver.add)
	apply("a", 2)
	apply("b", 1)
	var keys []logErrorKey
	for key := range archiver.pending {
		keys = append(keys, key)
	}
	assert.ElementsMatch(t, []logErrorKey{{"sdw1", "a", 1}, {"sdw1", "a", 2}, {"sdw1", "b", 1}}, keys, "without groups of another cluster")
}

func TestStoreLogErrors(t *testing.T) {
	conn := &tableConn{batches: map[string]*fakeBatch{}}
	writer := NewClickHouseWriters(testLogger(), conn, "db", nil)
	first, last := time.Unix(1700000000, 0).UTC(), time.Unix(1700000060, 0).UTC()
	require.NoError(t, writer.StoreLogErrors(context.Background(), "c1", []logerrors.HostGroup{{Host: "sdw1", Epoch: "a", LogErrorGroup: &pb.LogErrorGroup{
		Id: 7, Seq: 9, DataDir: "/d", Dbid: 2, Segindex: 1, Ssid: 16, Ccnt: 3, PostmasterStart: 5, Severity: "ERROR", Sqlstate: "22012", Count: 4,
		FirstTime: timestamppb.New(first), LastTime: timestamppb.New(last),
		Samples: []*pb.LogErrorSample{{Time: timestamppb.New(first), Message: "one", User: "bob", Pid: 42, SliceId: 1}, {Time: timestamppb.New(last), Message: "two", User: "bob", Statement: "select 1/0"}},
	}}}))
	rows := conn.rows(t, "log_errors_part")
	require.Len(t, rows, 1)
	assert.Equal(t, map[string]any{
		"cluster_id": "c1", "hostname": "sdw1", "epoch": "a", "group_id": uint64(7), "seq": uint64(9), "data_dir": "/d",
		"dbid": int32(2), "segindex": int32(1), "ssid": int32(16), "ccnt": int32(3), "postmaster_start": int64(5),
		"severity": "ERROR", "sqlstate": "22012", "records": int64(4), "first_time": first, "collect_time": last,
		"samples.time": []time.Time{first, last}, "samples.message": []string{"one", "two"}, "samples.hint": []string{"", ""},
		"samples.user": []string{"bob", "bob"}, "samples.database": []string{"", ""}, "samples.remote_host": []string{"", ""},
		"samples.pid": []int64{42, 0}, "samples.slice_id": []int32{1, 0}, "samples.detail": []string{"", ""},
		"samples.context": []string{"", ""}, "samples.statement": []string{"", "select 1/0"},
	}, rows[0])
}
