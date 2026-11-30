package diskhealth

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/retention"
)

// FSStat is the result of a statfs.
type FSStat struct {
	TotalBytes, UsedBytes, AvailBytes uint64
	FSID                              string
}

// PGQuerier is the part of the connection pool the measurement uses. It only reads.
type PGQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Measurer takes a Snapshot: statfs of the configured data directories, the report of VictoriaMetrics, the sizes
// PostgreSQL holds. It is used by one goroutine at a time (the service serialises calls).
type Measurer struct {
	// Paths maps a volume (CompPostgres, CompVM) to a directory on it; see PathsFromEnv.
	Paths map[string]string
	// Shared maps a volume without a directory of its own to the volume whose disk it is on (SharedFromEnv). Its
	// reading is then the other volume's, marked Assumed: the monitor trusts the setting, it cannot check it.
	Shared map[string]string
	// Stat reads a filesystem (default Statfs).
	Stat func(path string) (FSStat, error)
	// TSDBURL is VictoriaMetrics' base URL; empty: no metrics store.
	TSDBURL string
	HTTP    *http.Client
	PG      PGQuerier
	// History reads the monitor's own gauges back; nil: no oldest-sample figure.
	History HistoryReader
	// TableEvery is how often the table sizes are refreshed (default 5 minutes).
	TableEvery time.Duration

	mu        sync.Mutex // Measure may be called by the loop and by an API request
	tables    []TableSize
	tablesAt  time.Time
	vmExtra   vmExtra
	vmExtraAt time.Time
}

// vmExtra are the slow-changing facts about VictoriaMetrics, refreshed every few minutes.
type vmExtra struct {
	series    int64
	retention string
	days      float64
	oldest    *time.Time
}

func (m *Measurer) stat() func(string) (FSStat, error) {
	if m.Stat != nil {
		return m.Stat
	}
	return Statfs
}

func (m *Measurer) hc() *http.Client {
	if m.HTTP != nil {
		return m.HTTP
	}
	return &http.Client{Timeout: 8 * time.Second}
}

// PathsFromEnv parses VDCM_MON_DISK_PATHS: "postgres=/mnt/pgdata,victoriametrics=/mnt/vmdata". An empty value is
// no paths. Unknown volume names and relative paths are errors, so a typo does not silently measure nothing.
func PathsFromEnv(v string) (map[string]string, error) {
	out := map[string]string{}
	v = strings.TrimSpace(v)
	if v == "" {
		return out, nil
	}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, path, ok := strings.Cut(part, "=")
		name, path = strings.TrimSpace(name), strings.TrimSpace(path)
		if !ok || name == "" || path == "" {
			return nil, fmt.Errorf("VDCM_MON_DISK_PATHS: want name=path pairs, got %q", part)
		}
		if !has(volumeNames, name) {
			return nil, fmt.Errorf("VDCM_MON_DISK_PATHS: unknown volume %q (use %s)", name, strings.Join(volumeNames, " or "))
		}
		if !strings.HasPrefix(path, "/") {
			return nil, fmt.Errorf("VDCM_MON_DISK_PATHS: %s must be an absolute path", name)
		}
		out[name] = path
	}
	return out, nil
}

// SharedFromEnv parses VDCM_MON_DISK_SHARED: "postgres=victoriametrics" says that PostgreSQL's data is on the same disk
// as VictoriaMetrics' (different folders, one filesystem), so the free space measured for one is the free space of the
// other. It is for a deployment that cannot mount the data directories into the monitor (Kubernetes). An empty value is
// none; unknown names and a volume shared with itself are errors.
func SharedFromEnv(v string) (map[string]string, error) {
	out := map[string]string{}
	v = strings.TrimSpace(v)
	if v == "" {
		return out, nil
	}
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, with, ok := strings.Cut(part, "=")
		name, with = strings.TrimSpace(name), strings.TrimSpace(with)
		if !ok || name == "" || with == "" {
			return nil, fmt.Errorf("VDCM_MON_DISK_SHARED: want volume=volume pairs such as postgres=victoriametrics, got %q", part)
		}
		if !has(volumeNames, name) || !has(volumeNames, with) {
			return nil, fmt.Errorf("VDCM_MON_DISK_SHARED: unknown volume in %q (use %s)", part, strings.Join(volumeNames, " or "))
		}
		if name == with {
			return nil, fmt.Errorf("VDCM_MON_DISK_SHARED: %s cannot share a disk with itself", name)
		}
		out[name] = with
	}
	return out, nil
}

// Expected lists the volumes that should be readable: those with a configured path or a shared disk, and
// VictoriaMetrics whenever a metrics store is configured (its own report is the fallback). PostgreSQL without a path is
// not expected: nothing is wrong, the monitor just cannot see its disk, and the report says so.
func (m *Measurer) Expected() []string {
	var out []string
	for _, v := range volumeNames {
		if m.Paths[v] != "" || m.Shared[v] != "" || (v == CompVM && m.TSDBURL != "") {
			out = append(out, v)
		}
	}
	return out
}

// Measure takes one snapshot. It never fails as a whole: what could not be read is in Readings (Err) and Unmeasured.
func (m *Measurer) Measure(ctx context.Context, now time.Time) Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap := Snapshot{At: now, Readings: []Reading{}, Disks: []Disk{}, Unmeasured: []Unmeasured{}}

	// What the stores hold. VictoriaMetrics' /metrics also carries its own view of its disk.
	var vm vmMetrics
	var vmErr error
	if m.TSDBURL != "" {
		vm, vmErr = m.fetchVM(ctx)
	}
	snap.VM = m.vmSizes(ctx, now, vm, vmErr)
	snap.Postgres = m.pgSizes(ctx, now)

	for _, name := range volumeNames {
		r, ok := m.readVolume(name, vm, vmErr)
		if ok {
			snap.Readings = append(snap.Readings, r)
			continue
		}
		snap.Unmeasured = append(snap.Unmeasured, Unmeasured{Volume: name, Configured: m.Paths[name] != "" || m.Shared[name] != "" || (name == CompVM && m.TSDBURL != ""), Reason: r.Err})
	}
	snap.Disks = buildDisks(snap.Readings, snap.Postgres, snap.VM)
	// A failed configured volume is also listed as a reading with an error, so the evaluator can count it.
	for _, u := range snap.Unmeasured {
		if u.Configured {
			snap.Readings = append(snap.Readings, Reading{Volume: u.Volume, Err: u.Reason})
		}
	}
	return snap
}

// readVolume reads one volume (readOwn); a volume with no directory of its own that the setting puts on another
// volume's disk takes that volume's reading. A configured directory that cannot be read is a failure, never replaced
// by the setting: a real measurement that breaks must be seen.
func (m *Measurer) readVolume(name string, vm vmMetrics, vmErr error) (Reading, bool) {
	r, ok := m.readOwn(name, vm, vmErr)
	if ok || m.Paths[name] != "" {
		return r, ok
	}
	with := m.Shared[name]
	if with == "" {
		return r, false
	}
	sr, sok := m.readOwn(with, vm, vmErr)
	if !sok {
		return Reading{Volume: name, Err: fmt.Sprintf("shares the disk of %s, which cannot be read: %s", with, sr.Err)}, false
	}
	sr.Volume, sr.Assumed = name, true
	return sr, true
}

// readOwn reads one volume: its configured directory first, then the store's own report. ok is false when
// nothing could be read; the Reading then carries the reason.
func (m *Measurer) readOwn(name string, vm vmMetrics, vmErr error) (Reading, bool) {
	var statErr string
	if p := m.Paths[name]; p != "" {
		st, err := m.stat()(p)
		if err == nil {
			return Reading{Volume: name, Method: "statfs", Path: p, TotalBytes: st.TotalBytes, FreeBytes: st.AvailBytes, UsedBytes: st.UsedBytes,
				FSID: st.FSID, ReadOnly: name == CompVM && vm.ReadOnly}, true
		}
		statErr = fmt.Sprintf("cannot read %s: %v", p, err)
	}
	if name == CompVM && m.TSDBURL != "" {
		switch {
		case vmErr != nil:
			if statErr != "" {
				return Reading{Volume: name, Err: statErr + "; " + vmErr.Error()}, false
			}
			return Reading{Volume: name, Err: vmErr.Error()}, false
		case vm.HaveDisk:
			used := uint64(0)
			if vm.Total > vm.Free {
				used = vm.Total - vm.Free
			}
			return Reading{Volume: name, Method: "vm-metrics", Path: vm.Path, TotalBytes: vm.Total, FreeBytes: vm.Free, UsedBytes: used, ReadOnly: vm.ReadOnly}, true
		default:
			return Reading{Volume: name, Err: "the metrics store does not report its disk space"}, false
		}
	}
	if statErr != "" {
		return Reading{Volume: name, Err: statErr}, false
	}
	return Reading{Volume: name, Err: "no data directory is mounted for it (set VDCM_MON_DISK_PATHS)"}, false
}

// ---- VictoriaMetrics ------------------------------------------------------------------------

type vmMetrics struct {
	HaveDisk    bool
	Path        string
	Free, Total uint64
	Limit       uint64
	ReadOnly    bool
	DataBytes   uint64
	HaveData    bool
}

// ParseVMMetrics reads the disk figures out of VictoriaMetrics' /metrics text: the free and total space of its
// storage path, the free-space limit below which it refuses writes, the read-only flag, and the size of its data.
func ParseVMMetrics(r io.Reader) (vmMetrics, error) {
	var out vmMetrics
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' || !strings.HasPrefix(line, "vm_") {
			continue
		}
		name, rest, ok := strings.Cut(line, " ")
		if !ok {
			// A name with labels holds spaces only inside quotes; split on the last space instead.
			i := strings.LastIndexByte(line, ' ')
			if i < 0 {
				continue
			}
			name, rest = line[:i], line[i+1:]
		}
		metric, labels := name, ""
		if i := strings.IndexByte(name, '{'); i >= 0 {
			metric, labels = name[:i], name[i:]
			// Labels may contain spaces (version strings): the value is the last field.
			rest = line[strings.LastIndexByte(line, ' ')+1:]
		}
		switch metric {
		case "vm_free_disk_space_bytes", "vm_total_disk_space_bytes", "vm_free_disk_space_limit_bytes", "vm_storage_is_read_only", "vm_data_size_bytes":
		default:
			continue
		}
		v, err := strconv.ParseFloat(strings.Fields(rest)[0], 64)
		if err != nil || math.IsNaN(v) || v < 0 {
			continue
		}
		path := labelValue(labels, "path")
		switch metric {
		case "vm_free_disk_space_bytes":
			if !out.HaveDisk || out.Path == path {
				out.Free, out.Path, out.HaveDisk = uint64(v), path, true
			}
		case "vm_total_disk_space_bytes":
			if out.Path == "" || out.Path == path {
				out.Total = uint64(v)
			}
		case "vm_free_disk_space_limit_bytes":
			out.Limit = uint64(v)
		case "vm_storage_is_read_only":
			out.ReadOnly = out.ReadOnly || v > 0
		case "vm_data_size_bytes":
			out.DataBytes += uint64(v)
			out.HaveData = true
		}
	}
	if err := sc.Err(); err != nil {
		return out, err
	}
	if out.HaveDisk && out.Total == 0 {
		out.HaveDisk = false // without the total the free space has no scale
	}
	return out, nil
}

func labelValue(labels, key string) string {
	i := strings.Index(labels, key+`="`)
	if i < 0 {
		return ""
	}
	rest := labels[i+len(key)+2:]
	if j := strings.IndexByte(rest, '"'); j >= 0 {
		return rest[:j]
	}
	return ""
}

func (m *Measurer) fetchVM(ctx context.Context) (vmMetrics, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(m.TSDBURL, "/")+"/metrics", nil)
	if err != nil {
		return vmMetrics{}, fmt.Errorf("invalid tsdb_url")
	}
	res, err := m.hc().Do(req)
	if err != nil {
		return vmMetrics{}, fmt.Errorf("the metrics store cannot be reached")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return vmMetrics{}, fmt.Errorf("the metrics store answered %d for /metrics", res.StatusCode)
	}
	return ParseVMMetrics(io.LimitReader(res.Body, 32<<20))
}

// vmSizes assembles what is shown about VictoriaMetrics; the slow facts are refreshed every five minutes.
func (m *Measurer) vmSizes(ctx context.Context, now time.Time, vm vmMetrics, vmErr error) VMSizes {
	if m.TSDBURL == "" {
		return VMSizes{}
	}
	out := VMSizes{Reachable: vmErr == nil, DataBytes: vm.DataBytes, FreeLimitBytes: vm.Limit, ReadOnly: vm.ReadOnly}
	if vmErr != nil {
		out.Error = vmErr.Error()
		return out
	}
	if m.vmExtraAt.IsZero() || now.Sub(m.vmExtraAt) >= m.tableEvery() {
		m.vmExtraAt = now
		m.vmExtra = m.fetchVMExtra(ctx, now)
	}
	out.Series, out.Retention, out.RetentionD, out.OldestSample = m.vmExtra.series, m.vmExtra.retention, m.vmExtra.days, m.vmExtra.oldest
	return out
}

func (m *Measurer) fetchVMExtra(ctx context.Context, now time.Time) vmExtra {
	var e vmExtra
	info := retention.FetchVMInfo(ctx, m.hc(), m.TSDBURL)
	e.retention, e.days = info.Retention, info.Days
	e.series = m.fetchSeriesCount(ctx)
	if m.History != nil {
		// The first sample of our own gauge: how far back the history we can fit a trend to reaches.
		if s, err := m.History.Query(ctx, `min(tfirst_over_time(vdcm_monitor_disk_total_bytes[400d]))`, now); err == nil && len(s) > 0 && s[0].Point.T > 0 {
			t := time.Unix(int64(s[0].Point.V), 0).UTC()
			e.oldest = &t
		}
	}
	return e
}

// fetchSeriesCount asks VictoriaMetrics how many series it holds; 0 when it does not say.
func (m *Measurer) fetchSeriesCount(ctx context.Context) int64 {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(m.TSDBURL, "/")+"/api/v1/status/tsdb?topN=1", nil)
	if err != nil {
		return 0
	}
	res, err := m.hc().Do(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	var body struct {
		Data struct {
			TotalSeries int64 `json:"totalSeries"`
		} `json:"data"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&body) != nil {
		return 0
	}
	return body.Data.TotalSeries
}

// ---- PostgreSQL -----------------------------------------------------------------------------

func (m *Measurer) tableEvery() time.Duration {
	if m.TableEvery > 0 {
		return m.TableEvery
	}
	return 5 * time.Minute
}

const (
	sqlPGSizes = `SELECT pg_database_size(current_database()),
		coalesce((SELECT sum(pg_database_size(oid)) FROM pg_database WHERE datallowconn), 0)::bigint`
	// pg_ls_waldir needs superuser or pg_monitor: asked separately so that a refusal costs only the WAL figure.
	sqlPGWAL = `SELECT coalesce(sum(size), 0)::bigint FROM pg_ls_waldir()`
	// Partitions are rolled up into their parent table; indexes and TOAST are part of the table's size.
	sqlPGTables = `SELECT coalesce(p.relname, c.relname), sum(pg_total_relation_size(c.oid))::bigint, greatest(sum(c.reltuples), 0)::bigint
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_inherits i ON i.inhrelid = c.oid LEFT JOIN pg_class p ON p.oid = i.inhparent
		WHERE c.relkind IN ('r','m') AND n.nspname NOT IN ('pg_catalog','information_schema') AND n.nspname NOT LIKE 'pg_toast%'
		GROUP BY 1 ORDER BY 2 DESC LIMIT 8`
)

func (m *Measurer) pgSizes(ctx context.Context, now time.Time) PGSizes {
	if m.PG == nil {
		return PGSizes{TopTables: []TableSize{}, Error: "no database connection"}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out := PGSizes{TopTables: []TableSize{}}
	var db, cluster int64
	if err := m.PG.QueryRow(ctx, sqlPGSizes).Scan(&db, &cluster); err != nil {
		out.Error = "the database sizes cannot be read"
		return out
	}
	out.Reachable, out.DatabaseBytes, out.ClusterBytes = true, uint64(db), uint64(cluster)
	var wal int64
	if err := m.PG.QueryRow(ctx, sqlPGWAL).Scan(&wal); err == nil {
		out.WALBytes, out.WALKnown = uint64(wal), true
	}
	if m.tablesAt.IsZero() || now.Sub(m.tablesAt) >= m.tableEvery() {
		if rows, err := m.PG.Query(ctx, sqlPGTables); err == nil {
			var ts []TableSize
			for rows.Next() {
				var t TableSize
				var b int64
				if rows.Scan(&t.Name, &b, &t.Rows) == nil {
					t.Bytes = uint64(b)
					ts = append(ts, t)
				}
			}
			rows.Close()
			m.tables, m.tablesAt = ts, now
		}
	}
	out.TopTables = append(out.TopTables, m.tables...)
	return out
}

// ---- disks ----------------------------------------------------------------------------------

// buildDisks groups the readings into distinct filesystems and splits each into its components.
func buildDisks(readings []Reading, pg PGSizes, vm VMSizes) []Disk {
	type group struct {
		readings []Reading
	}
	var groups []*group
	byFS := map[string]*group{}
	var noID []Reading
	for _, r := range readings {
		if r.Err != "" || r.TotalBytes == 0 {
			continue
		}
		if r.FSID == "" {
			noID = append(noID, r)
			continue
		}
		g := byFS[r.FSID]
		if g == nil {
			g = &group{}
			byFS[r.FSID] = g
			groups = append(groups, g)
		}
		g.readings = append(g.readings, r)
	}
	// A reading without a filesystem id (VictoriaMetrics' own report) joins a statfs disk of about the same size and
	// free space (sameDisk). This only affects the presentation: the alarm takes the worst disk and never adds free space up.
	for _, r := range noID {
		var home *group
		for _, g := range groups {
			if sameDisk(g.readings[0], r) {
				home = g
				break
			}
		}
		if home == nil {
			home = &group{}
			groups = append(groups, home)
		}
		home.readings = append(home.readings, r)
	}

	disks := make([]Disk, 0, len(groups))
	for _, g := range groups {
		sort.Slice(g.readings, func(i, j int) bool { return g.readings[i].Volume < g.readings[j].Volume })
		best := g.readings[0]
		for _, r := range g.readings { // statfs is more exact than a report
			if r.Method == "statfs" {
				best = r
				break
			}
		}
		d := Disk{Method: best.Method, Path: best.Path, TotalBytes: best.TotalBytes, FreeBytes: best.FreeBytes, UsedBytes: best.UsedBytes, Components: []Slice{}}
		for _, r := range g.readings {
			d.Volumes = append(d.Volumes, r.Volume)
			d.ReadOnly = d.ReadOnly || r.ReadOnly
			if r.Assumed {
				d.Assumed = append(d.Assumed, r.Volume)
			}
		}
		d.ID = strings.Join(d.Volumes, "+")
		if d.TotalBytes > 0 {
			d.PercentFree = math.Round(float64(d.FreeBytes)/float64(d.TotalBytes)*1000) / 10
		}
		var known uint64
		if has(d.Volumes, CompPostgres) && pg.Reachable {
			d.Components = append(d.Components, Slice{CompPostgres, pg.TotalBytes()})
			known += pg.TotalBytes()
		}
		if has(d.Volumes, CompVM) && vm.Reachable {
			d.Components = append(d.Components, Slice{CompVM, vm.DataBytes})
			known += vm.DataBytes
		}
		other := uint64(0)
		if d.UsedBytes > known {
			other = d.UsedBytes - known
		}
		d.Components = append(d.Components, Slice{CompOther, other})
		d.Level = LevelOK.String()
		disks = append(disks, d)
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].ID < disks[j].ID })
	return disks
}

// sameDisk reports whether two readings are probably the same filesystem: free space within 1 GiB (both count what a
// regular user can write) and totals within 10 % (VictoriaMetrics counts the root reservation, statfs here does not).
func sameDisk(a, b Reading) bool {
	if a.TotalBytes == 0 || b.TotalBytes == 0 {
		return false
	}
	hi, lo := float64(a.TotalBytes), float64(b.TotalBytes)
	if lo > hi {
		hi, lo = lo, hi
	}
	if (hi-lo)/hi > 0.10 {
		return false
	}
	df := math.Abs(float64(a.FreeBytes) - float64(b.FreeBytes))
	return df <= gib
}
