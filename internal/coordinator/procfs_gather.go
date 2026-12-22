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
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"

	"github.com/apache/cloudberry-command-center/internal/gp/stat_activity"
	"github.com/apache/cloudberry-command-center/internal/storage"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"go.uber.org/zap"
)

const (
	jobsPerQuery = 1000
)

type (
	hostJobMap = map[string][]stat_activity.SessionPid

	ProcfsGatherStorage struct {
		l                  *zap.SugaredLogger
		statActivityLister statActivityLister
		qualityMu          sync.RWMutex
		lastHostsExpected  int64
		lastHostsResponded int64
	}
)

func NewProcfsGatherStorage(l *zap.SugaredLogger, sActivityLister statActivityLister) *ProcfsGatherStorage {
	return &ProcfsGatherStorage{
		l:                  l,
		statActivityLister: sActivityLister,
	}
}

func (ps *ProcfsGatherStorage) setLastQuality(hostsExpected, hostsResponded int64) {
	ps.qualityMu.Lock()
	ps.lastHostsExpected = hostsExpected
	ps.lastHostsResponded = hostsResponded
	ps.qualityMu.Unlock()
}

func (ps *ProcfsGatherStorage) LastHostsExpected() int64 {
	ps.qualityMu.RLock()
	defer ps.qualityMu.RUnlock()
	return ps.lastHostsExpected
}

func (ps *ProcfsGatherStorage) LastHostsResponded() int64 {
	ps.qualityMu.RLock()
	defer ps.qualityMu.RUnlock()
	return ps.lastHostsResponded
}

func (ps *ProcfsGatherStorage) getJobsMap(sessions []stat_activity.SessionPid) hostJobMap {
	hostJobs := make(hostJobMap)
	// make work for each host
	for _, process := range sessions {
		segHost := storage.GetHostnameForSegindex(int32(process.GpSegmentId))
		jobList, ok := hostJobs[segHost]
		if !ok {
			jobList = make([]stat_activity.SessionPid, 0, 10)
		}
		jobList = append(jobList, stat_activity.SessionPid{
			GpSegmentId: process.GpSegmentId,
			Pid:         process.Pid,
			SessId:      process.SessId,
		})
		hostJobs[segHost] = jobList
	}
	return hostJobs
}

func (ps *ProcfsGatherStorage) processProcfsRequests(ctx context.Context, hostname string, portn uint32, gatherTimeout time.Duration, maxMsgSize int, reqs []stat_activity.SessionPid, runtimeMetricsOnly bool) ([]*pbc.GpPidProcInfo, error) {
	grpcConn, err := getGrpcClientConnection(ctx, hostname, portn, gatherTimeout.Seconds())
	if err != nil {
		return nil, fmt.Errorf("grpc client connection error: %w", err)
	}
	cGet := pb.NewGetQueryInfoClient(grpcConn)
	ctxTimeout, ctxCancel := context.WithTimeout(ctx, gatherTimeout)
	defer ctxCancel()
	maxSizeOption := grpc.MaxCallRecvMsgSize(maxMsgSize)
	msgReq := &pb.GetPidProcInfoReq{
		SegmentProcess:     make([]*pb.SegmentProcess, 0, 10),
		RuntimeMetricsOnly: runtimeMetricsOnly,
	}
	var result []*pbc.GpPidProcInfo
	for _, req := range reqs {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
			msgReq.SegmentProcess = append(msgReq.SegmentProcess, &pb.SegmentProcess{
				GpSegmentId: int64(req.GpSegmentId),
				Pid:         int64(req.Pid),
				SessId:      int64(req.SessId),
			})
			if len(msgReq.SegmentProcess) >= jobsPerQuery {
				segResponse, errGet := cGet.GetPidProcStat(ctxTimeout, msgReq, maxSizeOption)
				if errGet != nil {
					return nil, fmt.Errorf("grpc get pid proc stat error: hostname %v port %v error %w", hostname, portn, errGet)
				}
				result = append(result, segResponse.GetPidProcData()...)
				msgReq.SegmentProcess = make([]*pb.SegmentProcess, 0, 10)
				msgReq.RuntimeMetricsOnly = runtimeMetricsOnly
			}
		}
	}
	if len(msgReq.SegmentProcess) > 0 {
		segResponse, errGet := cGet.GetPidProcStat(ctxTimeout, msgReq, maxSizeOption)
		if errGet != nil {
			return nil, fmt.Errorf("grpc get pid proc stat error: hostname %v port %v error %w", hostname, portn, errGet)
		}
		result = append(result, segResponse.GetPidProcData()...)
	}
	return result, nil
}

func (ps *ProcfsGatherStorage) processHostStatRequest(ctx context.Context, hostname string, portn uint32, gatherTimeout time.Duration, maxMsgSize int) (*storage.HostStat, error) {
	grpcConn, err := getGrpcClientConnection(ctx, hostname, portn, gatherTimeout.Seconds())
	if err != nil {
		return nil, fmt.Errorf("grpc client connection error: %w", err)
	}
	cGet := pb.NewGetQueryInfoClient(grpcConn)
	ctxTimeout, ctxCancel := context.WithTimeout(ctx, gatherTimeout)
	defer ctxCancel()
	response, err := cGet.GetHostStat(ctxTimeout, &pb.GetHostStatReq{}, grpc.MaxCallRecvMsgSize(maxMsgSize))
	if err != nil {
		return nil, fmt.Errorf("grpc get host stat error: hostname %v port %v error %w", hostname, portn, err)
	}
	result := &storage.HostStat{}
	if loadAvg := response.GetLoadAvg(); loadAvg != nil {
		result.LoadAvg = &storage.HostLoadAvg{Avg1: loadAvg.GetAvg1(), Avg5: loadAvg.GetAvg5(), Avg15: loadAvg.GetAvg15()}
	}
	if cpuUsage := response.GetCpuUsage(); cpuUsage != nil {
		result.CPUUsage = cpuUsage.GetCpuUsage()
	}
	result.MemoryTotalBytes = response.GetMemoryTotalBytes()
	result.MemoryAvailableBytes = response.GetMemoryAvailableBytes()
	result.SwapTotalBytes = response.GetSwapTotalBytes()
	result.Counters = hostCountersFromProto(response.GetCounters(), time.Now())
	if osConfig := response.GetOs(); osConfig != nil {
		result.OSConfig = osConfig.GetValues()
	}
	if pxf := response.GetPxf(); pxf != nil {
		result.PXF = &storage.PXFServiceStatus{
			Reachable:            pxf.GetReachable(),
			Status:               pxf.GetStatus(),
			Version:              pxf.GetVersion(),
			APIVersion:           pxf.GetApiVersion(),
			BuildTime:            pxf.GetBuildTime(),
			Error:                pxf.GetError(),
			JVMMemoryUsedBytes:   pxf.GetJvmMemoryUsedBytes(),
			ProcessCPUUsage:      pxf.GetProcessCpuUsage(),
			ProcessUptimeSeconds: pxf.GetProcessUptimeSeconds(),
			MetricCount:          pxf.GetMetricCount(),
			PXFMetricNames:       pxf.GetPxfMetricNames(),
		}
	}
	if len(response.GetFilesystems()) > 0 {
		result.Filesystems = make([]storage.HostFilesystem, 0, len(response.GetFilesystems()))
		for _, fs := range response.GetFilesystems() {
			if fs == nil {
				continue
			}
			result.Filesystems = append(result.Filesystems, storage.HostFilesystem{
				MountPoint:     fs.GetMountPoint(),
				Device:         fs.GetDevice(),
				FSType:         fs.GetFsType(),
				TotalBytes:     fs.GetTotalBytes(),
				UsedBytes:      fs.GetUsedBytes(),
				FreeBytes:      fs.GetFreeBytes(),
				AvailableBytes: fs.GetAvailableBytes(),
				UsedPercent:    fs.GetUsedPercent(),
			})
		}
	}
	return result, nil
}

// hostCountersFromProto returns nil for an agent that does not send counters.
func hostCountersFromProto(c *pb.HostCounters, receivedAt time.Time) *storage.HostCounters {
	if c == nil {
		return nil
	}
	return &storage.HostCounters{
		BootID:           c.GetBootId(),
		SampleTime:       time.UnixMilli(c.GetSampleUnixMs()),
		ReceivedAt:       receivedAt,
		CPUUserSeconds:   c.GetCpuUserSeconds(),
		CPUSystemSeconds: c.GetCpuSystemSeconds(),
		CPUIowaitSeconds: c.GetCpuIowaitSeconds(),
		CPUIdleSeconds:   c.GetCpuIdleSeconds(),
		CPUStealSeconds:  c.GetCpuStealSeconds(),
		NetRxBytes:       c.GetNetRxBytes(),
		NetTxBytes:       c.GetNetTxBytes(),
		DiskReadBytes:    c.GetDiskReadBytes(),
		DiskWriteBytes:   c.GetDiskWriteBytes(),
		SwapFreeBytes:    c.GetSwapFreeBytes(),
		CommittedBytes:   c.GetCommittedAsBytes(),
		CommitLimitBytes: c.GetCommitLimitBytes(),
	}
}

func (ps *ProcfsGatherStorage) GatherHostStatForHosts(ctx context.Context, nPullers int, portn uint32, gatherTimeout time.Duration, maxMsgSize int, hostnames []string) storage.HostStatMap {
	if nPullers <= 0 || len(hostnames) == 0 {
		return storage.HostStatMap{}
	}
	ctxT, ctxTC := context.WithTimeout(ctx, gatherTimeout)
	defer ctxTC()

	var mu sync.Mutex
	result := make(storage.HostStatMap, len(hostnames))
	sem := make(chan struct{}, nPullers)
	var wg sync.WaitGroup
	for _, hostname := range hostnames {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			hostStat, err := ps.processHostStatRequest(ctxT, hostname, portn, gatherTimeout, maxMsgSize)
			if err != nil {
				ps.l.Warnf("failed to gather host stat from host %s: %v", hostname, err)
				return
			}
			mu.Lock()
			result[hostname] = hostStat
			mu.Unlock()
		}()
	}
	wg.Wait()
	return result
}

func (ps *ProcfsGatherStorage) GatherProcfsStat(ctx context.Context, nPullers int, portn uint32, gatherTimeout time.Duration, maxMsgSize int, runtimeMetricsOnly bool) ([]*pbc.GpPidProcInfo, error) {
	if nPullers <= 0 {
		return nil, fmt.Errorf("nPullers must be greater than 0, got %d", nPullers)
	}
	ps.l.Debug("GatherProcfsStat")
	sessions, err := ps.statActivityLister.ListAllSessions(ctx)
	if err != nil {
		return nil, fmt.Errorf("error listing sessions pids: %w", err)
	}
	hostJobs := ps.getJobsMap(sessions)
	ps.setLastQuality(int64(len(hostJobs)), 0)

	if len(hostJobs) == 0 {
		return nil, nil
	}

	ctxT, ctxTC := context.WithTimeout(ctx, gatherTimeout)
	defer ctxTC()

	var mu sync.Mutex
	var collected []*pbc.GpPidProcInfo
	var errs []string
	respondedHosts := int64(0)
	totalJobs := len(hostJobs)

	sem := make(chan struct{}, nPullers)
	var wg sync.WaitGroup

	for hostname, procfsProcesses := range hostJobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			result, errR := ps.processProcfsRequests(ctxT, hostname, portn, gatherTimeout, maxMsgSize, procfsProcesses, runtimeMetricsOnly)
			mu.Lock()
			defer mu.Unlock()
			if errR != nil {
				ps.l.Warnf("failed to gather procfs from host %s: %v", hostname, errR)
				errs = append(errs, fmt.Sprintf("host %s: %v", hostname, errR))
				return
			}
			respondedHosts++
			collected = append(collected, result...)
		}()
	}

	wg.Wait()
	ps.setLastQuality(int64(totalJobs), respondedHosts)

	if len(errs) == totalJobs {
		return nil, fmt.Errorf("all %d hosts failed: %s", totalJobs, strings.Join(errs, "; "))
	}
	return collected, nil
}
