// Package store keeps Rota's jobs, blocked time, usage readings, feed and
// settings in one SQLite file.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/psardana/rota/internal/model"
)

// ErrNotFound is returned for an unknown id.
var ErrNotFound = errors.New("not found")

// Store is safe for use from several goroutines.
type Store struct {
	db *sql.DB
	mu sync.Mutex // serialises writes; SQLite allows one writer
	// Now is the store's clock for timestamps. The server points it at its
	// own clock, so tests that move time see consistent records.
	Now func() time.Time
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

const schema = `
PRAGMA journal_mode = WAL;
PRAGMA busy_timeout = 5000;
CREATE TABLE IF NOT EXISTS jobs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  tool TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  dir TEXT NOT NULL DEFAULT '',
  priority INTEGER NOT NULL DEFAULT 1,
  cpu REAL NOT NULL DEFAULT 1,
  ram_gb REAL NOT NULL DEFAULT 1,
  gpu REAL NOT NULL DEFAULT 0,
  est_min INTEGER NOT NULL DEFAULT 0,
  usage TEXT NOT NULL DEFAULT '[]',
  triggers TEXT NOT NULL DEFAULT '[]',
  state TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  started_at INTEGER NOT NULL DEFAULT 0,
  last_checkin INTEGER NOT NULL DEFAULT 0,
  finished_at INTEGER NOT NULL DEFAULT 0,
  last_done_at INTEGER NOT NULL DEFAULT 0,
  paused_at INTEGER NOT NULL DEFAULT 0,
  runs INTEGER NOT NULL DEFAULT 0,
  last_result TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS jobs_state ON jobs(state);
CREATE TABLE IF NOT EXISTS blocks (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  label TEXT NOT NULL DEFAULT '',
  start_at INTEGER NOT NULL,
  end_at INTEGER NOT NULL,
  weekly INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS usage_readings (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  tool TEXT NOT NULL,
  pct REAL NOT NULL,
  at INTEGER NOT NULL,
  resets_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  at INTEGER NOT NULL,
  level TEXT NOT NULL,
  kind TEXT NOT NULL,
  job_id INTEGER NOT NULL DEFAULT 0,
  text TEXT NOT NULL,
  read INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS events_at ON events(at);
CREATE TABLE IF NOT EXISTS projects (
  name TEXT PRIMARY KEY,
  dir TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settings (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  body TEXT NOT NULL
);
`

// Open opens (and creates) the database at path.
func Open(path string) (*Store, error) {
	db, err := sql.Open(driverName, path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("prepare database: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("update database: %w", err)
	}
	return &Store{db: db}, nil
}

// migrate adds columns that later versions introduced.
func migrate(db *sql.DB) error {
	have := map[string]bool{}
	rows, err := db.Query(`PRAGMA table_info(jobs)`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var cid, notnull, pk int
		var name, typ string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		have[name] = true
	}
	rows.Close()
	for col, def := range map[string]string{
		"project": "TEXT NOT NULL DEFAULT ''",
		"planned": "INTEGER NOT NULL DEFAULT 0",
		"enforce": "TEXT NOT NULL DEFAULT ''",
		"needs":   "TEXT NOT NULL DEFAULT ''",
		"holder":  "TEXT NOT NULL DEFAULT ''",
	} {
		if !have[col] {
			if _, err := db.Exec("ALTER TABLE jobs ADD COLUMN " + col + " " + def); err != nil {
				return err
			}
		}
	}
	return forgetHookProjects(db)
}

// forgetHookProjects runs once: earlier versions listed every folder an agent
// session worked in as a project, which then asked for a week plan.
func forgetHookProjects(db *sql.DB) error {
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil || v >= 1 {
		return err
	}
	if _, err := db.Exec(`DELETE FROM projects
WHERE name IN (SELECT project FROM jobs WHERE ` + hookJob + `)
AND name NOT IN (SELECT project FROM jobs WHERE NOT ` + hookJob + `)`); err != nil {
		return err
	}
	_, err := db.Exec(`PRAGMA user_version = 1`)
	return err
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func ts(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func tm(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.UnixMilli(v)
}

const jobCols = `id, name, tool, kind, detail, dir, project, planned, priority, cpu, ram_gb, gpu, est_min, usage, triggers, state,
created_at, updated_at, started_at, last_checkin, finished_at, last_done_at, paused_at, runs, last_result, enforce, needs, holder`

type scanner interface{ Scan(...any) error }

func scanJob(r scanner) (model.Job, error) {
	var j model.Job
	var usage, triggers, enforce, needs, holder string
	var c, u, s, lc, f, ld, p int64
	err := r.Scan(&j.ID, &j.Name, &j.Tool, &j.Kind, &j.Detail, &j.Dir, &j.Project, &j.Planned, &j.Priority, &j.CPU, &j.RAMGB, &j.GPU,
		&j.EstMin, &usage, &triggers, &j.State, &c, &u, &s, &lc, &f, &ld, &p, &j.Runs, &j.LastResult, &enforce, &needs, &holder)
	if err != nil {
		return j, err
	}
	_ = json.Unmarshal([]byte(usage), &j.Usage)
	_ = json.Unmarshal([]byte(triggers), &j.Triggers)
	if needs != "" {
		_ = json.Unmarshal([]byte(needs), &j.Needs)
	}
	if enforce != "" {
		j.Enforce = &model.Enforcement{}
		_ = json.Unmarshal([]byte(enforce), j.Enforce)
	}
	if holder != "" {
		j.Holder = &model.Holder{}
		_ = json.Unmarshal([]byte(holder), j.Holder)
	}
	j.CreatedAt, j.UpdatedAt, j.StartedAt, j.LastCheckin = tm(c), tm(u), tm(s), tm(lc)
	j.FinishedAt, j.LastDoneAt, j.PausedAt = tm(f), tm(ld), tm(p)
	return j, nil
}

// AddJob stores a new job and returns it with its id.
func (s *Store) AddJob(j model.Job) (model.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	j.CreatedAt, j.UpdatedAt = now, now
	if j.State == "" {
		j.State = model.StateWaiting
	}
	usage, _ := json.Marshal(nonNil(j.Usage))
	triggers, _ := json.Marshal(nonNilT(j.Triggers))
	res, err := s.db.Exec(`INSERT INTO jobs (name, tool, kind, detail, dir, project, planned, priority, cpu, ram_gb, gpu, est_min, usage, triggers, state, created_at, updated_at, enforce, needs, holder)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, j.Name, j.Tool, j.Kind, j.Detail, j.Dir, j.Project, j.Planned, j.Priority, j.CPU, j.RAMGB, j.GPU, j.EstMin,
		string(usage), string(triggers), j.State, ts(now), ts(now), enforceJSON(j.Enforce), needsJSON(j.Needs), holderJSON(j.Holder))
	if err != nil {
		return j, err
	}
	j.ID, _ = res.LastInsertId()
	return j, nil
}

func nonNil(u []model.UsageEstimate) []model.UsageEstimate {
	if u == nil {
		return []model.UsageEstimate{}
	}
	return u
}

func needsJSON(n []string) string {
	if len(n) == 0 {
		return ""
	}
	b, _ := json.Marshal(n)
	return string(b)
}

func holderJSON(h *model.Holder) string {
	if h == nil {
		return ""
	}
	b, _ := json.Marshal(h)
	return string(b)
}

func enforceJSON(e *model.Enforcement) string {
	if e == nil {
		return ""
	}
	b, _ := json.Marshal(e)
	return string(b)
}

func nonNilT(t []model.Trigger) []model.Trigger {
	if t == nil {
		return []model.Trigger{}
	}
	return t
}

// SaveJob writes every field of an existing job.
func (s *Store) SaveJob(j model.Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.UpdatedAt = s.now()
	usage, _ := json.Marshal(nonNil(j.Usage))
	triggers, _ := json.Marshal(nonNilT(j.Triggers))
	res, err := s.db.Exec(`UPDATE jobs SET name=?, tool=?, kind=?, detail=?, dir=?, project=?, planned=?, priority=?, cpu=?, ram_gb=?, gpu=?, est_min=?,
usage=?, triggers=?, state=?, updated_at=?, started_at=?, last_checkin=?, finished_at=?, last_done_at=?, paused_at=?, runs=?, last_result=?, enforce=?, needs=?, holder=?
WHERE id=?`, j.Name, j.Tool, j.Kind, j.Detail, j.Dir, j.Project, j.Planned, j.Priority, j.CPU, j.RAMGB, j.GPU, j.EstMin, string(usage), string(triggers),
		j.State, ts(j.UpdatedAt), ts(j.StartedAt), ts(j.LastCheckin), ts(j.FinishedAt), ts(j.LastDoneAt), ts(j.PausedAt), j.Runs, j.LastResult, enforceJSON(j.Enforce), needsJSON(j.Needs), holderJSON(j.Holder), j.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Job reads one job.
func (s *Store) Job(id int64) (model.Job, error) {
	j, err := scanJob(s.db.QueryRow(`SELECT `+jobCols+` FROM jobs WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return j, ErrNotFound
	}
	return j, err
}

// Jobs lists jobs. With active set, only waiting, running and paused ones;
// otherwise also the finished ones that have not been pruned yet.
func (s *Store) Jobs(active bool) ([]model.Job, error) {
	q := `SELECT ` + jobCols + ` FROM jobs`
	if active {
		q += ` WHERE state IN ('waiting','running','paused')`
	}
	q += ` ORDER BY id`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Prune deletes finished jobs last changed before the cutoff, and older
// activity. It returns how many of each it deleted.
func (s *Store) Prune(before time.Time) (jobs, events int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM jobs WHERE state NOT IN ('waiting','running','paused') AND updated_at < ?`, ts(before))
	if err != nil {
		return 0, 0, err
	}
	jobs, _ = res.RowsAffected()
	res, err = s.db.Exec(`DELETE FROM events WHERE at < ?`, ts(before))
	if err != nil {
		return jobs, 0, err
	}
	events, _ = res.RowsAffected()
	return jobs, events, nil
}

// AddBlock stores blocked time.
func (s *Store) AddBlock(b model.Block) (model.Block, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b.CreatedAt = s.now()
	res, err := s.db.Exec(`INSERT INTO blocks (label, start_at, end_at, weekly, created_at) VALUES (?,?,?,?,?)`,
		b.Label, ts(b.Start), ts(b.End), b.Weekly, ts(b.CreatedAt))
	if err != nil {
		return b, err
	}
	b.ID, _ = res.LastInsertId()
	return b, nil
}

// SaveBlock updates blocked time.
func (s *Store) SaveBlock(b model.Block) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE blocks SET label=?, start_at=?, end_at=?, weekly=? WHERE id=?`, b.Label, ts(b.Start), ts(b.End), b.Weekly, b.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteBlock removes blocked time.
func (s *Store) DeleteBlock(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM blocks WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Blocks lists blocked time that still matters: weekly ones, and one-off ones not yet over.
func (s *Store) Blocks() ([]model.Block, error) {
	rows, err := s.db.Query(`SELECT id, label, start_at, end_at, weekly, created_at FROM blocks WHERE weekly = 1 OR end_at >= ? ORDER BY start_at`,
		ts(s.now().Add(-24*time.Hour)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Block
	for rows.Next() {
		var b model.Block
		var st, en, cr int64
		if err := rows.Scan(&b.ID, &b.Label, &st, &en, &b.Weekly, &cr); err != nil {
			return nil, err
		}
		b.Start, b.End, b.CreatedAt = tm(st), tm(en), tm(cr)
		out = append(out, b)
	}
	return out, rows.Err()
}

// AddUsage records a reading of a tool's usage limit.
func (s *Store) AddUsage(r model.UsageReading) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO usage_readings (tool, pct, at, resets_at) VALUES (?,?,?,?)`, strings.ToLower(r.Tool), r.Pct, ts(r.At), ts(r.ResetsAt))
	return err
}

// Usage returns the latest reading for each tool.
func (s *Store) Usage() ([]model.UsageReading, error) {
	rows, err := s.db.Query(`SELECT tool, pct, at, resets_at FROM usage_readings u
WHERE at = (SELECT MAX(at) FROM usage_readings v WHERE v.tool = u.tool) ORDER BY tool`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.UsageReading
	for rows.Next() {
		var r model.UsageReading
		var at, rs int64
		if err := rows.Scan(&r.Tool, &r.Pct, &at, &rs); err != nil {
			return nil, err
		}
		r.At, r.ResetsAt = tm(at), tm(rs)
		out = append(out, r)
	}
	return out, rows.Err()
}

// AddEvent appends to the feed.
func (s *Store) AddEvent(e model.Event) (model.Event, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.At.IsZero() {
		e.At = s.now()
	}
	if e.Level == "" {
		e.Level = "info"
	}
	res, err := s.db.Exec(`INSERT INTO events (at, level, kind, job_id, text) VALUES (?,?,?,?,?)`, ts(e.At), e.Level, e.Kind, e.JobID, e.Text)
	if err != nil {
		return e, err
	}
	e.ID, _ = res.LastInsertId()
	return e, nil
}

// hookJob matches the jobs that agent hooks make; see model.Job.FromHooks.
const hookJob = `(jobs.kind = 'session' OR jobs.enforce LIKE '%"parentJob":%')`

// shortJob matches jobs that ran once, went well and took under a minute.
const shortJob = `(jobs.state = 'done' AND jobs.runs = 1 AND jobs.started_at > 0 AND jobs.finished_at - jobs.started_at < 60000)`

// Events lists the feed, newest first. after > 0 returns only newer events.
// What happened to jobs made by agent hooks is left out, unless the person
// has to know about it (kind model.EventNeedsYou). A short job keeps only its
// finished line.
func (s *Store) Events(limit int, after int64) ([]model.Event, error) {
	rows, err := s.db.Query(`SELECT id, at, level, kind, job_id, text, read FROM events
WHERE id > ? AND (kind = ? OR NOT EXISTS (SELECT 1 FROM jobs WHERE jobs.id = events.job_id AND `+hookJob+`))
AND NOT (level = 'info' AND kind IN ('announced', 'go', 'enforce') AND EXISTS (SELECT 1 FROM jobs WHERE jobs.id = events.job_id AND `+shortJob+`))
ORDER BY id DESC LIMIT ?`, after, model.EventNeedsYou, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Event
	for rows.Next() {
		var e model.Event
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Level, &e.Kind, &e.JobID, &e.Text, &e.Read); err != nil {
			return nil, err
		}
		e.At = tm(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// MarkRead marks every event up to id as read.
func (s *Store) MarkRead(upTo int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE events SET read = 1 WHERE id <= ?`, upTo)
	return err
}

// Settings reads the settings, filling in defaults.
func (s *Store) Settings() (model.Settings, error) {
	set := model.DefaultSettings()
	var body string
	err := s.db.QueryRow(`SELECT body FROM settings WHERE id = 1`).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return set, nil
	}
	if err != nil {
		return set, err
	}
	if err := json.Unmarshal([]byte(body), &set); err != nil {
		return model.DefaultSettings(), nil
	}
	if set.LimitWindows == nil {
		set.LimitWindows = model.DefaultSettings().LimitWindows
	}
	if set.Enforce.Group == "" {
		set.Enforce = model.DefaultEnforceSettings()
	}
	return set, nil
}

// SaveSettings replaces the settings.
func (s *Store) SaveSettings(set model.Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := json.Marshal(set)
	_, err := s.db.Exec(`INSERT INTO settings (id, body) VALUES (1, ?) ON CONFLICT(id) DO UPDATE SET body = excluded.body`, string(body))
	return err
}

// EnsureProject registers a project the first time it is named.
func (s *Store) EnsureProject(name, dir string) error {
	if name == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO projects (name, dir, created_at) VALUES (?,?,?) ON CONFLICT(name) DO UPDATE SET dir = CASE WHEN projects.dir = '' THEN excluded.dir ELSE projects.dir END`,
		name, dir, ts(s.now()))
	return err
}

// RemoveProject forgets a project. Its jobs stay.
func (s *Store) RemoveProject(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM projects WHERE name = ?`, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Projects lists the known projects by name.
func (s *Store) Projects() ([]model.Project, error) {
	rows, err := s.db.Query(`SELECT name, dir, created_at FROM projects ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Project
	for rows.Next() {
		var p model.Project
		var c int64
		if err := rows.Scan(&p.Name, &p.Dir, &c); err != nil {
			return nil, err
		}
		p.CreatedAt = tm(c)
		out = append(out, p)
	}
	return out, rows.Err()
}
