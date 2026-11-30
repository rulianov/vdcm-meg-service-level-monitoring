package notify

import (
	"context"
	"errors"
	"strings"
	"time"
)

type emailSender struct {
	cfg     ChannelConfig
	pass    string
	guard   Guard
	timeout time.Duration
	host    string // Factory.Hostname: the Message-ID domain when the From address has none
	now     func() time.Time
}

// opts is what buildMIME needs from the channel's configuration.
func (s *emailSender) opts() emailOpts {
	o := emailOpts{From: s.cfg.From, To: s.cfg.To, Cc: s.cfg.Cc, Bcc: s.cfg.Bcc, ReplyTo: s.cfg.ReplyTo, SubjectPrefix: s.cfg.SubjectPrefix,
		SubjectStyle: s.cfg.SubjectStyle, Importance: s.cfg.Importance, Layout: s.cfg.Layout, Domain: s.host, Now: s.now}
	if s.cfg.TimeZone != "" {
		if loc, err := time.LoadLocation(s.cfg.TimeZone); err == nil { // validated on save; UTC when the host lost its tzdata
			o.TimeZone = loc
		}
	}
	return o
}

// Send delivers one mail to every recipient over SMTP (smtp_transport.go). Encryption is never silently dropped: with
// "starttls" a server that does not offer it is an error. Recipients are accepted one by one: a refused address is a warning
// as long as another one is accepted.
func (s *emailSender) Send(ctx context.Context, m Message) (SendInfo, error) {
	// Compose before connecting: a message that cannot be built (an invalid address, a control character in a header)
	// will not get better, so it is permanent, and nothing has been sent.
	o := s.opts()
	data, err := buildMIME(m, o)
	if err != nil {
		return SendInfo{}, Permanent(err)
	}
	rcpts, err := o.envelope()
	if err != nil {
		return SendInfo{}, Permanent(err)
	}
	from, _ := cleanAddr(o.From) // buildMIME checked it
	job := smtpJob{data: data, from: from.Address, rcpts: rcpts, helo: s.cfg.HeloName}
	if s.cfg.ReturnPath != "" {
		rp, ok := cleanAddr(s.cfg.ReturnPath)
		if !ok {
			return SendInfo{}, Permanent(errors.New("the return path is not an e-mail address"))
		}
		job.from = rp.Address
	}
	if job.helo == "" {
		job.helo = o.msgDomain(from) // the From domain, else the factory host name, else localhost.localdomain
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	return s.smtpSend(ctx, job)
}

func oneLine(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

// subjectLine is the Subject header text: the channel's prefix and the message's subject (Title for a message built without
// one), on one line. Every control character, line and paragraph separator included, becomes a space, so nothing can end the
// header or start another one.
func subjectLine(prefix string, m Message) string {
	subject := m.Subject
	if strings.TrimSpace(subject) == "" {
		subject = m.Title
	}
	return cleanLine(strings.TrimSpace(prefix + " " + subject))
}
