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

package auth

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v4"
	"github.com/stretchr/testify/assert"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func TestEffectiveRole(t *testing.T) {
	everyList := roleMembership{superuser: true, admin: true, operator: true, basic: true}
	for _, test := range []struct {
		name        string
		member      roleMembership
		defaultRole string
		wantRole    Role
		wantSource  string
	}{
		{"superuser", everyList, "self", RoleAdmin, "superuser"},
		{"admin membership", roleMembership{admin: true, operator: true, basic: true}, "self", RoleAdmin, "admin_roles"},
		{"operator membership", roleMembership{operator: true, basic: true}, "self", RoleOperator, "operator_roles"},
		{"basic membership", roleMembership{basic: true}, "self", RoleBasic, "basic_roles"},
		{"no membership, default self", roleMembership{}, "self", RoleSelf, "default_role"},
		{"no membership, default basic", roleMembership{}, "basic", RoleBasic, "basic"},
		{"no membership, no default", roleMembership{}, "", RoleBasic, "basic"},
		{"basic_roles means nothing without self", roleMembership{basic: true}, "basic", RoleBasic, "basic"},
	} {
		t.Run(test.name, func(t *testing.T) {
			role, source := effectiveRole(test.member, test.defaultRole)
			assert.Equal(t, test.wantRole, role)
			assert.Equal(t, test.wantSource, source)
		})
	}
}

func TestCoordinatorAddressOrdering(t *testing.T) {
	addrs := []string{"cdw:5432", "scdw:5432", "third:5432"}
	key := "test-ordering"
	assert.Equal(t, addrs, orderedAddrs(addrs, key))
	preferredAddrs.Store(key, "scdw:5432")
	defer preferredAddrs.Delete(key)
	assert.Equal(t, []string{"scdw:5432", "cdw:5432", "third:5432"}, orderedAddrs(addrs, key))
	assert.Equal(t, []string{"cdw:5432", "scdw:5432", "third:5432"}, addrs, "input must not be modified")
}

type sqlStateError string

func (e sqlStateError) Error() string    { return "server error " + string(e) }
func (e sqlStateError) SQLState() string { return string(e) }

func TestShouldTryNextAddr(t *testing.T) {
	assert.True(t, shouldTryNextAddr(errors.New("dial tcp: connection refused")))
	assert.True(t, shouldTryNextAddr(fmt.Errorf("wrapped: %w", sqlStateError("57P03"))), "standby in recovery")
	assert.False(t, shouldTryNextAddr(fmt.Errorf("wrapped: %w", sqlStateError("28P01"))), "wrong password")
	assert.False(t, shouldTryNextAddr(sqlStateError("28000")), "pg_hba reject")
	assert.False(t, shouldTryNextAddr(sqlStateError("3D000")), "missing database")
	assert.True(t, IsAuthError(fmt.Errorf("x: %w", sqlStateError("28P01"))))
	assert.False(t, IsAuthError(errors.New("timeout")))
}

func TestConnectCoordinatorTriesEveryAddress(t *testing.T) {
	// Two closed local ports: both are tried and the last error is returned.
	pg := config.PGConfig{Addrs: []string{"127.0.0.1:1", "127.0.0.1:2"}, User: "u", DB: "d", SSLMode: "disable"}
	var tried []string
	_, err := ConnectCoordinator(context.Background(), pg, func(cfg *pgx.ConnConfig) {
		tried = append(tried, fmt.Sprintf("%s:%d", cfg.Host, cfg.Port))
	})
	assert.Error(t, err)
	assert.Equal(t, []string{"127.0.0.1:1", "127.0.0.1:2"}, tried)

	_, err = ConnectCoordinator(context.Background(), config.PGConfig{}, nil)
	assert.Error(t, err)
}
