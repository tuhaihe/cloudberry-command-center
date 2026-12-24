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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v4"
	"go.uber.org/zap"

	authn "github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

const (
	// connectTimeout bounds opening the editor connection; the request
	// context may have no deadline of its own.
	connectTimeout = 10 * time.Second
	// maxHistorySQLBytes caps the statement text kept per history entry.
	maxHistorySQLBytes = 64 * 1024
)

var (
	ErrEditorForbidden = errors.New("SQL editor is not allowed for this role")
	ErrWriteForbidden  = errors.New("write access is not allowed for this role")
	ErrInvalidRequest  = errors.New("invalid SQL editor request")
	// ErrUnavailable wraps connection failures. Handlers return a generic
	// message for it so host, port and user names do not reach the client.
	ErrUnavailable = errors.New("database connection failed")
)

type Service struct {
	mu sync.Mutex
	// saveMu serialises history writes so a newer snapshot is never
	// overwritten by an older one that finishes renaming later.
	saveMu    sync.Mutex
	cfg       config.SQLEditorConfig
	pg        config.PGConfig
	logger    *zap.SugaredLogger
	histories map[string][]HistoryEntry
}

type historyState struct {
	Version int                       `json:"version"`
	Entries map[string][]HistoryEntry `json:"entries"`
}

func NewService(cfg config.SQLEditorConfig, pg config.PGConfig, logger *zap.SugaredLogger) *Service {
	if logger == nil {
		logger = zap.NewNop().Sugar()
	}
	s := &Service{
		cfg:       cfg,
		pg:        pg,
		logger:    logger,
		histories: make(map[string][]HistoryEntry),
	}
	if err := s.loadHistory(); err != nil {
		logger.Warnf("sql editor: could not load history file %s: %v", cfg.HistoryFile, err)
	}
	s.warnAboutConfig()
	return s
}

// warnAboutConfig logs settings that are allowed but probably not intended.
func (s *Service) warnAboutConfig() {
	if !s.cfg.Enabled {
		return
	}
	for _, role := range s.cfg.WriteRoles {
		if !s.CanUse(role) {
			s.logger.Warnf("sql editor: write_roles contains %q, which is not in allowed_roles; that role can never run writes", role)
		}
	}
	for _, role := range s.cfg.AllowedRoles {
		if role != "admin" {
			s.logger.Warnf("sql editor: allowed_roles contains %q; statements run as the configured coordinator account %q, not as the logged-in user", role, s.pg.User)
		}
	}
}

func (s *Service) Config() config.SQLEditorConfig {
	return s.cfg
}

func (s *Service) CanWrite(role string) bool {
	for _, allowed := range s.cfg.WriteRoles {
		if allowed == role {
			return true
		}
	}
	return false
}

func (s *Service) CanUse(role string) bool {
	for _, allowed := range s.cfg.AllowedRoles {
		if allowed == role {
			return true
		}
	}
	return false
}

func (s *Service) Databases(ctx context.Context) ([]string, error) {
	conn, err := s.connect(ctx, s.pg.DB)
	if err != nil {
		return nil, fmt.Errorf("connect to coordinator database: %w", err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(ctx, `SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY datname`)
	if err != nil {
		return nil, fmt.Errorf("query databases: %w", err)
	}
	defer rows.Close()
	databases := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan database: %w", err)
		}
		databases = append(databases, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read databases: %w", err)
	}
	return databases, nil
}

// connect opens an editor connection to database on the first reachable
// coordinator, with its own connect deadline. Failures wrap ErrUnavailable.
func (s *Service) connect(ctx context.Context, database string) (*pgx.Conn, error) {
	connectCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	conn, err := authn.ConnectCoordinator(connectCtx, s.pg, func(connConfig *pgx.ConnConfig) {
		connConfig.Database = database
		connConfig.RuntimeParams["application_name"] = config.OwnApplicationName + "-sql-editor"
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	return conn, nil
}

// databaseAllowed checks, on the editor connection itself, that it points at
// a normal user database (not a template).
func databaseAllowed(ctx context.Context, conn *pgx.Conn) (bool, error) {
	var allowed bool
	err := conn.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM pg_database
		WHERE datname = current_database() AND datallowconn AND NOT datistemplate
	)`).Scan(&allowed)
	if err != nil {
		return false, err
	}
	return allowed, nil
}

func normalizeExplain(explain string) (string, error) {
	switch explain {
	case "", "none":
		return "none", nil
	case "plan", "analyze":
		return explain, nil
	default:
		return "", fmt.Errorf("%w: explain must be none, plan or analyze", ErrInvalidRequest)
	}
}

func (s *Service) Execute(ctx context.Context, username, role string, request ExecuteRequest) (Result, error) {
	if !s.cfg.Enabled {
		return Result{}, fmt.Errorf("%w: SQL editor is disabled", ErrInvalidRequest)
	}
	if !s.CanUse(role) {
		return Result{}, ErrEditorForbidden
	}
	request.Database = strings.TrimSpace(request.Database)
	request.SQL = strings.TrimSpace(request.SQL)
	if request.Database == "" {
		return Result{}, fmt.Errorf("%w: database is required", ErrInvalidRequest)
	}
	if request.SQL == "" {
		return Result{}, fmt.Errorf("%w: sql is required", ErrInvalidRequest)
	}
	if len(request.SQL) > 512*1024 {
		return Result{}, fmt.Errorf("%w: sql exceeds 512 KiB", ErrInvalidRequest)
	}
	if HasMultipleStatements(request.SQL) {
		return Result{}, fmt.Errorf("%w: only one statement can run at a time", ErrInvalidRequest)
	}
	explain, err := normalizeExplain(request.Explain)
	if err != nil {
		return Result{}, err
	}
	request.Explain = explain
	if request.AllowWrite && !s.CanWrite(role) {
		return Result{}, ErrWriteForbidden
	}
	limit := s.cfg.MaxRows
	if request.Limit > 0 && request.Limit < limit {
		limit = request.Limit
	}
	result, execErr := s.execute(ctx, request, limit)
	s.addHistory(username, request, result, execErr)
	return result, execErr
}

func (s *Service) execute(ctx context.Context, request ExecuteRequest, limit int) (Result, error) {
	started := time.Now()
	conn, err := s.connect(ctx, request.Database)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	allowed, err := databaseAllowed(ctx, conn)
	if err != nil {
		return Result{}, fmt.Errorf("%w: check database: %w", ErrUnavailable, err)
	}
	if !allowed {
		return Result{}, fmt.Errorf("%w: database %q is not available", ErrInvalidRequest, request.Database)
	}

	query := request.SQL
	switch request.Explain {
	case "plan":
		query = "EXPLAIN (COSTS TRUE, FORMAT TEXT) " + query
	case "analyze":
		query = "EXPLAIN (ANALYZE, COSTS TRUE, VERBOSE, BUFFERS, FORMAT TEXT) " + query
	}

	txOptions := pgx.TxOptions{}
	if !request.AllowWrite {
		txOptions.AccessMode = pgx.ReadOnly
	}
	tx, err := conn.BeginTx(ctx, txOptions)
	if err != nil {
		return Result{}, fmt.Errorf("begin transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(context.Background())
		}
	}()

	if _, err = tx.Exec(ctx, "SELECT set_config('statement_timeout', $1, true)", fmt.Sprintf("%dms", s.cfg.StatementTimeout.Milliseconds())); err != nil {
		return Result{}, fmt.Errorf("set statement timeout: %w", err)
	}

	queryCtx, cancel := context.WithTimeout(ctx, s.cfg.StatementTimeout+5*time.Second)
	defer cancel()
	rows, err := tx.Query(queryCtx, query)
	if err != nil {
		return Result{}, fmt.Errorf("query failed: %w", err)
	}
	fieldDescriptions := rows.FieldDescriptions()
	columns := make([]string, len(fieldDescriptions))
	for i, field := range fieldDescriptions {
		columns[i] = string(field.Name)
	}
	values := make([][]any, 0)
	truncated := false
	for rows.Next() {
		if len(values) >= limit {
			truncated = true
			break
		}
		row, scanErr := rows.Values()
		if scanErr != nil {
			rows.Close()
			return Result{}, fmt.Errorf("read row: %w", scanErr)
		}
		for i, value := range row {
			row[i] = jsonValue(value)
		}
		values = append(values, row)
	}
	// pgx drains the remaining rows on Close. For a truncated read-only
	// result cancel first, so the server stops instead of streaming the rest;
	// the connection is closed afterwards anyway. Writes keep draining so the
	// transaction can still commit.
	stoppedEarly := truncated && !request.AllowWrite
	if stoppedEarly {
		cancel()
	}
	rows.Close()
	if err := rows.Err(); err != nil && !stoppedEarly {
		return Result{}, fmt.Errorf("read result: %w", err)
	}
	commandTag := rows.CommandTag().String()

	if request.AllowWrite {
		if err := tx.Commit(ctx); err != nil {
			return Result{}, fmt.Errorf("commit transaction: %w", err)
		}
		committed = true
	} else if stoppedEarly {
		// The cancelled connection cannot roll back; closing it ends the
		// read-only transaction.
		committed = true
	} else {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			return Result{}, fmt.Errorf("rollback read-only transaction: %w", err)
		}
		committed = true
	}
	return Result{
		Database:   request.Database,
		SQL:        request.SQL,
		Explain:    request.Explain,
		ReadOnly:   !request.AllowWrite,
		Columns:    columns,
		Rows:       values,
		RowCount:   len(values),
		Limit:      limit,
		Truncated:  truncated,
		CommandTag: commandTag,
		DurationMs: time.Since(started).Milliseconds(),
	}, nil
}

func jsonValue(value any) any {
	switch v := value.(type) {
	case nil, bool, string:
		return v
	case time.Time:
		return v.Format(time.RFC3339Nano)
	case []byte:
		return string(v)
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return v
	default:
		if stringer, ok := v.(fmt.Stringer); ok {
			return stringer.String()
		}
		return fmt.Sprint(v)
	}
}

func (s *Service) History(username string) []HistoryEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.histories[username]
	result := make([]HistoryEntry, 0, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		result = append(result, entries[i])
	}
	return result
}

func (s *Service) addHistory(username string, request ExecuteRequest, result Result, execErr error) {
	entry := HistoryEntry{
		ID:         fmt.Sprintf("sql-%d", time.Now().UnixNano()),
		Database:   request.Database,
		SQL:        truncateUTF8(request.SQL, maxHistorySQLBytes),
		Explain:    request.Explain,
		ReadOnly:   !request.AllowWrite,
		Success:    execErr == nil,
		RowCount:   result.RowCount,
		Truncated:  result.Truncated,
		DurationMs: result.DurationMs,
		ExecutedAt: time.Now(),
	}
	if execErr != nil {
		entry.Error = execErr.Error()
	}
	limit := s.cfg.HistoryLimit
	s.mu.Lock()
	s.histories[username] = append(s.histories[username], entry)
	if limit > 0 && len(s.histories[username]) > limit {
		s.histories[username] = s.histories[username][len(s.histories[username])-limit:]
	}
	s.mu.Unlock()
	if err := s.saveHistory(); err != nil {
		s.logger.Warnf("sql editor: could not save history: %v", err)
	}
}

func (s *Service) loadHistory() error {
	if s.cfg.HistoryFile == "" {
		return nil
	}
	data, err := os.ReadFile(s.cfg.HistoryFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var state historyState
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}
	if state.Entries != nil {
		s.histories = state.Entries
	}
	return nil
}

func (s *Service) saveHistory() error {
	if s.cfg.HistoryFile == "" {
		return nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	state := historyState{Version: 1, Entries: make(map[string][]HistoryEntry, len(s.histories))}
	for user, entries := range s.histories {
		state.Entries[user] = append([]HistoryEntry{}, entries...)
	}
	s.mu.Unlock()
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.cfg.HistoryFile)
	if err = os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".sql-history-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, s.cfg.HistoryFile)
}

// truncateUTF8 cuts s to at most maxBytes without splitting a character.
func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
