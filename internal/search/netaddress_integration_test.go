//go:build integration

package search

import (
	"context"
	"testing"
)

// Typing the real port of a listener, or the real address of a caller, finds the stream; the internal port still does.
func TestSearchFindsTheNetworkAddress(t *testing.T) {
	e := setup(t)
	row := func(dst *string, sql string, args ...any) {
		t.Helper()
		if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(dst); err != nil {
			t.Fatalf("%v\n%s", err, sql)
		}
	}
	var v, svc, rist, caller string
	row(&v, `INSERT INTO vdcm (name, mgmt_host, health) VALUES ('Gateway','10.1.1.5','OK') RETURNING id::text`)
	row(&svc, `INSERT INTO service (name, channel_id, health) VALUES ('Feed','CH-9','OK') RETURNING id::text`)
	// The attributes as the adapter writes them (internal/adapter/vdcm/netendpoint.go).
	row(&rist, `INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1,'output_ts','o1','RIST :26000','RIST',
		'{"metricTS":":26000","mode":"Listener","receptionPort":34004,"netEndpoint":{"mode":"listener","port":34004},"netAddress":":34004"}') RETURNING id::text`, v)
	row(&caller, `INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1,'source','s1','SRT caller 192.0.2.16:34001','SRT',
		'{"metricTS":":25005","mode":"Caller","sourceIp":"192.0.2.16","sourceUdp":34001,"netEndpoint":{"mode":"caller","host":"192.0.2.16","port":34001},"netAddress":"192.0.2.16:34001"}') RETURNING id::text`, v)
	e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1,$2,'output_ts'),($1,$3,'source')`, svc, rist, caller)

	cases := []struct{ q, entity, matchedOn string }{
		{"34004", rist, "network address"},
		{":34004", rist, "network address"},
		{"192.0.2.16:34001", caller, "network address"},
		{":26000", rist, "TS address"},
		{":25005", caller, "TS address"},
	}
	for _, c := range cases {
		var r Response
		if code := e.get(c.q, "", &r); code != 200 {
			t.Fatalf("%q: status %d", c.q, code)
		}
		ad := group(r, "address")
		if ad == nil || ad.Total != 1 || ad.Items[0].EntityID != c.entity || ad.Items[0].MatchedOn != c.matchedOn {
			t.Errorf("%q: addresses %+v, want entity %s matched on %q", c.q, ad, c.entity, c.matchedOn)
		}
		if sv := group(r, "service"); sv == nil || sv.Total != 1 || sv.Items[0].ID != svc || sv.Items[0].MatchedOn != c.matchedOn {
			t.Errorf("%q: services %+v", c.q, sv)
		}
	}
}
