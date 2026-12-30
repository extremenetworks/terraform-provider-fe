// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// This file is the single place where text that may contain a credential is
// made safe for Terraform diagnostics and logs. Every error that leaves the
// client passes through (*Client).egress, which applies sanitize, so a new
// error path cannot forget to scrub.
//
// What is looked for:
//   - Every token this client has held, in any text. Tokens are long random
//     strings, so they never match ordinary text by coincidence.
//   - The password, only in the answer to the token exchange (loginText), the
//     one request that carries it. Anywhere else the password can only match
//     by coincidence, inside an API path or a device message ("config" in
//     /v0/configuration), and masking it there corrupts the message and shows
//     which characters the password holds. In the token exchange's answer the
//     text is withheld instead of masked, for the same reason.
//
// How sanitize works, in short: it looks for the secrets in the text as
// written AND in every decoded reading of the text (percent-escapes, JSON
// escapes, "+" as a space, layered). Every match is mapped back to the byte
// range it occupies in the ORIGINAL text, the ranges are merged, and only then
// is anything replaced. Because replacement happens once, on the original
// text, an overlapping or differently-encoded secret can never be left half
// visible, and because nothing is cut before matching, an encoded secret
// cannot be split by a length limit.

package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	truncMarker = "...(truncated)"

	// maskRounds is how many decoding steps are chained (%2573 -> %73 -> s).
	// Text encoded in more layers than this is not examined past this depth.
	// Steps are tried in every order, since the order an encoder used is not
	// known: "pa%2b+ss" needs "+" read as a space BEFORE percent-decoding,
	// while "pa%5c%22ss" needs percent-decoding BEFORE the JSON step.
	maskRounds = 3

	omitted = "(response omitted: too large to sanitize safely)"

	// maxExpansion bounds how many bytes of original text one decoded byte can
	// come from across maskRounds: one round can turn 18 bytes (a \uXXXX escape
	// whose characters are each percent-encoded) into one.
	maxExpansion = 18 * 18 * 18

	// outputWindow is how much original text is examined and kept once a body
	// is longer than the window plus the room a secret match can need. Only the
	// first maxErrorBody bytes are ever shown, so nothing past this matters; the
	// extra room beyond it lets a match that starts inside the window finish.
	outputWindow = 8 << 10
)

// viewBudget bounds the memory used by decoded readings of one text. A text
// that would need more is not shown at all (fail closed) rather than examined
// incompletely. It is a variable only so tests can lower it.
var viewBudget = 128 << 20

// viewBytesPerByte is what one byte of a decoded reading costs: the byte
// itself plus two int32 offsets.
const viewBytesPerByte = 9

// secretForms returns each non-empty secret as written and in the spellings it
// takes inside a JSON string and inside a URL.
func secretForms(secrets []string) []string {
	var forms []string
	add := func(s string) {
		if s != "" && !slices.Contains(forms, s) {
			forms = append(forms, s)
		}
	}
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		add(secret)
		// As Go's %q prints it (malformed-redirect errors quote the Location):
		// \a \v \x00 and friends are not JSON escapes.
		if q := strconv.Quote(secret); len(q) > 2 {
			add(q[1 : len(q)-1])
		}
		add(url.QueryEscape(secret))
		add(url.PathEscape(secret))
		if enc := jsonEscape(secret); enc != secret {
			add(enc)
		}
	}
	return forms
}

// jsonEscape returns secret as it appears inside a JSON string, including the
// short control escapes and the HTML-safe escapes some encoders add.
func jsonEscape(secret string) string {
	special := map[rune]string{
		'"':  "\\" + `"`,
		'\\': "\\" + "\\",
		'\b': "\\" + "b",
		'\f': "\\" + "f",
		'\n': "\\" + "n",
		'\r': "\\" + "r",
		'\t': "\\" + "t",
		'<':  "\\" + "u" + "003c",
		'>':  "\\" + "u" + "003e",
		'&':  "\\" + "u" + "0026",
	}
	var sb strings.Builder
	for _, r := range secret {
		if esc, ok := special[r]; ok {
			sb.WriteString(esc)
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// truncate shortens body to at most maxErrorBody bytes without splitting a UTF-8
// character, and replaces any invalid UTF-8 so the result is safe to send in a
// Terraform diagnostic (protobuf strings must be valid UTF-8).
func truncate(body string) string {
	body = strings.ToValidUTF8(body, "�")
	if len(body) <= maxErrorBody {
		return body
	}
	cut := maxErrorBody
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	return body[:cut] + truncMarker
}

// heldTokens returns every token this client has held. All of them are masked,
// not just the current token: a slow request may fail with a body echoing a
// token that has since been replaced.
func (c *Client) heldTokens() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.tokens)
}

// scrub makes an error body safe to show. The body is treated as plain text:
// JSON string escapes and number digits are found in the raw text and its
// decoded readings, so there is no separate JSON pass to keep in sync. login
// says the body answers the token exchange (see loginText).
func (c *Client) scrub(raw []byte, login bool) string {
	if login {
		return c.loginText(string(raw))
	}
	return c.sanitize(string(raw))
}

// passwordWithheld replaces text from the token exchange's answer that holds
// the password.
const passwordWithheld = "(the device's answer is not shown: it contains the configured password)" //nolint:gosec // a message, not a credential.

// loginNotJSON replaces the decoding error for an answer to the token exchange
// that is not the expected JSON (see send).
const loginNotJSON = "the device's answer to the login is not the expected JSON (not shown, it may hold the password)"

// loginText makes text from the answer to the token exchange safe to show. The
// device may echo the credentials it was sent, so if the password appears in
// any spelling, the whole text is withheld. It is not masked: the device's
// messages are known text, and a masked part would show which characters of
// it the password matches. Otherwise tokens are masked as everywhere else.
func (c *Client) loginText(text string) string {
	if c.holdsPassword(text) {
		return passwordWithheld
	}
	return c.sanitize(text)
}

// holdsPassword reports whether text holds the password in any spelling. It
// runs on text before anything masks or cuts it: masking a token can break a
// password match that overlaps it, and cutting can leave a prefix. It examines
// all the text sanitize can show: the window is sized for the password AND
// every held token, since masking a long run of tokens shortens the text and
// brings what follows it into view. It fails closed: text too large to
// examine counts as holding the password.
func (c *Client) holdsPassword(text string) bool {
	if c.pass == "" {
		return false
	}
	forms := secretForms([]string{c.pass})
	examined, _, _ := sanitizeWindow(text, append(secretForms(c.heldTokens()), forms...))
	spans, ok := maskSpans(examined, forms)
	return !ok || len(spans) > 0
}

// sanitizeWindow returns the part of text that is examined and shown: very
// long text is cut to the output window plus the room a match of the longest
// form can need. limit is how much of the examined text may be shown.
func sanitizeWindow(text string, forms []string) (examined string, limit int, cut bool) {
	longest := 0
	for _, f := range forms {
		longest = max(longest, len(f))
	}
	if window := outputWindow + maxExpansion*longest; len(text) > window {
		return text[:window], outputWindow, true
	}
	return text, len(text), false
}

// view is one reading of the original text, with, for every byte, the range
// of original bytes it came from. A nil start means the identity mapping.
type view struct {
	text       string
	start, end []int32
}

func (v view) rawStart(i int) int {
	if v.start == nil {
		return i
	}
	return int(v.start[i])
}

func (v view) rawEnd(i int) int { // exclusive
	if v.end == nil {
		return i + 1
	}
	return int(v.end[i])
}

// consumeFunc reports, for the text at s[i:], how many bytes (n) it decodes
// from and the bytes they decode to (out[:m]). n == 0 means "copy one byte as
// written". It does not allocate.
type consumeFunc func(s string, i int) (n int, out [4]byte, m int)

// decode builds a decoded view of v. It makes two passes so that nothing is
// allocated for text the decoder would leave unchanged (malformed escapes,
// stray backslashes) and so the budget is checked BEFORE any buffer is made:
// the first pass only counts, the second fills exactly-sized buffers. ok is
// false if the decoded reading would not fit the remaining budget.
func (v view) decode(consume consumeFunc, budget *int) (view, bool) {
	outLen, changed := 0, false
	for i := 0; i < len(v.text); {
		if n, _, m := consume(v.text, i); n > 0 {
			outLen += m
			i += n
			changed = true
			continue
		}
		outLen++
		i++
	}
	if !changed {
		return v, true
	}
	if cost := outLen * viewBytesPerByte; cost > *budget {
		return v, false
	} else {
		*budget -= cost
	}

	var sb strings.Builder
	sb.Grow(outLen)
	start := make([]int32, 0, outLen)
	end := make([]int32, 0, outLen)
	emit := func(b []byte, from, to int) {
		sb.Write(b)
		for range b {
			// Offsets index text no longer than maxResponseBody (8 MiB) plus
			// the error prefix, far below math.MaxInt32.
			start = append(start, int32(v.rawStart(from))) //nolint:gosec // bounded, see above.
			end = append(end, int32(v.rawEnd(to-1)))       //nolint:gosec // bounded, see above.
		}
	}
	for i := 0; i < len(v.text); {
		if n, out, m := consume(v.text, i); n > 0 {
			emit(out[:m], i, i+n)
			i += n
			continue
		}
		emit([]byte{v.text[i]}, i, i+1)
		i++
	}
	return view{text: sb.String(), start: start, end: end}, true
}

// decodePercent decodes every well-formed %XX and leaves anything else (the
// %ZZ in a malformed URL) as written. Unlike url.PathUnescape it never fails,
// so an invalid escape cannot keep a neighbouring secret encoded.
func (v view) decodePercent(budget *int) (view, bool) {
	if !strings.Contains(v.text, "%") {
		return v, true
	}
	return v.decode(func(s string, i int) (int, [4]byte, int) {
		if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			return 3, [4]byte{unhex(s[i+1])<<4 | unhex(s[i+2])}, 1
		}
		return 0, [4]byte{}, 0
	}, budget)
}

// decodeJSONEscapes (and the Go-quoted \a \v \xNN) decodes \uXXXX (including surrogate pairs), \", \\, \/ and
// the control escapes \b \f \n \r \t, leaving anything malformed as written.
func (v view) decodeJSONEscapes(budget *int) (view, bool) {
	if !strings.Contains(v.text, `\`) {
		return v, true
	}
	return v.decode(func(s string, i int) (int, [4]byte, int) {
		if s[i] != '\\' || i+1 >= len(s) {
			return 0, [4]byte{}, 0
		}
		switch s[i+1] {
		case '"', '\\', '/':
			return 2, [4]byte{s[i+1]}, 1
		case 'a':
			return 2, [4]byte{'\a'}, 1
		case 'v':
			return 2, [4]byte{'\v'}, 1
		case 'x':
			if len(s) >= i+4 && isHex(s[i+2]) && isHex(s[i+3]) {
				return 4, [4]byte{unhex(s[i+2])<<4 | unhex(s[i+3])}, 1
			}
			return 0, [4]byte{}, 0
		case 'b':
			return 2, [4]byte{'\b'}, 1
		case 'f':
			return 2, [4]byte{'\f'}, 1
		case 'n':
			return 2, [4]byte{'\n'}, 1
		case 'r':
			return 2, [4]byte{'\r'}, 1
		case 't':
			return 2, [4]byte{'\t'}, 1
		case 'u':
			r, ok := hex4(s[i+2:])
			if !ok {
				return 0, [4]byte{}, 0
			}
			n := 6
			if r >= 0xD800 && r < 0xDC00 && strings.HasPrefix(s[i+6:], `\u`) {
				if lo, ok := hex4(s[i+8:]); ok && lo >= 0xDC00 && lo < 0xE000 {
					r = 0x10000 + (r-0xD800)<<10 + (lo - 0xDC00)
					n = 12
				}
			}
			var out [4]byte
			return n, out, utf8.EncodeRune(out[:], r)
		}
		return 0, [4]byte{}, 0
	}, budget)
}

// hex4 parses four hex digits at the start of s.
func hex4(s string) (rune, bool) {
	if len(s) < 4 {
		return 0, false
	}
	var r rune
	for i := range 4 {
		if !isHex(s[i]) {
			return 0, false
		}
		r = r<<4 | rune(unhex(s[i]))
	}
	return r, true
}

func isHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

func unhex(b byte) byte {
	switch {
	case b >= '0' && b <= '9':
		return b - '0'
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10
	}
	return b - 'A' + 10
}

// plusAsSpace reads "+" as a space, as form encoding writes it. Offsets are
// unchanged, so the mapping is shared with v, and nothing is allocated when
// there is no "+".
func (v view) plusAsSpace(budget *int) (view, bool) {
	if !strings.Contains(v.text, "+") {
		return v, true
	}
	if len(v.text) > *budget {
		return v, false
	}
	*budget -= len(v.text)
	return view{text: strings.ReplaceAll(v.text, "+", " "), start: v.start, end: v.end}, true
}

// formDecode is "+" as a space followed by percent-decoding, as one step.
func (v view) formDecode(budget *int) (view, bool) {
	spaced, ok := v.plusAsSpace(budget)
	if !ok {
		return v, false
	}
	return spaced.decodePercent(budget)
}

// readings returns the original text and every decoded reading reachable by
// up to maskRounds decoding steps taken in any order: percent-decoding, JSON
// unescaping and (when a secret contains a space) reading "+" as a space.
// Readings with identical text are kept once. ok is false if the readings
// would exceed viewBudget.
//
// The budget is charged before each reading is built and a step that changes
// nothing allocates nothing, so total allocation stays within viewBudget even
// for text full of malformed escapes or for steps that reproduce an existing
// reading.
func readings(text string, spaceMatters bool) (views []view, ok bool) {
	steps := []func(view, *int) (view, bool){view.decodePercent, view.decodeJSONEscapes}
	if spaceMatters {
		// "+" as a space on its own, and form decoding as ONE step ("+" to a
		// space, then percent-decoding): a form-encoded value that was then
		// percent-encoded twice is otherwise one step too deep.
		steps = append(steps, view.plusAsSpace, view.formDecode)
	}
	root := view{text: text}
	views = []view{root}
	seen := map[string]bool{text: true}
	frontier := []view{root}
	budget := viewBudget
	for range maskRounds {
		var next []view
		for _, v := range frontier {
			for _, step := range steps {
				n, ok := step(v, &budget)
				if !ok {
					return nil, false
				}
				if seen[n.text] {
					continue
				}
				seen[n.text] = true
				views = append(views, n)
				next = append(next, n)
			}
		}
		frontier = next
	}
	return views, true
}

// matcher finds every occurrence of one secret form, overlapping ones
// included, in linear time. Plain repeated strings.Index calls are quadratic
// for a repetitive form in a repetitive text ("aaa…a" in "aaa…a"), which a long
// token and an allowed multi-megabyte error body would turn into minutes of
// work.
type matcher struct {
	form   string
	border int     // length of the longest proper prefix of form that is also a suffix
	pi     []int32 // KMP failure function; kept only when border > 0
}

// newMatchers builds a matcher for every form that could occur in a text of
// length textLen (a longer form cannot). The failure tables cost 4 bytes per
// byte of form and are charged to viewBudget up front; ok is false if they do
// not fit.
func newMatchers(forms []string, textLen int) ([]matcher, bool) {
	var matchers []matcher
	cost := 0
	for _, form := range forms {
		if len(form) > textLen {
			continue
		}
		if cost += 4 * len(form); cost > viewBudget {
			return nil, false
		}
		pi := make([]int32, len(form))
		for i, k := 1, 0; i < len(form); i++ {
			for k > 0 && form[i] != form[k] {
				k = int(pi[k-1])
			}
			if form[i] == form[k] {
				k++
			}
			pi[i] = int32(k)
		}
		m := matcher{form: form, border: int(pi[len(form)-1])}
		if m.border > 0 {
			m.pi = pi // only a form that overlaps itself needs the table to scan
		}
		matchers = append(matchers, m)
	}
	return matchers, true
}

// each calls fn with the start of every occurrence of the form in text, in
// increasing order, until fn returns false.
func (m matcher) each(text string, fn func(start int) bool) {
	n := len(m.form)
	if m.border == 0 {
		// The form cannot overlap itself, so after a match the next one starts
		// at least n bytes later; strings.Index is the fast way to find it.
		for from := 0; from <= len(text)-n; {
			idx := strings.Index(text[from:], m.form)
			if idx < 0 {
				return
			}
			if !fn(from + idx) {
				return
			}
			from += idx + n
		}
		return
	}
	// Knuth-Morris-Pratt: one pass, never re-reading a byte of text.
	for i, k := 0, 0; i < len(text); i++ {
		for k > 0 && text[i] != m.form[k] {
			k = int(m.pi[k-1])
		}
		if text[i] == m.form[k] {
			k++
		}
		if k == n {
			if !fn(i - n + 1) {
				return
			}
			k = int(m.pi[k-1])
		}
	}
}

// span is a byte range of the original text.
type span struct{ start, end int }

// maxSpans bounds how many separate match ranges are collected. Matches that
// touch or overlap are merged as they are found, so reaching the cap takes a
// pathological body (a secret repeated with gaps, such as "pxpxpx..." for the
// password "p"); sanitize then withholds the text rather than use unbounded
// memory.
const maxSpans = 1 << 17

// maskSpans returns the merged ranges of text that hold any secret form in any
// reading of the text.
func maskSpans(text string, forms []string) (spans []span, ok bool) {
	matchers, ok := newMatchers(forms, len(text))
	if !ok {
		return nil, false
	}
	spaceMatters := slices.ContainsFunc(forms, func(f string) bool { return strings.Contains(f, " ") })
	views, ok := readings(text, spaceMatters)
	if !ok {
		return nil, false
	}
	for _, v := range views {
		for _, m := range matchers {
			streamStart := len(spans)
			m.each(v.text, func(a int) bool {
				s := span{v.rawStart(a), v.rawEnd(a + len(m.form) - 1)}
				// Matches of one form arrive in order, so merge them on the fly.
				if n := len(spans); n > streamStart && s.start <= spans[n-1].end {
					spans[n-1].end = max(spans[n-1].end, s.end)
					return true
				}
				spans = append(spans, s)
				return len(spans) <= maxSpans
			})
			if len(spans) > maxSpans {
				return nil, false
			}
		}
	}
	slices.SortFunc(spans, func(a, b span) int { return a.start - b.start })
	merged := spans[:0]
	for _, s := range spans {
		if n := len(merged); n > 0 && s.start <= merged[n-1].end {
			merged[n-1].end = max(merged[n-1].end, s.end)
			continue
		}
		merged = append(merged, s)
	}
	return merged, true
}

// sanitize makes arbitrary text safe to show: every occurrence of any token
// this client has held is replaced with "***", however the text spells it, and
// the result is bounded in length. The password is not looked for (see the file
// comment and loginText).
//
// Matches are located in the text as written and in each decoded reading (see
// the file comment), mapped back to ranges of the original, merged, and
// replaced in one pass over the original text. The text is cut only after
// that, and only the first maxErrorBody bytes of the result are ever shown.
// For very long text, only the start is examined, with enough extra room that
// any match beginning in the part that is kept can finish.
func (c *Client) sanitize(text string) string {
	forms := secretForms(c.heldTokens())
	text, limit, cut := sanitizeWindow(text, forms)

	spans, ok := maskSpans(text, forms)
	if !ok {
		return omitted
	}
	var out strings.Builder
	pos := 0
	for _, s := range spans {
		if s.start >= limit {
			cut = cut || s.start < len(text)
			break
		}
		out.WriteString(text[pos:s.start])
		out.WriteString("***")
		pos = s.end
	}
	if pos < limit {
		out.WriteString(text[pos:limit])
	}
	result := truncate(out.String())
	if cut && !strings.HasSuffix(result, truncMarker) {
		result += truncMarker
	}
	return result
}

// sanitizedError is an error whose message has been through sanitize. The
// original error stays reachable through Unwrap, so errors.Is/As keep working
// (context cancellation, timeouts, *APIError and NotFound).
type sanitizedError struct {
	msg string
	err error
}

func (e *sanitizedError) Error() string { return e.msg }
func (e *sanitizedError) Unwrap() error { return e.err }

// egress is the single exit for errors leaving the client. It returns err with
// a sanitized message, whatever produced it (API error, transport error,
// decoding failure, login failure).
func (c *Client) egress(err error) error {
	if err == nil {
		return nil
	}
	return &sanitizedError{msg: c.sanitize(err.Error()), err: err}
}

// transportError wraps a failure from the HTTP transport.
//
// For a *url.Error the URL is rebuilt from its decoded parts rather than
// printed: query, fragment and userinfo are dropped, and the path is kept only
// for our own host and is shown decoded. A redirect target on another host is
// reduced to scheme and host, since its path is controlled by whoever sent the
// redirect. Everything is then sanitized.
//
// passwordSent says the device had the password before this request: a
// certificate error then shows no details (see certificateError).
func (c *Client) transportError(err error, passwordSent bool) error {
	msg := err.Error()
	if passwordSent && certificateError(err) {
		return &sanitizedError{msg: certificateWithheld, err: err}
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		inner := c.sanitize(ue.Err.Error())
		if u, perr := url.Parse(ue.URL); perr == nil {
			shown := u.Scheme + "://" + u.Host
			if own, oerr := url.Parse(c.host); oerr == nil && own.Host == u.Host {
				shown += u.Path // already decoded; RawPath is deliberately not used
			} else {
				shown += "/..."
			}
			// Sanitize before quoting: %q would escape characters inside a
			// secret and defeat the match.
			msg = ue.Op + " " + strconv.Quote(c.sanitize(shown)) + ": " + inner
		} else {
			msg = ue.Op + ": " + inner
		}
	}
	return &sanitizedError{msg: c.sanitize(msg), err: err}
}

// loginDetailWithheld replaces the detail of a token-exchange failure that may
// hold text the device sent (see loginTransportError).
const loginDetailWithheld = "the device's answer to the login could not be read (details not shown: they may hold the password)"

// loginTransportError wraps a failure of the token exchange, the request that
// carries the password, from the HTTP transport (stage "") or from reading the
// answer (stage "read response"). Once the device has the password, any text
// it sends may echo it: a redirect target, a malformed header or trailer that
// Go quotes. Looking for the password in that text has proved fragile (it
// depends on how Go quotes and cuts it, and a check that depends on the
// password tells a reader something about it), so the decision does not look
// at the password at all:
//   - The URL shown is always our own login URL (with the base path), never a
//     redirect target. A login is never redirected (sameHostRedirects).
//   - The detail is shown only for failures that hold no text from the device
//     (noDeviceText). Every other detail is replaced by loginDetailWithheld.
//   - passwordSent says the device had the password before this request (a
//     retry, or a later login). A certificate error is then withheld too: the
//     device may present a certificate that echoes the password.
//
// The original error stays reachable through Unwrap.
func (c *Client) loginTransportError(err error, stage string, passwordSent bool) error {
	inner, op := err, "Post"
	var ue *url.Error
	if stage == "" && errors.As(err, &ue) {
		inner, op = ue.Err, ue.Op
	}
	detail := loginDetailWithheld
	switch {
	case noDeviceText(inner) && (!passwordSent || !certificateError(inner)):
		detail = inner.Error()
	case timedOut(inner):
		detail = loginTimedOut
	}
	prefix := stage
	if prefix == "" {
		shown := authTokenGeneratePath
		if own, perr := url.Parse(c.host); perr == nil {
			// Scheme, host and the configured base path; never userinfo or a query.
			shown = own.Scheme + "://" + own.Host + strings.TrimRight(own.Path, "/") + authTokenGeneratePath
		}
		prefix = op + " " + strconv.Quote(shown)
	}
	return &sanitizedError{msg: c.sanitize(prefix + ": " + detail), err: err}
}

// errLoginRedirect refuses a redirect of the token exchange: following it would
// send the password again, possibly over a new connection.
var errLoginRedirect = errors.New("refusing to follow a redirect of the login (it would send the password again)")

// certificateWithheld replaces a certificate error once the device has the
// password (see certificateError).
const certificateWithheld = "the device's TLS certificate was not accepted (details not shown: the device already had the password, and a certificate may echo it)"

// certificateError reports whether err holds a certificate check failure. Its
// text quotes names from the device's certificate, which the device chooses;
// once it has the password, they may echo it.
func certificateError(err error) bool {
	var verification *tls.CertificateVerificationError
	var hostname x509.HostnameError
	var authority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	return errors.As(err, &verification) || errors.As(err, &hostname) || errors.As(err, &authority) || errors.As(err, &invalid)
}

// loginTimedOut replaces the text of a timeout during the token exchange (see
// timedOut).
const loginTimedOut = "the device did not answer the login in time (timeout)"

// timedOut reports whether err is a timeout. Its text is never shown for the
// token exchange: when the client's time limit has passed, net/http wraps
// whatever error it got, a malformed header or trailer quoting the device
// included, and only appends "(Client.Timeout exceeded ...)".
func timedOut(err error) bool {
	timeout, ok := err.(interface{ Timeout() bool })
	return ok && timeout.Timeout()
}

// noDeviceText reports whether err is a failure whose text holds nothing the
// device sent after it had the password: a cancellation, the end of the
// deadline, the connection closing, a network error (our own addresses and the system's
// message), a name lookup, our own refusal of a login redirect, or a TLS
// failure. A certificate is presented before the request is written, so on
// the first login it cannot echo the password; later, loginTransportError and
// transportError withhold certificate errors. The type of err itself
// is checked, not the errors it wraps: a wrapper may add text of its own.
func noDeviceText(err error) bool {
	switch err {
	case context.Canceled, context.DeadlineExceeded, io.EOF, io.ErrUnexpectedEOF, errLoginRedirect:
		return true
	}
	switch err.(type) {
	case *net.OpError, *net.DNSError, *tls.CertificateVerificationError, tls.RecordHeaderError, tls.AlertError,
		x509.HostnameError, x509.UnknownAuthorityError, x509.CertificateInvalidError:
		return true
	}
	return false
}
