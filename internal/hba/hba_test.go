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
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/config"
)

func TestParse(t *testing.T) {
	rules := parse(strings.Join([]string{
		"# file header", "",
		"# for the team", `local all "all",bob, carol  peer map=x # note`,
		"host db1 +staff 10.0.0.0/8 scram-sha-256",
		"host all all 10.1.0.0 255.255.0.0 md5",
		`host all all \`, "::1/128 trust",
		"hostssl all all .example.org cert clientcert=verify-full",
		"local all all ident",
	}, "\n"))
	require.Len(t, rules, 6)
	for _, rule := range rules {
		assert.Empty(t, rule.Error)
	}
	assert.Equal(t, 4, rules[0].Line)
	assert.Equal(t, []string{`"all"`, "bob", "carol"}, rules[0].Users)
	assert.Equal(t, []string{"map=x"}, rules[0].Options)
	assert.Equal(t, "for the team\nnote", rules[0].Comment, "the file header does not belong to the rule")
	assert.Equal(t, "10.1.0.0 255.255.0.0", rules[2].Address)
	assert.Equal(t, 7, rules[3].Line, "a continued line has the number of its start")
	assert.Equal(t, "trust", rules[3].Method)
	assert.Equal(t, 9, rules[4].Line)
	assert.Equal(t, "peer", rules[5].Method)
}

func TestParseErrors(t *testing.T) {
	for line, want := range map[string]string{
		"hots all all all trust":           "unknown connection type",
		"local all all":                    "ends before the authentication method",
		"local all":                        "ends before the user",
		"host all all 10.0.0.0/33 trust":   "invalid number of bits",
		"host all all 10.0.0.300/8 trust":  "not an IP address",
		"host all all 10.0.0.1 trust":      "not a netmask",
		"host all all 10.0.0.0/8 md6":      "unknown authentication method",
		"host all all all,samenet trust":   "only one value",
		"host all all all peer":            "local connections only",
		"hostnossl all all all cert":       "hostssl connections only",
		"host all all all md5 clientcert":  "name=value",
		"host all all 10.0.0.0 ffff:: md5": "not a netmask",
		"host all all db*server trust":     "not a host name",
	} {
		rules := parse(line)
		require.Len(t, rules, 1, line)
		assert.Contains(t, rules[0].Error, want, line)
	}
}

func TestTrustWarning(t *testing.T) {
	for line, warn := range map[string]bool{
		"local all all trust":                   true,
		"local all gpadmin trust":               false,
		"host all all 0.0.0.0/0 trust":          true,
		"host all bob all trust":                true,
		"host all bob samenet trust":            true,
		"host all bob 10.0.0.0/16 trust":        true,
		"host all bob 10.0.0.0/24 trust":        false,
		"host all bob 10.0.0.0 255.0.0.0 trust": true,
		"host all all ::1/128 trust":            false,
		"host all all fd00::/8 trust":           true,
		"host all all .example.org trust":       true,
		"host all all 0.0.0.0/0 md5":            false,
	} {
		assert.Equal(t, warn, parse(line)[0].Warning != "", line)
	}
}

func testMatcher(dir string) matcher {
	return matcher{
		dir: dir,
		lookupAddr: func(_ context.Context, ip string) ([]string, error) {
			return map[string][]string{"10.0.0.7": {"App.example.org."}, "10.0.0.8": {"fake.example.org."}}[ip], nil
		},
		lookupHost: func(_ context.Context, name string) ([]string, error) {
			return map[string][]string{"app.example.org": {"10.0.0.7"}, "fake.example.org": {"10.9.9.9"}}[name], nil
		},
		interfaces: func() ([]net.Addr, error) {
			_, network, _ := net.ParseCIDR("192.168.5.0/24")
			network.IP = net.ParseIP("192.168.5.1")
			return []net.Addr{network}, nil
		},
	}
}

func TestMatch(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "team"), []byte("dave # note\nerin, @more\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "more"), []byte("frank\n"), 0o600))
	rules := parse(strings.Join([]string{
		/* 1 */ "local all gpadmin peer",
		/* 2 */ "host replication all samehost trust",
		/* 3 */ "host sameuser all 10.0.0.0/8 md5",
		/* 4 */ "host samerole all 10.0.0.0/8 md5",
		/* 5 */ "host all +staff 10.0.0.0/8 ldap",
		/* 6 */ "hostssl all bob 10.0.0.0/8 cert",
		/* 7 */ `host "all" bob 10.0.0.0/8 reject`,
		/* 8 */ "host all all app.example.org trust",
		/* 9 */ "host all all .example.org trust",
		/* 10 */ "host all @team 10.0.0.0/8 md5",
		/* 11 */ "host all all samenet md5",
		/* 12 */ "host all broken 10.0.0.0/8 nonsense",
	}, "\n"))
	ip := netip.MustParseAddr
	staff := map[string]bool{"carol": true, "staff": true, "db1": true}
	for name, test := range map[string]struct {
		client Client
		line   int
	}{
		"socket":               {Client{User: "gpadmin", Database: "x"}, 1},
		"socket, other user":   {Client{User: "bob", Database: "x"}, 0},
		"replication":          {Client{User: "gpadmin", Replication: true, IP: ip("192.168.5.1")}, 2},
		"database replication": {Client{User: "gpadmin", Database: "replication", IP: ip("192.168.5.1")}, 11},
		"sameuser":             {Client{User: "bob", Database: "bob", IP: ip("10.0.0.1")}, 3},
		"samerole":             {Client{User: "carol", Database: "db1", IP: ip("10.0.0.1"), roles: staff}, 4},
		"group":                {Client{User: "carol", Database: "x", IP: ip("10.0.0.1"), roles: staff}, 5},
		"ssl":                  {Client{User: "bob", Database: "x", IP: ip("10.0.0.1"), SSL: true}, 6},
		"quoted all is a name": {Client{User: "bob", Database: "all", IP: ip("10.0.0.1")}, 7},
		"host name":            {Client{User: "bob", Database: "x", IP: ip("10.0.0.7")}, 8},
		"name of another host": {Client{User: "bob", Database: "x", IP: ip("10.0.0.8")}, 0},
		"user file":            {Client{User: "frank", Database: "x", IP: ip("10.0.0.1")}, 10},
		"samenet":              {Client{User: "bob", Database: "x", IP: ip("192.168.5.77")}, 11},
		"line with an error":   {Client{User: "broken", Database: "x", IP: ip("10.0.0.1")}, 0},
		"IPv6 is not in IPv4":  {Client{User: "bob", Database: "x", IP: ip("::1")}, 0},
	} {
		line := 0
		if rule := testMatcher(dir).match(t.Context(), rules, test.client); rule != nil {
			line = rule.Line
		}
		assert.Equal(t, test.line, line, name)
	}
}

func TestHideSecrets(t *testing.T) {
	for _, line := range []string{
		`host all all all ldap ldapserver=x ldapbindpasswd=secret`,
		`host all all all ldap ldapserver=x ldapbindpasswd="my secret"`,
		`host all all all ldap ldapserver=x "ldapbindpasswd=my secret"`,
		`host all all all radius radiusservers=x radiussecrets="secret","secret"`,
		`host all all all ldap ldapserver=x ldapbindpasswd="my""secret`,
	} {
		assert.NotContains(t, hideSecrets(line), "secret\"", line)
		assert.NotContains(t, strings.ReplaceAll(hideSecrets(line), "radiussecrets", ""), "secret", line)
		assert.Contains(t, hideSecrets(line), "servers"[:6], line)
	}
}

// fakeServer reads a real file like the coordinator does.
type fakeServer struct {
	path     string
	loaded   string
	loadedAt time.Time
	reloads  int
	replicas []Client
	standby  standbyLocation
	// failErrors makes pg_hba_file_rules report a line the parser accepts.
	failErrors string
	// refuse is content with which new connections fail.
	refuse string
	// beforeErrors runs between the write and the check.
	beforeErrors func()
}

func (f *fakeServer) Close() {}

func (f *fakeServer) State(context.Context) (serverState, error) {
	data, err := os.ReadFile(f.path)
	if err != nil {
		return serverState{}, err
	}
	return serverState{
		Path: f.path, Content: string(data), Loaded: f.loadedAt, Owner: "gpadmin",
		Self:     Client{User: "monitor", Database: "postgres", IP: netip.MustParseAddr("127.0.0.1")},
		Replicas: f.replicas,
	}, nil
}

func (f *fakeServer) Errors(context.Context) ([]LineError, error) {
	if f.beforeErrors != nil {
		f.beforeErrors()
	}
	data, err := os.ReadFile(f.path)
	if f.failErrors != "" && strings.Contains(string(data), f.failErrors) {
		return []LineError{{Line: 2, Text: "not supported by this build"}}, nil
	}
	return []LineError{}, err
}

func (f *fakeServer) Roles(_ context.Context, user string) (map[string]bool, error) {
	return map[string]bool{user: true}, nil
}

func (f *fakeServer) Reload(context.Context) error {
	data, err := os.ReadFile(f.path)
	f.loaded, f.loadedAt = string(data), f.loadedAt.Add(time.Second)
	f.reloads++
	return err
}

func (f *fakeServer) Standby(context.Context) (standbyLocation, error) { return f.standby, nil }

const original = `# rules
local all gpadmin peer
host all monitor 127.0.0.1/32 md5
host all alice 127.0.0.1/32 md5
host replication gpadmin 10.0.0.2/32 trust
`

func newTestService(t *testing.T) (*Service, *fakeServer) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pg_hba.conf")
	require.NoError(t, os.WriteFile(path, []byte(original), 0o640))
	require.NoError(t, os.Chmod(path, 0o640))
	fake := &fakeServer{
		path: path, loaded: original, loadedAt: time.Unix(1000, 0),
		replicas: []Client{{User: "gpadmin", Replication: true, IP: netip.MustParseAddr("10.0.0.2")}},
	}
	service := NewService(config.HBAEditorConfig{Enabled: true, HistoryDir: filepath.Join(t.TempDir(), "history")}, config.PGConfig{}, zap.NewNop().Sugar())
	service.connect = func(context.Context) (server, error) { return fake, nil }
	service.reloadTime = func(context.Context) (time.Time, error) {
		if fake.refuse != "" && strings.Contains(fake.loaded, fake.refuse) {
			return time.Time{}, errors.New("no pg_hba.conf entry")
		}
		return fake.loadedAt, nil
	}
	service.signalReload = func(string) error { return fake.Reload(t.Context()) }
	service.matcher = testMatcher
	return service, fake
}

func content(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func TestSave(t *testing.T) {
	service, fake := newTestService(t)
	changed := original + "host sales bob 10.0.0.0/8 md5\n"
	diff, err := service.Save(t.Context(), changed, contentHash(original), "alice")
	require.NoError(t, err)
	assert.Contains(t, diff, "\n+host sales bob 10.0.0.0/8 md5\n")
	assert.Equal(t, changed, content(t, fake.path))
	assert.Equal(t, changed, fake.loaded)
	info, err := os.Stat(fake.path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o640), info.Mode().Perm())

	versions, err := service.Versions()
	require.NoError(t, err)
	require.Len(t, versions, 1)
	assert.Equal(t, "alice", versions[0].ReplacedBy)
	old, err := service.Version(versions[0].ID)
	require.NoError(t, err)
	assert.Equal(t, original, old)
	info, err = os.Stat(service.history.path(versions[0].ID))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	_, err = service.Version("../../" + versions[0].ID)
	assert.ErrorIs(t, err, ErrNoVersion)

	view, err := service.Get(t.Context())
	require.NoError(t, err)
	assert.False(t, view.Interrupted)
	files, err := os.ReadDir(filepath.Dir(fake.path))
	require.NoError(t, err)
	assert.Len(t, files, 1, "no temporary file is left")
}

func TestSaveRefusals(t *testing.T) {
	line := func(old, new string) string { return strings.Replace(original, old, new, 1) }
	for name, test := range map[string]struct {
		content, want string
	}{
		"nothing changed":     {original, "nothing was changed"},
		"syntax":              {original + "host all all all nonsense\n", "line 6: unknown authentication method"},
		"no rule for CC":      {line("host all monitor", "host sales monitor"), "lock out Command Center: no rule would match"},
		"CC rejected":         {"host all all all reject\n" + original, "lock out Command Center: line 1 would reject it"},
		"no sign-in":          {line("host all alice", "host all bob"), "lock out you"},
		"cluster tools":       {line("local all gpadmin", "local sales gpadmin"), "lock out the cluster tools"},
		"tools need password": {line("gpadmin peer", "gpadmin md5"), "ask for md5 instead of peer"},
		"tools other options": {line("gpadmin peer", "gpadmin peer map=x"), "lock out the cluster tools"},
		"standby":             {line("host replication gpadmin 10.0.0.2/32 trust\n", ""), "lock out the standby coordinator"},
		"null character":      {original + "\x00", "null character"},
	} {
		t.Run(name, func(t *testing.T) {
			service, fake := newTestService(t)
			_, err := service.Save(t.Context(), test.content, contentHash(original), "alice")
			var invalid InvalidError
			require.ErrorAs(t, err, &invalid)
			assert.Contains(t, err.Error(), test.want)
			assert.Equal(t, original, content(t, fake.path))
			assert.Zero(t, fake.reloads)
			versions, err := service.Versions()
			require.NoError(t, err)
			assert.Empty(t, versions)
		})
	}
}

func TestPreviewWarnsAboutTrustedSignIn(t *testing.T) {
	service, _ := newTestService(t)
	check, err := service.Preview(t.Context(), strings.Replace(original, "alice 127.0.0.1/32 md5", "alice 127.0.0.1/32 trust", 1), contentHash(original), "alice")
	require.NoError(t, err)
	assert.Empty(t, check.Blocked)
	require.Len(t, check.Warnings, 1)
	assert.Contains(t, check.Warnings[0].Text, "any password")
	_, err = service.Preview(t.Context(), original, "other", "alice")
	assert.ErrorIs(t, err, ErrConflict)
}

func TestSaveKeepsChangeMadeOnHost(t *testing.T) {
	service, fake := newTestService(t)
	byHand := original + "# by hand\n"
	require.NoError(t, os.WriteFile(fake.path, []byte(byHand), 0o640))
	_, err := service.Save(t.Context(), original+"local sales bob md5\n", contentHash(original), "alice")
	assert.ErrorIs(t, err, ErrConflict)
	assert.Equal(t, byHand, content(t, fake.path))

	// The file changes after the first check.
	assert.ErrorIs(t, replaceFile(fake.path, contentHash(original), "new"), ErrConflict)
	assert.Equal(t, byHand, content(t, fake.path))
}

func TestSaveRestoresFileThatFails(t *testing.T) {
	changed := original + "local sales bob md5\n"
	for name, prepare := range map[string]func(*fakeServer){
		"error in pg_hba_file_rules": func(f *fakeServer) { f.failErrors = "sales" },
		"no new connection":          func(f *fakeServer) { f.refuse = "sales" },
	} {
		t.Run(name, func(t *testing.T) {
			service, fake := newTestService(t)
			prepare(fake)
			ctx, cancel := context.WithCancel(t.Context())
			fake.beforeErrors = cancel // the browser goes away after the write
			if fake.refuse != "" {
				defer func(old time.Duration) { reloadTimeout = old }(reloadTimeout)
				reloadTimeout = 300 * time.Millisecond
			}
			diff, err := service.Save(ctx, changed, contentHash(original), "alice")
			var restored RestoredError
			require.ErrorAs(t, err, &restored)
			assert.NotEmpty(t, diff, "the audit log shows what was tried")
			assert.Equal(t, original, content(t, fake.path))
			assert.Equal(t, original, fake.loaded)
			pending, err := service.history.pending()
			require.NoError(t, err)
			assert.Nil(t, pending)
		})
	}
}

func TestSaveDoesNotRestoreOverChangeMadeOnHost(t *testing.T) {
	service, fake := newTestService(t)
	fake.failErrors = "sales"
	byHand := original + "local sales carol md5\n"
	fake.beforeErrors = func() { require.NoError(t, os.WriteFile(fake.path, []byte(byHand), 0o640)) }
	_, err := service.Save(t.Context(), original+"local sales bob md5\n", contentHash(original), "alice")
	assert.ErrorContains(t, err, "changed on the host at the same time")
	assert.Equal(t, byHand, content(t, fake.path))
}

func TestRecover(t *testing.T) {
	changed := original + "local sales bob md5\n"
	byHand := original + "# hand\n"
	for name, test := range map[string]struct{ onDisk, want, message string }{
		"before the file was replaced": {original, original, "was undone"},
		"after the file was replaced":  {changed, original, "was undone"},
		"changed by hand since":        {byHand, byHand, "changed on the host since"},
	} {
		t.Run(name, func(t *testing.T) {
			service, fake := newTestService(t)
			backup, err := service.history.add(original, "alice", time.Unix(2000, 0))
			require.NoError(t, err)
			require.NoError(t, service.history.setPending(pendingSave{Backup: backup.ID, Path: fake.path, Hash: contentHash(changed), User: "alice"}))
			require.NoError(t, os.WriteFile(fake.path, []byte(test.onDisk), 0o640))
			fake.loaded = changed // the reload can have come before the crash
			leftover := filepath.Join(filepath.Dir(fake.path), tempName)
			require.NoError(t, os.WriteFile(leftover, []byte("half"), 0o600))

			view, err := service.Get(t.Context())
			require.NoError(t, err)
			assert.True(t, view.Interrupted)
			_, err = service.Save(t.Context(), test.onDisk+"# more\n", contentHash(test.onDisk), "bob")
			assert.ErrorContains(t, err, "must be undone first")

			service.connect = func(context.Context) (server, error) { return nil, errors.New("locked out") }
			message, err := service.Recover()
			require.NoError(t, err)
			assert.Contains(t, message, test.message)
			assert.Equal(t, test.want, content(t, fake.path))
			if test.want == original {
				assert.Equal(t, original, fake.loaded)
			}
			assert.NoFileExists(t, leftover)
			message, err = service.Recover()
			require.NoError(t, err)
			assert.Empty(t, message)
		})
	}
}

func TestSaveWithRuleMissingOnDisk(t *testing.T) {
	// The server still uses a rule for the cluster tools that is gone on disk.
	service, fake := newTestService(t)
	onDisk := strings.Replace(original, "local all gpadmin peer\n", "", 1)
	require.NoError(t, os.WriteFile(fake.path, []byte(onDisk), 0o640))
	_, err := service.Save(t.Context(), onDisk+"local sales bob md5\n", contentHash(onDisk), "alice")
	assert.ErrorContains(t, err, "lock out the cluster tools")
	_, err = service.Save(t.Context(), original, contentHash(onDisk), "alice")
	assert.NoError(t, err, "the missing rule can be added")
}

func TestListFilesHaveLimits(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "loop"), []byte("bob @loop @loop\n"), 0o600))
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600))
	rules := parse("local all @pipe,@loop peer")
	assert.NotNil(t, testMatcher(dir).match(t.Context(), rules, Client{User: "bob", Database: "x"}))
}

func TestSignalReload(t *testing.T) {
	dir := t.TempDir()
	assert.NoError(t, signalReload(dir), "the server does not run")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "postmaster.pid"), []byte("x\n"), 0o600))
	assert.Error(t, signalReload(dir))
	// This process works in another directory. The signal would end the test.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "postmaster.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600))
	assert.NoError(t, signalReload(dir))
}

func TestDisabledEditor(t *testing.T) {
	service, fake := newTestService(t)
	service.cfg.Enabled = false
	secret := original + "host all all 10.0.0.0/8 ldap ldapserver=x \"ldapbindpasswd=geheim wort\"\n"
	require.NoError(t, os.WriteFile(fake.path, []byte(secret), 0o640))
	view, err := service.Get(t.Context())
	require.NoError(t, err)
	assert.False(t, view.Editable)
	assert.NotContains(t, view.Content, "geheim")
	assert.NotContains(t, view.Content, "wort")
	assert.Equal(t, []string{"ldapserver=x", "ldapbindpasswd=***"}, view.Rules[4].Options)
	_, err = service.Save(t.Context(), original, contentHash(secret), "alice")
	assert.ErrorIs(t, err, ErrDisabled)
	text := original
	_, err = service.Match(t.Context(), Client{User: "bob", Database: "x"}, &text)
	assert.ErrorIs(t, err, ErrDisabled)
	_, err = service.Preview(t.Context(), original, contentHash(secret), "alice")
	assert.ErrorIs(t, err, ErrDisabled)
	assert.Equal(t, secret, content(t, fake.path))
}

func TestCompareStandby(t *testing.T) {
	service, fake := newTestService(t)
	standby, err := service.CompareStandby(t.Context())
	require.NoError(t, err)
	assert.False(t, standby.Configured)

	fake.standby = standbyLocation{
		Host: "standby", DataDir: "/data/standby", CoordinatorHost: "coordinator",
		CoordinatorDataDir: filepath.Dir(fake.path), CoordinatorFile: fake.path,
	}
	remote := "# other comment\n" + strings.Replace(original, "local all", "local  all", 1)
	var readErr error
	service.readRemote = func(_ context.Context, host, path string) (string, error) {
		assert.Equal(t, "standby", host)
		assert.Equal(t, "/data/standby/pg_hba.conf", path)
		return remote, readErr
	}
	standby, err = service.CompareStandby(t.Context())
	require.NoError(t, err)
	assert.True(t, standby.SameRules, "comments and spacing do not matter")

	remote = strings.Replace(original, "alice", "bob", 1)
	standby, err = service.CompareStandby(t.Context())
	require.NoError(t, err)
	assert.False(t, standby.SameRules)
	assert.Contains(t, standby.Diff, "\n-host all bob")

	readErr = errors.New("no route")
	standby, err = service.CompareStandby(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "no route", standby.Error)
}

func TestHistoryKeepsLimit(t *testing.T) {
	h := history{t.TempDir()}
	for i := range maxVersions + 2 {
		_, err := h.add("x", "alice", time.Unix(int64(i), 0))
		require.NoError(t, err)
	}
	versions, err := h.list()
	require.NoError(t, err)
	assert.Len(t, versions, maxVersions)
	files, err := filepath.Glob(filepath.Join(h.dir, "pg_hba.conf.*"))
	require.NoError(t, err)
	assert.Len(t, files, maxVersions)
}
