package auth

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kernel/cli/pkg/interactive"
	"github.com/pkg/browser"
	"github.com/pterm/pterm"
)

const (
	deviceCodeGrantType = "urn:ietf:params:oauth:grant-type:device_code"

	// defaultPollInterval is how long to wait between token polls when the
	// authorization server names no interval (RFC 8628 section 3.2).
	defaultPollInterval = 5 * time.Second
	// slowDownIncrement is added to the poll interval, for the rest of the
	// login, each time the server answers slow_down (RFC 8628 section 3.5).
	slowDownIncrement = 5 * time.Second
	// A poll that reaches no authorization server decision waits this much
	// longer than the interval, doubling up to the maximum on each repeat.
	pollBackoffSeed = 5 * time.Second
	pollBackoffMax  = 30 * time.Second

	// browserLaunchWait is how long a login waits for the command that opens
	// the browser before it starts polling regardless.
	browserLaunchWait = time.Second

	// maxOAuthResponseBytes caps how much of a device flow response is read.
	maxOAuthResponseBytes = 1 << 20
)

var (
	// ErrAuthorizationDenied indicates that consent was declined, without issuing new credentials.
	ErrAuthorizationDenied = errors.New("authorization denied; no new credentials were saved")

	// ErrDeviceCodeExpired indicates that the login code ran out before it
	// was approved. The login is not restarted automatically.
	ErrDeviceCodeExpired = errors.New("the login code expired before it was approved; run 'kernel login' again")

	// errTransientPoll marks a token poll that reached no authorization
	// server decision: a transport error, a timeout, or a 5xx response that
	// is not an OAuth error.
	errTransientPoll = errors.New("authorization server unavailable")
)

// DeviceFlowOptions configures NewDeviceAuthClient.
type DeviceFlowOptions struct {
	// AuthBaseURL is the authorization server, CurrentAuthBaseURL when
	// empty. It must be an https URL without credentials, query or fragment.
	AuthBaseURL string
	// ClientID is the OAuth client to log in as, CurrentOAuthClientID when
	// empty.
	ClientID string
	// NoBrowser prints the verification URL without opening a browser.
	NoBrowser bool
	// AllowLoopbackHTTP also accepts an http AuthBaseURL on localhost,
	// 127.0.0.1 or [::1], for an authorization server running locally.
	AllowLoopbackHTTP bool
}

// DeviceAuthClient performs OAuth 2.0 device authorization grant logins
// (RFC 8628) against one validated authorization server.
type DeviceAuthClient struct {
	authBaseURL string
	issuer      *url.URL
	clientID    string
	noBrowser   bool

	client *http.Client
	// dpopKey is this login's proof key when the issuer advertises ES256
	// DPoP, and nil for a Bearer login.
	dpopKey     *ecdsa.PrivateKey
	pollTimeout time.Duration
	browserWait time.Duration
	now         func() time.Time
	sleep       func(context.Context, time.Duration) error
	openURL     func(string) error
	interactive func() bool
	getenv      func(string) string
}

// DeviceAuthSession is a pending device authorization returned by
// DeviceAuthClient.Start.
type DeviceAuthSession struct {
	UserCode                string
	VerificationURI         string
	VerificationURIComplete string
	ExpiresIn               int

	client     *DeviceAuthClient
	deviceCode string
	interval   time.Duration
	deadline   time.Time
}

// deviceAuthorization is the wire device authorization response (RFC 8628
// section 3.2).
type deviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// NewDeviceAuthClient validates opts and prepares a client for an RFC 8628
// device login. AuthBaseURL is validated once here so callers can safely
// display client.AuthBaseURL() before starting the request.
func NewDeviceAuthClient(opts DeviceFlowOptions) (*DeviceAuthClient, error) {
	authBaseURL := CurrentAuthBaseURL()
	if strings.TrimSpace(opts.AuthBaseURL) != "" {
		authBaseURL = normalizeAuthBaseURL(opts.AuthBaseURL)
	}
	issuer, err := validateAuthBaseURL(authBaseURL, opts.AllowLoopbackHTTP)
	if err != nil {
		return nil, err
	}
	clientID := opts.ClientID
	if clientID == "" {
		clientID = CurrentOAuthClientID()
	}
	return &DeviceAuthClient{
		authBaseURL: authBaseURL,
		issuer:      issuer,
		clientID:    clientID,
		noBrowser:   opts.NoBrowser,
		client:      newDeviceHTTPClient(issuer),
		pollTimeout: tokenExchangeTimeout,
		browserWait: browserLaunchWait,
		now:         time.Now,
		sleep:       sleepContext,
		openURL:     browser.OpenURL,
		interactive: interactive.IsInteractive,
		getenv:      os.Getenv,
	}, nil
}

// AuthBaseURL returns the validated authorization server base URL.
func (c *DeviceAuthClient) AuthBaseURL() string {
	return c.authBaseURL
}

// Start requests a new device and user code from the authorization server and
// pins the returned verification URLs to the validated issuer origin.
func (c DeviceAuthClient) Start(ctx context.Context) (*DeviceAuthSession, error) {
	dpop, err := c.fetchDPoPSupport(ctx)
	if err != nil {
		return nil, err
	}
	if dpop {
		if c.dpopKey, err = newDPoPKey(); err != nil {
			return nil, err
		}
	}
	authorization, err := c.requestDeviceAuthorization(ctx)
	if err != nil {
		return nil, err
	}
	deadline := c.now().Add(time.Duration(authorization.ExpiresIn) * time.Second)

	if authorization.VerificationURIComplete == "" {
		authorization.VerificationURIComplete = authorization.VerificationURI
	}
	if err := pinToIssuerOrigin(c.issuer, "verification_uri", authorization.VerificationURI); err != nil {
		return nil, err
	}
	if err := pinToIssuerOrigin(c.issuer, "verification_uri_complete", authorization.VerificationURIComplete); err != nil {
		return nil, err
	}

	interval := defaultPollInterval
	if authorization.Interval > 0 {
		interval = time.Duration(authorization.Interval) * time.Second
	}
	return &DeviceAuthSession{
		UserCode:                authorization.UserCode,
		VerificationURI:         authorization.VerificationURI,
		VerificationURIComplete: authorization.VerificationURIComplete,
		ExpiresIn:               authorization.ExpiresIn,
		client:                  &c,
		deviceCode:              authorization.DeviceCode,
		interval:                interval,
		deadline:                deadline,
	}, nil
}

// PrintInstructions prints the user code, verification URLs, and expiry.
func (s *DeviceAuthSession) PrintInstructions() {
	complete := s.VerificationURIComplete

	// With styling off, the code and URL are printed without escape sequences.
	userCode, link := s.UserCode, complete
	if !pterm.RawOutput {
		userCode = pterm.Bold.Sprint(userCode)
		// A hyperlink in terminals that support them, the plain URL in the rest.
		link = "\033]8;;" + complete + "\033\\" + complete + "\033]8;;\033\\"
	}
	pterm.Info.Println("Confirm this code in your browser:")
	pterm.Printf("\n    %s\n\n", userCode)
	pterm.Info.Println("Open this URL to sign in and approve the login:")
	pterm.Printf("  %s\n\n", link)
	if s.VerificationURI != complete {
		pterm.Info.Printf("Or open %s on any device and enter the code\n", s.VerificationURI)
	}
	pterm.Info.Printf("The code expires in %s\n", time.Duration(s.ExpiresIn)*time.Second)
}

// OpenBrowser launches the verification URL in a browser when one is likely
// available, without making polling wait on a long-lived opener command.
func (s *DeviceAuthSession) OpenBrowser(ctx context.Context) {
	c := s.client
	if c.noBrowser || !c.interactive() || c.getenv("SSH_CONNECTION") != "" {
		return
	}
	c.openBrowser(ctx, s.VerificationURIComplete)
}

// Wait polls the token endpoint until the login is approved, denied, expired,
// or cancelled.
func (s *DeviceAuthSession) Wait(ctx context.Context) (*TokenStorage, error) {
	token, err := s.client.pollForToken(ctx, s.deviceCode, s.interval, s.deadline)
	if err != nil {
		return nil, err
	}
	return s.client.tokenStorage(token), nil
}

// run executes the full device login sequence; used by tests.
func (c *DeviceAuthClient) run(ctx context.Context) (*TokenStorage, error) {
	session, err := c.Start(ctx)
	if err != nil {
		return nil, err
	}
	session.PrintInstructions()
	session.OpenBrowser(ctx)
	return session.Wait(ctx)
}

// newDeviceHTTPClient returns a client that never follows redirects, so a
// 307 or 308 cannot forward the device code to another origin or to plain
// HTTP.
func newDeviceHTTPClient(issuer *url.URL) *http.Client {
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if issuer.Scheme == "http" {
		// Plain HTTP is accepted only for a server on this machine, so the
		// requests never go through a proxy: HTTP_PROXY would otherwise
		// carry the device code off the machine for a host such as
		// "Localhost" that the proxy bypass rules do not recognize.
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		client.Transport = transport
	}
	return client
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// validateAuthBaseURL checks the authorization server URL before anything is
// sent to it: the device code is a bearer secret while the login is pending,
// so it only ever goes to an https origin.
func validateAuthBaseURL(raw string, allowLoopbackHTTP bool) (*url.URL, error) {
	// Never echo the raw URL in validation errors: a malformed or opaque URL
	// may hold credentials.
	issuer, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, errors.New("invalid auth base URL: it is not a valid URL")
	case issuer.User != nil:
		return nil, errors.New("invalid auth base URL: it must not contain credentials")
	case strings.ContainsAny(raw, "?#"):
		return nil, errors.New("invalid auth base URL: it must not contain a query or fragment")
	case issuer.Hostname() == "":
		return nil, errors.New("invalid auth base URL: it must be an https URL with a host")
	case issuer.Scheme == "https":
		return issuer, nil
	case issuer.Scheme == "http" && allowLoopbackHTTP && isLoopbackHost(issuer.Hostname()):
		return issuer, nil
	default:
		return nil, errors.New("invalid auth base URL: it must use https")
	}
}

func isLoopbackHost(host string) bool {
	return strings.EqualFold(host, "localhost") || host == "127.0.0.1" || host == "::1"
}

// pinToIssuerOrigin rejects a verification URL the authorization server
// returned unless it is on the server's own origin and is safe to print: the
// URL is opened in the user's browser and written into a terminal hyperlink.
func pinToIssuerOrigin(issuer *url.URL, field, raw string) error {
	if raw == "" {
		return fmt.Errorf("authorization server returned no %s", field)
	}
	if !isPrintableASCII(raw) {
		return fmt.Errorf("authorization server returned a %s with control or non-ASCII characters", field)
	}
	verification, err := url.Parse(raw)
	if err != nil || verification.User != nil || !sameOrigin(issuer, verification) {
		return fmt.Errorf("authorization server returned a %s outside %s", field, origin(issuer))
	}
	return nil
}

func origin(u *url.URL) string {
	return u.Scheme + "://" + u.Host
}

// isPrintableASCII reports whether s is only visible ASCII characters, so
// printing it cannot move the cursor, start an escape sequence or reorder the
// text around it.
func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

func (c *DeviceAuthClient) requestDeviceAuthorization(ctx context.Context) (*deviceAuthorization, error) {
	// No scope is named: the person signing in decides what the login may do
	// on the authorization server's consent page.
	form := url.Values{"client_id": {c.clientID}}
	status, body, err := c.postForm(ctx, c.authBaseURL+"/device_authorization", form, tokenExchangeTimeout)
	if err != nil {
		return nil, fmt.Errorf("failed to request a login code: %w", err)
	}
	if oauthErr := parseOAuthError(body); oauthErr != nil {
		return nil, fmt.Errorf("authorization server refused to start the login: %w", oauthErr)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("login code request failed with status %d", status)
	}

	var authorization deviceAuthorization
	if err := json.Unmarshal(body, &authorization); err != nil {
		return nil, fmt.Errorf("failed to decode the login code response: %w", err)
	}
	if authorization.DeviceCode == "" || authorization.UserCode == "" || authorization.ExpiresIn <= 0 {
		return nil, errors.New("authorization server returned an incomplete login code response")
	}
	if !isPrintableASCII(authorization.UserCode) {
		return nil, errors.New("authorization server returned a user_code with control or non-ASCII characters")
	}
	return &authorization, nil
}

// openBrowser starts the browser without making the login wait for it: the
// command that opens a URL can keep running for as long as the browser it
// started. A launch that fails at once is reported; after browserWait the
// login moves on and the outcome is ignored, so nothing is printed once the
// caller is waiting.
func (c *DeviceAuthClient) openBrowser(ctx context.Context, target string) {
	launched := make(chan error, 1)
	go func() { launched <- c.openURL(target) }()

	timer := time.NewTimer(c.browserWait)
	defer timer.Stop()
	select {
	case err := <-launched:
		if err != nil {
			pterm.Info.Println("Could not open a browser automatically; open the URL above to continue")
		}
	case <-timer.C:
	case <-ctx.Done():
	}
}

// pollForToken polls the token endpoint until the authorization server
// decides the login or no legal RFC 8628 poll fits before deadline.
func (c *DeviceAuthClient) pollForToken(ctx context.Context, deviceCode string, interval time.Duration, deadline time.Time) (*TokenResponse, error) {
	var backoff time.Duration
	var unavailable error
	for {
		remaining := deadline.Sub(c.now())
		// Never sleep past the deadline only to fail without polling, and
		// never poll sooner than RFC 8628's mandatory interval.
		if remaining <= interval {
			if unavailable != nil {
				return nil, fmt.Errorf("%w (the last attempt to reach the authorization server failed: %v)", ErrDeviceCodeExpired, unavailable)
			}
			return nil, ErrDeviceCodeExpired
		}
		wait := interval + backoff
		// During a transient outage, clamp extra backoff so one final legal
		// poll still runs before the code expires.
		if wait >= remaining {
			wait = interval
		}
		if err := c.sleep(ctx, wait); err != nil {
			return nil, err
		}

		token, err := c.requestToken(ctx, deviceCode, min(c.pollTimeout, deadline.Sub(c.now())))
		var oauthErr *oauthError
		switch {
		case err == nil:
			return token, nil
		case errors.Is(err, errTransientPoll):
			unavailable = err
			if backoff == 0 {
				backoff = pollBackoffSeed
			} else {
				backoff = min(backoff*2, pollBackoffMax)
			}
		case !errors.As(err, &oauthErr):
			return nil, err
		case oauthErr.Code == "authorization_pending":
			unavailable = nil
			backoff = 0
		case oauthErr.Code == "slow_down":
			unavailable = nil
			interval += slowDownIncrement
		case oauthErr.Code == "access_denied":
			return nil, ErrAuthorizationDenied
		case oauthErr.Code == "expired_token":
			return nil, ErrDeviceCodeExpired
		case oauthErr.Code == "invalid_grant":
			return nil, errors.New("the login code is no longer valid; run 'kernel login' again")
		default:
			return nil, fmt.Errorf("authorization server stopped the login: %w", oauthErr)
		}
	}
}

// requestToken polls the token endpoint once. An OAuth error body decides
// the outcome whatever the HTTP status; only a response without one can be
// transient.
func (c *DeviceAuthClient) requestToken(ctx context.Context, deviceCode string, timeout time.Duration) (*TokenResponse, error) {
	form := url.Values{
		"grant_type":  {deviceCodeGrantType},
		"device_code": {deviceCode},
		"client_id":   {c.clientID},
	}
	var status int
	var body []byte
	var err error
	if c.dpopKey != nil {
		postCtx, cancel := context.WithTimeout(ctx, timeout)
		status, body, err = postDPoPForm(postCtx, c.client, c.dpopKey, tokenURL(c.authBaseURL), form)
		cancel()
	} else {
		status, body, err = c.postForm(ctx, tokenURL(c.authBaseURL), form, timeout)
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", errTransientPoll, err)
	}
	if oauthErr := parseOAuthError(body); oauthErr != nil {
		return nil, oauthErr
	}
	switch {
	case status == http.StatusOK:
		var token TokenResponse
		if err := json.Unmarshal(body, &token); err != nil {
			return nil, fmt.Errorf("failed to decode the token response: %w", err)
		}
		if token.AccessToken == "" {
			return nil, errors.New("authorization server returned a token response without an access token")
		}
		if err := checkDPoPTokenType(token.TokenType, c.dpopKey != nil); err != nil {
			return nil, err
		}
		return &token, nil
	case status >= http.StatusInternalServerError:
		return nil, fmt.Errorf("%w: token endpoint returned status %d", errTransientPoll, status)
	default:
		return nil, fmt.Errorf("token endpoint returned unexpected status %d", status)
	}
}

func (c *DeviceAuthClient) postForm(ctx context.Context, endpoint string, form url.Values, timeout time.Duration) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

// tokenStorage maps a token response to the credentials to save, the same
// way RefreshTokens maps the responses that follow it.
func (c *DeviceAuthClient) tokenStorage(token *TokenResponse) *TokenStorage {
	// A response that states the access scope also lists the projects a
	// grant is limited to, so its scope is recorded.
	accessScope := token.AccessScope
	scopeRecorded := accessScope != ""
	if accessScope == "" {
		accessScope = "organization"
	}
	projectID := token.ProjectID
	if accessScope == "organization" {
		projectID = ""
	}
	var expiresAt time.Time
	if token.ExpiresIn > 0 {
		expiresAt = c.now().Add(time.Duration(token.ExpiresIn) * time.Second)
	}

	tokens := &TokenStorage{
		AccessToken:   token.AccessToken,
		RefreshToken:  token.RefreshToken,
		ExpiresAt:     expiresAt,
		OrgID:         token.OrgID,
		AccessScope:   accessScope,
		ProjectID:     projectID,
		Projects:      filterNonEmptyStrings(token.Projects),
		ScopeRecorded: scopeRecorded,
		AuthBaseURL:   c.authBaseURL,
		OAuthClientID: c.clientID,
	}
	if c.dpopKey != nil {
		tokens.TokenType = TokenTypeDPoP
		tokens.DPoPKey = dpopThumbprint(c.dpopKey)
		tokens.dpopKey = c.dpopKey
	}
	return tokens
}
