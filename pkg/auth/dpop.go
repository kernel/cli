package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pterm/pterm"
	"github.com/zalando/go-keyring"
)

// TokenTypeDPoP marks a saved login whose tokens are bound to a proof key
// (RFC 9449). Logins without it use Bearer tokens.
const TokenTypeDPoP = "DPoP"

// errDPoPKeyLost means the proof key a DPoP login is bound to is gone, so its
// tokens can never be used again.
var errDPoPKeyLost = errors.New("the signing key for this login is missing; run 'kernel login' to sign in again")

// newDPoPKey generates the P-256 key for one DPoP login.
func newDPoPKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
}

// dpopJWK is the public key as a JWK with its members in RFC 7638 order.
func dpopJWK(key *ecdsa.PrivateKey) map[string]string {
	pub, _ := key.PublicKey.ECDH()
	point := pub.Bytes() // 0x04 || X || Y
	return map[string]string{
		"crv": "P-256",
		"kty": "EC",
		"x":   base64.RawURLEncoding.EncodeToString(point[1:33]),
		"y":   base64.RawURLEncoding.EncodeToString(point[33:]),
	}
}

// dpopThumbprint is the RFC 7638 SHA-256 thumbprint of key. It names the key
// in storage.
func dpopThumbprint(key *ecdsa.PrivateKey) string {
	canonical, _ := json.Marshal(dpopJWK(key)) // map keys are sorted
	sum := sha256.Sum256(canonical)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// dpopProof signs a proof for one HTTP request (RFC 9449 section 4.2). Every
// call has a new jti. accessToken is empty at the token endpoint.
func dpopProof(key *ecdsa.PrivateKey, method string, target *url.URL, nonce, accessToken string) (string, error) {
	htu := url.URL{Scheme: target.Scheme, Host: target.Host, Path: target.Path, RawPath: target.RawPath}
	claims := jwt.MapClaims{
		"jti": rand.Text(),
		"htm": method,
		"htu": htu.String(),
		"iat": time.Now().Unix(),
	}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	if accessToken != "" {
		sum := sha256.Sum256([]byte(accessToken))
		claims["ath"] = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	token := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
	token.Header["typ"] = "dpop+jwt"
	token.Header["jwk"] = dpopJWK(key)
	return token.SignedString(key)
}

// dpopKeyStore keeps one login's key in the keychain, or in its own file only
// the owner can read on machines without one.
func dpopKeyStore(thumbprint string) secretStore {
	name := "dpop-key-" + thumbprint
	return secretStore{account: name, file: name, writeFile: writePrivateFile}
}

func saveDPoPKey(key *ecdsa.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := dpopKeyStore(dpopThumbprint(key)).save([]byte(base64.StdEncoding.EncodeToString(der))); err != nil {
		return fmt.Errorf("failed to save the login signing key: %w", err)
	}
	return nil
}

// Stored references become filenames. Only accept a SHA-256 JWK thumbprint.
func validKeyReference(id string) bool {
	if len(id) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return false
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(id)
	return err == nil && len(b) == sha256.Size
}

// loadDPoPKey returns the key a DPoP login names, or errDPoPKeyLost.
func loadDPoPKey(thumbprint string) (*ecdsa.PrivateKey, error) {
	if !validKeyReference(thumbprint) {
		return nil, errDPoPKeyLost
	}
	store := dpopKeyStore(thumbprint)
	for _, read := range []func() ([]byte, bool){
		store.readKeychain,
		func() ([]byte, bool) { data, err := store.readFile(); return data, err == nil },
	} {
		data, ok := read()
		if !ok {
			continue
		}
		der, err := base64.StdEncoding.DecodeString(string(data))
		if err != nil {
			continue
		}
		parsed, err := x509.ParsePKCS8PrivateKey(der)
		if key, isEC := parsed.(*ecdsa.PrivateKey); err == nil && isEC && key.Curve == elliptic.P256() && dpopThumbprint(key) == thumbprint {
			return key, nil
		}
	}
	return nil, errDPoPKeyLost
}

// KeyAvailable reports whether the login can sign requests: a Bearer login
// always can, and a DPoP login only while its key is stored.
func (t *TokenStorage) KeyAvailable() bool {
	if !t.IsDPoP() {
		return true
	}
	_, err := loadDPoPKey(t.DPoPKey)
	return err == nil
}

// deleteDPoPKey removes a login's key from both the keychain and the file.
func deleteDPoPKey(thumbprint string) {
	if !validKeyReference(thumbprint) {
		return
	}
	store := dpopKeyStore(thumbprint)
	if err := store.deleteFromKeychain(); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		pterm.Debug.Printfln("Could not delete a login signing key from the keychain: %v", err)
	}
	_ = store.deleteFile()
}

// writePrivateFile replaces the file at path with a new one only its owner
// can read.
func writePrivateFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Nonce spaces: the authorization server and the API issue separate nonces.
const (
	nonceAS = "as"
	nonceRS = "rs"
)

// dpopNonceLifetime is how long the servers accept a nonce they issued.
const dpopNonceLifetime = 5 * time.Minute

type savedNonce struct {
	Nonce   string    `json:"nonce"`
	SavedAt time.Time `json:"saved_at"`
}

// Serialize read-modify-write of the per-origin nonce cache within a command.
var nonceMu sync.Mutex

func nonceKey(space string, target *url.URL) string {
	return space + " " + strings.ToLower(origin(target))
}

func readNonces() (string, map[string]savedNonce) {
	nonces := map[string]savedNonce{}
	dir, err := getConfigDir()
	if err != nil {
		return "", nonces
	}
	path := filepath.Join(dir, "dpop-nonces")
	if data, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(data, &nonces) != nil || nonces == nil {
			return path, map[string]savedNonce{}
		}
	}
	return path, nonces
}

func loadNonce(space string, target *url.URL) string {
	nonceMu.Lock()
	defer nonceMu.Unlock()
	_, nonces := readNonces()
	saved := nonces[nonceKey(space, target)]
	if time.Since(saved.SavedAt) >= dpopNonceLifetime {
		return ""
	}
	return saved.Nonce
}

// Use the response nonce for the immediate retry even when saving it for
// the next command fails, or another process replaces it.
func storeNonce(space string, target *url.URL, header http.Header) string {
	nonce := header.Get("DPoP-Nonce")
	if nonce == "" || !isPrintableASCII(nonce) {
		return ""
	}
	nonceMu.Lock()
	defer nonceMu.Unlock()
	path, nonces := readNonces()
	if path == "" {
		return nonce
	}
	for key, saved := range nonces {
		if time.Since(saved.SavedAt) >= dpopNonceLifetime {
			delete(nonces, key)
		}
	}
	nonces[nonceKey(space, target)] = savedNonce{Nonce: nonce, SavedAt: time.Now().UTC()}
	data, _ := json.Marshal(nonces)
	if err := writePrivateFile(path, data); err != nil {
		pterm.Debug.Printfln("Could not save the DPoP nonce: %v", err)
	}
	return nonce
}

// postDPoPForm posts form to the token endpoint with a new proof, and once
// more with a new proof when the server answers use_dpop_nonce with a nonce
// (RFC 9449 section 8). That answer never consumes the grant.
func postDPoPForm(ctx context.Context, client *http.Client, key *ecdsa.PrivateKey, endpoint string, form url.Values) (int, []byte, error) {
	target, err := url.Parse(endpoint)
	if err != nil {
		return 0, nil, err
	}
	nonce := loadNonce(nonceAS, target)
	for attempt := 0; ; attempt++ {
		proof, err := dpopProof(key, http.MethodPost, target, nonce, "")
		if err != nil {
			return 0, nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("DPoP", proof)
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes))
		resp.Body.Close()
		if err != nil {
			return 0, nil, err
		}
		fresh := storeNonce(nonceAS, target, resp.Header)
		oauthErr := parseOAuthError(body)
		if attempt == 0 && resp.StatusCode == http.StatusBadRequest && oauthErr != nil && oauthErr.Code == "use_dpop_nonce" && fresh != "" && fresh != nonce {
			nonce = fresh
			continue
		}
		return resp.StatusCode, body, nil
	}
}

// Never save a bound login as Bearer, or a DPoP token without its key.
func checkDPoPTokenType(tokenType string, requested bool) error {
	bound := strings.EqualFold(tokenType, TokenTypeDPoP)
	if bound && !requested {
		return errors.New("authorization server returned a DPoP token without a signing key; no credentials were saved")
	}
	if requested && !bound {
		return errors.New("authorization server returned an unexpected token type instead of a DPoP-bound token; no credentials were saved")
	}
	return nil
}

// fetchDPoPSupport reads the issuer's metadata (RFC 8414) and reports whether
// it advertises ES256 DPoP proofs. Only the issuer's own well-known URL is
// read and nothing in the document is followed. A missing endpoint or no
// advertised ES256 support keeps the legacy Bearer flow.
func (c *DeviceAuthClient) fetchDPoPSupport(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, tokenExchangeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.authBaseURL+"/.well-known/oauth-authorization-server", nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return false, fmt.Errorf("failed to read authorization server metadata: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("authorization server metadata request failed with status %d", resp.StatusCode)
	}
	var metadata struct {
		Issuer string   `json:"issuer"`
		Algs   []string `json:"dpop_signing_alg_values_supported"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxOAuthResponseBytes)).Decode(&metadata); err != nil {
		return false, fmt.Errorf("failed to decode authorization server metadata: %w", err)
	}
	if metadata.Issuer != c.authBaseURL {
		return false, errors.New("authorization server metadata issuer mismatch")
	}
	return slices.Contains(metadata.Algs, "ES256"), nil
}
