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
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
)

// oldAgent does not have GetLogErrors.
type oldAgent struct {
	pb.UnimplementedGetQueryInfoServer
}

type pagedAgent struct {
	pb.UnimplementedGetQueryInfoServer
}

func (pagedAgent) GetLogErrors(_ context.Context, in *pb.GetLogErrorsReq) (*pb.GetLogErrorsResponse, error) {
	now := timestamppb.Now()
	return &pb.GetLogErrorsResponse{
		Enabled: true,
		Epoch:   "e",
		Groups:  []*pb.LogErrorGroup{{Id: in.AfterSeq + 1, DataDir: "/d", FirstTime: now, LastTime: now}},
		LastSeq: in.AfterSeq + 1,
		More:    in.AfterSeq < 2,
		Sources: []*pb.LogErrorSource{{DataDir: "/d"}},
	}, nil
}

func TestPullLogErrorsFrom(t *testing.T) {
	cfg, err := config.DefaultConfig()
	require.NoError(t, err)
	cfg.SegmentGetTimeoutSec = 2
	cluster := logerrors.NewCluster(100, time.Hour)
	// Connections are kept by host name, so every agent needs its own.
	pull := func(host string, agent pb.GetQueryInfoServer) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		cfg.ListenPort = uint32(listener.Addr().(*net.TCPAddr).Port)
		if agent == nil {
			require.NoError(t, listener.Close())
		} else {
			server := grpc.NewServer()
			pb.RegisterGetQueryInfoServer(server, agent)
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(server.Stop)
		}
		pullLogErrorsFrom(context.Background(), cfg, cluster, host, nil)
	}
	pull("127.0.0.1", oldAgent{})
	pull("localhost", pagedAgent{})
	pull("127.0.0.2", nil)

	hosts := map[string]logerrors.HostState{
		"127.0.0.1": logerrors.HostUnsupported,
		"localhost": logerrors.HostOK,
		"127.0.0.2": logerrors.HostUnreachable,
	}
	states, _ := cluster.Hosts()
	require.Len(t, states, 3)
	for _, host := range states {
		assert.Equal(t, hosts[host.Host], host.State, host.Message)
	}
	assert.Len(t, cluster.Find(func(logerrors.HostGroup) bool { return true }), 3, "all pages are read")
}
