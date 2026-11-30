// Package devicetag holds the free-form tags a device carries (vdcm.tags) and the shared resolver that turns the
// `deviceTag` values of a request (`deviceTag=Lab&deviceTag=none`) into the devices they cover.
//
// A device tag is a view filter, not an access boundary: every role and token sees every tag and every device. The
// filter only narrows what a list, a count or a report shows (docs/ARCHITECTURE.md, "Device tags").
package devicetag

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// MaxTagsPerDevice bounds how many tags one device carries.
	MaxTagsPerDevice = 20
	// MaxTagRunes bounds one tag (after trimming and collapsing spaces), counted in characters.
	MaxTagRunes = 40
	// NoneName is the value of the deviceTag filter that selects the devices without a tag ("Untagged"). A device
	// can still carry a tag spelled "none"; the filter value always means "no tags", never that tag.
	NoneName = "none"
	// MaxFilterNames bounds how many `deviceTag` values one request may carry.
	MaxFilterNames = 50
	// UntaggedLabel is how reports name the group of devices without a tag.
	UntaggedLabel = "Untagged"
)

// Key is how tags are compared: without regard to case and surrounding or repeated spaces.
func Key(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// Clean returns the tag as it is stored: surrounding spaces removed and inner runs of white space collapsed to
// one space. An empty result means "not a tag".
func Clean(s string) string { return strings.Join(strings.Fields(s), " ") }

// LimitError describes a tag list that breaks one of the limits. Message is meant for the user.
type LimitError struct{ Message string }

func (e *LimitError) Error() string { return e.Message }

// Normalize cleans the tags of a device for storage: each tag is trimmed and its inner white space collapsed, empty
// tags are dropped, and repeats (compared without regard to case) are removed keeping the first spelling and the
// original order. It refuses a control character, a tag longer than MaxTagRunes characters and more than
// MaxTagsPerDevice tags (counted after the clean-up) with a *LimitError. The result is never nil.
func Normalize(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, t := range tags {
		c := Clean(t)
		if c == "" {
			continue
		}
		for _, r := range c {
			if r < 0x20 || r == 0x7f {
				return nil, &LimitError{Message: fmt.Sprintf("tag %q must not contain control characters", c)}
			}
		}
		if n := utf8.RuneCountInString(c); n > MaxTagRunes {
			return nil, &LimitError{Message: fmt.Sprintf("tag %q is too long: at most %d characters", truncate(c), MaxTagRunes)}
		}
		k := Key(c)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	if len(out) > MaxTagsPerDevice {
		return nil, &LimitError{Message: fmt.Sprintf("a device carries at most %d tags, got %d", MaxTagsPerDevice, len(out))}
	}
	return out, nil
}

func truncate(s string) string {
	if utf8.RuneCountInString(s) <= 60 {
		return s
	}
	return string([]rune(s)[:60]) + "..."
}

// Union returns the de-duplicated (without regard to case) union of the tag lists, sorted without regard to case. It
// is what a detail response shows as `deviceTags`. When lists spell a tag differently the spelling used by the most
// lists wins, ties go to the alphabetically first, so the answer does not depend on the order of the lists. The
// result is never nil.
func Union(lists ...[]string) []string {
	votes := map[string]map[string]int{} // key -> spelling -> number of lists that use it
	for _, l := range lists {
		inList := map[string]bool{}
		for _, t := range l {
			c := Clean(t)
			if c == "" || inList[c] {
				continue
			}
			inList[c] = true
			k := Key(c)
			if votes[k] == nil {
				votes[k] = map[string]int{}
			}
			votes[k][c]++
		}
	}
	out := make([]string, 0, len(votes))
	for _, spellings := range votes {
		best, bestN := "", -1
		for sp, n := range spellings {
			if n > bestN || (n == bestN && sp < best) {
				best, bestN = sp, n
			}
		}
		out = append(out, best)
	}
	SortTags(out)
	return out
}

// Merge returns the union of the tag lists for storage: the lists are read in order, each tag is cleaned, empty tags
// and repeats (compared without regard to case, the first spelling stays) are dropped, and the result is cut to
// MaxTagsPerDevice tags (the first ones in order win). It is how the tags of services that are merged into one are
// combined: unlike Union it keeps the order and never fails. Never nil.
func Merge(lists ...[]string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, l := range lists {
		for _, t := range l {
			c := Clean(t)
			if c == "" {
				continue
			}
			k := Key(c)
			if seen[k] {
				continue
			}
			seen[k] = true
			if len(out) < MaxTagsPerDevice {
				out = append(out, c)
			}
		}
	}
	return out
}

// SortTags sorts tags without regard to case; equal keys are ordered by their spelling so that the order is stable.
func SortTags(tags []string) {
	sort.SliceStable(tags, func(i, j int) bool {
		a, b := Key(tags[i]), Key(tags[j])
		if a != b {
			return a < b
		}
		return tags[i] < tags[j]
	})
}

// Has reports whether tags contains the tag (without regard to case and spaces).
func Has(tags []string, tag string) bool {
	k := Key(tag)
	return slices.ContainsFunc(tags, func(t string) bool { return Key(t) == k })
}

// Count is one line of the tag list: a tag as it is shown and the number of live devices that carry it.
type Count struct {
	Tag     string `json:"tag"`
	Devices int    `json:"devices"`
}

// Pair is one tag on one device, the raw material of Group.
type Pair struct{ Device, Tag string }

// Group counts the tags: pairs are grouped without regard to case; the shown spelling is the most frequent one (by
// number of distinct devices), ties by the alphabetically first; the groups are sorted without regard to case;
// Devices counts distinct devices. Empty tags are ignored.
func Group(pairs []Pair) []Count {
	type group struct {
		devices  map[string]bool
		spelling map[string]map[string]bool // spelling -> devices
	}
	groups := map[string]*group{}
	for _, p := range pairs {
		c := Clean(p.Tag)
		if c == "" {
			continue
		}
		k := Key(c)
		g := groups[k]
		if g == nil {
			g = &group{devices: map[string]bool{}, spelling: map[string]map[string]bool{}}
			groups[k] = g
		}
		g.devices[p.Device] = true
		if g.spelling[c] == nil {
			g.spelling[c] = map[string]bool{}
		}
		g.spelling[c][p.Device] = true
	}
	out := make([]Count, 0, len(groups))
	for _, g := range groups {
		best, bestN := "", -1
		for s, d := range g.spelling {
			if n := len(d); n > bestN || (n == bestN && s < best) {
				best, bestN = s, n
			}
		}
		out = append(out, Count{Tag: best, Devices: len(g.devices)})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := Key(out[i].Tag), Key(out[j].Tag)
		if a != b {
			return a < b
		}
		return out[i].Tag < out[j].Tag
	})
	return out
}
