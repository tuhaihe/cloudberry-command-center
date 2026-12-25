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

package config

import (
	"fmt"
	"net"
	"strings"

	"github.com/jackc/pgx/v4"
	"github.com/jackc/pgx/v4/stdlib"
)

// OwnApplicationName is the application_name of every database connection that
// Command Center opens for itself. Connections of the SQL editor and of metric
// probes run statements of users and add a suffix, so an exact match never
// covers them. Workload rules act on none of these connections.
const OwnApplicationName = "cloudberry-command-center"

func RegisterConfigForConnString(connString string, cfg PGConfig) (string, error) {
	pgxCfg, err := pgx.ParseConfig(connString)
	if err != nil {
		return "", fmt.Errorf("failed to parse pgx config: %w", err)
	}

	pgxCfg.PreferSimpleProtocol = true
	return stdlib.RegisterConnConfig(pgxCfg), nil
}

// Config represents PostgreSQL configuration (one or more nodes)
type PGConfig struct {
	Addrs            []string `json:"addrs" yaml:"addrs"`
	DB               string   `json:"db" yaml:"db"`
	User             string   `json:"user" yaml:"user"`
	Password         string   `json:"password" yaml:"password"`
	SSLMode          string   `json:"sslmode" yaml:"sslmode"`
	SSLRootCert      string   `json:"sslrootcert" yaml:"sslrootcert"`
	MaxOpenConn      int      `json:"max_open_conn" yaml:"max_open_conn"`
	MaxIdleConn      int      `json:"max_idle_conn" yaml:"max_idle_conn"`
	StatementTimeout int      `json:"statement_timeout" yaml:"statement_timeout"`
}

const (
	defaultSSLMode = "require"
)

type defaultConfigOptions struct {
	user string
	db   string
}

type DefaultConfigOption func(*defaultConfigOptions)

func WithUser(user string) DefaultConfigOption {
	return func(options *defaultConfigOptions) {
		options.user = user
	}
}

func WithDB(db string) DefaultConfigOption {
	return func(options *defaultConfigOptions) {
		options.db = db
	}
}

func DefaultPGConfig(options ...DefaultConfigOption) PGConfig {
	opts := &defaultConfigOptions{}
	for _, o := range options {
		o(opts)
	}
	return PGConfig{
		MaxOpenConn:      32,
		MaxIdleConn:      32,
		DB:               opts.db,
		User:             opts.user,
		StatementTimeout: 0,
	}
}

// String implements Stringer
func (c PGConfig) String() string {
	return fmt.Sprintf("Addrs: '%s' DB: '%s' User: '%s' SSLRootCert: '%s'", c.Addrs, c.DB, c.User, c.SSLRootCert)
}

func (c PGConfig) Validate() error {
	if len(c.Addrs) == 0 {
		return fmt.Errorf("no addresses provided")
	}

	if c.StatementTimeout < 0 {
		return fmt.Errorf("statement_timeout can't be negative")
	}

	return nil
}

func (c PGConfig) DSN() string {
	return c.DSNWithAddr("")
}

func (c PGConfig) DSNWithAddr(addr string) string {
	if addr == "" && len(c.Addrs) > 0 {
		addr = c.Addrs[0]
	}
	return ConnString(
		addr,
		c.DB,
		c.User,
		c.Password,
		c.SSLMode,
		c.SSLRootCert,
		c.StatementTimeout,
	)
}

// ConnString constructs a libpq keyword/value connection string. Values are
// quoted and escaped as libpq requires, so a password or path containing a
// space, a quote or a backslash survives parsing unchanged.
func ConnString(addr, dbname, user, password, sslMode, sslRootCert string, statementTimeout int) string {
	var connParams []string
	add := func(key, value string) {
		connParams = append(connParams, key+"="+quoteConnValue(value))
	}

	host, port, err := net.SplitHostPort(addr)
	if err == nil {
		add("host", host)
		add("port", port)
	} else {
		add("host", addr)
	}

	if dbname != "" {
		add("dbname", dbname)
	}

	if user != "" {
		add("user", user)
	}

	if password != "" {
		add("password", password)
	}

	if sslRootCert != "" {
		add("sslrootcert", sslRootCert)
	}

	if sslMode != "" {
		add("sslmode", sslMode)
	} else {
		add("sslmode", defaultSSLMode)
	}

	if statementTimeout != 0 {
		add("statement_timeout", fmt.Sprintf("%d", statementTimeout))
	}

	add("application_name", OwnApplicationName)

	return strings.Join(connParams, " ")
}

// quoteConnValue quotes a keyword/value connection string value following the
// libpq rules: values that are empty or contain whitespace, a single quote or a
// backslash are wrapped in single quotes, with ' and \ escaped by a backslash.
// Plain values are left as they are so existing connection strings keep their
// familiar form.
func quoteConnValue(value string) string {
	if value != "" && !strings.ContainsAny(value, " \t\n\r\v\f'\\") {
		return value
	}
	var b strings.Builder
	b.Grow(len(value) + 2)
	b.WriteByte('\'')
	for _, r := range value {
		if r == '\'' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}
