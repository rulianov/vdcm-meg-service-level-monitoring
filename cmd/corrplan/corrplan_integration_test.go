//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var fixedNow = time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)

// scratchWith loads a corpus into a fresh database, settled as a monitor of the legacy model would have it.
func scratchWith(t *testing.T, name string) (dsn string, pool *pgxpool.Pool) {
	t.Helper()
	return scratchWithAt(t, name, 0)
}

// scratchWithAt is scratchWith on a schema migrated only up to version (0: all).
func scratchWithAt(t *testing.T, name string, version int64) (dsn string, pool *pgxpool.Pool) {
	t.Helper()
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	dsn, drop, err := corpusdb.ScratchAt(ctx, base, "bk_corrplan", version)
	if err != nil {
		t.Skipf("no scratch database: %v", err)
	}
	t.Cleanup(drop)
	c, err := corpusdb.Read(filepath.Join("..", "..", corpusdb.CorpusDir, name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	l, err := corpusdb.Load(ctx, p, c)
	if err != nil {
		t.Fatal(err)
	}
	if err := corpusdb.Settle(ctx, p, l); err != nil {
		t.Fatal(err)
	}
	p.Close()
	ro, err := openReadOnly(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)
	return dsn, ro
}

var idRE = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
var shortRE = regexp.MustCompile(`#[0-9a-f]{8}\b`)
var hashRE = regexp.MustCompile(`t2:[0-9a-f]{64}`) // the topology hash covers the (random) service id

// mask hides what depends on the random ids of the database.
func mask(s string) string {
	s = idRE.ReplaceAllString(s, "<uuid>")
	s = hashRE.ReplaceAllString(s, "t2:<hash>")
	return shortRE.ReplaceAllString(s, "#<id>")
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file (review, then run with -update)\n--- got ---\n%.6000s", name, got)
	}
}

func analyse(t *testing.T, pool *pgxpool.Pool) *Report {
	t.Helper()
	rep, err := Analyse(context.Background(), pool, Options{Model: "groups", Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func text(r *Report) string {
	var buf bytes.Buffer
	WriteText(&buf, r)
	return mask(buf.String())
}

// Every corpus, loaded into a scratch database as the legacy model would have settled it: the report is a golden.
func TestCorrplanCorpora(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", corpusdb.CorpusDir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no corpus files: %v", err)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		t.Run(name, func(t *testing.T) {
			if name == "pair_oci_fqdn" {
				// The legacy Syncer and the engine disagree about two services of this fixture after every round (docs/DESIGN_PATH_PAIR_ROBUST.md
				// section 15, finding 1), so which row survives depends on the order of rows created in one instant: no stable golden.
				t.Skip("no stable settled state in the legacy model")
			}
			_, pool := scratchWith(t, name)
			rep := analyse(t, pool)
			golden(t, name+".txt.golden", text(rep))
		})
	}
}

// The report is a function of the stored state and Options.Now only: the groups the dry run derives from the stored edges are observed at
// Options.Now, not at the wall clock. Before, the dry run stamped them with the wall clock while the states were evaluated at Options.Now,
// so the basis of every group state ("rest" while the wall clock is past Now, "inferred" while it is more than RESTFreshFor before it) and
// with it the goldens changed with the calendar (an internal note that is not part of this repository, Task B).
func TestCorrplanDoesNotDependOnTheWallClock(t *testing.T) {
	_, pool := scratchWith(t, "ts_backup_n3")
	at := func(now time.Time) string {
		rep, err := Analyse(context.Background(), pool, Options{Model: "groups", Now: now})
		if err != nil {
			t.Fatal(err)
		}
		return text(rep)
	}
	past, future := at(fixedNow), at(time.Now().UTC().AddDate(10, 0, 0))
	if past != future {
		t.Fatalf("the report depends on where Options.Now lies from the wall clock:\n--- Now in the past ---\n%.3000s\n--- Now in the future ---\n%.3000s", past, future)
	}
	if !strings.Contains(past, "[rest]") || strings.Contains(past, "[inferred]") {
		t.Errorf("a group derived from the edges of the run is a fresh REST statement:\n%.3000s", past)
	}
}

// The lab shape: The Gold Plaza keeps its service, Jackpot and Soccer are created with a clear reason, backup sources
// become legs; nothing is retired, nothing created without a reason, every path builds.
func TestCorrplanWholeLabExpectedResult(t *testing.T) {
	_, pool := scratchWith(t, "whole_lab")
	rep := analyse(t, pool)
	if !rep.OK() {
		t.Fatalf("problems: %v", rep.Problems)
	}
	s := rep.Summary
	if s.Before != 106 || s.After != 108 || s.Create != 2 || s.Retire != 0 || s.Keep+s.Same != 106 {
		t.Errorf("summary %+v", s)
	}
	var gp *ServiceReport
	created := map[string]bool{}
	legs := 0
	for i, sr := range rep.Services {
		if sr.Change == ChangeCreate {
			created[sr.Name] = true
			if sr.Reason == nil || !sr.Reason.Clear || sr.Reason.Kind != "split" {
				t.Errorf("created %s: reason %+v", sr.Name, sr.Reason)
			}
		}
		if len(sr.CreatedFrom) == 2 {
			gp = &rep.Services[i]
		}
		for _, m := range sr.Gained {
			if strings.HasSuffix(m, "(leg)") {
				legs++
			}
		}
	}
	if gp == nil || gp.Change != ChangeKeep || gp.Name != "prog-168" || len(gp.Groups) < 1 {
		t.Fatalf("The Gold Plaza (prog-168) did not keep its service and split off two: %+v", gp)
	}
	if !created["prog-05"] || !created["prog-70"] {
		t.Errorf("created %v, want prog-05 (Jackpot) and prog-70 (Soccer)", created)
	}
	if legs < 10 {
		t.Errorf("only %d members became legs", legs)
	}
	levels := rep.Summary.Groups
	if levels["input_ts"] != 11 || levels["svc_alternate"] != 1 || levels["out_alternate"] != 1 {
		t.Errorf("groups by level: %v", levels)
	}
	if s.RelAfter-s.RelBefore != 3 || s.RelRemove != 0 {
		t.Errorf("relations: %+v", s)
	}
}

// The JSON lines are redgroup.ShadowRecords of the scopes membership, relation, path and state, and one golden of them.
func TestCorrplanJSONRecords(t *testing.T) {
	_, pool := scratchWith(t, "gold_plaza_lab")
	rep := analyse(t, pool)
	var buf bytes.Buffer
	if err := WriteJSON(&buf, rep); err != nil {
		t.Fatal(err)
	}
	scopes := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var rec struct {
			Scope, Change string
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		scopes[rec.Scope]++
	}
	for _, sc := range []string{"membership", "relation", "path", "state"} {
		if scopes[sc] == 0 {
			t.Errorf("no %s record: %v", sc, scopes)
		}
	}
	golden(t, "gold_plaza_lab.json.golden", mask(buf.String()))
}

// The whole thing runs in read-only sessions: a write through the pool of corrplan fails, and a run changes no row of any
// table (a checksum of every table before and after).
func TestCorrplanNeverWrites(t *testing.T) {
	dsn, pool := scratchWith(t, "whole_lab")
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE vdcm SET name = name`); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("a write through the corrplan pool did not fail as read-only: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO ha_group (name, type) VALUES ('x', 'pair')`); err == nil {
		t.Fatal("an insert through the corrplan pool succeeded")
	}
	before := checksum(t, dsn)
	var out, errb bytes.Buffer
	for _, args := range [][]string{{"-dsn", dsn}, {"-dsn", dsn, "-json"}} {
		if code := run(args, &out, &errb, func(string) string { return "" }); code != 0 {
			t.Fatalf("run %v: exit %d\n%s", args, code, errb.String())
		}
	}
	if after := checksum(t, dsn); after != before {
		t.Errorf("the database changed:\nbefore %s\nafter  %s", before, after)
	}
	// Even a pool that is NOT read-only would find no write in the code: the statements run are SELECTs only, which the
	// session setting above enforces; here the session of the tool itself.
	var ro string
	if err := pool.QueryRow(ctx, `SHOW default_transaction_read_only`).Scan(&ro); err != nil || ro != "on" {
		t.Errorf("default_transaction_read_only = %q (%v)", ro, err)
	}
}

// checksum is a digest of every row of every table of the public schema.
func checksum(t *testing.T, dsn string) string {
	t.Helper()
	ctx := context.Background()
	p, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	rows, err := p.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename NOT LIKE 'goose%' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		tables = append(tables, n)
	}
	rows.Close()
	var parts []string
	for _, n := range tables {
		var cnt int
		var md string
		if err := p.QueryRow(ctx, `SELECT count(*), coalesce(md5(string_agg(t::text, ',' ORDER BY t::text)), '') FROM `+n+` t`).Scan(&cnt, &md); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, fmt.Sprintf("%s=%d:%s", n, cnt, md))
	}
	return strings.Join(parts, " ")
}

// An exit code of 1 when a service would be retired without a forward or created without a clear reason: both are
// the decisions of the report, driven here through a stored service that nothing can claim.
func TestCorrplanExitCode(t *testing.T) {
	dsn, _ := scratchWith(t, "gold_plaza_lab")
	var out, errb bytes.Buffer
	if code := run([]string{"-dsn", dsn}, &out, &errb, func(string) string { return "" }); code != 0 {
		t.Fatalf("clean lab: exit %d\n%s%s", code, out.String(), errb.String())
	}
	// A stored service whose members are all gone from the inventory is retired without a successor.
	ctx := context.Background()
	rw, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	var sid string
	if err := rw.QueryRow(ctx, `INSERT INTO service (name, anchor_key, name_source) VALUES ('Ghost', 'ghost:anchor', 'derived') RETURNING id::text`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errb.Reset()
	code := run([]string{"-dsn", dsn}, &out, &errb, func(string) string { return "" })
	if code != 1 {
		t.Logf("%s", out.String())
		t.Fatalf("exit %d with a stored service that the model retires without a forward, want 1", code)
	}
	if !strings.Contains(out.String(), "retired without a forward: Ghost") || !strings.Contains(out.String(), "RETIRED WITHOUT A FORWARD") {
		t.Errorf("the report does not name the service:\n%s", out.String())
	}
}

// The state of a group comes from the live flags: all gauges fine gives ok; a standby that is lost while the main
// carries gives redundancy_lost (the state the redundancy engine would raise a warning for).
func TestCorrplanGroupStatesFromLiveFlags(t *testing.T) {
	dsn, _ := scratchWith(t, "gold_plaza_lab")
	ctx := context.Background()
	rw, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	seen := fixedNow.Add(-5 * time.Second)
	if _, err := rw.Exec(ctx, `INSERT INTO entity_status (entity_id, vdcm_id, flags, changed_at, observed_at)
		SELECT id, vdcm_id, '{"Input_TSLoss":0,"Input_InBackup":0}'::jsonb, $1, $1 FROM entity WHERE kind = 'source'`, seen); err != nil {
		t.Fatal(err)
	}
	ro, err := openReadOnly(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	states := func() map[string]string { // owner -> state of its input_ts group
		out := map[string]string{}
		for _, sr := range analyse(t, ro).Services {
			for _, g := range sr.Groups {
				if g.Level == "input_ts" {
					out[g.Owner] = g.State
				}
			}
		}
		return out
	}
	for owner, st := range states() {
		if st != "ok" {
			t.Errorf("all gauges fine: %s is %s", owner, st)
		}
	}
	if _, err := rw.Exec(ctx, `UPDATE entity_status SET flags = '{"Input_TSLoss":1,"Input_InBackup":0}'::jsonb
		WHERE entity_id IN (SELECT id FROM entity WHERE kind = 'source' AND name = 'SRT caller 10.200.0.2:55012')`); err != nil {
		t.Fatal(err)
	}
	got := states()
	if got["dev-02:source:SRT caller 10.200.0.2:55010"] != "redundancy_lost" {
		t.Errorf("a lost standby: %v", got)
	}
	if got["dev-02:source:233.30.1.3:50000 (Data1)"] != "ok" {
		t.Errorf("the other group stays ok: %v", got)
	}
}

// The lab as it is today: schema at migration 00028, none of the group, splice or shadow tables exists. The whole pipeline
// runs, gives the same report as on the full schema (the groups come from the edges either way), exits 0 and writes nothing.
func TestCorrplanBeforeTheDeploy(t *testing.T) {
	dsn, pool := scratchWithAt(t, "whole_lab", 28)
	ctx := context.Background()
	for _, tb := range []string{"redundancy_group", "redundancy_leg", "redundancy_shadow", "incident_path_state", "splice_channel"} {
		var reg *string
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, tb).Scan(&reg); err != nil || reg != nil {
			t.Fatalf("%s exists in a schema at version 28 (%v)", tb, err)
		}
	}
	rep := analyse(t, pool)
	if !rep.OK() {
		t.Fatalf("problems: %v", rep.Problems)
	}
	golden(t, "whole_lab.txt.golden", text(rep)) // the very file of the full schema
	before := checksum(t, dsn)
	var out, errb bytes.Buffer
	if code := run([]string{"-dsn", dsn}, &out, &errb, func(string) string { return "" }); code != 0 {
		t.Fatalf("exit %d\n%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "RESULT: OK") {
		t.Errorf("no OK result:\n%.1500s", out.String())
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"-dsn", dsn, "-json"}, &out, &errb, func(string) string { return "" }); code != 0 {
		t.Fatalf("-json: exit %d\n%s", code, errb.String())
	}
	scopes := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var rec struct{ Scope string }
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		scopes[rec.Scope]++
	}
	for _, sc := range []string{"membership", "relation", "path", "state"} {
		if scopes[sc] == 0 {
			t.Errorf("no %s record: %v", sc, scopes)
		}
	}
	if !strings.Contains(errb.String(), "RESULT: OK") {
		t.Errorf("the summary is not on standard error:\n%s", errb.String())
	}
	if after := checksum(t, dsn); after != before {
		t.Errorf("the database changed:\nbefore %s\nafter  %s", before, after)
	}
}
