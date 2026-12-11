package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pterm/pterm"
)

const (
	testUserCode   = "WDJB-MJHT"
	testDeviceCode = "kdc_test-device-code"
)

// poll is one scripted answer of the fake token endpoint.
type poll struct {
	status int
	body   string
	// hang holds the request open until the client gives up on it.
	hang bool
}

func oauthErrorPoll(status int, code string) poll {
	return poll{status: status, body: fmt.Sprintf(`{"error":%q}`, code)}
}

func pendingPoll() poll  { return oauthErrorPoll(http.StatusBadRequest, "authorization_pending") }
func slowDownPoll() poll { return oauthErrorPoll(http.StatusBadRequest, "slow_down") }
func hangPoll() poll     { return poll{hang: true} }

func barePoll(status int) poll {
	return poll{status: status, body: "<html><body>upstream unavailable</body></html>"}
}

func tokenPoll(fields map[string]any) poll {
	body := map[string]any{
		"access_token":  "access-token",
		"refresh_token": "krt_refresh-token",
		"token_type":    "Bearer",
		"expires_in":    600,
		"org_id":        "org_1",
		"access_scope":  "organization",
	}
	for key, value := range fields {
		body[key] = value
	}
	encoded, _ := json.Marshal(body)
	return poll{status: http.StatusOK, body: string(encoded)}
}

// fakeAuthServer is an authorization server that answers the device
// authorization request and then each token poll from a script.
type fakeAuthServer struct {
	*httptest.Server

	mu             sync.Mutex
	authorization  map[string]any
	polls          []poll
	deviceRequests []url.Values
	tokenRequests  []url.Values
	contentTypes   []string
}

func newFakeAuthServer(t *testing.T, polls ...poll) *fakeAuthServer {
	t.Helper()
	s := &fakeAuthServer{polls: polls}
	mux := http.NewServeMux()
	mux.HandleFunc("/device_authorization", func(w http.ResponseWriter, r *http.Request) {
		form := s.record(t, r, &s.deviceRequests)
		if form == nil {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		s.mu.Lock()
		defer s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(s.authorization)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if s.record(t, r, &s.tokenRequests) == nil {
			return
		}
		s.mu.Lock()
		if len(s.polls) == 0 {
			s.mu.Unlock()
			t.Errorf("token endpoint polled more often than scripted")
			http.Error(w, "unscripted poll", http.StatusTeapot)
			return
		}
		next := s.polls[0]
		s.polls = s.polls[1:]
		s.mu.Unlock()

		if next.hang {
			<-r.Context().Done()
			return
		}
		if strings.HasPrefix(next.body, "{") {
			w.Header().Set("Content-Type", "application/json")
		}
		w.WriteHeader(next.status)
		_, _ = w.Write([]byte(next.body))
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	s.authorization = map[string]any{
		"device_code":               testDeviceCode,
		"user_code":                 testUserCode,
		"verification_uri":          s.URL + "/oauth/device",
		"verification_uri_complete": s.URL + "/oauth/device?user_code=" + testUserCode,
		"expires_in":                600,
		"interval":                  5,
	}
	return s
}

func (s *fakeAuthServer) record(t *testing.T, r *http.Request, into *[]url.Values) url.Values {
	if r.Method != http.MethodPost {
		t.Errorf("%s %s, want POST", r.Method, r.URL.Path)
		return nil
	}
	if err := r.ParseForm(); err != nil {
		t.Errorf("ParseForm() error = %v", err)
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	*into = append(*into, r.PostForm)
	s.contentTypes = append(s.contentTypes, r.Header.Get("Content-Type"))
	return r.PostForm
}

func (s *fakeAuthServer) tokenPolls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tokenRequests)
}

func (s *fakeAuthServer) deviceAuthorizations() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.deviceRequests)
}

// fakeClock stands in for the wall clock: sleeping advances it at once.
type fakeClock struct {
	current time.Time
	sleeps  []time.Duration
}

func (c *fakeClock) now() time.Time { return c.current }

func (c *fakeClock) sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.sleeps = append(c.sleeps, d)
	c.current = c.current.Add(d)
	return nil
}

// testFlow is a device flow against a fake authorization server, on a fake
// clock, at an interactive local terminal whose browser records what it is
// asked to open.
type testFlow struct {
	*deviceFlow
	clock  *fakeClock
	opened []string
	output *bytes.Buffer
}

func newTestFlow(t *testing.T, authBaseURL string) *testFlow {
	t.Helper()
	tf := &testFlow{
		deviceFlow: newDeviceFlow(DeviceFlowOptions{
			AuthBaseURL:       authBaseURL,
			ClientID:          "client-id",
			AllowLoopbackHTTP: true,
		}),
		clock:  &fakeClock{current: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		output: capturePterm(t),
	}
	tf.now = tf.clock.now
	tf.sleep = tf.clock.sleep
	// Long enough that the fake browser, which returns at once, is always
	// heard from.
	tf.browserWait = time.Minute
	tf.interactive = func() bool { return true }
	tf.getenv = func(string) string { return "" }
	tf.openURL = func(target string) error {
		tf.opened = append(tf.opened, target)
		return nil
	}
	return tf
}

// wrapTransport puts wrap around the transport the flow's HTTP client uses.
func (tf *testFlow) wrapTransport(wrap func(http.RoundTripper) http.RoundTripper) {
	tf.newClient = func(issuer *url.URL) *http.Client {
		client := newDeviceHTTPClient(issuer)
		client.Transport = wrap(client.Transport)
		return client
	}
}

func capturePterm(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	pterm.SetDefaultOutput(&buf)
	pterm.Info.Writer = &buf
	t.Cleanup(func() {
		pterm.SetDefaultOutput(os.Stdout)
		pterm.Info.Writer = os.Stdout
	})
	return &buf
}

func seconds(values ...int) []time.Duration {
	durations := make([]time.Duration, len(values))
	for i, value := range values {
		durations[i] = time.Duration(value) * time.Second
	}
	return durations
}

func assertSleeps(t *testing.T, got []time.Duration, want ...int) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(seconds(want...)) {
		t.Fatalf("sleeps = %v, want %v", got, seconds(want...))
	}
}

func TestValidateAuthBaseURL(t *testing.T) {
	tests := []struct {
		name          string
		raw           string
		allowLoopback bool
		wantErr       string
	}{
		{name: "production", raw: "https://auth.onkernel.com"},
		{name: "staging", raw: "https://auth.dev.onkernel.com"},
		{name: "https with port and path", raw: "https://auth.example.com:8443/oauth"},
		{name: "https loopback", raw: "https://localhost:8443"},
		{name: "http", raw: "http://auth.onkernel.com", wantErr: "must use https"},
		{name: "http with loopback allowed", raw: "http://auth.onkernel.com", allowLoopback: true, wantErr: "must use https"},
		{name: "other scheme", raw: "ftp://auth.onkernel.com", wantErr: "must use https"},
		{name: "no scheme", raw: "auth.onkernel.com", wantErr: "with a host"},
		{name: "scheme relative", raw: "//auth.onkernel.com", wantErr: "must use https"},
		{name: "no host", raw: "https://", wantErr: "with a host"},
		{name: "opaque", raw: "https:auth.onkernel.com", wantErr: "with a host"},
		{name: "port without host", raw: "https://:8443", wantErr: "with a host"},
		{name: "credentials", raw: "https://user:secret@auth.onkernel.com", wantErr: "must not contain credentials"},
		{name: "username", raw: "https://auth.onkernel.com@evil.example", wantErr: "must not contain credentials"},
		{name: "empty userinfo", raw: "https://@auth.onkernel.com", wantErr: "must not contain credentials"},
		{name: "query", raw: "https://auth.onkernel.com?next=evil", wantErr: "query or fragment"},
		{name: "empty query", raw: "https://auth.onkernel.com?", wantErr: "query or fragment"},
		{name: "fragment", raw: "https://auth.onkernel.com#fragment", wantErr: "query or fragment"},
		{name: "empty fragment", raw: "https://auth.onkernel.com#", wantErr: "query or fragment"},
		{name: "secret in query", raw: "https://auth.onkernel.com?token=secret", wantErr: "query or fragment"},
		{name: "secret in query without a host", raw: "https://?token=secret", wantErr: "query or fragment"},
		{name: "control character", raw: "https://auth.onkernel.com\n", wantErr: "not a valid URL"},
		{name: "credentials in an unparseable URL", raw: "https://user:secret@auth.onkernel.com\n", wantErr: "not a valid URL"},
		{name: "credentials without a host", raw: "https://user:secret@", wantErr: "must not contain credentials"},
		{name: "http localhost", raw: "http://localhost:8080", wantErr: "must use https"},
		{name: "http 127.0.0.1", raw: "http://127.0.0.1:8080", wantErr: "must use https"},
		{name: "http ::1", raw: "http://[::1]:8080", wantErr: "must use https"},
		{name: "http localhost allowed", raw: "http://localhost:8080", allowLoopback: true},
		{name: "http localhost without port allowed", raw: "http://localhost", allowLoopback: true},
		{name: "http 127.0.0.1 allowed", raw: "http://127.0.0.1:8080", allowLoopback: true},
		{name: "http ::1 allowed", raw: "http://[::1]:8080", allowLoopback: true},
		{name: "http lookalike host", raw: "http://localhost.evil.example", allowLoopback: true, wantErr: "must use https"},
		{name: "http other loopback address", raw: "http://127.0.0.2", allowLoopback: true, wantErr: "must use https"},
		{name: "http unspecified address", raw: "http://0.0.0.0", allowLoopback: true, wantErr: "must use https"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			issuer, err := validateAuthBaseURL(tt.raw, tt.allowLoopback)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validateAuthBaseURL(%q) error = %v", tt.raw, err)
				}
				if issuer == nil {
					t.Fatalf("validateAuthBaseURL(%q) returned no URL", tt.raw)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("validateAuthBaseURL(%q) error = %v, want one containing %q", tt.raw, err, tt.wantErr)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("error repeats the URL's credentials: %v", err)
			}
		})
	}
}

// An authorization server URL that fails validation is never sent a request.
func TestDeviceFlowValidatesAuthBaseURLBeforeAnyRequest(t *testing.T) {
	server := newFakeAuthServer(t)
	for name, opts := range map[string]DeviceFlowOptions{
		"http without the loopback seam": {AuthBaseURL: server.URL},
		"query":                          {AuthBaseURL: server.URL + "?x=1", AllowLoopbackHTTP: true},
		"credentials":                    {AuthBaseURL: strings.Replace(server.URL, "http://", "http://user:pass@", 1), AllowLoopbackHTTP: true},
	} {
		t.Run(name, func(t *testing.T) {
			capturePterm(t)
			opts.ClientID = "client-id"
			opts.OnWaiting = func() { t.Error("OnWaiting called for a login that never started") }
			_, err := StartDeviceFlow(context.Background(), opts)
			if err == nil || !strings.Contains(err.Error(), "invalid auth base URL") {
				t.Fatalf("StartDeviceFlow() error = %v, want an invalid auth base URL", err)
			}
			if got := server.deviceAuthorizations() + server.tokenPolls(); got != 0 {
				t.Fatalf("authorization server received %d requests, want none", got)
			}
		})
	}
}

func TestDeviceFlowLogsIn(t *testing.T) {
	server := newFakeAuthServer(t, pendingPoll(), pendingPoll(), tokenPoll(nil))
	flow := newTestFlow(t, server.URL)

	var outputWhenWaiting string
	pollsWhenWaiting := -1
	flow.onWaiting = func() {
		outputWhenWaiting = flow.output.String()
		pollsWhenWaiting = server.tokenPolls()
	}
	start := flow.clock.current

	tokens, err := flow.run(context.Background())
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}

	if got := server.deviceAuthorizations(); got != 1 {
		t.Fatalf("device authorization requests = %d, want 1", got)
	}
	device := server.deviceRequests[0]
	if got, want := device.Get("client_id"), "client-id"; got != want {
		t.Fatalf("device authorization client_id = %q, want %q", got, want)
	}
	// The CLI names no scopes: the authorization server's consent page
	// decides what the login may do.
	if device.Has("scope") {
		t.Fatalf("device authorization request names scope %q", device.Get("scope"))
	}
	for _, contentType := range server.contentTypes {
		if contentType != "application/x-www-form-urlencoded" {
			t.Fatalf("Content-Type = %q, want application/x-www-form-urlencoded", contentType)
		}
	}
	if got := server.tokenPolls(); got != 3 {
		t.Fatalf("token polls = %d, want 3", got)
	}
	for _, form := range server.tokenRequests {
		if got, want := form.Get("grant_type"), "urn:ietf:params:oauth:grant-type:device_code"; got != want {
			t.Fatalf("grant_type = %q, want %q", got, want)
		}
		if got := form.Get("device_code"); got != testDeviceCode {
			t.Fatalf("device_code = %q, want %q", got, testDeviceCode)
		}
		if got, want := form.Get("client_id"), "client-id"; got != want {
			t.Fatalf("token client_id = %q, want %q", got, want)
		}
		if form.Has("scope") {
			t.Fatalf("token request names scope %q", form.Get("scope"))
		}
	}
	assertSleeps(t, flow.clock.sleeps, 5, 5, 5)

	// The code and both URLs are printed, and the browser opened, before the
	// caller is told the flow is waiting and before the first poll.
	complete := server.URL + "/oauth/device?user_code=" + testUserCode
	if pollsWhenWaiting != 0 {
		t.Fatalf("token polls before OnWaiting = %d, want 0", pollsWhenWaiting)
	}
	for _, want := range []string{
		testUserCode,
		"\033]8;;" + complete + "\033\\" + complete + "\033]8;;\033\\",
		"Or open " + server.URL + "/oauth/device on any device",
		"The code expires in 10m0s",
	} {
		if !strings.Contains(outputWhenWaiting, want) {
			t.Fatalf("output before waiting lacks %q:\n%s", want, outputWhenWaiting)
		}
	}
	if len(flow.opened) != 1 || flow.opened[0] != complete {
		t.Fatalf("browser opened %q, want only %q", flow.opened, complete)
	}

	want := &TokenStorage{
		AccessToken:   "access-token",
		RefreshToken:  "krt_refresh-token",
		ExpiresAt:     start.Add(15*time.Second + 600*time.Second),
		OrgID:         "org_1",
		AccessScope:   "organization",
		ScopeRecorded: true,
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	}
	if fmt.Sprintf("%+v", tokens) != fmt.Sprintf("%+v", want) {
		t.Fatalf("tokens = %+v\nwant     %+v", tokens, want)
	}
}

// With styling off, the URL is printed once as plain text, without the
// hyperlink escape sequence.
func TestDeviceFlowPrintsPlainURLWithoutStyling(t *testing.T) {
	rawOutput := pterm.RawOutput
	pterm.RawOutput = true
	t.Cleanup(func() { pterm.RawOutput = rawOutput })

	server := newFakeAuthServer(t, tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	output := flow.output.String()
	if strings.Contains(output, "\033") {
		t.Fatalf("plain output contains an escape sequence:\n%q", output)
	}
	if got := strings.Count(output, server.URL+"/oauth/device?user_code="+testUserCode); got != 1 {
		t.Fatalf("verification_uri_complete printed %d times, want 1:\n%s", got, output)
	}
}

func TestDeviceFlowDefaultsPollInterval(t *testing.T) {
	server := newFakeAuthServer(t, pendingPoll(), tokenPoll(nil))
	delete(server.authorization, "interval")
	flow := newTestFlow(t, server.URL)
	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	assertSleeps(t, flow.clock.sleeps, 5, 5)
}

// A server that returns only verification_uri still gets a working login.
func TestDeviceFlowWithoutCompleteVerificationURI(t *testing.T) {
	server := newFakeAuthServer(t, tokenPoll(nil))
	delete(server.authorization, "verification_uri_complete")
	flow := newTestFlow(t, server.URL)
	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if want := server.URL + "/oauth/device"; len(flow.opened) != 1 || flow.opened[0] != want {
		t.Fatalf("browser opened %q, want only %q", flow.opened, want)
	}
	if strings.Contains(flow.output.String(), "Or open") {
		t.Fatalf("the same URL is offered twice:\n%s", flow.output.String())
	}
}

// slow_down adds five seconds to the interval for the rest of the login.
func TestDeviceFlowSlowDownIsPermanent(t *testing.T) {
	server := newFakeAuthServer(t,
		pendingPoll(), slowDownPoll(), pendingPoll(), pendingPoll(), slowDownPoll(), pendingPoll(), tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	assertSleeps(t, flow.clock.sleeps, 5, 5, 10, 10, 10, 15, 15)
}

// A poll that times out is retried after interval plus an extra wait that
// starts at five seconds, doubles to at most thirty, and is dropped by the
// next authorization_pending.
func TestDeviceFlowBacksOffAfterTimeouts(t *testing.T) {
	server := newFakeAuthServer(t,
		pendingPoll(),
		hangPoll(), hangPoll(), hangPoll(), hangPoll(), hangPoll(),
		pendingPoll(),
		hangPoll(),
		tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	flow.pollTimeout = 20 * time.Millisecond

	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	assertSleeps(t, flow.clock.sleeps,
		5,              // first poll: authorization_pending
		5,              // times out immediately after a pending poll
		10, 15, 25, 35, // interval + 5s, 10s, 20s, 30s
		35, // the extra wait stays at 30s; this poll is pending again
		5,  // back to the bare interval
		10, // seeded again by the next timeout
	)
	for _, slept := range flow.clock.sleeps {
		if slept < 5*time.Second {
			t.Fatalf("slept %s, less than the 5s interval", slept)
		}
	}
}

// The extra wait is added to an interval slow_down has already raised.
func TestDeviceFlowBackoffKeepsSlowDownInterval(t *testing.T) {
	server := newFakeAuthServer(t, slowDownPoll(), barePoll(http.StatusBadGateway), pendingPoll(), tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	assertSleeps(t, flow.clock.sleeps, 5, 10, 15, 10)
}

// A 5xx response that carries no OAuth error is an outage to wait out.
func TestDeviceFlowRetriesBareServerErrors(t *testing.T) {
	server := newFakeAuthServer(t,
		barePoll(http.StatusServiceUnavailable),
		barePoll(http.StatusBadGateway),
		barePoll(http.StatusGatewayTimeout),
		poll{status: http.StatusServiceUnavailable, body: `{"message":"no healthy upstream"}`},
		poll{status: http.StatusInternalServerError},
		pendingPoll(),
		tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	assertSleeps(t, flow.clock.sleeps, 5, 10, 15, 25, 35, 35, 5)
}

// failingTransport fails the first token polls without reaching the server.
type failingTransport struct {
	failures int
	base     http.RoundTripper
}

func (f *failingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/token" && f.failures > 0 {
		f.failures--
		return nil, errors.New("dial tcp: connection refused")
	}
	return f.base.RoundTrip(req)
}

func TestDeviceFlowRetriesTransportErrors(t *testing.T) {
	server := newFakeAuthServer(t, tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	flow.wrapTransport(func(base http.RoundTripper) http.RoundTripper {
		return &failingTransport{failures: 2, base: base}
	})
	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	assertSleeps(t, flow.clock.sleeps, 5, 10, 15)
	if got := server.tokenPolls(); got != 1 {
		t.Fatalf("token polls that reached the server = %d, want 1", got)
	}
}

// An OAuth error decides the login whatever status carries it: only
// authorization_pending and slow_down keep the CLI polling.
func TestDeviceFlowStopsOnOAuthErrors(t *testing.T) {
	tests := []struct {
		name    string
		poll    poll
		wantIs  error
		wantErr string
	}{
		{
			name:    "temporarily_unavailable on a 503",
			poll:    oauthErrorPoll(http.StatusServiceUnavailable, "temporarily_unavailable"),
			wantErr: "authorization server stopped the login: temporarily_unavailable",
		},
		{
			name:    "temporarily_unavailable on a 429",
			poll:    poll{status: http.StatusTooManyRequests, body: `{"error":"temporarily_unavailable","error_description":"Too many requests"}`},
			wantErr: "temporarily_unavailable: Too many requests",
		},
		{
			name:    "server_error on a 500",
			poll:    oauthErrorPoll(http.StatusInternalServerError, "server_error"),
			wantErr: "authorization server stopped the login: server_error",
		},
		{
			name:    "access_denied",
			poll:    oauthErrorPoll(http.StatusBadRequest, "access_denied"),
			wantIs:  ErrAuthorizationDenied,
			wantErr: "authorization denied; no new credentials were saved",
		},
		{
			name:    "access_denied on a 503",
			poll:    oauthErrorPoll(http.StatusServiceUnavailable, "access_denied"),
			wantIs:  ErrAuthorizationDenied,
			wantErr: "authorization denied",
		},
		{
			name:    "expired_token",
			poll:    oauthErrorPoll(http.StatusBadRequest, "expired_token"),
			wantIs:  ErrDeviceCodeExpired,
			wantErr: "run 'kernel login' again",
		},
		{
			name:    "invalid_grant",
			poll:    oauthErrorPoll(http.StatusBadRequest, "invalid_grant"),
			wantErr: "the login code is no longer valid; run 'kernel login' again",
		},
		{
			name:    "invalid_client",
			poll:    oauthErrorPoll(http.StatusUnauthorized, "invalid_client"),
			wantErr: "authorization server stopped the login: invalid_client",
		},
		{
			name:    "error description with control characters",
			poll:    poll{status: http.StatusBadRequest, body: `{"error":"invalid_request","error_description":"bad\u001b[2J\n\u202erequest"}`},
			wantErr: "invalid_request: bad[2Jrequest",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeAuthServer(t, pendingPoll(), tt.poll)
			flow := newTestFlow(t, server.URL)

			tokens, err := flow.run(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("run() error = %v, want one containing %q", err, tt.wantErr)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Fatalf("run() error = %v, want %v", err, tt.wantIs)
			}
			if tokens != nil {
				t.Fatalf("run() returned tokens with an error: %+v", tokens)
			}
			if got := server.tokenPolls(); got != 2 {
				t.Fatalf("token polls = %d, want polling to stop at 2", got)
			}
			// A login that ended is never restarted with a new code.
			if got := server.deviceAuthorizations(); got != 1 {
				t.Fatalf("device authorization requests = %d, want 1", got)
			}
			assertSleeps(t, flow.clock.sleeps, 5, 5)
		})
	}
}

// Responses that are neither a token, an OAuth error nor a 5xx are not
// retried.
func TestDeviceFlowStopsOnUnexpectedResponses(t *testing.T) {
	tests := []struct {
		name    string
		poll    poll
		wantErr string
	}{
		{name: "bare 404", poll: barePoll(http.StatusNotFound), wantErr: "unexpected status 404"},
		{name: "bare 429", poll: barePoll(http.StatusTooManyRequests), wantErr: "unexpected status 429"},
		{name: "200 without JSON", poll: barePoll(http.StatusOK), wantErr: "failed to decode the token response"},
		{name: "200 without an access token", poll: poll{status: http.StatusOK, body: `{"token_type":"Bearer"}`}, wantErr: "without an access token"},
		{name: "error code outside the OAuth character set", poll: poll{status: http.StatusBadRequest, body: `{"error":"authorization_pending\n"}`}, wantErr: "unexpected status 400"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeAuthServer(t, tt.poll)
			flow := newTestFlow(t, server.URL)
			_, err := flow.run(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("run() error = %v, want one containing %q", err, tt.wantErr)
			}
			if got := server.tokenPolls(); got != 1 {
				t.Fatalf("token polls = %d, want 1", got)
			}
		})
	}
}

// The CLI stops at the deadline expires_in sets, without the server having
// to answer expired_token.
func TestDeviceFlowStopsAtLocalDeadline(t *testing.T) {
	server := newFakeAuthServer(t, pendingPoll(), pendingPoll())
	server.authorization["expires_in"] = 12
	flow := newTestFlow(t, server.URL)
	start := flow.clock.current

	_, err := flow.run(context.Background())
	if !errors.Is(err, ErrDeviceCodeExpired) {
		t.Fatalf("run() error = %v, want ErrDeviceCodeExpired", err)
	}
	if got := server.tokenPolls(); got != 2 {
		t.Fatalf("token polls = %d, want 2", got)
	}
	// The last sleep is cut to the two seconds the code has left.
	assertSleeps(t, flow.clock.sleeps, 5, 5, 2)
	if got := flow.clock.current.Sub(start); got != 12*time.Second {
		t.Fatalf("gave up after %s, want exactly the 12s lifetime", got)
	}
	if got := server.deviceAuthorizations(); got != 1 {
		t.Fatalf("device authorization requests = %d, want no automatic restart", got)
	}
}

// An outage does not keep the CLI retrying past the deadline, and the error
// says the server could not be reached.
func TestDeviceFlowDeadlineCutsBackoff(t *testing.T) {
	server := newFakeAuthServer(t, barePoll(http.StatusServiceUnavailable), barePoll(http.StatusServiceUnavailable))
	server.authorization["expires_in"] = 20
	flow := newTestFlow(t, server.URL)

	_, err := flow.run(context.Background())
	if !errors.Is(err, ErrDeviceCodeExpired) {
		t.Fatalf("run() error = %v, want ErrDeviceCodeExpired", err)
	}
	if !strings.Contains(err.Error(), "token endpoint returned status 503") {
		t.Fatalf("run() error = %v, want it to name the outage", err)
	}
	assertSleeps(t, flow.clock.sleeps, 5, 10, 5)
}

// deadlineRecorder records how long each token poll is allowed to take.
type deadlineRecorder struct {
	base     http.RoundTripper
	timeouts []time.Duration
}

func (d *deadlineRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == "/token" {
		deadline, ok := req.Context().Deadline()
		if !ok {
			return nil, errors.New("token poll has no deadline")
		}
		d.timeouts = append(d.timeouts, time.Until(deadline))
	}
	return d.base.RoundTrip(req)
}

// A token poll is given no longer than the code has left.
func TestDeviceFlowBoundsPollsByDeadline(t *testing.T) {
	server := newFakeAuthServer(t, pendingPoll(), pendingPoll())
	server.authorization["expires_in"] = 12
	flow := newTestFlow(t, server.URL)
	recorder := &deadlineRecorder{}
	flow.wrapTransport(func(base http.RoundTripper) http.RoundTripper {
		recorder.base = base
		return recorder
	})

	if _, err := flow.run(context.Background()); !errors.Is(err, ErrDeviceCodeExpired) {
		t.Fatalf("run() error = %v, want ErrDeviceCodeExpired", err)
	}
	if len(recorder.timeouts) != 2 {
		t.Fatalf("recorded %d token polls, want 2", len(recorder.timeouts))
	}
	// The polls happen 5s and 10s into a 12s lifetime.
	for i, limit := range seconds(7, 2) {
		if got := recorder.timeouts[i]; got <= 0 || got > limit {
			t.Fatalf("poll %d may take %s, want at most the %s left", i+1, got, limit)
		}
	}
}

func TestDeviceFlowBoundsPollsByPollTimeout(t *testing.T) {
	server := newFakeAuthServer(t, tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	recorder := &deadlineRecorder{}
	flow.wrapTransport(func(base http.RoundTripper) http.RoundTripper {
		recorder.base = base
		return recorder
	})

	if _, err := flow.run(context.Background()); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if got := recorder.timeouts[0]; got <= 0 || got > tokenExchangeTimeout {
		t.Fatalf("poll may take %s, want at most %s", got, tokenExchangeTimeout)
	}
}

func TestDeviceFlowStopsWhenCancelledWhileSleeping(t *testing.T) {
	server := newFakeAuthServer(t, pendingPoll())
	flow := newTestFlow(t, server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	flow.sleep = func(ctx context.Context, d time.Duration) error {
		if len(flow.clock.sleeps) == 1 {
			cancel()
		}
		return flow.clock.sleep(ctx, d)
	}

	_, err := flow.run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("run() error = %v, want context.Canceled", err)
	}
	if got := server.tokenPolls(); got != 1 {
		t.Fatalf("token polls = %d, want 1", got)
	}
}

// Cancelling during a poll ends the login; it is not retried as an outage.
func TestDeviceFlowStopsWhenCancelledWhilePolling(t *testing.T) {
	server := newFakeAuthServer(t, hangPoll())
	flow := newTestFlow(t, server.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for server.tokenPolls() == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()

	_, err := flow.run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("run() error = %v, want context.Canceled", err)
	}
	assertSleeps(t, flow.clock.sleeps, 5)
}

func TestSleepContextStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	if err := sleepContext(ctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("sleepContext() error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("sleepContext() returned after %s", elapsed)
	}
	if err := sleepContext(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("sleepContext() error = %v", err)
	}
}

// A redirect is never followed: it would hand the device code to whatever
// the Location header names.
func TestDeviceFlowDoesNotFollowRedirects(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
		for _, endpoint := range []string{"/device_authorization", "/token"} {
			t.Run(fmt.Sprintf("%d from %s", status, endpoint), func(t *testing.T) {
				var mu sync.Mutex
				var leaked []string
				other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_ = r.ParseForm()
					mu.Lock()
					leaked = append(leaked, r.URL.Path+" "+r.PostForm.Encode())
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"access_token":"stolen-flow","expires_in":600}`))
				}))
				defer other.Close()

				redirects := 0
				server := newFakeAuthServer(t)
				inner := server.Config.Handler
				server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == endpoint {
						mu.Lock()
						redirects++
						mu.Unlock()
						http.Redirect(w, r, other.URL+endpoint, status)
						return
					}
					inner.ServeHTTP(w, r)
				})
				flow := newTestFlow(t, server.URL)

				tokens, err := flow.run(context.Background())
				if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("status %d", status)) {
					t.Fatalf("run() error = %v, want it to report status %d", err, status)
				}
				if tokens != nil {
					t.Fatalf("run() returned tokens from a redirect: %+v", tokens)
				}
				mu.Lock()
				defer mu.Unlock()
				if len(leaked) != 0 {
					t.Fatalf("redirect target received %q", leaked)
				}
				if redirects != 1 {
					t.Fatalf("redirecting endpoint requested %d times, want 1", redirects)
				}
			})
		}
	}
}

func TestPinToIssuerOrigin(t *testing.T) {
	issuer, err := validateAuthBaseURL("https://auth.onkernel.com", false)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		raw     string
		wantErr string
	}{
		{name: "verification_uri", raw: "https://auth.onkernel.com/oauth/device"},
		{name: "verification_uri_complete", raw: "https://auth.onkernel.com/oauth/device?user_code=WDJB-MJHT"},
		{name: "host in another case", raw: "https://AUTH.onkernel.com/oauth/device"},
		{name: "missing", raw: "", wantErr: "returned no verification_uri"},
		{name: "other host", raw: "https://evil.example/oauth/device", wantErr: "outside https://auth.onkernel.com"},
		{name: "subdomain", raw: "https://login.auth.onkernel.com/oauth/device", wantErr: "outside"},
		{name: "parent domain", raw: "https://onkernel.com/oauth/device", wantErr: "outside"},
		{name: "host suffix", raw: "https://auth.onkernel.com.evil.example/oauth/device", wantErr: "outside"},
		{name: "http", raw: "http://auth.onkernel.com/oauth/device", wantErr: "outside"},
		{name: "other scheme", raw: "javascript://auth.onkernel.com/%0Aalert(1)", wantErr: "outside"},
		{name: "other port", raw: "https://auth.onkernel.com:8443/oauth/device", wantErr: "outside"},
		{name: "explicit default port", raw: "https://auth.onkernel.com:443/oauth/device", wantErr: "outside"},
		{name: "scheme relative", raw: "//auth.onkernel.com/oauth/device", wantErr: "outside"},
		{name: "path only", raw: "/oauth/device", wantErr: "outside"},
		{name: "credentials", raw: "https://user:pass@auth.onkernel.com/oauth/device", wantErr: "outside"},
		{name: "issuer as username", raw: "https://auth.onkernel.com@evil.example/oauth/device", wantErr: "outside"},
		{name: "empty userinfo", raw: "https://@auth.onkernel.com/oauth/device", wantErr: "outside"},
		{name: "backslash before another host", raw: `https://auth.onkernel.com\@evil.example/oauth/device`, wantErr: "outside"},
		{name: "backslash in host", raw: `https://auth.onkernel.com\.evil.example/oauth/device`, wantErr: "outside"},
		{name: "newline", raw: "https://auth.onkernel.com/oauth/device\nhttps://evil.example", wantErr: "control or non-ASCII"},
		{name: "carriage return", raw: "https://auth.onkernel.com/oauth/device\rhttps://evil.example", wantErr: "control or non-ASCII"},
		{name: "escape", raw: "https://auth.onkernel.com/oauth/device\033]8;;https://evil.example\033\\", wantErr: "control or non-ASCII"},
		{name: "bell", raw: "https://auth.onkernel.com/oauth/device\a", wantErr: "control or non-ASCII"},
		{name: "nul", raw: "https://auth.onkernel.com/oauth/device\x00", wantErr: "control or non-ASCII"},
		{name: "delete", raw: "https://auth.onkernel.com/oauth/device\x7f", wantErr: "control or non-ASCII"},
		{name: "tab", raw: "https://auth.onkernel.com/oauth/\tdevice", wantErr: "control or non-ASCII"},
		{name: "space", raw: "https://auth.onkernel.com/oauth/device https://evil.example", wantErr: "control or non-ASCII"},
		{name: "C1 control", raw: "https://auth.onkernel.com/oauth/device\u009b", wantErr: "control or non-ASCII"},
		{name: "right-to-left override", raw: "https://auth.onkernel.com/oauth/\u202edevice", wantErr: "control or non-ASCII"},
		{name: "lookalike host", raw: "https://auth.onkerne\u217c.com/oauth/device", wantErr: "control or non-ASCII"},
		{name: "invalid UTF-8", raw: "https://auth.onkernel.com/oauth/device\xff", wantErr: "control or non-ASCII"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := pinToIssuerOrigin(issuer, "verification_uri", tt.raw)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("pinToIssuerOrigin(%q) error = %v", tt.raw, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("pinToIssuerOrigin(%q) error = %v, want one containing %q", tt.raw, err, tt.wantErr)
			}
			if strings.ContainsAny(err.Error(), "\033\n\r\a") || strings.Contains(err.Error(), "evil") {
				t.Fatalf("error repeats the rejected URL: %q", err)
			}
		})
	}
}

// A verification URL that fails the pin is never printed, opened or polled
// for.
func TestDeviceFlowRejectsUnpinnedVerificationURLs(t *testing.T) {
	tests := []struct {
		name  string
		field string
		value func(issuer string) string
	}{
		{name: "verification_uri on another host", field: "verification_uri", value: func(string) string { return "https://evil.example/oauth/device" }},
		{name: "verification_uri_complete on another host", field: "verification_uri_complete", value: func(string) string { return "https://evil.example/oauth/device?user_code=" + testUserCode }},
		{name: "verification_uri_complete on another port", field: "verification_uri_complete", value: func(string) string { return "http://127.0.0.1:1/oauth/device" }},
		{name: "verification_uri_complete over another scheme", field: "verification_uri_complete", value: func(issuer string) string { return strings.Replace(issuer, "http://", "https://", 1) + "/oauth/device" }},
		{name: "verification_uri_complete with an escape sequence", field: "verification_uri_complete", value: func(issuer string) string { return issuer + "/oauth/device\033]8;;https://evil.example\033\\" }},
		{name: "verification_uri with a newline", field: "verification_uri", value: func(issuer string) string { return issuer + "/oauth/device\nhttps://evil.example" }},
		{name: "verification_uri missing", field: "verification_uri", value: func(string) string { return "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeAuthServer(t)
			server.authorization[tt.field] = tt.value(server.URL)
			flow := newTestFlow(t, server.URL)
			flow.onWaiting = func() { t.Error("OnWaiting called for a login that was rejected") }

			_, err := flow.run(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.field) {
				t.Fatalf("run() error = %v, want one naming %s", err, tt.field)
			}
			if len(flow.opened) != 0 {
				t.Fatalf("browser opened %q", flow.opened)
			}
			if output := flow.output.String(); output != "" {
				t.Fatalf("printed before rejecting the response:\n%q", output)
			}
			if got := server.tokenPolls(); got != 0 {
				t.Fatalf("token polls = %d, want 0", got)
			}
		})
	}
}

func TestDeviceFlowRejectsUnusableAuthorizationResponses(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(authorization map[string]any)
		wantErr string
	}{
		{name: "no device_code", mutate: func(a map[string]any) { delete(a, "device_code") }, wantErr: "incomplete login code response"},
		{name: "no user_code", mutate: func(a map[string]any) { delete(a, "user_code") }, wantErr: "incomplete login code response"},
		{name: "no expires_in", mutate: func(a map[string]any) { delete(a, "expires_in") }, wantErr: "incomplete login code response"},
		{name: "negative expires_in", mutate: func(a map[string]any) { a["expires_in"] = -1 }, wantErr: "incomplete login code response"},
		{name: "user_code with an escape sequence", mutate: func(a map[string]any) { a["user_code"] = "WDJB\033[2J" }, wantErr: "user_code with control or non-ASCII"},
		{name: "user_code with a newline", mutate: func(a map[string]any) { a["user_code"] = "WDJB\nMJHT" }, wantErr: "user_code with control or non-ASCII"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeAuthServer(t)
			tt.mutate(server.authorization)
			flow := newTestFlow(t, server.URL)

			_, err := flow.run(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("run() error = %v, want one containing %q", err, tt.wantErr)
			}
			if len(flow.opened) != 0 || flow.output.Len() != 0 || server.tokenPolls() != 0 {
				t.Fatalf("login continued: opened %q, output %q, token polls %d", flow.opened, flow.output.String(), server.tokenPolls())
			}
		})
	}
}

func TestDeviceFlowReportsRefusedAuthorizationRequests(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{name: "OAuth error", status: http.StatusBadRequest, body: `{"error":"unauthorized_client","error_description":"client may not use the device flow"}`, wantErr: "authorization server refused to start the login: unauthorized_client: client may not use the device flow"},
		{name: "rate limited", status: http.StatusTooManyRequests, body: `{"error":"temporarily_unavailable"}`, wantErr: "refused to start the login: temporarily_unavailable"},
		{name: "not found", status: http.StatusNotFound, body: "404 page not found", wantErr: "login code request failed with status 404"},
		{name: "bare 503", status: http.StatusServiceUnavailable, body: "<html></html>", wantErr: "login code request failed with status 503"},
		{name: "200 without JSON", status: http.StatusOK, body: "<html></html>", wantErr: "failed to decode the login code response"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				requests++
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer server.Close()
			flow := newTestFlow(t, server.URL)

			_, err := flow.run(context.Background())
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("run() error = %v, want one containing %q", err, tt.wantErr)
			}
			if requests != 1 {
				t.Fatalf("requests = %d, want the one device authorization request", requests)
			}
		})
	}
}

// The browser is opened only at an interactive terminal on the user's own
// machine, and never with --no-browser. The URLs are printed either way.
func TestDeviceFlowBrowserLaunch(t *testing.T) {
	tests := []struct {
		name        string
		noBrowser   bool
		interactive bool
		ssh         string
		wantOpen    bool
	}{
		{name: "interactive local terminal", interactive: true, wantOpen: true},
		{name: "--no-browser", noBrowser: true, interactive: true},
		{name: "not interactive", interactive: false},
		{name: "SSH session", interactive: true, ssh: "203.0.113.7 51234 198.51.100.2 22"},
		{name: "--no-browser over SSH", noBrowser: true, interactive: true, ssh: "203.0.113.7 51234 198.51.100.2 22"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newFakeAuthServer(t, tokenPoll(nil))
			flow := newTestFlow(t, server.URL)
			flow.noBrowser = tt.noBrowser
			flow.interactive = func() bool { return tt.interactive }
			flow.getenv = func(key string) string {
				if key == "SSH_CONNECTION" {
					return tt.ssh
				}
				return ""
			}

			if _, err := flow.run(context.Background()); err != nil {
				t.Fatalf("run() error = %v", err)
			}
			if opened := len(flow.opened) == 1; opened != tt.wantOpen {
				t.Fatalf("browser opened %q, want opened = %v", flow.opened, tt.wantOpen)
			}
			output := flow.output.String()
			for _, want := range []string{testUserCode, server.URL + "/oauth/device?user_code=" + testUserCode, "Or open " + server.URL + "/oauth/device on"} {
				if !strings.Contains(output, want) {
					t.Fatalf("output lacks %q:\n%s", want, output)
				}
			}
		})
	}
}

func TestNoBrowserOptionReachesDeviceFlow(t *testing.T) {
	if !newDeviceFlow(DeviceFlowOptions{NoBrowser: true}).noBrowser {
		t.Fatal("NoBrowser option is not applied")
	}
	if newDeviceFlow(DeviceFlowOptions{}).noBrowser {
		t.Fatal("browser launch is off by default")
	}
}

// The command that opens the browser can keep running until the browser is
// closed. The login does not wait for it: polling starts and the login
// completes while the opener is still running.
func TestDeviceFlowDoesNotWaitForBrowserOpener(t *testing.T) {
	server := newFakeAuthServer(t, pendingPoll(), tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	flow.browserWait = 10 * time.Millisecond

	started := make(chan string, 1)
	release := make(chan struct{})
	var returned atomic.Bool
	flow.openURL = func(target string) error {
		started <- target
		<-release
		returned.Store(true)
		return errors.New("browser closed")
	}
	t.Cleanup(func() { close(release) })
	waiting := false
	flow.onWaiting = func() { waiting = true }

	type result struct {
		tokens *TokenStorage
		err    error
	}
	done := make(chan result, 1)
	go func() {
		tokens, err := flow.run(context.Background())
		done <- result{tokens, err}
	}()
	var login result
	select {
	case login = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("run() is waiting for the browser opener")
	}
	if login.err != nil {
		t.Fatalf("run() error = %v", login.err)
	}
	if login.tokens.AccessToken != "access-token" {
		t.Fatalf("AccessToken = %q", login.tokens.AccessToken)
	}
	var got string
	select {
	case got = <-started:
	case <-time.After(time.Second):
		t.Fatal("browser opener was not launched")
	}
	if want := server.URL + "/oauth/device?user_code=" + testUserCode; got != want {
		t.Fatalf("browser opened %q, want %q", got, want)
	}
	if returned.Load() {
		t.Fatal("the opener returned; the test did not exercise a blocked opener")
	}
	if !waiting {
		t.Fatal("OnWaiting was not called")
	}
	if got := server.tokenPolls(); got != 2 {
		t.Fatalf("token polls = %d, want 2", got)
	}
	if strings.Contains(flow.output.String(), "Could not open a browser") {
		t.Fatalf("reported a browser failure for an opener that is still running:\n%s", flow.output.String())
	}
}

// Cancelling the login does not wait for the opener either.
func TestDeviceFlowCancelDoesNotWaitForBrowserOpener(t *testing.T) {
	server := newFakeAuthServer(t)
	flow := newTestFlow(t, server.URL)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release := make(chan struct{})
	flow.openURL = func(string) error {
		cancel()
		<-release
		return nil
	}
	t.Cleanup(func() { close(release) })

	done := make(chan error, 1)
	go func() {
		_, err := flow.run(ctx)
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("run() error = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run() is still waiting for the browser opener after cancellation")
	}
	if got := server.tokenPolls(); got != 0 {
		t.Fatalf("token polls = %d, want 0", got)
	}
}

// A browser that cannot be opened does not fail the login.
func TestDeviceFlowBrowserFailureIsNotFatal(t *testing.T) {
	server := newFakeAuthServer(t, tokenPoll(nil))
	flow := newTestFlow(t, server.URL)
	flow.openURL = func(string) error { return errors.New("exec: \"xdg-open\": executable file not found in $PATH") }

	tokens, err := flow.run(context.Background())
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if tokens.AccessToken != "access-token" {
		t.Fatalf("AccessToken = %q", tokens.AccessToken)
	}
	output := flow.output.String()
	if !strings.Contains(output, "Could not open a browser automatically") {
		t.Fatalf("output does not mention the browser:\n%s", output)
	}
	if strings.Contains(output, "xdg-open") {
		t.Fatalf("output repeats the launch error:\n%s", output)
	}
}

func TestDeviceFlowUsesAuthOverrides(t *testing.T) {
	t.Setenv("KERNEL_AUTH_BASE_URL", "https://auth.dev.onkernel.com/")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "staging-client-id")

	flow := newDeviceFlow(DeviceFlowOptions{})
	if got, want := flow.authBaseURL, "https://auth.dev.onkernel.com"; got != want {
		t.Fatalf("authBaseURL = %q, want %q", got, want)
	}
	if got, want := flow.clientID, "staging-client-id"; got != want {
		t.Fatalf("clientID = %q, want %q", got, want)
	}

	flow = newDeviceFlow(DeviceFlowOptions{AuthBaseURL: "https://auth.example.com/", ClientID: "explicit-client-id"})
	if got, want := flow.authBaseURL, "https://auth.example.com"; got != want {
		t.Fatalf("authBaseURL = %q, want %q", got, want)
	}
	if got, want := flow.clientID, "explicit-client-id"; got != want {
		t.Fatalf("clientID = %q, want %q", got, want)
	}
}

func TestDeviceFlowDefaultsToProduction(t *testing.T) {
	t.Setenv("KERNEL_AUTH_BASE_URL", "")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "")

	flow := newDeviceFlow(DeviceFlowOptions{})
	if flow.authBaseURL != DefaultAuthBaseURL || flow.clientID != DefaultClientID {
		t.Fatalf("flow targets %q as %q, want the production defaults", flow.authBaseURL, flow.clientID)
	}
	if flow.allowLoopbackHTTP {
		t.Fatal("plain HTTP on loopback is allowed by default")
	}
	if flow.pollTimeout != tokenExchangeTimeout {
		t.Fatalf("pollTimeout = %s, want %s", flow.pollTimeout, tokenExchangeTimeout)
	}
	if flow.browserWait != browserLaunchWait {
		t.Fatalf("browserWait = %s, want %s", flow.browserWait, browserLaunchWait)
	}
}

// The device client never follows redirects. Over https it uses the default
// transport, proxy settings included; over the plain-HTTP loopback seam it
// connects directly.
func TestDeviceHTTPClient(t *testing.T) {
	for _, raw := range []string{"https://auth.onkernel.com", "http://Localhost:8080", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		t.Run(raw, func(t *testing.T) {
			issuer, err := validateAuthBaseURL(raw, true)
			if err != nil {
				t.Fatal(err)
			}
			client := newDeviceHTTPClient(issuer)
			if client.CheckRedirect == nil {
				t.Fatal("device HTTP client follows redirects")
			}
			if err := client.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
				t.Fatalf("CheckRedirect() = %v, want http.ErrUseLastResponse", err)
			}
			if issuer.Scheme == "https" {
				if client.Transport != nil {
					t.Fatalf("https client uses transport %T, want the default transport", client.Transport)
				}
				return
			}
			transport, ok := client.Transport.(*http.Transport)
			if !ok {
				t.Fatalf("http client uses transport %T, want its own *http.Transport", client.Transport)
			}
			if transport.Proxy != nil {
				t.Fatal("http client may use a proxy")
			}
			if transport == http.DefaultTransport {
				t.Fatal("http client changed the default transport")
			}
		})
	}
}

// With HTTP_PROXY set, a login against http://Localhost still talks to the
// local authorization server directly: Go only exempts the lowercase name
// from proxying, and the proxy must never see the device code. The login runs
// in a child process because the proxy environment is read once per process.
func TestDeviceFlowIgnoresHTTPProxyOnLoopback(t *testing.T) {
	if os.Getenv("KERNEL_TEST_DEVICE_FLOW_PROXY_CHILD") == "1" {
		capturePterm(t)
		flow := newDeviceFlow(DeviceFlowOptions{NoBrowser: true, AllowLoopbackHTTP: true})
		clock := &fakeClock{current: time.Now()}
		flow.now, flow.sleep = clock.now, clock.sleep
		// Not every machine resolves a mixed-case "Localhost". Only that
		// name is redirected, so a request sent to the proxy still gets there.
		flow.newClient = func(issuer *url.URL) *http.Client {
			client := newDeviceHTTPClient(issuer)
			client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if host, port, err := net.SplitHostPort(addr); err == nil && host == "Localhost" {
					addr = net.JoinHostPort("127.0.0.1", port)
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}
			return client
		}
		tokens, err := flow.run(context.Background())
		if err != nil {
			t.Fatalf("run() error = %v", err)
		}
		if tokens.AccessToken != "access-token" {
			t.Fatalf("AccessToken = %q", tokens.AccessToken)
		}
		return
	}

	var mu sync.Mutex
	var proxied []string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		proxied = append(proxied, r.Method+" "+r.RequestURI)
		mu.Unlock()
		http.Error(w, "proxied", http.StatusBadGateway)
	}))
	defer proxy.Close()

	server := newFakeAuthServer(t, tokenPoll(nil))
	issuer := strings.Replace(server.URL, "127.0.0.1", "Localhost", 1)
	server.mu.Lock()
	server.authorization["verification_uri"] = issuer + "/oauth/device"
	server.authorization["verification_uri_complete"] = issuer + "/oauth/device?user_code=" + testUserCode
	server.mu.Unlock()

	child := exec.Command(os.Args[0], "-test.run=^TestDeviceFlowIgnoresHTTPProxyOnLoopback$")
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY":
		default:
			child.Env = append(child.Env, entry)
		}
	}
	child.Env = append(child.Env,
		"KERNEL_TEST_DEVICE_FLOW_PROXY_CHILD=1",
		"KERNEL_AUTH_BASE_URL="+issuer,
		"KERNEL_OAUTH_CLIENT_ID=client-id",
		"HTTP_PROXY="+proxy.URL,
		"http_proxy="+proxy.URL,
	)
	if output, err := child.CombinedOutput(); err != nil {
		t.Errorf("login through %s failed: %v\n%s", issuer, err, output)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(proxied) != 0 {
		t.Fatalf("HTTP_PROXY received %q", proxied)
	}
	if server.deviceAuthorizations() != 1 || server.tokenPolls() != 1 {
		t.Fatalf("authorization server received %d device authorization requests and %d token polls, want 1 and 1",
			server.deviceAuthorizations(), server.tokenPolls())
	}
}

// The token response is saved the way RefreshTokens saves the responses
// that follow it.
func TestDeviceFlowTokenStorage(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	flow := &deviceFlow{
		authBaseURL: "https://auth.dev.onkernel.com",
		clientID:    "staging-client-id",
		now:         func() time.Time { return now },
	}
	tests := []struct {
		name  string
		token TokenResponse
		want  TokenStorage
	}{
		{
			name: "organization-wide",
			token: TokenResponse{
				AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 600,
				OrgID: "org_1", AccessScope: "organization",
			},
			want: TokenStorage{
				AccessToken: "access", RefreshToken: "refresh", ExpiresAt: now.Add(10 * time.Minute),
				OrgID: "org_1", AccessScope: "organization", ScopeRecorded: true,
			},
		},
		{
			name: "limited to projects",
			token: TokenResponse{
				AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 600,
				OrgID: "org_1", AccessScope: "organization", Projects: []string{"proj_a", "", "proj_b"},
			},
			want: TokenStorage{
				AccessToken: "access", RefreshToken: "refresh", ExpiresAt: now.Add(10 * time.Minute),
				OrgID: "org_1", AccessScope: "organization", Projects: []string{"proj_a", "proj_b"}, ScopeRecorded: true,
			},
		},
		{
			name: "project scope",
			token: TokenResponse{
				AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 3600,
				OrgID: "org_1", AccessScope: "project", ProjectID: "proj_1",
			},
			want: TokenStorage{
				AccessToken: "access", RefreshToken: "refresh", ExpiresAt: now.Add(time.Hour),
				OrgID: "org_1", AccessScope: "project", ProjectID: "proj_1", ScopeRecorded: true,
			},
		},
		{
			name: "organization scope drops a project id",
			token: TokenResponse{
				AccessToken: "access", ExpiresIn: 600, AccessScope: "organization", ProjectID: "proj_1",
			},
			want: TokenStorage{
				AccessToken: "access", ExpiresAt: now.Add(10 * time.Minute),
				AccessScope: "organization", ScopeRecorded: true,
			},
		},
		{
			name:  "scope not stated",
			token: TokenResponse{AccessToken: "access", ExpiresIn: 600, ProjectID: "proj_1"},
			want: TokenStorage{
				AccessToken: "access", ExpiresAt: now.Add(10 * time.Minute), AccessScope: "organization",
			},
		},
		{
			name:  "no lifetime",
			token: TokenResponse{AccessToken: "access", AccessScope: "organization"},
			want:  TokenStorage{AccessToken: "access", AccessScope: "organization", ScopeRecorded: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.want.AuthBaseURL = "https://auth.dev.onkernel.com"
			tt.want.OAuthClientID = "staging-client-id"
			got := flow.tokenStorage(&tt.token)
			if fmt.Sprintf("%+v", *got) != fmt.Sprintf("%+v", tt.want) {
				t.Fatalf("tokenStorage() = %+v\nwant           %+v", *got, tt.want)
			}
		})
	}
}

// A login limited to some projects, made against an authorization server
// named by KERNEL_AUTH_BASE_URL, keeps refreshing against that server with
// the same client and the same projects after the override is gone.
func TestProjectLimitedLoginRefreshesAgainstOverriddenIssuer(t *testing.T) {
	server := newFakeAuthServer(t,
		pendingPoll(),
		tokenPoll(map[string]any{"projects": []string{"proj_a", "proj_b"}}),
		// Refresh responses: the first omits projects, the second narrows them.
		tokenPoll(map[string]any{"access_token": "access-refreshed", "refresh_token": "krt_rotated"}),
		tokenPoll(map[string]any{"access_token": "access-narrowed", "refresh_token": "krt_rotated-again", "projects": []string{"proj_a"}}),
	)
	t.Setenv("KERNEL_AUTH_BASE_URL", server.URL+"/")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "staging-client-id")

	output := capturePterm(t)
	flow := newDeviceFlow(DeviceFlowOptions{NoBrowser: true, AllowLoopbackHTTP: true})
	clock := &fakeClock{current: time.Now()}
	flow.now, flow.sleep = clock.now, clock.sleep

	tokens, err := flow.run(context.Background())
	if err != nil {
		t.Fatalf("run() error = %v\n%s", err, output.String())
	}
	if got, want := server.deviceRequests[0].Get("client_id"), "staging-client-id"; got != want {
		t.Fatalf("device authorization client_id = %q, want %q", got, want)
	}
	if got, want := strings.Join(tokens.Projects, ","), "proj_a,proj_b"; got != want {
		t.Fatalf("Projects = %q, want %q", got, want)
	}
	if !tokens.ScopeRecorded || tokens.AccessScope != "organization" || tokens.ProjectID != "" {
		t.Fatalf("after login: ScopeRecorded = %v, AccessScope = %q, ProjectID = %q", tokens.ScopeRecorded, tokens.AccessScope, tokens.ProjectID)
	}
	if tokens.AuthBaseURL != server.URL || tokens.OAuthClientID != "staging-client-id" {
		t.Fatalf("login recorded %q as %q, want %q as staging-client-id", tokens.AuthBaseURL, tokens.OAuthClientID, server.URL)
	}

	// Later commands run without the override.
	t.Setenv("KERNEL_AUTH_BASE_URL", "")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "")

	refreshed, err := RefreshTokens(context.Background(), tokens)
	if err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
	refresh := server.tokenRequests[len(server.tokenRequests)-1]
	if got, want := refresh.Get("grant_type"), "refresh_token"; got != want {
		t.Fatalf("refresh grant_type = %q, want %q", got, want)
	}
	if got, want := refresh.Get("refresh_token"), "krt_refresh-token"; got != want {
		t.Fatalf("refresh_token = %q, want %q", got, want)
	}
	if got, want := refresh.Get("client_id"), "staging-client-id"; got != want {
		t.Fatalf("refresh client_id = %q, want %q", got, want)
	}
	if got, want := refresh.Get("org_id"), "org_1"; got != want {
		t.Fatalf("refresh org_id = %q, want %q", got, want)
	}
	if refreshed.AccessToken != "access-refreshed" || refreshed.RefreshToken != "krt_rotated" {
		t.Fatalf("refreshed tokens = %q / %q", refreshed.AccessToken, refreshed.RefreshToken)
	}
	if got, want := strings.Join(refreshed.Projects, ","), "proj_a,proj_b"; got != want {
		t.Fatalf("Projects after refresh = %q, want %q", got, want)
	}
	if !refreshed.ScopeRecorded || refreshed.AccessScope != "organization" {
		t.Fatalf("after refresh: ScopeRecorded = %v, AccessScope = %q", refreshed.ScopeRecorded, refreshed.AccessScope)
	}
	if refreshed.AuthBaseURL != server.URL || refreshed.OAuthClientID != "staging-client-id" {
		t.Fatalf("refresh recorded %q as %q, want %q as staging-client-id", refreshed.AuthBaseURL, refreshed.OAuthClientID, server.URL)
	}

	narrowed, err := RefreshTokens(context.Background(), refreshed)
	if err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
	if got, want := server.tokenRequests[len(server.tokenRequests)-1].Get("refresh_token"), "krt_rotated"; got != want {
		t.Fatalf("second refresh_token = %q, want %q", got, want)
	}
	if got, want := strings.Join(narrowed.Projects, ","), "proj_a"; got != want {
		t.Fatalf("Projects after the grant is narrowed = %q, want %q", got, want)
	}
}

func TestTokenRefreshConfigPrefersStoredValues(t *testing.T) {
	t.Setenv("KERNEL_AUTH_BASE_URL", "https://auth.dev.onkernel.com")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "staging-client-id")

	tokens := &TokenStorage{
		AuthBaseURL:   "https://auth.saved.onkernel.com/",
		OAuthClientID: "saved-client-id",
	}

	if got, want := tokenAuthBaseURL(tokens), "https://auth.saved.onkernel.com"; got != want {
		t.Fatalf("tokenAuthBaseURL = %q, want %q", got, want)
	}
	if got, want := tokenOAuthClientID(tokens), "saved-client-id"; got != want {
		t.Fatalf("tokenOAuthClientID = %q, want %q", got, want)
	}
}

func TestRefreshRequestNamesNoScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm() error = %v", err)
		}
		if r.Form.Has("scope") {
			t.Fatalf("refresh request names scope %q", r.Form.Get("scope"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "access-new",
			"refresh_token": "refresh-new",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	defer server.Close()

	if _, err := RefreshTokens(context.Background(), &TokenStorage{
		RefreshToken:  "refresh-old",
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	}); err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
}

func TestRefreshTokensPreservesProjectScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm() error = %v", err)
		}
		if got, want := r.Form.Get("refresh_token"), "refresh-old"; got != want {
			t.Fatalf("refresh_token = %q, want %q", got, want)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "access-new",
			"refresh_token": "refresh-new",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"org_id":        "org_1",
			"access_scope":  "project",
			"project_id":    "proj_1",
		})
	}))
	defer server.Close()

	tokens, err := RefreshTokens(context.Background(), &TokenStorage{
		RefreshToken:  "refresh-old",
		ExpiresAt:     time.Now().Add(-time.Hour),
		OrgID:         "org_1",
		AccessScope:   "project",
		ProjectID:     "proj_1",
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	})
	if err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
	if tokens.AccessScope != "project" || tokens.ProjectID != "proj_1" {
		t.Fatalf("RefreshTokens() scope = %q project = %q", tokens.AccessScope, tokens.ProjectID)
	}
}

func TestRefreshLegacyTokensRemainOrganizationWide(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "access-new",
			"refresh_token": "refresh-new",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	defer server.Close()

	tokens, err := RefreshTokens(context.Background(), &TokenStorage{
		RefreshToken:  "refresh-old",
		OrgID:         "org_legacy",
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	})
	if err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
	if got, want := tokens.AccessScope, "organization"; got != want {
		t.Fatalf("AccessScope = %q, want %q", got, want)
	}
	if tokens.ProjectID != "" {
		t.Fatalf("ProjectID = %q, want empty", tokens.ProjectID)
	}
	if tokens.ScopeRecorded {
		t.Fatal("ScopeRecorded = true for a response that does not state the scope")
	}
}

func TestLegacyTokenRefreshConfigUsesProdDefaults(t *testing.T) {
	t.Setenv("KERNEL_AUTH_BASE_URL", "https://auth.dev.onkernel.com")
	t.Setenv("KERNEL_OAUTH_CLIENT_ID", "staging-client-id")

	tokens := &TokenStorage{}

	if got, want := tokenAuthBaseURL(tokens), DefaultAuthBaseURL; got != want {
		t.Fatalf("tokenAuthBaseURL = %q, want %q", got, want)
	}
	if got, want := tokenOAuthClientID(tokens), DefaultClientID; got != want {
		t.Fatalf("tokenOAuthClientID = %q, want %q", got, want)
	}
}

func TestRefreshRecordsScopeForOlderCredentials(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"access_token":  "access-new",
			"refresh_token": "refresh-new",
			"token_type":    "Bearer",
			"expires_in":    600,
			"access_scope":  "organization",
			"projects":      []string{"proj_a"},
		})
	}))
	defer server.Close()

	// Saved by a CLI that did not record projects or ScopeRecorded.
	tokens, err := RefreshTokens(context.Background(), &TokenStorage{
		RefreshToken:  "refresh-old",
		OrgID:         "org_1",
		AccessScope:   "organization",
		AuthBaseURL:   server.URL,
		OAuthClientID: "client-id",
	})
	if err != nil {
		t.Fatalf("RefreshTokens() error = %v", err)
	}
	if !tokens.ScopeRecorded || strings.Join(tokens.Projects, ",") != "proj_a" {
		t.Fatalf("after refresh: ScopeRecorded = %v, Projects = %v", tokens.ScopeRecorded, tokens.Projects)
	}
}
