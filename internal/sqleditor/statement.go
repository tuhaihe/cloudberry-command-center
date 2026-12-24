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

package sqleditor

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// auditPreviewRunes is how much of a statement the audit log shows.
const auditPreviewRunes = 160

// HasMultipleStatements reports whether sql holds more than one statement.
// It skips string literals, quoted identifiers, dollar quotes and comments,
// and allows one trailing semicolon. pgx's extended protocol would reject a
// second statement too; this check makes the rule explicit and gives a clear
// error before anything is sent to the database.
func HasMultipleStatements(sql string) bool {
	sawTerminator := false
	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == '-' && strings.HasPrefix(sql[i:], "--"):
			i = skipLineComment(sql, i)
			continue
		case c == '/' && strings.HasPrefix(sql[i:], "/*"):
			i = skipBlockComment(sql, i)
			continue
		case isSpace(c):
			i++
			continue
		}
		if sawTerminator {
			return true
		}
		switch {
		case c == ';':
			sawTerminator = true
			i++
		case c == '\'':
			escapes := i > 0 && (sql[i-1] == 'e' || sql[i-1] == 'E') && (i == 1 || !isIdentChar(sql[i-2]))
			i = skipQuoted(sql, i, '\'', escapes)
		case c == '"':
			i = skipQuoted(sql, i, '"', false)
		case c == '$':
			if tag, ok := dollarTag(sql, i); ok {
				end := strings.Index(sql[i+len(tag):], tag)
				if end < 0 {
					return false
				}
				i += len(tag) + end + len(tag)
			} else {
				i++
			}
		case isIdentChar(c):
			// Consume a whole word so that a '$' inside an identifier
			// (allowed in PostgreSQL) is not taken for a dollar quote.
			for i < len(sql) && (isIdentChar(sql[i]) || sql[i] == '$') {
				i++
			}
		default:
			i++
		}
	}
	return false
}

func skipLineComment(sql string, i int) int {
	end := strings.IndexByte(sql[i:], '\n')
	if end < 0 {
		return len(sql)
	}
	return i + end + 1
}

// skipBlockComment skips a /* */ comment; PostgreSQL allows nesting.
func skipBlockComment(sql string, i int) int {
	depth := 0
	for i < len(sql) {
		switch {
		case strings.HasPrefix(sql[i:], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(sql[i:], "*/"):
			depth--
			i += 2
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(sql)
}

func skipQuoted(sql string, i int, quote byte, backslashEscapes bool) int {
	i++
	for i < len(sql) {
		switch {
		case backslashEscapes && sql[i] == '\\':
			i += 2
		case sql[i] == quote:
			if i+1 < len(sql) && sql[i+1] == quote {
				i += 2
				continue
			}
			return i + 1
		default:
			i++
		}
	}
	return len(sql)
}

// dollarTag returns the opening $tag$ at sql[i], if there is one. $1 style
// parameters are not tags.
func dollarTag(sql string, i int) (string, bool) {
	j := i + 1
	for j < len(sql) && sql[j] != '$' {
		c := sql[j]
		if !isIdentChar(c) || (j == i+1 && c >= '0' && c <= '9') {
			return "", false
		}
		j++
	}
	if j >= len(sql) {
		return "", false
	}
	return sql[i : j+1], true
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

func isIdentChar(c byte) bool {
	return c == '_' || c >= 0x80 || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// stripLeadingComments drops leading whitespace and comments so that a
// comment cannot hide the statement in an audit entry.
func stripLeadingComments(sql string) string {
	for {
		sql = strings.TrimLeftFunc(sql, unicode.IsSpace)
		switch {
		case strings.HasPrefix(sql, "--"):
			sql = sql[skipLineComment(sql, 0):]
		case strings.HasPrefix(sql, "/*"):
			sql = sql[skipBlockComment(sql, 0):]
		default:
			return sql
		}
	}
}

// FirstKeyword returns the first word of a statement in upper case, or "" when
// it does not start with one.
func FirstKeyword(sql string) string {
	sql = stripLeadingComments(sql)
	end := 0
	for end < len(sql) && isIdentChar(sql[end]) {
		end++
	}
	return strings.ToUpper(sql[:end])
}

// AuditSummary describes a statement for the audit log: a SHA-256 of the
// full text, its length in bytes and a short preview that starts at the
// first real token and never splits a character.
func AuditSummary(sql string) string {
	sum := sha256.Sum256([]byte(sql))
	preview := strings.Join(strings.Fields(stripLeadingComments(sql)), " ")
	if utf8.RuneCountInString(preview) > auditPreviewRunes {
		runes := []rune(preview)
		preview = string(runes[:auditPreviewRunes]) + "…"
	}
	return fmt.Sprintf("sql_sha256=%s sql_len=%d sql=%s", hex.EncodeToString(sum[:]), len(sql), preview)
}
