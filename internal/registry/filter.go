package registry

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/textmatch"
)

// validateProduct checks a product given in a request.
func validateProduct(p string) []httpx.FieldError {
	if ValidProduct(p) {
		return nil
	}
	return []httpx.FieldError{{Field: "product", Code: "invalid", Message: "must be vdcm or meg"}}
}

// FilterFromQuery reads the filters of GET /vdcms (and of the export): health, haGroupId, tag (repeatable, values
// are ORed, compared without regard to case and surrounding spaces), q (with qWord / qRegex) and product. An unknown product is a *ProductError; a text that is too long or a pattern that does not parse is a plain error. The global device tag filter
// (`deviceTag`) is not read here: the Devices page filters by `tag`.
func (h *Handlers) FilterFromQuery(_ context.Context, q url.Values) (Filter, error) {
	f := Filter{Health: q.Get("health"), HAGroupID: q.Get("haGroupId"), Query: q.Get("q")}
	// qWord and qRegex (internal/textmatch): the text is matched as a whole word or as a regular expression.
	mode := textmatch.FromQuery(q)
	query, problem := mode.One(f.Query, 120)
	if problem != "" {
		return f, errors.New(problem)
	}
	f.Query, f.QueryPattern = query, mode.Pattern()
	for _, t := range q["tag"] {
		if t = devicetag.Clean(t); t != "" {
			f.Tags = append(f.Tags, t)
		}
	}
	if p := strings.ToLower(strings.TrimSpace(q.Get("product"))); p != "" {
		if !ValidProduct(p) {
			return f, &ProductError{Value: p}
		}
		f.Product = p
	}
	return f, nil
}

// ProductError is an unknown value of the product filter.
type ProductError struct{ Value string }

func (e *ProductError) Error() string { return "product must be vdcm or meg" }
