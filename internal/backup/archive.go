package backup

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"regexp"
	"slices"
	"time"

	"github.com/tubblelive/star/internal/database"
	"github.com/tubblelive/star/internal/keyring"
)

var chunkPattern = regexp.MustCompile(`^tables/([a-z_][a-z0-9_]*)/[0-9]+\.copy$`)

type Manifest struct {
	Format    int                 `json:"format"`
	Star      string              `json:"star"`
	Key       string              `json:"key"`
	Recipient string              `json:"recipient"`
	CreatedAt time.Time           `json:"created_at"`
	Schema    database.DumpSchema `json:"schema"`
}

type Sidecar struct {
	Manifest  json.RawMessage  `json:"manifest"`
	Object    string           `json:"object"`
	Size      int64            `json:"size"`
	SHA256    string           `json:"sha256"`
	Rows      map[string]int64 `json:"rows"`
	DataBytes int64            `json:"data_bytes"`
	MAC       string           `json:"mac,omitempty"`
}

func (s Sidecar) canonical() ([]byte, error) {
	s.MAC = ""

	encoded, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}

	return append([]byte("star/backup:"), encoded...), nil
}

func (s *Sidecar) sign(keys *keyring.Keyring) error {
	canonical, err := s.canonical()
	if err != nil {
		return err
	}

	s.MAC = keys.MAC(canonical)
	return nil
}

func (s *Sidecar) verify(keys *keyring.Keyring) bool {
	canonical, err := s.canonical()
	return err == nil && keys.VerifyMAC(canonical, s.MAC)
}

func (s *Sidecar) totalRows() int64 {
	total := int64(0)
	for _, rows := range s.Rows {
		total += rows
	}

	return total
}

type meter struct {
	hash hash.Hash
	size int64
}

func newMeter() *meter {
	return &meter{hash: sha256.New()}
}

func (m *meter) Write(data []byte) (int, error) {
	m.size += int64(len(data))
	return m.hash.Write(data)
}

func (m *meter) sum() string {
	return hex.EncodeToString(m.hash.Sum(nil))
}

type archiveWriter struct {
	tar      *tar.Writer
	manifest Manifest
	encoded  []byte
	rows     map[string]int64
	bytes    int64
}

func newArchiveWriter(manifest Manifest) *archiveWriter {
	return &archiveWriter{manifest: manifest, rows: map[string]int64{}}
}

func (a *archiveWriter) entry(name string, contents []byte) error {
	header := &tar.Header{
		Name:     name,
		Mode:     0o600,
		Size:     int64(len(contents)),
		ModTime:  a.manifest.CreatedAt,
		Typeflag: tar.TypeReg,
	}

	if err := a.tar.WriteHeader(header); err != nil {
		return err
	}

	_, err := a.tar.Write(contents)
	return err
}

func (a *archiveWriter) Schema(schema database.DumpSchema) error {
	a.manifest.Schema = schema

	encoded, err := json.Marshal(a.manifest)
	if err != nil {
		return err
	}

	a.encoded = encoded
	return a.entry("manifest.json", encoded)
}

func (a *archiveWriter) Table(table database.DumpTable) (io.WriteCloser, error) {
	a.rows[table.Name] = 0
	return &tableWriter{archive: a, table: table.Name}, nil
}

type tableWriter struct {
	archive *archiveWriter
	table   string
	chunk   int
	buffer  bytes.Buffer
}

func (w *tableWriter) Write(row []byte) (int, error) {
	w.archive.rows[w.table]++
	w.archive.bytes += int64(len(row))
	w.buffer.Write(row)

	if w.buffer.Len() < 8*1024*1024 {
		return len(row), nil
	}

	return len(row), w.flush()
}

func (w *tableWriter) flush() error {
	if w.buffer.Len() == 0 {
		return nil
	}

	w.chunk++
	err := w.archive.entry(fmt.Sprintf("tables/%s/%06d.copy", w.table, w.chunk), w.buffer.Bytes())
	w.buffer.Reset()

	return err
}

func (w *tableWriter) Close() error {
	return w.flush()
}

type archiveReader struct {
	tar      *tar.Reader
	sidecar  *Sidecar
	manifest *Manifest
	pending  *tar.Header
	loaded   map[string]int64
	finish   func() error
}

func newArchiveReader(reader io.Reader, sidecar *Sidecar, manifest *Manifest, finish func() error) (*archiveReader, error) {
	archive := &archiveReader{
		tar:      tar.NewReader(reader),
		sidecar:  sidecar,
		manifest: manifest,
		loaded:   map[string]int64{},
		finish:   finish,
	}

	header, err := archive.tar.Next()
	if err != nil {
		return nil, fmt.Errorf("failed to read the backup archive: %w", err)
	} else if header.Name != "manifest.json" {
		return nil, errors.New("the backup archive does not start with its manifest")
	}

	contents, err := io.ReadAll(io.LimitReader(archive.tar, 16*1024*1024))
	if err != nil {
		return nil, err
	}

	if !bytes.Equal(contents, sidecar.Manifest) {
		return nil, errors.New("the backup archive does not match its signed manifest")
	}

	return archive, nil
}

func chunkTable(name string) (string, error) {
	match := chunkPattern.FindStringSubmatch(name)
	if match == nil {
		return "", fmt.Errorf("the backup archive contains an unexpected entry %q", name)
	}

	return match[1], nil
}

func (a *archiveReader) Next() (*database.DumpTable, io.Reader, error) {
	header := a.pending
	a.pending = nil

	if header == nil {
		next, err := a.tar.Next()
		if err != nil {
			return nil, nil, err
		}

		header = next
	}

	name, err := chunkTable(header.Name)
	if err != nil {
		return nil, nil, err
	}

	if _, loaded := a.loaded[name]; loaded {
		return nil, nil, fmt.Errorf("the backup archive contains %s more than once", name)
	}

	index := slices.IndexFunc(a.manifest.Schema.Tables, func(table database.DumpTable) bool {
		return table.Name == name
	})

	if index < 0 {
		return nil, nil, fmt.Errorf("the backup contains data for %q, which is not part of its manifest", name)
	}

	return &a.manifest.Schema.Tables[index], &tableReader{archive: a, table: name}, nil
}

func (a *archiveReader) Loaded(table database.DumpTable, rows int64) error {
	a.loaded[table.Name] = rows

	if expected := a.sidecar.Rows[table.Name]; rows != expected {
		return fmt.Errorf("restored %d rows into %s, but the backup lists %d", rows, table.Name, expected)
	}

	return nil
}

func (a *archiveReader) Verify() error {
	if a.pending != nil {
		return errors.New("the backup archive has unread entries")
	}

	if _, err := a.tar.Next(); !errors.Is(err, io.EOF) {
		return errors.New("the backup archive has unread entries")
	}

	for table, rows := range a.sidecar.Rows {
		if rows > 0 && a.loaded[table] != rows {
			return fmt.Errorf("the backup is missing rows for %s", table)
		}
	}

	return a.finish()
}

type tableReader struct {
	archive *archiveReader
	table   string
	done    bool
}

func (r *tableReader) Read(data []byte) (int, error) {
	for !r.done {
		read, err := r.archive.tar.Read(data)
		if read > 0 || err == nil {
			return read, nil
		} else if !errors.Is(err, io.EOF) {
			return 0, err
		}

		header, err := r.archive.tar.Next()
		if errors.Is(err, io.EOF) {
			r.done = true
			continue
		} else if err != nil {
			return 0, err
		}

		name, err := chunkTable(header.Name)
		if err != nil {
			return 0, err
		}

		if name != r.table {
			r.archive.pending = header
			r.done = true
		}
	}

	return 0, io.EOF
}
