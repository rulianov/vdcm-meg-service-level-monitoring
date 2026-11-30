package devicetag

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"

	"vdcm-monitor/internal/api/httpx"
)

// Source is what the resolver reads. PGStore is the implementation.
type Source interface {
	// Devices returns the ids of the live devices that carry any of the tags (compared without regard to case and
	// surrounding spaces) and, with none, of those that carry no tag at all.
	Devices(ctx context.Context, tags []string, none bool) ([]string, error)
}

// Resolver turns tags into devices.
type Resolver struct{ Source Source }

// NewResolver returns a resolver over a source.
func NewResolver(s Source) *Resolver { return &Resolver{Source: s} }

// TooManyError is returned when a request names more than MaxFilterNames tags.
type TooManyError struct{}

func (TooManyError) Error() string { return "at most 50 deviceTag values are accepted" }

// Selection is a resolved deviceTag filter.
type Selection struct {
	// Active is false when the request named no tag: nothing is filtered.
	Active bool
	// None: the devices without a tag are selected.
	None bool
	// Tags are the tags asked for (cleaned, de-duplicated without regard to case, sorted), whether or not any
	// device carries them: an unknown tag is not an error, it just matches no device.
	Tags []string
	// DeviceIDs are the devices selected; non-nil (possibly empty) when Active. A tag without devices selects
	// nothing: callers must filter with it and not treat the empty list as "no filter".
	DeviceIDs []string
}

// IDs returns the device ids to filter by, or nil when the selection is not active.
func (s *Selection) IDs() []string {
	if s == nil || !s.Active {
		return nil
	}
	return s.DeviceIDs
}

// On reports whether the selection filters.
func (s *Selection) On() bool { return s != nil && s.Active }

// Names lists what was asked for, as shown to a user: the tags, then "none" when it was included.
func (s *Selection) Names() []string {
	if s == nil || !s.Active {
		return []string{}
	}
	out := append([]string{}, s.Tags...)
	if s.None {
		out = append(out, NoneName)
	}
	return out
}

// Select resolves tag values. Empty values (and an empty list) mean no filter. Matching ignores case and
// surrounding spaces; "none" selects the devices without a tag; a tag no device carries selects nothing.
func (r *Resolver) Select(ctx context.Context, values []string) (*Selection, error) {
	sel := &Selection{}
	seen := map[string]bool{}
	for _, v := range values { // a value is one tag, never a list: tags may contain commas
		c := Clean(v)
		k := Key(c)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if k == NoneName {
			sel.None = true
			continue
		}
		sel.Tags = append(sel.Tags, c)
	}
	if len(seen) == 0 {
		return &Selection{}, nil
	}
	if len(seen) > MaxFilterNames {
		return nil, TooManyError{}
	}
	sel.Active = true
	SortTags(sel.Tags)
	var err error
	if sel.DeviceIDs, err = r.Source.Devices(ctx, sel.Tags, sel.None); err != nil {
		return nil, err
	}
	if sel.DeviceIDs == nil {
		sel.DeviceIDs = []string{}
	}
	sort.Strings(sel.DeviceIDs)
	return sel, nil
}

// Resolve returns the ids of the devices the values cover: nil when no value is given (no filter), otherwise a
// non-nil slice that is empty when no device matches.
func (r *Resolver) Resolve(ctx context.Context, values []string) ([]string, error) {
	sel, err := r.Select(ctx, values)
	if err != nil {
		return nil, err
	}
	return sel.IDs(), nil
}

// FromQuery resolves the repeatable `deviceTag` parameter of a request.
func (r *Resolver) FromQuery(ctx context.Context, q url.Values) (*Selection, error) {
	return r.Select(ctx, q["deviceTag"])
}

// WriteProblem answers a failed Select. It returns false when err is nil. Too many values is a 400; anything else
// is a 500.
func WriteProblem(w http.ResponseWriter, r *http.Request, err error) bool {
	if err == nil {
		return false
	}
	var many TooManyError
	if errors.As(err, &many) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, many.Error(),
			httpx.FieldError{Field: "deviceTag", Code: "invalid", Message: many.Error()})
		return true
	}
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the device tags")
	return true
}
