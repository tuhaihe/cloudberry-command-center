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

GIT_REVISION=`git rev-parse --short HEAD`
GOFMT_FILES?=$$(find . -name '*.go' | grep -v .git | grep -v parser | grep -v vendor)

UNAME_S := $(shell uname -s)

ifeq ($(UNAME_S),Darwin)
	GOFLAGS := -ldflags=-extldflags=-Wl
else
	GOFLAGS :=
endif

GINKGO_CLI=github.com/onsi/ginkgo/v2/ginkgo@v2.28.0
PROTOC_GEN_GO=google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.11
PROTOC_GEN_GO_GRPC=google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.1
BUF_CLI=github.com/bufbuild/buf/cmd/buf@v1.71.0

# Ensure go-installed tools (protoc-gen-go, protoc-gen-go-grpc, buf) are on PATH.
export PATH := $(shell go env GOPATH)/bin:$(PATH)

####################### BUILD #######################

genproto:
	go install $(PROTOC_GEN_GO)
	go install $(PROTOC_GEN_GO_GRPC)
	go install $(BUF_CLI)
	buf generate

genbin:
	mkdir -p devbin

build: genproto genbin
	go build -pgo=auto -o devbin/cloudberry-command-center $(GOFLAGS) ./cmd/server

####################### UI BUILD #######################

MIN_NODE_VERSION := 18

check-node:
	@NODE_VER=$$(node -v 2>/dev/null | sed 's/^v//' | cut -d. -f1); \
	if [ -z "$$NODE_VER" ]; then \
		echo "ERROR: Node.js is not installed. Node.js >= $(MIN_NODE_VERSION) is required for building the UI."; \
		echo "Install it from https://nodejs.org/ or via nvm: nvm install $(MIN_NODE_VERSION)"; \
		exit 1; \
	elif [ "$$NODE_VER" -lt $(MIN_NODE_VERSION) ]; then \
		echo "ERROR: Node.js >= $(MIN_NODE_VERSION) is required, but found $$(node -v)."; \
		echo "Please upgrade Node.js. If using nvm: nvm install $(MIN_NODE_VERSION) && nvm use $(MIN_NODE_VERSION)"; \
		exit 1; \
	fi

build-ui: check-node
	cd web && npm ci && npm run build
	rm -rf internal/httpui/dist
	cp -r web/dist internal/httpui/dist

build-all: genproto build-ui genbin
	go build -pgo=auto -o devbin/cloudberry-command-center $(GOFLAGS) ./cmd/server

####################### TESTS #######################

unittest:
	go run $(GINKGO_CLI) run --race --github-output ./...

####################### LINTERS #######################

fmt:
	gofmt -w $(GOFMT_FILES)

lint:
	golangci-lint run --timeout=10m

####################### PACKAGES #######################

NAME := cloudberry-command-center
# pom.xml holds the release version, for example 0.1.0-incubating. Packages
# carry "incubating" in their name and use the plain number as version.
VERSION := $(shell sed -n 's:^  <version>\(.*\)-incubating</version>:\1:p' pom.xml)
RELEASE ?= 1
UNITDIR ?= /usr/lib/systemd/system
DATADIR := $(DESTDIR)/usr/share/$(NAME)

# A static binary runs on every supported distribution, whatever its glibc.
build-release: build-ui genbin
	CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o devbin/$(NAME) ./cmd/server
	packaging/collect-licenses.sh

# Shared by the Debian and RPM packages, so both have the same file layout.
install:
	install -D -m 0755 devbin/$(NAME) $(DESTDIR)/usr/bin/$(NAME)
	install -D -m 0644 packaging/$(NAME).service $(DESTDIR)$(UNITDIR)/$(NAME).service
	install -d -m 0755 $(DESTDIR)/etc/$(NAME) $(DATADIR)
	install -m 0644 cmd/server/coordinator.yaml cmd/server/segment.yaml LICENSE NOTICE DISCLAIMER $(DATADIR)
	cp -r devbin/licenses $(DATADIR)/

deb:
	dpkg-buildpackage -us -uc -b
	mkdir -p devbin/packages
	mv ../apache-$(NAME)-incubating_$(VERSION)_* devbin/packages/

rpm: build-release
	rpmbuild -bb --define '_topdir $(CURDIR)/devbin/rpmbuild' \
		--define '_rpmdir $(CURDIR)/devbin/packages' \
		--define '_rpmfilename %%{NAME}-%%{VERSION}-%%{RELEASE}.%%{ARCH}.rpm' \
		--define 'cc_source $(CURDIR)' --define 'cc_version $(VERSION)' \
		--define 'cc_release $(RELEASE)' packaging/$(NAME).spec

.PHONY: build-release install deb rpm
