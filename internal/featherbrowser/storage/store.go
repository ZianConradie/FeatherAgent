// Package storage provides bounded, transactional local cache and revision storage.
package storage

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"modernc.org/sqlite"
)

var (
	ErrNotFound   = errors.New("stored record not found")
	ErrCorrupt    = errors.New("storage integrity check failed")
	ErrLimit      = errors.New("storage limit exceeded")
	ErrSuperseded = errors.New("storage changed during operation")
)

const MaxRecordBytes = 32 << 20
const schemaVersion = 2

// Wall clocks can have coarse resolution or move backwards. Advance the
// access order inside SQLite's write transaction, including across processes.
const nextTouch = "(SELECT coalesce(max(touched),0)+1 FROM entries)"

type Options struct {
	Dir        string
	MaxBytes   int64
	MaxEntries int
	Revisions  int
}
type Store struct {
	db     *sql.DB
	anchor *sql.Conn
	opts   Options
}
type Record struct {
	Kind     string
	Key      string
	Revision string
	Data     []byte
	Text     string
	Expires  time.Time
	Updated  time.Time
}
type Stats struct {
	Entries int64 `json:"entries"`
	Bytes   int64 `json:"bytes"`
}
type Match struct {
	Key      string `json:"key"`
	Revision string `json:"revision"`
	Text     string `json:"text"`
}

func Open(ctx context.Context, opts Options) (*Store, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	for attempt := 0; ; attempt++ {
		s, err := openOnce(ctx, opts)
		var se *sqlite.Error
		if err == nil || !errors.As(err, &se) || (se.Code()&255 != 5 && se.Code()&255 != 6) || attempt >= 20 {
			return s, err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 5 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
func openOnce(ctx context.Context, opts Options) (*Store, error) {
	if ctx == nil {
		return nil, errors.New("nil context")
	}
	if opts.MaxBytes <= 0 || opts.MaxEntries <= 0 || opts.Revisions <= 0 || opts.MaxBytes > 1<<40 || opts.MaxEntries > 1000000 || opts.Revisions > 1000 {
		return nil, ErrLimit
	}
	var dsn string
	if opts.Dir == "" {
		// A single connection owns this private in-memory database.
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return nil, err
		}
		dsn = "file:feather-" + hex.EncodeToString(id[:]) + "?mode=memory&cache=shared&_txlock=immediate&_pragma=temp_store(MEMORY)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	} else {
		if err := os.MkdirAll(opts.Dir, 0700); err != nil {
			return nil, err
		}
		info, err := os.Lstat(opts.Dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New("storage directory must be a real directory")
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0022 != 0 {
			return nil, errors.New("storage directory must not be group- or world-writable")
		}
		path, err := filepath.Abs(filepath.Join(opts.Dir, "storage.sqlite"))
		if err != nil {
			return nil, err
		}
		// SQLite also opens these adjacent files. Reject links and unsafe
		// permissions before handing their paths to the driver.
		for _, candidate := range []string{path, path + "-wal", path + "-shm", path + "-journal"} {
			info, err := os.Lstat(candidate)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, errors.New("storage files must be regular files")
			}
			if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
				return nil, errors.New("storage files must have private permissions")
			}
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		if err = f.Close(); err != nil {
			return nil, err
		}
		slash := filepath.ToSlash(path)
		if strings.HasPrefix(slash, "//") {
			return nil, errors.New("storage requires a local filesystem path")
		}
		if !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		u := url.URL{Scheme: "file", Path: slash}
		q := u.Query()
		q.Set("_txlock", "immediate")
		for _, p := range []string{"temp_store(MEMORY)", "foreign_keys(1)", "busy_timeout(5000)", "synchronous(FULL)"} {
			q.Add("_pragma", p)
		}
		u.RawQuery = q.Encode()
		dsn = u.String()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Serialize access in this process; SQLite coordinates separate processes.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	s := &Store{db: db, opts: opts}
	fail := func(err error) (*Store, error) {
		if s.anchor != nil {
			s.anchor.Close()
		}
		db.Close()
		return nil, err
	}
	if opts.Dir == "" {
		db.SetMaxOpenConns(2)
		s.anchor, err = db.Conn(ctx)
		if err != nil {
			return fail(err)
		}
	}
	for _, stmt := range []string{"PRAGMA busy_timeout=5000", "PRAGMA foreign_keys=ON", "PRAGMA synchronous=FULL", "PRAGMA journal_size_limit=16777216"} {
		if _, err = db.ExecContext(ctx, stmt); err != nil {
			return fail(err)
		}
	}
	// Refuse unrelated or newer databases before changing journal mode.
	var existingVersion, objects int
	if err = db.QueryRowContext(ctx, `SELECT (SELECT user_version FROM pragma_user_version),count(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'`).Scan(&existingVersion, &objects); err != nil {
		return fail(err)
	}
	if existingVersion > schemaVersion || (existingVersion == 0 && objects != 0) {
		return fail(fmt.Errorf("unsupported storage schema %d with %d objects", existingVersion, objects))
	}
	if opts.Dir != "" {
		var mode string
		if err = db.QueryRowContext(ctx, "PRAGMA journal_mode=WAL").Scan(&mode); err != nil || mode != "wal" {
			return fail(fmt.Errorf("enable WAL: %s: %w", mode, err))
		}
	}
	var pageSize int64
	if err = db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&pageSize); err != nil {
		return fail(err)
	}
	// Bound database growth as well as logical payloads, allowing index overhead.
	pages := opts.MaxBytes/pageSize*4 + 1024
	if pages < 1024 {
		pages = 1024
	}
	if _, err = db.ExecContext(ctx, fmt.Sprintf("PRAGMA max_page_count=%d", pages)); err != nil {
		return fail(err)
	}
	var check string
	if err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); err != nil || check != "ok" {
		return fail(fmt.Errorf("%w: %s: %v", ErrCorrupt, check, err))
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		tx.Rollback()
		return fail(err)
	}
	if version > schemaVersion {
		tx.Rollback()
		return fail(fmt.Errorf("unsupported storage schema %d", version))
	}
	if version == 0 {
		var count int
		if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'").Scan(&count); err != nil {
			tx.Rollback()
			return fail(err)
		}
		if count != 0 {
			tx.Rollback()
			return fail(errors.New("refusing to initialize nonempty unversioned database"))
		}
		for _, stmt := range []string{
			`CREATE TABLE entries (id INTEGER PRIMARY KEY, kind TEXT NOT NULL, key TEXT NOT NULL, revision TEXT NOT NULL, payload BLOB NOT NULL, digest TEXT NOT NULL, text TEXT NOT NULL, size INTEGER NOT NULL, expires INTEGER NOT NULL, updated INTEGER NOT NULL, touched INTEGER NOT NULL, UNIQUE(kind,key,revision))`,
			`CREATE INDEX entries_lru ON entries(touched,id)`,
			`CREATE INDEX entries_expiry ON entries(expires)`,
			`CREATE VIRTUAL TABLE entries_fts USING fts5(text, content='entries', content_rowid='id')`,
			`CREATE TRIGGER entries_ai AFTER INSERT ON entries BEGIN INSERT INTO entries_fts(rowid,text) VALUES(new.id,new.text); END`,
			`CREATE TRIGGER entries_ad AFTER DELETE ON entries BEGIN INSERT INTO entries_fts(entries_fts,rowid,text) VALUES('delete',old.id,old.text); END`,
			`CREATE TRIGGER entries_au AFTER UPDATE OF text ON entries BEGIN INSERT INTO entries_fts(entries_fts,rowid,text) VALUES('delete',old.id,old.text); INSERT INTO entries_fts(rowid,text) VALUES(new.id,new.text); END`,
			"PRAGMA user_version=1",
		} {
			if _, err = tx.ExecContext(ctx, stmt); err != nil {
				tx.Rollback()
				return fail(err)
			}
		}
	}
	if version < 2 {
		for _, stmt := range []string{
			"CREATE TABLE storage_state (id INTEGER PRIMARY KEY CHECK(id=1), generation INTEGER NOT NULL)",
			"INSERT INTO storage_state VALUES(1,0)",
			"PRAGMA user_version=2",
		} {
			if _, err = tx.ExecContext(ctx, stmt); err != nil {
				tx.Rollback()
				return fail(err)
			}
		}
	}
	// quick_check does not verify an external-content FTS index against
	// its source table. Check both while the schema transaction holds the lock.
	if _, err = tx.ExecContext(ctx, "INSERT INTO entries_fts(entries_fts,rank) VALUES('integrity-check',1)"); err != nil {
		tx.Rollback()
		return fail(fmt.Errorf("%w: FTS integrity check: %v", ErrCorrupt, err))
	}
	if err = tx.Commit(); err != nil {
		return fail(err)
	}
	return s, nil
}
func (s *Store) Close() error {
	if s.anchor != nil {
		_ = s.anchor.Close()
	}
	return s.db.Close()
}

func pack(data []byte) ([]byte, string, error) { return packContext(context.Background(), data) }
func packContext(ctx context.Context, data []byte) ([]byte, string, error) {
	if len(data) > MaxRecordBytes {
		return nil, "", ErrLimit
	}
	var b bytes.Buffer
	w := zlib.NewWriter(&b)
	for offset := 0; offset < len(data); {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		end := offset + 32768
		if end > len(data) {
			end = len(data)
		}
		if _, err := w.Write(data[offset:end]); err != nil {
			return nil, "", err
		}
		offset = end
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(data)
	return b.Bytes(), hex.EncodeToString(sum[:]), nil
}
func unpack(data []byte, digest string) ([]byte, error) {
	return unpackContext(context.Background(), data, digest)
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
func unpackContext(ctx context.Context, data []byte, digest string) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, ErrCorrupt
	}
	defer r.Close()
	out, err := io.ReadAll(io.LimitReader(contextReader{ctx, r}, MaxRecordBytes+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || len(out) > MaxRecordBytes {
		return nil, ErrCorrupt
	}
	sum := sha256.Sum256(out)
	if hex.EncodeToString(sum[:]) != digest {
		return nil, ErrCorrupt
	}
	return out, nil
}

// beginWrite retries SQLite lock contention before any transaction work has
// occurred. SQLite's busy handler can return early (notably on Windows), even
// with busy_timeout configured. Retrying only BEGIN avoids replaying writes.
func (s *Store) beginWrite(ctx context.Context) (*sql.Tx, error) {
	deadline := time.Now().Add(15 * time.Second)
	for attempt := 0; ; attempt++ {
		tx, err := s.db.BeginTx(ctx, nil)
		var se *sqlite.Error
		if err == nil || !errors.As(err, &se) || (se.Code()&255 != 5 && se.Code()&255 != 6) || time.Now().After(deadline) {
			return tx, err
		}
		delay := time.Duration(attempt+1) * 10 * time.Millisecond
		if delay > 200*time.Millisecond {
			delay = 200 * time.Millisecond
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// Put writes the payload, index, revision retention and LRU eviction atomically.
func (s *Store) Put(ctx context.Context, r Record) error {
	return s.put(ctx, r, nil)
}

// PutIfCurrent prevents an older in-flight operation from undoing a clear or
// a cache-control invalidation.
func (s *Store) PutIfCurrent(ctx context.Context, r Record, generation int64) error {
	return s.put(ctx, r, &generation)
}
func (s *Store) Generation(ctx context.Context) (int64, error) {
	var generation int64
	err := s.db.QueryRowContext(ctx, "SELECT generation FROM storage_state WHERE id=1").Scan(&generation)
	return generation, err
}
func (s *Store) put(ctx context.Context, r Record, generation *int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Kind == "" || len(r.Kind) > 32 || r.Key == "" || len(r.Key) > 8192 || len(r.Revision) > 256 || len(r.Text) > MaxRecordBytes || !utf8.ValidString(r.Text) || !utf8.ValidString(r.Key) || !utf8.ValidString(r.Revision) || !utf8.ValidString(r.Kind) {
		return ErrLimit
	}
	payload, digest, err := packContext(ctx, r.Data)
	if err != nil {
		return err
	}
	size := int64(len(payload) + len(r.Text) + len(r.Key) + len(r.Revision))
	if size > s.opts.MaxBytes {
		return ErrLimit
	}
	now := time.Now().UTC()
	if r.Updated.IsZero() {
		r.Updated = now
	}
	var expiry int64
	if !r.Expires.IsZero() {
		if r.Expires.After(time.Unix(0, math.MaxInt64)) {
			expiry = math.MaxInt64
		} else if r.Expires.Before(time.Unix(0, math.MinInt64)) {
			expiry = math.MinInt64
		} else {
			expiry = r.Expires.UnixNano()
		}
	}
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if generation != nil {
		var current int64
		if err = tx.QueryRowContext(ctx, "SELECT generation FROM storage_state WHERE id=1").Scan(&current); err != nil {
			return err
		}
		if current != *generation {
			return ErrSuperseded
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO entries(kind,key,revision,payload,digest,text,size,expires,updated,touched) VALUES(?,?,?,?,?,?,?,?,?,`+nextTouch+`)
 ON CONFLICT(kind,key,revision) DO UPDATE SET payload=excluded.payload,digest=excluded.digest,text=excluded.text,size=excluded.size,expires=excluded.expires,updated=excluded.updated,touched=excluded.touched`,
		r.Kind, r.Key, r.Revision, payload, digest, r.Text, size, expiry, r.Updated.UnixNano())
	if err != nil {
		return err
	}
	if r.Kind == "document" {
		_, err = tx.ExecContext(ctx, `DELETE FROM entries WHERE id IN (SELECT id FROM entries WHERE kind=? AND key=? ORDER BY updated DESC,id DESC LIMIT -1 OFFSET ?)`, r.Kind, r.Key, s.opts.Revisions)
		if err != nil {
			return err
		}
	}
	for {
		var count, total int64
		if err = tx.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(size),0) FROM entries").Scan(&count, &total); err != nil {
			return err
		}
		if count <= int64(s.opts.MaxEntries) && total <= s.opts.MaxBytes {
			break
		}
		res, e := tx.ExecContext(ctx, "DELETE FROM entries WHERE id=(SELECT id FROM entries ORDER BY touched,id LIMIT 1)")
		if e != nil {
			return e
		}
		n, e := res.RowsAffected()
		if e != nil || n == 0 {
			return ErrLimit
		}
	}
	return tx.Commit()
}

// Get optionally permits expired records for explicit offline retrieval or validation.
func (s *Store) Get(ctx context.Context, kind, key, revision string, allowExpired bool) (Record, error) {
	var r Record
	var payload []byte
	var digest string
	var expires, updated, id int64
	err := s.db.QueryRowContext(ctx, `SELECT id,kind,key,revision,
 CASE WHEN length(payload)<=35651584 THEN payload ELSE NULL END,
 substr(digest,1,65),
 CASE WHEN length(CAST(text AS BLOB))<=33554432 THEN text ELSE NULL END,
 expires,updated FROM entries WHERE kind=? AND key=? AND (?='' OR revision=?) ORDER BY updated DESC,id DESC LIMIT 1`, kind, key, revision, revision).
		Scan(&id, &r.Kind, &r.Key, &r.Revision, &payload, &digest, &r.Text, &expires, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, err
	}
	if expires != 0 {
		r.Expires = time.Unix(0, expires).UTC()
		if !allowExpired && !time.Now().Before(r.Expires) {
			return Record{}, ErrNotFound
		}
	}
	r.Updated = time.Unix(0, updated).UTC()
	r.Data, err = unpackContext(ctx, payload, digest)
	if err != nil {
		return Record{}, err
	}
	_, err = s.db.ExecContext(ctx, "UPDATE entries SET touched="+nextTouch+" WHERE id=? AND kind=? AND key=? AND revision=?", id, r.Kind, r.Key, r.Revision)
	return r, err
}
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := s.db.QueryRowContext(ctx, "SELECT count(*),coalesce(sum(size),0) FROM entries").Scan(&st.Entries, &st.Bytes)
	return st, err
}

// Clear removes all records, or only expired records when requested.
func (s *Store) Clear(ctx context.Context, expiredOnly bool) error {
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "UPDATE storage_state SET generation=generation+1 WHERE id=1"); err != nil {
		return err
	}
	q := "DELETE FROM entries"
	var args []any
	if expiredOnly {
		q += " WHERE expires!=0 AND expires<=?"
		args = append(args, time.Now().UnixNano())
	}
	if _, err = tx.ExecContext(ctx, q, args...); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Revisions(ctx context.Context, key string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT revision FROM entries WHERE kind='document' AND key=? ORDER BY updated DESC,id DESC", key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err = rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// Search treats terms as literal words, never as FTS query syntax.
func (s *Store) Search(ctx context.Context, query string, limit int) ([]Match, error) {
	if len(query) > 4096 || !utf8.ValidString(query) || strings.ContainsRune(query, 0) || limit < 1 || limit > 100 {
		return nil, ErrLimit
	}
	words := strings.Fields(query)
	if len(words) == 0 || len(words) > 64 {
		return nil, ErrLimit
	}
	for i, w := range words {
		words[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
	}
	rows, err := s.db.QueryContext(ctx, `SELECT e.key,e.revision,snippet(entries_fts,0,'','',' … ',32) FROM entries_fts f JOIN entries e ON e.id=f.rowid WHERE entries_fts MATCH ? AND e.kind='document' ORDER BY rank,e.key,e.updated DESC LIMIT ?`, strings.Join(words, " AND "), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Match
	for rows.Next() {
		var m Match
		if err = rows.Scan(&m.Key, &m.Revision, &m.Text); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// Delete removes one key and all its revisions.
func (s *Store) Delete(ctx context.Context, kind, key string) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM entries WHERE kind=? AND key=?", kind, key)
	return err
}

// MarkCurrent records that an existing revision was observed again, including
// when a document reverts to an earlier revision.
func (s *Store) MarkCurrent(ctx context.Context, key, revision string, at time.Time, generation int64) error {
	res, err := s.db.ExecContext(ctx, "UPDATE entries SET updated=max(updated,?),touched="+nextTouch+" WHERE kind='document' AND key=? AND revision=? AND (SELECT generation FROM storage_state WHERE id=1)=?", at.UnixNano(), key, revision, generation)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrSuperseded
	}
	return nil
}

// ForgetHTTP removes an HTTP cache entry and associated document revisions
// atomically when an origin withdraws permission to cache them.
func (s *Store) ForgetHTTP(ctx context.Context, key string, documentIDs []string) error {
	_, err := s.forgetHTTP(ctx, []string{key}, documentIDs, nil)
	return err
}

// ForgetRestricted revokes stored responses even when another operation has
// advanced the generation. The return value reports whether the caller may
// advance its own generation after this transaction.
func (s *Store) ForgetRestricted(ctx context.Context, keys, documentIDs []string, generation int64) (bool, error) {
	return s.forgetHTTP(ctx, keys, documentIDs, &generation)
}
func (s *Store) forgetHTTP(ctx context.Context, keys, documentIDs []string, generation *int64) (bool, error) {
	tx, err := s.beginWrite(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	current := true
	if generation != nil {
		var actual int64
		if err = tx.QueryRowContext(ctx, "SELECT generation FROM storage_state WHERE id=1").Scan(&actual); err != nil {
			return false, err
		}
		current = actual == *generation
	}
	if _, err = tx.ExecContext(ctx, "UPDATE storage_state SET generation=generation+1 WHERE id=1"); err != nil {
		return false, err
	}
	for _, key := range keys {
		if _, err = tx.ExecContext(ctx, "DELETE FROM entries WHERE kind='http' AND key=?", key); err != nil {
			return false, err
		}
	}
	for _, id := range documentIDs {
		if _, err = tx.ExecContext(ctx, "DELETE FROM entries WHERE kind='document' AND key=?", id); err != nil {
			return false, err
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return current, nil
}
