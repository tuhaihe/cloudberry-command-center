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
	"crypto/hmac"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgproto3/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
)

const (
	fakeRole     = "gpadmin"
	fakePassword = "right-password"
)

var errFakeWrongPassword = errors.New("wrong password")

// fakeAuth runs the server side of one pg_hba method up to, but not
// including, AuthenticationOk.
type fakeAuth func(b *pgproto3.Backend) error

// fakeNoRequest is what the client sees for trust, peer, ident and cert: the
// server never asks for a password.
func fakeNoRequest(*pgproto3.Backend) error { return nil }

// fakeCleartext serves password, ldap, pam and radius, which look the same to
// the client.
func fakeCleartext(b *pgproto3.Backend) error {
	got, err := requestPassword(b, &pgproto3.AuthenticationCleartextPassword{}, pgproto3.AuthTypeCleartextPassword)
	if err != nil {
		return err
	}
	if got != fakePassword {
		return errFakeWrongPassword
	}
	return nil
}

func fakeMD5(b *pgproto3.Backend) error {
	salt := [4]byte{1, 2, 3, 4}
	got, err := requestPassword(b, &pgproto3.AuthenticationMD5Password{Salt: salt}, pgproto3.AuthTypeMD5Password)
	if err != nil {
		return err
	}
	if got != "md5"+md5Hex(md5Hex(fakePassword+fakeRole)+string(salt[:])) {
		return errFakeWrongPassword
	}
	return nil
}

func requestPassword(b *pgproto3.Backend, request pgproto3.BackendMessage, authType uint32) (string, error) {
	if err := b.SetAuthType(authType); err != nil {
		return "", err
	}
	if err := b.Send(request); err != nil {
		return "", err
	}
	msg, err := b.Receive()
	if err != nil {
		return "", err
	}
	response, ok := msg.(*pgproto3.PasswordMessage)
	if !ok {
		return "", errors.New("expected a password message")
	}
	return response.Password, nil
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func fakeSCRAM(b *pgproto3.Backend) error {
	if err := b.SetAuthType(pgproto3.AuthTypeSASL); err != nil {
		return err
	}
	if err := b.Send(&pgproto3.AuthenticationSASL{AuthMechanisms: []string{"SCRAM-SHA-256"}}); err != nil {
		return err
	}
	msg, err := b.Receive()
	if err != nil {
		return err
	}
	initial, ok := msg.(*pgproto3.SASLInitialResponse)
	if !ok {
		return errors.New("expected a SASL initial response")
	}
	clientFirstBare := strings.TrimPrefix(string(initial.Data), "n,,")
	_, clientNonce, _ := strings.Cut(clientFirstBare, "r=")

	salt := []byte("fake-server-salt")
	serverFirst := "r=" + clientNonce + "server,s=" + base64.StdEncoding.EncodeToString(salt) + ",i=4096"
	if err = b.SetAuthType(pgproto3.AuthTypeSASLContinue); err != nil {
		return err
	}
	if err = b.Send(&pgproto3.AuthenticationSASLContinue{Data: []byte(serverFirst)}); err != nil {
		return err
	}
	if msg, err = b.Receive(); err != nil {
		return err
	}
	final, ok := msg.(*pgproto3.SASLResponse)
	if !ok {
		return errors.New("expected a SASL response")
	}
	withoutProof, proof, _ := strings.Cut(string(final.Data), ",p=")

	salted, err := pbkdf2.Key(sha256.New, fakePassword, salt, 4096, sha256.Size)
	if err != nil {
		return err
	}
	authMessage := clientFirstBare + "," + serverFirst + "," + withoutProof
	clientKey := hmacSHA256(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	want := hmacSHA256(storedKey[:], authMessage)
	for i := range want {
		want[i] ^= clientKey[i]
	}
	if proof != base64.StdEncoding.EncodeToString(want) {
		return errFakeWrongPassword
	}
	signature := hmacSHA256(hmacSHA256(salted, "Server Key"), authMessage)
	return b.Send(&pgproto3.AuthenticationSASLFinal{Data: []byte("v=" + base64.StdEncoding.EncodeToString(signature))})
}

func hmacSHA256(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(message))
	return mac.Sum(nil)
}

// fakeUnavailable checks the password and then reports an error that makes the
// client fail over, as a standby in recovery does.
func fakeUnavailable(b *pgproto3.Backend) error {
	if err := fakeCleartext(b); err != nil {
		return err
	}
	_ = b.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "57P03", Message: "the database system is in recovery mode"})
	return errors.New("unavailable")
}

type fakePostgres struct {
	addr        string
	connections atomic.Int32
	queries     atomic.Int32
}

// startFakePostgres serves a coordinator that authenticates with auth and
// answers every query with one true boolean, so a login that gets that far is
// an admin.
func startFakePostgres(t *testing.T, auth fakeAuth) *fakePostgres {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &fakePostgres{addr: listener.Addr().String()}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			server.connections.Add(1)
			go server.serve(conn, auth)
		}
	}()
	return server
}

func (s *fakePostgres) serve(conn net.Conn, auth fakeAuth) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	b := pgproto3.NewBackend(pgproto3.NewChunkReader(conn), conn)
	startup, err := b.ReceiveStartupMessage()
	if err != nil {
		return
	}
	if _, ok := startup.(*pgproto3.SSLRequest); ok {
		_, _ = conn.Write([]byte("N")) // no TLS
		return
	}
	if err = auth(b); err != nil {
		if errors.Is(err, errFakeWrongPassword) {
			_ = b.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: "28P01", Message: "password authentication failed"})
		}
		return
	}
	_ = b.Send(&pgproto3.AuthenticationOk{})
	_ = b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})

	const boolOID, textArrayOID = 16, 1009
	var parameters []uint32
	var format int16
	for {
		msg, err := b.Receive()
		if err != nil {
			return
		}
		switch msg := msg.(type) {
		case *pgproto3.Parse:
			s.queries.Add(1)
			parameters = nil
			if strings.Contains(msg.Query, "$1") {
				parameters = []uint32{textArrayOID}
			}
			_ = b.Send(&pgproto3.ParseComplete{})
		case *pgproto3.Describe:
			if msg.ObjectType == 'S' {
				_ = b.Send(&pgproto3.ParameterDescription{ParameterOIDs: parameters})
			}
			_ = b.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{
				Name: []byte("value"), DataTypeOID: boolOID, DataTypeSize: 1, TypeModifier: -1, Format: format,
			}}})
		case *pgproto3.Bind:
			format = 0
			if len(msg.ResultFormatCodes) > 0 {
				format = msg.ResultFormatCodes[0]
			}
			_ = b.Send(&pgproto3.BindComplete{})
		case *pgproto3.Execute:
			value := []byte("t")
			if format == 1 {
				value = []byte{1}
			}
			_ = b.Send(&pgproto3.DataRow{Values: [][]byte{value}})
			_ = b.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
		case *pgproto3.Sync:
			_ = b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
		case *pgproto3.Terminate:
			return
		}
	}
}

func loginTo(t *testing.T, password string, addrs ...string) (*Identity, error) {
	t.Helper()
	return loginWith(t, "disable", password, addrs...)
}

func loginWith(t *testing.T, sslMode, password string, addrs ...string) (*Identity, error) {
	t.Helper()
	t.Cleanup(func() { preferredAddrs.Delete(strings.Join(addrs, ",")) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pg := config.PGConfig{Addrs: addrs, User: "service", DB: "postgres", SSLMode: sslMode}
	return AuthenticateDatabase(ctx, pg, config.DefaultAuthConfig(), fakeRole, password)
}

func TestAuthenticateDatabasePasswordMethods(t *testing.T) {
	for name, method := range map[string]fakeAuth{
		"scram-sha-256":                   fakeSCRAM,
		"md5":                             fakeMD5,
		"cleartext (password, ldap, pam)": fakeCleartext,
	} {
		t.Run(name, func(t *testing.T) {
			server := startFakePostgres(t, method)
			identity, err := loginTo(t, fakePassword, server.addr)
			require.NoError(t, err)
			assert.Equal(t, fakeRole, identity.Username)
			assert.Equal(t, RoleAdmin, identity.Role)

			_, err = loginTo(t, "wrong-password", server.addr)
			assert.ErrorIs(t, err, ErrInvalidCredentials)
			assert.NotErrorIs(t, err, ErrPasswordNotVerified)
		})
	}
}

func TestWrongPasswordIsNotHiddenByTLSRetry(t *testing.T) {
	// prefer starts with TLS, which this server refuses.
	for sslMode, connections := range map[string]int{"allow": 1, "prefer": 2} {
		t.Run(sslMode, func(t *testing.T) {
			server := startFakePostgres(t, fakeSCRAM)
			_, err := loginWith(t, sslMode, "wrong-password", server.addr)
			assert.ErrorIs(t, err, ErrInvalidCredentials)
			assert.EqualValues(t, connections, server.connections.Load(), "a wrong password is not tried again")

			_, err = loginWith(t, sslMode, fakePassword, server.addr)
			assert.NoError(t, err)
		})
	}
}

func TestAuthenticateDatabaseRejectsUnverifiedPassword(t *testing.T) {
	// The server sends the same messages for all of these methods.
	for _, method := range []string{"trust", "peer", "ident", "cert"} {
		t.Run(method, func(t *testing.T) {
			server := startFakePostgres(t, fakeNoRequest)
			// Even the right password proves nothing here.
			identity, err := loginTo(t, fakePassword, server.addr)
			assert.Nil(t, identity)
			require.ErrorIs(t, err, ErrPasswordNotVerified)
			assert.ErrorIs(t, err, ErrInvalidCredentials, "the client must see an ordinary failed login")
			assert.ErrorContains(t, err, "pg_hba.conf")
			assert.ErrorContains(t, err, method)
			assert.Zero(t, server.queries.Load(), "no query may run as an unverified role")
		})
	}
}

func TestAuthenticateDatabaseFailover(t *testing.T) {
	const closedAddr = "127.0.0.1:1"

	t.Run("reaches the next coordinator", func(t *testing.T) {
		standby := startFakePostgres(t, fakeUnavailable)
		primary := startFakePostgres(t, fakeSCRAM)
		identity, err := loginTo(t, fakePassword, closedAddr, standby.addr, primary.addr)
		require.NoError(t, err)
		assert.Equal(t, RoleAdmin, identity.Role)
		assert.EqualValues(t, 1, standby.connections.Load())
	})

	t.Run("a password request from another coordinator does not count", func(t *testing.T) {
		standby := startFakePostgres(t, fakeUnavailable)
		primary := startFakePostgres(t, fakeNoRequest)
		_, err := loginTo(t, fakePassword, standby.addr, primary.addr)
		assert.ErrorIs(t, err, ErrPasswordNotVerified)
		assert.EqualValues(t, 1, standby.connections.Load())
	})

	t.Run("stops at a coordinator that does not check", func(t *testing.T) {
		first := startFakePostgres(t, fakeNoRequest)
		second := startFakePostgres(t, fakeSCRAM)
		_, err := loginTo(t, fakePassword, first.addr, second.addr)
		assert.ErrorIs(t, err, ErrPasswordNotVerified)
		assert.Zero(t, second.connections.Load())
	})
}
