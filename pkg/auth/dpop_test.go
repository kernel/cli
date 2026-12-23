package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	kernel "github.com/kernel/kernel-go-sdk"
	"github.com/kernel/kernel-go-sdk/lib/browserrouting"
	"github.com/kernel/kernel-go-sdk/lib/credentials"
	"github.com/kernel/kernel-go-sdk/option"
	"github.com/zalando/go-keyring"
)

type checkedProof struct {
	jti, jkt, nonce, ath string
}

// verifyProof checks a proof the way the server does and returns its claims.
func verifyProof(t *testing.T, r *http.Request, scheme string) checkedProof {
	t.Helper()
	proofs := r.Header.Values("DPoP")
	if len(proofs) != 1 {
		t.Errorf("%s %s has %d DPoP headers", r.Method, r.URL.Path, len(proofs))
		return checkedProof{}
	}
	var jwk map[string]string
	token, err := jwt.Parse(proofs[0], func(token *jwt.Token) (any, error) {
		raw, _ := json.Marshal(token.Header["jwk"])
		if err := json.Unmarshal(raw, &jwk); err != nil || jwk["kty"] != "EC" || jwk["crv"] != "P-256" || jwk["d"] != "" {
			return nil, errors.New("bad jwk")
		}
		x, _ := base64.RawURLEncoding.DecodeString(jwk["x"])
		y, _ := base64.RawURLEncoding.DecodeString(jwk["y"])
		return &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}, nil
	}, jwt.WithValidMethods([]string{"ES256"}))
	if err != nil || token.Header["typ"] != "dpop+jwt" {
		t.Errorf("invalid proof or type: %v", err)
		return checkedProof{}
	}
	claims := token.Claims.(jwt.MapClaims)
	if want := scheme + "://" + r.Host + r.URL.EscapedPath(); claims["htm"] != r.Method || claims["htu"] != want {
		t.Errorf("proof htm/htu = %v %v, want %s %s", claims["htm"], claims["htu"], r.Method, want)
	}
	if iat, _ := claims["iat"].(float64); time.Since(time.Unix(int64(iat), 0)).Abs() > time.Minute {
		t.Errorf("proof iat = %v", claims["iat"])
	}
	canonical, _ := json.Marshal(jwk)
	sum := sha256.Sum256(canonical)
	str := func(name string) string { s, _ := claims[name].(string); return s }
	return checkedProof{jti: str("jti"), jkt: base64.RawURLEncoding.EncodeToString(sum[:]), nonce: str("nonce"), ath: str("ath")}
}

func athOf(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// dpopAuthServer is an authorization server that advertises ES256 DPoP and
// requires a nonce at the token endpoint.
type dpopAuthServer struct {
	*httptest.Server
	advertise bool
	tokenType string

	mu      sync.Mutex
	proofs  []checkedProof
	forms   []url.Values
	nonce   int
	answers []string // "pending" or a token suffix after the nonce challenge
}

func newDPoPAuthServer(t *testing.T, answers ...string) *dpopAuthServer {
	s := &dpopAuthServer{advertise: true, tokenType: "DPoP", answers: answers}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		metadata := map[string]any{"issuer": s.URL}
		if s.advertise {
			metadata["dpop_signing_alg_values_supported"] = []string{"ES256"}
		}
		_ = json.NewEncoder(w).Encode(metadata)
	})
	mux.HandleFunc("POST /device_authorization", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Header.Get("DPoP") != "" || len(r.PostForm) != 1 {
			t.Errorf("device authorization request carries DPoP data: %v", r.PostForm)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"device_code": testDeviceCode, "user_code": testUserCode, "expires_in": 600, "interval": 5,
			"verification_uri": s.URL + "/oauth/device",
		})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		s.mu.Lock()
		defer s.mu.Unlock()
		s.forms = append(s.forms, r.PostForm)
		w.Header().Set("Content-Type", "application/json")
		if !s.advertise {
			if r.Header.Get("DPoP") != "" {
				t.Errorf("Bearer login sent a DPoP proof")
			}
		} else {
			proof := verifyProof(t, r, "http")
			s.proofs = append(s.proofs, proof)
			current := "nonce-" + string(rune('a'+s.nonce))
			if proof.nonce != current {
				s.nonce++
				w.Header().Set("DPoP-Nonce", "nonce-"+string(rune('a'+s.nonce)))
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"use_dpop_nonce"}`))
				return
			}
		}
		if len(s.answers) == 0 {
			t.Errorf("unscripted token request")
			w.WriteHeader(http.StatusTeapot)
			return
		}
		answer := s.answers[0]
		s.answers = s.answers[1:]
		if answer == "pending" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at-" + answer, "refresh_token": "rt-" + answer, "token_type": s.tokenType,
			"expires_in": 600, "org_id": "org_1", "access_scope": "organization",
		})
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func TestDPoPDeviceLoginSignsEachPoll(t *testing.T) {
	storageFixture(t)
	server := newDPoPAuthServer(t, "pending", "1")
	flow := newTestFlow(t, server.URL)

	tokens, err := flow.run(context.Background())
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
	// The nonce challenge is answered at once, not after another interval.
	assertSleeps(t, flow.clock.sleeps, 5, 5)
	if len(server.proofs) != 3 || server.proofs[0].nonce != "" || server.proofs[1].nonce != "nonce-b" || server.proofs[2].nonce != "nonce-b" {
		t.Fatalf("proofs = %+v, want a challenge then two polls with its nonce", server.proofs)
	}
	seen := map[string]bool{}
	for i, proof := range server.proofs {
		if seen[proof.jti] || proof.jkt != tokens.DPoPKey || proof.ath != "" {
			t.Fatalf("proof %d = %+v, want a new jti from key %s without ath", i, proof, tokens.DPoPKey)
		}
		seen[proof.jti] = true
		if server.forms[i].Get("device_code") != testDeviceCode || server.forms[i].Has("dpop_jkt") {
			t.Fatalf("poll %d form = %v", i, server.forms[i])
		}
	}
	if tokens.TokenType != TokenTypeDPoP || tokens.AccessToken != "at-1" {
		t.Fatalf("tokens = %+v", tokens)
	}

	if err := SaveTokens(tokens); err != nil {
		t.Fatal(err)
	}
	if _, err := loadDPoPKey(tokens.DPoPKey); err != nil {
		t.Fatalf("key not stored: %v", err)
	}
	stored, _ := keyring.Get(KeyringService, KeyringUser)
	if !strings.Contains(stored, tokens.DPoPKey) || strings.Contains(stored, `"d"`) || strings.Contains(stored, "PRIVATE") {
		t.Fatalf("saved login = %s, want only the key reference", stored)
	}
	// The nonce outlives the process.
	if got := loadNonce(nonceAS, mustParseURL(t, server.URL+"/token")); got != "nonce-b" {
		t.Fatalf("saved nonce = %q", got)
	}
}

func TestDPoPDeviceLoginRefusesBearerTokens(t *testing.T) {
	storageFixture(t)
	saveLogin(t)
	server := newDPoPAuthServer(t, "1")
	server.tokenType = "Bearer"
	flow := newTestFlow(t, server.URL)

	if _, err := flow.run(context.Background()); err == nil || !strings.Contains(err.Error(), "instead of a DPoP-bound token") {
		t.Fatalf("run() error = %v, want a refused downgrade", err)
	}
	requireLoginUntouched(t)
}

func TestDeviceLoginWithoutAdvertisedDPoPStaysBearer(t *testing.T) {
	storageFixture(t)
	server := newDPoPAuthServer(t, "1")
	server.advertise, server.tokenType = false, "Bearer"
	tokens, err := newTestFlow(t, server.URL).run(context.Background())
	if err != nil || tokens.IsDPoP() || tokens.DPoPKey != "" {
		t.Fatalf("run() = %+v, %v, want a Bearer login", tokens, err)
	}

	// Metadata for another issuer cannot be trusted for either flow.
	other := newDPoPAuthServer(t, "1")
	other.advertise = false
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"issuer":"https://elsewhere.example","dpop_signing_alg_values_supported":["ES256"]}`))
	})
	mux.Handle("/", other.Config.Handler)
	other.Config.Handler = mux
	if _, err := newTestFlow(t, other.URL).Start(t.Context()); err == nil || !strings.Contains(err.Error(), "issuer mismatch") {
		t.Fatalf("Start() error = %v, want an issuer mismatch", err)
	}
}

func saveDPoPLogin(t *testing.T, authBaseURL string, expiresAt time.Time) (*TokenStorage, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := newDPoPKey()
	if err != nil {
		t.Fatal(err)
	}
	tokens := &TokenStorage{
		AccessToken: "at-0", RefreshToken: "rt-0", ExpiresAt: expiresAt, AuthBaseURL: authBaseURL,
		OAuthClientID: "client-id", TokenType: TokenTypeDPoP, DPoPKey: dpopThumbprint(key), dpopKey: key,
	}
	if err := SaveTokens(tokens); err != nil {
		t.Fatal(err)
	}
	return tokens, key
}

func TestDPoPRefreshUsesSavedKeyAndNonce(t *testing.T) {
	t.Setenv("KERNEL_AUTH_ALLOW_LOOPBACK_HTTP", "true")
	storageFixture(t)
	server := newDPoPAuthServer(t, "2")
	saved, _ := saveDPoPLogin(t, server.URL, time.Now().Add(-time.Hour))

	refreshed, err := refreshStoredTokens(context.Background())
	if err != nil {
		t.Fatalf("refreshStoredTokens() error = %v", err)
	}
	if len(server.proofs) != 2 || server.proofs[1].nonce != "nonce-b" || server.proofs[0].jti == server.proofs[1].jti {
		t.Fatalf("proofs = %+v, want one nonce retry with a new proof", server.proofs)
	}
	for _, proof := range server.proofs {
		if proof.jkt != saved.DPoPKey {
			t.Fatalf("refresh signed with %s, want the login key %s", proof.jkt, saved.DPoPKey)
		}
	}
	loaded, _ := LoadTokens()
	if refreshed.RefreshToken != "rt-2" || loaded.RefreshToken != "rt-2" || !loaded.IsDPoP() || loaded.DPoPKey != saved.DPoPKey {
		t.Fatalf("saved login = %+v", loaded)
	}

	// A refresh answered with a Bearer token is refused and nothing changes.
	server.answers, server.tokenType = []string{"3"}, "Bearer"
	if err := SaveTokens(&TokenStorage{AccessToken: "at-2", RefreshToken: "rt-2", AuthBaseURL: server.URL, TokenType: TokenTypeDPoP, DPoPKey: saved.DPoPKey}); err != nil {
		t.Fatal(err)
	}
	if _, err := refreshStoredTokens(context.Background()); err == nil || !strings.Contains(err.Error(), "DPoP-bound") {
		t.Fatalf("refresh error = %v, want a refused downgrade", err)
	}
	if loaded, _ := LoadTokens(); loaded.RefreshToken != "rt-2" {
		t.Fatalf("saved login = %+v", loaded)
	}
}

func TestBearerLoginRefreshNeverSendsProof(t *testing.T) {
	storageFixture(t)
	server := newDPoPAuthServer(t, "1")
	server.advertise = false // fails the test if a proof is sent
	if err := SaveTokens(&TokenStorage{AccessToken: "at-0", RefreshToken: "rt-0", AuthBaseURL: server.URL}); err != nil {
		t.Fatal(err)
	}
	if _, err := refreshStoredTokens(t.Context()); err == nil {
		t.Fatal("accepted a DPoP token without a key")
	}
	server.answers, server.tokenType = []string{"2"}, "Bearer"
	refreshed, err := refreshStoredTokens(context.Background())
	if err != nil || refreshed.IsDPoP() {
		t.Fatalf("refresh = %+v, %v, want the Bearer login kept", refreshed, err)
	}
}

func TestDPoPKeyLifecycle(t *testing.T) {
	storageFixture(t)
	first, _ := saveDPoPLogin(t, "https://auth.example", time.Now().Add(time.Hour))

	// A failed save keeps the current login and its key, and drops the new key.
	setKeyring = func(string, string, string) error { return errors.New("keychain refused") }
	writeLogin := loginStore.writeFile
	loginStore.writeFile = func(string, []byte) error { return errors.New("disk full") }
	key, _ := newDPoPKey()
	err := SaveTokens(&TokenStorage{AccessToken: "new", TokenType: TokenTypeDPoP, DPoPKey: dpopThumbprint(key), dpopKey: key})
	loginStore.writeFile = writeLogin
	if err == nil {
		t.Fatal("SaveTokens() succeeded without anywhere to save the login")
	}
	if _, err := loadDPoPKey(dpopThumbprint(key)); err == nil {
		t.Fatal("the failed login's key was kept")
	}
	if loaded, _ := LoadTokens(); loaded.AccessToken != "at-0" || !loaded.KeyAvailable() {
		t.Fatalf("saved login = %+v, want the first one with its key", loaded)
	}

	// Without a keychain the key goes to its own file only the owner reads,
	// and replacing the login removes the previous key from the keychain.
	second, _ := saveDPoPLogin(t, "https://auth.example", time.Now().Add(time.Hour))
	if _, err := loadDPoPKey(first.DPoPKey); err == nil {
		t.Fatal("the replaced login's key was kept")
	}
	configDir, _ := getConfigDir()
	keyFile := filepath.Join(configDir, "dpop-key-"+second.DPoPKey)
	if info, err := os.Stat(keyFile); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("key file = %v, %v, want mode 0600", info, err)
	}
	if data, _ := os.ReadFile(credentialsFile(t)); strings.Contains(string(data), "PRIVATE") || !strings.Contains(string(data), second.DPoPKey) {
		t.Fatalf("credentials file = %s", data)
	}

	// Logout removes the key from the file as well as the keychain.
	setKeyring = keyring.Set
	if err := DeleteTokens(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keyFile); !os.IsNotExist(err) {
		t.Fatalf("key file after logout: %v", err)
	}

	// A Bearer login replacing a DPoP one removes its key.
	third, _ := saveDPoPLogin(t, "https://auth.example", time.Now().Add(time.Hour))
	saveLogin(t)
	if _, err := loadDPoPKey(third.DPoPKey); err == nil {
		t.Fatal("the key of the replaced DPoP login was kept")
	}
}

func TestDPoPKeyLossRequiresLogin(t *testing.T) {
	storageFixture(t)
	t.Setenv("KERNEL_API_KEY", "")
	t.Setenv(credentials.EnvFederationRuleID, "")
	server := newDPoPAuthServer(t)
	saved, _ := saveDPoPLogin(t, server.URL, time.Now().Add(time.Hour))
	deleteDPoPKey(saved.DPoPKey)

	if _, err := GetAuthenticatedClient(); !errors.Is(err, errDPoPKeyLost) {
		t.Fatalf("GetAuthenticatedClient() error = %v, want the lost key", err)
	}
	if err := SaveTokens(&TokenStorage{AccessToken: "at-0", RefreshToken: "rt-0", ExpiresAt: time.Now().Add(-time.Hour), AuthBaseURL: server.URL, TokenType: TokenTypeDPoP, DPoPKey: saved.DPoPKey}); err != nil {
		t.Fatal(err)
	}
	if _, err := GetAuthenticatedClient(); !errors.Is(err, errDPoPKeyLost) || len(server.forms) != 0 {
		t.Fatalf("GetAuthenticatedClient() error = %v after %d refreshes, want the lost key and none", err, len(server.forms))
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

type apiAttempt struct {
	proof          checkedProof
	authorization  string
	idempotencyKey string
	body           string
}

func TestDPoPAPIRequestsThroughSDK(t *testing.T) {
	storageFixture(t)
	key, _ := newDPoPKey()
	var mu sync.Mutex
	var attempts []apiAttempt
	var vmHeaders []http.Header
	vm := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		vmHeaders = append(vmHeaders, r.Header.Clone())
		w.Header().Set("DPoP-Nonce", "not-an-api-nonce")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer vm.Close()
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, vm.URL+"/elsewhere", http.StatusTemporaryRedirect)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		attempts = append(attempts, apiAttempt{verifyProof(t, r, "https"), r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key"), string(body)})
		w.Header().Set("Content-Type", "application/json")
		switch len(attempts) {
		case 1:
			w.Header().Set("Retry-After-Ms", "1")
			w.WriteHeader(http.StatusInternalServerError)
		case 2:
			w.Header().Set("DPoP-Nonce", "rs-1")
			w.Header().Set("WWW-Authenticate", `DPoP algs="ES256", error="use_dpop_nonce", resource_metadata="x"`)
			w.WriteHeader(http.StatusUnauthorized)
		default:
			w.Header().Set("DPoP-Nonce", "rs-2")
			_, _ = w.Write([]byte(`{"session_id":"s_1"}`))
		}
	}))
	defer api.Close()

	newClient := func() *kernel.Client {
		doer, err := newDPoPAPIClient(api.URL, "at-1", key, api.Client().Transport)
		if err != nil {
			t.Fatal(err)
		}
		client := kernel.NewClient(option.WithBaseURL(api.URL), option.WithHTTPClient(doer), option.WithMaxRetries(2))
		return &client
	}
	client := newClient()
	if _, err := client.Browsers.New(context.Background(), kernel.BrowserNewParams{Name: kernel.String("b")}); err != nil {
		t.Fatalf("Browsers.New() error = %v", err)
	}
	if len(attempts) != 3 {
		t.Fatalf("attempts = %d, want a 5xx retry and a nonce retry", len(attempts))
	}
	seen := map[string]bool{}
	for i, a := range attempts {
		if a.authorization != "DPoP at-1" || a.proof.ath != athOf("at-1") || a.proof.jkt != dpopThumbprint(key) || seen[a.proof.jti] {
			t.Fatalf("attempt %d = %+v, want the bound token with a new proof", i, a)
		}
		seen[a.proof.jti] = true
		if a.idempotencyKey == "" || a.idempotencyKey != attempts[0].idempotencyKey || a.body != attempts[0].body || !strings.Contains(a.body, `"name":"b"`) {
			t.Fatalf("attempt %d = %+v, want the first attempt's Idempotency-Key and body", i, a)
		}
	}
	if attempts[0].proof.nonce != "" || attempts[1].proof.nonce != "" || attempts[2].proof.nonce != "rs-1" {
		t.Fatalf("nonces = %q %q %q", attempts[0].proof.nonce, attempts[1].proof.nonce, attempts[2].proof.nonce)
	}

	// The next process starts with the latest nonce from the API, while the
	// authorization server's nonce space stays separate.
	attempts = nil
	if _, err := newClient().Browsers.New(context.Background(), kernel.BrowserNewParams{}); err != nil {
		t.Fatal(err)
	}
	if attempts[0].proof.nonce != "rs-2" || loadNonce(nonceAS, mustParseURL(t, api.URL)) != "" {
		t.Fatalf("nonce = %q, want the one saved from the last response", attempts[0].proof.nonce)
	}

	// Requests the SDK sends directly to a browser VM, and redirects, carry
	// neither the token nor a proof.
	client.BrowserRouteCache.Store(browserrouting.Route{SessionID: "s_1", BaseURL: vm.URL, JWT: "vm-jwt"})
	if _, err := client.Browsers.Process.Exec(context.Background(), "s_1", kernel.BrowserProcessExecParams{Command: "true"}); err != nil {
		t.Fatalf("routed request error = %v", err)
	}
	doer, _ := newDPoPAPIClient(api.URL, "at-1", key, api.Client().Transport)
	req, _ := http.NewRequest(http.MethodGet, api.URL+"/redirect", nil)
	resp, err := doer.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := loadNonce(nonceRS, mustParseURL(t, api.URL)); got != "rs-2" {
		t.Fatalf("unexpected API nonce after redirect: %q", got)
	}
	if len(vmHeaders) != 2 {
		t.Fatalf("browser VM requests = %d, want 2", len(vmHeaders))
	}
	for _, h := range vmHeaders {
		if h.Get("DPoP") != "" || strings.Contains(h.Get("Authorization"), "at-1") {
			t.Fatalf("browser VM received credentials: %v", h)
		}
	}
}

func TestDPoPNonceRetryDoesNotReplayUnreadableBody(t *testing.T) {
	storageFixture(t)
	key, _ := newDPoPKey()
	requests := 0
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("DPoP-Nonce", "rs-1")
		w.Header().Set("WWW-Authenticate", `DPoP error="use_dpop_nonce"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer api.Close()
	doer, _ := newDPoPAPIClient(api.URL, "at-1", key, api.Client().Transport)
	req, _ := http.NewRequest(http.MethodPost, api.URL+"/deployments", io.NopCloser(strings.NewReader("stream")))
	if _, err := doer.Do(req); err == nil || !strings.Contains(err.Error(), "run the command again") || requests != 1 {
		t.Fatalf("Do() error = %v after %d requests, want one request and an actionable error", err, requests)
	}
	if loadNonce(nonceRS, mustParseURL(t, api.URL)) != "rs-1" {
		t.Fatal("the challenge nonce was not saved for the next command")
	}
}

func TestDPoPDiscoveryDoesNotDowngradeOnErrors(t *testing.T) {
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("unexpected login without successful discovery")
				}
				w.WriteHeader(status)
			}))
			defer server.Close()
			if _, err := newTestFlow(t, server.URL).Start(t.Context()); err == nil || !strings.Contains(err.Error(), "metadata") {
				t.Fatalf("expected discovery error, got %v", err)
			}
		})
	}
}

func TestDPoPIndependentLoginKeys(t *testing.T) {
	storageFixture(t)
	server := newDPoPAuthServer(t, "one", "two")
	flow := newTestFlow(t, server.URL)
	first, err := flow.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	second, err := flow.Start(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	a, err := first.Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b, err := second.Wait(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if a.DPoPKey == b.DPoPKey {
		t.Fatal("two logins shared a signing key")
	}
}

func TestDPoPChallengeDoesNotDependOnNonceFile(t *testing.T) {
	storageFixture(t)
	dir, err := getConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "dpop-nonces"), 0700); err != nil {
		t.Fatal(err)
	}
	server := newDPoPAuthServer(t, "one")
	if _, err := newTestFlow(t, server.URL).run(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestDPoPKeyReferenceCannotNameAnotherFile(t *testing.T) {
	storageFixture(t)
	setKeyring = func(string, string, string) error { return errors.New("no keychain") }
	saveLogin(t)
	deleteDPoPKey("abc/../credentials")
	requireLoginUntouched(t)
}

func TestDPoPAPIClientSigns429Retry(t *testing.T) {
	storageFixture(t)
	t.Setenv("KERNEL_API_KEY", "")
	t.Setenv(credentials.EnvFederationRuleID, "")
	t.Setenv("KERNEL_AUTH_ALLOW_LOOPBACK_HTTP", "true")
	saved, _ := saveDPoPLogin(t, "https://auth.example.test", time.Now().Add(time.Hour))
	var attempts []apiAttempt
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		attempts = append(attempts, apiAttempt{verifyProof(t, r, "http"), r.Header.Get("Authorization"), r.Header.Get("Idempotency-Key"), string(body)})
		w.Header().Set("Content-Type", "application/json")
		if len(attempts) == 1 {
			w.Header().Set("Retry-After-Ms", "1")
			w.Header().Set("DPoP-Nonce", "next")
			w.WriteHeader(429)
			return
		}
		_, _ = w.Write([]byte(`{"id":"task_1"}`))
	}))
	defer api.Close()
	t.Setenv("KERNEL_BASE_URL", api.URL)
	client, err := GetAuthenticatedClient(option.WithMaxRetries(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.Tasks.New(t.Context(), kernel.TaskNewParams{Description: "retry"}); err != nil {
		t.Fatal(err)
	}
	if len(attempts) != 2 {
		t.Fatalf("got %d attempts, want 2", len(attempts))
	}
	a, b := attempts[0], attempts[1]
	if a.idempotencyKey == "" || a.idempotencyKey != b.idempotencyKey || a.body != b.body || b.proof.nonce != "next" || a.proof.jti == b.proof.jti || b.proof.jkt != saved.DPoPKey || b.authorization != "DPoP "+saved.AccessToken {
		t.Fatal("retry must preserve key and body, signing a new proof with the latest nonce")
	}
}
