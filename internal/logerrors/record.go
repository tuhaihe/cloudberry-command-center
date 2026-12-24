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

// Package logerrors reads WARNING and above from the server CSV logs of the
// local database instances, aggregates them, and keeps the cluster-wide view
// on the coordinator.
package logerrors

import (
	"bytes"
	"strconv"
	"strings"
	"time"
)

// Columns of the Cloudberry CSV log, counted from 0.
const (
	colTime      = 0
	colUser      = 1
	colDatabase  = 2
	colPID       = 3
	colRemote    = 5
	colSession   = 9
	colCommand   = 10
	colSlice     = 12
	colSeverity  = 16
	colSQLState  = 17
	colMessage   = 18
	colDetail    = 19
	colHint      = 20
	colContext   = 23
	colStatement = 24
	columnCount  = 30
)

// maxFieldBytes bounds what is kept of one field. The rest of the field is
// read and dropped, so the size of a record does not matter.
const maxFieldBytes = 1024

// severityRank orders the severities that can be collected. Others are 0.
func severityRank(severity string) int {
	switch severity {
	case "WARNING":
		return 1
	case "ERROR":
		return 2
	case "FATAL":
		return 3
	case "PANIC":
		return 4
	}
	return 0
}

type parserState int

const (
	inUnquoted parserState = iota
	inQuoted
	afterQuote // a quote inside a quoted field: it ends the field or escapes a quote
	skipLine   // out of step: drop bytes up to the next line
)

// parser is an incremental reader for the CSV log. It can stop at any byte and
// go on with the next chunk. encoding/csv cannot do this: it needs the whole
// record in memory and reports a partial last line as an error.
type parser struct {
	minRank int
	state   parserState
	field   int
	keep    bool // the severity of the current record is not known yet, or is collected
	synced  bool // the last record was good
	fields  [columnCount][]byte

	offset      int64 // file offset of the next byte
	recordStart int64 // file offset where the current record starts
	malformed   int64
}

// reset moves the parser to a file offset. Unless the offset is known to be
// the start of a record, the rest of the line there is dropped.
func (p *parser) reset(offset int64, atRecordStart bool) {
	p.startRecord(offset)
	p.offset = offset
	p.synced = atRecordStart
	if !atRecordStart {
		p.state = skipLine
	}
}

func (p *parser) startRecord(offset int64) {
	p.recordStart = offset
	p.state = inUnquoted
	p.field = 0
	p.keep = true
	for i := range p.fields {
		p.fields[i] = p.fields[i][:0]
	}
}

// fail gives up on the current record. A run of bad lines counts once.
func (p *parser) fail() {
	if p.synced {
		p.malformed++
		p.synced = false
	}
	p.state = skipLine
}

func (p *parser) store(data []byte) {
	if !p.keep || p.field >= columnCount {
		return
	}
	if room := maxFieldBytes + 1 - len(p.fields[p.field]); len(data) > room {
		data = data[:room]
	}
	p.fields[p.field] = append(p.fields[p.field], data...)
}

func (p *parser) endField() {
	if p.field == colSeverity {
		p.keep = severityRank(string(p.fields[colSeverity])) >= p.minRank
	}
	p.field++
}

const timePattern = "0000-00-00 "

// isRecordStart reports whether c can be byte i of the time that starts every
// record. This finds the next record after a damaged one.
func isRecordStart(c byte, i int) bool {
	if timePattern[i] == '0' {
		return c >= '0' && c <= '9'
	}
	return c == timePattern[i]
}

// feed reads the next bytes of the file and calls emit for every complete
// record of the wanted severity. The parser is only valid during the call.
func (p *parser) feed(data []byte, emit func(*parser)) {
	base := p.offset
	p.offset += int64(len(data))
	for i := 0; i < len(data); {
		switch p.state {
		case skipLine:
			n := bytes.IndexByte(data[i:], '\n')
			if n < 0 {
				return
			}
			i += n + 1
			p.startRecord(base + int64(i))
		case inQuoted:
			n := bytes.IndexByte(data[i:], '"')
			if n < 0 {
				p.store(data[i:])
				return
			}
			p.store(data[i : i+n])
			i += n + 1
			p.state = afterQuote
		default:
			c := data[i]
			switch {
			case c == '\n':
				i++
				p.endRecord(base+int64(i), emit)
				continue
			case c == ',':
				p.endField()
				p.state = inUnquoted
			case c == '"' && p.state == afterQuote:
				p.store(data[i : i+1])
				p.state = inQuoted
			case c == '"' && len(p.fields[min(p.field, columnCount-1)]) == 0:
				p.state = inQuoted
			case p.state == afterQuote || c == '"':
				p.fail()
			case p.field == colTime && len(p.fields[colTime]) < len(timePattern) && !isRecordStart(c, len(p.fields[colTime])):
				p.fail()
			default:
				p.store(data[i : i+1])
			}
			i++
		}
	}
}

func (p *parser) endRecord(next int64, emit func(*parser)) {
	p.endField()
	if p.field != columnCount {
		p.fail()
	} else {
		p.synced = true
		if p.keep {
			emit(p)
		}
	}
	p.startRecord(next)
}

// text returns a kept field as valid UTF-8, marked when it was cut.
func (p *parser) text(col int) string {
	raw := p.fields[col]
	cut := len(raw) > maxFieldBytes
	if cut {
		raw = raw[:maxFieldBytes]
	}
	s := strings.ToValidUTF8(string(raw), "")
	if cut {
		s += "…"
	}
	return s
}

// number reads fields such as con12, cmd3, slice1 and p6985. Missing is 0.
func (p *parser) number(col int, prefix string) int64 {
	n, _ := strconv.ParseInt(strings.TrimPrefix(string(p.fields[col]), prefix), 10, 64)
	return n
}

// time reads the record time. The log has only a zone abbreviation, which is
// ambiguous, so the caller passes the zone of the instance (log_timezone).
func (p *parser) time(loc *time.Location) (time.Time, error) {
	return time.ParseInLocation("2006-01-02 15:04:05 MST", string(p.fields[colTime]), loc)
}
