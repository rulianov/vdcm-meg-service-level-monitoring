package diskhealth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPathsFromEnv(t *testing.T) {
	got, err := PathsFromEnv(" postgres=/mnt/pgdata , victoriametrics=/mnt/vmdata ,")
	if err != nil || got["postgres"] != "/mnt/pgdata" || got["victoriametrics"] != "/mnt/vmdata" || len(got) != 2 {
		t.Fatalf("%v %v", got, err)
	}
	if got, err := PathsFromEnv(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, bad := range []string{"postgres", "postgres=", "=/x", "mysql=/x", "postgres=relative/path"} {
		if _, err := PathsFromEnv(bad); err == nil {
			t.Errorf("%q must be refused: a typo must not silently measure nothing", bad)
		}
	}
}

func TestParseVMMetricsOfTheLab(t *testing.T) {
	f, err := os.Open("testdata/vm_metrics.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	vm, err := ParseVMMetrics(f)
	if err != nil {
		t.Fatal(err)
	}
	if !vm.HaveDisk || vm.Path != "/storage" || vm.Free != 20178354176 || vm.Total != 92842762240 || vm.Limit != 100000000 || vm.ReadOnly {
		t.Fatalf("%+v", vm)
	}
	if want := uint64(163840 + 213969716 + 31864 + 10247826 + 2128); vm.DataBytes != want || !vm.HaveData {
		t.Fatalf("data size %d, want %d", vm.DataBytes, want)
	}
}

func TestParseVMMetricsReadOnlyAndGarbage(t *testing.T) {
	vm, err := ParseVMMetrics(strings.NewReader("vm_free_disk_space_bytes{path=\"/s\"} 1e+09\nvm_total_disk_space_bytes{path=\"/s\"} 1.0e10\nvm_storage_is_read_only{path=\"/s\"} 1\nvm_data_size_bytes{type=\"x\"} NaN\nnot a metric\n"))
	if err != nil || !vm.ReadOnly || vm.Free != 1_000_000_000 || vm.Total != 10_000_000_000 || vm.HaveData {
		t.Fatalf("%+v %v", vm, err)
	}
	// Free space without a total has no scale: not a disk reading.
	vm, _ = ParseVMMetrics(strings.NewReader("vm_free_disk_space_bytes{path=\"/s\"} 5\n"))
	if vm.HaveDisk {
		t.Error("free without total must not count as a reading")
	}
	vm, _ = ParseVMMetrics(strings.NewReader(""))
	if vm.HaveDisk || vm.HaveData {
		t.Error("empty input")
	}
}

type fakeFS map[string]FSStat

func (f fakeFS) stat(p string) (FSStat, error) {
	if s, ok := f[p]; ok {
		return s, nil
	}
	return FSStat{}, errors.New("no such file or directory")
}

func fsStat(totalGiB, freeGiB float64, id string) FSStat {
	return FSStat{TotalBytes: g(totalGiB), AvailBytes: g(freeGiB), UsedBytes: g(totalGiB) - g(freeGiB), FSID: id}
}

func vmServer(t *testing.T, free, total float64, readOnly bool, code *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if code != nil && code.Load() != 0 {
			w.WriteHeader(int(code.Load()))
			return
		}
		switch r.URL.Path {
		case "/metrics":
			ro := 0
			if readOnly {
				ro = 1
			}
			fmt.Fprintf(w, "vm_free_disk_space_bytes{path=\"/storage\"} %d\nvm_total_disk_space_bytes{path=\"/storage\"} %d\nvm_storage_is_read_only{path=\"/storage\"} %d\nvm_data_size_bytes{type=\"storage/small\"} %d\n",
				g(free), g(total), ro, g(9.1))
		case "/flags":
			fmt.Fprintln(w, `-retentionPeriod="90d"`)
		case "/api/v1/status/tsdb":
			fmt.Fprintln(w, `{"status":"success","data":{"totalSeries":21322}}`)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestSharedDiskIsCountedOnce(t *testing.T) {
	srv := vmServer(t, 20, 87, false, nil)
	defer srv.Close()
	m := &Measurer{Paths: map[string]string{"postgres": "/mnt/pg", "victoriametrics": "/mnt/vm"}, TSDBURL: srv.URL,
		Stat: fakeFS{"/mnt/pg": fsStat(83, 20, "fs1"), "/mnt/vm": fsStat(83, 20, "fs1")}.stat}
	snap := m.Measure(context.Background(), time.Unix(1_700_000_000, 0))
	if len(snap.Disks) != 1 {
		t.Fatalf("two volumes on one filesystem are one disk, got %+v", snap.Disks)
	}
	d := snap.Disks[0]
	if d.ID != "postgres+victoriametrics" || len(d.Volumes) != 2 || d.FreeBytes != g(20) || d.TotalBytes != g(83) {
		t.Fatalf("%+v", d)
	}
	var sum uint64
	for _, c := range d.Components {
		sum += c.Bytes
	}
	if sum != d.UsedBytes {
		t.Errorf("the slices (%d) must add up to the used space (%d): free space is never added twice", sum, d.UsedBytes)
	}
	if d.Component(CompVM) != snap.VM.DataBytes || d.Component(CompOther) == 0 {
		t.Errorf("components %+v", d.Components)
	}
	if d.PercentFree < 24 || d.PercentFree > 24.2 {
		t.Errorf("percent free %v", d.PercentFree)
	}
	if len(snap.Unmeasured) != 0 {
		t.Errorf("%+v", snap.Unmeasured)
	}
}

func TestDifferentFilesystemsAreTwoDisks(t *testing.T) {
	srv := vmServer(t, 500, 1000, false, nil)
	defer srv.Close()
	m := &Measurer{Paths: map[string]string{"postgres": "/mnt/pg", "victoriametrics": "/mnt/vm"}, TSDBURL: srv.URL,
		Stat: fakeFS{"/mnt/pg": fsStat(100, 30, "fsA"), "/mnt/vm": fsStat(1000, 500, "fsB")}.stat}
	snap := m.Measure(context.Background(), time.Now())
	if len(snap.Disks) != 2 || snap.Disks[0].ID != "postgres" || snap.Disks[1].ID != "victoriametrics" {
		t.Fatalf("%+v", snap.Disks)
	}
}

func TestVictoriaMetricsOwnReportIsTheFallbackAndMergesWithTheSameDisk(t *testing.T) {
	srv := vmServer(t, 20, 87, false, nil)
	defer srv.Close()
	// PostgreSQL is mounted, VictoriaMetrics has no path: its own report (87 GiB total incl. the root reservation,
	// 20 GiB free) is the same ext4 as the 83 GiB / 20 GiB statfs of the PostgreSQL mount -> one disk.
	m := &Measurer{Paths: map[string]string{"postgres": "/mnt/pg"}, TSDBURL: srv.URL, Stat: fakeFS{"/mnt/pg": fsStat(83, 20, "fs1")}.stat}
	snap := m.Measure(context.Background(), time.Now())
	if len(snap.Disks) != 1 || len(snap.Disks[0].Volumes) != 2 {
		t.Fatalf("expected one merged disk, got %+v", snap.Disks)
	}
	if snap.Disks[0].Method != "statfs" {
		t.Errorf("the statfs reading is the more exact one: %q", snap.Disks[0].Method)
	}
	var methods []string
	for _, r := range snap.Readings {
		methods = append(methods, r.Volume+":"+r.Method)
	}
	if strings.Join(methods, ",") != "postgres:statfs,victoriametrics:vm-metrics" {
		t.Errorf("readings %v", methods)
	}
	// A different disk of similar free space but another size stays separate.
	m.Stat = fakeFS{"/mnt/pg": fsStat(500, 20, "fs9")}.stat
	if snap := m.Measure(context.Background(), time.Now()); len(snap.Disks) != 2 {
		t.Errorf("a 500 GiB disk is not the 87 GiB one: %+v", snap.Disks)
	}
}

func TestUnmountedPostgresIsNotAnErrorButIsSaid(t *testing.T) {
	srv := vmServer(t, 20, 87, false, nil)
	defer srv.Close()
	m := &Measurer{TSDBURL: srv.URL}
	snap := m.Measure(context.Background(), time.Now())
	if len(snap.Disks) != 1 || snap.Disks[0].ID != "victoriametrics" {
		t.Fatalf("%+v", snap.Disks)
	}
	if exp := m.Expected(); len(exp) != 1 || exp[0] != "victoriametrics" {
		t.Errorf("only VictoriaMetrics is expected: %v", exp)
	}
	var pg *Unmeasured
	for i := range snap.Unmeasured {
		if snap.Unmeasured[i].Volume == "postgres" {
			pg = &snap.Unmeasured[i]
		}
	}
	if pg == nil || pg.Configured || !strings.Contains(pg.Reason, "VDCM_MON_DISK_PATHS") {
		t.Fatalf("postgres: %+v", pg)
	}
	for _, r := range snap.Readings {
		if r.Volume == "postgres" {
			t.Error("an unconfigured volume is not a failed reading")
		}
	}
}

func TestAConfiguredVolumeThatCannotBeReadIsAFailedReading(t *testing.T) {
	m := &Measurer{Paths: map[string]string{"postgres": "/mnt/gone"}, Stat: fakeFS{}.stat}
	snap := m.Measure(context.Background(), time.Now())
	if len(snap.Disks) != 0 {
		t.Fatal("nothing was readable")
	}
	var failed int
	for _, r := range snap.Readings {
		if r.Volume == "postgres" && strings.Contains(r.Err, "/mnt/gone") {
			failed++
		}
	}
	if failed != 1 {
		t.Fatalf("the evaluator needs the failed reading: %+v", snap.Readings)
	}
}

func TestMetricsStoreDownDoesNotHideTheMountedDisks(t *testing.T) {
	var code atomic.Int32
	srv := vmServer(t, 20, 87, false, &code)
	defer srv.Close()
	m := &Measurer{Paths: map[string]string{"postgres": "/mnt/pg", "victoriametrics": "/mnt/vm"}, TSDBURL: srv.URL,
		Stat: fakeFS{"/mnt/pg": fsStat(83, 4, "fs1"), "/mnt/vm": fsStat(83, 4, "fs1")}.stat}
	code.Store(500)
	snap := m.Measure(context.Background(), time.Now())
	if len(snap.Disks) != 1 || snap.Disks[0].FreeBytes != g(4) {
		t.Fatalf("the disk is measured with statfs even though the metrics store is down: %+v", snap.Disks)
	}
	if snap.VM.Reachable || snap.VM.Error == "" {
		t.Errorf("VM %+v", snap.VM)
	}
}

func TestReadOnlyMetricsStoreMarksTheDisk(t *testing.T) {
	srv := vmServer(t, 0.05, 87, true, nil)
	defer srv.Close()
	m := &Measurer{TSDBURL: srv.URL}
	snap := m.Measure(context.Background(), time.Now())
	if len(snap.Disks) != 1 || !snap.Disks[0].ReadOnly || !snap.VM.ReadOnly {
		t.Fatalf("%+v", snap.Disks)
	}
	if !strings.Contains(Subject(snap.Disks[0]), "stopped accepting data") {
		t.Errorf("subject %q", Subject(snap.Disks[0]))
	}
}

func TestStatfsOnARealDirectory(t *testing.T) {
	st, err := Statfs(t.TempDir())
	if err != nil {
		t.Skip("statfs not available:", err)
	}
	if st.TotalBytes == 0 || st.AvailBytes > st.TotalBytes || st.FSID == "" {
		t.Fatalf("%+v", st)
	}
	if _, err := Statfs("/definitely/not/here"); err == nil {
		t.Error("a missing path is an error")
	}
}
