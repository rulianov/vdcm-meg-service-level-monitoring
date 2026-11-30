//go:build integration

package correlation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
)

// an internal note that is not part of this repository. The lab and a k3s install watched the same Active / Active pair oci and drew the
// merged service "ESPORT 1080 SDR N" differently: the two databases had other ids, another creation order and another history (on the
// lab the device first named the 1080 service of dev-02 after its input, "OCI", and renamed it 15 minutes later). The corpus
// esport_delta_aa_pair is that pair, read from the k3s install and sanitised: prog-02 is ESPORT 1080 SDR S (dev-01), prog-00 is
// ESPORT 1080 SDR N (dev-02), prog-05 is ESPORT 720 SDR S (both), prog-03 and prog-04 their channel IDs.
//
// Each installation below loads the same devices with other ids, discovers the devices in another order and, for one of them, with the
// rename on the way; the whole pipeline settles (Syncers, correlation engine, path store). The services, their stored paths, the merged
// picture and its label must be the same in all of them once the ids are put back.

type esportInstall struct {
	name    string
	salt    string
	order   []string // the order the devices are discovered in
	renamed bool     // dev-02's 1080 service is first called prog-99 (the lab's "OCI"), then prog-00
}

func TestESPORTPipelineIsAFunctionOfTheDeviceData(t *testing.T) {
	installs := []esportInstall{
		{name: "fresh", salt: "", order: []string{"dev-01", "dev-02"}},
		{name: "other ids, dev-02 first", salt: "k3s", order: []string{"dev-02", "dev-01"}},
		{name: "rename history", salt: "lab", order: []string{"dev-02", "dev-01"}, renamed: true},
		{name: "other ids again", salt: "third", order: []string{"dev-01", "dev-02"}},
	}
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			var want string
			for _, in := range installs {
				got := esportRun(t, in, model)
				if want == "" {
					want = got
					if testing.Verbose() {
						t.Logf("%s:\n%s", in.name, got)
					}
					continue
				}
				if got != want {
					t.Fatalf("%s gives another result:\n%s", in.name, lineDiff(want, got))
				}
			}
		})
	}
}

// esportRun settles one installation and returns what it shows, with every id put back to the corpus' names.
func esportRun(t *testing.T, in esportInstall, model string) string {
	t.Helper()
	p := newSaltedPipeline(t, "esport_delta_aa_pair", model, in.salt, in.renamed)
	sync := func() {
		for _, d := range in.order {
			if _, err := p.syn.Sync(p.ctx, p.l.VDCM[d]); err != nil {
				t.Fatal(err)
			}
		}
	}
	settle := func() {
		for i := 0; i < 2; i++ {
			sync()
			if _, err := p.eng.RunOnce(p.ctx, true); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := p.ps.Refresh(p.ctx, p.liveIDs()); err != nil {
			t.Fatal(err)
		}
	}
	settle()
	if in.renamed { // the device renames the service: the same entities, new names
		for _, q := range []string{
			`UPDATE entity SET name = replace(name, 'prog-99', 'prog-00'), attrs = replace(attrs::text, 'prog-99', 'prog-00')::jsonb WHERE name LIKE '%prog-99%' OR attrs::text LIKE '%prog-99%'`,
			`UPDATE correlation_key SET key_value = replace(key_value, 'prog-99', 'prog-00') WHERE key_value LIKE '%prog-99%'`,
		} {
			if _, err := p.pool.Exec(p.ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		settle()
	}
	settle() // and a further round, as a running monitor does

	back := map[string]string{}
	for k, v := range p.l.VDCM {
		back[v] = k
	}
	for k, v := range p.l.Entity {
		back[v] = k
	}
	rows, err := p.pool.Query(p.ctx, `SELECT id::text, 'ha/' || name FROM ha_group UNION ALL
		SELECT id::text, 'svc/' || name FROM service WHERE retired_at IS NULL`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		back[id] = name
	}
	rows.Close()

	var out strings.Builder
	// The services as the devices name and identify them.
	rows, err = p.pool.Query(p.ctx, `SELECT s.name, coalesce(s.channel_id, ''), coalesce(s.identity_basis, ''), coalesce(s.identity_confidence, 0)::text,
		coalesce(s.identity_reason, ''), s.functions::text,
		(SELECT string_agg(e.kind || ' ' || e.sw_ref || ' ' || v.name || ' ' || m.role, ', ' ORDER BY v.name, e.kind, e.sw_ref, m.role)
		   FROM service_member m JOIN entity e ON e.id = m.entity_id JOIN vdcm v ON v.id = e.vdcm_id WHERE m.service_id = s.id)
		FROM service s WHERE s.retired_at IS NULL ORDER BY s.name, 7`)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for rows.Next() {
		var name, ch, basis, conf, reason, fns, members string
		if err := rows.Scan(&name, &ch, &basis, &conf, &reason, &fns, &members); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "service %s channel=%q identity=%s %s %q functions=%s\n  members: %s\n", name, ch, basis, conf, reason, fns, members)
	}
	rows.Close()
	rows, err = p.pool.Query(p.ctx, `SELECT id::text FROM service WHERE retired_at IS NULL ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	// The stored path of every service.
	for _, id := range ids {
		st, err := p.ps.Get(p.ctx, id, path.Selector{})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&out, "path of %s:\n%s", back[id], canonical(t, st.Graph, back))
	}
	// The merged picture of ESPORT 1080 SDR N (prog-00), asked for by each of its members.
	var pictures []string
	for _, id := range ids {
		if !strings.HasPrefix(back[id], "svc/prog-0") || back[id] == "svc/prog-01" {
			continue
		}
		sh, err := p.ps.Shared(p.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		pictures = append(pictures, fmt.Sprintf("merged picture asked for by %s: label=%q services=%v skipped=%v branches=%d\n%s",
			back[id], sh.Label, names(sh.Services), sh.Skipped, sh.Branches, canonical(t, sh.Graph, back)))
		if len(sh.Services) != 3 || len(sh.Skipped) != 0 {
			t.Errorf("%s: the merged picture of %s draws %v and leaves out %+v; want all three members", in.name, back[id], names(sh.Services), sh.Skipped)
		}
		if sh.Label != "prog-02 / prog-00" {
			t.Errorf("%s: label %q, want both inputs by device", in.name, sh.Label)
		}
	}
	if len(pictures) != 3 {
		t.Fatalf("%s: %d ESPORT members, want 3:\n%s", in.name, len(pictures), out.String())
	}
	for _, pic := range pictures {
		out.WriteString(pic)
	}
	return out.String()
}

func names(ss []path.SharedService) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Name)
	}
	return out
}

// canonical is the JSON of a graph with every id replaced by its corpus name (also inside derived ids), the lists kept in id order
// re-sorted by the names, and the live state (health, computed at) left out.
func canonical(t *testing.T, g path.Graph, back map[string]string) string {
	t.Helper()
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	keys := make([]string, 0, len(back))
	for k := range back {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		s = strings.ReplaceAll(s, k, back[k])
	}
	var tree map[string]any
	if err := json.Unmarshal([]byte(s), &tree); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"edges", "unresolved", "loopbacks"} {
		list, _ := tree[k].([]any)
		sort.SliceStable(list, func(i, j int) bool {
			a, _ := list[i].(map[string]any)["id"].(string)
			b, _ := list[j].(map[string]any)["id"].(string)
			return a < b
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", " ")
	if err := enc.Encode(tree); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func lineDiff(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] {
			lo := max(0, i-8)
			return fmt.Sprintf("line %d\n--- want ---\n%s\n--- got ---\n%s", i+1, strings.Join(x[lo:min(len(x), i+4)], "\n"), strings.Join(y[lo:min(len(y), i+4)], "\n"))
		}
	}
	return fmt.Sprintf("%d lines and %d lines", len(x), len(y))
}

// newSaltedPipeline is newPipeline with corpusdb.LoadSalted; with renamed, the 1080 service of dev-02 (prog-00) is loaded as prog-99.
func newSaltedPipeline(t *testing.T, corpus, model, salt string, renamed bool) *pipeline {
	t.Helper()
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	dsn, drop, err := corpusdb.Scratch(ctx, base, "pp_esport")
	if err != nil {
		t.Skipf("no scratch database: %v", err)
	}
	t.Cleanup(drop)
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	c, err := corpusdb.Read(filepath.Join("testdata", "corpus", corpus+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if renamed {
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var cc correlation.Corpus
		if err := json.Unmarshal([]byte(strings.ReplaceAll(string(raw), "prog-00", "prog-99")), &cc); err != nil {
			t.Fatal(err)
		}
		c = cc
	}
	l, err := corpusdb.LoadSalted(ctx, pool, c, salt)
	if err != nil {
		t.Fatal(err)
	}
	if model != "" {
		if _, err := pool.Exec(ctx, `INSERT INTO app_setting (key, value) VALUES ('redundancy_model', jsonb_build_object('model', $1::text, 'fastLoopSeconds', 30))
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, model); err != nil {
			t.Fatal(err)
		}
	}
	mf := func(context.Context) string { return model }
	clk := clock.Real{}
	return &pipeline{t: t, ctx: ctx, pool: pool, l: l,
		eng: &correlation.Engine{Pool: pool, Clock: clk, Model: mf},
		syn: &service.Syncer{Pool: pool, Clock: clk, Model: mf},
		ps:  &path.Store{Pool: pool, Clock: clk, Model: mf}}
}
