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
	"time"

	"github.com/apache/cloudberry-command-center/internal/alerts"
)

// logErrorSamples returns the recent errors in the server logs for the alert
// rules. nil means that they are not collected or not known yet.
func (app *AgentApp) logErrorSamples() []alerts.LogErrorSample {
	if app.clusterLogErrors == nil {
		return nil
	}
	var samples []alerts.LogErrorSample
	for _, host := range app.clusterLogErrors.Activity(time.Now()) {
		sample := alerts.LogErrorSample{Hostname: host.Host, Reporting: host.Reporting, Errors: host.Errors}
		for _, group := range host.Panics {
			panicked := alerts.PanicSample{Segindex: group.Segindex, SQLState: group.Sqlstate}
			if n := len(group.Samples); n > 0 {
				panicked.Message = group.Samples[n-1].Message
			}
			sample.Panics = append(sample.Panics, panicked)
		}
		samples = append(samples, sample)
	}
	return samples
}
