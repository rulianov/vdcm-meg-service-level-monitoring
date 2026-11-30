package alarmtimeline

import (
	"reflect"
	"testing"
)

func TestExtractPIDs(t *testing.T) {
	for _, c := range []struct {
		name    string
		subject string
		detail  string
		want    []string
	}{
		{"xgress detail array", "Board 1, Port 65533, TS 0.0.0.0:25007", `{"PID":["481"],"TS":["0.0.0.0:25007"]}`, []string{"481"}},
		{"several pids, sorted numerically by length then text", "", `{"PID":["4001","481","4001"]}`, []string{"481", "4001"}},
		{"vmfp detail wins over the subject", "Board 2, UserTag novax, Service 153, PID 503", `{"PID":["504"]}`, []string{"504"}},
		{"vmfp subject only", "Board 2, UserTag novax, Service 153, PID 202", `{}`, []string{"202"}},
		{"subject without detail", "Board 2, UserTag Soccer, Service 1, PID 201", ``, []string{"201"}},
		{"no pid anywhere", "Board 1, Port 65533, TS 0.0.0.0:25000", `{"TS":["0.0.0.0:25000"]}`, nil},
		{"key case is ignored", "", `{"pid":["7"]}`, []string{"7"}},
		{"a plain string and a number are accepted", "", `{"PID":"481"}`, []string{"481"}},
		{"numbers in a list", "", `{"PID":[481, 482]}`, []string{"481", "482"}},
		{"hex is kept as written", "", `{"PID":["0x1FF"]}`, []string{"0x1FF"}},
		{"junk is dropped", "", `{"PID":["abc","","12345678","<script>","-5","1.5"]}`, nil},
		{"junk next to a good value", "", `{"PID":["abc","99"]}`, []string{"99"}},
		{"detail that is not an object", "x", `["PID"]`, nil},
		{"invalid json", "x", `{"PID":[`, nil},
		{"null detail", "x", `null`, nil},
		{"subject word PID without a number", "PID Error on the input", ``, nil},
		{"subject pid inside a longer word is not one", "Board 1, MYPID 5", ``, nil},
		{"two pids in the subject", "PID 100 and PID 200", ``, []string{"100", "200"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ExtractPIDs(c.subject, []byte(c.detail))
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("ExtractPIDs = %#v, want %#v", got, c.want)
			}
		})
	}
}

func TestExtractPIDsIsBounded(t *testing.T) {
	detail := `{"PID":[`
	for i := 1; i <= 100; i++ {
		if i > 1 {
			detail += ","
		}
		detail += `"` + string(rune('0'+i%10)) + string(rune('0'+(i/10)%10)) + `0"`
	}
	detail += `]}`
	if got := ExtractPIDs("", []byte(detail)); len(got) > maxPIDsPerAlarm {
		t.Fatalf("%d pids", len(got))
	}
}
