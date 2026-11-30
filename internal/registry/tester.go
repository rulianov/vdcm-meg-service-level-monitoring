package registry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/crypto"
)

// TestTarget is everything needed to test a device.
type TestTarget struct {
	Host            string
	RESTPort        int
	MetricsSvcPort  int
	MetricsHostPort int
	TLSMode         string
	Fingerprint     string
	Username        string
	Password        crypto.Secret
}

// Step is one stage of a connection test.
type Step struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	Detail     string `json:"detail,omitempty"`
	DurationMS int64  `json:"durationMs"`
}

// TestResult is the outcome of a connection test.
type TestResult struct {
	OK          bool   `json:"ok"`
	Steps       []Step `json:"steps"`
	Fingerprint string `json:"fingerprint,omitempty"` // certificate the device presented
	AppState    string `json:"appState,omitempty"`
	RESTGroup   string `json:"restGroup,omitempty"`
	DeviceName  string `json:"deviceName,omitempty"`
	NodeUUID    string `json:"nodeUuid,omitempty"`
	Version     string `json:"version,omitempty"`
	HARole      string `json:"haRole,omitempty"`
}

// Tester runs connection tests.
type Tester interface {
	Test(ctx context.Context, t TestTarget) TestResult
}

// AdapterTester tests a device through the vDCM adapter. It only reads.
type AdapterTester struct{ Timeout time.Duration }

func (a AdapterTester) timeout() time.Duration {
	if a.Timeout > 0 {
		return a.Timeout
	}
	return 10 * time.Second
}

// Test runs the steps in order. REST steps stop at the first failure; the two
// metrics checks are independent of REST and always run.
func (a AdapterTester) Test(ctx context.Context, t TestTarget) TestResult {
	var res TestResult
	step := func(name string, f func() (string, error)) bool {
		start := time.Now()
		detail, err := f()
		s := Step{Name: name, OK: err == nil, Detail: detail, DurationMS: time.Since(start).Milliseconds()}
		if err != nil {
			s.Detail = friendly(err)
		}
		res.Steps = append(res.Steps, s)
		return err == nil
	}
	rest := true
	var cl *vdcm.Client

	rest = step("certificate", func() (string, error) {
		fp, err := vdcm.CertificateFingerprint(ctx, t.Host, t.RESTPort, a.timeout())
		if err != nil {
			return "", err
		}
		res.Fingerprint = fp
		return "sha256 " + fp, nil
	})
	if rest {
		mode, fp := vdcm.TLSMode(t.TLSMode), NormalizeFingerprint(t.Fingerprint)
		if mode == vdcm.TLSPinned && fp == "" {
			fp = res.Fingerprint // trust on first use: the operator sees and confirms the value
		}
		var err error
		cl, err = vdcm.NewClient(vdcm.Config{Host: t.Host, Port: t.RESTPort, Login: t.Username, Password: t.Password,
			TLS: mode, Fingerprint: fp, Timeout: a.timeout(), MaxRetries: 1})
		if err != nil {
			rest = step("tls", func() (string, error) { return "", err })
		} else {
			defer cl.Close()
			if mode == vdcm.TLSPinned && fp != res.Fingerprint {
				rest = step("tls", func() (string, error) {
					return "", fmt.Errorf("the certificate presented does not match the pinned fingerprint")
				})
			}
		}
	}
	if rest {
		rest = step("state", func() (string, error) {
			st, err := cl.Probe(ctx)
			res.AppState = st.AppState
			return "appState " + st.AppState, err
		})
	}
	if rest {
		rest = step("login", func() (string, error) {
			if err := cl.Login(ctx); err != nil {
				return "", err
			}
			res.RESTGroup = cl.Group()
			return "signed in" + groupNote(res.RESTGroup), nil
		})
	}
	if rest {
		step("device", func() (string, error) {
			var cfg struct {
				AppName  string `json:"appName"`
				NodeUUID string `json:"nodeUUID"`
				Versions struct {
					Package string `json:"packageVersion"`
				} `json:"versions"`
				Backup struct {
					Role string `json:"role"`
				} `json:"backup"`
			}
			if err := cl.GetJSON(ctx, "/api/v2/AppSettings/Node/Configuration", &cfg); err != nil {
				return "", err
			}
			res.DeviceName, res.NodeUUID, res.Version, res.HARole = cfg.AppName, cfg.NodeUUID, cfg.Versions.Package, cfg.Backup.Role
			return fmt.Sprintf("%s, %s", cfg.AppName, cfg.Versions.Package), nil
		})
	}
	metrics := func(name string, port int, path string) {
		step(name, func() (string, error) {
			m := vdcm.CheckMetrics(ctx, t.Host, port, path, a.timeout())
			if !m.OK {
				return "", errors.New(m.Error)
			}
			return fmt.Sprintf("%d metric families, %d KB in %d ms", m.Families, m.Bytes/1024, m.Latency.Milliseconds()), nil
		})
	}
	metrics("service_metrics", t.MetricsSvcPort, "/")
	metrics("host_metrics", t.MetricsHostPort, "/metrics")

	res.OK = true
	for _, s := range res.Steps {
		if !s.OK {
			res.OK = false
		}
	}
	return res
}

func groupNote(g string) string {
	if g == "" {
		return ""
	}
	return " as " + g
}

// friendly turns adapter errors into a sentence an operator can act on.
func friendly(err error) string {
	switch {
	case errors.Is(err, vdcm.ErrTLS):
		return "certificate check failed: " + trimPrefix(err)
	case errors.Is(err, vdcm.ErrAuth):
		return "the user name or password was rejected"
	case errors.Is(err, vdcm.ErrUnreachable):
		return "cannot connect: " + trimPrefix(err)
	case errors.Is(err, vdcm.ErrForbidden):
		return "the account is not allowed to read this (a Rest user account may be needed)"
	}
	return err.Error()
}

func trimPrefix(err error) string {
	s := err.Error()
	if i := strings.Index(s, ": "); i >= 0 {
		return s[i+2:]
	}
	return s
}
