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
	"path/filepath"
	"sync"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
)

// maxLogErrorPages bounds one pull from one host. The rest follows with the
// next pull.
const maxLogErrorPages = 20

// PullLogErrors keeps the cluster view of the log errors up to date until the
// context ends. Unlike the query data it asks all hosts, also those with only
// mirrors or failed instances: their logs say why.
func PullLogErrors(ctx context.Context, l *zap.SugaredLogger, cfg *config.Config, cluster *logerrors.Cluster) {
	ticker := time.NewTicker(cfg.LogErrors.Interval)
	defer ticker.Stop()
	var hosts map[string]logerrors.Instances
	for {
		if current, err := logErrorHosts(ctx, cfg); err != nil {
			// The logs matter most when the database has a problem: go on with
			// the hosts of the last time.
			l.Warnf("log errors: cannot list the hosts: %v", err)
		} else {
			hosts = current
			cluster.KeepHosts(hosts)
		}
		var wg sync.WaitGroup
		slots := make(chan struct{}, max(cfg.SegmentPullThreads, 1))
		for host, instances := range hosts {
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				pullLogErrorsFrom(ctx, cfg, cluster, host, instances)
			}()
		}
		wg.Wait()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// logErrorHosts returns the instances of the cluster by host. They are not known
// with custom_segment_list.
func logErrorHosts(ctx context.Context, cfg *config.Config) (map[string]logerrors.Instances, error) {
	hosts := make(map[string]logerrors.Instances)
	if cfg.CustomSegmentList != nil {
		for _, segment := range *cfg.CustomSegmentList {
			hosts[segment.Hostname] = nil
		}
		return hosts, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	segments, err := gp.GetSegmentConfig(ctx, time.Duration(cfg.ConfigCacheDurabilitySec*float64(time.Second)))
	if err != nil {
		return nil, err
	}
	for _, segment := range segments {
		if hosts[segment.Hostname] == nil {
			hosts[segment.Hostname] = make(logerrors.Instances)
		}
		hosts[segment.Hostname][filepath.Clean(segment.Datadir)] = int32(segment.Content)
	}
	return hosts, nil
}

func pullLogErrorsFrom(ctx context.Context, cfg *config.Config, cluster *logerrors.Cluster, host string, instances logerrors.Instances) {
	conn, err := getGrpcClientConnection(ctx, host, cfg.ListenPort, cfg.SegmentConnectTimeoutSec)
	if err != nil {
		cluster.SetFailed(host, logerrors.HostUnreachable, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.SegmentGetTimeoutSec*float64(time.Second)))
	defer cancel()
	client := pb.NewGetQueryInfoClient(conn)
	for range maxLogErrorPages {
		response, err := client.GetLogErrors(ctx, cluster.NextRequest(host), grpc.MaxCallRecvMsgSize(int(cfg.MaxMessageSize)))
		if status.Code(err) == codes.Unimplemented {
			cluster.SetFailed(host, logerrors.HostUnsupported, "the agent on this host is older than this feature; upgrade it")
			return
		}
		if err != nil {
			cluster.SetFailed(host, logerrors.HostUnreachable, fmt.Sprintf("cannot get data from the agent: %v", status.Convert(err).Message()))
			return
		}
		cluster.Apply(host, response, instances, time.Now())
		if !response.More {
			return
		}
	}
}
