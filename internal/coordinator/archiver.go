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
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/metrics"
	"github.com/apache/cloudberry-command-center/internal/storage"
	"github.com/apache/cloudberry-command-center/internal/utils"
)

type (
	EndedQuery struct {
		QKey *storage.QueryKey
		QVal *storage.RunningQuery
	}
)

func getQueryStatForWrite(qT *pbm.TotalQueryData, clusterID string, hostname string) *pbm.QueryStatWrite {
	return &pbm.QueryStatWrite{
		ClusterId:         clusterID,
		Hostname:          hostname,
		CollectTime:       utils.GetTimeAsString(utils.GetTimeForTimestamp(qT.QueryStat.CollectTime)),
		QueryKey:          qT.QueryStat.QueryKey,
		QueryInfo:         qT.QueryStat.QueryInfo,
		StatKind:          qT.QueryStat.StatKind,
		QueryStatus:       qT.QueryStat.QueryStatus,
		StartTime:         utils.GetTimeAsString(utils.GetTimeForTimestamp(qT.QueryStat.StartTime)),
		EndTime:           utils.GetTimeAsString(utils.GetTimeForTimestamp(qT.QueryStat.EndTime)),
		Completed:         qT.QueryStat.Completed,
		TotalQueryMetrics: qT.QueryStat.TotalQueryMetrics,
		AggregatedMetrics: qT.QueryStat.AggregatedMetrics,
		BlockedBySessId:   qT.QueryStat.BlockedBySessId,
		WaitMode:          qT.QueryStat.WaitMode,
		LockedItem:        qT.QueryStat.LockedItem,
		LockedMode:        qT.QueryStat.LockedMode,
		SessionState:      qT.QueryStat.SessionState,
		Message:           qT.QueryStat.Message,
		Slices:            qT.QueryStat.Slices,
		Usage:             qT.QueryStat.Usage,
	}
}

// queryUsage returns the numbers of one finished query for the usage report.
func queryUsage(qT *pbm.TotalQueryData, qVal *storage.RunningQuery) *pbm.UsageStat {
	qVal.QueryLock.RLock()
	usage := &pbm.UsageStat{
		ApplicationName: qVal.ApplicationName,
		QueueSeconds:    qVal.Queued.Seconds(),
	}
	hasCaller := qVal.HasCaller
	qVal.QueryLock.RUnlock()

	if !hasCaller {
		usage.Statements = 1
		usage.RunSeconds = qT.QueryStat.EndTime.AsTime().Sub(qT.QueryStat.StartTime.AsTime()).Seconds()
		switch qT.QueryStat.QueryStatus {
		case pbc.QueryStatus_QUERY_STATUS_ERROR:
			usage.Errors = 1
		case pbc.QueryStatus_QUERY_STATUS_CANCELED:
			usage.Canceled = 1
		}
	}
	for _, segment := range qT.SegmentQueryMetrics {
		// The counters are per process, and the caller runs in the same
		// coordinator process.
		if hasCaller && segment.SegmentKey.GetSegindex() == -1 {
			continue
		}
		system := segment.SegmentMetrics.GetSystemStat()
		usage.CpuSeconds += system.GetUserTimeSeconds() + system.GetKernelTimeSeconds()
		usage.ReadBytes += system.GetReadBytes()
		usage.WriteBytes += system.GetWriteBytes()
		usage.SpillBytes += uint64(max(0, segment.SegmentMetrics.GetSpill().GetTotalBytes()))
	}
	return usage
}

func getSegStatForWrite(qS *pbm.SegmentMetrics, clusterID string, qI *pbc.QueryInfo, qKey *pbc.QueryKey, collectTime time.Time) *pbm.SegmentMetricsWrite {
	return &pbm.SegmentMetricsWrite{
		ClusterId:      clusterID,
		Hostname:       qS.Hostname,
		CollectTime:    utils.GetTimeAsString(collectTime),
		SegmentKey:     qS.SegmentKey,
		QueryStatus:    qS.QueryStatus,
		StartTime:      utils.GetTimeAsString(utils.GetTimeForTimestamp(qS.StartTime)),
		EndTime:        utils.GetTimeAsString(utils.GetTimeForTimestamp(qS.EndTime)),
		SegmentMetrics: qS.SegmentMetrics,
		QueryKey:       qKey,
		QueryInfo:      qI,
	}
}

func ArchiveQuery(qT *pbm.TotalQueryData, clusterID string, queryChan chan *pbm.QueryStatWrite,
	segChan chan *pbm.SegmentMetricsWrite,
	hostname string) {
	if qT == nil || qT.QueryStat == nil {
		return
	}
	queryChan <- getQueryStatForWrite(qT, clusterID, hostname)
	qI := pbc.QueryInfo{}
	if qT.QueryStat.QueryInfo != nil {
		qI.QueryId = qT.QueryStat.QueryInfo.QueryId
		qI.PlanId = qT.QueryStat.QueryInfo.PlanId
		qI.UserName = qT.QueryStat.QueryInfo.UserName
		qI.DatabaseName = qT.QueryStat.QueryInfo.DatabaseName
		qI.Generator = qT.QueryStat.QueryInfo.Generator
	}
	for _, segStat := range qT.SegmentQueryMetrics {
		segChan <- getSegStatForWrite(segStat, clusterID, &qI, qT.QueryStat.QueryKey, utils.GetTimeForTimestamp(qT.QueryStat.CollectTime))
	}
}

func (bs *BackgroundStorage) AggtregateDataToQueryAndSession(qKey storage.QueryKey, qVal *storage.RunningQuery) (*pbm.TotalQueryData, error) {
	// create empty structure for store result
	qT := &pbm.TotalQueryData{
		QueryStat:           &pbm.QueryStat{},
		SegmentQueryMetrics: make([]*pbm.SegmentMetrics, 0),
	}
	// get total stat
	err := storage.AggregateQueryStat(qT, qKey, qVal, 0, storage.AggSegmentHost)
	if err != nil {
		return nil, fmt.Errorf("fail to convert running query %w", err)
	}
	// sanity check - StartTime and EndTime should be set
	if !qT.QueryStat.StartTime.IsValid() {
		qT.QueryStat.StartTime = timestamppb.New(time.Now())
	}
	if qT.QueryStat.StartTime.GetSeconds() == 0 {
		qT.QueryStat.StartTime = timestamppb.New(time.Now())
	}
	if !qT.QueryStat.EndTime.IsValid() {
		qT.QueryStat.EndTime = timestamppb.New(time.Now())
	}
	if qT.QueryStat.EndTime.GetSeconds() < qT.QueryStat.StartTime.GetSeconds() {
		qT.QueryStat.EndTime = qT.QueryStat.StartTime
	}
	qT.QueryStat.CollectTime = qT.QueryStat.EndTime
	qT.QueryStat.Usage = queryUsage(qT, qVal)
	if qT.QueryStat.Usage.ApplicationName == nil {
		// The session was not listed yet while the query ran.
		qT.QueryStat.Usage.ApplicationName = bs.SessionStorage.ApplicationName(int(qKey.Ssid))
	}
	// update session statistics (aggregated exec times only for top-level queries, nested_level == 0)
	err = bs.SessionStorage.UpdateSessionStat(qT.QueryStat, qVal.NestedLevel)
	if err != nil {
		return nil, fmt.Errorf("fail to aggregate session data %w", err)
	}

	return qT, nil
}

func (bs *BackgroundStorage) ArchiveOrAggregate(ctx context.Context,
	longQuery time.Duration,
	clusterID string,
	archChan chan *EndedQuery,
	queryChan chan *pbm.QueryStatWrite,
	segChan chan *pbm.SegmentMetricsWrite,
	hostname string) {
	for {
		select {
		case archS := <-archChan:
			qT, err := bs.AggtregateDataToQueryAndSession(*archS.QKey, archS.QVal)
			if err != nil {
				// just log error here
				bs.l.Errorf("fail gather aggregated data %v", err)
				continue
			}

			eTime := utils.GetTimeForTimestamp(qT.QueryStat.EndTime)
			sTime := utils.GetTimeForTimestamp(qT.QueryStat.StartTime)

			// record execution time in histogram
			if metrics.AgentMetrics != nil {
				metrics.AgentMetrics.QueryLatencies.With(map[string]string{}).Observe(eTime.Sub(sTime).Seconds())
				if storage.CheckQueryErrored(int32(qT.QueryStat.QueryStatus)) {
					metrics.AgentMetrics.FailedQueries.Inc()
				}
			}

			// 5. sent data to archive database
			if eTime.Sub(sTime) < longQuery {
				bs.l.Debugf("Aggregate query %v", *archS.QKey)
				err := bs.AggStorage.AggQuery(qT)
				if err != nil {
					bs.l.Errorf("fail to add query to aggregated storage %v", err)
				}
			} else {
				bs.l.Debugf("Archive query %v", *archS.QKey)
				// once again check context
				select {
				case <-ctx.Done():
					bs.l.Warn("Done ArchiveOrAggregate")
					return
				default:
					ArchiveQuery(qT, clusterID, queryChan, segChan, hostname)
				}
			}

		case <-ctx.Done():
			bs.l.Warn("Done ArchiveOrAggregate")
			return
		}
	}
}
