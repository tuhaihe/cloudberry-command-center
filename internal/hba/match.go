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

package hba

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"strings"
)

// Client is a connection to look up a rule for.
type Client struct {
	User     string
	Database string
	// IP is invalid for a connection over the Unix socket.
	IP  netip.Addr
	SSL bool
	// Replication is set for a WAL stream, which has no database.
	Replication bool
	// roles are the roles User is a member of, itself included.
	roles map[string]bool
}

// matcher finds the rule the server would use. The server uses the first rule
// that matches, whether the login then works or not.
type matcher struct {
	dir string // of the file, for @file items
	// lookupAddr and lookupHost resolve names; tests replace them.
	lookupAddr func(ctx context.Context, ip string) ([]string, error)
	lookupHost func(ctx context.Context, name string) ([]string, error)
	interfaces func() ([]net.Addr, error)
}

func newMatcher(dir string) matcher {
	return matcher{
		dir: dir, interfaces: net.InterfaceAddrs,
		lookupAddr: net.DefaultResolver.LookupAddr, lookupHost: net.DefaultResolver.LookupHost,
	}
}

func (m matcher) match(ctx context.Context, rules []Rule, client Client) *Rule {
	var name *string // of the client, looked up once
	for i := range rules {
		rule := &rules[i]
		if rule.Error != "" || !rule.takesType(client) {
			continue
		}
		if client.IP.IsValid() && !m.matchAddress(ctx, rule.address, client.IP, &name) {
			continue
		}
		if m.matchDatabase(rule, client) && m.matchUser(rule, client) {
			return rule
		}
	}
	return nil
}

func (r *Rule) takesType(client Client) bool {
	switch r.Type {
	case "local":
		return !client.IP.IsValid()
	case "hostssl":
		return client.IP.IsValid() && client.SSL
	case "hostnossl":
		return client.IP.IsValid() && !client.SSL
	case "hostgssenc":
		return false // GSSAPI encryption is not considered
	}
	return client.IP.IsValid()
}

func (m matcher) matchDatabase(rule *Rule, client Client) bool {
	return slices.ContainsFunc(expandFiles(rule.databases, m.dir), func(item token) bool {
		switch {
		case client.Replication || item.is("replication"):
			return client.Replication && item.is("replication")
		case item.is("all"):
			return true
		case item.is("sameuser"):
			return client.Database == client.User
		case item.is("samerole"), item.is("samegroup"):
			return client.roles[client.Database]
		}
		return item.text == client.Database
	})
}

func (m matcher) matchUser(rule *Rule, client Client) bool {
	return slices.ContainsFunc(expandFiles(rule.users, m.dir), func(item token) bool {
		if group, ok := strings.CutPrefix(item.text, "+"); ok && !item.quoted {
			return client.roles[group]
		}
		return item.is("all") || item.text == client.User
	})
}

func (m matcher) matchAddress(ctx context.Context, rule address, ip netip.Addr, name **string) bool {
	switch {
	case rule.keyword == "all":
		return true
	case rule.keyword != "":
		return m.isOwnAddress(ip, rule.keyword == "samenet")
	case rule.host == "":
		return rule.contains(ip)
	}
	if *name == nil {
		found := m.clientName(ctx, ip)
		*name = &found
	}
	if strings.HasPrefix(rule.host, ".") {
		return strings.HasSuffix(**name, rule.host)
	}
	return **name == rule.host
}

// clientName returns the host name of ip when the name also leads back to it.
func (m matcher) clientName(ctx context.Context, ip netip.Addr) string {
	names, err := m.lookupAddr(ctx, ip.String())
	if err != nil || len(names) == 0 {
		return ""
	}
	name := strings.ToLower(strings.TrimSuffix(names[0], "."))
	addresses, err := m.lookupHost(ctx, name)
	if err != nil || !slices.Contains(addresses, ip.String()) {
		return ""
	}
	return name
}

func (m matcher) isOwnAddress(ip netip.Addr, network bool) bool {
	addresses, err := m.interfaces()
	if err != nil {
		return false
	}
	for _, item := range addresses {
		prefix, err := netip.ParsePrefix(item.String())
		if err != nil {
			continue
		}
		if prefix.Addr() == ip || network && prefix.Contains(ip) {
			return true
		}
	}
	return false
}
