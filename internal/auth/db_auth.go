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
	"strings"

	"github.com/jackc/pgx/v4"

	"github.com/apache/cloudberry-command-center/internal/config"
)

var ErrInvalidCredentials = errors.New("invalid username or password")

// AuthenticateDatabase authenticates a UI login by opening a short-lived
// connection as the supplied Cloudberry role. The connection uses the normal
// Cloudberry pg_hba/password policy; the Command Center service account is not
// used to bypass password verification. A connection that the server accepted
// without checking the password is rejected with ErrPasswordNotVerified.
func AuthenticateDatabase(ctx context.Context, pg config.PGConfig, authConfig config.AuthConfig, username, password string) (*Identity, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" || len(pg.Addrs) == 0 {
		return nil, ErrInvalidCredentials
	}
	var check passwordCheck
	conn, err := ConnectCoordinator(ctx, pg, func(connConfig *pgx.ConnConfig) {
		connConfig.User = username
		connConfig.Password = password
		connConfig.BuildFrontend = check.watch(connConfig.BuildFrontend)
	})
	if err != nil {
		if IsAuthError(err) {
			return nil, ErrInvalidCredentials
		}
		return nil, fmt.Errorf("connect to coordinator for login: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if !check.verified {
		return nil, fmt.Errorf("%w; the pg_hba.conf rule on %s that matches this role and the Command Center host uses trust, peer, ident or cert: change it to scram-sha-256, md5 or another password method",
			ErrPasswordNotVerified, conn.Config().Host)
	}

	var isSuper bool
	if err := conn.QueryRow(ctx, `SELECT rolsuper FROM pg_roles WHERE rolname = current_user`).Scan(&isSuper); err != nil {
		return nil, fmt.Errorf("read database role: %w", err)
	}

	// A membership that cannot be read counts as none, so an error never gives
	// more rights.
	role, _ := effectiveRole(roleMembership{
		superuser: isSuper,
		admin:     databaseRoleMember(ctx, conn, authConfig.AdminRoles),
		operator:  databaseRoleMember(ctx, conn, authConfig.OperatorRoles),
		basic:     databaseRoleMember(ctx, conn, authConfig.BasicRoles),
	}, authConfig.DefaultRole)
	return &Identity{Username: username, Role: role}, nil
}

func databaseRoleMember(ctx context.Context, conn *pgx.Conn, roleNames []string) bool {
	if len(roleNames) == 0 {
		return false
	}
	var member bool
	err := conn.QueryRow(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM pg_roles r
  WHERE r.rolname = ANY($1::text[])
    AND (r.rolname = current_user OR pg_has_role(current_user, r.oid, 'member'))
)`, roleNames).Scan(&member)
	return err == nil && member
}

// ErrRoleRevoked means a database role may no longer use Command Center: it
// was dropped, lost LOGIN, passed its VALID UNTIL time or had its password
// changed since the session was issued.
var ErrRoleRevoked = errors.New("database role can no longer log in")

// RoleState is the current database view of a signed-in user.
type RoleState struct {
	Role      Role
	Superuser bool
	// CredentialFingerprint changes when the role's password changes. It is
	// empty when the service account cannot read pg_authid (not a superuser);
	// password changes are then not detected until the session expires.
	CredentialFingerprint string
}

// LookupDatabaseRole re-reads a signed-in user's role through the Command
// Center service account. It returns ErrRoleRevoked when the role no longer
// exists, cannot log in or has expired.
func LookupDatabaseRole(ctx context.Context, pg config.PGConfig, authConfig config.AuthConfig, username string) (RoleState, error) {
	conn, err := ConnectCoordinator(ctx, pg, nil)
	if err != nil {
		return RoleState{}, fmt.Errorf("connect to coordinator: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()

	var canLogin, expired bool
	var member roleMembership
	err = conn.QueryRow(ctx, `
SELECT r.rolcanlogin,
       COALESCE(r.rolvaliduntil < now(), false),
       r.rolsuper,
       EXISTS (
          SELECT 1 FROM pg_roles a
          WHERE a.rolname = ANY($2::text[])
            AND (a.rolname = r.rolname OR pg_has_role(r.oid, a.oid, 'member'))
       ),
       EXISTS (
          SELECT 1 FROM pg_roles o
          WHERE o.rolname = ANY($3::text[])
            AND (o.rolname = r.rolname OR pg_has_role(r.oid, o.oid, 'member'))
       ),
       EXISTS (
          SELECT 1 FROM pg_roles b
          WHERE b.rolname = ANY($4::text[])
            AND (b.rolname = r.rolname OR pg_has_role(r.oid, b.oid, 'member'))
       )
FROM pg_roles r
WHERE r.rolname = $1`, username, authConfig.AdminRoles, authConfig.OperatorRoles, authConfig.BasicRoles).
		Scan(&canLogin, &expired, &member.superuser, &member.admin, &member.operator, &member.basic)
	if errors.Is(err, pgx.ErrNoRows) {
		return RoleState{}, ErrRoleRevoked
	}
	if err != nil {
		return RoleState{}, fmt.Errorf("read database role: %w", err)
	}
	if !canLogin || expired {
		return RoleState{}, ErrRoleRevoked
	}
	state := RoleState{Superuser: member.superuser}
	state.Role, _ = effectiveRole(member, authConfig.DefaultRole)

	// pg_authid is readable only by superusers. A permission error here is
	// expected for an unprivileged service account and only disables
	// password-change detection.
	var fingerprint string
	if err := conn.QueryRow(ctx, `SELECT md5(COALESCE(rolpassword, '')) FROM pg_authid WHERE rolname = $1`, username).Scan(&fingerprint); err == nil {
		state.CredentialFingerprint = fingerprint
	}
	return state, nil
}
