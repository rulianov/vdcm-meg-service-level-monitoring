package vdcm

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// jpegBytes is the start of a JPEG; http.DetectContentType needs only the magic.
var jpegBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0, 0x10, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0, 0xFF, 0xD9}

func TestThumbnailQueryAlwaysCarriesRuntime(t *testing.T) {
	refs := []ThumbnailRef{
		{Stage: ThumbInput, Interface: "Data1", IP: "233.1.1.1", UDP: 5000},
		{Stage: ThumbOutput, Interface: ThumbLocal, IP: ThumbNoIP, UDP: 25000, SID: 3},
		{Stage: ThumbInput, Interface: ThumbLocal, IP: ThumbNoIP, InterfaceName: "ASI1"},
		{Stage: ThumbInput, ChannelID: "Soccer"},
		{Stage: ThumbInput, Interface: "Data2", IP: "233.1.1.1", UDP: 5000, VLAN: 100, SourceIP: "10.0.0.7"},
	}
	for _, r := range refs {
		q, err := url.ParseQuery(r.Query())
		if err != nil {
			t.Fatal(err)
		}
		if q.Get("runtime") != "true" {
			t.Errorf("%+v: query %q has no runtime=true", r, r.Query())
		}
		if !strings.HasSuffix(r.Query(), "&runtime=true") {
			t.Errorf("runtime must be the last parameter: %q", r.Query())
		}
	}
}

func TestThumbnailQueryExact(t *testing.T) {
	cases := []struct {
		ref  ThumbnailRef
		want string
	}{
		{ThumbnailRef{Stage: ThumbInput, Interface: "Data1", IP: "233.1.1.1", UDP: 5000},
			"stage=input&data-interface=Data1&ip=233.1.1.1&udp=5000&runtime=true"},
		{ThumbnailRef{Stage: ThumbOutput, Interface: ThumbLocal, IP: ThumbNoIP, UDP: 25000, SID: 3},
			"stage=output&data-interface=Local&ip=0.0.0.0&udp=25000&sid=3&runtime=true"},
		{ThumbnailRef{Stage: ThumbInput, Interface: ThumbLocal, IP: ThumbNoIP, InterfaceName: "ASI 1"},
			"stage=input&data-interface=Local&interface-name=ASI+1&ip=0.0.0.0&runtime=true"},
		{ThumbnailRef{Stage: ThumbInput, Interface: "Data2", IP: "233.1.1.1", UDP: 5000, VLAN: 100, SourceIP: "10.0.0.7"},
			"stage=input&data-interface=Data2&ip=233.1.1.1&udp=5000&vlanId=100&sourceIp=10.0.0.7&runtime=true"},
		{ThumbnailRef{Stage: ThumbInput, Interface: "Data2", IP: "233.1.1.1", UDP: 5000, SourceIP: "0.0.0.0"},
			"stage=input&data-interface=Data2&ip=233.1.1.1&udp=5000&runtime=true"},
		{ThumbnailRef{Stage: ThumbInput, ChannelID: "Sports & News", Interface: "Data1", UDP: 1},
			"stage=input&channelId=Sports+%26+News&runtime=true"},
	}
	for _, c := range cases {
		if got := c.ref.Query(); got != c.want {
			t.Errorf("Query() = %q\n want %q", got, c.want)
		}
	}
}

func TestThumbnailValidate(t *testing.T) {
	bad := []ThumbnailRef{
		{},
		{Stage: "middle", Interface: "Data1", UDP: 1},
		{Stage: ThumbInput, UDP: 5000},
		{Stage: ThumbInput, Interface: "Data1"},
	}
	for _, r := range bad {
		if r.Validate() == nil {
			t.Errorf("%+v should be invalid", r)
		}
	}
	if err := (ThumbnailRef{Stage: ThumbInput, ChannelID: "x"}).Validate(); err != nil {
		t.Error(err)
	}
}

func TestThumbnailRequestOnTheWire(t *testing.T) {
	f := newFake(t)
	var got *http.Request
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/Thumbnails" {
			return false
		}
		got = r.Clone(r.Context())
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegBytes)
		return true
	}
	c := f.client(t)
	img, err := c.Thumbnail(context.Background(), ThumbnailRef{Stage: ThumbInput, Interface: "Data1", IP: "233.1.1.1", UDP: 5000})
	if err != nil {
		t.Fatal(err)
	}
	if img.ContentType != "image/jpeg" || len(img.Data) != len(jpegBytes) {
		t.Errorf("image %q, %d bytes", img.ContentType, len(img.Data))
	}
	if got == nil {
		t.Fatal("device saw no thumbnail request")
	}
	if got.Method != http.MethodGet {
		t.Errorf("method %s", got.Method)
	}
	if got.URL.Query().Get("runtime") != "true" {
		t.Errorf("runtime missing on the wire: %s", got.URL.RawQuery)
	}
	if got.URL.RawQuery != "stage=input&data-interface=Data1&ip=233.1.1.1&udp=5000&runtime=true" {
		t.Errorf("query %q", got.URL.RawQuery)
	}
	if !strings.HasPrefix(got.Header.Get("Accept"), "image/") {
		t.Errorf("Accept %q", got.Header.Get("Accept"))
	}
	if got.Header.Get("Authorization") == "" {
		t.Error("the request was not authenticated")
	}
}

func TestThumbnailErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"not found", 404, "no thumbnail", ErrNotSupported},
		{"forbidden", 403, "", ErrForbidden},
		{"busy is not retried", 429, "", ErrBusy},
		{"device failure", 500, "boom", ErrEndpointFailed},
		{"json is not a picture", 200, `{"ok":true}`, ErrDecode},
		{"empty", 200, "", ErrDecode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			hits := 0
			f.handler = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path != "/Thumbnails" {
					return false
				}
				hits++
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
				return true
			}
			_, err := f.client(t).Thumbnail(context.Background(), ThumbnailRef{Stage: ThumbOutput, Interface: "Data1", IP: "1.1.1.1", UDP: 1})
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if hits != 1 {
				t.Errorf("the device was asked %d times, want 1 (no retries)", hits)
			}
		})
	}
}

func TestThumbnailOversizedPictureIsRefused(t *testing.T) {
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/Thumbnails" {
			return false
		}
		_, _ = w.Write(append(append([]byte{}, jpegBytes...), make([]byte, MaxThumbnailBytes)...))
		return true
	}
	_, err := f.client(t).Thumbnail(context.Background(), ThumbnailRef{Stage: ThumbInput, Interface: "Data1", UDP: 1})
	if !errors.Is(err, ErrDecode) {
		t.Fatalf("err = %v", err)
	}
}

func TestThumbnailSettings(t *testing.T) {
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/v2/AppSettings/Node/Configuration/Thumbnail":
			_, _ = w.Write([]byte(`{"thumbnail":{"enable":true,"gopSize":3,"pictureSize":200}}`))
		case "/api/v2/AppSettings/Xgress/Configuration/IpStreamCreationMode":
			_, _ = w.Write([]byte(`{"ipStreamCreationMode":"SourceIP_IP_UDP"}`))
		default:
			return false
		}
		return true
	}
	s, err := f.client(t).ThumbnailSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !s.Known || !s.Enabled || !s.SourceIPMode() {
		t.Errorf("settings %+v", s)
	}
}

func TestThumbnailSettingsUnknownWhenTheDeviceHasNoEndpoint(t *testing.T) {
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/api/v2/AppSettings/") {
			w.WriteHeader(404)
			return true
		}
		return false
	}
	s, err := f.client(t).ThumbnailSettings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Known || s.SourceIPMode() {
		t.Errorf("settings %+v", s)
	}
}
