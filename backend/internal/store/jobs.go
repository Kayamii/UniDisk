package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Work in the background (v1.9.0, UD-071). A job is a row, so it survives a
// restart: whoever runs it holds it for a while (locked_until) and says that
// it's still at it now and then. If it stops doing so, someone else takes over.

func migrateJobs(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		// Times are Unix time in seconds.
		`CREATE TABLE jobs (
			id           INTEGER PRIMARY KEY,
			kind         TEXT    NOT NULL,
			payload      TEXT    NOT NULL DEFAULT '{}', -- JSON
			status       TEXT    NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'failed')),
			attempts     INTEGER NOT NULL DEFAULT 0, -- since it last succeeded
			next_run_at  INTEGER NOT NULL,
			locked_until INTEGER,
			locked_by    TEXT    NOT NULL DEFAULT '', -- which run holds it
			again        INTEGER NOT NULL DEFAULT 0,  -- asked for once more during a run
			last_error   TEXT    NOT NULL DEFAULT '',
			created_at   INTEGER NOT NULL,
			updated_at   INTEGER NOT NULL
		)`,
		// The same work is only queued once.
		`CREATE UNIQUE INDEX ux_jobs_kind ON jobs(kind, payload)`,
		`CREATE INDEX idx_jobs_due ON jobs(status, next_run_at)`,
		// Checks of what's stored; see integrity.go. The content that was found
		// to be another one has the hash changed_hash.
		`ALTER TABLE objects ADD COLUMN check_after INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE objects ADD COLUMN changed_hash TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX idx_objects_check ON objects(account_id, check_after) WHERE owned = 1`,
		`CREATE INDEX idx_objects_problem ON objects(account_id) WHERE status IN ('missing', 'changed')`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// Job is a job that was claimed.
type Job struct {
	ID       int64
	Kind     string
	Payload  string
	Attempts int // this one included
	lock     string
}

// ErrJobLost says that someone else has a job by now, as it wasn't extended in time.
var ErrJobLost = errors.New("the job was taken over")

// EnsureJob adds a job that repeats, or puts right one that's there: due or held
// for longer than it can be, because the clock was wrong, or given up by a
// version that didn't know it.
func (s *Store) EnsureJob(ctx context.Context, kind string, now, first, latest, heldUntil time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO jobs (kind, next_run_at, created_at, updated_at) VALUES (?1, ?2, ?3, ?3)
		ON CONFLICT (kind, payload) DO UPDATE SET next_run_at = MIN(next_run_at, ?4), locked_until = MIN(locked_until, ?5),
			status = CASE status WHEN 'failed' THEN 'queued' ELSE status END
		WHERE next_run_at > ?4 OR locked_until > ?5 OR status = 'failed'`, kind, first.Unix(), now.Unix(), latest.Unix(), heldUntil.Unix())
	return err
}

// Enqueue adds a job to be run once, as soon as possible. The same one that's
// waiting or has failed starts over; one that's running runs once more.
func (s *Store) Enqueue(ctx context.Context, kind, payload string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO jobs (kind, payload, next_run_at, created_at, updated_at) VALUES (?1, ?2, ?3, ?3, ?3)
		ON CONFLICT (kind, payload) DO UPDATE SET again = status = 'running', updated_at = ?3,
			attempts = CASE status WHEN 'running' THEN attempts ELSE 0 END,
			next_run_at = CASE status WHEN 'running' THEN next_run_at ELSE ?3 END,
			status = CASE status WHEN 'running' THEN status ELSE 'queued' END`, kind, payload, now.Unix())
	return err
}

// JobPending reports whether a job is waiting or running.
func (s *Store) JobPending(ctx context.Context, kind, payload string) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM jobs WHERE kind = ? AND payload = ? AND status <> 'failed')`, kind, payload).Scan(&pending)
	return pending, err
}

// ClaimJob takes the job that has been due for longest and holds it until the
// given time, or returns nil. It also takes one whose holder let its time run
// out. lock is what tells this run from others.
func (s *Store) ClaimJob(ctx context.Context, lock string, now, until time.Time) (*Job, error) {
	j := &Job{lock: lock}
	err := s.db.QueryRowContext(ctx, `UPDATE jobs SET status = 'running', attempts = attempts + 1, locked_until = ?2, locked_by = ?3, updated_at = ?1
		WHERE id = (SELECT id FROM (
			SELECT id, next_run_at FROM jobs WHERE status = 'queued' AND next_run_at <= ?1
			UNION ALL
			SELECT id, next_run_at FROM jobs WHERE status = 'running' AND locked_until <= ?1
		) ORDER BY next_run_at, id LIMIT 1)
		RETURNING id, kind, payload, attempts`, now.Unix(), until.Unix(), lock).Scan(&j.ID, &j.Kind, &j.Payload, &j.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// held runs a change to a job, which only counts for the run that holds it.
func (s *Store) held(ctx context.Context, j *Job, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query+` WHERE id = ? AND locked_by = ? AND status = 'running'`, append(args, j.ID, j.lock)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return ErrJobLost
}

// ExtendJob holds a job for longer.
func (s *Store) ExtendJob(ctx context.Context, j *Job, until time.Time) error {
	return s.held(ctx, j, `UPDATE jobs SET locked_until = ?`, until.Unix())
}

// FinishJob removes a job that's done, or queues it if it was asked for once
// more since it started.
func (s *Store) FinishJob(ctx context.Context, j *Job, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM jobs WHERE id = ? AND locked_by = ? AND status = 'running' AND again = 0`, j.ID, j.lock)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return s.RepeatJob(ctx, j, now, now)
}

// RepeatJob queues a job that succeeded again, for now if it was asked for once
// more since it started.
func (s *Store) RepeatJob(ctx context.Context, j *Job, at, now time.Time) error {
	return s.held(ctx, j, `UPDATE jobs SET status = 'queued', attempts = 0, again = 0, next_run_at = CASE again WHEN 1 THEN ? ELSE ? END, locked_by = '', locked_until = NULL, last_error = '', updated_at = ?`,
		now.Unix(), at.Unix(), now.Unix())
}

// RetryJob queues a job again that failed.
func (s *Store) RetryJob(ctx context.Context, j *Job, reason string, at, now time.Time) error {
	return s.held(ctx, j, `UPDATE jobs SET status = 'queued', next_run_at = ?, locked_by = '', locked_until = NULL, last_error = ?, updated_at = ?`,
		at.Unix(), reason, now.Unix())
}

// ReleaseJob gives back a job that a shutdown interrupted. That doesn't count
// as an attempt.
func (s *Store) ReleaseJob(ctx context.Context, j *Job, now time.Time) error {
	return s.held(ctx, j, `UPDATE jobs SET status = 'queued', attempts = MAX(attempts - 1, 0), next_run_at = ?, locked_by = '', locked_until = NULL, updated_at = ?`,
		now.Unix(), now.Unix())
}

// FailJob gives up a job. It stays, with the reason.
func (s *Store) FailJob(ctx context.Context, j *Job, reason string, now time.Time) error {
	return s.held(ctx, j, `UPDATE jobs SET status = 'failed', locked_by = '', locked_until = NULL, last_error = ?, updated_at = ?`, reason, now.Unix())
}
