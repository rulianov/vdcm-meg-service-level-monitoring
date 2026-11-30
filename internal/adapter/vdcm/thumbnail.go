package vdcm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Thumbnails (vDCM API documentation, "Thumbnails"; docs/ARCHITECTURE.md §5.10).
//
//	GET https://<ip>:<port>/Thumbnails?stage=input|output&data-interface=..&ip=..&udp=..
//	    [&interface-name=][&sid=][&channelId=][&vlanId=][&sourceIp=]&runtime=true
//
// The call is a read-only GET on the ordinary read client; nothing here can
// write to a device.

const (
	pathThumbnails = "/Thumbnails"

	// ThumbInput addresses a Source (or, with SID, an InputService).
	ThumbInput = "input"
	// ThumbOutput addresses an OutputTS (or, with SID, an OutputService).
	ThumbOutput = "output"

	// ThumbLocal is data-interface for everything that does not arrive on a
	// data port: local TS files, RTMP, ABR2TS, TS over HTTP, Zixi, SRT, RIST,
	// ASI and the matching outputs.
	ThumbLocal = "Local"
	// ThumbNoIP is the ip of unicast and local streams.
	ThumbNoIP = "0.0.0.0"

	// MaxThumbnailBytes bounds what the adapter reads for one picture. A vDCM
	// thumbnail is a small JPEG (pictureSize 200 on the lab devices).
	MaxThumbnailBytes = 4 << 20

	thumbAccept = "image/jpeg, image/png;q=0.9, image/*;q=0.8"
)

// ThumbnailRef addresses one stream on a device by its transport coordinates.
type ThumbnailRef struct {
	// Stage is ThumbInput or ThumbOutput.
	Stage string
	// Interface is data-interface: the data port (Data1 ...) for Xgress
	// streams, ThumbLocal for the local ones.
	Interface string
	// InterfaceName is the ASI port; it replaces UDP for ASI.
	InterfaceName string
	// IP is the target IP of a multicast stream; ThumbNoIP otherwise.
	IP string
	// UDP is the target UDP port; 0 leaves it out (ASI).
	UDP int
	// SID narrows the answer to one service of the TS; 0 leaves it out and the
	// picture is that of the whole source or output TS.
	SID int
	// VLAN is vlanId of an Xgress stream; 0 (the default) is left out.
	VLAN int
	// SourceIP is sourceIp of an Xgress source in SourceIP_IP_UDP mode.
	SourceIP string
	// ChannelID addresses a stream by channel ID and then takes precedence over
	// the coordinates (it returns the first match, so it is not unique).
	ChannelID string
}

// Validate reports a reference that no device could answer.
func (r ThumbnailRef) Validate() error {
	if r.Stage != ThumbInput && r.Stage != ThumbOutput {
		return fmt.Errorf("vdcm: thumbnail stage must be %q or %q", ThumbInput, ThumbOutput)
	}
	if r.ChannelID != "" {
		return nil
	}
	if r.Interface == "" {
		return errors.New("vdcm: thumbnail needs a data-interface or a channel ID")
	}
	if r.InterfaceName == "" && r.UDP <= 0 {
		return errors.New("vdcm: thumbnail needs a UDP port or an ASI interface name")
	}
	return nil
}

// Query renders the query string.
//
// Every request carries "runtime": it makes the vDCM capture the frame when it
// is asked. Without it the device answers with its cached thumbnail, which can
// be seconds old, and a frozen or lost picture would look healthy
// (docs/ARCHITECTURE.md §5.10, docs/OPEN_QUESTIONS.md C-5). The parameter is
// added here, in the only place that builds the URL, and cannot be left out by
// a caller. The device allows 10 parallel runtime calls; callers limit
// themselves below that.
func (r ThumbnailRef) Query() string {
	var b strings.Builder
	add := func(k, v string) {
		if b.Len() > 0 {
			b.WriteByte('&')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(v))
	}
	add("stage", r.Stage)
	if r.ChannelID != "" {
		add("channelId", r.ChannelID)
	} else {
		add("data-interface", r.Interface)
		if r.InterfaceName != "" {
			add("interface-name", r.InterfaceName)
		}
		if r.IP != "" {
			add("ip", r.IP)
		}
		if r.UDP > 0 {
			add("udp", strconv.Itoa(r.UDP))
		}
		if r.VLAN > 0 {
			add("vlanId", strconv.Itoa(r.VLAN))
		}
		if r.SourceIP != "" && r.SourceIP != ThumbNoIP {
			add("sourceIp", r.SourceIP)
		}
	}
	if r.SID > 0 {
		add("sid", strconv.Itoa(r.SID))
	}
	add("runtime", "true")
	return b.String()
}

// Image is a picture as the device sent it.
type Image struct {
	Data        []byte
	ContentType string
}

// Thumbnail fetches one picture, captured by the device at request time. A
// device that is busy (429/503, at its limit of parallel runtime calls) is not
// asked again: the caller decides when to retry.
func (c *Client) Thumbnail(ctx context.Context, ref ThumbnailRef) (Image, error) {
	if err := ref.Validate(); err != nil {
		return Image{}, err
	}
	ctx = withRequestOpts(ctx, requestOpts{accept: thumbAccept, maxBytes: MaxThumbnailBytes, noRetry: true})
	resp, err := c.Get(ctx, pathThumbnails+"?"+ref.Query())
	if err != nil {
		return Image{}, err
	}
	ct, ok := imageType(resp)
	if !ok {
		return Image{}, fmt.Errorf("%w: GET %s did not return a picture", ErrDecode, pathThumbnails)
	}
	return Image{Data: resp.Body, ContentType: ct}, nil
}

// imageType accepts JPEG, PNG, GIF and WebP by looking at the bytes, not at
// the header the device sent: a login page or a JSON error is not a picture,
// and what the browser is told must not depend on the device.
func imageType(resp *Response) (string, bool) {
	if len(resp.Body) == 0 {
		return "", false
	}
	switch ct := http.DetectContentType(resp.Body); ct {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return ct, true
	}
	return "", false
}

// ThumbnailSettings are the device facts that decide whether and how a
// thumbnail is asked for.
type ThumbnailSettings struct {
	// Known is false when the device does not publish the thumbnail
	// configuration (older releases); Enabled is then not meaningful.
	Known   bool
	Enabled bool
	// IPStreamMode is ipStreamCreationMode: IP_UDP or SourceIP_IP_UDP. Only in
	// the second mode is sourceIp part of an Xgress source's address. Empty
	// when the device does not say.
	IPStreamMode string
}

// SourceIPMode reports whether Xgress sources are addressed with their source IP.
func (s ThumbnailSettings) SourceIPMode() bool {
	return strings.EqualFold(s.IPStreamMode, "SourceIP_IP_UDP")
}

// ThumbnailSettings reads the thumbnail switch and the IP stream mode, two
// small GETs. Endpoint-level failures (403, 404, 5xx) leave the value unknown;
// an unreachable device is an error.
func (c *Client) ThumbnailSettings(ctx context.Context) (ThumbnailSettings, error) {
	var out ThumbnailSettings
	var warn []string
	th, ok, err := optional[thumbnailEnvelopeDTO](ctx, c, pathThumbnailCfg, &warn)
	if err != nil {
		return ThumbnailSettings{}, err
	}
	if ok && th.Thumbnail != nil {
		out.Known, out.Enabled = true, bool(th.Thumbnail.Enable)
	}
	mode, _, err := optional[ipStreamModeDTO](ctx, c, pathIPStreamMode, &warn)
	if err != nil {
		return ThumbnailSettings{}, err
	}
	out.IPStreamMode = mode.IPStreamCreationMode.trimmed()
	return out, nil
}

// ---- per-request options carried in the context ---------------------------

type optsKey struct{}

type requestOpts struct {
	accept   string
	maxBytes int64
	noRetry  bool
}

func withRequestOpts(ctx context.Context, o requestOpts) context.Context {
	return context.WithValue(ctx, optsKey{}, o)
}

func optsOf(ctx context.Context) requestOpts {
	o, _ := ctx.Value(optsKey{}).(requestOpts)
	return o
}

func acceptOf(ctx context.Context) string {
	if a := optsOf(ctx).accept; a != "" {
		return a
	}
	return "application/json"
}

func maxBytesOf(ctx context.Context) int64 {
	if n := optsOf(ctx).maxBytes; n > 0 {
		return n
	}
	return maxResponseBytes
}

func (c *Client) retriesOf(ctx context.Context) int {
	if optsOf(ctx).noRetry {
		return 0
	}
	return c.cfg.MaxRetries
}
