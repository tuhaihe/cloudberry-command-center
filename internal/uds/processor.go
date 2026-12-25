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

package uds

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	pb "github.com/apache/cloudberry-command-center/api/proto/agent_segment"
	"go.uber.org/zap"
)

// Messages of pg_query_state set the high bit of the length word. A 2-byte
// message type and 2 reserved bytes follow before the payload.
const (
	extendedHeaderFlag = 0x80000000
	extendedHeaderSize = 8

	messageNodeSampleBatch = 1
	messageQueryPlanDoc    = 2
)

func (p *Processor) Process(ctx context.Context, conn connection) error {
	defer func() {
		_ = conn.Close()
	}()

	if err := conn.SetReadDeadline(p.clock().Add(time.Second * 60)); err != nil {
		return fmt.Errorf("error setting connection read deadline: %w", err)
	}

	var buffer []byte
	var msgSize int
	headerSize := 4
	extended := false

	firstRead := true
	totalBytes := 0
	for {
		select {
		case <-ctx.Done():
			return fmt.Errorf("error handling connection: %w", ctx.Err())
		default:
			tmpBuffer := make([]byte, p.bufferSize)
			bytesRead, err := conn.Read(tmpBuffer)

			if errors.Is(err, io.EOF) {
				// cannot continue if got an EOF
				if bytesRead > 0 || totalBytes > 0 {
					return fmt.Errorf("unexpected EOF: read %d bytes and got EOF", bytesRead+totalBytes)
				}

				return nil
			}

			if err != nil {
				return fmt.Errorf("error reading from connection: %w", err)
			}

			if firstRead {
				if bytesRead <= 4 {
					return fmt.Errorf("got empty message of len %d", bytesRead)
				}
				buffer = tmpBuffer[:bytesRead]
				header := binary.LittleEndian.Uint32(buffer)
				if extended = header&extendedHeaderFlag != 0; extended {
					headerSize = extendedHeaderSize
				}
				msgSize = int(header &^ extendedHeaderFlag)
			} else {
				buffer = append(buffer, tmpBuffer[:bytesRead]...)
			}

			totalBytes += bytesRead
			if msgSize+headerSize > totalBytes {
				// continue reading
				firstRead = false
				continue
			}

			if msgSize+headerSize < totalBytes {
				return fmt.Errorf("got incomplete message expected size %d got %d", msgSize+8, totalBytes)
			}

			msgB := buffer[headerSize : headerSize+msgSize]
			if extended {
				return p.processExtended(binary.LittleEndian.Uint16(buffer[4:]), msgB)
			}
			req := &pb.SetQueryReq{}

			if err = proto.Unmarshal(msgB, req); err != nil {
				p.log.Warn(
					"error unmarshaling message",
					zap.Error(err),
					zap.Binary("buffer", buffer),
					zap.Int("message_size", msgSize),
					zap.Binary("message_binary", msgB),
				)
				return fmt.Errorf("error unmarshalling message: %w", err)
			}

			if _, err = p.setQIServer.SetMetricQuery(ctx, req); err != nil {
				p.log.Warn("error processing message", zap.Error(err), p.messageLog(req))
				return fmt.Errorf("error processing message: %w", err)
			}

			return nil
		}
	}
}

func (p *Processor) processExtended(messageType uint16, payload []byte) error {
	// The extension sends more fields than Command Center uses.
	options := proto.UnmarshalOptions{DiscardUnknown: true}
	switch messageType {
	case messageNodeSampleBatch:
		batch := &pb.NodeSampleBatch{}
		if err := options.Unmarshal(payload, batch); err != nil {
			return fmt.Errorf("error unmarshalling plan node samples: %w", err)
		}
		p.nodeSamples.AddBatch(batch)
	case messageQueryPlanDoc:
		doc := &pb.QueryPlanDoc{}
		if err := options.Unmarshal(payload, doc); err != nil {
			return fmt.Errorf("error unmarshalling query plan: %w", err)
		}
		p.nodeSamples.SetPlan(doc)
	default:
		p.log.Debugf("ignoring collector message of unknown type %d", messageType)
	}
	return nil
}

func NewProcessor(log *zap.SugaredLogger, setQIServer setQIServer, nodeSamples nodeSampleStore, opts ...Option) *Processor {
	const defaultBufferSize = 4 * 1024

	p := &Processor{
		log:         log,
		bufferSize:  defaultBufferSize,
		setQIServer: setQIServer,
		nodeSamples: nodeSamples,
		clock:       time.Now,
	}

	for _, o := range opts {
		o(p)
	}

	return p
}

type Processor struct {
	log         *zap.SugaredLogger
	setQIServer setQIServer
	nodeSamples nodeSampleStore
	bufferSize  uint32
	clock       func() time.Time
}

type Option func(*Processor)

func WithBufferSize(size uint32) Option {
	return func(p *Processor) {
		p.bufferSize = size
	}
}

func WithClock(clock func() time.Time) Option {
	return func(p *Processor) {
		p.clock = clock
	}
}

func (p *Processor) messageLog(message proto.Message) zap.Field {
	asJSONString := "<error representing message as json string>"

	if asJSONBytes, err := protojson.Marshal(message); err == nil {
		asJSONString = string(asJSONBytes)
	}

	return zap.String("message", asJSONString)
}
