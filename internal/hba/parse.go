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

// Package hba shows and edits the pg_hba.conf file of the coordinator.
package hba

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Rule is one rule of the file, or a line that is not a valid rule.
type Rule struct {
	Line      int      `json:"line"`
	Type      string   `json:"type"`
	Databases []string `json:"databases"`
	Users     []string `json:"users"`
	Address   string   `json:"address,omitempty"`
	Method    string   `json:"method"`
	Options   []string `json:"options,omitempty"`
	// Comment is the text right above the rule and behind it.
	Comment string `json:"comment,omitempty"`
	Error   string `json:"error,omitempty"`
	Warning string `json:"warning,omitempty"`

	databases, users []token
	address          address
}

// token is one item of a field. Quotes take the special meaning away from
// words like all.
type token struct {
	text   string
	quoted bool
}

func (t token) is(keyword string) bool { return !t.quoted && t.text == keyword }

func (t token) String() string {
	if t.quoted {
		return `"` + strings.ReplaceAll(t.text, `"`, `""`) + `"`
	}
	return t.text
}

type address struct {
	keyword  string // all, samehost or samenet
	host     string // a host name, or a domain with a leading dot
	ip       netip.Addr
	mask     []byte
	maskBits int
}

func (a address) contains(ip netip.Addr) bool {
	if a.ip.BitLen() != ip.BitLen() {
		return false
	}
	rule, client := a.ip.AsSlice(), ip.AsSlice()
	for i, mask := range a.mask {
		if (rule[i]^client[i])&mask != 0 {
			return false
		}
	}
	return true
}

var methods = []string{
	"trust", "reject", "scram-sha-256", "md5", "password", "gss", "sspi", "ident", "peer",
	"ldap", "radius", "cert", "pam", "bsd",
}

// parse reads content the way PostgreSQL does. A line it cannot read becomes a
// Rule with an Error.
func parse(content string) []Rule {
	rules := []Rule{}
	lines := strings.Split(content, "\n")
	var comments []string
	for i := 0; i < len(lines); i++ {
		number := i + 1
		line := strings.TrimSuffix(lines[i], "\r")
		// A backslash at the end continues the line.
		for strings.HasSuffix(line, `\`) && i+1 < len(lines) {
			i++
			line = strings.TrimSuffix(line, `\`) + strings.TrimSuffix(lines[i], "\r")
		}
		fields, comment := splitFields(line)
		if len(fields) == 0 {
			if comment == "" {
				comments = nil
			} else {
				comments = append(comments, comment)
			}
			continue
		}
		rule := Rule{Line: number, Databases: []string{}, Users: []string{}}
		if err := rule.parseFields(fields); err != nil {
			rule.Error = err.Error()
		} else {
			rule.Warning = rule.trustWarning()
		}
		if comment != "" {
			comments = append(comments, comment)
		}
		rule.Comment = strings.Join(comments, "\n")
		comments = nil
		rules = append(rules, rule)
	}
	return rules
}

// splitFields follows next_token and next_field_expand of the server: blanks
// separate fields, commas separate the items of one field.
func splitFields(line string) (fields [][]token, comment string) {
	joined := false
	for pos := 0; ; {
		for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t' || line[pos] == '\r' || line[pos] == ',') {
			pos++
		}
		if pos == len(line) {
			return fields, ""
		}
		if line[pos] == '#' {
			return fields, strings.TrimSpace(strings.TrimLeft(line[pos:], "#"))
		}
		var text strings.Builder
		inQuote, wasQuote, startQuote, comma := false, false, false, false
		for ; pos < len(line); pos++ {
			c := line[pos]
			if !inQuote && (c == ' ' || c == '\t' || c == '\r' || c == '#') {
				break
			}
			if !inQuote && c == ',' {
				comma = true
				pos++
				break
			}
			if c != '"' || wasQuote {
				text.WriteByte(c)
			}
			wasQuote = inQuote && c == '"' && !wasQuote
			if c == '"' {
				inQuote = !inQuote
				if text.Len() == 0 {
					startQuote = true
				}
			}
		}
		item := token{text: text.String(), quoted: startQuote}
		if joined {
			fields[len(fields)-1] = append(fields[len(fields)-1], item)
		} else {
			fields = append(fields, []token{item})
		}
		joined = comma
	}
}

func (r *Rule) parseFields(fields [][]token) error {
	next := func(name string, single bool) ([]token, error) {
		if len(fields) == 0 {
			return nil, fmt.Errorf("the line ends before the %s", name)
		}
		field := fields[0]
		if single && len(field) > 1 {
			return nil, fmt.Errorf("only one value is allowed for the %s", name)
		}
		fields = fields[1:]
		return field, nil
	}
	field, err := next("connection type", true)
	if err != nil {
		return err
	}
	r.Type = field[0].text
	if !slices.Contains([]string{"local", "host", "hostssl", "hostnossl", "hostgssenc", "hostnogssenc"}, r.Type) {
		return fmt.Errorf("unknown connection type %q", r.Type)
	}
	if r.databases, err = next("database", false); err != nil {
		return err
	}
	r.Databases = texts(r.databases)
	if r.users, err = next("user", false); err != nil {
		return err
	}
	r.Users = texts(r.users)
	if r.Type != "local" {
		if field, err = next("address", true); err != nil {
			return err
		}
		var needsMask bool
		r.Address = field[0].String()
		if r.address, needsMask, err = parseAddress(field[0]); err != nil {
			return err
		}
		if needsMask {
			if field, err = next("netmask", true); err != nil {
				return err
			}
			mask, maskErr := netip.ParseAddr(field[0].text)
			if maskErr != nil || mask.BitLen() != r.address.ip.BitLen() {
				return fmt.Errorf("%q is not a netmask for %s; write the address as address/bits", field[0].text, r.Address)
			}
			r.Address += " " + field[0].text
			r.address.setMask(mask.AsSlice())
		}
	}
	if field, err = next("authentication method", true); err != nil {
		return err
	}
	r.Method = field[0].text
	switch {
	case !slices.Contains(methods, r.Method):
		return fmt.Errorf("unknown authentication method %q", r.Method)
	case r.Method == "peer" && r.Type != "local":
		return fmt.Errorf("peer works for local connections only")
	case r.Method == "cert" && r.Type != "hostssl":
		return fmt.Errorf("cert works for hostssl connections only")
	case (r.Method == "gss" || r.Method == "sspi") && r.Type == "local":
		return fmt.Errorf("%s does not work for local connections", r.Method)
	case r.Method == "ident" && r.Type == "local":
		r.Method = "peer" // the server does the same
	}
	for _, field := range fields {
		for _, option := range field {
			if !strings.Contains(option.text, "=") {
				// Not the text: it can be a part of a password.
				return errors.New("an option is not of the form name=value")
			}
			r.Options = append(r.Options, option.text)
		}
	}
	return nil
}

func texts(tokens []token) []string {
	out := make([]string, len(tokens))
	for i, item := range tokens {
		out[i] = item.String()
	}
	return out
}

func parseAddress(item token) (parsed address, needsMask bool, err error) {
	if item.is("all") || item.is("samehost") || item.is("samenet") {
		return address{keyword: item.text}, false, nil
	}
	text, bits, cidr := strings.Cut(item.text, "/")
	ip, ipErr := netip.ParseAddr(text)
	isIP := ipErr == nil
	switch {
	case !isIP && cidr:
		return parsed, false, fmt.Errorf("%q is not an IP address", text)
	case !isIP && (text == "" || !hostname.MatchString(text)):
		return parsed, false, fmt.Errorf("%q is not a host name or an IP address", text)
	case !isIP:
		return address{host: strings.ToLower(text)}, false, nil
	case !cidr:
		return address{ip: ip}, true, nil
	}
	prefix, err := netip.ParsePrefix(ip.WithZone("").String() + "/" + bits)
	if err != nil {
		return parsed, false, fmt.Errorf("invalid number of bits in %q", item.text)
	}
	parsed.ip = ip.WithZone("")
	mask := make([]byte, ip.BitLen()/8)
	for i := range prefix.Bits() {
		mask[i/8] |= 0x80 >> (i % 8)
	}
	parsed.setMask(mask)
	return parsed, false, nil
}

var hostname = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func (a *address) setMask(mask []byte) {
	a.mask, a.maskBits = mask, 0
	for _, part := range mask {
		for ; part != 0; part &= part - 1 {
			a.maskBits++
		}
	}
}

// trustWarning says who gets in without a password when that is a wide group:
// more than 256 IPv4 addresses, a domain, or every user of the coordinator host.
func (r *Rule) trustWarning() string {
	if r.Method != "trust" {
		return ""
	}
	users := "as " + strings.Join(r.Users, ", ")
	if slices.ContainsFunc(r.users, func(item token) bool { return item.is("all") }) {
		users = "as any user, superusers included,"
	} else if r.Type == "local" {
		return ""
	}
	from := ""
	switch {
	case r.Type == "local":
		from = "Everyone with an account on the coordinator host"
	case r.address.keyword == "all", r.address.mask != nil && r.address.maskBits == 0:
		from = "Everyone who can reach the coordinator"
	case r.address.keyword == "samenet":
		from = "Every host in the networks of the coordinator"
	case strings.HasPrefix(r.address.host, "."), r.address.mask != nil && (r.address.ip.Is4() && r.address.maskBits < 24 || r.address.ip.Is6() && r.address.maskBits < 64):
		from = "Every host in " + r.Address
	default:
		return ""
	}
	return from + " can connect " + users + " without a password."
}

// maxListFiles limits the files one field can read.
const maxListFiles = 50

// expandFiles replaces items like @admins by the content of the named files,
// which are relative to dir.
func expandFiles(tokens []token, dir string) []token {
	files := maxListFiles
	return expandList(tokens, dir, &files)
}

func expandList(tokens []token, dir string, files *int) []token {
	out := make([]token, 0, len(tokens))
	for _, item := range tokens {
		if item.quoted || len(item.text) < 2 || item.text[0] != '@' {
			out = append(out, item)
			continue
		}
		path := item.text[1:]
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		// The server ignores a file it cannot read. The limits stop lists that
		// contain themselves.
		info, err := os.Stat(path)
		if *files--; err != nil || *files < 0 || !info.Mode().IsRegular() || info.Size() > maxFileBytes {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for line := range strings.Lines(string(data)) {
			fields, _ := splitFields(strings.TrimRight(line, "\r\n"))
			for _, field := range fields {
				out = append(out, expandList(field, filepath.Dir(path), files)...)
			}
		}
	}
	return out
}

var (
	quotedSecret = regexp.MustCompile(`"(ldapbindpasswd|radiussecrets)=(?:[^"]|"")*"?`)
	plainSecret  = regexp.MustCompile(`\b(ldapbindpasswd|radiussecrets)=(?:"(?:[^"]|"")*"?|[^\s"])+`)
)

// hideSecrets replaces the passwords that options can contain.
func hideSecrets(text string) string {
	return plainSecret.ReplaceAllString(quotedSecret.ReplaceAllString(text, `"$1=***"`), "$1=***")
}
