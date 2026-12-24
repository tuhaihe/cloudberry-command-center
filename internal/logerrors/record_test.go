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

package logerrors

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// line builds a record the way the server writes it.
func line(when time.Time, session, severity, state, message string) string {
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	return fmt.Sprintf(`%s,"alice","sales",p6983,th-554202944,"10.0.0.4","46148",%s,0,%s,seg0,slice1,,,sx1,%s,%s,%s,"some detail",,,,,"select 1/a -- ""x""`+"\n"+`from t",0,,"int.c",849,"Stack trace:`+"\n"+`1    0xbf44 postgres"`+"\n",
		when.Format("2006-01-02 15:04:05.000000 MST"), when.Format("2006-01-02 15:04:05 MST"),
		session, quote(severity), quote(state), quote(message))
}

var testTime = time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

// parse feeds the log in chunks and returns "severity state message" of every
// record.
func parse(p *parser, log string, chunk int) []string {
	var got []string
	for len(log) > 0 {
		n := min(chunk, len(log))
		p.feed([]byte(log[:n]), func(p *parser) {
			got = append(got, p.text(colSeverity)+" "+p.text(colSQLState)+" "+p.text(colMessage))
		})
		log = log[n:]
	}
	return got
}

func newParser() *parser {
	p := &parser{minRank: severityRank("WARNING")}
	p.reset(0, true)
	return p
}

func TestParserIsIndependentOfChunks(t *testing.T) {
	log := line(testTime, "con16,cmd2", "LOG", "00000", "statement: select 1") +
		line(testTime, "con16,cmd2", "ERROR", "22012", "division by zero") +
		line(testTime, "con16,cmd3", "ERROR", "42601", "syntax error at \"x\",\n2026-01-01 not a record") +
		line(testTime, ",", "FATAL", "28P01", "password authentication failed") +
		line(testTime, "con16,cmd4", "NOTICE", "00000", "hello")
	want := []string{
		"ERROR 22012 division by zero",
		"ERROR 42601 syntax error at \"x\",\n2026-01-01 not a record",
		"FATAL 28P01 password authentication failed",
	}
	for _, chunk := range []int{1, 2, 7, 100, len(log)} {
		p := newParser()
		assert.Equal(t, want, parse(p, log, chunk), "chunk %d", chunk)
		assert.Zero(t, p.malformed)
		assert.Equal(t, int64(len(log)), p.recordStart)
	}
}

func TestParserFields(t *testing.T) {
	zone, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)
	when := time.Date(2026, 12, 24, 2, 0, 0, 5000, zone)
	calls := 0
	newParser().feed([]byte(line(when, "con16,cmd2", "ERROR", "22012", "x")), func(p *parser) {
		calls++
		assert.EqualValues(t, 16, p.number(colSession, "con"))
		assert.EqualValues(t, 2, p.number(colCommand, "cmd"))
		assert.EqualValues(t, 1, p.number(colSlice, "slice"))
		assert.EqualValues(t, 6983, p.number(colPID, "p"))
		assert.Equal(t, "alice", p.text(colUser))
		assert.Equal(t, "10.0.0.4", p.text(colRemote))
		assert.Equal(t, "some detail", p.text(colDetail))
		assert.Equal(t, "select 1/a -- \"x\"\nfrom t", p.text(colStatement))
		got, err := p.time(zone)
		require.NoError(t, err)
		assert.True(t, when.Equal(got), got)
	})
	assert.Equal(t, 1, calls)
}

func TestParserKeepsPartialRecordForLater(t *testing.T) {
	first := line(testTime, "con1,cmd1", "ERROR", "22012", "one")
	second := line(testTime, "con1,cmd2", "ERROR", "22012", "two")
	p := newParser()
	assert.Len(t, parse(p, first+second[:len(second)-5], 1000), 1)
	assert.Equal(t, int64(len(first)), p.recordStart, "reading must go on at the start of the unfinished record")
	assert.Equal(t, []string{"ERROR 22012 two"}, parse(p, second[len(second)-5:], 1000))
}

func TestParserBoundsLargeRecords(t *testing.T) {
	huge := strings.Repeat("é\n\"", 1<<20)
	log := line(testTime, "con1,cmd1", "LOG", "00000", huge) + line(testTime, "con1,cmd1", "ERROR", "22012", huge)
	p := newParser()
	got := parse(p, log, readChunk)
	require.Len(t, got, 1)
	assert.Less(t, len(got[0]), maxFieldBytes+50)
	assert.True(t, strings.HasSuffix(got[0], "…"))
	for _, field := range p.fields {
		assert.LessOrEqual(t, cap(field), 4*maxFieldBytes)
	}
}

func TestParserFindsNextRecordAfterDamage(t *testing.T) {
	good := line(testTime, "con1,cmd1", "ERROR", "22012", "good")
	lost := line(testTime, "con1,cmd1", "ERROR", "22012", "lost")
	for name, damage := range map[string]string{
		"garbage line":        "could not write: \"No space\n\n",
		"cut in quoted field": lost[:strings.Index(lost, "lost")+2] + "\n" + lost,
		"missing columns":     "2026-12-24 10:00:00.000000 UTC,\"alice\"\n",
		"extra columns":       strings.TrimSuffix(good, "\n") + ",x\n",
	} {
		t.Run(name, func(t *testing.T) {
			p := newParser()
			got := parse(p, good+damage+good+good, 64)
			assert.Equal(t, []string{"ERROR 22012 good", "ERROR 22012 good", "ERROR 22012 good"}, got)
			assert.EqualValues(t, 1, p.malformed)
		})
	}
}

func TestParserStartsInTheMiddle(t *testing.T) {
	record := line(testTime, "con1,cmd1", "ERROR", "22012", "x")
	p := newParser()
	p.reset(40, false)
	assert.Len(t, parse(p, record[40:]+record, 64), 1)
	assert.Zero(t, p.malformed, "a planned skip is not damage")
}

func BenchmarkParser(b *testing.B) {
	log := []byte(strings.Repeat(line(testTime, "con16,cmd2", "LOG", "00000", "statement: "+strings.Repeat("select a from t;", 20)), 500))
	p := newParser()
	b.SetBytes(int64(len(log)))
	b.ReportAllocs()
	for b.Loop() {
		p.feed(log, func(*parser) {})
	}
}
