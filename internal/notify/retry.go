package notify

import (
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// MaxAge is how long a delivery is retried before it is given up on
// (docs/ARCHITECTURE.md §5.11: back-off up to 1 hour).
const MaxAge = time.Hour

// Backoff is the wait before the next attempt, after the given number of
// attempts have failed: 30 s, 1 min, 2 min, 4 min, 8 min, then 15 min.
func Backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := 30 * time.Second
	for i := 1; i < attempts && d < 15*time.Minute; i++ {
		d *= 2
	}
	if d > 15*time.Minute {
		d = 15 * time.Minute
	}
	return d
}

// limiters hands out one token bucket per channel.
type limiters struct {
	mu sync.Mutex
	m  map[string]*limiter
}

type limiter struct {
	perMinute int
	l         *rate.Limiter
}

// wait returns how long a send on the channel has to wait for the rate limit at
// time now, and consumes the token only when it is zero.
func (ls *limiters) wait(channelID string, perMinute int, now time.Time) time.Duration {
	if perMinute <= 0 {
		perMinute = DefaultRatePerMinute
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.m == nil {
		ls.m = map[string]*limiter{}
	}
	l := ls.m[channelID]
	if l == nil || l.perMinute != perMinute {
		burst := perMinute / 10
		if burst < 1 {
			burst = 1
		}
		if burst > 10 {
			burst = 10
		}
		l = &limiter{perMinute: perMinute, l: rate.NewLimiter(rate.Limit(float64(perMinute)/60), burst)}
		ls.m[channelID] = l
	}
	r := l.l.ReserveN(now, 1)
	d := r.DelayFrom(now)
	if d > 0 {
		r.CancelAt(now)
	}
	return d
}
