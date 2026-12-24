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
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

// position is where reading goes on after a restart: always the start of a
// record.
type position struct {
	File    string
	Inode   uint64
	Offset  int64
	ModTime time.Time // when File was last seen; newer files are read after it
	Head    []byte    // the first bytes of File, which hold the time of its first record
}

const headSize = 64

type logFile struct {
	path    string
	inode   uint64
	size    int64
	modTime time.Time
}

func newLogFile(path string, info os.FileInfo) logFile {
	f := logFile{path: path, size: info.Size(), modTime: info.ModTime()}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		f.inode = stat.Ino
	}
	return f
}

// listLogs returns the CSV logs of the instance, oldest first.
func (in *instance) listLogs(active string) ([]logFile, error) {
	dir := in.logDir(active)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, accessError(err)
	}
	var files []logFile
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), in.logPrefix()) || !strings.HasSuffix(entry.Name(), ".csv") {
			continue
		}
		if info, err := entry.Info(); err == nil {
			files = append(files, newLogFile(filepath.Join(dir, entry.Name()), info))
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no CSV log %s*.csv in %s", in.logPrefix(), dir)
	}
	slices.SortFunc(files, func(a, b logFile) int {
		return cmp.Or(a.modTime.Compare(b.modTime), cmp.Compare(a.path, b.path))
	})
	return files, nil
}

// isCurrent tells if f is the file at Pos. The inode follows a renamed file, but
// a new file can get the inode of a removed one, and a truncated file can grow
// past the old position: then it starts with another record.
func (in *instance) isCurrent(f logFile) bool {
	if f.inode != in.Pos.Inode || f.size < in.parser.offset {
		return false
	}
	file, _, err := open(f.path)
	if err != nil {
		return true // reading it reports the error
	}
	defer func() { _ = file.Close() }()
	return bytes.Equal(readHead(file, len(in.Pos.Head)), in.Pos.Head)
}

func readHead(f *os.File, size int) []byte {
	head := make([]byte, size)
	n, _ := f.ReadAt(head, 0)
	return head[:n]
}

// pending returns the files that still have to be read, oldest first, and sets
// Pos to the first one. since limits how far back a new instance is read.
func (in *instance) pending(since time.Time) ([]logFile, error) {
	active := in.activeLog()
	if active != "" && active == in.Pos.File {
		// The usual case: no rotation, so the directory need not be listed.
		if info, err := os.Stat(active); err == nil {
			if f := newLogFile(active, info); in.isCurrent(f) {
				in.Pos.ModTime = f.modTime
				return []logFile{f}, nil
			}
		}
	}
	files, err := in.listLogs(active)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(files, in.isCurrent)
	if at >= 0 {
		in.Pos.File = files[at].path // another name when the file was renamed
		in.Pos.ModTime = files[at].modTime
		return files[at:], nil
	}
	// A new instance, or the file was removed, replaced or truncated.
	if in.Pos.File != "" {
		since = in.Pos.ModTime
	}
	at = slices.IndexFunc(files, func(f logFile) bool { return f.modTime.After(since) })
	if at < 0 {
		return nil, nil
	}
	in.moveTo(files[at], 0, true)
	return files[at:], nil
}

func (in *instance) moveTo(f logFile, offset int64, atRecordStart bool) {
	in.Pos = position{File: f.path, Inode: f.inode, Offset: offset, ModTime: f.modTime}
	in.parser.reset(offset, atRecordStart)
	in.opened = true
}

// skipBacklog drops the oldest unread bytes when more than maxBacklog wait, so
// that the agent catches up with what happens now.
func (in *instance) skipBacklog(files []logFile, maxBacklog int64) (rest []logFile, skipped int64) {
	backlog := -in.parser.offset
	for _, f := range files {
		backlog += f.size
	}
	if backlog <= maxBacklog {
		return files, 0
	}
	drop := backlog - maxBacklog/2 // leave room, or the next cycle skips again
	for skipped < drop {
		left := files[0].size - in.parser.offset
		if skipped+left > drop || len(files) == 1 {
			step := min(left, drop-skipped)
			in.moveTo(files[0], in.parser.offset+step, false)
			return files, skipped + step
		}
		skipped += left
		files = files[1:]
		in.moveTo(files[0], 0, true)
	}
	return files, skipped
}

// read reads up to limit bytes of the log and returns how many it read. Fewer
// than limit means that the end was reached.
func (in *instance) read(files []logFile, limit int64, buf []byte, emit func(*parser)) (int64, error) {
	defer func() {
		in.Bad += in.parser.malformed
		in.parser.malformed = 0
	}()
	var total int64
	for len(files) > 0 && total < limit {
		n, eof, err := in.readFile(limit-total, buf, emit)
		total += n
		if err != nil {
			return total, err
		}
		if !eof {
			break
		}
		if files = files[1:]; len(files) == 0 {
			break
		}
		// The server has moved on, so an unfinished record stays unfinished.
		if in.parser.recordStart != in.parser.offset {
			in.parser.fail()
		}
		in.moveTo(files[0], 0, true)
	}
	return total, nil
}

func (in *instance) readFile(limit int64, buf []byte, emit func(*parser)) (total int64, eof bool, err error) {
	f, _, err := open(in.Pos.File)
	if err != nil {
		return 0, false, accessError(err)
	}
	defer func() { _ = f.Close() }()
	if len(in.Pos.Head) < headSize {
		in.Pos.Head = readHead(f, headSize)
	}
	for total < limit {
		n, err := f.ReadAt(buf[:min(int64(len(buf)), limit-total)], in.parser.offset)
		in.parser.feed(buf[:n], emit)
		in.Pos.Offset = in.parser.recordStart
		total += int64(n)
		if errors.Is(err, io.EOF) {
			return total, true, nil
		}
		if err != nil {
			return total, false, err
		}
	}
	return total, false, nil
}
