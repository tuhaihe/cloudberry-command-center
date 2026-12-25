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
	"context"
	"fmt"
	"time"

	"github.com/apache/cloudberry-command-center/internal/config"
	"github.com/jmoiron/sqlx"
	"go.uber.org/zap"
)

// PgExtension represents a single row from pg_extension
type PgExtension struct {
	ExtName        string `db:"extname"`
	ExtOwner       string `db:"extowner"`     // resolved to role name via JOIN
	ExtNamespace   string `db:"extnamespace"` // resolved to schema name via JOIN
	ExtRelocatable bool   `db:"extrelocatable"`
	ExtVersion     string `db:"extversion"`
	DefaultVersion string `db:"default_version"`
	Comment        string `db:"comment"`
}

// PgAvailableExtension is an extension that can be installed in a database.
type PgAvailableExtension struct {
	Name           string `db:"name" json:"name"`
	DefaultVersion string `db:"default_version" json:"defaultVersion"`
	Comment        string `db:"comment" json:"comment"`
}

// DatabaseExtensions holds extensions for a single database
type DatabaseExtensions struct {
	Extensions []PgExtension
	Error      string // non-empty if query failed for this DB
}

// AllDatabaseExtensions is the top-level cached result
type AllDatabaseExtensions map[string]DatabaseExtensions

const (
	// DatabaseListQ queries the list of databases that can carry user objects.
	// Cloudberry marks postgres as a template database, but it is still the
	// default working database, so include it explicitly while excluding the
	// template0/template1 maintenance databases.
	DatabaseListQ = "SELECT datname FROM pg_database WHERE datallowconn = true AND (datistemplate = false OR datname = 'postgres') ORDER BY datname"

	// ExtensionsQ queries extensions in a specific database with JOINs to resolve names
	ExtensionsQ = `
SELECT e.extname,
       r.rolname AS extowner,
       n.nspname AS extnamespace,
       e.extrelocatable,
       e.extversion,
       COALESCE(a.default_version, '') AS default_version,
       COALESCE(a.comment, '') AS comment
FROM pg_extension e
JOIN pg_roles r ON r.oid = e.extowner
JOIN pg_namespace n ON n.oid = e.extnamespace
LEFT JOIN pg_available_extensions a ON a.name = e.extname
ORDER BY e.extname`

	// AvailableExtensionsQ lists every extension available for installation,
	// including extensions that are not installed in any database.
	AvailableExtensionsQ = `
SELECT name,
       COALESCE(default_version, '') AS default_version,
       COALESCE(comment, '') AS comment
FROM pg_available_extensions
ORDER BY name`
)

// untrackedSessionQs keep the reads of a session out of the statistics counters
// and out of gp_relaccess_stats. The parameter of the extension exists only
// where its library is loaded.
var untrackedSessionQs = []string{
	"SET track_counts = off",
	"SELECT set_config(name, 'off', false) FROM pg_settings WHERE name = 'gp_relaccess_stats.enabled' AND setting = 'on'",
}

// connectToDatabase creates a temporary connection to a specific database.
// It tries every configured coordinator address in order so that a promoted
// standby is still reachable; the default connection does the same through
// GetAliveConnection.
func connectToDatabase(ctx context.Context, log *zap.SugaredLogger, pgconfig *config.PGConfig, dbName string) (*Connection, error) {
	// Create a copy of the config with the target database name
	dbConfig := *pgconfig
	dbConfig.DB = dbName

	if len(dbConfig.Addrs) == 0 {
		return nil, fmt.Errorf("failed to connect to database %s: no addresses configured", dbName)
	}

	var lastErr error
	for _, addr := range dbConfig.Addrs {
		conn, err := connectToDatabaseAt(ctx, log, dbConfig, addr)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, lastErr
}

func connectToDatabaseAt(ctx context.Context, log *zap.SugaredLogger, dbConfig config.PGConfig, addr string) (*Connection, error) {
	dbName := dbConfig.DB
	connString := config.ConnString(
		addr,
		dbConfig.DB,
		dbConfig.User,
		dbConfig.Password,
		dbConfig.SSLMode,
		dbConfig.SSLRootCert,
		dbConfig.StatementTimeout,
	)

	configKey, err := getConfigKey(connString, dbConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to register config for database %s: %w", dbName, err)
	}

	// Create a new database connection directly
	db, err := sqlx.ConnectContext(ctx, "pgx", configKey)
	if err != nil {
		return nil, fmt.Errorf("failed to connect to database %s: %w", dbName, err)
	}

	// Set connection limits
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	// Set the bypass option
	_, err = db.ExecContext(ctx, "set session gp_resource_group_bypass = on")
	if err != nil {
		// Close the connection before returning error
		_ = db.Close()
		return nil, fmt.Errorf("error setting up bypass option for database %s: %w", dbName, err)
	}

	// Command Center reads tables to count rows. That must not make a table
	// look used. A role without the right to change this is only less exact.
	for _, stmt := range untrackedSessionQs {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			log.Debugf("cannot hide own reads in database %s: %v", dbName, err)
		}
	}

	// Create and return a Connection wrapper
	return NewConnection(log, &dbConfig, db), nil
}

func getConfigKey(connString string, dbConfig config.PGConfig) (string, error) {
	dbMutex.Lock()
	defer dbMutex.Unlock()

	configKey, ok := configKeyMap[connString]
	if ok {
		return configKey, nil
	}

	configKey, err := config.RegisterConfigForConnString(connString, dbConfig)
	if err != nil {
		return "", err
	}
	configKeyMap[connString] = configKey
	return configKey, nil
}

// GetAllExtensions retrieves extension information from all user databases.
// A database that cannot be read is reported through its Error field; the
// other databases are still listed.
func GetAllExtensions(ctx context.Context, durability time.Duration) (AllDatabaseExtensions, error) {
	// Check cache first
	cachedItem, ok := GetCachedItem(ExtensionsConfig)
	if ok && checkCacheItem(cachedItem, durability) {
		return cachedItem.ItemValue.(AllDatabaseExtensions), nil
	}

	allExtensions := make(AllDatabaseExtensions)
	failures, err := forEachDatabase(ctx, func(ctx context.Context, dbName string, conn *Connection) error {
		extensions := make([]PgExtension, 0)
		if err := queryOnDB(ctx, conn, ExtensionsQ, &extensions); err != nil {
			return err
		}
		allExtensions[dbName] = DatabaseExtensions{Extensions: extensions}
		return nil
	}, skipFailedDatabases)
	if err != nil {
		return nil, fmt.Errorf("failed to query extensions: %w", err)
	}
	for _, failure := range failures {
		allExtensions[failure.Database] = DatabaseExtensions{
			Extensions: make([]PgExtension, 0),
			Error:      failure.Error,
		}
	}

	// Never cache a partial inventory as a successful result; otherwise a
	// transient per-database failure would look like "no extensions" until the
	// cache expires. A future request retries the failed databases.
	if len(failures) == 0 {
		SetCachedItem(ExtensionsConfig, &CacheItem{
			ItemValue:   allExtensions,
			Status:      CacheOk,
			RefreshDate: time.Now(),
		})
	}

	return allExtensions, nil
}

// ForgetExtensions drops the cached extension lists, so the next request reads
// them from the databases.
func ForgetExtensions() {
	DeleteCachedItem(ExtensionsConfig)
	DeleteCachedItem(AvailableExtensionsConfig)
}

// ExtensionsReadAt returns when the cached extension list was read, or the
// present time if there is none (a list with failed databases is not cached).
func ExtensionsReadAt() time.Time {
	if item, ok := GetCachedItem(ExtensionsConfig); ok && item != nil {
		return item.RefreshDate
	}
	return time.Now()
}

// GetDatabaseExtensions retrieves extension information for a specific database
func GetDatabaseExtensions(ctx context.Context, durability time.Duration, databaseName string) (DatabaseExtensions, error) {
	// Get all extensions first (this will use caching)
	allExtensions, err := GetAllExtensions(ctx, durability)
	if err != nil {
		return DatabaseExtensions{}, err
	}

	// Return the extensions for the specific database
	if dbExtensions, exists := allExtensions[databaseName]; exists {
		return dbExtensions, nil
	}

	// Return empty result if database not found
	return DatabaseExtensions{
		Extensions: make([]PgExtension, 0),
		Error:      fmt.Sprintf("database %s not found", databaseName),
	}, nil
}

// GetAvailableExtensions returns the cluster-wide extension catalog from
// pg_available_extensions. The result is cached for durability so callers on
// the hot request path do not query it repeatedly.
func GetAvailableExtensions(ctx context.Context, durability time.Duration) ([]PgAvailableExtension, error) {
	cachedItem, ok := GetCachedItem(AvailableExtensionsConfig)
	if ok && checkCacheItem(cachedItem, durability) {
		if extensions, ok := cachedItem.ItemValue.([]PgAvailableExtension); ok {
			return extensions, nil
		}
	}

	dbMutex.Lock()
	currentDB := db
	dbMutex.Unlock()
	if currentDB == nil {
		return nil, fmt.Errorf("internal - DB not initialized")
	}

	extensions := make([]PgAvailableExtension, 0)
	// Use the reconnect-aware path here. This is the coordinator/default DB;
	// after a database restart the direct Connection.db pointer can be closed.
	if err := currentDB.ExecQuery(ctx, AvailableExtensionsQ, &extensions); err != nil {
		return nil, err
	}

	SetCachedItem(AvailableExtensionsConfig, &CacheItem{
		ItemValue:   extensions,
		Status:      CacheOk,
		RefreshDate: time.Now(),
	})
	return extensions, nil
}
