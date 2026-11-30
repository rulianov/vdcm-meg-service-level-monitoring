package tsdb

import (
	"context"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClientQueryRange(t *testing.T) {
	var form map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		form = map[string]string{"query": r.Form.Get("query"), "start": r.Form.Get("start"), "end": r.Form.Get("end"), "step": r.Form.Get("step")}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/query_range" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[
			{"metric":{"TS":":1"},"values":[[1000,"1.5"],[1015,"NaN"],[1030,"+Inf"],[1045,"2"]]}]}}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL + "/"}
	rs, err := c.QueryRange(context.Background(), `up{a="b"}`, time.Unix(1000, 0), time.Unix(1045, 0), 15*time.Second)
	if err != nil || len(rs) != 1 || len(rs[0].Points) != 4 || rs[0].Labels["TS"] != ":1" {
		t.Fatalf("%+v %v", rs, err)
	}
	p := rs[0].Points
	if p[0] != (Point{1000, 1.5}) || !math.IsNaN(p[1].V) || !math.IsNaN(p[2].V) || p[3].V != 2 {
		t.Fatalf("%+v", p)
	}
	if form["query"] != `up{a="b"}` || form["start"] != "1000" || form["end"] != "1045" || form["step"] != "15" {
		t.Fatalf("%v", form)
	}
}

func TestClientErrors(t *testing.T) {
	status := 200
	body := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	q := func() error { _, err := c.Query(context.Background(), "x", time.Now()); return err }

	status, body = 503, "busy"
	if err := q(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("5xx: %v", err)
	}
	status, body = 400, `{"status":"error","error":"bad expression"}`
	var qe *QueryError
	if err := q(); !errors.As(err, &qe) || qe.Status != 400 {
		t.Fatalf("4xx: %v", err)
	}
	status, body = 200, `{"status":"error","error":"too many series"}`
	if err := q(); !errors.As(err, &qe) {
		t.Fatalf("error status: %v", err)
	}
	status, body = 200, `not json`
	if err := q(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("garbage: %v", err)
	}
	srv.Close()
	if err := q(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("closed: %v", err)
	}
	if err := c.Health(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("health: %v", err)
	}
}
