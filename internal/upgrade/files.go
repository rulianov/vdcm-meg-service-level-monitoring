package upgrade

import (
	"crypto/sha256"
	"encoding"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sync"

	"vdcm-monitor/internal/diskhealth"
)

// Files keeps the upgrade packages on disk (docs/DESIGN_VDCM_UPGRADE.md §5).
//
// A package arrives in chunks, in order, from the browser. Each chunk is appended to <id>.part
// and synced, and the SHA-256 of everything received so far is kept as the marshalled hash state in
// <id>.state (written to a temporary file and renamed, so a crash leaves the old or the new state,
// never half of one). The upload can therefore resume at the received offset after a dropped
// connection or a restart of the monitor, and the checksum of a 3 GB file is never computed in one
// go. When the last byte is in, the file is renamed to <id>.pkg. Nothing is held in memory beyond
// one copy buffer; the database holds only the metadata (store.go).
type Files struct {
	Dir string
	// MaxBytes is the largest package accepted; MinFreeBytes is the free space that must stay on
	// the disk of Dir after the whole package is in (a new upload is refused otherwise, and a chunk
	// that would cross it is refused too).
	MaxBytes     int64
	MinFreeBytes int64
	// Stat reads the filesystem of Dir (default diskhealth.Statfs).
	Stat func(path string) (diskhealth.FSStat, error)

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// Defaults of the package store (overridden by VDCM_MON_UPGRADE_*; docs/OPERATIONS.md).
const (
	DefaultMaxBytes     int64 = 4 << 30 // a vDCM package is 2-3 GB
	DefaultMinFreeBytes int64 = 2 << 30
	// MaxChunk is the largest chunk one request may carry: 32 MiB, well inside the server's 2-minute
	// body deadline on a link of a few MB/s. The web UI sends 8 MiB.
	MaxChunk int64 = 32 << 20
)

// Errors of the package store.
var (
	ErrNoSpace       = errors.New("not enough free disk space for the package")
	ErrTooLarge      = errors.New("the package is larger than the configured limit")
	ErrOffset        = errors.New("the chunk does not start where the upload stands")
	ErrChecksum      = errors.New("the checksum of the package does not match")
	ErrChunkChecksum = errors.New("the checksum of the chunk does not match")
	ErrBusyUpload    = errors.New("another chunk of this package is being written")
	ErrNotConfigured = errors.New("no directory is configured for upgrade packages")
)

func (f *Files) stat() func(string) (diskhealth.FSStat, error) {
	if f.Stat != nil {
		return f.Stat
	}
	return diskhealth.Statfs
}

func (f *Files) maxBytes() int64 {
	if f.MaxBytes > 0 {
		return f.MaxBytes
	}
	return DefaultMaxBytes
}

func (f *Files) minFree() int64 {
	if f.MinFreeBytes > 0 {
		return f.MinFreeBytes
	}
	return DefaultMinFreeBytes
}

// lock serialises the writers of one package (two tabs resuming the same upload).
func (f *Files) lock(id string) (func(), bool) {
	f.mu.Lock()
	if f.locks == nil {
		f.locks = map[string]*sync.Mutex{}
	}
	m, ok := f.locks[id]
	if !ok {
		m = &sync.Mutex{}
		f.locks[id] = m
	}
	f.mu.Unlock()
	if !m.TryLock() {
		return nil, false
	}
	return m.Unlock, true
}

func (f *Files) path(id, ext string) string { return filepath.Join(f.Dir, id+ext) }

// PackagePath is where a complete package lives.
func (f *Files) PackagePath(id string) string { return f.path(id, ".pkg") }

// Space is the disk state of the package directory.
type Space struct {
	Dir          string `json:"dir"`
	TotalBytes   int64  `json:"totalBytes"`
	FreeBytes    int64  `json:"freeBytes"`
	MaxBytes     int64  `json:"maxPackageBytes"`
	MinFreeBytes int64  `json:"minFreeBytes"`
	MaxChunk     int64  `json:"maxChunkBytes"`
	// Error is set when the directory cannot be read (missing volume); uploads are refused then.
	Error string `json:"error,omitempty"`
}

// Space reads the free space of Dir.
func (f *Files) Space() Space {
	s := Space{Dir: f.Dir, MaxBytes: f.maxBytes(), MinFreeBytes: f.minFree(), MaxChunk: MaxChunk}
	if f.Dir == "" {
		s.Error = ErrNotConfigured.Error()
		return s
	}
	st, err := f.stat()(f.Dir)
	if err != nil {
		s.Error = "the package directory cannot be read: " + err.Error()
		return s
	}
	s.TotalBytes, s.FreeBytes = int64(st.TotalBytes), int64(st.AvailBytes)
	return s
}

// CheckRoom refuses a package of size bytes, of which have bytes are already on disk, when it is
// too large or when the disk would keep less than MinFreeBytes free afterwards.
func (f *Files) CheckRoom(size, have int64) error {
	if size > f.maxBytes() {
		return fmt.Errorf("%w (%d bytes)", ErrTooLarge, f.maxBytes())
	}
	sp := f.Space()
	if sp.Error != "" {
		return errors.New(sp.Error)
	}
	if need := size - have; sp.FreeBytes-need < f.minFree() {
		return fmt.Errorf("%w: %d bytes free, %d more needed and %d must stay free", ErrNoSpace, sp.FreeBytes, need, f.minFree())
	}
	return nil
}

// Create makes the empty files of a new package.
func (f *Files) Create(id string) error {
	if f.Dir == "" {
		return ErrNotConfigured
	}
	if err := os.MkdirAll(f.Dir, 0o750); err != nil {
		return err
	}
	p, err := os.OpenFile(f.path(id, ".part"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if err := p.Close(); err != nil {
		return err
	}
	return f.saveState(id, sha256.New(), 0)
}

// state file: 8 bytes of received count, then the marshalled SHA-256 state.
func (f *Files) saveState(id string, h hash.Hash, n int64) error {
	m, ok := h.(encoding.BinaryMarshaler)
	if !ok {
		return errors.New("sha256 state cannot be saved")
	}
	st, err := m.MarshalBinary()
	if err != nil {
		return err
	}
	buf := make([]byte, 8, 8+len(st))
	binary.BigEndian.PutUint64(buf, uint64(n))
	buf = append(buf, st...)
	tmp := f.path(id, ".state.tmp")
	if err := writeSync(tmp, buf); err != nil {
		return err
	}
	return os.Rename(tmp, f.path(id, ".state"))
}

func writeSync(name string, b []byte) error {
	fh, err := os.OpenFile(name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	if _, err := fh.Write(b); err != nil {
		_ = fh.Close()
		return err
	}
	if err := fh.Sync(); err != nil {
		_ = fh.Close()
		return err
	}
	return fh.Close()
}

func (f *Files) loadState(id string) (hash.Hash, int64, error) {
	b, err := os.ReadFile(f.path(id, ".state"))
	if err != nil {
		return nil, 0, err
	}
	if len(b) < 8 {
		return nil, 0, errors.New("the upload state is damaged")
	}
	h := sha256.New()
	if err := h.(encoding.BinaryUnmarshaler).UnmarshalBinary(b[8:]); err != nil {
		return nil, 0, fmt.Errorf("the upload state is damaged: %w", err)
	}
	return h, int64(binary.BigEndian.Uint64(b[:8])), nil
}

// Received returns how many bytes of a package are safely on disk. A .part file longer than the
// saved state (a crash between the write and the state) is cut back to the state.
func (f *Files) Received(id string) (int64, error) {
	_, n, err := f.loadState(id)
	if err != nil {
		return 0, err
	}
	p := f.path(id, ".part")
	if st, err := os.Stat(p); err == nil && st.Size() > n {
		if err := os.Truncate(p, n); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// ChunkResult is the outcome of one appended chunk.
type ChunkResult struct {
	Received int64
	// Complete is set with the final checksum when the last byte is in and the file was renamed.
	Complete bool
	SHA256   string
}

// Append writes one chunk that must start at offset (the bytes already received) and may not take
// the package past size. chunkSHA, when not empty, is the hex SHA-256 the chunk must have; the chunk
// is then not kept when it differs. A chunk that fails half-way leaves the package at the previous
// offset. When the package is complete its SHA-256 is compared with wantSHA (when given).
func (f *Files) Append(id string, offset, size int64, body io.Reader, chunkSHA, wantSHA string) (ChunkResult, error) {
	unlock, ok := f.lock(id)
	if !ok {
		return ChunkResult{}, ErrBusyUpload
	}
	defer unlock()
	h, n, err := f.loadState(id)
	if err != nil {
		return ChunkResult{}, err
	}
	if offset != n {
		return ChunkResult{Received: n}, fmt.Errorf("%w: it stands at %d", ErrOffset, n)
	}
	if err := f.CheckRoom(size, n); err != nil {
		return ChunkResult{Received: n}, err
	}
	p := f.path(id, ".part")
	fh, err := os.OpenFile(p, os.O_WRONLY, 0)
	if err != nil {
		return ChunkResult{Received: n}, err
	}
	rollback := func(e error) (ChunkResult, error) {
		_ = fh.Close()
		_ = os.Truncate(p, n)
		return ChunkResult{Received: n}, e
	}
	if _, err := fh.Seek(n, io.SeekStart); err != nil {
		return rollback(err)
	}
	limit := min(MaxChunk, size-n)
	chunk := sha256.New()
	w := io.MultiWriter(fh, h, chunk)
	written, err := io.Copy(w, io.LimitReader(body, limit+1))
	if err != nil {
		return rollback(fmt.Errorf("the chunk was not received completely: %w", err))
	}
	if written > limit {
		return rollback(fmt.Errorf("%w: the chunk is larger than %d bytes or goes past the declared size", ErrInvalid, limit))
	}
	if written == 0 {
		return rollback(fmt.Errorf("%w: the chunk is empty", ErrInvalid))
	}
	if chunkSHA != "" && hex.EncodeToString(chunk.Sum(nil)) != chunkSHA {
		return rollback(ErrChunkChecksum)
	}
	if err := fh.Sync(); err != nil {
		return rollback(err)
	}
	if err := fh.Close(); err != nil {
		_ = os.Truncate(p, n)
		return ChunkResult{Received: n}, err
	}
	n += written
	if err := f.saveState(id, h, n); err != nil {
		_ = os.Truncate(p, n-written)
		return ChunkResult{Received: n - written}, err
	}
	res := ChunkResult{Received: n}
	if n < size {
		return res, nil
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if wantSHA != "" && sum != wantSHA {
		return ChunkResult{Received: n, SHA256: sum}, ErrChecksum
	}
	if err := os.Rename(p, f.PackagePath(id)); err != nil {
		return res, err
	}
	_ = os.Remove(f.path(id, ".state"))
	res.Complete, res.SHA256 = true, sum
	return res, nil
}

// Open opens a complete package for reading.
func (f *Files) Open(id string) (*os.File, error) { return os.Open(f.PackagePath(id)) }

// Remove deletes every file of a package; missing files are not an error.
func (f *Files) Remove(id string) error {
	var first error
	for _, ext := range []string{".pkg", ".part", ".state", ".state.tmp"} {
		if err := os.Remove(f.path(id, ext)); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}
