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

package recovery

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apache/cloudberry-command-center/internal/operations"
)

var (
	copyLine    = regexp.MustCompile(copyProgress)
	copyPercent = regexp.MustCompile(`\((\d+)%\)`)
	// The file that is copied now is cut and padded.
	copiedFile = regexp.MustCompile(`(, \d+/\d+ tablespaces?)? *\(\S+ *\)$`)
)

func readParams(op operations.Operation) (params, error) {
	var p params
	err := json.Unmarshal(op.Params, &p)
	return p, err
}

// look reads the cluster for a hook.
func (s *Service) look(ctx context.Context, probe bool) (layout, map[int]Stream, error) {
	db, err := s.connect(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	if probe {
		db.Probe(ctx)
	}
	segments, err := db.Segments(ctx)
	if err != nil {
		return nil, nil, err
	}
	streams, err := db.Streams(ctx)
	return segments, streams, err
}

func (s *Service) recoverProgress(ctx context.Context, op operations.Operation, lines []string) []operations.Item {
	p, err := readParams(op)
	if err != nil {
		return nil
	}
	l, streams, err := s.look(ctx, false)
	if err != nil {
		return nil
	}
	copies := map[int]string{}
	for _, line := range lines {
		if match := copyLine.FindStringSubmatch(line); match != nil {
			dbid, _ := strconv.Atoi(match[1])
			copies[dbid] = strings.TrimSpace(line[len(match[0]):])
		}
	}
	items := make([]operations.Item, 0, len(p.Segments))
	for _, seg := range p.Segments {
		items = append(items, mirrorItem(seg, l, streams, copies[seg.DBID]))
	}
	return items
}

func itemName(seg Segment) string { return fmt.Sprintf("Segment %d on %s", seg.Content, seg.Host) }

func mirrorItem(seg Segment, l layout, streams map[int]Stream, copied string) operations.Item {
	item := operations.Item{Name: itemName(seg), State: "Waiting"}
	mirror := l.find(seg.Content, "m")
	switch {
	case mirror != nil && !mirror.down() && mirror.Mode == "s":
		full := 100.0
		item.State, item.Percent = "In sync", &full
	case mirror != nil && !mirror.down():
		item.State = "Catching up"
		if lag := streams[seg.Content].LagBytes; lag != nil {
			item.Detail = bytesText(max(0, *lag)) + " to go"
		}
	case copied != "":
		item.State, item.Detail = "Copying", strings.TrimSpace(copiedFile.ReplaceAllString(copied, ""))
		if match := copyPercent.FindStringSubmatch(copied); match != nil {
			percent, _ := strconv.ParseFloat(match[1], 64)
			item.Percent = &percent
		} else if strings.HasPrefix(copied, "pg_basebackup: ") {
			item.State = "Finishing"
		}
	}
	return item
}

// wait looks at the cluster until done says that it is stable.
func (s *Service) wait(ctx context.Context, done func(layout, map[int]Stream) bool) (layout, map[int]Stream, error) {
	for deadline := time.Now().Add(s.settle); ; {
		l, streams, err := s.look(ctx, true)
		if err != nil || done(l, streams) || time.Now().After(deadline) {
			return l, streams, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(s.interval):
		}
	}
}

func (s *Service) checkRecover(ctx context.Context, op operations.Operation) (operations.Result, error) {
	p, err := readParams(op)
	if err != nil {
		return operations.Result{}, err
	}
	var down, behind []string
	l, _, err := s.wait(ctx, func(l layout, _ map[int]Stream) bool {
		down, behind = nil, nil
		for _, seg := range p.Segments {
			// A move changes the host and the port, but not the content.
			switch mirror := l.find(seg.Content, "m"); {
			case mirror == nil || mirror.down() || mirror.Host != seg.Host:
				down = append(down, itemName(seg))
			case mirror.Mode != "s":
				behind = append(behind, itemName(seg))
			}
		}
		return len(down)+len(behind) == 0 || (len(down) > 0 && op.State != operations.StateSucceeded)
	})
	if err != nil {
		return operations.Result{}, err
	}
	result := operations.Result{OK: len(down) == 0}
	if len(down) > 0 {
		result.Message = count(len(down), "segment is", "segments are") + " still down: " + strings.Join(down, ", ") + "."
		switch {
		case op.State == operations.StateCanceled:
			result.NextSteps = append(result.NextSteps, "Start a full recovery when you are ready. A stopped recovery leaves incomplete data directories, so an incremental one cannot go on.")
		case p.Mode != ModeFull:
			result.NextSteps = append(result.NextSteps, "Read the output below to see why.",
				"Try a full recovery. An incremental one is not possible when the changes are gone from the peer.")
		default:
			result.NextSteps = append(result.NextSteps, "Read the output below to see why.",
				"Repair the cause and start a full recovery again, or recover to another host.")
		}
	} else {
		result.Message = "All recovered segments are up."
	}
	if len(behind) > 0 {
		result.Message += " " + count(len(behind), "segment is", "segments are") + " still catching up: " + strings.Join(behind, ", ") + "."
		result.NextSteps = append(result.NextSteps, "Watch the Replication tab until all mirrors are in sync.")
	}
	if len(down) == 0 && slices.ContainsFunc(l, func(s Segment) bool { return isSegment(s) && s.Role == "p" && s.Preferred == "m" }) {
		result.NextSteps = append(result.NextSteps, "Some segments have switched roles. Rebalance the cluster at a quiet time.")
	}
	return result, nil
}

func (s *Service) rebalanceProgress(ctx context.Context, op operations.Operation, _ []string) []operations.Item {
	p, err := readParams(op)
	if err != nil {
		return nil
	}
	l, streams, err := s.look(ctx, false)
	if err != nil {
		return nil // expected for some seconds, while the roles switch
	}
	items := make([]operations.Item, 0, len(p.Segments))
	for _, seg := range p.Segments {
		if primary := l.find(seg.Content, "p"); primary == nil || primary.Preferred != "p" {
			items = append(items, operations.Item{Name: itemName(seg), State: "Waiting", Detail: "Still the primary"})
			continue
		}
		item := mirrorItem(seg, l, streams, "")
		if item.State == "Waiting" {
			item.State = "Down"
			item.Detail = "The preferred primary has taken over"
		}
		items = append(items, item)
	}
	return items
}

func (s *Service) checkRebalance(ctx context.Context, op operations.Operation) (operations.Result, error) {
	var switched, down, behind int
	_, _, err := s.wait(ctx, func(l layout, _ map[int]Stream) bool {
		switched, down, behind = 0, 0, 0
		for _, seg := range l {
			switch {
			case !isSegment(seg):
			case seg.down():
				down++
			case seg.Role == "p" && seg.Preferred == "m":
				switched++
			case seg.Role == "m" && seg.Mode != "s":
				behind++
			}
		}
		return switched+down+behind == 0
	})
	if err != nil {
		return operations.Result{}, err
	}
	result := operations.Result{OK: switched+down == 0, Message: "Every segment has its preferred role."}
	if down > 0 {
		result.Message = count(down, "segment is down.", "segments are down.")
		result.NextSteps = append(result.NextSteps, "Recover the failed segments. Queries still work with the other copies.")
	} else if switched > 0 {
		result.Message = count(switched, "segment still has", "segments still have") + " a switched role."
		result.NextSteps = append(result.NextSteps, "Read the output below to see why, and start the rebalance again.")
	}
	if behind > 0 {
		result.Message += " " + count(behind, "mirror is", "mirrors are") + " still catching up."
		result.NextSteps = append(result.NextSteps, "Watch the Replication tab until all mirrors are in sync.")
	}
	return result, nil
}

func (s *Service) checkStandby(ctx context.Context, op operations.Operation) (operations.Result, error) {
	p, err := readParams(op)
	if err != nil {
		return operations.Result{}, err
	}
	var standby *Segment
	var stream Stream
	_, _, err = s.wait(ctx, func(l layout, streams map[int]Stream) bool {
		standby, stream = l.find(-1, "m"), streams[-1]
		return standby == nil || stream.running() || op.State != operations.StateSucceeded
	})
	switch {
	case err != nil:
		return operations.Result{}, err
	case standby == nil:
		return operations.Result{
			Message:   "The cluster has no standby coordinator now.",
			NextSteps: []string{"Read the output below to see why.", "Repair the cause and create the standby again."},
		}, nil
	case standby.Host != p.Host || standby.Port != p.Port:
		return operations.Result{
			Message:   fmt.Sprintf("The standby coordinator is still the one on %s.", standby.name()),
			NextSteps: []string{"Read the output below to see why.", "Repair the cause and try again."},
		}, nil
	case !stream.running():
		return operations.Result{
			Message:   fmt.Sprintf("The standby coordinator on %s does not receive changes.", standby.Host),
			NextSteps: []string{"Look at the log of the server on that host.", "Create the standby again if it does not start."},
		}, nil
	}
	return operations.Result{OK: true, Message: fmt.Sprintf("The standby coordinator on %s receives all changes.", standby.Host)}, nil
}
