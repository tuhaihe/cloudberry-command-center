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
	"testing"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSharedPoolPerAddress(t *testing.T) {
	const addr = "pool-test:5432"
	open := func() *sqlx.DB {
		db, err := sqlx.Open("pgx", "host=127.0.0.1 port=1") // does not connect
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	first, second := open(), open()

	assert.Same(t, first, sharePool(addr, first))
	assert.Same(t, first, sharePool(addr, second), "a slower caller gets the pool that is already there")
	assert.ErrorContains(t, second.Ping(), "database is closed")
	assert.NotContains(t, first.Ping().Error(), "database is closed")

	replacement := open()
	forgetPool(addr, first)
	assert.Same(t, replacement, sharePool(addr, replacement))
	forgetPool(addr, first)
	assert.Same(t, replacement, connectionMap[addr], "a late failure must not drop the new pool")
	forgetPool(addr, replacement)
}
