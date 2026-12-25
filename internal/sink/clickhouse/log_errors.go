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

package clickhouse

// TableLogErrors has the errors of the server logs (migration 0005).
const TableLogErrors = "log_errors_part"

// LogErrorColumns are the columns of TableLogErrors, in the order in which the
// writer fills them.
var LogErrorColumns = []string{
	"cluster_id", "hostname", "epoch", "group_id", "seq", "data_dir", "dbid", "segindex", "ssid", "ccnt",
	"postmaster_start", "severity", "sqlstate", "records", "first_time", "collect_time",
	"samples.time", "samples.message", "samples.hint", "samples.user", "samples.database", "samples.remote_host",
	"samples.pid", "samples.slice_id", "samples.detail", "samples.context", "samples.statement",
}
