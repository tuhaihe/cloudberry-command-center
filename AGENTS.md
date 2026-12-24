<!--
  Licensed to the Apache Software Foundation (ASF) under one or more
  contributor license agreements. See the NOTICE file distributed
  with this work for additional information regarding copyright
  ownership. The ASF licenses this file to You under the Apache
  License, Version 2.0 (the "License"); you may not use this file
  except in compliance with the License. You may obtain a copy of the
  License at

     http://www.apache.org/licenses/LICENSE-2.0

  Unless required by applicable law or agreed to in writing, software
  distributed under the License is distributed on an "AS IS" BASIS,
  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
  implied. See the License for the specific language governing
  permissions and limitations under the License.
-->

# AGENTS.md — Developer & AI-Agent Guide

## Project Overview

**Apache Cloudberry Command Center** is a diagnostic and monitoring agent for
Apache Cloudberry clusters written in Go.
It collects query/session telemetry via the **gp_stats_collector** database extension,
aggregates data across Coordinator and Segment hosts, and exposes it over **gRPC** (plus an HTTP/CSV
export API).

| Aspect | Detail |
|--------|--------|
| Language | Go 1.25+ |
| Module path | `github.com/apache/cloudberry-command-center` |
| Entry point | `cmd/server/main.go` |
| Binary output | `devbin/cloudberry-command-center` |
| Test framework | [Ginkgo v2](https://onsi.github.io/ginkgo/) + Gomega |
| Proto toolchain | [Buf v2](https://buf.build/) with `protoc-gen-go` / `protoc-gen-go-grpc` |

For architecture details see `docs/service-architecture.md` and `docs/architecture.md`.

---

## Proto Files

All `.proto` definitions live under **`api/proto/`**, organised by service domain:

```
api/proto/
├── agent_coordinator/     # Coordinator-facing gRPC services
│   ├── action_service.proto
│   └── get_service.proto
├── agent_segment/         # Segment-facing gRPC services
│   ├── control_service.proto
│   ├── get_service.proto
│   └── set_service.proto
└── common/                # Shared message types
    ├── metrics.proto
    └── session.proto
```

Generated `*.pb.go` and `*_grpc.pb.go` files are committed alongside the `.proto` sources
(same directories).  
Generation is configured by `buf.yaml` (module root, includes `api/proto`) and
`buf.gen.yaml` (plugins & output options).

### Regenerating Proto Stubs

```bash
make genproto
```

This installs the pinned `protoc-gen-go` / `protoc-gen-go-grpc` versions and runs
`buf generate`.  You need the `buf` CLI installed (`brew install bufbuild/buf/buf` or
see <https://buf.build/docs/installation>).

---

## Building

```bash
make build        # generates protos → builds binary to devbin/cloudberry-command-center
```

To build **without** regenerating protos (e.g. when stubs are already up-to-date):

```bash
go build -o devbin/cloudberry-command-center ./cmd/server
```

### Prerequisites

| Tool | Install hint |
|------|-------------|
| Go 1.25+ | <https://go.dev/dl/> |
| Node.js 18+ | <https://nodejs.org/> or `nvm install 18` (required for `make build-ui` / `make build-all`) |
| `buf` CLI | `brew install bufbuild/buf/buf` or <https://buf.build/docs/installation> |
| `protoc-gen-go` | installed automatically by `make genproto` |
| `protoc-gen-go-grpc` | installed automatically by `make genproto` |

---

## Running Tests

**Use the Makefile target as the primary way to run the full test suite:**

```bash
make unittest
```

This executes all Ginkgo tests with the `-race` detector enabled:

```
go run github.com/onsi/ginkgo/v2/ginkgo@v2.28.0 run --race --github-output ./...
```

> **Note:** Always prefer `make unittest` over invoking `go test` directly — it ensures
> the correct Ginkgo CLI version and flags are used.

### Running a Single Package's Tests

If you need to iterate on a specific package:

```bash
go run github.com/onsi/ginkgo/v2/ginkgo@v2.28.0 run --race ./internal/storage/...
```

Or with plain `go test` (loses Ginkgo-specific output formatting):

```bash
go test -race ./internal/storage/...
```

---

## Linting & Formatting

```bash
make fmt           # gofmt all Go files
make lint          # golangci-lint (requires golangci-lint installed)
```

---

## Makefile Targets Summary

| Target | What it does |
|--------|-------------|
| `make genproto` | Install protoc plugins, run `buf generate` |
| `make build` | `genproto` → compile binary to `devbin/cloudberry-command-center` |
| `make unittest` | Run all Ginkgo tests with race detector |
| `make fmt` | Format Go source files |
| `make lint` | Run `golangci-lint` |
| `make check-node` | Verify Node.js ≥ 18 is installed (runs automatically before `build-ui`) |
| `make build-ui` | Build frontend (web/) and copy dist to `internal/httpui/dist` |
| `make build-all` | `genproto` → `build-ui` → compile binary with embedded UI |
| `make deb` | Build the Debian package into `devbin/packages/` |
| `make rpm` | Build the RPM into `devbin/packages/` |

---

## Configuration (for running the binary)

The binary reads `cloudberry-command-center.yaml` from the current working directory.  
Example configs for **coordinator** and **segment** roles are in `cmd/server/`:

- `cmd/server/coordinator.yaml`
- `cmd/server/segment.yaml`

See `README.md` for full configuration reference.
