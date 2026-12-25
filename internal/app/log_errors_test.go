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

package app

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"github.com/apache/cloudberry-command-center/internal/alerts"
	"github.com/apache/cloudberry-command-center/internal/logerrors"
)

func TestGatherLogErrors(t *testing.T) {
	app := &AgentApp{}
	gather := func() alerts.Snapshot {
		gatherer := &alertGatherer{
			server: &fakeAlertGRPC{}, probe: func(context.Context) error { return errProbe }, logErrors: app.logErrorSamples,
		}
		snapshot, err := gatherer.gather(context.Background())
		require.NoError(t, err)
		return snapshot
	}
	assert.True(t, gather().RuleSuppressed("log_panic"), "log_errors is off")

	app.clusterLogErrors = logerrors.NewCluster(100, time.Hour)
	assert.True(t, gather().RuleSuppressed("log_error_burst"), "no host was asked yet")

	now := timestamppb.Now()
	app.clusterLogErrors.Apply("sdw1", &pb.GetLogErrorsResponse{Enabled: true, Groups: []*pb.LogErrorGroup{{
		Id: 1, Segindex: 2, Severity: "PANIC", Sqlstate: "XX000", Count: 3, FirstTime: now, LastTime: now,
		Samples: []*pb.LogErrorSample{{Message: "first"}, {Message: "second"}},
	}}}, nil, time.Now())
	snapshot := gather()
	assert.False(t, snapshot.RuleSuppressed("log_panic"), "the logs are read also while the database is down")
	assert.Equal(t, []alerts.LogErrorSample{{
		Hostname: "sdw1", Reporting: true, Errors: 3, Panics: []alerts.PanicSample{{Segindex: 2, SQLState: "XX000", Message: "second"}},
	}}, snapshot.LogErrors)
}
