package vdcm

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// synth is a fake vDCM whose payloads are written by the test. Every endpoint
// has a valid, mostly empty default answer, so a test only sets what it needs.
// Routes are matched on the URL path; the query is ignored.
type synth struct {
	*fakeVDCM
	mu     sync.Mutex
	routes map[string]synthResp
	seen   []string
}

type synthResp struct {
	status int
	body   string
}

func newSynth(t *testing.T) *synth {
	t.Helper()
	s := &synth{routes: map[string]synthResp{}}
	s.fakeVDCM = newFake(t)
	s.fakeVDCM.handler = s.serve
	for p, body := range synthDefaults {
		s.routes[p] = synthResp{200, body}
	}
	return s
}

// route sets the answer of one path.
func (s *synth) route(path string, status int, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[path] = synthResp{status, body}
}

// requested returns the GET request URIs received so far.
func (s *synth) requested() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

// hit reports whether any request path starts with prefix.
func (s *synth) hit(prefix string) bool {
	for _, u := range s.requested() {
		if strings.HasPrefix(u, prefix) {
			return true
		}
	}
	return false
}

func (s *synth) serve(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	s.fakeVDCM.mu.Lock()
	want := s.fakeVDCM.token
	s.fakeVDCM.mu.Unlock()
	if r.Header.Get("Authorization") != want {
		w.WriteHeader(http.StatusUnauthorized)
		return true
	}
	s.mu.Lock()
	s.seen = append(s.seen, r.URL.RequestURI())
	resp, ok := s.routes[r.URL.Path]
	s.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return true
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.status)
	_, _ = w.Write([]byte(resp.body))
	return true
}

var synthDefaults = map[string]string{
	"/api/RestConfig": `{"ComponentHandling":"Manual","ApiMetricsMode":"Disabled"}`,
	"/api/v2/AppSettings/Node/Configuration": `{"appName":"synth","nodeUUID":"uuid-synth","versions":{"packageVersion":"V26.01.02","OSName":"Rocky Linux","OSVersion":"9.8"},
	  "mgtPorts":[{"interfaceName":"eno1","IP_Adress":"10.0.0.9"}],"backup":{"role":"StandAlone","currentActivation":"Active"},
	  "settingsSync":{"syncMode":"Off","syncStatus":"SyncDisabled"},"thumbnail":{"enable":false}}`,
	"/api/v2/AppSettings/Xgress/Configuration": `{"videoPorts":[{"interface":"Data1","interfaceName":"ens1","IP_Adress":"192.168.1.10","aliases":["192.168.1.10/24"]},
	  {"interface":"Data2","interfaceName":"ens2","IP_Adress":"192.168.2.10","aliases":["192.168.2.10/24"]}]}`,
	"/api/v2/AppSettings/Xgress/Configuration/Aliases":              `{"Aliases":[{"interface":"Data1","vlanId":0,"ipAddress":"192.168.1.10"},{"interface":"Data2","vlanId":0,"ipAddress":"192.168.2.10"}],"count":2}`,
	"/api/v2/AppSettings/Xgress/vlan":                               `{"vlan":[],"count":0}`,
	"/api/v2/AppSettings/Xgress/Configuration/IpStreamCreationMode": `{"ipStreamCreationMode":"IP_UDP"}`,
	"/api/v2/Node/Status":                                           `{"nodeActiveState":"Active","nodeOperationalFailure":false,"activeStateTime":10}`,
	"/api/v2/Xgress/Status":                                         `{"appOperationalFailure":false,"portState":[{"interface":"Data1","portNumber":0,"portName":"p","streaming":"Active","activeLinkLoss":false}]}`,
	"/api/v2/vMFP/Status":                                           `{"appOperationalFailure":false}`,
	"/api/v2/Proxies/Status":                                        `{"CWG":[],"ECMg":[],"EMMg":[],"EIS":[],"PSIG":[]}`,
	"/api/v2/license/status":                                        `{"mode":"managed","state":{"state":"authorized","oocTimeLeft":9223372036854775807},"licenseType":"perpetual","licenseExpireTime":9223372036854775807,"functions":[]}`,
	"/api/v2/AppSettings/Node/TimeSyncStatus":                       `{"type":"via chronyd","statistics":[]}`,
	"/api/v2/AppSettings/Node/Configuration/Thumbnail":              `{"thumbnail":{"enable":false,"gopSize":3,"pictureSize":200}}`,

	"/api/v2/Sources":                           `{"Sources":[],"count":0}`,
	"/api/v2/Sources/Backup":                    `{"sourcesBackupSettings":[]}`,
	"/api/v2/Sources/srtSource":                 `{"srt":[]}`,
	"/api/v2/InputServices":                     `{"InputServices":[],"count":0}`,
	"/api/v3/OutputServiceRoutings":             `{"OutputServiceRoutings":[],"count":0}`,
	"/api/v2/OutputServiceRoutings":             `{"OutputServiceRoutings":[],"count":0}`,
	"/api/v2/OutputTSs":                         `{"OutputTSs":[],"count":0}`,
	"/api/v2/OutputTSRoutings":                  `{"OutputTSRoutings":[],"count":0}`,
	"/api/v3/ABRServices":                       `{"ABRServices":[],"count":0}`,
	"/api/v2/ABRServices":                       `{"ABRServices":[],"count":0}`,
	"/api/v3/ABREncodeServices":                 `{"ABREncodeServices":[],"count":0}`,
	"/api/v2/ABREncodeServices":                 `{"ABREncodeServices":[],"count":0}`,
	"/api/v2/LinearTranscodeServices":           `{"LinearTranscodeServices":[],"count":0}`,
	"/api/v2/LinearEncodeServices":              `{"LinearEncodeServices":[],"count":0}`,
	"/api/v2/DecodeServices":                    `{"DecodeServices":[],"count":0}`,
	"/api/v2/DescramblingRoutings":              `{"DescramblingRoutings":[],"count":0}`,
	"/api/v2/Packagers":                         `{"Packagers":[],"count":0}`,
	"/api/v2/ProcessingServices/BulkAlternates": `{"serviceAlternates":[]}`,
	"/api/v2/OutputServices/BulkAlternates":     `{"serviceAlternates":[]}`,
	"/api/v2/OutputServices":                    `{"OutputServices":[],"count":0}`,
}

func contextWithCancel(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithCancel(context.Background())
}
