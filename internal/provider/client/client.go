// Copyright (c) Extreme Networks, Inc.
// SPDX-License-Identifier: MPL-2.0

// Package client is the shared Fabric Engine REST client used by every
// resource and data source. It is deliberately small and transport-only:
// no business logic lives here.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// authTokenGeneratePath is the FE token-generation endpoint (relative to base).
const authTokenGeneratePath = "/v0/operation/auth-token/:generate" //nolint:gosec // an API path, not a credential.

const (
	defaultTimeout = 60 * time.Second

	// defaultMaxConcurrentRequests caps the requests in flight to one device
	// when Config.MaxConcurrentRequests is not set.
	defaultMaxConcurrentRequests = 3

	// maxResponseBody caps how much of a response is read into memory.
	maxResponseBody = 8 << 20

	// maxErrorBody bounds how much of a failed response is kept in an APIError.
	maxErrorBody = 512
)

// Config holds the settings used to build a Client.
type Config struct {
	Host     string // e.g. https://10.0.0.1/rest/openapi
	Username string
	Password string
	// Token, when set, is used as-is and no login is performed.
	Token string
	// TokenTTL is the lifetime in seconds asked for the token that the login
	// with Username and Password generates (the OpenAPI allows 60-86400).
	// Zero leaves it out of the request, so the device default applies.
	TokenTTL int64
	Insecure bool
	// RootCAs, when set, are the only CAs trusted for the device certificate;
	// nil means the system's trusted CAs.
	RootCAs *x509.CertPool
	// Timeout is the per-request timeout. Zero means the default (60s).
	Timeout time.Duration
	// Retries is the number of extra attempts for transient failures
	// (HTTP 429/502/503/504 and transport errors on GET).
	Retries int64
	// UserAgent is sent on every request. Empty means "terraform-provider-fe".
	UserAgent string
	// Debug asks the device to log debug details for each API request except
	// the token exchange. DebugLevel (1-2) sets the detail; 0 leaves it
	// to the device. Both are ignored when Debug is false.
	Debug      bool
	DebugLevel int64
	// MaxConcurrentRequests caps the requests in flight to the device at
	// once, independent of Terraform's -parallelism. Zero or less means the
	// default (3). Writes are also serialised (one at a time) within the cap.
	MaxConcurrentRequests int64
}

// Client talks to a Fabric Engine device's OpenAPI (VOSS 9.3.1+).
//
// Authentication is lazy: no request is made when the client is built. The
// first request exchanges credentials for a token when needed, then uses the
// token to GET /v0/state/openapi and /v0/state/system before proceeding. A
// configured static token is used directly without a credential exchange.
// OpenapiVersion and DeviceModel return the discovered application version and
// system sysName respectively, or an empty string before discovery. If the device
// later answers 401, credential-based clients log in again once, reload the
// metadata, and retry; static tokens are never refreshed.
type Client struct {
	host    string
	user    string
	pass    string
	ttl     int64 // token lifetime asked at login; 0 = device default
	static  bool  // token supplied by the user; never refreshed
	retries int64
	agent   string
	// debugQuery is appended to every request except the token exchange;
	// empty when debug is off.
	debugQuery string
	// writeGate serialises everything that mutates device state: configuration
	// writes and token exchanges. The device API is effectively single-writer.
	// It is the only lock held across network I/O, so there is no lock-order
	// problem: callers that already hold it say so (holdsWrite).
	writeGate chan struct{} // capacity 1; a context-aware mutex, see lockWrite
	// requestSlots caps the requests in flight. A slot is held only for one
	// HTTP exchange, never while waiting for writeGate, so a writer waiting
	// for a slot always gets one once the exchanges in flight finish.
	requestSlots   chan struct{}
	http           *http.Client
	mu             sync.Mutex // guards the fields below
	token          string
	loggedIn       bool
	openapiVersion string
	deviceModel    string
	// gen counts completed authentication attempts; authErr/authShareable
	// record the outcome of the latest one so queued callers can share it.
	gen           uint64
	authErr       error
	authShareable bool
	rejected      error // credentials refused by the device (401/403); never resubmitted
	// passwordSent records that a login request, password included, has been
	// written to a connection. From then on the device may echo the password
	// in anything it sends, including a certificate on a new connection.
	passwordSent atomic.Bool
	tokens       []string // every token ever held; all are masked in error bodies
}

// New builds a client with default timeout and no retries. insecure disables
// TLS verification (lab only).
func New(host, user, pass string, insecure bool) *Client {
	return NewWithConfig(Config{Host: host, Username: user, Password: pass, Insecure: insecure})
}

// NewWithConfig builds a client from cfg. It performs no network I/O.
func NewWithConfig(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	slots := cfg.MaxConcurrentRequests
	if slots <= 0 {
		slots = defaultMaxConcurrentRequests
	}
	c := &Client{
		host:         strings.TrimRight(cfg.Host, "/"),
		user:         cfg.Username,
		pass:         cfg.Password,
		ttl:          cfg.TokenTTL,
		token:        cfg.Token,
		static:       cfg.Token != "",
		retries:      max(cfg.Retries, 0),
		agent:        userAgent(cfg.UserAgent),
		debugQuery:   debugQuery(cfg.Debug, cfg.DebugLevel),
		writeGate:    make(chan struct{}, 1),
		requestSlots: make(chan struct{}, slots),
		http: &http.Client{
			Timeout:       timeout,
			CheckRedirect: sameHostRedirects,
			Transport: &http.Transport{
				Proxy: http.ProxyFromEnvironment,
				TLSClientConfig: &tls.Config{
					MinVersion:         tls.VersionTLS12,
					RootCAs:            cfg.RootCAs,
					InsecureSkipVerify: cfg.Insecure, //nolint:gosec // opt-in, lab use only.
				},
			},
		},
	}
	c.setToken(cfg.Token)
	return c
}

// sameHostRedirects follows redirects only within the original host and never
// from https to http. Go forwards custom headers such as X-Auth-Token (and
// replays a POST body on 307/308) across hosts, so following a redirect to
// another host would hand it the token or the login password.
func sameHostRedirects(req *http.Request, via []*http.Request) error {
	if strings.HasSuffix(via[0].URL.Path, authTokenGeneratePath) {
		return errLoginRedirect
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	origin := via[0].URL
	if req.URL.Host != origin.Host {
		return errors.New("refusing to follow a redirect to a different host")
	}
	if origin.Scheme == "https" && req.URL.Scheme != "https" {
		return errors.New("refusing to follow a redirect from https to http")
	}
	return nil
}

// debugQuery builds the API debug query parameters. The parameter names are
// the ones the OpenAPI defines (debug, debugLvl).
func debugQuery(debug bool, level int64) string {
	if !debug {
		return ""
	}
	query := url.Values{"debug": {"true"}}
	if level > 0 {
		query.Set("debugLvl", strconv.FormatInt(level, 10))
	}
	return query.Encode()
}

func userAgent(v string) string {
	if v == "" {
		return "terraform-provider-fe"
	}
	return v
}

// setToken records a new token and remembers it for redaction. The caller must
// hold mu.
func (c *Client) setToken(token string) {
	c.token = token
	if token != "" && !slices.Contains(c.tokens, token) {
		c.tokens = append(c.tokens, token)
	}
}

// lockWrite takes the write gate, or returns ctx's error if the caller is
// cancelled while queued, so a cancelled caller does not have to wait out
// another operation's network timeouts and retry backoffs.
func (c *Client) lockWrite(ctx context.Context) error {
	select {
	case c.writeGate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *Client) unlockWrite() { <-c.writeGate }

func (c *Client) currentToken() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.token
}

func (c *Client) OpenapiVersion() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.openapiVersion
}

func (c *Client) DeviceModel() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.deviceModel
}

// applyAuth attaches the current token, if any, and returns the token it used
// so a 401 can be attributed to the credential that was actually sent.
func (c *Client) applyAuth(req *http.Request) string {
	token := c.currentToken()
	if token != "" {
		// Present the token both ways: the spec declares a cookie (x-auth-token),
		// but many FE/EXOS builds expect the X-Auth-Token header.
		req.AddCookie(&http.Cookie{Name: "x-auth-token", Value: token}) //nolint:gosec // a request cookie: Secure, HttpOnly and SameSite only apply to cookies a server sets.
		req.Header.Set("X-Auth-Token", token)
	}
	return token
}

// canLogin reports whether the client holds credentials it can exchange for a token.
func (c *Client) canLogin() bool {
	return !c.static && c.user != "" && c.pass != ""
}

// Login generates a token from the device using the configured credentials,
// even if one is already held. It is called automatically on first use and
// after a 401, so callers normally do not need it; it is exported for
// diagnostics and tests.
func (c *Client) Login(ctx context.Context) error {
	return c.egress(c.authenticate(ctx, 0, "", false, true))
}

// login performs the token exchange. The caller must hold the write gate.
//
// A failure is returned as a plain error, deliberately not wrapping an
// *APIError: a 404 from the login endpoint (wrong base_path) must not look
// like a missing resource to NotFound and drop it from state.
func (c *Client) login(ctx context.Context) error {
	if !c.canLogin() {
		return fmt.Errorf("token generate: no username and password configured")
	}
	var out struct {
		Token string `json:"token"`
	}
	body := map[string]any{"username": c.user, "password": c.pass}
	if c.ttl > 0 {
		body["ttl"] = c.ttl
	}
	if err := c.send(ctx, http.MethodPost, authTokenGeneratePath, body, &out, reauth{}); err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			detail := ae.Message
			if detail == "" {
				detail = ae.Body
			}
			msg := fmt.Sprintf("token generate: HTTP %d from %s: %s", ae.Status, authTokenGeneratePath, detail)
			if ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden {
				return &credentialsRejectedError{msg: msg}
			}
			return errors.New(msg)
		}
		return fmt.Errorf("token generate: %w", err)
	}
	if out.Token == "" {
		return fmt.Errorf("token generate: empty token in response")
	}
	c.mu.Lock()
	c.setToken(out.Token)
	c.loggedIn = false
	c.mu.Unlock()
	return c.discoverDeviceMetadata(ctx)
}

func (c *Client) discoverDeviceMetadata(ctx context.Context) error {
	if err := c.discoverOpenapiVersion(ctx); err != nil {
		return err
	}
	if err := c.discoverDeviceModel(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	c.loggedIn = true
	c.mu.Unlock()
	return nil
}

func (c *Client) discoverOpenapiVersion(ctx context.Context) error {
	var state struct {
		Application *string `json:"application"`
		Version     *struct {
			Application *string `json:"application"`
		} `json:"version"`
	}
	if err := c.send(ctx, http.MethodGet, "/v0/state/openapi", nil, &state, reauth{}); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return fmt.Errorf("read OpenAPI application version: %v", err)
		}
		return fmt.Errorf("read OpenAPI application version: %w", err)
	}
	version := state.Application
	if version == nil && state.Version != nil {
		version = state.Version.Application
	}
	if version == nil || *version == "" {
		return errors.New("read OpenAPI application version: missing application version in response")
	}
	c.mu.Lock()
	c.openapiVersion = *version
	c.mu.Unlock()
	return nil
}

func (c *Client) discoverDeviceModel(ctx context.Context) error {
	var state struct {
		SysName string `json:"sysName"`
	}
	if err := c.send(ctx, http.MethodGet, "/v0/state/system", nil, &state, reauth{}); err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return fmt.Errorf("read device model: %v", err)
		}
		return fmt.Errorf("read device model: %w", err)
	}
	if strings.TrimSpace(state.SysName) == "" {
		return errors.New("read device model: missing sysName in response")
	}
	c.mu.Lock()
	c.deviceModel = state.SysName
	c.mu.Unlock()
	return nil
}

// credentialsRejectedError means the device refused the configured username and
// password. It is remembered for the life of the client: resubmitting the same
// credentials cannot succeed and, on a device with account lockout, would only
// add failed attempts.
type credentialsRejectedError struct{ msg string }

func (e *credentialsRejectedError) Error() string { return e.msg }

// authGen returns the number of authentication attempts completed so far.
func (c *Client) authGen() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// authenticate runs a token exchange under the write gate (unless the caller already
// holds it) and shares the outcome with everyone who queued behind it.
//
// seenGen is the value of authGen the caller observed before it queued for the
// request that needed authentication, and usedToken is the token that request
// was sent with ("" for the initial login). If another attempt completed since then, its result
// is reused rather than submitting the same credentials again: a success means
// a fresh token to replay with, and a failure is returned as-is, so one
// Terraform operation cannot hammer the device with bad credentials (and lock
// the account). Cancelled or timed-out attempts are not shared; the next caller
// retries. A later call that observed the failure (seenGen is current) always
// gets a new attempt.
func (c *Client) authenticate(ctx context.Context, seenGen uint64, usedToken string, holdsWrite, force bool) error {
	if !holdsWrite {
		if err := c.lockWrite(ctx); err != nil {
			return err
		}
		defer c.unlockWrite()
	}
	if !force {
		c.mu.Lock()
		if c.rejected != nil {
			err := c.rejected
			c.mu.Unlock()
			return err
		}
		if c.gen != seenGen {
			err, share, cur := c.authErr, c.authShareable, c.token
			c.mu.Unlock()
			// A shared success only helps if it produced a token other than
			// the one the failed request was sent with.
			if (err == nil && cur != usedToken) || (err != nil && share) {
				return err
			}
		} else {
			c.mu.Unlock()
		}
	}
	err := c.login(ctx)
	c.mu.Lock()
	c.gen++
	c.authErr = err
	c.authShareable = err == nil || (!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded))
	if err == nil {
		c.rejected = nil // working credentials: forget any earlier rejection (e.g. after an explicit Login)
	}
	var cr *credentialsRejectedError
	if errors.As(err, &cr) {
		c.rejected = err
	}
	c.mu.Unlock()
	return err
}

// ensureLogin initializes authentication and device metadata discovery lazily.
func (c *Client) ensureLogin(ctx context.Context, holdsWrite bool) error {
	c.mu.Lock()
	needed := (c.canLogin() || c.static) && !c.loggedIn
	gen := c.gen
	c.mu.Unlock()
	if !needed {
		return nil
	}
	if c.static {
		if !holdsWrite {
			if err := c.lockWrite(ctx); err != nil {
				return err
			}
			defer c.unlockWrite()
		}
		c.mu.Lock()
		ready := c.loggedIn
		c.mu.Unlock()
		if ready {
			return nil
		}
		return c.discoverDeviceMetadata(ctx)
	}
	return c.authenticate(ctx, gen, "", holdsWrite, false)
}

// reauth tells send how to recover from a 401.
type reauth struct {
	enabled    bool
	gen        uint64 // authGen observed before the request was sent
	holdsWrite bool   // the caller already holds the write gate
}

// APIError carries the HTTP status and a bounded, scrubbed copy of the body for
// non-2xx responses so callers (and Terraform diagnostics) can surface
// actionable messages without leaking credentials.
type APIError struct {
	Method  string
	Path    string
	Status  int
	Message string
	Body    string
}

func (e *APIError) Error() string {
	message := e.Message
	if message == "" {
		message = strings.TrimSpace(e.Body)
	}
	return fmt.Sprintf("FE API %s %s (HTTP %d): %s", e.Method, e.Path, e.Status, message)
}

// apiError builds the error for a non-2xx response. Both the raw body and the
// device's errorMessage are scrubbed of every token and bounded in size,
// because they end up in Terraform diagnostics and debug logs. For the token
// exchange, they are withheld if they hold the password (see loginText). The
// body is kept without debugLog (see withoutDebugLog).
func (c *Client) apiError(ctx context.Context, method, path string, status int, raw []byte) *APIError {
	login := path == authTokenGeneratePath
	apiError := &APIError{
		Method: method,
		Path:   path,
		Status: status,
		Body:   c.scrub(withoutDebugLog(raw), login),
	}
	// The OpenAPI error format is a list, {"errors": [{"errorMessage": ...}]};
	// a top-level errorMessage is accepted too. Requests the device's API
	// server rejects in its own validation (for example a value out of range)
	// answer with RFC 7807 problem details, {"title": ..., "detail": ...}
	// (Device_check_results.md F-14). debugLog is never shown.
	var response struct {
		ErrorMessage string `json:"errorMessage"`
		Errors       []struct {
			ErrorMessage string `json:"errorMessage"`
		} `json:"errors"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(raw, &response) == nil {
		var messages []string
		for _, element := range response.Errors {
			if strings.TrimSpace(element.ErrorMessage) != "" {
				messages = append(messages, element.ErrorMessage)
			}
		}
		message := response.ErrorMessage
		switch {
		case len(messages) > 0:
			message = strings.Join(messages, "; ")
		case strings.TrimSpace(message) != "":
		case strings.TrimSpace(response.Detail) != "":
			message = response.Detail
		case strings.TrimSpace(response.Title) != "":
			message = response.Title
		}
		// Mask first, trim after: trimming first could strip whitespace that is
		// part of the secret and defeat the exact match.
		if login {
			apiError.Message = strings.TrimSpace(c.loginText(message))
		} else {
			apiError.Message = strings.TrimSpace(c.sanitize(message))
		}
	}
	// A JSON body without a usable message is never shown, not even scrubbed: it
	// may carry debugLog or other internal fields. The check is on the shape, not
	// on parsing, so a body truncated at the size limit is covered too. Other
	// bodies (plain text, an HTML page from a proxy) are still shown, scrubbed.
	if apiError.Message == "" {
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			apiError.Message = "the device sent no error message (run with TF_LOG=DEBUG to see the response)"
		}
	}
	tflog.Debug(ctx, "FE API request failed", map[string]any{
		"method":        method,
		"path":          path,
		"status":        status,
		"response_body": apiError.Body, // already scrubbed; never log the raw body
	})
	return apiError
}

// unparsableJSONBody replaces a JSON error body that cannot be parsed, so a
// debugLog inside it cannot be removed.
const unparsableJSONBody = "(JSON response omitted: it could not be parsed)"

// withoutDebugLog removes every debugLog field from a JSON error body. The
// device puts the decoded login-token payload there (user name, source
// address, expiry, nonce), which must not reach diagnostics or debug logs.
// Bodies that are not JSON are returned unchanged; JSON-shaped bodies that do
// not parse (truncated, or followed by other data) are not kept at all.
func withoutDebugLog(raw []byte) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
		return raw
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber() // keep numbers exactly as the device sent them
	var body any
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF {
		return []byte(unparsableJSONBody)
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(dropDebugLog(body)) != nil {
		return []byte(unparsableJSONBody)
	}
	return bytes.TrimRight(out.Bytes(), "\n")
}

// dropDebugLog removes debugLog keys at any depth.
func dropDebugLog(value any) any {
	switch value := value.(type) {
	case map[string]any:
		for key, element := range value {
			if strings.EqualFold(key, "debugLog") {
				delete(value, key)
				continue
			}
			value[key] = dropDebugLog(element)
		}
	case []any:
		for i, element := range value {
			value[i] = dropDebugLog(element)
		}
	}
	return value
}

// NotFound reports whether an error is a 404 — used by Read to drop resources
// that were deleted out-of-band (removes them from state instead of erroring).
func NotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// Do performs a request. body may be nil. If out is non-nil and the response
// carries a JSON body, it is decoded into out. 204/empty bodies are tolerated
// (Fabric Engine returns 204 on most PUT/PATCH/DELETE).
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	return c.egress(c.do(ctx, method, path, body, out))
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	// Authenticate and note the generation BEFORE queuing for the write lock.
	// Writers queued behind a failed login or refresh then share its outcome
	// instead of each submitting the same credentials again.
	if err := c.ensureLogin(ctx, false); err != nil {
		return err
	}
	gen := c.authGen()

	holdsWrite := method != http.MethodGet
	if holdsWrite {
		if err := c.lockWrite(ctx); err != nil {
			return err
		}
		defer c.unlockWrite()
	}
	return c.send(ctx, method, path, body, out, reauth{enabled: true, gen: gen, holdsWrite: holdsWrite})
}

func (c *Client) refreshable() bool {
	return c.canLogin()
}

// send marshals body, performs the request with retries, and decodes the
// result. When ra.enabled, one 401 triggers a shared token refresh and a single
// replay.
func (c *Client) send(ctx context.Context, method, path string, body, out any, ra reauth) error {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request: %w", err)
		}
		payload = b
	}

	status, raw, used, err := c.roundTrip(ctx, method, path, payload)
	if err != nil && !authStatusWithTruncatedBody(ctx, status, err) {
		return err
	}
	if status == http.StatusUnauthorized && ra.enabled && c.refreshable() {
		if err := c.authenticate(ctx, ra.gen, used, ra.holdsWrite, false); err != nil {
			return err
		}
		if status, raw, _, err = c.roundTrip(ctx, method, path, payload); err != nil && !authStatusWithTruncatedBody(ctx, status, err) {
			return err
		}
	}
	if rawOut, ok := out.(*[]byte); ok {
		*rawOut = raw
		if status < 200 || status >= 300 {
			return c.apiError(ctx, method, path, status, raw)
		}
		return nil
	}
	if status < 200 || status >= 300 {
		return c.apiError(ctx, method, path, status, raw)
	}
	if out != nil && len(bytes.TrimSpace(raw)) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(out); err != nil {
			if path == authTokenGeneratePath {
				// The decoding error quotes part of the body, which may echo
				// the password; a check of the error text would see only a
				// part of it. The answer to the token exchange is never quoted.
				return &sanitizedError{msg: "decode response: " + loginNotJSON, err: err}
			}
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// authStatusWithTruncatedBody reports whether a failed request is a 401 or 403
// whose body could not be read to the end. The device's answer is still
// "unauthorized" or "forbidden", so it must be handled as one (token refresh,
// remembered credential rejection) instead of as an opaque read error.
// Cancellation and timeouts are never reinterpreted: they say nothing about
// the credentials.
func authStatusWithTruncatedBody(ctx context.Context, status int, err error) bool {
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return false
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var netErr net.Error
	return !errors.As(err, &netErr) || !netErr.Timeout()
}

// permanentError marks a local failure that retrying cannot fix (an oversized
// response, a request that cannot be built).
type permanentError struct{ err error }

func (e *permanentError) Error() string { return e.err.Error() }
func (e *permanentError) Unwrap() error { return e.err }

func isPermanent(err error) bool {
	var pe *permanentError
	return errors.As(err, &pe)
}

// roundTrip performs one logical request, retrying transient failures. It also
// returns the token the final attempt was sent with.
func (c *Client) roundTrip(ctx context.Context, method, path string, payload []byte) (int, []byte, string, error) {
	var (
		status int
		raw    []byte
		used   string
		err    error
	)
	for attempt := int64(0); ; attempt++ {
		status, raw, used, err = c.once(ctx, method, path, payload)
		if !c.retryable(ctx, method, path, status, err) || attempt >= c.retries {
			return status, raw, used, err
		}
		select {
		case <-ctx.Done():
			return 0, nil, "", ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 500 * time.Millisecond):
		}
	}
}

// isTransientStatus reports whether a response status is worth retrying.
// 429 and 503 mean the request was not processed. 502 and 504 can arrive after
// the device already acted, so they are not retried for POST, which is not
// idempotent.
func isTransientStatus(method, path string, status int) bool {
	if method == http.MethodPost && path != authTokenGeneratePath {
		// A POST may have been acted on before any proxy or device answered
		// 429/502/503/504, and replaying it can repeat a non-idempotent
		// operation (a create that "already exists" the second time). Only the
		// token exchange, which is safe to repeat, is retried.
		return false
	}
	switch status {
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return true
	case http.StatusBadGateway, http.StatusGatewayTimeout:
		// Reaching here, a POST is the token exchange (see above), which is safe
		// to repeat; for every other method a gateway failure is retried.
		return true
	}
	return false
}

// retryable reports whether the outcome of one attempt is worth another.
// Permanent local failures (an oversized response, an unbuildable request) and
// authentication answers that send will handle itself (a 401/403 whose body
// could not be read to the end) are never retried: replaying the same rejected
// token only adds requests and backoff before the refresh or the error.
func (c *Client) retryable(ctx context.Context, method, path string, status int, err error) bool {
	if err != nil {
		if isPermanent(err) || authStatusWithTruncatedBody(ctx, status, err) {
			return false
		}
		if isTransientStatus(method, path, status) {
			return true
		}
		return method == http.MethodGet && ctx.Err() == nil // transport and read failures
	}
	return isTransientStatus(method, path, status)
}

func (c *Client) once(ctx context.Context, method, path string, payload []byte) (int, []byte, string, error) {
	var rdr io.Reader
	if payload != nil {
		rdr = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.host+path, rdr)
	if err != nil {
		return 0, nil, "", &permanentError{err}
	}
	// The debug parameters are added here, not to path, so errors and logs
	// keep showing the plain endpoint. The token exchange is left alone.
	if c.debugQuery != "" && path != authTokenGeneratePath {
		if req.URL.RawQuery != "" {
			req.URL.RawQuery += "&"
		}
		req.URL.RawQuery += c.debugQuery
	}
	// The token exchange authenticates with the credentials in its body. Never
	// attach a held (possibly expired) token to it: devices may reject the
	// request on the stale token before reading the body. The shared token is
	// left untouched for concurrent reads.
	used := ""
	if path != authTokenGeneratePath {
		used = c.applyAuth(req)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.agent)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	select {
	case c.requestSlots <- struct{}{}:
	case <-ctx.Done():
		return 0, nil, "", ctx.Err()
	}
	defer func() { <-c.requestSlots }()
	login := path == authTokenGeneratePath
	sentBefore := c.passwordSent.Load()
	if login {
		// Mark the password as sent once the request is written, not before:
		// a failure before that (a refused connection, an untrusted
		// certificate) has not given the device the password.
		req = req.WithContext(httptrace.WithClientTrace(req.Context(), &httptrace.ClientTrace{
			WroteRequest: func(httptrace.WroteRequestInfo) { c.passwordSent.Store(true) },
		}))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if login {
			return 0, nil, used, c.loginTransportError(err, "", sentBefore)
		}
		return 0, nil, used, c.transportError(err, sentBefore)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBody+1))
	if err != nil {
		// Keep the status the device sent: a 429/503 whose body was cut short
		// is still a retryable answer, for writes as well as reads.
		if login {
			return resp.StatusCode, nil, used, c.loginTransportError(err, "read response", true)
		}
		return resp.StatusCode, nil, used, fmt.Errorf("read response: %w", err)
	}
	if len(raw) > maxResponseBody {
		// The body is discarded but the status is kept: an oversized 401/403
		// must still refresh the token or be remembered as a rejection.
		return resp.StatusCode, nil, used, &permanentError{fmt.Errorf("response from %s exceeds %d bytes", path, maxResponseBody)}
	}
	return resp.StatusCode, raw, used, nil
}
