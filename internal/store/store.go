// Package store keeps bundles on disk so they survive restarts and power
// loss (ADR 0005), plus the inbox of payloads delivered to this node.
//
// It knows nothing about cryptography: callers verify bundles first and pass
// in the metadata the store needs to order and expire them.
package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Errors returned by the store; match them with errors.Is.
var (
	ErrNotFound = errors.New("store: not found")
	// ErrFull means the store is full and the new bundle ranks lowest of all,
	// so admitting it would evict something more important.
	ErrFull = errors.New("store: full, bundle ranks lowest")
)

// Meta is what the store needs to know about a bundle.
type Meta struct {
	ID          []byte
	Priority    int32 // dtnpb.Priority; higher is more important
	Created     time.Time
	Expires     time.Time
	Destination []byte
	// Copies is this node's Spray-and-Wait copy budget for the bundle; 0 when
	// the router does not count copies (ADR 0009).
	Copies uint32
}

// Entry is a stored bundle's metadata as listed by Bundles.
type Entry struct {
	Meta
	Received time.Time
	Size     int
}

// Message is a payload delivered to this node.
type Message struct {
	ID       []byte
	Source   []byte
	Priority int32
	Created  time.Time
	Received time.Time
	Payload  []byte
}

// Limits bound the store. Zero means unlimited.
type Limits struct {
	MaxBundles int
	MaxBytes   int64
}

// Stats summarizes the store.
type Stats struct {
	Bundles    int
	Bytes      int64
	ByPriority map[int32]int
	Inbox      int
	Receipts   int
}

// PutResult reports what Put did.
type PutResult struct {
	Stored  bool     // false if the ID was already stored
	Evicted [][]byte // IDs evicted to make room, lowest rank first
}

// Store is the interface the daemon uses, so the engine can be swapped (ADR 0005).
type Store interface {
	Put(ctx context.Context, m Meta, data []byte, now time.Time) (PutResult, error)
	Get(ctx context.Context, id []byte) ([]byte, error)
	Entry(ctx context.Context, id []byte) (Entry, error)
	UpdateCopies(ctx context.Context, id []byte, f func(uint32) uint32) error
	Has(ctx context.Context, id []byte) (bool, error)
	Unknown(ctx context.Context, ids [][]byte) ([][]byte, error)
	IDs(ctx context.Context) ([][]byte, error)
	Digest(ctx context.Context) ([]byte, error)
	Bundles(ctx context.Context) ([]Entry, error)
	Delete(ctx context.Context, id []byte) error
	DeleteExpired(ctx context.Context, now time.Time) (int, error)
	Deliver(ctx context.Context, m Message) (bool, error)
	PutReceipt(ctx context.Context, bundleID, data []byte, expires time.Time) (bool, error)
	Receipts(ctx context.Context, ids [][]byte) (map[string][]byte, error)
	Inbox(ctx context.Context) ([]Message, error)
	Stats(ctx context.Context) (Stats, error)
	Close() error
}

// SQLite is the Store backed by one SQLite file.
type SQLite struct {
	db     *sql.DB
	limits Limits
}

var _ Store = (*SQLite)(nil)

// Schema history: 1 = Phase 1; 2 = bundles.copies and the receipts table (Phase 3).
const schemaVersion = 2

// setSchemaVersion is a literal (PRAGMA cannot take bound parameters).
const setSchemaVersion = "PRAGMA user_version = 2"

// Pragmas applied to the connection. FULL is deliberate: phones lose power
// (dead batteries), and with synchronous=NORMAL in WAL mode a committed
// transaction can roll back after a power loss. FULL syncs the WAL after
// every commit. See ADR 0005.
var pragmas = []string{
	"PRAGMA journal_mode = WAL",
	"PRAGMA synchronous = FULL",
	"PRAGMA busy_timeout = 5000",
}

const schema = `
CREATE TABLE IF NOT EXISTS bundles (
	id          BLOB PRIMARY KEY,
	priority    INTEGER NOT NULL,
	created_ms  INTEGER NOT NULL,
	expires_ms  INTEGER NOT NULL,
	received_ms INTEGER NOT NULL,
	destination BLOB NOT NULL,
	size        INTEGER NOT NULL,
	data        BLOB NOT NULL,
	copies      INTEGER NOT NULL DEFAULT 0
);
-- Eviction picks the lowest priority, then the oldest.
CREATE INDEX IF NOT EXISTS bundles_rank ON bundles (priority, created_ms);
CREATE INDEX IF NOT EXISTS bundles_expiry ON bundles (expires_ms);
CREATE TABLE IF NOT EXISTS inbox (
	id          BLOB PRIMARY KEY,
	source      BLOB NOT NULL,
	priority    INTEGER NOT NULL,
	created_ms  INTEGER NOT NULL,
	received_ms INTEGER NOT NULL,
	payload     BLOB NOT NULL
);
-- Delivery receipts (ADR 0011), kept until the bundle they name would expire.
CREATE TABLE IF NOT EXISTS receipts (
	bundle_id  BLOB PRIMARY KEY,
	expires_ms INTEGER NOT NULL,
	data       BLOB NOT NULL
);
CREATE INDEX IF NOT EXISTS receipts_expiry ON receipts (expires_ms);
`

// migrations[v] upgrades a database at schema version v to v+1. CREATE TABLE
// IF NOT EXISTS in schema covers new tables; migrations change existing ones.
var migrations = map[int]string{
	1: `ALTER TABLE bundles ADD COLUMN copies INTEGER NOT NULL DEFAULT 0`,
}

// Open opens (or creates) the store at path.
func Open(path string, limits Limits) (*SQLite, error) {
	db, err := sql.Open(driverName, path)
	if err != nil {
		return nil, fmt.Errorf("store: open %s: %w", path, err)
	}
	// One connection: SQLite allows a single writer anyway, this serializes
	// all access without SQLITE_BUSY errors, and per-connection pragmas
	// (synchronous) cannot be lost on a second connection.
	db.SetMaxOpenConns(1)
	s := &SQLite{db: db, limits: limits}
	if err := s.init(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLite) init(ctx context.Context) error {
	for _, p := range pragmas {
		if _, err := s.db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("store: %s: %w", p, err)
		}
	}
	// Check instead of trusting the driver: these are the durability guarantees.
	var mode string
	var sync int
	if err := s.db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return fmt.Errorf("store: read journal_mode: %w", err)
	}
	if err := s.db.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync); err != nil {
		return fmt.Errorf("store: read synchronous: %w", err)
	}
	if mode != "wal" || sync != 2 {
		return fmt.Errorf("store: journal_mode=%s synchronous=%d, want wal and 2 (FULL)", mode, sync)
	}

	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fmt.Errorf("store: read schema version: %w", err)
	}
	if version > schemaVersion {
		return fmt.Errorf("store: database schema v%d is newer than this dtnd (v%d)", version, schemaVersion)
	}
	// Upgrade, create and stamp in one transaction: a crash midway leaves
	// the old schema, never a half-migrated one.
	return s.tx(ctx, func(tx *sql.Tx) error {
		for v := version; v >= 1 && v < schemaVersion; v++ {
			if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
				return fmt.Errorf("store: migrate schema v%d to v%d: %w", v, v+1, err)
			}
		}
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return fmt.Errorf("store: create schema: %w", err)
		}
		if _, err := tx.ExecContext(ctx, setSchemaVersion); err != nil {
			return fmt.Errorf("store: set schema version: %w", err)
		}
		return nil
	})
}

// Close closes the database.
func (s *SQLite) Close() error { return s.db.Close() }

// Put stores a bundle. If the store is over its limits afterwards, it evicts
// the lowest-ranked bundles (priority ascending, then creation time
// ascending). If the new bundle itself ranks lowest, nothing changes and
// Put returns ErrFull.
func (s *SQLite) Put(ctx context.Context, m Meta, data []byte, now time.Time) (PutResult, error) {
	var res PutResult
	err := s.tx(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO bundles
			(id, priority, created_ms, expires_ms, received_ms, destination, size, data, copies)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.ID, m.Priority, m.Created.UnixMilli(), m.Expires.UnixMilli(), now.UnixMilli(), m.Destination, len(data), data, m.Copies)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return nil // duplicate
		}
		res.Stored = true
		for {
			over, err := s.overLimits(ctx, tx)
			if err != nil || !over {
				return err
			}
			var victim []byte
			err = tx.QueryRowContext(ctx,
				`SELECT id FROM bundles ORDER BY priority ASC, created_ms ASC, id ASC LIMIT 1`).Scan(&victim)
			if err != nil {
				return err
			}
			if string(victim) == string(m.ID) {
				res = PutResult{}
				return ErrFull // rolls back the insert and any evictions
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM bundles WHERE id = ?`, victim); err != nil {
				return err
			}
			res.Evicted = append(res.Evicted, victim)
		}
	})
	if err != nil {
		return PutResult{}, err
	}
	return res, nil
}

func (s *SQLite) overLimits(ctx context.Context, tx *sql.Tx) (bool, error) {
	if s.limits.MaxBundles == 0 && s.limits.MaxBytes == 0 {
		return false, nil
	}
	var n int
	var bytes int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(size), 0) FROM bundles`).Scan(&n, &bytes); err != nil {
		return false, err
	}
	return (s.limits.MaxBundles > 0 && n > s.limits.MaxBundles) ||
		(s.limits.MaxBytes > 0 && bytes > s.limits.MaxBytes), nil
}

// Get returns a stored bundle's bytes.
func (s *SQLite) Get(ctx context.Context, id []byte) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, `SELECT data FROM bundles WHERE id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return data, err
}

// Entry returns a stored bundle's metadata.
func (s *SQLite) Entry(ctx context.Context, id []byte) (Entry, error) {
	var e Entry
	var c, x, r int64
	err := s.db.QueryRowContext(ctx, `SELECT id, priority, created_ms, expires_ms, received_ms, destination, size, copies
		FROM bundles WHERE id = ?`, id).Scan(&e.ID, &e.Priority, &c, &x, &r, &e.Destination, &e.Size, &e.Copies)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, err
	}
	e.Created, e.Expires, e.Received = time.UnixMilli(c), time.UnixMilli(x), time.UnixMilli(r)
	return e, nil
}

// UpdateCopies replaces a bundle's copy budget with f(current), atomically:
// two sessions splitting the same bundle's copies cannot both read the old
// value. f runs once, inside the transaction. ErrNotFound if the bundle is gone.
func (s *SQLite) UpdateCopies(ctx context.Context, id []byte, f func(uint32) uint32) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		var cur uint32
		err := tx.QueryRowContext(ctx, `SELECT copies FROM bundles WHERE id = ?`, id).Scan(&cur)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if next := f(cur); next != cur {
			_, err = tx.ExecContext(ctx, `UPDATE bundles SET copies = ? WHERE id = ?`, next, id)
		}
		return err
	})
}

// PutReceipt stores a delivery receipt until expires. It returns false if a
// receipt for that bundle was already stored.
func (s *SQLite) PutReceipt(ctx context.Context, bundleID, data []byte, expires time.Time) (bool, error) {
	r, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO receipts (bundle_id, expires_ms, data) VALUES (?, ?, ?)`,
		bundleID, expires.UnixMilli(), data)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// Receipts returns the stored receipts for those of ids that have one,
// keyed by string(bundle ID).
func (s *SQLite) Receipts(ctx context.Context, ids [][]byte) (map[string][]byte, error) {
	out := map[string][]byte{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT bundle_id, data FROM receipts WHERE bundle_id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...) //nolint:gosec // only "?" placeholders are joined; values are bound
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, data []byte
		if err := rows.Scan(&id, &data); err != nil {
			return nil, err
		}
		out[string(id)] = data
	}
	return out, rows.Err()
}

// Has reports whether a bundle is stored.
func (s *SQLite) Has(ctx context.Context, id []byte) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM bundles WHERE id = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// Unknown returns the IDs in ids that are not stored, not delivered here and
// not covered by a delivery receipt, in their original order. A node never
// asks a neighbour for a bundle it knows, so a delivered bundle is not pulled
// in again by every relay that still carries a copy. One query answers a
// whole Summary.
func (s *SQLite) Unknown(ctx context.Context, ids [][]byte) ([][]byte, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	in := "?" + strings.Repeat(",?", len(ids)-1)
	args := make([]any, 0, 3*len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, append(args, args...)...)
	// Only "?" placeholders are joined into the query; the values are bound.
	q := `SELECT id FROM bundles WHERE id IN (` + in + `) UNION SELECT id FROM inbox WHERE id IN (` + in + `)` + //nolint:gosec // see above
		` UNION SELECT bundle_id FROM receipts WHERE bundle_id IN (` + in + `)`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	known := map[string]bool{}
	for rows.Next() {
		var id []byte
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		known[string(id)] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out [][]byte
	for _, id := range ids {
		if !known[string(id)] {
			out = append(out, id)
		}
	}
	return out, nil
}

// DigestSize is the length of Digest's result (Beacon.store_digest).
const DigestSize = 8

// Digest returns an 8-byte digest of the set of stored bundle IDs: the first
// bytes of SHA-256 over the IDs in ascending order. Equal sets give equal
// digests, so a neighbour can tell the store changed without a summary.
func (s *SQLite) Digest(ctx context.Context) ([]byte, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM bundles ORDER BY id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	h := sha256.New()
	for rows.Next() {
		var id []byte
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		h.Write(id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return h.Sum(nil)[:DigestSize], nil
}

// IDs lists stored bundle IDs in offer order: highest priority first, then
// oldest first (ADR 0009). This is the summary vector.
func (s *SQLite) IDs(ctx context.Context) ([][]byte, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM bundles ORDER BY priority DESC, created_ms ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var id []byte
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Bundles lists metadata of all stored bundles in offer order.
func (s *SQLite) Bundles(ctx context.Context) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, priority, created_ms, expires_ms, received_ms, destination, size, copies
		FROM bundles ORDER BY priority DESC, created_ms ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var c, x, r int64
		if err := rows.Scan(&e.ID, &e.Priority, &c, &x, &r, &e.Destination, &e.Size, &e.Copies); err != nil {
			return nil, err
		}
		e.Created, e.Expires, e.Received = time.UnixMilli(c), time.UnixMilli(x), time.UnixMilli(r)
		out = append(out, e)
	}
	return out, rows.Err()
}

// Delete removes a bundle; deleting a missing bundle is not an error.
func (s *SQLite) Delete(ctx context.Context, id []byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM bundles WHERE id = ?`, id)
	return err
}

// DeleteExpired removes bundles whose lifetime ended at or before now, and
// receipts for bundles that would have. It returns the number of bundles.
func (s *SQLite) DeleteExpired(ctx context.Context, now time.Time) (int, error) {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM receipts WHERE expires_ms <= ?`, now.UnixMilli()); err != nil {
		return 0, err
	}
	r, err := s.db.ExecContext(ctx, `DELETE FROM bundles WHERE expires_ms <= ?`, now.UnixMilli())
	if err != nil {
		return 0, err
	}
	n, err := r.RowsAffected()
	return int(n), err //nolint:gosec // a row count fits in int
}

// Deliver records a payload addressed to this node. It returns false if the
// bundle was already delivered, which makes duplicate deliveries harmless.
func (s *SQLite) Deliver(ctx context.Context, m Message) (bool, error) {
	r, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO inbox
		(id, source, priority, created_ms, received_ms, payload) VALUES (?, ?, ?, ?, ?, ?)`,
		m.ID, m.Source, m.Priority, m.Created.UnixMilli(), m.Received.UnixMilli(), m.Payload)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// Inbox lists delivered messages, newest first.
func (s *SQLite) Inbox(ctx context.Context) ([]Message, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, source, priority, created_ms, received_ms, payload
		FROM inbox ORDER BY received_ms DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		var m Message
		var c, r int64
		if err := rows.Scan(&m.ID, &m.Source, &m.Priority, &c, &r, &m.Payload); err != nil {
			return nil, err
		}
		m.Created, m.Received = time.UnixMilli(c), time.UnixMilli(r)
		out = append(out, m)
	}
	return out, rows.Err()
}

// Stats summarizes the store.
func (s *SQLite) Stats(ctx context.Context) (Stats, error) {
	st := Stats{ByPriority: map[int32]int{}}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(size), 0) FROM bundles`).Scan(&st.Bundles, &st.Bytes); err != nil {
		return st, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM inbox`).Scan(&st.Inbox); err != nil {
		return st, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM receipts`).Scan(&st.Receipts); err != nil {
		return st, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT priority, count(*) FROM bundles GROUP BY priority`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var p int32
		var n int
		if err := rows.Scan(&p, &n); err != nil {
			return st, err
		}
		st.ByPriority[p] = n
	}
	return st, rows.Err()
}

func (s *SQLite) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
