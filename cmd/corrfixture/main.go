// Command corrfixture writes the correlation regression corpus (internal/correlation/testdata/corpus): topologies of
// a real installation with every identifying value replaced, one file per topology.
//
//	corrfixture -dsn postgres://... -out internal/correlation/testdata/corpus \
//	  -slice 'pylon_backup_source=Pylon xCoder 01,Pylon xCoder 02,Pylon DGW 01,Pylon DGW 02' \
//	  -slice 'whole_lab=*' -note 'whole_lab=every topology of the lab'
//
// The database is only read (one read-only transaction, the same reads as the correlation engine: no credentials,
// no raw device payloads). -json reads the same data from a directory of JSON exports instead (test/labexport: the rows of
// entity, entity_edge, correlation_key, vdcm, ha_group and vdcm_interface, and the stored links and services), for an installation that can only
// be reached through a shell on its host. A slice is "name=device,device,..." (device names as registered) or
// "name=*" for every device. Files are rewritten only when their content changes.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/labexport"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ";") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	dsn := flag.String("dsn", os.Getenv("VDCM_DATABASE_URL"), "database URL (read only)")
	jsonDir := flag.String("json", "", "read exports (ent, edge, key, vdcm, ifs .json) from this directory instead of a database")
	out := flag.String("out", "internal/correlation/testdata/corpus", "output directory")
	var slices, notes multi
	flag.Var(&slices, "slice", "name=device,device (repeatable)")
	flag.Var(&notes, "note", "name=text (repeatable): the one-line description stored in that corpus file")
	flag.Parse()
	if len(slices) == 0 {
		fmt.Fprintln(os.Stderr, "at least one -slice is required")
		os.Exit(2)
	}
	ctx := context.Background()
	var snap correlation.Snapshot
	var err error
	switch {
	case *jsonDir != "":
		snap, err = fromJSON(*jsonDir)
	case *dsn != "":
		snap, err = fromDB(ctx, *dsn)
	default:
		err = fmt.Errorf("give -dsn or -json")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "corrfixture:", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "corrfixture:", err)
		os.Exit(1)
	}
	noteOf := map[string]string{}
	for _, n := range notes {
		name, text, ok := strings.Cut(n, "=")
		if !ok || name == "" {
			fmt.Fprintln(os.Stderr, "bad -note", n)
			os.Exit(2)
		}
		noteOf[name] = text
	}
	for _, sl := range slices {
		name, devs, ok := strings.Cut(sl, "=")
		if !ok || name == "" || devs == "" {
			fmt.Fprintln(os.Stderr, "bad -slice", sl)
			os.Exit(2)
		}
		var part correlation.Snapshot
		if devs == "*" {
			part = correlation.SliceSnapshot(snap, deviceNames(snap)...)
		} else {
			part = correlation.SliceSnapshot(snap, strings.Split(devs, ",")...)
		}
		b, err := correlation.MarshalCorpus(correlation.Sanitise(name, noteOf[name], part))
		if err != nil {
			fmt.Fprintln(os.Stderr, "corrfixture:", err)
			os.Exit(1)
		}
		path := filepath.Join(*out, name+".json")
		if old, err := os.ReadFile(path); err == nil && string(old) == string(b) {
			fmt.Println("unchanged", path)
			continue
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "corrfixture:", err)
			os.Exit(1)
		}
		fmt.Println("wrote", path, len(part.Entities), "entities")
	}
}

func deviceNames(s correlation.Snapshot) []string {
	var n []string
	for _, d := range s.Devices {
		n = append(n, d.Name)
	}
	sort.Strings(n)
	return n
}

func fromDB(ctx context.Context, dsn string) (correlation.Snapshot, error) {
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		return correlation.Snapshot{}, err
	}
	defer pool.Close()
	snap, _, err := (&correlation.Engine{Pool: pool, Clock: clock.Real{}}).Compute(ctx)
	return snap, err
}

func fromJSON(dir string) (correlation.Snapshot, error) {
	x, err := labexport.Read(dir)
	if err != nil {
		return correlation.Snapshot{}, err
	}
	snap := x.Snapshot()
	for i := range snap.Entities {
		snap.Entities[i].Derived = nil // the rows an earlier run wrote are not a fact of the installation
	}
	return snap, nil
}
