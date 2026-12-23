package auth

import (
	"crypto/ecdsa"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// dpopAPIClient sends the SDK's requests with a DPoP-bound access token. It is
// the SDK's HTTP client, so it runs after the SDK's middleware: it sees each
// HTTP attempt, including retries, and the URL a request is finally sent to.
// Only requests to the API origin get the token and a new proof; requests the
// SDK sends directly to a browser VM get neither.
type dpopAPIClient struct {
	apiURL      *url.URL
	accessToken string
	key         *ecdsa.PrivateKey
	client      *http.Client
}

func newDPoPAPIClient(apiBaseURL, accessToken string, key *ecdsa.PrivateKey, transport http.RoundTripper) (*dpopAPIClient, error) {
	apiURL, err := url.Parse(apiBaseURL)
	if err != nil || apiURL.Hostname() == "" {
		return nil, errors.New("KERNEL_BASE_URL is not a valid URL")
	}
	if apiURL.Scheme != "https" && !(apiURL.Scheme == "http" && AllowLoopbackHTTPFromEnv() && isLoopbackHost(apiURL.Hostname())) {
		return nil, errors.New("KERNEL_BASE_URL must use https to send a DPoP-bound login")
	}
	if transport == nil {
		// The SDK's default: fail requests whose response headers never come.
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.ResponseHeaderTimeout = 10 * time.Minute
		if apiURL.Scheme == "http" {
			t.Proxy = nil
		}
		transport = t
	}
	return &dpopAPIClient{
		apiURL:      apiURL,
		accessToken: accessToken,
		key:         key,
		client: &http.Client{
			Transport: transport,
			// A redirect carries neither the token nor a proof.
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return errors.New("stopped after 10 redirects")
				}
				req.Header.Del("DPoP")
				if strings.HasPrefix(via[0].Header.Get("Authorization"), TokenTypeDPoP+" ") {
					req.Header.Del("Authorization")
				}
				return nil
			},
		},
	}, nil
}

// Do sends one HTTP attempt. When the API answers 401 with a DPoP
// use_dpop_nonce challenge and a new nonce, it sends the request once more
// with a new proof; a body that cannot be read again is not resent.
func (c *dpopAPIClient) Do(req *http.Request) (*http.Response, error) {
	if !sameOrigin(req.URL, c.apiURL) {
		return c.client.Do(req)
	}
	nonce := loadNonce(nonceRS, c.apiURL)
	for attempt := 0; ; attempt++ {
		signed, err := c.sign(req, nonce)
		if err != nil {
			return unauthenticated(req, err)
		}
		resp, err := c.client.Do(signed)
		if err != nil {
			return resp, err
		}
		if resp.Request != nil && !sameOrigin(resp.Request.URL, c.apiURL) {
			return resp, nil
		}
		fresh := storeNonce(nonceRS, c.apiURL, resp.Header)
		if attempt > 0 || !isNonceChallenge(resp) || fresh == "" || fresh == nonce {
			return resp, nil
		}
		nonce = fresh
		if req.Body != nil && req.Body != http.NoBody {
			if req.GetBody == nil {
				resp.Body.Close()
				return unauthenticated(req, errors.New("the API asked for a new DPoP nonce and this request's body cannot be sent again; run the command again"))
			}
			if req.Body, err = req.GetBody(); err != nil {
				resp.Body.Close()
				return unauthenticated(req, err)
			}
		}
		resp.Body.Close()
	}
}

// sign returns a copy of req with the access token and a new proof.
func (c *dpopAPIClient) sign(req *http.Request, nonce string) (*http.Request, error) {
	proof, err := dpopProof(c.key, req.Method, req.URL, nonce, c.accessToken)
	if err != nil {
		return nil, err
	}
	signed := req.Clone(req.Context())
	signed.Header.Set("Authorization", TokenTypeDPoP+" "+c.accessToken)
	signed.Header.Set("DPoP", proof)
	return signed, nil
}

// isNonceChallenge reports a 401 whose DPoP challenge is use_dpop_nonce.
func isNonceChallenge(resp *http.Response) bool {
	if resp.StatusCode != http.StatusUnauthorized {
		return false
	}
	for _, challenge := range resp.Header.Values("WWW-Authenticate") {
		scheme, params, _ := strings.Cut(strings.TrimSpace(challenge), " ")
		if strings.EqualFold(scheme, "DPoP") && strings.Contains(params, `error="use_dpop_nonce"`) {
			return true
		}
	}
	return false
}
