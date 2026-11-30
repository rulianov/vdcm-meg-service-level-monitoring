package notify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// post sends a JSON body and classifies the answer. It never puts the URL or
// the secrets into the error it returns.
func post(ctx context.Context, hc *http.Client, sec ChannelSecrets, target string, headers map[string]string, body []byte) (SendInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return SendInfo{}, Permanent(errors.New("invalid URL"))
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "vdcm-monitor-notifier")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return SendInfo{}, errors.New(sec.scrub(err.Error()))
	}
	defer res.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(res.Body, 512))
	info := SendInfo{HTTPStatus: res.StatusCode}
	if res.StatusCode >= 200 && res.StatusCode < 300 {
		return info, nil
	}
	msg := fmt.Sprintf("HTTP %d", res.StatusCode)
	if s := strings.TrimSpace(sec.scrub(string(snippet))); s != "" {
		msg += ": " + strings.Join(strings.Fields(s), " ")
		if len(msg) > 300 {
			msg = msg[:300]
		}
	}
	err = errors.New(msg)
	switch {
	case res.StatusCode == http.StatusTooManyRequests, res.StatusCode == http.StatusRequestTimeout, res.StatusCode >= 500:
		return info, err
	}
	return info, Permanent(err)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - 3
	for cut > 0 && !isRuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
