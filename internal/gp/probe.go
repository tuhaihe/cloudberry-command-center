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

package gp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v4"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// ProbeTimeout bounds one ProbeCoordinator call.
const ProbeTimeout = 3 * time.Second

// ProbeCoordinator reports whether the coordinator accepts a connection and
// answers SELECT 1. It opens its own connection instead of using the shared
// pool: a pool that is busy or waiting for a resource group must not look like
// an outage. All addresses are tried at the same time, so an unreachable host
// cannot use up the time of the others; one answer is enough. There are no
// retries.
func ProbeCoordinator(ctx context.Context, cfg *config.PGConfig) error {
	if len(cfg.Addrs) == 0 {
		return errors.New("no coordinator address configured")
	}
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	results := make(chan error, len(cfg.Addrs))
	for _, addr := range cfg.Addrs {
		go func() {
			err := probeAddress(ctx, cfg, addr)
			if err != nil {
				err = fmt.Errorf("%s: %w", addr, err)
			}
			results <- err
		}()
	}
	failures := make([]string, 0, len(cfg.Addrs))
	for range cfg.Addrs {
		select {
		case err := <-results:
			if err == nil {
				return nil
			}
			failures = append(failures, err.Error())
		case <-ctx.Done():
			return errors.New(strings.Join(append(failures, "no answer in time"), "; "))
		}
	}
	return errors.New(strings.Join(failures, "; "))
}

func probeAddress(ctx context.Context, cfg *config.PGConfig, addr string) error {
	connConfig, err := pgx.ParseConfig(config.ConnString(addr, cfg.DB, cfg.User, cfg.Password, cfg.SSLMode, cfg.SSLRootCert, cfg.StatementTimeout))
	if err != nil {
		return errors.New("invalid connection settings")
	}
	conn, err := pgx.ConnectConfig(ctx, connConfig)
	var sqlError interface{ SQLState() string }
	if errors.As(err, &sqlError) && sqlError.SQLState() == "53300" {
		// "too many clients": the server is up and answering.
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	// Without the bypass SELECT 1 could wait for a resource group slot.
	if _, err = conn.PgConn().Exec(ctx, "set gp_resource_group_bypass = on").ReadAll(); err != nil && !errors.As(err, &sqlError) {
		return err
	}
	_, err = conn.PgConn().Exec(ctx, "select 1").ReadAll()
	return err
}
