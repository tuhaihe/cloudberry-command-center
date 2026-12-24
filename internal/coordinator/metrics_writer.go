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
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/metrics"
	"github.com/apache/cloudberry-command-center/internal/probes"
	"github.com/apache/cloudberry-command-center/internal/sink/clickhouse"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// MetricsSample is one set of host, cluster or resource group metrics, or of
// probe results. Parts that were not sampled are empty. Writers must not change
// it: several targets share one sample.
type MetricsSample struct {
	ClusterID      string
	Time           time.Time
	Frame          *storage.MetricsTrendFrame
	Filesystems    []*storage.HostFilesystemInfo
	ResourceGroups []gp.ResourceGroupSample
	Probes         []probes.Result
}

// MetricsWriter is implemented by archive writers that also keep the metric
// history.
type MetricsWriter interface {
	StoreMetrics(ctx context.Context, sample *MetricsSample) error
}

const (
	// metricsQueueSize holds about ten minutes of samples at the default
	// refresh interval.
	metricsQueueSize = 40
	metricsStream    = "metrics"
	// The write timeout is meant for one table; a sample can fill three.
	metricsTablesPerSample = 3

	filesystemArchiveInterval = 5 * time.Minute
	resgroupSampleInterval    = 30 * time.Second
	resgroupSampleTimeout     = 15 * time.Second
)

// metricsArchiver writes samples to one target in its own goroutine. enqueue
// never waits, so a slow or broken target cannot delay live collection.
type metricsArchiver struct {
	l       *zap.SugaredLogger
	target  string
	writer  MetricsWriter
	timeout time.Duration
	queue   chan *MetricsSample
}

func newMetricsArchiver(l *zap.SugaredLogger, target string, writer MetricsWriter, timeout time.Duration) *metricsArchiver {
	return &metricsArchiver{
		l: l, target: target, writer: writer, timeout: timeout,
		queue: make(chan *MetricsSample, metricsQueueSize),
	}
}

func (a *metricsArchiver) enqueue(sample *MetricsSample) {
	select {
	case a.queue <- sample:
	default:
		a.drop("queue is full")
	}
}

func (a *metricsArchiver) drop(reason string) {
	if metrics.AgentMetrics != nil {
		metrics.AgentMetrics.WriterDroppedMessages.WithLabelValues(metricsStream, a.target).Inc()
	}
	a.l.Warnf("metrics sample for target %s dropped: %s", a.target, reason)
}

func (a *metricsArchiver) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case sample := <-a.queue:
			ctxT, cancel := context.WithTimeout(ctx, a.timeout)
			err := a.writer.StoreMetrics(ctxT, sample)
			cancel()
			if err != nil {
				a.drop(err.Error())
				continue
			}
			if metrics.AgentMetrics != nil {
				metrics.AgentMetrics.WriterProcessedMessages.WithLabelValues(metricsStream, a.target).Inc()
			}
		}
	}
}

// launchMetricsArchivers starts an archiver for every writer that keeps the
// metric history, and the resource group sampler that only they need.
func (bs *BackgroundStorage) launchMetricsArchivers(ctx context.Context, writers []namedWriter, timeout time.Duration) {
	bs.metricsArchivers = nil
	for _, w := range writers {
		writer, ok := w.writer.(MetricsWriter)
		if !ok {
			continue
		}
		archiver := newMetricsArchiver(bs.l, w.name, writer, metricsTablesPerSample*timeout)
		bs.metricsArchivers = append(bs.metricsArchivers, archiver)
		go archiver.run(ctx)
	}
	if len(bs.metricsArchivers) > 0 {
		go bs.sampleResourceGroups(ctx, bs.metricsArchivers)
		go bs.archiveProbes(ctx, bs.metricsArchivers)
	}
}

func enqueueMetrics(archivers []*metricsArchiver, sample *MetricsSample) {
	for _, archiver := range archivers {
		archiver.enqueue(sample)
	}
}

// archiveSnapshot queues the newest snapshot. lastFilesystems is the time of
// the previous filesystem sample; the new value is returned.
func (bs *BackgroundStorage) archiveSnapshot(now, lastFilesystems time.Time) time.Time {
	if len(bs.metricsArchivers) == 0 {
		return lastFilesystems
	}
	frame, err := bs.procfsStorage.GetLatestMetricsFrame()
	if err != nil || frame == nil {
		bs.l.Warnf("no metrics frame to archive: %v", err)
		return lastFilesystems
	}
	sample := &MetricsSample{ClusterID: bs.clusterID, Time: now, Frame: frame}
	if now.Sub(lastFilesystems) >= filesystemArchiveInterval {
		sample.Filesystems, err = bs.procfsStorage.GetHostFilesystems()
		if err != nil {
			bs.l.Warnf("cannot archive filesystem usage: %v", err)
		} else {
			lastFilesystems = now
		}
	}
	enqueueMetrics(bs.metricsArchivers, sample)
	return lastFilesystems
}

// sampleResourceGroups archives resource group usage. Each sample makes every
// segment measure CPU for 0.3 seconds, so it runs only when there is a metric
// history to write and resource groups are active, and never twice at once.
func (bs *BackgroundStorage) sampleResourceGroups(ctx context.Context, archivers []*metricsArchiver) {
	ticker := time.NewTicker(resgroupSampleInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sampleTime := time.Now()
			groups, err := readResourceGroups(ctx)
			if err != nil {
				bs.l.Warnf("cannot sample resource groups: %v", err)
				continue
			}
			sample := &MetricsSample{ClusterID: bs.clusterID, Time: sampleTime, ResourceGroups: groups}
			bs.resourceGroups.Store(sample)
			if len(groups) > 0 {
				enqueueMetrics(archivers, sample)
			}
		}
	}
}

func (bs *BackgroundStorage) archiveProbes(ctx context.Context, archivers []*metricsArchiver) {
	for {
		select {
		case <-ctx.Done():
			return
		case result := <-bs.ProbeResults:
			enqueueMetrics(archivers, &MetricsSample{ClusterID: bs.clusterID, Time: result.Time, Probes: []probes.Result{result}})
		}
	}
}

func readResourceGroups(ctx context.Context) ([]gp.ResourceGroupSample, error) {
	ctxT, cancel := context.WithTimeout(ctx, resgroupSampleTimeout)
	defer cancel()
	mode, err := gp.GetResourceManager(ctxT)
	if err != nil || !gp.UsesResourceGroups(mode) {
		return nil, err
	}
	return gp.MeasureResourceGroups(ctxT)
}

var _ MetricsWriter = (*ClickHouseWriters)(nil)

// StoreMetrics inserts the parts of one sample into their tables. A failure of
// one table does not stop the others.
func (w *ClickHouseWriters) StoreMetrics(ctx context.Context, sample *MetricsSample) error {
	at := sample.Time.UTC()
	var errs []error
	insert := func(table string, columns []string, rows [][]any) {
		if len(rows) == 0 {
			return
		}
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			return
		}
		if err := w.insertRows(ctx, table, columns, rows); err != nil {
			errs = append(errs, err)
		}
	}

	if sample.Frame != nil {
		rows := make([][]any, 0, len(sample.Frame.Hosts))
		for i := range sample.Frame.Hosts {
			host := &sample.Frame.Hosts[i]
			segments := uint32(0)
			for _, segindex := range host.Segindex {
				if segindex >= 0 {
					segments++
				}
			}
			rows = append(rows, appendMetricValues(
				[]any{sample.ClusterID, host.HostName, at, segments}, storage.HostMetrics, host.Metrics))
		}
		insert(clickhouse.TableHostMetrics,
			appendMetricColumns([]string{"cluster_id", "hostname", "collect_time", "segment_count"}, storage.HostMetrics), rows)
		insert(clickhouse.TableClusterMetrics,
			appendMetricColumns([]string{"cluster_id", "collect_time"}, storage.ClusterCounts),
			[][]any{appendMetricValues([]any{sample.ClusterID, at}, storage.ClusterCounts, sample.Frame.Cluster.Metrics)})
	}

	filesystems := make([][]any, 0)
	for _, host := range sample.Filesystems {
		for _, fs := range host.Filesystems {
			filesystems = append(filesystems, []any{
				sample.ClusterID, host.Hostname, fs.MountPoint, fs.Device, fs.FSType, at,
				fs.TotalBytes, fs.UsedBytes, fs.AvailableBytes,
			})
		}
	}
	insert(clickhouse.TableHostFilesystem, []string{
		"cluster_id", "hostname", "mount_point", "device", "fs_type", "collect_time",
		"total_bytes", "used_bytes", "available_bytes",
	}, filesystems)

	groups := make([][]any, 0, len(sample.ResourceGroups))
	for _, group := range sample.ResourceGroups {
		groups = append(groups, []any{
			sample.ClusterID, group.GroupName, group.Hostname, at,
			group.CPUUsage, group.MemoryUsageMB, group.NumRunning, group.NumQueueing,
		})
	}
	insert(clickhouse.TableResgroupMetrics, []string{
		"cluster_id", "group_name", "hostname", "collect_time",
		"cpu_usage", "memory_usage_mb", "num_running", "num_queueing",
	}, groups)

	results := make([][]any, 0, len(sample.Probes))
	for _, result := range sample.Probes {
		results = append(results, []any{
			sample.ClusterID, result.ProbeID, result.ProbeName, result.Time.UTC(), result.Status, result.ElapsedMs, result.Error,
		})
	}
	insert(clickhouse.TableProbeResults, []string{
		"cluster_id", "probe_id", "probe_name", "collect_time", "status", "elapsed_ms", "error",
	}, results)
	return errors.Join(errs...)
}

func appendMetricColumns(columns []string, defs []storage.MetricDef) []string {
	for _, def := range defs {
		columns = append(columns, def.Column)
	}
	return columns
}

// appendMetricValues adds one value per metric, a nil pointer (NULL) for a
// metric that is not known.
func appendMetricValues(row []any, defs []storage.MetricDef, values storage.MetricValues) []any {
	for _, def := range defs {
		var column *float64
		if value, ok := values[def.Name]; ok {
			column = &value
		}
		row = append(row, column)
	}
	return row
}
