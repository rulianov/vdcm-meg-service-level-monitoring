package upgrade

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"testing"

	"vdcm-monitor/internal/diskhealth"
)

func roomy(free uint64) func(string) (diskhealth.FSStat, error) {
	return func(string) (diskhealth.FSStat, error) {
		return diskhealth.FSStat{TotalBytes: 100 << 30, AvailBytes: free}, nil
	}
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func newFiles(t *testing.T) *Files {
	t.Helper()
	return &Files{Dir: t.TempDir(), MaxBytes: 1 << 20, MinFreeBytes: 1, Stat: roomy(50 << 30)}
}

func TestFilesChunkedUploadResumesAcrossRestart(t *testing.T) {
	f := newFiles(t)
	data := bytes.Repeat([]byte("vdcm-package-"), 1000) // 13000 bytes
	size := int64(len(data))
	if err := f.Create("p1"); err != nil {
		t.Fatal(err)
	}
	r, err := f.Append("p1", 0, size, bytes.NewReader(data[:5000]), shaHex(data[:5000]), shaHex(data))
	if err != nil || r.Received != 5000 || r.Complete {
		t.Fatalf("first chunk: %+v %v", r, err)
	}
	// The monitor restarts: a new Files on the same directory continues from the saved state.
	f2 := &Files{Dir: f.Dir, MaxBytes: f.MaxBytes, MinFreeBytes: 1, Stat: f.Stat}
	n, err := f2.Received("p1")
	if err != nil || n != 5000 {
		t.Fatalf("received after restart = %d, %v", n, err)
	}
	r, err = f2.Append("p1", 5000, size, bytes.NewReader(data[5000:]), "", shaHex(data))
	if err != nil || !r.Complete || r.SHA256 != shaHex(data) {
		t.Fatalf("last chunk: %+v %v", r, err)
	}
	fh, err := f2.Open("p1")
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	got, _ := io.ReadAll(fh)
	if !bytes.Equal(got, data) {
		t.Fatal("the stored package differs from the upload")
	}
	if _, err := os.Stat(f.path("p1", ".part")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the .part file is left behind")
	}
}

func TestFilesWrongOffsetIsRefused(t *testing.T) {
	f := newFiles(t)
	_ = f.Create("p")
	if _, err := f.Append("p", 0, 10, bytes.NewReader([]byte("12345")), "", ""); err != nil {
		t.Fatal(err)
	}
	r, err := f.Append("p", 0, 10, bytes.NewReader([]byte("12345")), "", "")
	if !errors.Is(err, ErrOffset) || r.Received != 5 {
		t.Fatalf("duplicate chunk: %+v %v", r, err)
	}
}

func TestFilesInterruptedChunkLeavesPreviousOffset(t *testing.T) {
	f := newFiles(t)
	_ = f.Create("p")
	_, _ = f.Append("p", 0, 20, bytes.NewReader([]byte("0123456789")), "", "")
	broken := io.MultiReader(bytes.NewReader([]byte("abc")), errReader{})
	r, err := f.Append("p", 10, 20, broken, "", "")
	if err == nil || r.Received != 10 {
		t.Fatalf("interrupted: %+v %v", r, err)
	}
	if n, _ := f.Received("p"); n != 10 {
		t.Fatalf("received = %d, want 10", n)
	}
	if st, _ := os.Stat(f.path("p", ".part")); st.Size() != 10 {
		t.Fatalf("part size = %d", st.Size())
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestFilesChecksums(t *testing.T) {
	f := newFiles(t)
	_ = f.Create("p")
	if _, err := f.Append("p", 0, 4, bytes.NewReader([]byte("abcd")), shaHex([]byte("xxxx")), ""); !errors.Is(err, ErrChunkChecksum) {
		t.Fatalf("chunk checksum: %v", err)
	}
	if n, _ := f.Received("p"); n != 0 {
		t.Fatalf("a bad chunk was kept: %d", n)
	}
	_, err := f.Append("p", 0, 4, bytes.NewReader([]byte("abcd")), "", shaHex([]byte("abce")))
	if !errors.Is(err, ErrChecksum) {
		t.Fatalf("package checksum: %v", err)
	}
	if _, err := os.Stat(f.PackagePath("p")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a package with a wrong checksum became ready")
	}
}

func TestFilesDiskFullAndTooLarge(t *testing.T) {
	f := newFiles(t)
	f.MinFreeBytes = 1 << 30
	f.Stat = roomy(1<<30 + 100)
	if err := f.CheckRoom(50, 0); err != nil {
		t.Fatalf("fits: %v", err)
	}
	if err := f.CheckRoom(200, 0); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("disk full: %v", err)
	}
	if err := f.CheckRoom(2<<20, 0); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("too large: %v", err)
	}
	_ = f.Create("p")
	if _, err := f.Append("p", 0, 200, bytes.NewReader(make([]byte, 10)), "", ""); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("chunk on a full disk: %v", err)
	}
}

func TestFilesChunkPastDeclaredSize(t *testing.T) {
	f := newFiles(t)
	_ = f.Create("p")
	if _, err := f.Append("p", 0, 4, bytes.NewReader([]byte("abcdef")), "", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("oversized chunk: %v", err)
	}
	if n, _ := f.Received("p"); n != 0 {
		t.Fatalf("received = %d", n)
	}
}

func TestFilesCrashBetweenWriteAndStateIsCutBack(t *testing.T) {
	f := newFiles(t)
	_ = f.Create("p")
	_, _ = f.Append("p", 0, 20, bytes.NewReader([]byte("0123456789")), "", "")
	// A crash after the bytes reached the .part file but before the state was saved.
	fh, _ := os.OpenFile(f.path("p", ".part"), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = fh.Write([]byte("junk"))
	_ = fh.Close()
	if n, err := f.Received("p"); err != nil || n != 10 {
		t.Fatalf("received = %d, %v", n, err)
	}
	r, err := f.Append("p", 10, 20, bytes.NewReader([]byte("abcdefghij")), "", shaHex([]byte("0123456789abcdefghij")))
	if err != nil || !r.Complete {
		t.Fatalf("resume after crash: %+v %v", r, err)
	}
}

func TestFilesRemoveAndUnconfigured(t *testing.T) {
	f := newFiles(t)
	_ = f.Create("p")
	if err := f.Remove("p"); err != nil {
		t.Fatal(err)
	}
	if err := f.Remove("p"); err != nil {
		t.Fatalf("second remove: %v", err)
	}
	if err := (&Files{}).Create("x"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("no dir: %v", err)
	}
	if sp := (&Files{}).Space(); sp.Error == "" {
		t.Fatal("space of an unconfigured store has no error")
	}
}
