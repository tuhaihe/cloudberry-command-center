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

package grpc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	pbm "github.com/apache/cloudberry-command-center/api/proto/agent_coordinator"
	pbc "github.com/apache/cloudberry-command-center/api/proto/common"
	"github.com/apache/cloudberry-command-center/internal/coordinator"
	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/storage"
	"go.uber.org/zap"
)

type ActionsServer struct {
	pbm.UnimplementedActionServiceServer
	ClusterID string
	Logger    *zap.SugaredLogger
	Timeout   time.Duration

	BackgroundStorage *coordinator.BackgroundStorage

	// SessionBackend reads what a session runs now, CancelBackend cancels
	// exactly that statement, and TerminateBackend terminates the session.
	// Nil means the functions in package gp; tests replace them.
	SessionBackend   func(ctx context.Context, ssid int, owner string) (gp.SessionBackend, error)
	CancelBackend    func(ctx context.Context, ssid int, backend gp.SessionBackend, message string) error
	TerminateBackend func(ctx context.Context, ssid int, message string) error

	// ResourceManager returns the cluster's gp_resource_manager mode. Nil
	// means gp.GetResourceManager; tests replace it.
	ResourceManager func(ctx context.Context) (string, error)
}

func (s *ActionsServer) sessionBackend(ctx context.Context, ssid int, owner string) (gp.SessionBackend, error) {
	if s.SessionBackend != nil {
		return s.SessionBackend(ctx, ssid, owner)
	}
	return gp.GetSessionBackend(ctx, ssid, owner)
}

func (s *ActionsServer) cancelBackend(ctx context.Context, ssid int, backend gp.SessionBackend, message string) error {
	if s.CancelBackend != nil {
		return s.CancelBackend(ctx, ssid, backend, message)
	}
	return gp.CancelQuery(ctx, ssid, backend, message)
}

func (s *ActionsServer) terminateBackend(ctx context.Context, ssid int, message string) error {
	if s.TerminateBackend != nil {
		return s.TerminateBackend(ctx, ssid, message)
	}
	return gp.TerminateSession(ctx, ssid, message)
}

// cancelRunningQuery cancels the query with the given key, and only that one.
//
// pg_cancel_backend works on a process, not on a query, and pg_stat_activity
// has no ccnt. So first read which statement the process runs, then check that
// the collector still reports the requested query as the current one, then
// signal only if the process still runs the statement read in the first step.
// The order matters: a statement that starts after the read has another
// query_start, so the database does not match it.
//
// With an owner, the database looks only at that user's sessions, in both steps.
func (s *ActionsServer) cancelRunningQuery(ctx context.Context, key storage.QueryKey, owner, message string) error {
	backend, err := s.sessionBackend(ctx, int(key.Ssid), owner)
	if err != nil {
		return err
	}
	if !s.BackgroundStorage.RQStorage.IsCurrentQuery(key) {
		return gp.ErrQueryChanged
	}
	return s.cancelBackend(ctx, int(key.Ssid), backend, message)
}

func (s *ActionsServer) resourceManager(ctx context.Context) (string, error) {
	if s.ResourceManager != nil {
		return s.ResourceManager(ctx)
	}
	return gp.GetResourceManager(ctx)
}

// terminateSessionForbiddenReason returns a non-empty message if the session must not be terminated.
func terminateSessionForbiddenReason(session *pbc.SessionState) string {
	if session == nil {
		return "session is nil"
	}
	if session.SessionKey == nil {
		return "session has no session key"
	}
	if session.SessionKey.SessId == 0 {
		return "terminating session with sess_id 0 is forbidden"
	}
	if session.SessionInfo != nil && strings.EqualFold(strings.TrimSpace(session.SessionInfo.User), "gpadmin") {
		return "terminating gpadmin sessions is forbidden"
	}
	return ""
}

func (s *ActionsServer) MoveQueryToResourceGroup(ctx context.Context, in *pbm.MoveQueryToResourceGroupRequest) (response *emptypb.Empty, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()

	s.Logger.Infof("got move query to resource group request %v", in)
	if in.GetQueryKey() == nil {
		return nil, fmt.Errorf("cannot move empty query")
	}
	if in.GetResourceGroupName() == "" {
		return nil, fmt.Errorf("cannot move query to empty resource group")
	}
	// Moving a query only works with resource groups. When the mode cannot
	// be read, let the move itself report the database error.
	if mode, rmErr := s.resourceManager(ctx); rmErr == nil && !gp.UsesResourceGroups(mode) {
		return nil, status.Errorf(codes.FailedPrecondition,
			"cannot move query to a resource group: cluster uses gp_resource_manager=%s", mode)
	}
	start := time.Now()
	err = gp.MoveQueryToResourceGroup(ctx, int(in.GetQueryKey().Ssid), in.GetResourceGroupName())
	if err != nil {
		s.Logger.Infof("fail to move query %v", err)
		return nil, fmt.Errorf("fail to move query to resource group")
	}
	s.Logger.Debugf("move query to resource group took %v\n", time.Since(start))
	return &emptypb.Empty{}, nil
}

func (s *ActionsServer) TerminateQuery(ctx context.Context, in *pbm.TerminateQueryRequest) (response *pbm.TerminateResponse, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()

	s.Logger.Infof("got terminate query request %v", in)
	if in.GetQueryKey() == nil {
		return nil, fmt.Errorf("cannot cancel empty query")
	}
	if s.BackgroundStorage == nil || s.BackgroundStorage.RQStorage == nil {
		return nil, fmt.Errorf("query storage is not initialized")
	}
	key := storage.QueryKey{Ssid: in.GetQueryKey().GetSsid(), Ccnt: in.GetQueryKey().GetCcnt()}
	start := time.Now()
	response = &pbm.TerminateResponse{
		StatusCode: pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_SUCCESS,
		StatusText: "",
	}
	err = s.cancelRunningQuery(ctx, key, in.GetOwner(), gp.SignalMessage(in.GetRequestedBy(), in.GetReason()))
	if err != nil {
		if errors.Is(err, gp.ErrQueryChanged) {
			return nil, status.Errorf(codes.FailedPrecondition,
				"query %d/%d has already ended or changed; nothing was cancelled", key.Ssid, key.Ccnt)
		}
		if errors.Is(err, gp.ErrSessionNotFound) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		s.Logger.Infof("fail to cancel query %v", err)
		response.StatusCode = pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR
		response.StatusText = "fail to cancel query"
		return response, nil
	}
	s.Logger.Debugf("terminate query took %v\n", time.Since(start))
	return response, nil
}

func (s *ActionsServer) TerminateSession(ctx context.Context, in *pbm.TerminateSessionRequest) (response *pbm.TerminateResponse, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()

	s.Logger.Infof("got terminate session request %v", in)
	if in.GetSessionKey() == nil {
		return nil, fmt.Errorf("cannot cancel empty session")
	}
	sessID := in.GetSessionKey().GetSessId()
	if sessID == 0 {
		return nil, fmt.Errorf("cannot terminate session with sess_id 0")
	}
	if s.BackgroundStorage != nil && s.BackgroundStorage.SessionStorage != nil {
		if info, ok := s.BackgroundStorage.SessionStorage.GetSession(gp.SessionKey{SessID: int(sessID)}); ok {
			info.SessionLock.RLock()
			user := ""
			if info.SessionData.GpStatInfo != nil {
				user = info.SessionData.GpStatInfo.Usename
			}
			info.SessionLock.RUnlock()
			if strings.EqualFold(strings.TrimSpace(user), "gpadmin") {
				return &pbm.TerminateResponse{
					StatusCode: pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR,
					StatusText: "terminating gpadmin session is forbidden",
				}, nil
			}
		}
	}
	start := time.Now()
	response = &pbm.TerminateResponse{
		StatusCode: pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_SUCCESS,
		StatusText: "",
	}
	err = s.terminateBackend(ctx, int(sessID), gp.SignalMessage(in.GetRequestedBy(), in.GetReason()))
	if err != nil {
		if errors.Is(err, gp.ErrSessionNotFound) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		s.Logger.Infof("fail to terminate session %v", err)
		response.StatusCode = pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR
		response.StatusText = "fail to terminate session"
		return response, nil
	}
	response.StatusCode = pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_SUCCESS
	s.Logger.Debugf("terminate session took %v\n", time.Since(start))
	return response, nil
}

// sessionMatchesTerminateSessionsRequest returns whether session satisfies all non-empty filters in in.
func sessionMatchesTerminateSessionsRequest(session *pbc.SessionState, in *pbm.TerminateSessionsRequest) bool {
	if session == nil || session.SessionInfo == nil {
		return false
	}
	if in.GetDatabase() != "" && session.SessionInfo.Database != in.GetDatabase() {
		return false
	}
	if in.GetUsername() != "" && session.SessionInfo.User != in.GetUsername() {
		return false
	}
	if in.GetQueryId() != 0 {
		if session.RunningQueryInfo == nil || session.RunningQueryInfo.QueryId != in.GetQueryId() {
			return false
		}
	}
	return true
}

func (s *ActionsServer) TerminateSessions(ctx context.Context, in *pbm.TerminateSessionsRequest) (response *pbm.TerminateResponses, err error) {
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()

	if in.GetDatabase() == "" && in.GetUsername() == "" && in.GetQueryId() == 0 {
		return nil, fmt.Errorf("should specify database, username or query id")
	}

	if s.BackgroundStorage == nil || s.BackgroundStorage.SessionStorage == nil {
		return nil, fmt.Errorf("session storage is not initialized")
	}

	s.Logger.Infof("got terminate many sessions request %v", in)
	start := time.Now()
	sResp, err := s.BackgroundStorage.SessionStorage.GetAllSessions(false, pbm.RunningQueryType_RQT_LAST)
	if err != nil {
		s.Logger.Infof("fail to list sessions %v", err)
		return nil, fmt.Errorf("fail to list sessions")
	}
	response = &pbm.TerminateResponses{}
	message := gp.SignalMessage(in.GetRequestedBy(), in.GetReason())
	for _, session := range sResp.SessionsState {
		if !sessionMatchesTerminateSessionsRequest(session, in) {
			continue
		}
		if reason := terminateSessionForbiddenReason(session); reason != "" {
			s.Logger.Infof("skip terminate session: %s", reason)
			response.TerminateResponse = append(response.TerminateResponse, &pbm.TerminateResponse{
				StatusCode: pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR,
				StatusText: reason,
			})
			continue
		}
		startS := time.Now()
		terminateResponse := pbm.TerminateResponse{
			StatusCode: pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_SUCCESS,
		}
		err = s.terminateBackend(ctx, int(session.SessionKey.SessId), message)
		if err != nil {
			s.Logger.Infof("fail to terminate session %v", err)
			terminateResponse.StatusCode = pbm.TerminateResponseStatusCode_TERMINATE_RESPONSE_STATUS_CODE_ERROR
			terminateResponse.StatusText = fmt.Sprintf("fail to terminate session %d: %v", session.SessionKey.SessId, err)
		} else {
			terminateResponse.StatusText = fmt.Sprintf("terminate session %d took %v", session.SessionKey.SessId, time.Since(startS))
		}
		response.TerminateResponse = append(response.TerminateResponse, &terminateResponse)
		s.Logger.Debugf("terminate session %d took %v\n", session.SessionKey.SessId, time.Since(startS))
	}

	if len(response.TerminateResponse) == 0 {
		return nil, status.Error(codes.NotFound, "no matching sessions found")
	}

	s.Logger.Debugf("terminate all sessions took %v\n", time.Since(start))
	return response, nil
}
