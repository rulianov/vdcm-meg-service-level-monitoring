package notify

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"vdcm-monitor/internal/platform/crypto"
)

// Dispatcher sends one message over one stored channel: it decrypts the
// secrets, builds the Sender and keeps secrets out of the error it returns.
// The notifier and the test endpoints share it.
type Dispatcher struct {
	Keys    *crypto.Keyring
	Factory Factory
	// NewSender replaces Factory.New (tests).
	NewSender func(typ string, c ChannelConfig, s ChannelSecrets) (Sender, error)
	Timeout   time.Duration
}

// DecryptSecrets reads the secrets of a channel.
func DecryptSecrets(keys *crypto.Keyring, enc string) (ChannelSecrets, error) {
	var s ChannelSecrets
	if enc == "" {
		return s, nil
	}
	if keys == nil {
		return s, errors.New("no master key is configured, so channel secrets cannot be read")
	}
	plain, err := keys.Decrypt(enc)
	if err != nil {
		return s, errors.New("channel secrets cannot be decrypted (wrong master key?)")
	}
	if err := json.Unmarshal([]byte(plain.Reveal()), &s); err != nil {
		return s, errors.New("channel secrets are malformed")
	}
	return s, nil
}

// EncryptSecrets seals the secrets of a channel.
func EncryptSecrets(keys *crypto.Keyring, s ChannelSecrets) (string, error) {
	if keys == nil {
		return "", errors.New("no master key is configured")
	}
	b, _ := json.Marshal(s)
	return keys.Encrypt(crypto.Secret(b))
}

// Send delivers m over the channel.
func (d *Dispatcher) Send(ctx context.Context, rec ChannelRecord, m Message) (SendInfo, error) {
	sec, err := DecryptSecrets(d.Keys, rec.SecretEnc)
	if err != nil {
		return SendInfo{}, Permanent(err)
	}
	build := d.NewSender
	if build == nil {
		build = d.Factory.New
	}
	sender, err := build(rec.Type, rec.Config, sec)
	if err != nil {
		return SendInfo{}, err
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	info, err := sender.Send(ctx, m)
	if err != nil {
		text := sec.scrub(err.Error())
		text = strings.Join(strings.Fields(text), " ")
		if len(text) > 500 {
			text = text[:500]
		}
		if IsPermanent(err) {
			err = Permanent(errors.New(text))
		} else {
			err = errors.New(text)
		}
	}
	return info, err
}
