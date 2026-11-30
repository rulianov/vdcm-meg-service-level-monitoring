package thumb

import (
	"context"
	"errors"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/devgate"
)

// Frame is a picture ready to be served.
type Frame struct {
	Data        []byte
	ContentType string
	CapturedAt  time.Time
	// Stale: the capture just asked for failed, this is the last good picture.
	Stale bool
	// MaxAge is how long a browser may reuse the answer.
	MaxAge time.Duration
}

// picture is the memory kept for one stream of one device: the last good
// picture and the last failure. The key is the device and the exact request,
// so every service that shows the same stream shares it.
type picture struct {
	data  []byte
	ctype string
	at    time.Time // when the picture was captured

	errCode string
	errAt   time.Time
}

func key(vdcmID string, ref vdcm.ThumbnailRef) string { return vdcmID + "|" + ref.Query() }

// Image returns the picture of a position of a service.
//
// fresh asks for a new capture even though the cached one is still valid; it
// is bounded by MinFresh, by the coalescing and by the limits of the device,
// so a viewer who presses refresh in a loop costs the device nothing extra.
//
// Errors are *Error (a reason code), ErrNoPosition, or the error of the path
// and facts sources (path.ErrNoService when the service does not exist).
func (s *Service) Image(ctx context.Context, serviceID, positionID string, fresh bool) (Frame, error) {
	s.init()
	cfg := s.config(ctx)
	if !cfg.Enabled {
		return Frame{}, &Error{Code: ReasonDisabled}
	}
	_, items, err := s.positions(ctx, serviceID, cfg)
	if err != nil {
		return Frame{}, err
	}
	for _, p := range items {
		if p.ID != positionID {
			continue
		}
		if !p.Supported {
			return Frame{}, &Error{Code: p.Reason}
		}
		return s.frame(ctx, cfg, p.VDCMID, p.ref, fresh)
	}
	return Frame{}, ErrNoPosition
}

func (s *Service) frame(ctx context.Context, cfg appsettings.Thumbnails, vdcmID string, ref vdcm.ThumbnailRef, fresh bool) (Frame, error) {
	k := key(vdcmID, ref)
	ttl := time.Duration(cfg.RefreshSeconds) * time.Second
	now := s.now()
	s.mu.Lock()
	p := s.pics[k]
	var snap picture
	if p != nil {
		snap = *p
	}
	s.mu.Unlock()

	hasPic := p != nil && snap.data != nil
	age := now.Sub(snap.at)
	if hasPic && age < ttl && (!fresh || age < s.lim.MinFresh) {
		return s.serve(snap, false, ttl-age), nil
	}
	// A capture that failed a moment ago is not repeated for every viewer.
	if p != nil && snap.errCode != "" && now.Sub(snap.errAt) < s.lim.ErrorTTL && snap.errAt.After(snap.at) {
		return s.failed(snap, snap.errCode, now)
	}

	// A viewer who arrives while a capture is under way waits for it. One who arrives just after it
	// ended finds its picture in capture (reuse), not a second capture.
	reuse := ttl
	if fresh {
		reuse = s.lim.MinFresh
	}
	v, err := s.capFlights.Do(ctx, k, func() (any, error) {
		return s.capture(vdcmID, ref, cfg, k, reuse), nil
	})
	if err != nil { // this viewer left; the capture goes on for the others
		return Frame{}, err
	}
	res := v.(captureResult)
	if res.code == "" {
		return s.serve(res.pic, false, ttl-s.now().Sub(res.pic.at)), nil
	}
	s.mu.Lock()
	cur := s.pics[k]
	var last picture
	if cur != nil {
		last = *cur
	}
	s.mu.Unlock()
	return s.failed(last, res.code, s.now())
}

// failed answers with the last good picture, marked stale, or with the reason.
func (s *Service) failed(p picture, code string, now time.Time) (Frame, error) {
	if p.data != nil && now.Sub(p.at) < s.lim.StaleFor {
		return s.serve(p, true, 0), nil
	}
	return Frame{}, &Error{Code: code}
}

func (s *Service) serve(p picture, stale bool, maxAge time.Duration) Frame {
	if maxAge < 0 {
		maxAge = 0
	}
	return Frame{Data: p.data, ContentType: p.ctype, CapturedAt: p.at, Stale: stale, MaxAge: maxAge}
}

type captureResult struct {
	pic  picture
	code string
}

// capture asks the device for one picture and records the outcome. It runs
// once per stream at a time (capFlights) and never longer than FetchTimeout.
func (s *Service) capture(vdcmID string, ref vdcm.ThumbnailRef, cfg appsettings.Thumbnails, k string, reuse time.Duration) captureResult {
	s.mu.Lock()
	if p := s.pics[k]; p != nil && p.data != nil && s.now().Sub(p.at) < reuse {
		got := *p
		s.mu.Unlock()
		return captureResult{pic: got}
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), s.lim.FetchTimeout)
	defer cancel()
	g := s.gate(vdcmID)
	if code, down := g.Down(s.now()); down {
		return s.record(k, captureResult{code: code})
	}
	rd, err := s.Readers(ctx, vdcmID)
	if err != nil {
		code := errCode(err)
		if code == ReasonFetchFailed {
			code = ReasonDeviceUnreachable
		}
		return s.record(k, captureResult{code: code})
	}
	if err := s.acquire(ctx, g, cfg.MaxPerDevice); err != nil {
		// Waiting for a free slot ran out of time: the device is saturated, not slow.
		return s.record(k, captureResult{code: ReasonBusy})
	}
	defer s.releaseSlot(g)

	img, err := rd.Thumbnail(ctx, ref)
	if err != nil {
		code := errCode(err)
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			code = ReasonTimeout // the adapter reports the cut-off connection as unreachable
		}
		switch code {
		case ReasonDeviceUnreachable, ReasonTimeout:
			g.MarkDown(code, s.now().Add(s.lim.ErrorTTL))
		case ReasonBusy:
			g.MarkDown(code, s.now().Add(2*time.Second))
		}
		var se *vdcm.StatusError
		if errors.As(err, &se) {
			s.Log.Debug("thumbnails: the device refused a capture", "vdcm", vdcmID, "status", se.Status, "code", code)
		} else {
			s.Log.Debug("thumbnails: a capture failed", "vdcm", vdcmID, "code", code, "error", errText(err))
		}
		return s.record(k, captureResult{code: code})
	}
	g.ClearDown()
	return s.record(k, captureResult{pic: picture{data: img.Data, ctype: img.ContentType, at: s.now()}})
}

func (s *Service) acquire(ctx context.Context, g *devgate.Gate, perDevice int) error {
	select {
	case s.global <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := g.Acquire(ctx, perDevice); err != nil {
		<-s.global
		return err
	}
	return nil
}

func (s *Service) releaseSlot(g *devgate.Gate) {
	g.Release()
	<-s.global
}

// record stores a capture outcome and returns it with the picture to serve.
func (s *Service) record(k string, r captureResult) captureResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pics[k]
	if p == nil {
		p = &picture{}
		s.pics[k] = p
	}
	if r.code == "" {
		*p = r.pic
	} else {
		p.errCode, p.errAt = r.code, s.now()
	}
	s.trimPictures()
	return r
}

// trimPictures keeps the memory bounded: pictures nobody needs any more go first, then the oldest.
func (s *Service) trimPictures() {
	if len(s.pics) <= s.lim.CacheEntries {
		return
	}
	now := s.now()
	for k, p := range s.pics {
		if now.Sub(newest(*p)) > s.lim.StaleFor {
			delete(s.pics, k)
		}
	}
	for len(s.pics) > s.lim.CacheEntries {
		var oldestK string
		var oldest time.Time
		for k, p := range s.pics {
			if t := newest(*p); oldestK == "" || t.Before(oldest) {
				oldestK, oldest = k, t
			}
		}
		delete(s.pics, oldestK)
	}
}

func newest(p picture) time.Time {
	if p.errAt.After(p.at) {
		return p.errAt
	}
	return p.at
}

// lastOutcome is what the latest capture of a stream gave, while that is recent enough to matter.
func (s *Service) lastOutcome(k string) *Outcome {
	s.mu.Lock()
	p := s.pics[k]
	var snap picture
	if p != nil {
		snap = *p
	}
	s.mu.Unlock()
	if p == nil {
		return nil
	}
	now := s.now()
	if snap.errCode != "" && snap.errAt.After(snap.at) && now.Sub(snap.errAt) < s.lim.StaleFor {
		return &Outcome{At: snap.errAt, OK: false, Reason: snap.errCode}
	}
	if snap.data != nil && now.Sub(snap.at) < s.lim.StaleFor {
		return &Outcome{At: snap.at, OK: true}
	}
	return nil
}

// errText is a log-safe description of an adapter error.
func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
