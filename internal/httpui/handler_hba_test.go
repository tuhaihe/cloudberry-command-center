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

package httpui

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/apache/cloudberry-command-center/internal/hba"
)

func TestHBAErrorStatus(t *testing.T) {
	server := &Server{logger: zap.NewNop().Sugar()}
	for err, want := range map[error]int{
		hba.ErrDisabled:                         http.StatusForbidden,
		fmt.Errorf("save: %w", hba.ErrConflict): http.StatusConflict,
		hba.ErrNoVersion:                        http.StatusNotFound,
		hba.InvalidError("line 1"):              http.StatusBadRequest,
		hba.RestoredError("restored"):           http.StatusUnprocessableEntity,
		errors.New("connection refused"):        http.StatusInternalServerError,
	} {
		recorder := httptest.NewRecorder()
		server.writeHBAError(recorder, err)
		assert.Equal(t, want, recorder.Code, err)
	}
}

func TestSaveHBAIsOffByDefault(t *testing.T) {
	server := &Server{logger: zap.NewNop().Sugar()}
	server.SetHBAService(hba.NewService(config.HBAEditorConfig{}, config.PGConfig{}, server.logger))
	for path, handler := range map[string]http.HandlerFunc{"save": server.handleSaveHBA, "preview": server.handlePreviewHBA} {
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"hash":"x","content":""}`))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		handler(recorder, request)
		assert.Equal(t, http.StatusForbidden, recorder.Code, path)
	}
}
