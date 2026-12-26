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

package operations

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v4"

	"github.com/apache/cloudberry-command-center/internal/auth"
	"github.com/apache/cloudberry-command-center/internal/config"
)

// cluster is what a utility needs to know about the coordinator on this host.
type cluster struct {
	home string // GPHOME
	env  []string
}

// locate finds the active coordinator on this host.
func locate(ctx context.Context, pg config.PGConfig) (cluster, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if reason := killedWithAgent(ctx); reason != "" {
		return cluster{}, UnavailableError(reason)
	}
	conn, err := auth.ConnectCoordinator(ctx, pg, func(cfg *pgx.ConnConfig) {
		if cfg.RuntimeParams == nil {
			cfg.RuntimeParams = map[string]string{}
		}
		cfg.RuntimeParams["application_name"] = "cloudberry-command-center-operations"
	})
	if err != nil {
		return cluster{}, UnavailableError(fmt.Sprintf("Command Center cannot connect to the coordinator: %v", err))
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var standby bool
	var dataDir string
	var port int
	var system int64
	err = conn.QueryRow(ctx, `
		SELECT pg_is_in_recovery(), datadir::text, port, (SELECT system_identifier FROM pg_control_system())
		FROM gp_segment_configuration WHERE content = -1 AND role = 'p'`).Scan(&standby, &dataDir, &port, &system)
	if err != nil {
		return cluster{}, UnavailableError(fmt.Sprintf("Command Center cannot read the cluster configuration: %v", err))
	}
	if standby {
		return cluster{}, UnavailableError("Command Center is connected to the standby coordinator")
	}
	home, err := localCoordinator("/proc", dataDir, system)
	if err != nil {
		return cluster{}, UnavailableError(fmt.Sprintf(
			"Command Center must run on the host of the active coordinator, as the user who owns the database: %v", err))
	}
	env, err := utilityEnv(ctx, home)
	if err != nil {
		return cluster{}, UnavailableError(fmt.Sprintf("the environment of the utilities cannot be loaded: %v", err))
	}
	return cluster{home: home, env: append(env, "COORDINATOR_DATA_DIRECTORY="+dataDir, "PGPORT="+strconv.Itoa(port))}, nil
}

// localCoordinator checks that the server of dataDir runs on this host as this
// user, and returns its GPHOME. system is the identifier of the cluster that
// Command Center is connected to: another cluster can use the same directory name.
func localCoordinator(proc, dataDir string, system int64) (string, error) {
	// The standby often uses the same directory name on its own host.
	if _, err := os.Stat(filepath.Join(dataDir, "standby.signal")); err == nil {
		return "", errors.New("the server on this host is the standby coordinator")
	}
	control, err := os.ReadFile(filepath.Join(dataDir, "global", "pg_control"))
	if err != nil {
		return "", err
	}
	// The file starts with the identifier.
	if len(control) < 8 || int64(binary.NativeEndian.Uint64(control)) != system { //nolint:gosec // SQL shows it as a signed number
		return "", errors.New("the server on this host belongs to another cluster than the one Command Center is connected to")
	}
	data, err := os.ReadFile(filepath.Join(dataDir, "postmaster.pid"))
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(data), "\n")
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 1 {
		return "", errors.New("postmaster.pid has no process id")
	}
	// The link can only be read by the owner of the process.
	exe, err := os.Readlink(filepath.Join(proc, strconv.Itoa(pid), "exe"))
	if err != nil {
		return "", err
	}
	exe = strings.TrimSuffix(exe, " (deleted)")
	if filepath.Base(exe) != "postgres" {
		return "", fmt.Errorf("process %d is not the database server", pid)
	}
	return filepath.Dir(filepath.Dir(exe)), nil
}

// utilityEnv is the environment after reading the script that every user of the
// utilities reads. Command Center's own variables can be secrets, so only a few
// are passed on.
func utilityEnv(ctx context.Context, home string) ([]string, error) {
	owner, err := user.Current()
	if err != nil {
		return nil, err
	}
	env := []string{
		"HOME=" + owner.HomeDir, "USER=" + owner.Username, "LOGNAME=" + owner.Username, "SHELL=/bin/bash",
		"PATH=/usr/local/bin:/usr/bin:/bin:/usr/local/sbin:/usr/sbin:/sbin",
	}
	for _, name := range []string{"LANG", "LC_ALL", "TZ", "TMPDIR", "SSH_AUTH_SOCK", "PGPASSFILE", "KRB5CCNAME"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	script := filepath.Join(home, "cloudberry-env.sh")
	if _, err = os.Stat(script); err != nil {
		script = filepath.Join(home, "greenplum_path.sh")
	}
	// The path is an argument, not a part of the script.
	cmd := exec.CommandContext(ctx, "bash", "-c", `source "$1" >/dev/null 2>&1; exec env -0`, "bash", script)
	cmd.Env = env
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", script, err)
	}
	loaded := strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
	if !slices.ContainsFunc(loaded, func(v string) bool { return strings.HasPrefix(v, "GPHOME=") }) {
		return nil, fmt.Errorf("%s does not set GPHOME", script)
	}
	return loaded, nil
}

// killedWithAgent says why systemd would end a running utility together with
// Command Center.
func killedWithAgent(ctx context.Context) string {
	if os.Getenv("INVOCATION_ID") == "" {
		return ""
	}
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	unit := ""
	for part := range strings.SplitSeq(strings.TrimSpace(string(data)), "/") {
		if strings.HasSuffix(part, ".service") {
			unit = part
		}
	}
	if unit == "" {
		return ""
	}
	mode, err := exec.CommandContext(ctx, "systemctl", "show", "--property=KillMode", "--value", "--", unit).Output()
	if err != nil {
		return ""
	}
	if mode := strings.TrimSpace(string(mode)); mode == "control-group" || mode == "mixed" {
		return fmt.Sprintf("A restart of Command Center would end a running utility. Set KillMode=process in %s and restart it.", unit)
	}
	return ""
}

// runningUtility finds a utility on this host that holds one of the locks. It
// returns "" when there is none.
func runningUtility(proc string, locks []Lock) string {
	entries, _ := os.ReadDir(proc)
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join(proc, entry.Name(), "cmdline"))
		if err != nil {
			continue
		}
		// Most utilities are scripts: "python3 /usr/local/.../bin/gprecoverseg -a".
		args := bytes.Split(data, []byte{0})
		if strings.HasPrefix(filepath.Base(string(args[0])), "python") {
			args = args[:min(3, len(args))]
		} else {
			args = args[:1] // not an editor or a grep with that name
		}
		for _, arg := range args {
			name := filepath.Base(string(arg))
			if held, ok := programs[name]; ok && slices.Contains(locks, held) {
				return fmt.Sprintf("%s (process %s)", name, entry.Name())
			}
		}
	}
	return ""
}
