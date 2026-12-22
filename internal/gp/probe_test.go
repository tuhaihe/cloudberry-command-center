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
	"encoding/binary"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/apache/cloudberry-command-center/internal/config"
)

// startFakePostgres accepts connections and answers the startup packet with
// startup, then every query with an empty result.
func startFakePostgres(t *testing.T, startup []byte) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = listener.Close()
		wg.Wait()
	})
	wg.Go(func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			wg.Go(func() {
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				length := make([]byte, 4)
				if _, readErr := io.ReadFull(conn, length); readErr != nil {
					return
				}
				_, _ = io.CopyN(io.Discard, conn, int64(binary.BigEndian.Uint32(length))-4)
				if startup == nil {
					_, _ = io.Copy(io.Discard, conn) // hang
					return
				}
				_, _ = conn.Write(startup)
				header := make([]byte, 5)
				for {
					if _, readErr := io.ReadFull(conn, header); readErr != nil || header[0] != 'Q' {
						return
					}
					_, _ = io.CopyN(io.Discard, conn, int64(binary.BigEndian.Uint32(header[1:]))-4)
					_, _ = conn.Write(append(pgMessage('C', "SELECT 1\x00"), pgMessage('Z', "I")...))
				}
			})
		}
	})
	return listener.Addr().String()
}

func pgMessage(kind byte, body string) []byte {
	message := binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(body)+4))
	return append(message, body...)
}

func pgError(code string) []byte {
	return pgMessage('E', "SFATAL\x00C"+code+"\x00Msorry\x00\x00")
}

func TestProbeCoordinator(t *testing.T) {
	ready := append(pgMessage('R', "\x00\x00\x00\x00"), pgMessage('Z', "I")...)
	healthy := startFakePostgres(t, ready)
	hung := startFakePostgres(t, nil)
	probe := func(timeout time.Duration, addrs ...string) (error, time.Duration) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		start := time.Now()
		err := ProbeCoordinator(ctx, &config.PGConfig{Addrs: addrs, User: "cc", Password: "SECRET", DB: "postgres", SSLMode: "disable"})
		return err, time.Since(start)
	}

	err, _ := probe(5*time.Second, healthy)
	assert.NoError(t, err)

	// A hung first address does not hide a healthy second one.
	err, took := probe(5*time.Second, hung, healthy)
	assert.NoError(t, err)
	assert.Less(t, took, 2*time.Second)

	err, took = probe(200*time.Millisecond, hung)
	assert.Error(t, err)
	assert.Less(t, took, 2*time.Second)

	err, _ = probe(5*time.Second, startFakePostgres(t, pgError("57P03")))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "SECRET")

	err, _ = probe(5*time.Second, startFakePostgres(t, pgError("53300")))
	assert.NoError(t, err, "a server that is out of connections is up")

	err, _ = probe(5 * time.Second)
	assert.Error(t, err)
}
