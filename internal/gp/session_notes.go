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
	"sync"
	"time"

	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/storage"
)

// noteTTL keeps the note of a closed session until its queries are archived.
const noteTTL = 5 * time.Minute

// sessionNote is what the query events do not say about a session, taken from
// pg_stat_activity.
type sessionNote struct {
	application *string
	listedAt    time.Time

	// waitFrom is the start of a queue wait that no query has taken yet, and
	// waitUntil the first listing without the wait. claimed is the start of the
	// last wait that a query took.
	waitFrom, waitUntil, claimed time.Time
}

type sessionNotes struct {
	mx        sync.Mutex
	bySession map[int]*sessionNote
}

// NoteSessions remembers the application name and the queue waits of the listed
// sessions. It is called more often than RefreshSessionList, so that short
// sessions and short waits are seen too.
func (s *SessionsStorage) NoteSessions(list []*GpStatActivity) {
	if len(list) == 0 {
		return
	}
	s.notes.mx.Lock()
	defer s.notes.mx.Unlock()
	listedAt := list[0].ListedAt
	for _, row := range list {
		if row.SessID <= 0 {
			continue
		}
		note := s.notes.bySession[row.SessID]
		if note == nil {
			note = &sessionNote{}
			s.notes.bySession[row.SessID] = note
		}
		note.application = row.ApplicationName
		note.listedAt = listedAt
		switch {
		case row.QueuedSeconds != nil && row.QueryStart != nil:
			if row.QueryStart.After(note.claimed) {
				note.waitFrom, note.waitUntil = *row.QueryStart, time.Time{}
			}
		case !note.waitFrom.IsZero() && note.waitUntil.IsZero():
			note.waitUntil = listedAt
		}
	}
	for id, note := range s.notes.bySession {
		if listedAt.Sub(note.listedAt) > noteTTL {
			delete(s.notes.bySession, id)
		}
	}
}

// ApplicationName returns the application of a session, or nil if not known.
func (s *SessionsStorage) ApplicationName(sessID int) *string {
	s.notes.mx.Lock()
	defer s.notes.mx.Unlock()
	if note := s.notes.bySession[sessID]; note != nil {
		return note.application
	}
	return nil
}

// noteQuery copies the notes of the session to a query that starts or ends. The
// first statement after a queue wait takes the wait.
func (s *SessionsStorage) noteQuery(qKey *pbc.QueryKey, status int32, hasCaller, statement bool) {
	if s.rqStorage == nil {
		return
	}
	rQ, ok := s.rqStorage.GetQuery(storage.QueryKey{Ssid: qKey.Ssid, Ccnt: qKey.Ccnt})
	if !ok {
		return
	}
	var application *string
	var queued time.Duration
	s.notes.mx.Lock()
	if note := s.notes.bySession[int(qKey.Ssid)]; note != nil {
		application = note.application
		running := storage.CheckQueryStarted(status) || storage.CheckQueryEnded(status)
		if statement && running && !note.waitFrom.IsZero() {
			until := time.Now()
			if !note.waitUntil.IsZero() {
				until = note.waitUntil
			}
			queued = max(0, until.Sub(note.waitFrom))
			note.claimed = note.waitFrom
			note.waitFrom, note.waitUntil = time.Time{}, time.Time{}
		}
	}
	s.notes.mx.Unlock()

	rQ.QueryLock.Lock()
	defer rQ.QueryLock.Unlock()
	rQ.HasCaller = rQ.HasCaller || hasCaller
	rQ.Queued += queued
	if application != nil {
		rQ.ApplicationName = application
	}
}
