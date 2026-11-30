package auth

import (
	"encoding/json"
	"regexp"
	"strings"
)

// RedactedValue replaces the value of a field that looks like a secret.
const RedactedValue = "[redacted]"

// secretKey matches the names of fields that hold a secret. It is a safety net
// behind the audit writers, which already pass only the fields they mean to
// record: a future writer that puts a request body into an audit entry must not
// be able to persist a password or a token. Names like "hasPrivileged" or
// "credentialsChanged" (booleans) are kept: only a non-boolean value is masked.
var secretKey = regexp.MustCompile(`(?i)(pass(word|phrase|wd)?|secret|token|api[_-]?key|private[_-]?key|authorization|bearer|signature|dsn|connection[_-]?string|ciphertext|credential|cookie|csrf|hash|webhook)`)

// auditMeta are two fields whose names contain "secret" but whose values only say which secrets a request set
// (notification_channel.update: secretsChanged, a list of names such as "clientSecret") and the day a secret expires
// (secretExpiresAt, YYYY-MM-DD). They are kept, and only while the value has that harmless shape: a name of letters or a date.
var auditMeta = map[string]*regexp.Regexp{
	"secretsChanged":  regexp.MustCompile(`^[A-Za-z]{1,24}$`),
	"secretExpiresAt": regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`),
}

// Redact returns v with the value of every secret-looking field replaced by
// RedactedValue, at any depth. Values that cannot be represented as JSON are
// returned as a description, never as the raw value.
func Redact(v any) any {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return map[string]any{"unserializable": true}
	}
	var generic any
	if err := json.Unmarshal(b, &generic); err != nil {
		return map[string]any{"unserializable": true}
	}
	return redactValue("", generic)
}

// Secrets can also sit inside a value whose field name is harmless: a URL with
// a user name and password, a query string with a signature, an Authorization
// header copied into a message.
var (
	urlCredentials = regexp.MustCompile(`(?i)(://[^/\s:@]+):[^/\s@]+@`)
	authValue      = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	secretQuery    = regexp.MustCompile(`(?i)([?&;](?:sig|signature|token|access_token|api_?key|key|secret|password|passwd|pwd)=)[^&\s"']+`)
)

func scrubString(s string) string {
	if !strings.ContainsAny(s, "@=") && !strings.Contains(strings.ToLower(s), "bearer") && !strings.Contains(strings.ToLower(s), "basic") {
		return s
	}
	s = urlCredentials.ReplaceAllString(s, "${1}:"+RedactedValue+"@")
	s = authValue.ReplaceAllString(s, "${1} "+RedactedValue)
	return secretQuery.ReplaceAllString(s, "${1}"+RedactedValue)
}

func redactValue(key string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			t[k] = redactValue(k, x)
		}
		return t
	case []any:
		for i, x := range t {
			t[i] = redactValue(key, x)
		}
		return t
	case bool, nil:
		return v
	default:
		if key != "" && secretKey.MatchString(key) {
			if str, ok := v.(string); ok && auditMeta[key] != nil && auditMeta[key].MatchString(str) {
				return v
			}
			return RedactedValue
		}
		if str, ok := v.(string); ok {
			return scrubString(str)
		}
		return v
	}
}
