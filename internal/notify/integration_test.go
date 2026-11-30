//go:build integration

package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// These tests run the notifier against PostgreSQL: the SQL of PGStore and
// ConfigStore, the cursor, the grouping window, suppression by a window and a
// silence, the reminder, the delivery log, and MAINTENANCE health. They need
// VDCM_TEST_DATABASE_URL (a database of their own: the first Evaluate puts the
// cursor at the end of alarm_event) and skip without it. Channels are fake
// senders: nothing leaves the machine.

type pgRig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	cfg  *ConfigStore
	pg   *PGStore
	clk  *clock.Fake
	tag  string

	vdcm, entity, svc string
	sender            *recSender
	n                 *Notifier
}

func newPGRig(t *testing.T) *pgRig {
	t.Helper()
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	r := &pgRig{t: t, ctx: ctx, pool: pool, cfg: &ConfigStore{Pool: pool}, pg: NewPGStore(pool), tag: hex.EncodeToString(b), sender: &recSender{}}
	r.clk = clock.NewFake(time.Now().UTC().Truncate(time.Second))
	r.n = &Notifier{Store: r.pg, Clock: r.clk, Keys: testKeys(t), BaseURL: "https://mon.example",
		NewSender: func(string, ChannelConfig, ChannelSecrets) (Sender, error) { return r.sender, nil }}
	t.Cleanup(r.cleanup)

	r.exec(`INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, svc_metrics_state) VALUES ($1,$2,8443,'up','up')`, "nt-vdcm-"+r.tag, "10.250."+r.tag[:2]+"."+r.tag[2:4])
	r.must(r.pool.QueryRow(ctx, `SELECT id::text FROM vdcm WHERE name=$1`, "nt-vdcm-"+r.tag).Scan(&r.vdcm))
	r.must(r.pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,'output_service',$2,'Out 1') RETURNING id::text`, r.vdcm, "e-"+r.tag).Scan(&r.entity))
	r.must(r.pool.QueryRow(ctx, `INSERT INTO service (name, tags) VALUES ($1, ARRAY['premium']) RETURNING id::text`, "nt-svc-"+r.tag).Scan(&r.svc))
	r.exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, r.svc, r.entity)
	return r
}

func (r *pgRig) must(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *pgRig) exec(q string, args ...any) {
	r.t.Helper()
	_, err := r.pool.Exec(r.ctx, q, args...)
	r.must(err)
}

func (r *pgRig) cleanup() {
	ctx := context.Background()
	for _, q := range []string{
		`DELETE FROM notification_attempt WHERE delivery_id IN (SELECT id FROM notification_delivery WHERE channel_id IN (SELECT id FROM notification_channel WHERE name LIKE 'nt-%` + r.tag + `'))`,
		`DELETE FROM notification_delivery WHERE channel_id IN (SELECT id FROM notification_channel WHERE name LIKE 'nt-%` + r.tag + `')`,
		`DELETE FROM notification_item WHERE rule_id IN (SELECT id FROM notification_rule WHERE name LIKE 'nt-%` + r.tag + `')`,
		`DELETE FROM notification_alarm_state WHERE rule_id IN (SELECT id FROM notification_rule WHERE name LIKE 'nt-%` + r.tag + `')`,
		`DELETE FROM notification_rule WHERE name LIKE 'nt-%` + r.tag + `'`,
		`DELETE FROM notification_channel WHERE name LIKE 'nt-%` + r.tag + `'`,
		`DELETE FROM silence WHERE created_by = 'nt-` + r.tag + `'`,
		`DELETE FROM maintenance_window WHERE created_by = 'nt-` + r.tag + `'`,
		`DELETE FROM service WHERE name = 'nt-svc-` + r.tag + `'`,
		`DELETE FROM vdcm WHERE name = 'nt-vdcm-` + r.tag + `'`,
	} {
		_, _ = r.pool.Exec(ctx, q)
	}
}

func (r *pgRig) channel(name string) ChannelRecord {
	enc, err := EncryptSecrets(testKeys(r.t), ChannelSecrets{WebhookURL: "https://hooks.example/services/T/B/PGSECRET"})
	r.must(err)
	c, err := r.cfg.CreateChannel(r.ctx, ChannelRecord{Name: "nt-" + name + r.tag, Type: TypeSlack, Enabled: true, SecretEnc: enc})
	r.must(err)
	return c
}

func (r *pgRig) rule(name string, ch ChannelRecord, f func(*Rule)) Rule {
	rule := Rule{Name: "nt-" + name + r.tag, Enabled: true, ChannelIDs: []string{ch.ID}, GroupWaitS: 30, RepeatS: 0}
	if f != nil {
		f(&rule)
	}
	out, err := r.cfg.CreateRule(r.ctx, rule)
	r.must(err)
	return out
}

// alarm inserts an open alarm bound to the rig's entity and its raised event.
func (r *pgRig) alarm(name, sev string) string {
	var id string
	r.must(r.pool.QueryRow(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm',$2,$3,$4,'loss',$5::uuid,$6,'open') RETURNING id::text`, r.vdcm, name+r.tag, name, sev, r.entity, r.clk.Now()).Scan(&id))
	r.event(id, "raised")
	return id
}

func (r *pgRig) event(alarmID, kind string) {
	r.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,$3,'engine','{}')`, alarmID, r.clk.Now(), kind)
}

func (r *pgRig) tick() {
	r.t.Helper()
	r.must(r.n.Tick(r.ctx))
}

func (r *pgRig) count(q string, args ...any) int {
	var n int
	r.must(r.pool.QueryRow(r.ctx, q, args...).Scan(&n))
	return n
}

func TestPGNotifierEndToEnd(t *testing.T) {
	r := newPGRig(t)
	ch := r.channel("slack")
	r.rule("rule", ch, func(x *Rule) { x.RepeatS = 3600; x.NotifyOnResolve = true; x.Match.ServiceTags = []string{"premium"} })
	r.tick() // initialises the cursor at the end of alarm_event

	id := r.alarm("Input lost", "major")
	r.tick()
	if len(r.sender.sent()) != 0 {
		t.Fatal("sent before the grouping window ended")
	}
	r.clk.Advance(31 * time.Second)
	r.tick()
	msgs := r.sender.sent()
	if len(msgs) != 1 || msgs[0].Total != 1 || msgs[0].Alarms[0].Services[0] != "nt-svc-"+r.tag || msgs[0].Alarms[0].Where != "nt-vdcm-"+r.tag+" › Out 1" {
		t.Fatalf("messages: %+v", msgs)
	}
	if !strings.HasSuffix(msgs[0].Link, "/alarms?alarm="+id) {
		t.Errorf("link = %q", msgs[0].Link)
	}
	if r.count(`SELECT count(*) FROM notification_delivery WHERE channel_id=$1::uuid AND status='sent' AND attempts=1`, ch.ID) != 1 ||
		r.count(`SELECT count(*) FROM notification_attempt a JOIN notification_delivery d ON d.id=a.delivery_id WHERE d.channel_id=$1::uuid AND a.ok`, ch.ID) != 1 {
		t.Error("the delivery and its attempt are not logged")
	}
	// A second pass does not send it again.
	r.clk.Advance(time.Minute)
	r.tick()
	if len(r.sender.sent()) != 1 {
		t.Fatal("sent twice")
	}
	// The reminder, an hour later.
	r.clk.Advance(time.Hour)
	r.tick()
	r.clk.Advance(31 * time.Second)
	r.tick()
	if msgs := r.sender.sent(); len(msgs) != 2 || msgs[1].Event != EventRepeat {
		t.Fatalf("want a reminder, got %+v", msgs)
	}
	// Acknowledged: the next reminder is held back.
	r.exec(`UPDATE alarm SET ack_by='op', ack_at=$2 WHERE id=$1::uuid`, id, r.clk.Now())
	r.clk.Advance(time.Hour + 31*time.Second)
	r.tick()
	r.clk.Advance(31 * time.Second)
	r.tick()
	if len(r.sender.sent()) != 2 {
		t.Fatal("a reminder for an acknowledged alarm")
	}
	// Cleared: the resolve goes out.
	r.exec(`UPDATE alarm SET state='cleared', cleared_at=$2 WHERE id=$1::uuid`, id, r.clk.Now())
	r.event(id, "cleared")
	r.tick()
	r.clk.Advance(31 * time.Second)
	r.tick()
	if msgs := r.sender.sent(); len(msgs) != 3 || msgs[2].Event != EventCleared {
		t.Fatalf("want a resolve, got %+v", msgs)
	}
}

func TestPGSuppressionAndDedupe(t *testing.T) {
	r := newPGRig(t)
	ch := r.channel("slack")
	rule := r.rule("rule", ch, func(x *Rule) { x.GroupWaitS = 0 })
	r.tick()

	w, err := (&maintenance.Store{Pool: r.pool}).Create(r.ctx, maintenance.Window{Scope: maintenance.Scope{ServiceIDs: []string{r.svc}},
		Start: r.clk.Now().Add(-time.Hour), End: r.clk.Now().Add(time.Hour), TZ: "UTC", Reason: "switch upgrade", CreatedBy: "nt-" + r.tag})
	r.must(err)
	r.alarm("Input lost", "major")
	r.tick()
	if len(r.sender.sent()) != 0 {
		t.Fatal("sent during a maintenance window")
	}
	var note, status string
	r.must(r.pool.QueryRow(r.ctx, `SELECT status, note FROM notification_delivery WHERE rule_id=$1::uuid`, rule.ID).Scan(&status, &note))
	if status != StatusSuppressed || !strings.Contains(note, w.ID) || !strings.Contains(note, "switch upgrade") {
		t.Errorf("suppressed row: %s %q", status, note)
	}
	// Re-reading the same events (a lost cursor) adds no second row.
	r.exec(`UPDATE outbox_consumer SET last_seq = 0 WHERE name = $1`, cursorName)
	r.n.started = false
	r.tick()
	if n := r.count(`SELECT count(*) FROM notification_delivery WHERE rule_id=$1::uuid`, rule.ID); n != 1 {
		t.Errorf("suppressed rows after a replay: %d", n)
	}

	// A silence by service name pattern.
	sl, err := r.cfg.CreateSilence(r.ctx, Silence{Matcher: SilenceMatcher{AlarmName: "Output*"}, Start: r.clk.Now().Add(-time.Minute), End: r.clk.Now().Add(time.Hour), Reason: "noise", CreatedBy: "nt-" + r.tag})
	r.must(err)
	r.must((&maintenance.Store{Pool: r.pool}).Delete(r.ctx, w.ID))
	r.alarm("Output lost", "major")
	r.tick()
	if len(r.sender.sent()) != 0 || r.count(`SELECT count(*) FROM notification_delivery WHERE rule_id=$1::uuid AND note LIKE '%'||$2||'%'`, rule.ID, sl.ID) != 1 {
		t.Error("the silence did not suppress and log")
	}
	ended, err := r.cfg.EndSilence(r.ctx, sl.ID, r.clk.Now())
	r.must(err)
	if !ended {
		t.Error("an active silence should be ended, not deleted")
	}
	r.alarm("Output bitrate", "major") // matches no longer
	r.tick()
	if len(r.sender.sent()) != 1 {
		t.Errorf("after the silence ended: %d messages", len(r.sender.sent()))
	}
}

func TestPGMaintenanceHealth(t *testing.T) {
	r := newPGRig(t)
	ms := &maintenance.Store{Pool: r.pool}
	hu := &service.HealthUpdater{Pool: r.pool, Clock: r.clk, Maintenance: ms.CoveredServices}
	w, err := ms.Create(r.ctx, maintenance.Window{Scope: maintenance.Scope{VDCMIDs: []string{r.vdcm}}, Start: r.clk.Now().Add(-time.Minute), End: r.clk.Now().Add(time.Hour),
		TZ: "UTC", Reason: "patching", CreatedBy: "nt-" + r.tag})
	r.must(err)
	_, err = hu.Refresh(r.ctx)
	r.must(err)
	var health string
	r.must(r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE id=$1::uuid`, r.svc).Scan(&health))
	if health != service.HealthMaintenance {
		t.Fatalf("health = %s, want MAINTENANCE (every vDCM of the service is in the window)", health)
	}
	r.must(ms.Delete(r.ctx, w.ID))
	_, err = hu.Refresh(r.ctx)
	r.must(err)
	r.must(r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE id=$1::uuid`, r.svc).Scan(&health))
	if health == service.HealthMaintenance {
		t.Error("still MAINTENANCE after the window was removed")
	}
}

func TestPGConfigStore(t *testing.T) {
	r := newPGRig(t)
	a := r.channel("a")
	if _, err := r.cfg.CreateChannel(r.ctx, ChannelRecord{Name: a.Name, Type: TypeWebhook, Enabled: true}); err != ErrNameTaken {
		t.Errorf("duplicate channel name: %v", err)
	}
	r1 := r.rule("one", a, nil)
	r2 := r.rule("two", a, nil)
	r.must(r.cfg.ReorderRules(r.ctx, mustIDs(t, r, r2.ID, r1.ID)))
	got, err := r.cfg.Rules(r.ctx)
	r.must(err)
	var order []string
	for _, x := range got {
		if strings.HasSuffix(x.Name, r.tag) {
			order = append(order, x.Name)
		}
	}
	if len(order) != 2 || order[0] != r2.Name {
		t.Errorf("order = %v", order)
	}
	// Deleting the channel removes it from the rules.
	r.must(r.cfg.DeleteChannel(r.ctx, a.ID))
	if x, _ := r.cfg.Rule(r.ctx, r1.ID); len(x.ChannelIDs) != 0 {
		t.Errorf("rule still lists the channel: %v", x.ChannelIDs)
	}
	// The delivery log of a test send, with filters.
	b := r.channel("b")
	now := r.clk.Now()
	d := Delivery{ID: newID(), CreatedAt: now, ChannelID: b.ID, Event: EventTest, Status: StatusSent, SentAt: &now, AlarmCount: 1,
		Payload: DeliveryPayload{Rule: "", Event: EventTest, Alarms: []AlarmFacts{SampleAlarm(now)}, Total: 1}}
	r.must(r.cfg.RecordTest(r.ctx, d, Attempt{At: now, OK: true, HTTPStatus: 200, DurationMS: 12}))
	page, err := r.cfg.Deliveries(r.ctx, DeliveryFilter{ChannelID: b.ID, Statuses: []string{StatusSent}, From: now.Add(-time.Hour), Q: "sample alarm", Limit: 10})
	r.must(err)
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ChannelName != b.Name {
		t.Fatalf("page = %+v", page)
	}
	det, attempts, err := r.cfg.DeliveryDetail(r.ctx, d.ID)
	r.must(err)
	if det.Event != EventTest || len(attempts) != 1 || attempts[0].HTTPStatus != 200 {
		t.Errorf("detail = %+v %+v", det, attempts)
	}
	if page, _ := r.cfg.Deliveries(r.ctx, DeliveryFilter{ChannelID: b.ID, Statuses: []string{StatusFailed}, Limit: 10}); page.Total != 0 {
		t.Error("status filter")
	}
	if _, _, err := r.cfg.DeliveryDetail(r.ctx, newID()); err != ErrNotFound {
		t.Errorf("unknown delivery: %v", err)
	}
}

func mustIDs(t *testing.T, r *pgRig, first, second string) []string {
	t.Helper()
	// ReorderRules wants every rule in the table, so list the other ones too.
	all, err := r.cfg.Rules(r.ctx)
	r.must(err)
	ids := []string{first, second}
	for _, x := range all {
		if x.ID != first && x.ID != second {
			ids = append(ids, x.ID)
		}
	}
	return ids
}
