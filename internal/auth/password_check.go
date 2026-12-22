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
	"fmt"
	"io"

	"github.com/jackc/pgconn"
	"github.com/jackc/pgproto3/v2"
)

// ErrPasswordNotVerified means the coordinator accepted a login connection
// without asking for the password, so the password proves nothing. It wraps
// ErrInvalidCredentials: clients see an ordinary failed login, and only the
// server log names the cause.
var ErrPasswordNotVerified = fmt.Errorf("%w: the coordinator accepted the connection without checking the password", ErrInvalidCredentials)

// passwordCheck watches the authentication messages of a connection to learn
// whether the server verified a password. A server that does (md5,
// scram-sha-256, and password, ldap, pam or radius, which all arrive as a
// cleartext request) asks for it before it reports AuthenticationOk. With
// trust, peer, ident and cert, AuthenticationOk comes without a request.
type passwordCheck struct {
	requested bool
	verified  bool
}

// watch wraps build so that every new connection attempt starts unverified.
// Attempts can follow each other within one login: another coordinator address,
// another resolved IP, or a retry with or without TLS.
func (c *passwordCheck) watch(build pgconn.BuildFrontendFunc) pgconn.BuildFrontendFunc {
	return func(r io.Reader, w io.Writer) pgconn.Frontend {
		*c = passwordCheck{}
		return &watchedFrontend{Frontend: build(r, w), check: c}
	}
}

type watchedFrontend struct {
	pgconn.Frontend
	check *passwordCheck
}

func (f *watchedFrontend) Receive() (pgproto3.BackendMessage, error) {
	msg, err := f.Frontend.Receive()
	if err != nil {
		return msg, err
	}
	// Only known password requests count, so a method added later is rejected
	// until it is reviewed here.
	switch msg.(type) {
	case *pgproto3.AuthenticationCleartextPassword,
		*pgproto3.AuthenticationMD5Password,
		*pgproto3.AuthenticationSASL: // pgconn supports only SCRAM here
		f.check.requested = true
	case *pgproto3.AuthenticationOk:
		f.check.verified = f.check.requested
	}
	return msg, nil
}
