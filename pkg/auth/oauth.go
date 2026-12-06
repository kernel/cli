package auth

import (
	"context"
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
	"golang.org/x/oauth2"
)

const (
	// DefaultAuthBaseURL is Kernel's authorization server.
	DefaultAuthBaseURL = "https://auth.onkernel.com"

	// OAuth client configuration
	DefaultClientID = "hmFrJn9hKDV2N02M"

	// tokenExchangeTimeout bounds the token/refresh HTTP calls so a stalled auth
	// server surfaces as an error instead of hanging the CLI indefinitely.
	tokenExchangeTimeout = 30 * time.Second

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

// TokenResponse represents the OAuth token response
type TokenResponse struct {
	AccessToken  string   `json:"access_token"`
	RefreshToken string   `json:"refresh_token"`
	ExpiresIn    int      `json:"expires_in"`
	TokenType    string   `json:"token_type"`
	OrgID        string   `json:"org_id"`
	AccessScope  string   `json:"access_scope"`
	ProjectID    string   `json:"project_id"`
	Projects     []string `json:"projects"` // projects a native grant is limited to
}

// CurrentAuthBaseURL returns the OAuth server base URL for new login flows.
func CurrentAuthBaseURL() string {
	return authBaseURLFromEnv()
}

// CurrentOAuthClientID returns the OAuth client ID for new login flows.
func CurrentOAuthClientID() string {
	if clientID := strings.TrimSpace(os.Getenv("KERNEL_OAUTH_CLIENT_ID")); clientID != "" {
		return clientID
	}
	return DefaultClientID
}

func authBaseURLFromEnv() string {
	return normalizeAuthBaseURL(os.Getenv("KERNEL_AUTH_BASE_URL"))
}

func normalizeAuthBaseURL(raw string) string {
	if baseURL := strings.TrimRight(strings.TrimSpace(raw), "/"); baseURL != "" {
		return baseURL
	}
	return DefaultAuthBaseURL
}

func tokenURL(authBaseURL string) string {
	return strings.TrimRight(authBaseURL, "/") + "/token"
}

func tokenAuthBaseURL(tokens *TokenStorage) string {
	if tokens != nil && tokens.AuthBaseURL != "" {
		return normalizeAuthBaseURL(tokens.AuthBaseURL)
	}
	return DefaultAuthBaseURL
}

func tokenOAuthClientID(tokens *TokenStorage) string {
	if tokens != nil && tokens.OAuthClientID != "" {
		return tokens.OAuthClientID
	}
	return DefaultClientID
}

// DeviceFlowOptions configures StartDeviceFlow.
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
	// OnWaiting is called once the code and URLs are printed, before the
	// first token poll.
	OnWaiting func()
}

// deviceFlow is one device authorization grant login (RFC 8628). Its
// function fields are what a test replaces.
type deviceFlow struct {
	authBaseURL       string
	clientID          string
	noBrowser         bool
	allowLoopbackHTTP bool
	onWaiting         func()

	// newClient builds the HTTP client for the validated authorization
	// server; client is the one run built.
	newClient func(issuer *url.URL) *http.Client
	client    *http.Client
	// pollTimeout bounds one token poll.
	pollTimeout time.Duration
	// browserWait is how long the login waits to learn whether the browser
	// could be started.
	browserWait time.Duration
	now         func() time.Time
	sleep       func(context.Context, time.Duration) error
	openURL     func(string) error
	interactive func() bool
	getenv      func(string) string
}

// deviceAuthorization is the device authorization response (RFC 8628
// section 3.2).
type deviceAuthorization struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// oauthError is an OAuth error response (RFC 6749 section 5.2).
type oauthError struct {
	Code        string `json:"error"`
	Description string `json:"error_description"`
}

func (e *oauthError) Error() string {
	// The description is printed to a terminal, so only the printable ASCII
	// RFC 6749 allows it is kept.
	description := strings.Map(func(r rune) rune {
		if r < ' ' || r > '~' {
			return -1
		}
		return r
	}, e.Description)
	if description == "" {
		return e.Code
	}
	return e.Code + ": " + description
}

// StartDeviceFlow logs in with the OAuth 2.0 device authorization grant
// (RFC 8628): it prints a code and a verification URL, opens the URL in a
// browser when one is likely to be available, and polls the token endpoint
// until the login is approved, denied or expired.
func StartDeviceFlow(ctx context.Context, opts DeviceFlowOptions) (*TokenStorage, error) {
	return newDeviceFlow(opts).run(ctx)
}

func newDeviceFlow(opts DeviceFlowOptions) *deviceFlow {
	authBaseURL := CurrentAuthBaseURL()
	if strings.TrimSpace(opts.AuthBaseURL) != "" {
		authBaseURL = normalizeAuthBaseURL(opts.AuthBaseURL)
	}
	clientID := opts.ClientID
	if clientID == "" {
		clientID = CurrentOAuthClientID()
	}
	return &deviceFlow{
		authBaseURL:       authBaseURL,
		clientID:          clientID,
		noBrowser:         opts.NoBrowser,
		allowLoopbackHTTP: opts.AllowLoopbackHTTP,
		onWaiting:         opts.OnWaiting,
		newClient:         newDeviceHTTPClient,
		pollTimeout:       tokenExchangeTimeout,
		browserWait:       browserLaunchWait,
		now:               time.Now,
		sleep:             sleepContext,
		openURL:           browser.OpenURL,
		interactive:       interactive.IsInteractive,
		getenv:            os.Getenv,
	}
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
		transport := &http.Transport{}
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			transport = base.Clone()
		}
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

func (f *deviceFlow) run(ctx context.Context) (*TokenStorage, error) {
	issuer, err := validateAuthBaseURL(f.authBaseURL, f.allowLoopbackHTTP)
	if err != nil {
		return nil, err
	}
	f.client = f.newClient(issuer)

	authorization, err := f.requestDeviceAuthorization(ctx)
	if err != nil {
		return nil, err
	}
	deadline := f.now().Add(time.Duration(authorization.ExpiresIn) * time.Second)

	if authorization.VerificationURIComplete == "" {
		authorization.VerificationURIComplete = authorization.VerificationURI
	}
	if err := pinToIssuerOrigin(issuer, "verification_uri", authorization.VerificationURI); err != nil {
		return nil, err
	}
	if err := pinToIssuerOrigin(issuer, "verification_uri_complete", authorization.VerificationURIComplete); err != nil {
		return nil, err
	}

	f.prompt(ctx, authorization)
	if f.onWaiting != nil {
		f.onWaiting()
	}

	interval := defaultPollInterval
	if authorization.Interval > 0 {
		interval = time.Duration(authorization.Interval) * time.Second
	}
	token, err := f.pollForToken(ctx, authorization.DeviceCode, interval, deadline)
	if err != nil {
		return nil, err
	}
	return f.tokenStorage(token), nil
}

// ValidateAuthBaseURL reports whether a login may use authBaseURL as its
// authorization server, as StartDeviceFlow checks it. A URL that passes holds
// no credentials, query or fragment, so it can be shown to the user.
func ValidateAuthBaseURL(authBaseURL string, allowLoopbackHTTP bool) error {
	_, err := validateAuthBaseURL(authBaseURL, allowLoopbackHTTP)
	return err
}

// validateAuthBaseURL checks the authorization server URL before anything is
// sent to it: the device code is a bearer secret while the login is pending,
// so it only ever goes to an https origin.
func validateAuthBaseURL(raw string, allowLoopbackHTTP bool) (*url.URL, error) {
	// A URL that may hold credentials, in its userinfo or its query, is not
	// repeated in the error.
	issuer, err := url.Parse(raw)
	switch {
	case err != nil:
		return nil, errors.New("invalid auth base URL: it is not a valid URL")
	case issuer.User != nil:
		return nil, errors.New("invalid auth base URL: it must not contain credentials")
	case strings.ContainsAny(raw, "?#"):
		return nil, errors.New("invalid auth base URL: it must not contain a query or fragment")
	case issuer.Hostname() == "":
		return nil, fmt.Errorf("invalid auth base URL %q: it must be an https URL with a host", raw)
	case issuer.Scheme == "https":
		return issuer, nil
	case issuer.Scheme == "http" && allowLoopbackHTTP && isLoopbackHost(issuer.Hostname()):
		return issuer, nil
	default:
		return nil, fmt.Errorf("invalid auth base URL %q: it must use https", raw)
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

func (f *deviceFlow) requestDeviceAuthorization(ctx context.Context) (*deviceAuthorization, error) {
	// No scope is named: the person signing in decides what the login may do
	// on the authorization server's consent page.
	form := url.Values{"client_id": {f.clientID}}
	status, body, err := f.postForm(ctx, f.authBaseURL+"/device_authorization", form, tokenExchangeTimeout)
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

// prompt prints the code and where to enter it, and opens the verification
// URL when a browser on this machine is likely to be the user's own.
func (f *deviceFlow) prompt(ctx context.Context, authorization *deviceAuthorization) {
	complete := authorization.VerificationURIComplete

	// With styling off, the code and URL are printed without escape sequences.
	userCode, link := authorization.UserCode, complete
	if !pterm.RawOutput {
		userCode = pterm.Bold.Sprint(userCode)
		// A hyperlink in terminals that support them, the plain URL in the rest.
		link = "\033]8;;" + complete + "\033\\" + complete + "\033]8;;\033\\"
	}
	pterm.Info.Println("Confirm this code in your browser:")
	pterm.Printf("\n    %s\n\n", userCode)
	pterm.Info.Println("Open this URL to sign in and approve the login:")
	pterm.Printf("  %s\n\n", link)
	if authorization.VerificationURI != complete {
		pterm.Info.Printf("Or open %s on any device and enter the code\n", authorization.VerificationURI)
	}
	pterm.Info.Printf("The code expires in %s\n", time.Duration(authorization.ExpiresIn)*time.Second)

	if f.noBrowser || !f.interactive() || f.getenv("SSH_CONNECTION") != "" {
		return
	}
	f.openBrowser(ctx, complete)
}

// openBrowser starts the browser without making the login wait for it: the
// command that opens a URL can keep running for as long as the browser it
// started. A launch that fails at once is reported; after browserWait the
// login moves on and the outcome is ignored, so nothing is printed once the
// caller is waiting.
func (f *deviceFlow) openBrowser(ctx context.Context, target string) {
	launched := make(chan error, 1)
	go func() { launched <- f.openURL(target) }()

	timer := time.NewTimer(f.browserWait)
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
// decides the login or the device code's deadline passes.
func (f *deviceFlow) pollForToken(ctx context.Context, deviceCode string, interval time.Duration, deadline time.Time) (*TokenResponse, error) {
	var backoff time.Duration
	var unavailable error
	for {
		wait := interval + backoff
		remaining := deadline.Sub(f.now())
		if wait >= remaining {
			if remaining > 0 {
				if err := f.sleep(ctx, remaining); err != nil {
					return nil, err
				}
			}
			if unavailable != nil {
				return nil, fmt.Errorf("%w (the last attempt to reach the authorization server failed: %v)", ErrDeviceCodeExpired, unavailable)
			}
			return nil, ErrDeviceCodeExpired
		}
		if err := f.sleep(ctx, wait); err != nil {
			return nil, err
		}

		token, err := f.requestToken(ctx, deviceCode, min(f.pollTimeout, deadline.Sub(f.now())))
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
func (f *deviceFlow) requestToken(ctx context.Context, deviceCode string, timeout time.Duration) (*TokenResponse, error) {
	form := url.Values{
		"grant_type":  {deviceCodeGrantType},
		"device_code": {deviceCode},
		"client_id":   {f.clientID},
	}
	status, body, err := f.postForm(ctx, tokenURL(f.authBaseURL), form, timeout)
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
		return &token, nil
	case status >= http.StatusInternalServerError:
		return nil, fmt.Errorf("%w: token endpoint returned status %d", errTransientPoll, status)
	default:
		return nil, fmt.Errorf("token endpoint returned unexpected status %d", status)
	}
}

func (f *deviceFlow) postForm(ctx context.Context, endpoint string, form url.Values, timeout time.Duration) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := f.client.Do(req)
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

// parseOAuthError returns the OAuth error a response body carries, or nil
// when the body is not an OAuth error response (RFC 6749 section 5.2).
func parseOAuthError(body []byte) *oauthError {
	var oauthErr oauthError
	if err := json.Unmarshal(body, &oauthErr); err != nil || !isOAuthErrorCode(oauthErr.Code) {
		return nil
	}
	return &oauthErr
}

// isOAuthErrorCode reports whether code is in the character set RFC 6749
// allows an error code: printable ASCII without the double quote or backslash.
func isOAuthErrorCode(code string) bool {
	for i := 0; i < len(code); i++ {
		if c := code[i]; c < ' ' || c > '~' || c == '"' || c == '\\' {
			return false
		}
	}
	return code != ""
}

// tokenStorage maps a token response to the credentials to save, the same
// way RefreshTokens maps the responses that follow it.
func (f *deviceFlow) tokenStorage(token *TokenResponse) *TokenStorage {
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
	var projects []string
	for _, id := range token.Projects {
		if id != "" {
			projects = append(projects, id)
		}
	}
	var expiresAt time.Time
	if token.ExpiresIn > 0 {
		expiresAt = f.now().Add(time.Duration(token.ExpiresIn) * time.Second)
	}

	return &TokenStorage{
		AccessToken:   token.AccessToken,
		RefreshToken:  token.RefreshToken,
		ExpiresAt:     expiresAt,
		OrgID:         token.OrgID,
		AccessScope:   accessScope,
		ProjectID:     projectID,
		Projects:      projects,
		ScopeRecorded: scopeRecorded,
		AuthBaseURL:   f.authBaseURL,
		OAuthClientID: f.clientID,
	}
}

// errRefreshTokenRejected means the auth server refused the refresh token
// with invalid_grant: it is revoked or expired and will never work again.
var errRefreshTokenRejected = errors.New("refresh token rejected")

// oauthErrorCode returns the error code of an OAuth error response body.
func oauthErrorCode(body []byte) string {
	var response struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &response)
	return response.Error
}

// RefreshTokens refreshes the access token using the refresh token
func RefreshTokens(ctx context.Context, tokens *TokenStorage) (*TokenStorage, error) {
	if tokens.RefreshToken == "" {
		return nil, fmt.Errorf("no refresh token available")
	}

	values := url.Values{}
	values.Set("grant_type", "refresh_token")
	values.Set("refresh_token", tokens.RefreshToken)
	values.Set("client_id", tokenOAuthClientID(tokens))
	if tokens.OrgID != "" {
		values.Set("org_id", tokens.OrgID)
	}

	// Make the token request manually to ensure client_id is included
	req, err := http.NewRequestWithContext(ctx, "POST", tokenURL(tokenAuthBaseURL(tokens)), strings.NewReader(values.Encode()))
	if err != nil {
		return nil, fmt.Errorf("failed to create refresh request: %w", err)
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	client := &http.Client{Timeout: tokenExchangeTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to send refresh request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		err := fmt.Errorf("refresh request failed with status %d: %s", resp.StatusCode, string(body))
		if resp.StatusCode == http.StatusBadRequest && oauthErrorCode(body) == "invalid_grant" {
			return nil, fmt.Errorf("%w: %w", errRefreshTokenRejected, err)
		}
		return nil, err
	}

	// Parse the response
	var tokenResponse map[string]interface{}
	if err := json.NewDecoder(resp.Body).Decode(&tokenResponse); err != nil {
		return nil, fmt.Errorf("failed to decode refresh response: %w", err)
	}

	// Create oauth2.Token from response for compatibility
	newToken := &oauth2.Token{}
	if accessToken, ok := tokenResponse["access_token"].(string); ok {
		newToken.AccessToken = accessToken
	}
	if refreshToken, ok := tokenResponse["refresh_token"].(string); ok {
		newToken.RefreshToken = refreshToken
	}
	if expiresIn, ok := tokenResponse["expires_in"].(float64); ok {
		newToken.Expiry = time.Now().Add(time.Duration(expiresIn) * time.Second)
	}
	// Add extra fields
	newToken = newToken.WithExtra(tokenResponse)

	orgID := tokens.OrgID
	if value, ok := tokenResponse["org_id"].(string); ok && value != "" {
		orgID = value
	}
	accessScope := tokens.AccessScope
	scopeRecorded := tokens.ScopeRecorded
	if value, ok := tokenResponse["access_scope"].(string); ok && value != "" {
		accessScope = value
		scopeRecorded = true
	}
	if accessScope == "" {
		accessScope = "organization"
	}
	projectID := tokens.ProjectID
	if value, ok := tokenResponse["project_id"].(string); ok {
		projectID = value
	}
	if accessScope == "organization" {
		projectID = ""
	}
	projects := tokens.Projects
	if value, ok := projectsFromResponse(tokenResponse["projects"]); ok {
		projects = value
	}

	return &TokenStorage{
		AccessToken:   newToken.AccessToken,
		RefreshToken:  newToken.RefreshToken,
		ExpiresAt:     newToken.Expiry,
		OrgID:         orgID,
		AccessScope:   accessScope,
		ProjectID:     projectID,
		Projects:      projects,
		ScopeRecorded: scopeRecorded,
		AuthBaseURL:   tokenAuthBaseURL(tokens),
		OAuthClientID: tokenOAuthClientID(tokens),
	}, nil
}

// projectsFromResponse reads the projects a token response limits the grant
// to. ok reports whether the response carried the field at all.
func projectsFromResponse(value interface{}) (projects []string, ok bool) {
	items, ok := value.([]interface{})
	if !ok {
		return nil, false
	}
	for _, item := range items {
		if id, isString := item.(string); isString && id != "" {
			projects = append(projects, id)
		}
	}
	return projects, true
}
