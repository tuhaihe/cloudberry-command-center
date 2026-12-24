#!/usr/bin/env bash
# Licensed to the Apache Software Foundation (ASF) under one or more
# contributor license agreements. See the NOTICE file distributed
# with this work for additional information regarding copyright
# ownership. The ASF licenses this file to You under the Apache
# License, Version 2.0 (the "License"); you may not use this file
# except in compliance with the License. You may obtain a copy of the
# License at
#
#    http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
# implied. See the License for the specific language governing
# permissions and limitations under the License.

set -euo pipefail

# Requires a running demo cluster and its sourced Cloudberry/gpdemo environment.
root=$(pwd)
mkdir -p ci-smoke
cd ci-smoke
psql -X -v ON_ERROR_STOP=1 -d postgres -c 'CREATE EXTENSION IF NOT EXISTS gp_stats_collector'
psql -X -v ON_ERROR_STOP=1 -d postgres -c 'SELECT version(); SELECT * FROM gp_segment_configuration'
[[ $(psql -X -At -d postgres -c 'SHOW gpsc.enable') == on ]]
# The Web UI rejects a login when the coordinator did not check the password,
# and the demo cluster uses trust. Give the role a throwaway password and ask for
# it on IPv4 loopback, which only Command Center uses here.
smoke_password="ci-smoke-$RANDOM$RANDOM"
psql -X -v ON_ERROR_STOP=1 -d postgres -q \
  -c "ALTER ROLE \"$(id -un)\" PASSWORD '$smoke_password'"
hba_file=$(psql -X -At -v ON_ERROR_STOP=1 -d postgres -c 'SHOW hba_file')
cp -p "$hba_file" "$hba_file.smoke-orig"
agent_pid=
cleanup() {
  if [[ -n "$agent_pid" ]]; then
    kill "$agent_pid" 2>/dev/null || true
    wait "$agent_pid" 2>/dev/null || true
  fi
  rm -f "$root/ci-smoke/cloudberry-command-center.yaml" # it has the password
  mv "$hba_file.smoke-orig" "$hba_file"
  psql -X -d postgres -q -c 'SELECT pg_reload_conf()' > /dev/null || true
}
trap cleanup EXIT
# The first matching rule wins. An md5 rule also accepts SCRAM passwords.
{
  echo "host all \"$(id -un)\" 127.0.0.1/32 md5"
  cat "$hba_file.smoke-orig"
} > "$hba_file"
psql -X -v ON_ERROR_STOP=1 -d postgres -q -c 'SELECT pg_reload_conf()' > /dev/null
install -m 600 /dev/null cloudberry-command-center.yaml
cat > cloudberry-command-center.yaml <<EOF
role: coordinator
listen_port: 1432
ping_port: 1435
csv_port: 1440
ui_port: 1441
socket_file: $PWD/agent.sock
lockfile: $PWD/agent.lock
uds_file: /tmp/gpsc_agent.sock
segment_pull_rate_sec: 2
segment_pull_threads: 2
coordinator_connection:
  addrs: ["127.0.0.1:${PGPORT}"]
  db: postgres
  user: $(id -un)
  password: "$smoke_password"
  sslmode: disable
app:
  app_name: command-center-ci
  logging:
    level: debug
    file: stdout
  instrumentation:
    addr: "127.0.0.1:1433"
EOF
"$root/devbin/cloudberry-command-center" --config-path "$PWD" > agent.log 2>&1 &
agent_pid=$!
# Authentication is enabled by default. Log in as the database role running
# this script (gpadmin in CI, a member of the default admin_roles) and use the
# session cookie for the API checks below.
cookie_jar="$PWD/cookies.txt"
login_payload=$(printf '{"username":"%s","password":"%s"}' "$(id -un)" "$smoke_password")
# A successful process start alone does not establish database connectivity.
# This endpoint goes through the coordinator gRPC service to the real catalog.
for attempt in {1..60}; do
  kill -0 "$agent_pid"
  if curl --noproxy '*' --fail --silent --max-time 5 \
      -c "$cookie_jar" -H 'Content-Type: application/json' \
      -d "$login_payload" 'http://[::1]:1441/api/auth/login' > login.json \
    && curl --noproxy '*' --fail --silent --max-time 5 \
      -b "$cookie_jar" 'http://[::1]:1441/api/databases' > databases.json; then
    if python3 -c 'import json; assert "postgres" in json.load(open("databases.json"))["databases"]'; then
      curl --noproxy '*' --fail --silent --max-time 5 'http://[::1]:1441/' > index.html
      grep -q '<html' index.html
      cat databases.json
      echo 'Cloudberry + Command Center smoke test passed'
      exit 0
    fi
  fi
  sleep 2
done
cat agent.log
exit 1
