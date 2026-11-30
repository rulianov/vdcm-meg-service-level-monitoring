// Package corpusdb loads a correlation corpus (internal/correlation/testdata/corpus/*.json: the devices, entities, keys and
// in-device edges of a real installation with every identifying value replaced) into a SCRATCH database and brings it to
// the state a running monitor of the legacy model would have: one Syncer run per device and one correlation run, so that
// the stored services, links and keys exist. It is the fixture of the cmd/corrplan tests and of the wiring test of
// cmd/vdcm-monitor; nothing in it belongs to a production binary.
//
// The redundancy group tables are left empty on purpose: that is the database a lab has before the discovery of this
// release has run, and what cmd/corrplan has to cope with.
package corpusdb

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// CorpusDir is where the corpus files are, relative to the repository root.
const CorpusDir = "internal/correlation/testdata/corpus"

// Read reads one corpus file.
func Read(path string) (correlation.Corpus, error) {
	var c correlation.Corpus
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return c, nil
}

// Loaded says which row every corpus id became.
type Loaded struct {
	VDCM   map[string]string // corpus device id -> vdcm.id
	Entity map[string]string // corpus entity id -> entity.id
}

// id is a deterministic UUID (version 8 layout) of the parts.
func id(parts ...string) string {
	h := sha256.Sum256([]byte("corpusdb/" + strings.Join(parts, "/")))
	h[6] = h[6]&0x0f | 0x80
	h[8] = h[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", h[0:4], h[4:6], h[6:8], h[8:10], h[10:16])
}

// Load writes the corpus into the (empty, migrated) database behind pool. Ids are derived from the corpus ids, so a
// second load of the same corpus into an empty database gives the same ids.
func Load(ctx context.Context, pool *pgxpool.Pool, c correlation.Corpus) (*Loaded, error) {
	return LoadSalted(ctx, pool, c, "")
}

// LoadSalted is Load with ids derived from the salt as well: another salt gives the same devices and entities other ids, in
// another sort order, as another installation that watches the same devices would (an internal note that is not part of this repository).
// The empty salt is Load.
func LoadSalted(ctx context.Context, pool *pgxpool.Pool, c correlation.Corpus, salt string) (*Loaded, error) {
	id := func(parts ...string) string {
		if salt != "" {
			parts = append([]string{"salt", salt}, parts...)
		}
		return id(parts...)
	}
	l := &Loaded{VDCM: map[string]string{}, Entity: map[string]string{}}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	haGroup := map[string]string{} // corpus ha group id -> ha_group.id
	haMembers := map[string]int{}
	for _, d := range c.Devices {
		if d.HAGroup != "" && haGroup[d.HAGroup] == "" {
			gid := id("ha", d.HAGroup)
			haGroup[d.HAGroup] = gid
		}
	}
	// Two devices form a pair, more form a pool, unless the corpus says what the group is (HAType, HAMode).
	count := map[string]int{}
	for _, d := range c.Devices {
		count[d.HAGroup]++
	}
	declared := map[string]correlation.Device{}
	for _, d := range c.Devices {
		if d.HAGroup != "" && d.HAType != "" {
			declared[d.HAGroup] = d
		}
	}
	gids := make([]string, 0, len(haGroup))
	for k := range haGroup {
		gids = append(gids, k)
	}
	sort.Strings(gids)
	for _, k := range gids {
		typ, mode := "pair", "active_standby"
		if count[k] > 2 {
			typ = "pool"
		}
		if d, ok := declared[k]; ok {
			typ = d.HAType
			if d.HAMode != "" {
				mode = d.HAMode
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ha_group (id, name, type, mode) VALUES ($1, $2, $3, $4)`, haGroup[k], "corpus-"+k, typ, mode); err != nil {
			return nil, fmt.Errorf("ha_group: %w", err)
		}
	}
	devs := append([]correlation.Device(nil), c.Devices...)
	sort.Slice(devs, func(i, j int) bool { return devs[i].ID < devs[j].ID })
	for n, d := range devs {
		vid := id("vdcm", d.ID)
		l.VDCM[d.ID] = vid
		host := fmt.Sprintf("10.254.%d.%d", n/250, n%250+1) // never a data address of the corpus
		if d.Host != "" {
			host = d.Host // a device the corpus registers by name (or by its own address)
		}
		deviceName := ""
		if len(d.Aliases) > 0 {
			deviceName = d.Aliases[0]
		}
		var grp any
		role := "standalone"
		if g := haGroup[d.HAGroup]; g != "" && d.HAGroup != "" {
			grp = g
			if haMembers[d.HAGroup] == 0 {
				role = "main"
			} else {
				role = "backup"
			}
			haMembers[d.HAGroup]++
		}
		if _, err := tx.Exec(ctx, `INSERT INTO vdcm (id, name, mgmt_host, rest_state, svc_metrics_state, ha_group_id, ha_role, device_name)
			VALUES ($1, $2, $3, 'up', 'up', $4, $5, $6)`, vid, d.Name, host, grp, role, deviceName); err != nil {
			return nil, fmt.Errorf("vdcm %s: %w", d.Name, err)
		}
		if len(d.Addrs) > 0 {
			if _, err := tx.Exec(ctx, `INSERT INTO vdcm_interface (vdcm_id, name, ip_addresses) VALUES ($1, 'Data1', $2)`, vid, d.Addrs); err != nil {
				return nil, fmt.Errorf("vdcm_interface %s: %w", d.Name, err)
			}
		}
	}

	var b pgx.Batch
	for _, e := range c.Entities {
		eid := id("entity", e.ID)
		l.Entity[e.ID] = eid
		vid, ok := l.VDCM[e.VDCMID]
		if !ok {
			return nil, fmt.Errorf("entity %s: unknown device %s", e.ID, e.VDCMID)
		}
		attrs, _ := json.Marshal(e.Attrs)
		if e.Attrs == nil {
			attrs = []byte("{}")
		}
		b.Queue(`INSERT INTO entity (id, vdcm_id, kind, native_id, sw_ref, name, protocol, attrs) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			eid, vid, string(e.Kind), e.NativeID, e.SwRef, e.Name, e.Protocol, attrs)
	}
	if err := flush(ctx, tx, &b, "entity"); err != nil {
		return nil, err
	}
	for _, e := range c.Entities {
		for _, k := range append(append([]correlation.Key(nil), e.Keys...), e.Derived...) {
			attrs, _ := json.Marshal(k.Attrs)
			if k.Attrs == nil {
				attrs = []byte("{}")
			}
			b.Queue(`INSERT INTO correlation_key (entity_id, key_type, key_value, direction, attrs) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`,
				l.Entity[e.ID], k.Type, k.Value, k.Direction, attrs)
		}
	}
	if err := flush(ctx, tx, &b, "correlation_key"); err != nil {
		return nil, err
	}
	for _, e := range emulateEdgeState(c) {
		from, to := l.Entity[e.From], l.Entity[e.To]
		if from == "" || to == "" {
			return nil, fmt.Errorf("edge %s -> %s: unknown entity", e.From, e.To)
		}
		attrs, _ := json.Marshal(e.attrs)
		if e.attrs == nil {
			attrs = []byte("{}")
		}
		b.Queue(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`,
			from, to, string(e.Kind), e.active, attrs)
	}
	if err := flush(ctx, tx, &b, "entity_edge"); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return l, nil
}

func flush(ctx context.Context, tx pgx.Tx, b *pgx.Batch, what string) error {
	if b.Len() == 0 {
		return nil
	}
	res := tx.SendBatch(ctx, b)
	defer res.Close()
	for i := 0; i < b.Len(); i++ {
		if _, err := res.Exec(); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	*b = pgx.Batch{}
	return nil
}

// Settle brings the database to the stored state of the legacy model: the Syncer of every device, then the correlation
// engine, each under the legacy model (no Model function), as a monitor that has never heard of the redundancy rebuild does.
func Settle(ctx context.Context, pool *pgxpool.Pool, l *Loaded) error {
	// The correlation engine of this release stores the identity of a service (migration 00034). A scratch database held back at an older
	// schema (ScratchAt) has no such columns: add them as the migration does, so that the engine can run on it. IF NOT EXISTS: the migration
	// that is applied later finds them there.
	for _, c := range []string{"identity_basis text", "identity_confidence real", "identity_reason text"} {
		if _, err := pool.Exec(ctx, `ALTER TABLE service ADD COLUMN IF NOT EXISTS `+c); err != nil {
			return fmt.Errorf("identity columns: %w", err)
		}
	}
	clk := clock.Real{}
	syn := &service.Syncer{Pool: pool, Clock: clk}
	ids := make([]string, 0, len(l.VDCM))
	for _, v := range l.VDCM {
		ids = append(ids, v)
	}
	sort.Strings(ids)
	for _, v := range ids {
		if _, err := syn.Sync(ctx, v); err != nil {
			return fmt.Errorf("sync %s: %w", v, err)
		}
	}
	eng := &correlation.Engine{Pool: pool, Clock: clk}
	if _, err := eng.RunOnce(ctx, true); err != nil {
		return fmt.Errorf("correlation: %w", err)
	}
	for _, v := range ids {
		if _, err := syn.Sync(ctx, v); err != nil {
			return fmt.Errorf("sync %s: %w", v, err)
		}
	}
	return nil
}

// Scratch creates a fresh, migrated database next to the one baseDSN names (CREATE DATABASE on the same server, through
// its "postgres" database) and returns its URL and a function that drops it. The tests that read the whole database
// (cmd/corrplan, the wiring test) need it empty: a shared test database holds the rows other tests leave behind.
func Scratch(ctx context.Context, baseDSN, prefix string) (dsn string, drop func(), err error) {
	return ScratchAt(ctx, baseDSN, prefix, 0)
}

// ScratchAt is Scratch migrated only up to the given version (0: every migration). A lab that has not been deployed with
// this release is at version 28: no group, splice or shadow table exists.
func ScratchAt(ctx context.Context, baseDSN, prefix string, version int64) (dsn string, drop func(), err error) {
	u, err := url.Parse(baseDSN)
	if err != nil {
		return "", nil, err
	}
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", nil, err
	}
	name := fmt.Sprintf("%s_%x", prefix, rnd)
	admin := *u
	admin.Path = "/postgres"
	conn, err := pgx.Connect(ctx, admin.String())
	if err != nil {
		return "", nil, fmt.Errorf("connect to create a scratch database: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		return "", nil, fmt.Errorf("create database %s: %w", name, err)
	}
	drop = func() {
		c, err := pgx.Connect(context.Background(), admin.String())
		if err != nil {
			return
		}
		defer c.Close(context.Background())
		_, _ = c.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	}
	nu := *u
	nu.Path = "/" + name
	if version == 0 {
		err = store.Migrate(ctx, nu.String())
	} else {
		err = migrateTo(ctx, nu.String(), version)
	}
	if err != nil {
		drop()
		return "", nil, err
	}
	return nu.String(), drop, nil
}

// edgeRow is a corpus edge with the state the adapter stores on it.
type edgeRow struct {
	correlation.Edge
	active *bool
	attrs  map[string]any
}

// emulateEdgeState gives the corpus edges the attributes and the activity that the adapter writes on a real inventory and
// that the corpus format leaves out (it keeps the kind of an edge only): the alternateSourceId of the main edge of a
// processing or output service that has alternates or backups, the alternateSourceId and "of" of its backup and alternate
// edges, and the activity of the legs (the main carries, every backup and alternate stands by: an ordinary healthy day).
// Without it redgroup.FromEdges cannot rebuild the svc_alternate and out_alternate groups of a database that was loaded
// from a corpus, which is the shape of the lab before the discovery of this release has run.
func emulateEdgeState(c correlation.Corpus) []edgeRow {
	ent := map[string]correlation.Entity{}
	for _, e := range c.Entities {
		ent[e.ID] = e
	}
	yes, no := true, false
	owners := map[string]bool{}
	for _, e := range c.Edges {
		switch e.Kind {
		case "backup", "alternate", "merge":
			if k := ent[e.To].Kind; k == "processing_service" || k == "output_service" {
				owners[e.To] = true
			}
		}
	}
	mainOf := map[string]string{} // owner -> native id of the main leg
	for _, e := range c.Edges {
		if owners[e.To] && (e.Kind == "processes" || e.Kind == "routes") {
			mainOf[e.To] = ent[e.From].NativeID
		}
	}
	next := map[string]int{} // owner -> next alternateSourceId
	rows := make([]edgeRow, 0, len(c.Edges))
	for _, e := range c.Edges {
		r := edgeRow{Edge: e}
		switch e.Kind {
		case "ts_backup":
			r.active = &no
			r.attrs = map[string]any{}
			if v, ok := ent[e.To].Attrs["backupIndex"]; ok {
				r.attrs["index"] = v
			}
		case "processes", "routes":
			if owners[e.To] {
				r.active = &yes
				r.attrs = map[string]any{"alternateSourceId": 0}
			}
		case "alternate":
			if owners[e.To] {
				next[e.To]++
				r.active = &no
				r.attrs = map[string]any{"alternateSourceId": next[e.To]}
			}
		case "backup":
			if owners[e.To] {
				r.active = &no
				r.attrs = map[string]any{"of": mainOf[e.To], "alternateSourceId": 0}
			}
		}
		rows = append(rows, r)
	}
	return rows
}

func migrateTo(ctx context.Context, dsn string, version int64) error {
	sub, err := fs.Sub(store.Migrations(), "migrations")
	if err != nil {
		return err
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, db, sub)
	if err != nil {
		return err
	}
	if _, err := p.UpTo(ctx, version); err != nil {
		return fmt.Errorf("migrate to %d: %w", version, err)
	}
	return nil
}
