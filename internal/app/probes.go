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

	"github.com/apache/cloudberry-command-center/internal/alerts"
)

// RunProbes starts the probe queries.
func (app *AgentApp) RunProbes(ctx context.Context) {
	go app.probeService.Run(ctx)
}

// probeSamples returns the last result of each probe for the alert rules.
func (app *AgentApp) probeSamples() []alerts.ProbeSample {
	latest := app.probeService.Latest()
	samples := make([]alerts.ProbeSample, 0, len(latest))
	for _, item := range latest {
		sample := alerts.ProbeSample{
			ID: item.Probe.ID, Name: item.Probe.Name, Database: item.Probe.Database,
			Status: item.Result.Status, Error: item.Result.Error, SlowSeconds: item.Probe.SlowSeconds,
		}
		if item.Result.ElapsedMs != nil {
			sample.Seconds = *item.Result.ElapsedMs / 1000
		}
		samples = append(samples, sample)
	}
	return samples
}
