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

package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHTTPListenAddr(t *testing.T) {
	for _, test := range []struct {
		host     string
		want     string
		loopback bool
	}{
		{host: "", want: "[::1]:1441", loopback: true},
		{host: "::1", want: "[::1]:1441", loopback: true},
		{host: "127.0.0.1", want: "127.0.0.1:1441", loopback: true},
		{host: "localhost", want: "localhost:1441", loopback: true},
		{host: "0.0.0.0", want: "0.0.0.0:1441"},
		{host: "::", want: "[::]:1441"},
		{host: "192.0.2.10", want: "192.0.2.10:1441"},
		{host: "2001:db8::10", want: "[2001:db8::10]:1441"},
		{host: "does-not-exist.invalid", want: "does-not-exist.invalid:1441"},
	} {
		t.Run(test.host, func(t *testing.T) {
			assert.Equal(t, test.want, httpListenAddr(test.host, 1441))
			assert.Equal(t, test.loopback, isLoopbackHost(test.host))
		})
	}
}
