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
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/logerrors"
	"github.com/apache/cloudberry-command-center/internal/metrics"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
)

const (
	logErrorsStream          = "log_errors"
	logErrorsArchiveInterval = 10 * time.Second
	logErrorsBatchSize       = 1000
	// maxPendingLogErrors bounds the groups that wait for a slow or broken
	// target.
	maxPendingLogErrors = 50000
)

// LogErrorsWriter is implemented by archive writers that also keep the errors of
// the server logs. A writer must not change the groups.
type LogErrorsWriter interface {
	StoreLogErrors(ctx context.Context, clusterID string, groups []logerrors.HostGroup) error
}

type logErrorKey struct {
	host, epoch string
	id          uint64
}

// logErrorsArchiver writes changed groups to one target in its own goroutine.
// add never waits for the target. A group that changes again before it is
// written replaces its older state, and a failed batch is tried again.
type logErrorsArchiver struct {
	l         *zap.SugaredLogger
	target    string
	clusterID string
	writer    LogErrorsWriter
	timeout   time.Duration
	failed    bool // only used by run; a failure is logged once

	mu      sync.Mutex
	pending map[logErrorKey]logerrors.HostGroup
	dropped int
}

func newLogErrorsArchiver(l *zap.SugaredLogger, target, clusterID string, writer LogErrorsWriter, timeout time.Duration) *logErrorsArchiver {
	return &logErrorsArchiver{
		l: l, target: target, clusterID: clusterID, writer: writer, timeout: timeout,
		pending: make(map[logErrorKey]logerrors.HostGroup),
	}
}

func (a *logErrorsArchiver) add(groups []logerrors.HostGroup) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, g := range groups {
		key := logErrorKey{g.Host, g.Epoch, g.Id}
		known, ok := a.pending[key]
		switch {
		case ok && known.Seq > g.Seq: // a failed batch that comes back
		case !ok && len(a.pending) >= maxPendingLogErrors:
			a.dropped++
		default:
			a.pending[key] = g
		}
	}
}

// take removes one batch, and returns how many groups were dropped since the
// last call.
func (a *logErrorsArchiver) take() (batch []logerrors.HostGroup, dropped int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for key, g := range a.pending {
		if len(batch) == logErrorsBatchSize {
			break
		}
		batch = append(batch, g)
		delete(a.pending, key)
	}
	dropped, a.dropped = a.dropped, 0
	return batch, dropped
}

func (a *logErrorsArchiver) run(ctx context.Context) {
	ticker := time.NewTicker(logErrorsArchiveInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.flush(ctx)
		}
	}
}

// flush writes everything that waits, until a batch fails.
func (a *logErrorsArchiver) flush(ctx context.Context) {
	for ctx.Err() == nil {
		batch, dropped := a.take()
		if dropped > 0 {
			a.l.Warnf("log errors: %d groups for target %s dropped: too many are waiting", dropped, a.target)
			if metrics.AgentMetrics != nil {
				metrics.AgentMetrics.WriterDroppedMessages.WithLabelValues(logErrorsStream, a.target).Add(float64(dropped))
			}
		}
		if len(batch) == 0 {
			return
		}
		ctxT, cancel := context.WithTimeout(ctx, a.timeout)
		err := a.writer.StoreLogErrors(ctxT, a.clusterID, batch)
		cancel()
		if err != nil {
			a.add(batch)
			if !a.failed {
				a.l.Warnf("log errors: cannot write to target %s, trying again every %s: %v", a.target, logErrorsArchiveInterval, err)
			}
			a.failed = true
			return
		}
		a.failed = false
		if metrics.AgentMetrics != nil {
			metrics.AgentMetrics.WriterProcessedMessages.WithLabelValues(logErrorsStream, a.target).Add(float64(len(batch)))
		}
	}
}

// launchLogErrorsArchivers starts an archiver for every writer that keeps the
// errors of the server logs.
func (bs *BackgroundStorage) launchLogErrorsArchivers(ctx context.Context, writers []namedWriter, timeout time.Duration) {
	if bs.LogErrors == nil {
		return
	}
	for _, w := range writers {
		if writer, ok := w.writer.(LogErrorsWriter); ok {
			archiver := newLogErrorsArchiver(bs.l, w.name, bs.clusterID, writer, timeout)
			bs.LogErrors.OnChange(archiver.add)
			go archiver.run(ctx)
		}
	}
}

var _ LogErrorsWriter = (*ClickHouseWriters)(nil)

// StoreLogErrors inserts the current state of the groups.
func (w *ClickHouseWriters) StoreLogErrors(ctx context.Context, clusterID string, groups []logerrors.HostGroup) error {
	rows := make([][]any, 0, len(groups))
	for _, g := range groups {
		n := len(g.Samples)
		times, pids, slices := make([]time.Time, n), make([]int64, n), make([]int32, n)
		messages, hints, users, databases, remoteHosts := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
		details, contexts, statements := make([]string, n), make([]string, n), make([]string, n)
		for i, sample := range g.Samples {
			times[i], pids[i], slices[i] = sample.Time.AsTime(), sample.Pid, sample.SliceId
			messages[i], hints[i], users[i], databases[i], remoteHosts[i] = sample.Message, sample.Hint, sample.User, sample.Database, sample.RemoteHost
			details[i], contexts[i], statements[i] = sample.Detail, sample.Context, sample.Statement
		}
		rows = append(rows, []any{
			clusterID, g.Host, g.Epoch, g.Id, g.Seq, g.DataDir, g.Dbid, g.Segindex, g.Ssid, g.Ccnt,
			g.PostmasterStart, g.Severity, g.Sqlstate, g.Count, g.FirstTime.AsTime(), g.LastTime.AsTime(),
			times, messages, hints, users, databases, remoteHosts,
			pids, slices, details, contexts, statements,
		})
	}
	return w.insertRows(ctx, clickhouse.TableLogErrors, clickhouse.LogErrorColumns, rows)
}
