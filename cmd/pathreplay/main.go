// Command pathreplay replays the real correlation engine over a read-only export of a lab (test/labexport) and says what it
// makes of it: the links, the services, and what differs from the stored rows. It reads files only (no database, no network).
//
//	pathreplay -export DIR [-model groups|legacy] [-no-name-twin] [-service NAME]
//	pathreplay -export DIR -db [-dsn BASE_DSN]   # the whole pipeline in a scratch database (VDCM_TEST_DATABASE_URL by default)
//
// With -db the export is loaded into a fresh scratch database (created next to the one the DSN names, dropped at the end) and the
// real engines run over it: correlation, the Syncer of every device, correlation again, the path store. It prints, for every service
// of the lab, what differs from the stored state (id, name, members, picture of the path) and what a further round would still write
// (nothing, when the engines are stable). It never touches the installation the export came from.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
	"vdcm-monitor/test/labexport"
)

func main() {
	dir := flag.String("export", "", "export directory")
	model := flag.String("model", "", "redundancy model (default: the one of the export)")
	noName := flag.Bool("no-name-twin", false, "switch the pair name join off")
	only := flag.String("service", "", "list only the services with this name")
	identity := flag.Bool("identity", false, "print the identity basis of every service and the services without a reliable identity (docs/DESIGN_PROGRAMME_LEVEL.md section 6)")
	vsOff := flag.String("vs", "", "with -db: also replay with the named rules off (programme-split, fallback-names, host-forms, safe-pairing, comma separated) and list what differs")
	db := flag.Bool("db", false, "replay the whole pipeline in a scratch database")
	dump := flag.String("dump", "", "with -db: write the replayed state of every live service (id, name, members with roles, picture, topology without link ids) to this file, one JSON line each, sorted by id, to compare two trees")
	dsn := flag.String("dsn", os.Getenv("VDCM_TEST_DATABASE_URL"), "DSN of a PostgreSQL server for the scratch database (with -db)")
	flag.Parse()
	if *db {
		os.Exit(replayDB(*dir, *dsn, *model, *noName, *only, *vsOff, *dump))
	}
	x, err := labexport.Read(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pathreplay:", err)
		os.Exit(1)
	}
	snap := x.Snapshot()
	if *model != "" {
		snap.Model = *model
	}
	snap.NoNameTwin = *noName
	out := correlation.Run(snap)
	if *identity {
		ids := correlation.ServiceIdentities(snap, out)
		counts := map[string]int{}
		bad := 0
		for _, si := range ids {
			counts[si.Basis]++
			if !si.Reliable {
				bad++
			}
		}
		fmt.Printf("# identity: %d services, %v, %d without a reliable identity\n", len(ids), counts, bad)
		for _, si := range ids {
			if !si.Reliable {
				fmt.Printf("%-14s %.2f %q %v %s\n", si.Basis, si.Confidence, si.Name, si.VDCMs, strings.Join(si.Reasons, "; "))
			}
		}
		return
	}
	ent := map[string]correlation.Entity{}
	for _, e := range snap.Entities {
		ent[e.ID] = e
	}
	dev := map[string]string{}
	for _, d := range snap.Devices {
		dev[d.ID] = d.Name
	}
	label := func(id string) string {
		e := ent[id]
		return dev[e.VDCMID] + ":" + string(e.Kind) + ":" + e.Name
	}
	stored := map[[2]string]correlation.StoredLink{}
	for _, l := range snap.Links {
		stored[[2]string{l.From, l.To}] = l
	}
	have := map[[2]string]bool{}
	fmt.Printf("# links computed: %d, stored: %d (model %s)\n", len(out.Links), len(snap.Links), snap.Model)
	for _, l := range out.Links {
		have[[2]string{l.From, l.To}] = true
		mark := "="
		if _, ok := stored[[2]string{l.From, l.To}]; !ok {
			mark = "+"
		}
		fmt.Printf("%s %s -> %s %s %s %.2f %s\n", mark, label(l.From), label(l.To), l.Rule, l.Status, l.Confidence, l.Explanation.Resolution)
	}
	for _, l := range snap.Links {
		if !have[[2]string{l.From, l.To}] {
			fmt.Printf("- %s -> %s %s %s %.2f\n", label(l.From), label(l.To), l.Rule, l.Status, l.Confidence)
		}
	}
	fmt.Printf("# services computed: %d, stored live: %d\n", len(out.Services.Services), len(snap.Services))
	var lines []string
	for _, s := range out.Services.Services {
		if *only != "" && !strings.EqualFold(s.Name, *only) {
			continue
		}
		var ds []string
		for _, v := range s.VDCMs {
			ds = append(ds, dev[v])
		}
		sort.Strings(ds)
		lines = append(lines, fmt.Sprintf("%s anchor=%s devices=%v stages=%d twins=%d segments=%d members=%d", s.Name, s.Anchor, ds, s.Stages, s.Twins, len(s.Segments), len(s.Members)))
	}
	sort.Strings(lines)
	fmt.Println(strings.Join(lines, "\n"))
}

func replayDB(dir, dsn, model string, noName bool, only, vs, dump string) int {
	ctx := context.Background()
	x, err := labexport.Read(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pathreplay:", err)
		return 1
	}
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "pathreplay: -db needs -dsn or VDCM_TEST_DATABASE_URL")
		return 2
	}
	scratch, drop, err := corpusdb.Scratch(ctx, dsn, "pathreplay")
	if err != nil {
		fmt.Fprintln(os.Stderr, "pathreplay:", err)
		return 1
	}
	defer drop()
	pool, err := store.Open(ctx, scratch)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pathreplay:", err)
		return 1
	}
	defer pool.Close()
	rep, err := labexport.Replay(ctx, pool, x, labexport.Options{Model: model, NameJoinOff: noName})
	if err != nil {
		fmt.Fprintln(os.Stderr, "pathreplay:", err)
		return 1
	}
	if vs != "" {
		scratch2, drop2, err := corpusdb.Scratch(ctx, dsn, "pathreplay")
		if err != nil {
			fmt.Fprintln(os.Stderr, "pathreplay:", err)
			return 1
		}
		defer drop2()
		pool2, err := store.Open(ctx, scratch2)
		if err != nil {
			fmt.Fprintln(os.Stderr, "pathreplay:", err)
			return 1
		}
		defer pool2.Close()
		o := labexport.Options{Model: model, NameJoinOff: noName}
		for _, r := range strings.Split(vs, ",") {
			switch strings.TrimSpace(r) {
			case "programme-split":
				o.NoProgrammeSplit = true
			case "fallback-names":
				o.NoFallbackNames = true
			case "host-forms":
				o.NoHostForms = true
			case "safe-pairing":
				o.NoSafePairing = true
			}
		}
		base, err := labexport.Replay(ctx, pool2, x, o)
		if err != nil {
			fmt.Fprintln(os.Stderr, "pathreplay:", err)
			return 1
		}
		bc := base.Counts()
		fmt.Printf("# rules off, against the stored lab state: %d created, %d retired (%d without a forward), %d kept with other members, %d paths with another topology (the replay has no live state: node_active, status flags)\n",
			bc.Created, bc.Retired, bc.RetiredNoForward, bc.MembersChanged, bc.PathsChanged)
		d := labexport.Compare(base, rep)
		fmt.Printf("# A = rules off (%s), B = rules on: %d services differ\n", vs, len(d))
		for _, l := range d {
			fmt.Println(l)
		}
	}
	if dump != "" {
		if err := writeDump(dump, rep); err != nil {
			fmt.Fprintln(os.Stderr, "pathreplay:", err)
			return 1
		}
	}
	fmt.Printf("# old (stored in the lab): %d live services; new: %d\n", len(rep.Old), len(rep.New))
	c := rep.Counts()
	fmt.Printf("# first run after the deploy would write: %d services created, %d retired (%d without a forward), %d kept with other members, %d paths with a new topology (new path versions), %d new paths\n",
		c.Created, c.Retired, c.RetiredNoForward, c.MembersChanged, c.PathsChanged, c.PathsNew)
	fmt.Printf("# identity (P5): the first run writes the identity of %d services (no event, no path version); %d live services have one at the end, %d of them unreliable (below %.2f)\n",
		rep.IdentityWritten, rep.IdentityStored, rep.IdentityUnreliable, service.ReliableIdentity)
	diff := rep.Diff(nil)
	fmt.Printf("# %d services differ\n", len(diff))
	for _, d := range diff {
		if only == "" || strings.Contains(strings.ToLower(d), strings.ToLower(only)) {
			fmt.Println(d)
		}
	}
	ids := make([]string, 0, len(rep.Churn))
	for id := range rep.Churn {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		name := ""
		if s := rep.New[id]; s != nil {
			name = s.Name
		}
		fmt.Printf("# NOT STABLE %s %q: %s\n", id, name, rep.Churn[id])
	}
	if rep.ChurnOther != "" {
		fmt.Println("# NOT STABLE:", rep.ChurnOther)
	}
	if len(ids) > 0 || rep.ChurnOther != "" {
		return 3
	}
	fmt.Println("# stable: a further round of the engines writes nothing")
	return 0
}

// writeDump writes rep.New as JSON lines sorted by service id (cmd/pathreplay -dump).
func writeDump(name string, rep *labexport.Report) error {
	ids := make([]string, 0, len(rep.New))
	for id := range rep.New {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	var b strings.Builder
	for _, id := range ids {
		s := rep.New[id]
		line, err := json.Marshal(struct {
			ID, Name, Health, Topology string
			Members, Sig               []string
		}{s.ID, s.Name, s.Health, s.SameTopology, s.Members, s.Sig})
		if err != nil {
			return err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return os.WriteFile(name, []byte(b.String()), 0o644)
}
