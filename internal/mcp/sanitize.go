package mcp

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxFieldBytes caps every text field taken from Sonarr (design §5.1, D9).
const MaxFieldBytes = 1024

// maxScan bounds the input examined, whatever the NAS sends: cost is linear
// in this, never in the size of the frame.
const maxScan = 4 * MaxFieldBytes

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// Sanitize makes text from other software safe to hand to a model. Only the
// first maxScan bytes are looked at. Control and format characters are
// removed, whitespace runs collapse to one space, and in one linear pass HTML
// comments, script and style blocks and complete tags (<...>) are dropped; a
// "<" that does not open a complete tag stays as text ("x<y"). The result is
// cut at MaxFieldBytes on a rune boundary, with an ellipsis marker.
func Sanitize(s string) string {
	if len(s) > maxScan {
		s = s[:maxScan]
	}
	s = strings.ToValidUTF8(s, "�")
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == '\r':
			return ' '
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), r == ' ', r == ' ':
			return -1
		}
		return r
	}, s)
	low := asciiLower(s)
	var out strings.Builder
	for i := 0; i < len(s); {
		if s[i] != '<' || i+1 >= len(s) {
			out.WriteByte(s[i])
			i++
			continue
		}
		end := -1 // index just past the construct to drop, -1: not one
		switch {
		case strings.HasPrefix(s[i:], "<!--"):
			if j := strings.Index(s[i+4:], "-->"); j >= 0 {
				end = i + 4 + j + 3
			} else {
				end = len(s) // an unclosed comment hides the rest
			}
		case strings.HasPrefix(low[i:], "<script") || strings.HasPrefix(low[i:], "<style"):
			name := "script"
			if low[i+2] == 't' {
				name = "style"
			}
			n := i + 1 + len(name)
			if n >= len(s) || !isLetter(s[n]) {
				if j := strings.Index(low[n:], "</"+name); j >= 0 {
					k := strings.IndexByte(s[n+j:], '>')
					if k < 0 {
						end = len(s)
					} else {
						end = n + j + k + 1
					}
				} else {
					end = len(s)
				}
				break
			}
			fallthrough
		default:
			c := s[i+1]
			if isLetter(c) || c == '/' || c == '!' || c == '?' {
				if j := strings.IndexByte(s[i:], '>'); j >= 0 {
					end = i + j + 1
				}
			}
		}
		if end < 0 {
			out.WriteByte('<')
			i++
			continue
		}
		// A removed construct can join a kept "<" to what follows it
		// ("<<b>b>"): drop those too.
		cur := strings.TrimRight(out.String(), "<")
		out.Reset()
		out.WriteString(cur)
		i = end
	}
	r := strings.Join(strings.Fields(out.String()), " ")
	if len(r) > MaxFieldBytes {
		cut := MaxFieldBytes - len("…")
		for cut > 0 && !utf8.RuneStart(r[cut]) {
			cut--
		}
		r = r[:cut] + "…"
	}
	return r
}

// urlPattern finds URLs in free text: a scheme (even glued to what comes
// before it), "://" and everything up to white space or a quote, without a
// closing parenthesis or punctuation at the end.
var urlPattern = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]{1,15}://[^\s"'<>]*[^\s"'<>).,;:!?]`)

// RedactURLs cuts every URL in free text from a download client to its scheme
// and host: the path, query and user info can carry an indexer API key
// (#42). Use it on Sanitize's output.
func RedactURLs(s string) string {
	return urlPattern.ReplaceAllStringFunc(s, func(m string) string {
		u, err := url.Parse(m)
		if err != nil || u.Host == "" {
			return "[link]"
		}
		out := u.Scheme + "://" + u.Host
		if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			out += "/…"
		}
		return out
	})
}
