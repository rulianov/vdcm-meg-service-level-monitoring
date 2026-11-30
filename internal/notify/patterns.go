package notify

import (
	"regexp"
	"sync"
)

// patterns caches compiled alarm name patterns: the notifier tests every rule
// against every alarm event.
type patterns struct {
	mu sync.Mutex
	m  map[string]*regexp.Regexp
}

func newPatternCache() *patterns { return &patterns{m: map[string]*regexp.Regexp{}} }

func (c *patterns) get(p string) (*regexp.Regexp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if re, ok := c.m[p]; ok {
		return re, nil
	}
	re, err := regexp.Compile("(?i)" + p)
	if err != nil {
		return nil, err
	}
	if len(c.m) > 1000 { // rules are edited by hand; this only bounds a pathological case
		c.m = map[string]*regexp.Regexp{}
	}
	c.m[p] = re
	return re, nil
}
