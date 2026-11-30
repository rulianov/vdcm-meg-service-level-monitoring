package correlation

import (
	"regexp"
	"strings"
)

// Redaction at the rendering layer (an internal note that is not part of this repository M1, S3). The correlation compares raw values: the stream ID of an SRT
// or RIST stream, the stream key of an RTMP output, the query of a URL (a token), the name of a Zixi stream. None of them is ever shown. Every
// string that leaves this package towards a person or a client (Explain, its summary, twin addresses) passes through here; the raw values stay
// in the comparison and in the stored keys.

const (
	setMark   = "(set)"
	hiddenKey = "(stream key)"
)

// RedactKey renders the value of a correlation key without its secret: the query and fragment of a URL, the last path segment of an RTMP
// address (the stream key), a bare RTMP stream key, the stream name of a Zixi key. Other keys (udp, srt, rist, channel and service idents) are
// returned as they are.
func RedactKey(value string) string {
	typ, rest, ok := strings.Cut(value, ":")
	if !ok {
		return RedactText(value)
	}
	switch typ {
	case "rtmp":
		rest = cutQuery(rest)
		i := strings.LastIndexByte(rest, '/')
		switch {
		case i >= 0:
			return "rtmp:" + rest[:i+1] + hiddenKey
		case strings.ContainsAny(rest, ".:"):
			return "rtmp:" + rest // a host without a path
		}
		return "rtmp:" + hiddenKey
	case "zixi":
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			return "zixi:" + rest[:i+1] + hiddenKey
		}
		return "zixi:" + hiddenKey
	case "http_ts", "abr_url":
		return typ + ":" + cutQuery(rest)
	}
	return RedactText(value)
}

// cutQuery drops the query and the fragment of a URL and says it did.
func cutQuery(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		return u[:i] + "?(hidden)"
	}
	return u
}

var urlWithQuery = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^\s"'?#]*)[?#][^\s"']*`)

// RedactText strips the query of any URL inside free text (a name, an address, a sentence).
func RedactText(s string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	return urlWithQuery.ReplaceAllString(s, "$1?(hidden)")
}

// RedactAddress renders the compared address of a name twin input: the stream ID of an SRT or RIST input is "(set)", the stored keys of the
// other protocols are redacted one by one.
func RedactAddress(addr string) string {
	if i := strings.Index(addr, " stream "); i >= 0 {
		return addr[:i] + " stream " + setMark
	}
	if strings.Contains(addr, ":") && strings.ContainsAny(addr, "/") || strings.HasPrefix(addr, "rtmp:") || strings.HasPrefix(addr, "zixi:") ||
		strings.HasPrefix(addr, "http_ts:") || strings.HasPrefix(addr, "abr_url:") {
		parts := strings.Split(addr, ",")
		for i, p := range parts {
			parts[i] = RedactKey(p)
		}
		return strings.Join(parts, ",")
	}
	return RedactText(addr)
}

// redactExplained passes the whole Explain response through the redaction: the keys and matched values of the trace, the entity texts, the twin
// addresses and the summary.
func redactExplained(ex *Explained) {
	ex.Input = redactInfo(ex.Input)
	for k, v := range ex.Candidates {
		ex.Candidates[k] = redactInfo(v)
	}
	if ex.Trace != nil {
		for i := range ex.Trace.Keys {
			ex.Trace.Keys[i].Value = RedactKey(ex.Trace.Keys[i].Value)
			for j := range ex.Trace.Keys[i].Forms {
				ex.Trace.Keys[i].Forms[j] = RedactText(ex.Trace.Keys[i].Forms[j])
			}
		}
		for i := range ex.Trace.Candidates {
			for j, m := range ex.Trace.Candidates[i].Matched {
				ex.Trace.Candidates[i].Matched[j] = RedactKey(m)
			}
		}
	}
	for i := range ex.Links {
		ex.Links[i].From = redactInfo(ex.Links[i].From)
		ex.Links[i].Reason = RedactText(ex.Links[i].Reason)
		for j := range ex.Links[i].Unpaired {
			u := &ex.Links[i].Unpaired[j]
			u.Output, u.Input, u.Value = RedactText(u.Output), RedactText(u.Input), RedactText(u.Value)
		}
		for j := range ex.Links[i].Kept {
			u := &ex.Links[i].Kept[j]
			u.Output, u.Input, u.Value = RedactText(u.Output), RedactText(u.Input), RedactText(u.Value)
		}
		for j, n := range ex.Links[i].OutputServices {
			ex.Links[i].OutputServices[j] = RedactText(n)
		}
		for j, n := range ex.Links[i].InputServices {
			ex.Links[i].InputServices[j] = RedactText(n)
		}
	}
	for i := range ex.Overrides {
		o := &ex.Overrides[i]
		o.Sentence, o.Reason = RedactText(o.Sentence), RedactText(o.Reason)
		for j := range o.Entities {
			o.Entities[j] = RedactText(o.Entities[j])
		}
	}
	for i := range ex.Twins {
		for _, k := range []*TwinKeys{&ex.Twins[i].Keys, ex.Twins[i].Partner} {
			if k == nil {
				continue
			}
			for j := range k.Inputs {
				k.Inputs[j].Address = RedactAddress(k.Inputs[j].Address)
			}
		}
		ex.Twins[i].Reason = RedactText(ex.Twins[i].Reason)
	}
}

func redactInfo(i EntityInfo) EntityInfo {
	i.Name, i.Address = RedactText(i.Name), RedactText(i.Address)
	return i
}
