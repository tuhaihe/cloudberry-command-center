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
	"testing"

	"github.com/jackc/pgx/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConnStringQuotesSpecialValues(t *testing.T) {
	tests := []struct {
		name     string
		password string
	}{
		{name: "plain", password: "secret"},
		{name: "space", password: "two words"},
		{name: "single quote", password: "it's"},
		{name: "backslash", password: `back\slash`},
		{name: "mixed", password: `a 'b' \c = d`},
		{name: "leading and trailing space", password: " pad "},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dsn := ConnString("db-host:6432", "my db", "cc user", test.password, "disable", "", 5000)
			parsed, err := pgx.ParseConfig(dsn)
			require.NoError(t, err, dsn)
			assert.Equal(t, "db-host", parsed.Host)
			assert.Equal(t, uint16(6432), parsed.Port)
			assert.Equal(t, "my db", parsed.Database)
			assert.Equal(t, "cc user", parsed.User)
			assert.Equal(t, test.password, parsed.Password)
			assert.Equal(t, "5000", parsed.RuntimeParams["statement_timeout"])
			assert.Equal(t, OwnApplicationName, parsed.RuntimeParams["application_name"])
		})
	}
}

func TestConnStringKeepsPlainValuesUnquoted(t *testing.T) {
	dsn := ConnString("host1:5432", "postgres", "gpadmin", "pw", "", "", 0)
	assert.Equal(t, "host=host1 port=5432 dbname=postgres user=gpadmin password=pw sslmode=require application_name=cloudberry-command-center", dsn)
	dsn = ConnString("host1:5432", "postgres", "gpadmin", "", "verify-full", "/etc/ca dir/ca.pem", 0)
	assert.Contains(t, dsn, "sslrootcert='/etc/ca dir/ca.pem'")
}

func TestQuoteConnValue(t *testing.T) {
	assert.Equal(t, "abc", quoteConnValue("abc"))
	assert.Equal(t, "''", quoteConnValue(""))
	assert.Equal(t, `'a b'`, quoteConnValue("a b"))
	assert.Equal(t, `'it\'s'`, quoteConnValue("it's"))
	assert.Equal(t, `'a\\b'`, quoteConnValue(`a\b`))
}
