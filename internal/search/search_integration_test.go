//go:build integration

package search

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/store"
)

type fakeGuard struct{}

func (fakeGuard) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := auth.Role(r.Header.Get("X-Test-Role"))
		if role == "" {
			w.WriteHeader(401)
			return
		}
		if !role.AtLeast(min) {
			w.WriteHeader(403)
			return
		}
		next(w, r)
	})
}

type env struct {
	t    *testing.T
	pool *pgxpool.Pool
	mux  *http.ServeMux
}

func (e *env) get(q string, extra string, out *Response) int {
	e.t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/search?q="+url.QueryEscape(q)+extra, nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%v\n%s", err, rec.Body)
		}
	}
	return rec.Code
}

func (e *env) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatalf("%v\n%s", err, sql)
	}
}

func group(r Response, kind string) *Group {
	for i := range r.Groups {
		if r.Groups[i].Kind == kind {
			return &r.Groups[i]
		}
	}
	return nil
}

// setup uses a private database: it is emptied first.
func setup(t *testing.T) *env {
	t.Helper()
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if _, err := pool.Exec(ctx, `TRUNCATE vdcm, service CASCADE`); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	(&Handlers{Pool: pool, Auth: fakeGuard{}}).Register(mux)
	return &env{t: t, pool: pool, mux: mux}
}

func TestSearchIntegration(t *testing.T) {
	e := setup(t)
	var v1, v2, gone, s1, s2, s3, retired, eSrc, eOut, eOrphan, alarmID string
	row := func(dst *string, sql string, args ...any) {
		t.Helper()
		if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(dst); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	row(&v1, `INSERT INTO vdcm (name, mgmt_host, device_name, tags, health) VALUES ('MUX-Rack-1','10.1.1.5','dcm-mux-a','{"edge","Studio-A"}','ALARM') RETURNING id::text`)
	row(&v2, `INSERT INTO vdcm (name, mgmt_host, device_name, health) VALUES ('Playout','10.1.2.9','dcm-play','OK') RETURNING id::text`)
	row(&gone, `INSERT INTO vdcm (name, mgmt_host, removed_at) VALUES ('MUX-removed','10.1.9.9', now()) RETURNING id::text`)
	e.exec(`INSERT INTO vdcm_interface (vdcm_id, name, ip_addresses) VALUES ($1,'Data1','{"192.168.77.4"}')`, v2)

	row(&s1, `INSERT INTO service (name, channel_id, health) VALUES ('MUX 1 Main','CH-001','ALARM') RETURNING id::text`)
	row(&s2, `INSERT INTO service (name, channel_id, health) VALUES ('News HD','muxfeed','OK') RETURNING id::text`)
	row(&s3, `INSERT INTO service (name, channel_id, health) VALUES ('Sports','CH-003','OK') RETURNING id::text`)
	row(&retired, `INSERT INTO service (name, channel_id, retired_at) VALUES ('MUX old','', now()) RETURNING id::text`)

	row(&eSrc, `INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1,'source','src1','', '{"metricTS":"233.5.5.5:50000","sender":"10.9.9.9"}') RETURNING id::text`, v1)
	row(&eOut, `INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1,'output_ts','out1','Out 233', '{"metricTS":"239.7.7.7:5000"}') RETURNING id::text`, v1)
	row(&eOrphan, `INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1,'input_service','orph','Orphan MUX feed','{}') RETURNING id::text`, v2)
	e.exec(`INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1,'profile','p1','mux profile','{}')`, v1)
	var eSports string
	row(&eSports, `INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1,'input_service','sp','Sports in','{"serviceUserName":"Sports Premium","interface":"Data2"}') RETURNING id::text`, v2)
	e.exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1,$2),($3,$4),($5,$6)`, s1, eSrc, s2, eOut, s3, eSports)

	row(&alarmID, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, subject, detail, opened_at, state)
		VALUES ($1,'vdcm','k1','Mux buffer underflow','major','board 3','{"TS":"233.5.5.5:50000","n":3}', now(), 'open') RETURNING id::text`, v1)
	e.exec(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, subject, detail, opened_at, state)
		VALUES ($1,'vdcm','k2','Old mux alarm','minor','', '[]', now(), 'cleared'), ($1,'vdcm','k3','PTS error','warning','','[1]', now(), 'open')`, v1)

	t.Run("short query is empty", func(t *testing.T) {
		for _, q := range []string{"", "m", " m "} {
			var r Response
			if c := e.get(q, "", &r); c != 200 || len(r.Groups) != 0 {
				t.Fatalf("%q: %d %+v", q, c, r)
			}
		}
	})

	t.Run("mux: services rank exact/prefix/substring, retired and removed left out", func(t *testing.T) {
		var r Response
		if c := e.get("MUX", "", &r); c != 200 {
			t.Fatal(c)
		}
		if r.Query != "MUX" {
			t.Fatalf("query %q", r.Query)
		}
		svc := group(r, "service")
		if svc == nil || svc.Total != 2 {
			t.Fatalf("services %+v", svc)
		}
		// "MUX 1 Main" is a prefix match; "News HD" matches by its channel id "muxfeed" (prefix too, but name first by order)
		ids := []string{svc.Items[0].ID, svc.Items[1].ID}
		if ids[0] != s1 || ids[1] != s2 {
			t.Fatalf("order %v want %v", ids, []string{s1, s2})
		}
		if svc.Items[0].MatchedOn != "name" || svc.Items[1].MatchedOn != "channel ID" || svc.Items[0].ServiceID != s1 || svc.Items[0].Health != "ALARM" {
			t.Fatalf("%+v", svc.Items)
		}
		vd := group(r, "vdcm")
		if vd == nil || vd.Total != 1 || vd.Items[0].ID != v1 { // the removed vDCM is not listed
			t.Fatalf("vdcms %+v", vd)
		}
		if vd.Items[0].VDCMID != v1 || vd.Items[0].MatchedOn != "name" {
			t.Fatalf("%+v", vd.Items[0])
		}
		ad := group(r, "address")
		if ad == nil || ad.Total != 1 || ad.Items[0].EntityID != eOrphan || ad.Items[0].VDCMID != v2 || ad.Items[0].ServiceID != "" {
			t.Fatalf("addresses %+v", ad) // the orphan entity (no service) matches by name; the profile is never listed
		}
		al := group(r, "alarm")
		if al == nil || al.Total != 1 || al.Items[0].ID != alarmID || al.Items[0].Severity != "major" {
			t.Fatalf("alarms %+v", al) // the cleared one is not listed
		}
		// order of the groups
		kinds := []string{}
		for _, g := range r.Groups {
			kinds = append(kinds, g.Kind)
		}
		if fmt.Sprint(kinds) != "[service vdcm address alarm]" {
			t.Fatalf("groups %v", kinds)
		}
	})

	t.Run("addresses", func(t *testing.T) {
		var r Response
		e.get("233.5.5.5", "", &r)
		ad := group(r, "address")
		if ad == nil || ad.Total != 1 || ad.Items[0].EntityID != eSrc || ad.Items[0].ServiceID != s1 || ad.Items[0].MatchedOn != "TS address" || ad.Items[0].Title != "233.5.5.5:50000" {
			t.Fatalf("%+v", ad)
		}
		// the service owning that entity is found by the address as well
		svc := group(r, "service")
		if svc == nil || svc.Total != 1 || svc.Items[0].ID != s1 || svc.Items[0].MatchedOn != "TS address" {
			t.Fatalf("%+v", svc)
		}
		// a vDCM interface address finds the vDCM, not the entities
		r = Response{}
		e.get("192.168.77", "", &r)
		vd := group(r, "vdcm")
		if vd == nil || vd.Items[0].ID != v2 || vd.Items[0].MatchedOn != "interface address" {
			t.Fatalf("%+v", vd)
		}
		// the alarm's detail value
		r = Response{}
		e.get("50000", "", &r)
		if al := group(r, "alarm"); al == nil || al.Items[0].MatchedOn != "detail" {
			t.Fatalf("%+v", al)
		}
	})

	t.Run("tags, entity attrs on services, case", func(t *testing.T) {
		var r Response
		e.get("studio-a", "", &r)
		if vd := group(r, "vdcm"); vd == nil || vd.Items[0].ID != v1 || vd.Items[0].MatchedOn != "tag" || vd.Items[0].Matched != "Studio-A" {
			t.Fatalf("%+v", vd)
		}
		r = Response{}
		e.get("SPORTS PREMIUM", "", &r)
		if svc := group(r, "service"); svc == nil || svc.Items[0].ID != s3 || svc.Items[0].MatchedOn != "service name" {
			t.Fatalf("%+v", svc)
		}
	})

	t.Run("wildcards are literal", func(t *testing.T) {
		var r Response
		if c := e.get("%%", "", &r); c != 200 || len(r.Groups) != 0 {
			t.Fatalf("%d %+v", c, r)
		}
		r = Response{}
		e.get("m_x", "", &r)
		if len(r.Groups) != 0 {
			t.Fatalf("%+v", r)
		}
		r = Response{}
		if c := e.get("'; DROP TABLE vdcm; --", "", &r); c != 200 || len(r.Groups) != 0 {
			t.Fatal(c)
		}
		var n int
		if err := e.pool.QueryRow(context.Background(), `SELECT count(*) FROM vdcm`).Scan(&n); err != nil || n != 3 {
			t.Fatal(n, err)
		}
	})

	t.Run("quotes and backslashes in the query", func(t *testing.T) {
		e.exec(`INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1,'output_ts','q1','', $2::jsonb)`, v2, `{"url":"rtmp://x/a\\b\"c"}`)
		for _, q := range []string{`a\b"c`, `b"c`} {
			var r Response
			e.get(q, "", &r)
			if ad := group(r, "address"); ad == nil || ad.Total != 1 || ad.Items[0].MatchedOn != "URL" {
				t.Fatalf("%q: %+v", q, ad)
			}
		}
	})

	t.Run("limit keeps the true total", func(t *testing.T) {
		for i := range 12 {
			e.exec(`INSERT INTO service (name, channel_id) VALUES ($1,'')`, fmt.Sprintf("bulk-%02d", i))
		}
		var r Response
		e.get("bulk", "", &r)
		if g := group(r, "service"); g == nil || g.Total != 12 || len(g.Items) != defaultPerKind {
			t.Fatalf("%+v", g)
		}
		r = Response{}
		e.get("bulk", "&limit=3", &r)
		if g := group(r, "service"); len(g.Items) != 3 || g.Total != 12 {
			t.Fatalf("%+v", g)
		}
		if c := e.get("bulk", "&limit=0", nil); c != 400 {
			t.Fatal(c)
		}
		if c := e.get("bulk", "&limit=21", nil); c != 400 {
			t.Fatal(c)
		}
	})

	t.Run("auth and length", func(t *testing.T) {
		req := httptest.NewRequest("GET", "/api/v1/search?q=mux", nil)
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, req)
		if rec.Code != 401 {
			t.Fatal(rec.Code)
		}
		long := make([]byte, 200)
		for i := range long {
			long[i] = 'a'
		}
		if c := e.get(string(long), "", nil); c != 400 {
			t.Fatal(c)
		}
	})
}
