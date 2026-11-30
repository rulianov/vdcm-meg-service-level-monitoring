//go:build load

package load

import (
	"os"
	"sort"
	"strconv"
	"time"
)

// Quantile returns the q-quantile (0..1) of the durations by the nearest-rank method.
func Quantile(d []time.Duration, q float64) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(q*float64(len(s))+0.999999) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(s) {
		i = len(s) - 1
	}
	return s[i]
}

// ConfigFromEnv is DefaultConfig with the optional overrides VDCM_LOAD_CHANNELS, VDCM_LOAD_HISTORY_DAYS and
// VDCM_LOAD_ALARMS_PER_DAY (for smoke runs at a smaller scale).
func ConfigFromEnv() Config {
	c := DefaultConfig()
	if n := envInt("VDCM_LOAD_CHANNELS"); n > 0 {
		c.Channels = n
		if n < 3000 { // a small run needs fewer devices
			c.Gateways, c.Transcoders, c.Packagers = 4, 12, 4
		}
	}
	if n := envInt("VDCM_LOAD_HISTORY_DAYS"); n > 0 {
		c.HistoryDays = n
	}
	if n := envInt("VDCM_LOAD_ALARMS_PER_DAY"); n > 0 {
		c.AlarmsPerDay = n
	}
	return c
}

func envInt(k string) int {
	n, _ := strconv.Atoi(os.Getenv(k))
	return n
}
