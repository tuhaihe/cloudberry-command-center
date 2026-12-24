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

package hba

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

const (
	maxVersions = 100
	indexFile   = "versions.json"
	// pendingFile exists from before the file is replaced until the server uses
	// the new one, so that an interrupted save can be undone.
	pendingFile = "pending.json"
	tempName    = ".pg_hba.conf.cc.tmp"
)

// Version is the file as it was before one save.
type Version struct {
	ID         string    `json:"id"`
	ReplacedAt time.Time `json:"replacedAt"`
	ReplacedBy string    `json:"replacedBy"`
}

type pendingSave struct {
	// Backup is the version to go back to.
	Backup string `json:"backup"`
	// Path and Hash are the file and its new content.
	Path string `json:"path"`
	Hash string `json:"hash"`
	// DataDir is the data directory of the coordinator.
	DataDir string `json:"dataDir"`
	User    string `json:"user"`
}

// history keeps the old versions as plain files, which are also usable when
// Command Center or the database is down.
type history struct{ dir string }

func contentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func (h history) list() ([]Version, error) {
	versions := []Version{}
	data, err := os.ReadFile(filepath.Join(h.dir, indexFile))
	if errors.Is(err, os.ErrNotExist) {
		return versions, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &versions); err != nil {
		return nil, fmt.Errorf("%s: %w", indexFile, err)
	}
	return versions, nil
}

func (h history) path(id string) string { return filepath.Join(h.dir, "pg_hba.conf."+id) }

func (h history) read(id string) (string, error) {
	versions, err := h.list()
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(versions, func(v Version) bool { return v.ID == id }) {
		return "", ErrNoVersion
	}
	data, err := os.ReadFile(h.path(id))
	return string(data), err
}

func (h history) add(content, user string, now time.Time) (Version, error) {
	versions, err := h.list()
	if err != nil {
		return Version{}, err
	}
	version := Version{ID: now.UTC().Format("20060102-150405.000"), ReplacedAt: now.UTC(), ReplacedBy: user}
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return Version{}, err
	}
	if err := writeFile(h.path(version.ID), []byte(content)); err != nil {
		return Version{}, err
	}
	versions = append(versions, version)
	expired := versions[:max(0, len(versions)-maxVersions)]
	if err := h.writeJSON(indexFile, versions[len(expired):]); err != nil {
		return Version{}, err
	}
	for _, old := range expired {
		_ = os.Remove(h.path(old.ID))
	}
	return version, nil
}

func (h history) pending() (*pendingSave, error) {
	data, err := os.ReadFile(filepath.Join(h.dir, pendingFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var pending pendingSave
	if err := json.Unmarshal(data, &pending); err != nil {
		return nil, fmt.Errorf("%s: %w", pendingFile, err)
	}
	return &pending, nil
}

func (h history) setPending(pending pendingSave) error { return h.writeJSON(pendingFile, pending) }

func (h history) clearPending() error {
	err := os.Remove(filepath.Join(h.dir, pendingFile))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (h history) writeJSON(name string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(h.dir, name), append(data, '\n'))
}

// writeFile writes a private file. After a crash there is the old file or the
// new one, never a part.
func writeFile(path string, data []byte) error {
	temp := path + ".tmp"
	if err := writeTemp(temp, data, 0o600); err != nil {
		return err
	}
	return renameSynced(temp, path)
}

func writeTemp(path string, data []byte, mode os.FileMode) (err error) {
	// A crash can have left one behind.
	if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	if _, err = file.Write(data); err != nil {
		return err
	}
	if err = file.Chmod(mode); err != nil {
		return err
	}
	return file.Sync()
}

func renameSynced(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		_ = os.Remove(from)
		return err
	}
	dir, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}

// replaceFile gives path a new content when it still has the content with hash
// expected. Owner and mode stay the same.
func replaceFile(path, expected, content string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	temp := filepath.Join(filepath.Dir(path), tempName)
	if err = writeTemp(temp, []byte(content), info.Mode().Perm()); err != nil {
		return err
	}
	if owner, ok := info.Sys().(*syscall.Stat_t); ok && (int(owner.Uid) != os.Geteuid() || int(owner.Gid) != os.Getegid()) {
		if err = os.Chown(temp, int(owner.Uid), int(owner.Gid)); err != nil {
			_ = os.Remove(temp)
			return fmt.Errorf("keep the owner of the file: %w", err)
		}
	}
	current, err := os.ReadFile(path)
	if err == nil && contentHash(string(current)) != expected {
		err = ErrConflict
	}
	if err != nil {
		_ = os.Remove(temp)
		return err
	}
	return renameSynced(temp, path)
}
