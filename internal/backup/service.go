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

package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/apache/cloudberry-command-center/internal/gp"
	"github.com/apache/cloudberry-command-center/internal/operations"
)

// The kinds of operations.
const (
	KindBackup  = "backup"
	KindRestore = "restore"
	KindCleanup = "backup-cleanup"
)

// ErrNotFound is returned for an unknown backup or schedule.
var ErrNotFound = errors.New("not found")

// runner is the part of operations.Service that is needed here.
type runner interface {
	Start(ctx context.Context, kind string, build func(ctx context.Context) (operations.Spec, error)) (operations.Operation, error)
	List() []operations.Operation
	Get(id string) (operations.Operation, error)
	Log(id string, offset int64) (operations.LogPart, error)
}

// source reads the cluster; tests replace it.
type source struct {
	cluster  func(ctx context.Context) (*gp.BackupCluster, error)
	history  func(ctx context.Context, dataDirectory string) (*gp.BackupHistoryReport, error)
	database func(ctx context.Context, name string) (*gp.BackupDatabase, error)
	quote    func(ctx context.Context, names []string) (map[string]string, error)
	count    func(ctx context.Context, files []gp.SegmentFiles) (map[int]int, error)
}

// Service plans and starts backups and restores, and runs the schedules.
type Service struct {
	log    *zap.SugaredLogger
	runner runner
	source source
	now    func() time.Time
	// path is the file of the schedules; enabled says if operations may run.
	path    string
	enabled bool

	mu        sync.Mutex // guards the fields below
	schedules []*saved
	loadErr   error
	// timestamps has the backup of each operation that is known already.
	timestamps map[string]string
}

// NewService reads the schedules in stateDir and registers the kinds.
func NewService(log *zap.SugaredLogger, runner *operations.Service, stateDir string, enabled bool) *Service {
	s := newService(log, runner, stateDir, enabled)
	for _, kind := range s.kinds() {
		runner.Register(kind)
	}
	return s
}

func newService(log *zap.SugaredLogger, runner runner, stateDir string, enabled bool) *Service {
	s := &Service{
		log: log, runner: runner, now: time.Now, enabled: enabled, timestamps: map[string]string{},
		source: source{
			cluster: gp.GetBackupCluster, history: gp.ReadBackupHistory, database: gp.GetBackupDatabase,
			quote: gp.QuoteIdentifiers, count: gp.CountSegmentFiles,
		},
	}
	if filepath.IsAbs(stateDir) {
		s.path = filepath.Join(stateDir, "backup-schedules.json")
		if s.schedules, s.loadErr = loadSchedules(s.path); s.loadErr != nil {
			log.Errorf("backup: no schedule runs, because %s cannot be read: %v", s.path, s.loadErr)
		}
	}
	return s
}

// params are what the hooks of an operation need after its end.
type params struct {
	Database      string `json:"database,omitempty"`
	DataDirectory string `json:"dataDirectory"`
	// Schedule and Planned name the run of a schedule.
	Schedule string     `json:"schedule,omitempty"`
	Planned  *time.Time `json:"planned,omitempty"`
	// Restore is what was asked for, CreatesDatabase if the target is new.
	Restore         *RestoreOptions `json:"restore,omitempty"`
	CreatesDatabase bool            `json:"createsDatabase,omitempty"`
	// Deletes has the backups that a cleanup deletes.
	Deletes []string `json:"deletes,omitempty"`
}

func paramsOf(op operations.Operation) params {
	var p params
	_ = json.Unmarshal(op.Params, &p) // another kind has other fields
	return p
}

// unavailable marks an error of the cluster. A schedule tries again then.
func unavailable(what string, err error) error {
	return operations.UnavailableError(fmt.Sprintf("%s: %v", what, err))
}

func (s *Service) clusterFacts(ctx context.Context) (facts, error) {
	cluster, err := s.source.cluster(ctx)
	if err != nil {
		return facts{}, unavailable("the cluster could not be asked", err)
	}
	report, err := s.source.history(ctx, cluster.DataDirectory)
	if err != nil {
		return facts{}, unavailable("the backup history could not be read", err)
	}
	return facts{cluster: cluster, history: report.Backups}, nil
}

func (s *Service) facts(ctx context.Context, database, pluginConfig string) (facts, error) {
	f, err := s.clusterFacts(ctx)
	if err != nil {
		return f, err
	}
	if pluginConfig != "" {
		if f.plugin, err = readPlugin(pluginConfig); err != nil {
			return f, err
		}
	}
	if slices.Contains(f.cluster.Databases, database) {
		if f.database, err = s.source.database(ctx, database); err != nil {
			return f, unavailable(fmt.Sprintf("database %q could not be read", database), err)
		}
	}
	return f, nil
}

// restoreFacts also looks at the files of the backup and those it needs.
func (s *Service) restoreFacts(ctx context.Context, o *RestoreOptions) (*restoreFacts, error) {
	base, err := s.facts(ctx, o.Database, o.PluginConfig)
	if err != nil {
		return nil, err
	}
	f := &restoreFacts{facts: base}
	if record := f.record(o.Timestamp); record != nil {
		s.checkFiles(ctx, f, record)
	}
	if f.contents == nil && len(o.Schemas) > 0 {
		if f.quoted, err = s.source.quote(ctx, o.Schemas); err != nil {
			return nil, unavailable("the schema names could not be quoted", err)
		}
	}
	return f, nil
}

func (s *Service) checkFiles(ctx context.Context, f *restoreFacts, record *gp.BackupRecord) {
	for _, timestamp := range append(slices.Clone(record.Needs), record.Timestamp) {
		needed := f.record(timestamp)
		if needed == nil || needed.Deleted || needed.Plugin != "" || !timestampPattern.MatchString(timestamp) {
			continue // the plan says what that means
		}
		l, err := findLayout(f.cluster, needed)
		if err != nil {
			f.problems = append(f.problems, fmt.Sprintf("the directory of backup %s (%v)", timestamp, err))
			continue
		}
		for _, kind := range []string{"config.yaml", "metadata.sql"} {
			if _, statErr := os.Stat(l.file(timestamp, kind)); notExist(statErr) {
				f.problems = append(f.problems, l.file(timestamp, kind))
			}
		}
		contents, err := readContents(l.file(timestamp, "toc.yaml"))
		switch {
		case notExist(err):
			f.problems = append(f.problems, l.file(timestamp, "toc.yaml"))
			continue
		case err != nil:
			f.unchecked = err.Error()
			continue
		}
		if timestamp == record.Timestamp {
			f.contents = contents
		}
		f.data = append(f.data, contents.data...)
		each := expectedFiles(needed, contents)
		if each == 0 {
			continue
		}
		files, expected := l.segmentFiles(needed, each)
		counts, err := s.source.count(ctx, files)
		if err != nil {
			f.unchecked = err.Error()
			continue
		}
		for _, item := range files {
			if found := counts[item.Content]; found < expected[item.Content] {
				f.problems = append(f.problems, fmt.Sprintf("backup %s has %d of %d files on segment %d (%s)", timestamp, found, expected[item.Content], item.Content, f.cluster.SegmentHosts[item.Content]))
				f.elsewhere = true
			}
		}
	}
}

// installed adds a blocker when a program is not there.
func (p *plan) installed(cluster *gp.BackupCluster) {
	if missing := missingTools(cluster, p.program); len(missing) > 0 {
		p.block("%s is not in %s. %s", p.program, cluster.BinDirectory, installHint)
	}
}

const installHint = "Install Apache Cloudberry Backup (cloudberry-backup) for this database version on every host of the cluster."

func missingTools(cluster *gp.BackupCluster, programs ...string) []string {
	missing := []string{}
	for _, program := range programs {
		if _, err := os.Stat(filepath.Join(cluster.BinDirectory, program)); notExist(err) {
			missing = append(missing, program)
		}
	}
	return missing
}

func (p *plan) preview() operations.Preview {
	preview := operations.Preview{
		Changes: p.changes, Warnings: p.warnings, Blockers: p.blockers, Confirm: p.confirm,
		// Not the changes: they have the size of the database.
		Hash: operations.Hash([]any{p.program, p.args, p.warnings, p.blockers, p.confirm, p.deletes}),
	}
	if len(p.args) > 0 {
		preview.Commands = []string{p.step("").Command()}
	}
	return preview
}

// A progress bar such as "Tables restored:  3 / 5 [====>----]  60.00%".
// gpbackup draws it five times a second, also while it waits for a lock.
const progressLine = `^([A-Z][A-Za-z -]+): +\d+ / \d+`

var progressCount = regexp.MustCompile(`^([A-Z][A-Za-z -]+): +(\d+) / (\d+)`)

func (p *plan) step(title string) operations.Step {
	step := operations.Step{Title: title, Program: p.program, Args: p.args, Progress: progressLine}
	if p.program == "gpbackman" {
		step.NoCancel = "Stopping in the middle of a deletion would leave a part of a backup."
	}
	return step
}

func (p *plan) spec(title, target, reason string, params params) (operations.Spec, error) {
	data, err := json.Marshal(params)
	if err != nil {
		return operations.Spec{}, err
	}
	return operations.Spec{Title: title, Target: target, Reason: reason, Steps: []operations.Step{p.step(title)}, Params: data}, nil
}

// Start is what an admin confirms after a preview.
type Start struct {
	Hash    string `json:"hash"`
	Confirm string `json:"confirm"`
	Reason  string `json:"reason"`
}

func (s *Service) planBackup(ctx context.Context, o *Options) (*plan, *facts, error) {
	if err := o.normalize(); err != nil {
		return nil, nil, err
	}
	f, err := s.facts(ctx, o.Database, o.PluginConfig)
	if err != nil {
		return nil, nil, err
	}
	p := planBackup(o, &f)
	p.installed(f.cluster)
	return p, &f, nil
}

func (s *Service) PreviewBackup(ctx context.Context, o Options) (operations.Preview, error) {
	p, _, err := s.planBackup(ctx, &o)
	if err != nil {
		return operations.Preview{}, err
	}
	return p.preview(), nil
}

// BackupSpec is for operations.Service.Start.
func (s *Service) BackupSpec(ctx context.Context, o Options, start Start) (operations.Spec, error) {
	p, f, err := s.planBackup(ctx, &o)
	if err != nil {
		return operations.Spec{}, err
	}
	if err = p.preview().Check(start.Hash, start.Confirm); err != nil {
		return operations.Spec{}, err
	}
	return p.spec(backupTitle(&o), o.Database, start.Reason, params{Database: o.Database, DataDirectory: f.cluster.DataDirectory})
}

func backupTitle(o *Options) string {
	if o.Type == TypeIncremental {
		return "Incremental backup"
	}
	return "Full backup"
}

func (s *Service) planRestore(ctx context.Context, o *RestoreOptions) (*plan, *restoreFacts, error) {
	if err := o.normalize(); err != nil {
		return nil, nil, err
	}
	f, err := s.restoreFacts(ctx, o)
	if err != nil {
		return nil, nil, err
	}
	p := planRestore(o, f)
	p.installed(f.cluster)
	return p, f, nil
}

func (s *Service) PreviewRestore(ctx context.Context, o RestoreOptions) (operations.Preview, error) {
	p, _, err := s.planRestore(ctx, &o)
	if err != nil {
		return operations.Preview{}, err
	}
	return p.preview(), nil
}

// RestoreSpec is for operations.Service.Start.
func (s *Service) RestoreSpec(ctx context.Context, o RestoreOptions, start Start) (operations.Spec, error) {
	p, f, err := s.planRestore(ctx, &o)
	if err != nil {
		return operations.Spec{}, err
	}
	if err = p.preview().Check(start.Hash, start.Confirm); err != nil {
		return operations.Spec{}, err
	}
	return p.spec("Restore of backup "+o.Timestamp, o.Database, start.Reason, params{
		Database: o.Database, DataDirectory: f.cluster.DataDirectory, Restore: &o, CreatesDatabase: f.database == nil,
	})
}

func (s *Service) kinds() []operations.Kind {
	locks := []operations.Lock{operations.LockBackup}
	return []operations.Kind{
		{Name: KindBackup, Locks: locks, Progress: progress, Check: s.checkBackup},
		{Name: KindRestore, Locks: locks, Progress: progress, Check: s.checkRestore},
		{Name: KindCleanup, Locks: locks, Check: s.checkCleanup},
	}
}

func progress(_ context.Context, op operations.Operation, lines []string) []operations.Item {
	items := []operations.Item{}
	for _, line := range lines {
		found := progressCount.FindStringSubmatch(line)
		if found == nil {
			continue
		}
		done, _ := strconv.ParseFloat(found[2], 64)
		total, _ := strconv.ParseFloat(found[3], 64)
		item := operations.Item{Name: found[1], State: "running", Detail: found[2] + " of " + found[3]}
		if done >= total {
			item.State = "done"
		}
		if total > 0 {
			percent := done / total * 100
			item.Percent = &percent
		}
		items = append(items, item)
	}
	return items
}

const readOutput = "Read the output of the operation for the reason."

func (s *Service) checkBackup(ctx context.Context, op operations.Operation) (operations.Result, error) {
	timestamp, err := s.timestampOf(op)
	if err != nil {
		return operations.Result{}, err
	}
	if timestamp == "" {
		return operations.Result{Message: "gpbackup ended before it began a backup.", NextSteps: []string{readOutput}}, nil
	}
	history, err := s.source.history(ctx, paramsOf(op).DataDirectory)
	if err != nil {
		return operations.Result{}, err
	}
	f := facts{history: history.Backups}
	record := f.record(timestamp)
	if record != nil && record.Usable() {
		return operations.Result{OK: true, Message: fmt.Sprintf("Backup %s is complete.", timestamp)}, nil
	}
	result := operations.Result{
		Message:   fmt.Sprintf("Backup %s is not complete and cannot be restored.", timestamp),
		NextSteps: []string{readOutput, "Files that it wrote already stay in the backup directory. Remove them by hand if you need the space."},
	}
	if op.State == operations.StateCanceled {
		result.NextSteps = result.NextSteps[1:]
	}
	return result, nil
}

func (s *Service) checkRestore(ctx context.Context, op operations.Operation) (operations.Result, error) {
	p := paramsOf(op)
	if p.Restore == nil {
		return operations.Result{}, errors.New("the operation does not say what it restored")
	}
	f, err := s.restoreFacts(ctx, p.Restore)
	if err != nil {
		return operations.Result{}, err
	}
	if op.State == operations.StateSucceeded {
		if f.database == nil {
			return operations.Result{Message: fmt.Sprintf("gprestore reported success, but there is no database %q.", p.Database)}, nil
		}
		if missing := missingRelations(p.Restore, f); len(missing) > 0 {
			return operations.Result{Message: fmt.Sprintf("gprestore reported success, but database %q does not have: %s.", p.Database, some(missing))}, nil
		}
		return operations.Result{OK: true, Message: fmt.Sprintf("Backup %s is restored into database %q.", p.Restore.Timestamp, p.Database)}, nil
	}
	result := operations.Result{NextSteps: []string{readOutput}}
	switch {
	case f.database == nil:
		result.Message = fmt.Sprintf("Database %q was not created.", p.Database)
	case p.CreatesDatabase:
		result.Message = fmt.Sprintf("Database %q was created, but it is not complete.", p.Database)
		result.NextSteps = append(result.NextSteps, fmt.Sprintf("Drop database %q before you restore into that name again.", p.Database))
	case p.Restore.ReplaceRows:
		result.Message = fmt.Sprintf("Tables in database %q can be empty or half full.", p.Database)
		result.NextSteps = append(result.NextSteps, "Run the same restore again. It empties the tables first.")
	default:
		result.Message = fmt.Sprintf("Database %q can have a part of the objects of the backup.", p.Database)
		result.NextSteps = append(result.NextSteps, "Drop what the restore created before you run it again.")
	}
	return result, nil
}

func missingRelations(o *RestoreOptions, f *restoreFacts) []string {
	if f.contents == nil {
		return nil
	}
	var missing []string
	for _, table := range f.contents.relations {
		if selects(o.Schemas, o.Tables, table) && !slices.Contains(f.database.Relations, gp.BackupRelation(table)) {
			missing = append(missing, table.String())
		}
	}
	return missing
}

func (s *Service) checkCleanup(ctx context.Context, op operations.Operation) (operations.Result, error) {
	p := paramsOf(op)
	history, err := s.source.history(ctx, p.DataDirectory)
	if err != nil {
		return operations.Result{}, err
	}
	f := facts{history: history.Backups}
	var left []string
	for _, timestamp := range p.Deletes {
		if record := f.record(timestamp); record != nil && !record.Deleted {
			left = append(left, timestamp)
		}
	}
	if len(left) > 0 {
		return operations.Result{Message: fmt.Sprintf("Not deleted, or only in part: %s.", some(left)), NextSteps: []string{readOutput}}, nil
	}
	return operations.Result{OK: true, Message: fmt.Sprintf("Deleted %s.", plural(len(p.Deletes), "backup"))}, nil
}

var timestampLine = regexp.MustCompile(`Backup Timestamp = ([0-9]{14})`)

// timestampOf returns the backup that an operation made, or "" when gpbackup
// ended before it began one.
func (s *Service) timestampOf(op operations.Operation) (string, error) {
	if op.Kind != KindBackup {
		return "", nil
	}
	s.mu.Lock()
	timestamp, known := s.timestamps[op.ID]
	s.mu.Unlock()
	if known {
		return timestamp, nil
	}
	// It is one of the first lines.
	part, err := s.runner.Log(op.ID, 0)
	if err != nil {
		return "", err
	}
	if found := timestampLine.FindStringSubmatch(part.Text); found != nil {
		timestamp = found[1]
	}
	if timestamp != "" || op.State != operations.StateRunning && !op.Checking {
		s.mu.Lock()
		s.timestamps[op.ID] = timestamp
		s.mu.Unlock()
	}
	return timestamp, nil
}

// operationOf finds the operation that made a backup.
func (s *Service) operationOf(timestamp string) string {
	for _, op := range s.runner.List() {
		if made, _ := s.timestampOf(op); made == timestamp {
			return op.ID
		}
	}
	return ""
}

// Tools says which programs are missing.
type Tools struct {
	Directory string   `json:"directory"`
	Missing   []string `json:"missing"`
	Hint      string   `json:"hint,omitempty"`
}

func (s *Service) Tools(ctx context.Context) (Tools, error) {
	cluster, err := s.source.cluster(ctx)
	if err != nil {
		return Tools{}, unavailable("the cluster could not be asked", err)
	}
	tools := Tools{Directory: cluster.BinDirectory, Missing: missingTools(cluster, "gpbackup", "gprestore", "gpbackman")}
	if len(tools.Missing) > 0 {
		tools.Hint = installHint
	}
	return tools, nil
}

// Objects lists what a backup of a database can be limited to.
type Objects struct {
	Databases []string `json:"databases"`
	Schemas   []string `json:"schemas"`
	Tables    []Table  `json:"tables"`
}

// Objects returns the databases, and what is in one of them unless database is
// empty.
func (s *Service) Objects(ctx context.Context, database string) (*Objects, error) {
	cluster, err := s.source.cluster(ctx)
	if err != nil {
		return nil, unavailable("the cluster could not be asked", err)
	}
	result := &Objects{Databases: []string{}, Schemas: []string{}, Tables: []Table{}}
	for _, name := range cluster.Databases {
		if name != "template0" {
			result.Databases = append(result.Databases, name)
		}
	}
	if database == "" {
		return result, nil
	}
	if !slices.Contains(result.Databases, database) {
		return nil, fmt.Errorf("database %q: %w", database, ErrNotFound)
	}
	found, err := s.source.database(ctx, database)
	if err != nil {
		return nil, unavailable(fmt.Sprintf("database %q could not be read", database), err)
	}
	for _, schema := range found.Schemas {
		if !strings.HasPrefix(schema, "pg_") && schema != "information_schema" && schema != "gp_toolkit" {
			result.Schemas = append(result.Schemas, schema)
		}
	}
	slices.Sort(result.Schemas)
	for _, relation := range found.Relations {
		result.Tables = append(result.Tables, Table(relation))
	}
	slices.SortFunc(result.Tables, func(a, b Table) int { return strings.Compare(a.String(), b.String()) })
	return result, nil
}

// Detail is one backup.
type Detail struct {
	Backup gp.BackupRecord `json:"backup"`
	// Contents is nil when the table of contents cannot be read.
	Contents *Contents `json:"contents"`
	// Problems are missing files. Unchecked says why the files were not
	// checked.
	Problems  []string `json:"problems"`
	Unchecked string   `json:"unchecked"`
	// NeededBy has the later incremental backups that need this one.
	NeededBy []string `json:"neededBy"`
	// OperationID is empty when the backup was not made here, or long ago.
	OperationID string `json:"operationId"`
}

func (s *Service) find(ctx context.Context, timestamp string) (*restoreFacts, *gp.BackupRecord, error) {
	base, err := s.clusterFacts(ctx)
	if err != nil {
		return nil, nil, err
	}
	f := &restoreFacts{facts: base}
	record := f.record(timestamp)
	if record == nil || !timestampPattern.MatchString(timestamp) {
		return nil, nil, fmt.Errorf("backup %q: %w", timestamp, ErrNotFound)
	}
	return f, record, nil
}

func (s *Service) Detail(ctx context.Context, timestamp string) (*Detail, error) {
	f, record, err := s.find(ctx, timestamp)
	if err != nil {
		return nil, err
	}
	detail := &Detail{Backup: *record, NeededBy: []string{}, Problems: []string{}, OperationID: s.operationOf(timestamp)}
	switch {
	case record.Deleted:
		detail.Unchecked = "the backup was deleted"
	case record.Plugin != "":
		detail.Unchecked = "the files are in the storage of the plugin " + pluginName(record.Plugin)
	case !record.Usable():
		detail.Unchecked = "the backup is not complete"
	default:
		s.checkFiles(ctx, f, record)
		detail.Contents, detail.Unchecked = f.contents, f.unchecked
		detail.Problems = append(detail.Problems, f.problems...)
		for _, timestamp := range record.Needs {
			if needed := f.record(timestamp); needed == nil || !needed.Usable() {
				detail.Problems = append(detail.Problems, "backup "+timestamp+", which this one needs")
			}
		}
	}
	for i := range f.history {
		if !f.history[i].Deleted && slices.Contains(f.history[i].Needs, timestamp) {
			detail.NeededBy = append(detail.NeededBy, f.history[i].Timestamp)
		}
	}
	return detail, nil
}

// Output is what gpbackup wrote about one backup. Empty means not found.
type Output struct {
	Report string `json:"report"`
	Log    string `json:"log"`
}

const (
	maxGpbackupLog = 64 << 20
	maxOutput      = 256 << 10
)

func (s *Service) Output(ctx context.Context, timestamp string) (*Output, error) {
	f, record, err := s.find(ctx, timestamp)
	if err != nil {
		return nil, err
	}
	output := &Output{}
	if l, err := findLayout(f.cluster, record); err == nil {
		output.Report = operations.Redact(readText(l.file(timestamp, "report"), maxOutput))
	}
	if home, err := os.UserHomeDir(); err == nil {
		file := filepath.Join(home, "gpAdminLogs", "gpbackup_"+timestamp[:8]+".log")
		output.Log = operations.Redact(ownLines(readText(file, maxGpbackupLog), timestamp))
	}
	return output, nil
}

// readText returns "" for a file that cannot be read or is too large.
func readText(path string, limit int64) string {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.ToValidUTF8(string(data), "?")
}

var logProcess = regexp.MustCompile(`^\S+ gpbackup:[^ ]*:([0-9]+)-\[`)

// ownLines picks the lines of one run from the log of a day. A line without the
// prefix belongs to the one before.
func ownLines(log, timestamp string) string {
	lines := strings.Split(log, "\n")
	process := ""
	for _, line := range lines {
		if found := logProcess.FindStringSubmatch(line); found != nil && strings.HasSuffix(line, "Backup Timestamp = "+timestamp) {
			process = found[1]
		}
	}
	if process == "" {
		return ""
	}
	var own strings.Builder
	keep := false
	for _, line := range lines {
		if found := logProcess.FindStringSubmatch(line); found != nil {
			keep = found[1] == process
		}
		if keep && line != "" {
			own.WriteString(line + "\n")
		}
	}
	text := own.String()
	if extra := len(text) - maxOutput; extra > 0 {
		text = "[the start is left out]\n" + text[extra+strings.IndexByte(text[extra:], '\n')+1:]
	}
	return text
}
