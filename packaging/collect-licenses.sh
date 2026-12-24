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

# Collect the licence and notice files of everything compiled into the binary:
# Go modules, the Go standard library, and the npm packages of the web UI.
# Run from the repository root after `make build-ui`.
# Writes to devbin/licenses.

set -euo pipefail

out=devbin/licenses
rm -rf "$out"

collect() { # <name> <source directory>
  local files
  files=$(find -L "$2" -maxdepth 1 -type f \
    \( -iname 'licen[sc]e*' -o -iname 'copying*' -o -iname 'notice*' \) ! -name '*.go')
  # Some npm packages state their licence only in package.json.
  [[ -n $files || ! -f $2/package.json ]] || files=$2/package.json
  if [[ -z $files ]]; then
    echo "ERROR: no licence file for $1 in $2" >&2
    return 1
  fi
  mkdir -p "$out/$1"
  while IFS= read -r file; do install -m 0644 "$file" "$out/$1/"; done <<< "$files"
}

collect go "$(go env GOROOT)"

modules=$(CGO_ENABLED=0 go list -deps \
  -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}' ./cmd/server | sort -u)
while read -r module dir; do collect "go/$module" "$dir"; done <<< "$modules"

packages=$(cd web && npm ls --omit=dev --all --parseable | tail -n +2 | sort -u)
while IFS= read -r dir; do collect "npm/${dir#*/web/node_modules/}" "$dir"; done <<< "$packages"
