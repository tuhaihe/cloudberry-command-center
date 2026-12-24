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
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pmezard/go-difflib/difflib"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

var (
	// ErrDisabled is returned for every change while editing is off.
	ErrDisabled = errors.New("editing pg_hba.conf is off; set hba_editor.enabled in the config file to turn it on")
	// ErrConflict means that the file is not the one the caller read.
	ErrConflict = errors.New("pg_hba.conf was changed since you opened it; reload it and make your change again")
	// ErrNoVersion is returned for an unknown version.
	ErrNoVersion = errors.New("there is no such version")
)

// InvalidError says why a change is refused. Nothing was written.
type InvalidError string

func (e InvalidError) Error() string { return string(e) }

// RestoredError says why the old file was put back.
type RestoredError string

func (e RestoredError) Error() string { return string(e) }

// saveTimeout bounds the part of a save that must not stop half way.
const saveTimeout = time.Minute

// reloadTimeout is how long the server may take to use the new rules.
var reloadTimeout = 10 * time.Second

// Service shows and edits the file. Only one change runs at a time.
type Service struct {
	cfg     config.HBAEditorConfig
	log     *zap.SugaredLogger
	history history

	// The functions below talk to the outside; tests replace them.
	connect    func(ctx context.Context) (server, error)
	reloadTime func(ctx context.Context) (time.Time, error)
	readRemote func(ctx context.Context, host, path string) (string, error)
	matcher    func(dir string) matcher
	// signalReload reloads the server of a data directory without a connection.
	signalReload func(dataDir string) error
	now          func() time.Time

	mu sync.Mutex
}

// NewService creates a Service for the coordinator behind pg.
func NewService(cfg config.HBAEditorConfig, pg config.PGConfig, log *zap.SugaredLogger) *Service {
	return &Service{
		cfg: cfg, log: log, history: history{cfg.HistoryDir},
		connect:    func(ctx context.Context) (server, error) { return connectCoordinator(ctx, pg) },
		reloadTime: func(ctx context.Context) (time.Time, error) { return reloadTime(ctx, pg) },
		readRemote: readOverSSH, matcher: newMatcher, signalReload: signalReload, now: time.Now,
	}
}

// View is the file and what the server says about it.
type View struct {
	Path string `json:"path"`
	// Hash names this content in a later save.
	Hash string `json:"hash"`
	// Content has no passwords while editing is off.
	Content    string      `json:"content"`
	Rules      []Rule      `json:"rules"`
	Errors     []LineError `json:"errors"`
	ModifiedAt time.Time   `json:"modifiedAt"`
	LoadedAt   time.Time   `json:"loadedAt"`
	// NotLoaded is set when the file changed after the server read it.
	NotLoaded bool `json:"notLoaded"`
	Editable  bool `json:"editable"`
	// Interrupted is set while a save waits to be undone after a crash.
	Interrupted bool `json:"interrupted"`
}

// Get reads the file from the server.
func (s *Service) Get(ctx context.Context) (View, error) {
	srv, err := s.connect(ctx)
	if err != nil {
		return View{}, err
	}
	defer srv.Close()
	state, err := srv.State(ctx)
	if err != nil {
		return View{}, err
	}
	view := View{
		Path: state.Path, Hash: contentHash(state.Content), Content: state.Content, Rules: publicRules(parse(state.Content)),
		ModifiedAt: state.Modified, LoadedAt: state.Loaded, NotLoaded: state.Modified.After(state.Loaded), Editable: s.cfg.Enabled,
	}
	if !s.cfg.Enabled {
		view.Content = hideSecrets(view.Content)
	} else {
		pending, pendingErr := s.history.pending()
		view.Interrupted = pendingErr != nil || pending != nil
	}
	view.Errors, err = srv.Errors(ctx)
	return view, err
}

func publicRules(rules []Rule) []Rule {
	for i := range rules {
		for j, option := range rules[i].Options {
			if name, _, _ := strings.Cut(option, "="); name == "ldapbindpasswd" || name == "radiussecrets" {
				rules[i].Options[j] = name + "=***"
			}
		}
	}
	return rules
}

// Match is the rule for one connection.
type Match struct {
	// Rule is nil when no rule matches; the server then refuses the connection.
	Rule      *Rule `json:"rule"`
	KnownUser bool  `json:"knownUser"`
}

// Match finds the rule for client in content, or in the current file when
// content is nil.
func (s *Service) Match(ctx context.Context, client Client, content *string) (Match, error) {
	if content != nil && !s.cfg.Enabled {
		return Match{}, ErrDisabled
	}
	srv, err := s.connect(ctx)
	if err != nil {
		return Match{}, err
	}
	defer srv.Close()
	state, err := srv.State(ctx)
	if err != nil {
		return Match{}, err
	}
	if content == nil {
		content = &state.Content
	}
	if client.roles, err = srv.Roles(ctx, client.User); err != nil {
		return Match{}, err
	}
	rule := s.matcher(filepath.Dir(state.Path)).match(ctx, publicRules(parse(*content)), client)
	return Match{Rule: rule, KnownUser: client.roles != nil}, nil
}

// Check says what a save of a content would do.
type Check struct {
	Diff   string      `json:"diff"`
	Errors []LineError `json:"errors"`
	// Blocked lists who would lose access. Such a file cannot be saved.
	Blocked []string `json:"blocked"`
	// Warnings are about the rules of the new file that let many in.
	Warnings []LineError `json:"warnings"`
}

func (c Check) refusal() error {
	switch {
	case c.Diff == "":
		return InvalidError("nothing was changed")
	case len(c.Errors) > 0:
		return InvalidError(fmt.Sprintf("line %d: %s", c.Errors[0].Line, c.Errors[0].Text))
	case len(c.Blocked) > 0:
		return InvalidError(c.Blocked[0])
	}
	return nil
}

// Preview checks content without writing it. user is the caller.
func (s *Service) Preview(ctx context.Context, content, hash, user string) (Check, error) {
	if !s.cfg.Enabled {
		return Check{}, ErrDisabled
	}
	srv, err := s.connect(ctx)
	if err != nil {
		return Check{}, err
	}
	defer srv.Close()
	state, err := srv.State(ctx)
	if err != nil {
		return Check{}, err
	}
	if contentHash(state.Content) != hash {
		return Check{}, ErrConflict
	}
	return s.check(ctx, srv, state, content, user)
}

func (s *Service) check(ctx context.Context, srv server, state serverState, content, user string) (Check, error) {
	check := Check{Diff: diff(state.Content, content, "current", "new"), Errors: []LineError{}, Blocked: []string{}, Warnings: []LineError{}}
	if len(content) > maxFileBytes {
		return check, InvalidError(fmt.Sprintf("the file must not be larger than %d KiB", maxFileBytes>>10))
	}
	if strings.ContainsRune(content, 0) {
		return check, InvalidError("the file must not contain a null character")
	}
	rules := parse(content)
	for _, rule := range rules {
		if rule.Error != "" {
			check.Errors = append(check.Errors, LineError{rule.Line, rule.Error})
		}
		if rule.Warning != "" {
			check.Warnings = append(check.Warnings, LineError{rule.Line, rule.Warning})
		}
	}
	if len(check.Errors) > 0 {
		return check, nil
	}
	return check, s.checkAccess(ctx, srv, state, rules, user, &check)
}

// checkAccess adds the connections to Blocked that must keep working, but would
// not with rules.
func (s *Service) checkAccess(ctx context.Context, srv server, state serverState, rules []Rule, user string, check *Check) error {
	type connection struct {
		name string
		Client
		// sameLogin: a different method is no replacement, because the client
		// has no password to send.
		sameLogin bool
		// required: it must work even if the file on disk does not allow it now.
		required bool
	}
	connections := []connection{{"Command Center", state.Self, false, true}}
	if user != "" {
		own := state.Self
		own.User = user
		connections = append(connections, connection{"you (sign-in to Command Center)", own, false, false})
	}
	for _, database := range []string{"postgres", "template1"} {
		connections = append(connections, connection{"the cluster tools on the coordinator host", Client{User: state.Owner, Database: database}, true, true})
	}
	for _, replica := range state.Replicas {
		connections = append(connections, connection{"the standby coordinator", replica, true, true})
	}

	rulesFor := s.matcher(filepath.Dir(state.Path))
	before := parse(state.Content)
	for _, c := range connections {
		var err error
		if c.roles, err = srv.Roles(ctx, c.User); err != nil {
			return err
		}
		old := rulesFor.match(ctx, before, c.Client)
		if refused := old == nil || old.Method == "reject"; refused && !c.required {
			continue
		} else if refused {
			// It works with the rules in use, but the file on disk is another
			// one already. Any rule that lets it in will do.
			old = &Rule{}
		}
		reason := ""
		switch found := rulesFor.match(ctx, rules, c.Client); {
		case found == nil:
			reason = "no rule would match"
		case found.Method == "reject":
			reason = fmt.Sprintf("line %d would reject it", found.Line)
		case c.sameLogin && old.Method != "" && found.Method != "trust" && (found.Method != old.Method || !slices.Equal(found.Options, old.Options)):
			reason = fmt.Sprintf("line %d would ask for %s instead of %s", found.Line, found.Method, old.Method)
		case c.User == user && !c.sameLogin && found.Method == "trust" && old.Method != "trust":
			check.Warnings = append(check.Warnings, LineError{found.Line, "Command Center would accept any password for the sign-in of " + user + "."})
			continue
		default:
			continue
		}
		text := fmt.Sprintf("This would lock out %s: %s for %s.", c.name, reason, c.describe())
		if !slices.Contains(check.Blocked, text) {
			check.Blocked = append(check.Blocked, text)
		}
	}
	return nil
}

func (c Client) describe() string {
	from, target := "the Unix socket", fmt.Sprintf("database %q", c.Database)
	if c.IP.IsValid() {
		from = c.IP.String()
	}
	if c.Replication {
		target = "replication"
	}
	return fmt.Sprintf("user %q, %s, from %s", c.User, target, from)
}

func diff(from, to, fromName, toName string) string {
	text, _ := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A: splitLines(from), B: splitLines(to), FromFile: fromName, ToFile: toName, Context: 3,
	})
	return hideSecrets(text)
}

func splitLines(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	last := len(lines) - 1
	if lines[last] == "" {
		return lines[:last]
	}
	lines[last] += "\n\\ No newline at end of file\n"
	return lines
}

// Save replaces the file and makes the server use it. The old file comes back
// when the server reports an error or no longer accepts Command Center. The
// diff is returned as soon as it is known, also with an error.
func (s *Service) Save(ctx context.Context, content, hash, user string) (string, error) {
	if !s.cfg.Enabled {
		return "", ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	srv, err := s.connect(ctx)
	if err != nil {
		return "", err
	}
	defer srv.Close()
	if interrupted, pendingErr := s.history.pending(); pendingErr != nil {
		return "", fmt.Errorf("read the state of the last save: %w", pendingErr)
	} else if interrupted != nil {
		return "", errors.New("an interrupted save must be undone first, see the server log")
	}
	state, err := srv.State(ctx)
	if err != nil {
		return "", err
	}
	if contentHash(state.Content) != hash {
		return "", ErrConflict
	}
	// A link must stay a link, so its target is replaced.
	path, err := filepath.EvalSymlinks(state.Path)
	if err == nil {
		var local []byte
		if local, err = os.ReadFile(path); err == nil && string(local) != state.Content {
			err = errors.New("the file on this host is not the one the server uses")
		}
	}
	if err == nil && filepath.Base(path) == tempName {
		err = errors.New("its name is reserved")
	}
	if err != nil {
		return "", InvalidError(fmt.Sprintf("Command Center must run on the coordinator host as the owner of %s to change it: %v", state.Path, err))
	}
	check, err := s.check(ctx, srv, state, content, user)
	if err != nil {
		return "", err
	}
	if err = check.refusal(); err != nil {
		return check.Diff, err
	}

	// From here on the save runs to its end, even if the browser goes away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), saveTimeout)
	defer cancel()
	backup, err := s.history.add(state.Content, user, s.now())
	if err != nil {
		return check.Diff, fmt.Errorf("write the backup: %w", err)
	}
	pending := pendingSave{Backup: backup.ID, Path: path, Hash: contentHash(content), DataDir: state.DataDir, User: user}
	if err = s.history.setPending(pending); err != nil {
		return check.Diff, fmt.Errorf("write the backup: %w", err)
	}
	if err = replaceFile(path, hash, content); err != nil {
		// The file can be the new one even so, when only the last step failed.
		if _, undoErr := s.undo(pending); undoErr != nil {
			err = errors.Join(err, undoErr)
		}
		return check.Diff, fmt.Errorf("replace the file: %w", err)
	}
	return check.Diff, s.finish(ctx, srv, pending)
}

// finish makes the server use the file that was just written, or puts the
// backup back.
func (s *Service) finish(ctx context.Context, srv server, pending pendingSave) error {
	reason := s.activate(ctx, srv)
	if reason == nil {
		// While the marker is there, the next start would undo the save.
		if reason = s.history.clearPending(); reason == nil {
			return nil
		}
	}
	undone, err := s.undo(pending)
	switch {
	case err != nil:
		return fmt.Errorf("the new file failed (%w) and the old one could not be restored: %w; copy %s back and run gpstop -u",
			reason, err, s.history.path(pending.Backup))
	case !undone:
		return RestoredError(fmt.Sprintf("The new file failed (%v), and it was changed on the host at the same time. Check the file.", reason))
	}
	return RestoredError(fmt.Sprintf("The old file was restored: %v", reason))
}

// undo puts the backup back and makes the server use it. It needs no database
// connection, because the new file can be the reason why there is none. It
// returns false when somebody else has changed the file since: then they decide.
func (s *Service) undo(pending pendingSave) (bool, error) {
	backup, err := s.history.read(pending.Backup)
	if err != nil {
		return false, err
	}
	_ = os.Remove(filepath.Join(filepath.Dir(pending.Path), tempName))
	current, err := os.ReadFile(pending.Path)
	if err != nil {
		return false, err
	}
	if contentHash(string(current)) == pending.Hash {
		if err := replaceFile(pending.Path, pending.Hash, backup); err != nil {
			return false, err
		}
	} else if string(current) != backup {
		return false, s.history.clearPending()
	}
	if err := s.signalReload(pending.DataDir); err != nil {
		return false, fmt.Errorf("reload the server: %w", err)
	}
	return true, s.history.clearPending()
}

// activate checks the file on disk, reloads it and waits until the server uses
// it and still accepts a new connection of Command Center.
func (s *Service) activate(ctx context.Context, srv server) error {
	found, err := srv.Errors(ctx)
	if err != nil {
		return err
	}
	if len(found) > 0 {
		return fmt.Errorf("the server reports an error in line %d: %s", found[0].Line, found[0].Text)
	}
	before, err := srv.State(ctx)
	if err != nil {
		return err
	}
	if err := srv.Reload(ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, reloadTimeout)
	defer cancel()
	for {
		loaded, err := s.reloadTime(ctx)
		if err == nil && loaded.After(before.Loaded) {
			return nil
		}
		if auth.IsAuthError(err) || err != nil && ctx.Err() != nil {
			return fmt.Errorf("the new rules do not let Command Center connect: %w", err)
		}
		select {
		case <-ctx.Done():
			return errors.New("the server did not load the new rules in time")
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Recover undoes a save that a crash interrupted. It returns what happened, or
// "" when there was nothing to do.
func (s *Service) Recover() (string, error) {
	if !s.cfg.Enabled {
		return "", nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, err := s.history.pending()
	if pending == nil {
		return "", err
	}
	undone, err := s.undo(*pending)
	switch {
	case err != nil:
		return "", err
	case !undone:
		return fmt.Sprintf("The save by %s was interrupted, and the file was changed on the host since.", pending.User), nil
	}
	return fmt.Sprintf("The interrupted save by %s was undone.", pending.User), nil
}

// Versions lists the old versions, newest first.
func (s *Service) Versions() ([]Version, error) {
	if !s.cfg.Enabled {
		return []Version{}, nil
	}
	versions, err := s.history.list()
	slices.Reverse(versions)
	return versions, err
}

// Version returns the content of an old version.
func (s *Service) Version(id string) (string, error) {
	if !s.cfg.Enabled {
		return "", ErrDisabled
	}
	return s.history.read(id)
}

// ParseIP reads the address of a Client; an empty one is the Unix socket.
func ParseIP(text string) (netip.Addr, error) {
	if text == "" {
		return netip.Addr{}, nil
	}
	ip, err := netip.ParseAddr(text)
	if err != nil {
		return ip, InvalidError(fmt.Sprintf("%q is not an IP address", text))
	}
	return ip.Unmap().WithZone(""), nil
}
