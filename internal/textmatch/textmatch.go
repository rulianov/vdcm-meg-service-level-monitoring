// Package textmatch is how the text filters of the alarm, incident, service and device lists read their search text.
//
// There are three ways to match, always without regard to case:
//
//   - substring (the default): the text is somewhere in the value ("ts" is in "events");
//   - whole word (qWord=true): the text is a word of its own, delimited by anything that is not a letter, a digit or "_"
//     ("ts" is in "TS 233.31.1.8" but not in "events");
//   - regular expression (qRegex=true): the whole text is one pattern.
//
// Whole word and regular expression both reach PostgreSQL as a case-insensitive regular expression match (`~*`) with the
// pattern bound as a parameter; the text of the user is never part of the SQL.
package textmatch

import (
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
)

// Mode is how the text of a filter is matched. The zero value is a substring match.
type Mode struct {
	// Word: every word of the text has to be found as a whole word.
	Word bool
	// Regex: the text is a regular expression (it wins over Word: a pattern writes its own word boundaries).
	Regex bool
}

// FromQuery reads qWord and qRegex ("true" or "1").
func FromQuery(q url.Values) Mode {
	on := func(key string) bool {
		v := strings.ToLower(strings.TrimSpace(q.Get(key)))
		return v == "true" || v == "1"
	}
	m := Mode{Word: on("qWord"), Regex: on("qRegex")}
	if m.Regex {
		m.Word = false
	}
	return m
}

// Pattern reports whether the values Terms returns are regular expressions to match with `~*`, and not plain text.
func (m Mode) Pattern() bool { return m.Word || m.Regex }

// Terms turns the text of the filter into the values that all have to match. In a substring match they are the words
// as typed; for whole words each word becomes a pattern; for a regular expression the whole trimmed text is one pattern,
// so spaces in it count. maxTerms bounds the number of words; maxRunes the length of the text. problem is a sentence for
// the user, empty when the text is fine.
func (m Mode) Terms(text string, maxTerms, maxRunes int) (terms []string, problem string) {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > maxRunes {
		return nil, "q must be at most " + strconv.Itoa(maxRunes) + " characters"
	}
	if text == "" {
		return nil, ""
	}
	if m.Regex {
		pat, err := Regex(text)
		if err != nil {
			return nil, "q is not a valid regular expression: " + err.Error()
		}
		return []string{pat}, ""
	}
	terms = strings.Fields(text)
	if len(terms) > maxTerms {
		terms = terms[:maxTerms]
	}
	if m.Word {
		for i, t := range terms {
			terms[i] = Word(t)
		}
	}
	return terms, ""
}

// One is for the lists that match the whole text as one phrase (services, devices): the value to bind, trimmed. For a
// substring match it is the text itself; for whole words the phrase as a whole word; for a regular expression the pattern.
// problem is a sentence for the user, empty when the text is fine.
func (m Mode) One(text string, maxRunes int) (value string, problem string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", ""
	}
	if utf8.RuneCountInString(text) > maxRunes {
		return "", "q must be at most " + strconv.Itoa(maxRunes) + " characters"
	}
	switch {
	case m.Regex:
		pat, err := Regex(text)
		if err != nil {
			return "", "q is not a valid regular expression: " + err.Error()
		}
		return pat, ""
	case m.Word:
		return Word(text), ""
	}
	return text, ""
}

// SplitQuoted takes the quoted names out of a filter text: `"Service Loss" input` is the name `Service Loss` and the rest
// `input`. A quoted name stands for exactly that alarm name (the caller compares it, whatever the case), so the words
// inside the quotes are not searched for as words. White space inside the quotes is collapsed. An empty pair of quotes
// is dropped, and a quote that is never closed is an ordinary character of the rest. A regular expression does not use
// this: its quotes are its own.
func SplitQuoted(text string) (names []string, rest string) {
	var b strings.Builder
	for {
		open := strings.IndexByte(text, '"')
		if open < 0 {
			break
		}
		end := strings.IndexByte(text[open+1:], '"')
		if end < 0 {
			break // not closed: the rest of the text, quote included, is plain
		}
		b.WriteString(text[:open])
		b.WriteByte(' ')
		if name := strings.Join(strings.Fields(text[open+1:open+1+end]), " "); name != "" {
			names = append(names, name)
		}
		text = text[open+1+end+1:]
	}
	b.WriteString(text)
	return names, strings.Join(strings.Fields(b.String()), " ")
}

// Word is the pattern that finds term as a whole word: not preceded and not followed by a letter, a digit or "_".
func Word(term string) string {
	return `(^|[^[:alnum:]_])` + regexp.QuoteMeta(term) + `($|[^[:alnum:]_])`
}

// Regex checks a pattern the user wrote and returns it in the form PostgreSQL reads.
//
// The pattern has to be valid in Go's RE2 syntax first: that is the syntax the user is told about, it has no
// backreferences or lookaround, and the answer for a mistake is a sentence and not a database error. RE2 and the
// PostgreSQL "advanced regular expressions" are close but not equal, so what the two read differently is translated
// (\b \B \z) or refused with a sentence (inline flags, \p{..}, \Q..\E, \x41, named groups, repeat counts above 255,
// the POSIX classes PostgreSQL does not have); see toARE. A leading (?i) is dropped: matching ignores case anyway.
func Regex(pattern string) (string, error) {
	p := strings.TrimPrefix(pattern, "(?i)")
	if _, err := regexp.Compile(p); err != nil {
		msg := err.Error()
		// "error parsing regexp: missing closing ): `(ab`" -> "missing closing ): `(ab`"
		if i := strings.Index(msg, ": "); i >= 0 && strings.HasPrefix(msg, "error parsing regexp") {
			msg = msg[i+2:]
		}
		return "", &PatternError{msg: msg}
	}
	out, err := toARE(p)
	if err != nil {
		return "", &PatternError{msg: err.Error()}
	}
	return out, nil
}

// MatchesEmpty reports whether the pattern matches the empty text: it then matches every value (".*", "a*", "^"), which
// a search that lists hits has no use for.
func MatchesEmpty(pattern string) bool {
	re, err := regexp.Compile("(?i)" + strings.TrimPrefix(pattern, "(?i)"))
	return err == nil && re.MatchString("")
}

// IsPatternError reports whether err is PostgreSQL refusing a regular expression (SQLSTATE 2201B: invalid regular
// expression, or one too complex). The handlers answer it with a 400.
func IsPatternError(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "2201B"
}

// PatternError is a regular expression that does not parse.
type PatternError struct{ msg string }

func (e *PatternError) Error() string { return e.msg }

var posixClasses = map[string]bool{"alnum": true, "alpha": true, "blank": true, "cntrl": true, "digit": true, "graph": true,
	"lower": true, "print": true, "punct": true, "space": true, "upper": true, "xdigit": true}

// maxRepeat is the largest repeat count of a PostgreSQL pattern.
const maxRepeat = 255

// toARE rewrites a pattern that Go accepts into PostgreSQL's syntax, or says what to change.
func toARE(p string) (string, error) {
	var b strings.Builder
	rs := []rune(p)
	inClass := false
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\' && i+1 < len(rs):
			n := rs[i+1]
			i++
			switch {
			case n == 'p' || n == 'P':
				return "", errors.New(`\p{...} is not supported: write the characters, or a class such as [[:alpha:]]`)
			case n == 'Q' || n == 'E':
				return "", errors.New(`\Q...\E is not supported: put a backslash before each special character`)
			case n == 'x' || n == 'C':
				return "", errors.New(`\` + string(n) + ` is not supported: write the character itself`)
			case n >= '0' && n <= '9':
				return "", errors.New(`\` + string(n) + ` is not supported: write the character itself`)
			case inClass && (n == 'D' || n == 'S' || n == 'W'):
				return "", errors.New(`\` + string(n) + ` is not supported inside [...]`)
			case !inClass && n == 'b':
				b.WriteString(`\y`)
			case !inClass && n == 'B':
				b.WriteString(`\Y`)
			case !inClass && n == 'z':
				b.WriteString(`\Z`)
			default:
				b.WriteRune(c)
				b.WriteRune(n)
			}
		case !inClass && c == '(' && i+1 < len(rs) && rs[i+1] == '?':
			if i+2 < len(rs) && rs[i+2] == ':' {
				b.WriteString("(?:")
				i += 2
				break
			}
			return "", errors.New("(?...) is only supported as (?:...): flags and named groups are not, and matching ignores case anyway")
		case !inClass && c == '{':
			j := i + 1
			for j < len(rs) && (rs[j] >= '0' && rs[j] <= '9' || rs[j] == ',') {
				j++
			}
			body := string(rs[i+1 : min(j, len(rs))])
			if j >= len(rs) || rs[j] != '}' || !validRepeat(body) {
				b.WriteString(`\{`) // a brace that is no repeat is an ordinary character in both syntaxes
				break
			}
			for _, part := range strings.Split(body, ",") {
				if n, _ := strconv.Atoi(part); n > maxRepeat {
					return "", errors.New("a repeat count is at most " + strconv.Itoa(maxRepeat))
				}
			}
			b.WriteString("{" + body + "}")
			i = j
		case !inClass && c == '[':
			inClass = true
			b.WriteRune(c)
			if i+1 < len(rs) && rs[i+1] == '^' {
				b.WriteRune('^')
				i++
			}
			// A "]" right after "[" or "[^" is a member of the class, not its end.
			if i+1 < len(rs) && rs[i+1] == ']' {
				b.WriteString(`\]`)
				i++
			}
		case inClass && c == '[':
			if i+1 < len(rs) && rs[i+1] == ':' {
				rest := string(rs[i:])
				end := strings.Index(rest, ":]")
				if end < 0 {
					return "", errors.New("[: is not closed")
				}
				name := rest[2:end]
				if !posixClasses[name] {
					return "", errors.New("[:" + name + ":] is not a class PostgreSQL has; use alpha, digit, alnum, upper, lower, space, punct, xdigit, print, graph, blank or cntrl")
				}
				b.WriteString("[:" + name + ":]")
				i += utf8.RuneCountInString(rest[:end+2]) - 1
				break
			}
			b.WriteString(`\[`) // a literal "[" (and not the start of [.x.] or [=x=])
		case inClass && c == ']':
			inClass = false
			b.WriteRune(c)
		default:
			b.WriteRune(c)
		}
	}
	return b.String(), nil
}

// validRepeat: {n}, {n,} or {n,m} (the part between the braces).
func validRepeat(body string) bool {
	parts := strings.Split(body, ",")
	if len(parts) > 2 || parts[0] == "" {
		return false
	}
	return true
}
