//go:build integration

package path

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/redgroup"
)

// The owner rule "backup chain health" on a real database: the FIESTA case of backupEnv. Source sends FIESTA and Jackpot,
// xCoder 01 takes FIESTA as the main input and the Jackpot stream as the TS backup input (an external leg). The chain
// behind that leg is the Jackpot path on Source: its input, its blocks, the output that feeds xCoder 01.

type feedEnv struct {
	*backupEnv
}

func setupFeed(t *testing.T) *feedEnv {
	t.Helper()
	resetFeedHolds()
	e := &feedEnv{setupBackup(t, false)}
	e.store.Model = func(context.Context) string { return appsettings.ModelGroups }
	e.exec(`INSERT INTO entity_status (entity_id, vdcm_id, flags, changed_at, observed_at) VALUES ($1::uuid,$2::uuid,'{"Input_TSLoss":0}'::jsonb,$3,$3)`, e.xSrc, e.vX, e.clk.Now())
	e.exec(`INSERT INTO entity_status (entity_id, vdcm_id, flags, changed_at, observed_at) VALUES ($1::uuid,$2::uuid,'{"Input_TSLoss":0}'::jsonb,$3,$3)`, e.viaB, e.vX, e.clk.Now())
	return e
}

// tick moves the clock past the freshness of the served graph and the gauges' age, and refreshes the gauges.
func (e *feedEnv) tick(d time.Duration) {
	e.clk.Advance(d)
	e.exec(`UPDATE entity_status SET observed_at = $1`, e.clk.Now())
}

func (e *feedEnv) alarmOn(entity, name, severity, category string) string {
	return e.id(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm',$2,$3,$4,$5,$6::uuid,$7,'open') RETURNING id::text`, e.vSrc, name+"-"+e.tag, name, severity, category, entity, e.clk.Now())
}

// getPath reads the served JSON of the path of a service.
func (e *feedEnv) getPath(id string, out any) int {
	e.t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/services/"+id+"/path", nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%v\n%s", err, rec.Body)
		}
	}
	return rec.Code
}

func (e *feedEnv) clearAlarm(id string) {
	e.exec(`UPDATE alarm SET state = 'cleared', cleared_at = $2 WHERE id::text = $1`, id, e.clk.Now())
}

// group is the input backup group of xCoder 01 in the served path of FIESTA.
func (e *feedEnv) group() RGroup {
	e.t.Helper()
	st, err := e.store.Current(e.ctx, e.fiesta)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, s := range st.Stages {
		for _, h := range s.Hops {
			for _, g := range h.Groups {
				if g.Level == redgroup.LevelInputTS && g.State != nil {
					return g
				}
			}
		}
	}
	e.t.Fatalf("no input_ts group with a state in %+v", st.Stages)
	return RGroup{}
}

func feedLegOf(g RGroup, entity string) redgroup.LegState {
	for _, l := range g.State.Legs {
		if l.EntityID == entity {
			return l
		}
	}
	return redgroup.LegState{Pos: -1}
}

func TestFeedOfAnExternalLegInTheServedPath(t *testing.T) {
	e := setupFeed(t)
	g := e.group()
	if g.State.State != redgroup.StateOK || g.State.Health != "OK" || g.State.BackupIssue != "" {
		t.Fatalf("everything fine: %+v", g.State)
	}
	bk := feedLegOf(g, e.viaB)
	if bk.Pos < 0 || bk.Feed == nil || bk.Feed.Health != "OK" || bk.Health != redgroup.LegOK {
		t.Fatalf("the backup leg shows its chain: %+v", bk)
	}
	if main := feedLegOf(g, e.xSrc); main.Feed != nil {
		t.Fatalf("the main's stream is in the service itself: %+v", main.Feed)
	}
	var kinds, ents []string
	for _, n := range bk.Feed.Nodes {
		kinds = append(kinds, n.Kind)
		ents = append(ents, n.EntityID)
		if n.Health != "OK" || n.VDCMName == "" || n.Label == "" {
			t.Errorf("node %+v", n)
		}
	}
	// Jackpot on Source: the input, the blocks of its gateway and the output that feeds xCoder 01; nothing of FIESTA.
	if kinds[0] != "input" || kinds[len(kinds)-1] != "output" || ents[len(ents)-1] != e.jeoTS || strings.Contains(strings.Join(ents, ","), e.fiestaTS) {
		t.Fatalf("chain %v %v", kinds, ents)
	}
	// The served graph is a JSON copy; the loader's feed also names the backup service (for the alarm texts).
	zero := 0
	loaded, err := LoadLegFeeds(e.ctx, e.pool, []redgroup.Group{{ID: "g", OwnerEntityID: e.xSrc, Level: redgroup.LevelInputTS, Selection: redgroup.SelectionSelect,
		Legs: []redgroup.Leg{{EntityID: e.xSrc, Role: redgroup.RoleMain}, {EntityID: e.viaB, Role: redgroup.RoleBackup, Index: 1, Parent: &zero}}}}, e.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if f := loaded["g"][1]; f == nil || f.Service != "Jackpot" || f.ServiceID != e.jeo || loaded["g"][0] != nil || len(loaded["g"]) != 1 {
		t.Fatalf("%+v", loaded)
	}

	// An alarm on the output of the backup chain: the backup is lost although its own input still sees a signal.
	e.tick(11 * time.Second)
	a := e.alarmOn(e.jeoTS, "TS Loss", "critical", "loss")
	e.tick(11 * time.Second)
	g = e.group()
	bk = feedLegOf(g, e.viaB)
	if bk.Health != redgroup.LegLost || g.State.State != redgroup.StateRedundancyLost || g.State.Health != "WARNING" || g.State.BackupIssue != redgroup.BackupIssueLost {
		t.Fatalf("chain ALARM: %+v", g.State)
	}
	if len(bk.Reasons) != 1 || !strings.HasPrefix(bk.Reasons[0], "feed chain: ") || !strings.Contains(bk.Reasons[0], "alarm TS Loss (critical)") {
		t.Fatalf("reasons %v", bk.Reasons)
	}
	if bk.Feed.Health != "ALARM" || len(bk.Feed.Reasons) != 1 {
		t.Fatalf("%+v", bk.Feed)
	}
	if main := feedLegOf(g, e.xSrc); main.Health != redgroup.LegOK || !main.Carrying {
		t.Fatalf("the main is not touched: %+v", main)
	}
	// and FIESTA itself is not alarmed by the backup service's problem (it is not on air)
	st, _ := e.store.Current(e.ctx, e.fiesta)
	for _, s := range st.Stages {
		for _, h := range s.Hops {
			for _, n := range h.Inputs {
				if n.Health == HealthAlarm {
					t.Errorf("a standby backup service must not alarm the main: %+v", n)
				}
			}
		}
	}

	// Hold-down: the alarm clears, the chain stays ALARM for 30 s from the last time it was seen bad.
	e.clearAlarm(a)
	e.tick(11 * time.Second)
	if g = e.group(); g.State.BackupIssue != redgroup.BackupIssueLost {
		t.Fatalf("held: %+v", g.State)
	}
	e.tick(11 * time.Second)
	if g = e.group(); g.State.BackupIssue != redgroup.BackupIssueLost {
		t.Fatalf("still held at 22 s: %+v", g.State)
	}
	e.tick(11 * time.Second)
	g = e.group()
	if g.State.BackupIssue != "" || g.State.State != redgroup.StateOK || g.State.Health != "OK" || feedLegOf(g, e.viaB).Health != redgroup.LegOK {
		t.Fatalf("released after 30 s: %+v", g.State)
	}
}

func TestFeedWarningIsDegradedAndUnknownIsNeither(t *testing.T) {
	e := setupFeed(t)
	// a minor alarm of a non-service-affecting category on the chain's output: WARNING
	e.alarmOn(e.jeoTS, "Bitrate low", "minor", "redundancy")
	e.tick(11 * time.Second)
	g := e.group()
	bk := feedLegOf(g, e.viaB)
	if bk.Health != redgroup.LegDegraded || g.State.BackupIssue != redgroup.BackupIssueDegraded || g.State.Health != "WARNING" || g.State.State != redgroup.StateOK {
		t.Fatalf("%+v", g.State)
	}
	if !strings.Contains(g.State.Note, "Backup #1 degraded: feed chain: ") || !strings.Contains(bk.Reasons[0], "alarm Bitrate low (minor)") {
		t.Fatalf("note %q reasons %v", g.State.Note, bk.Reasons)
	}

	// The device of the chain does not answer: unknown, shown, not lost and not degraded.
	resetFeedHolds()
	e.exec(`UPDATE alarm SET state = 'cleared', cleared_at = $1`, e.clk.Now())
	e.exec(`UPDATE vdcm SET rest_state = 'down', svc_metrics_state = 'down' WHERE id::text = $1`, e.vSrc)
	e.tick(11 * time.Second)
	g = e.group()
	bk = feedLegOf(g, e.viaB)
	if bk.Health != redgroup.LegOK || bk.Feed == nil || bk.Feed.Health != "UNKNOWN" || g.State.BackupIssue != "" || g.State.Health != "OK" {
		t.Fatalf("%+v %+v", g.State, bk.Feed)
	}
	if !strings.Contains(strings.Join(bk.Reasons, "|"), "unknown: the device does not answer") {
		t.Fatalf("reasons %v", bk.Reasons)
	}
}

func TestFeedWhenTheBackupIsOnAir(t *testing.T) {
	e := setupFeed(t)
	// the device takes the backup input: the leg carries; a chain ALARM with a good gauge on the leg is not a lost carrying leg
	e.exec(`UPDATE entity_edge SET active = true WHERE kind = 'ts_backup'`)
	e.exec(`UPDATE entity_status SET flags = '{"Input_TSLoss":0,"Input_InBackup":1}'::jsonb WHERE entity_id::text = $1`, e.xSrc)
	e.alarmOn(e.jeoTS, "TS Loss", "critical", "loss")
	e.tick(11 * time.Second)
	g := e.group()
	bk := feedLegOf(g, e.viaB)
	if !bk.Carrying || bk.Health != redgroup.LegDegraded || g.State.State == redgroup.StateCarryingLost || g.State.State == redgroup.StateBothLost || g.State.BackupIssue != "" {
		t.Fatalf("%+v", g.State)
	}
	if !strings.Contains(g.State.Note, "The carrying leg #1 is degraded") {
		t.Fatalf("note %q", g.State.Note)
	}
}

func TestFeedNeedsAResolvedSender(t *testing.T) {
	e := setupFeed(t)
	e.exec(`UPDATE alarm SET state = 'cleared'`)
	e.alarmOn(e.jeoTS, "TS Loss", "critical", "loss")
	// no link: nobody is known to send, the leg is judged on its own input as before
	e.exec(`DELETE FROM link WHERE to_entity::text = $1`, e.viaB)
	e.tick(11 * time.Second)
	g := e.group()
	if bk := feedLegOf(g, e.viaB); bk.Feed != nil || bk.Health != redgroup.LegOK || g.State.BackupIssue != "" {
		t.Fatalf("%+v", g.State)
	}
	// an ambiguous link names no sender either
	e.exec(`INSERT INTO link (from_entity, to_entity, rule, confidence, status, explanation) VALUES ($1::uuid,$2::uuid,'udp',0.5,'ambiguous','{}'::jsonb)`, e.jeoTS, e.viaB)
	e.tick(11 * time.Second)
	if bk := feedLegOf(e.group(), e.viaB); bk.Feed != nil {
		t.Fatalf("%+v", bk.Feed)
	}
}

func TestFeedJSONOfTheServedPath(t *testing.T) {
	e := setupFeed(t)
	e.alarmOn(e.jeoTS, "TS Loss", "critical", "loss")
	e.tick(11 * time.Second)
	var r struct {
		Stages []struct {
			Hops []struct {
				Groups []struct {
					State struct {
						BackupIssue string `json:"backupIssue"`
						Health      string `json:"health"`
						Legs        []struct {
							EntityID string `json:"entityId"`
							Health   string `json:"health"`
							Feed     *struct {
								Nodes []map[string]any `json:"nodes"`
								Heal  string           `json:"health"`
								Why   []string         `json:"reasons"`
							} `json:"feed"`
						} `json:"legs"`
					} `json:"state"`
				} `json:"groups"`
			} `json:"hops"`
		} `json:"stages"`
	}
	if code := e.getPath(e.fiesta, &r); code != 200 {
		t.Fatal(code)
	}
	found := false
	for _, s := range r.Stages {
		for _, h := range s.Hops {
			for _, g := range h.Groups {
				for _, l := range g.State.Legs {
					if l.Feed == nil {
						continue
					}
					found = true
					if g.State.BackupIssue != "lost" || g.State.Health != "WARNING" || l.Health != "lost" || l.Feed.Heal != "ALARM" || len(l.Feed.Why) != 1 {
						t.Fatalf("%+v", g.State)
					}
					for _, n := range l.Feed.Nodes {
						if len(n) < 6 || n["kind"] == nil || n["entityId"] == nil || n["vdcmId"] == nil || n["vdcmName"] == nil || n["label"] == nil || n["health"] == nil {
							t.Fatalf("node %v", n)
						}
					}
					raw, _ := json.Marshal(l.Feed)
					if strings.Contains(string(raw), "serviceId") {
						t.Fatalf("%s", raw)
					}
				}
			}
		}
	}
	if !found {
		t.Fatal("no leg with a feed in the JSON of the path")
	}
}
