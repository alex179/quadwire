package quadwire

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// VertexAuth configures Google Cloud Vertex AI regional routing and OAuth2
// Service Account token minting using only the Go standard library.
type VertexAuth struct {
	ProjectID       string
	Location        string
	CredentialsJSON []byte
	TokenURL        string // optional override (defaults to credentials token_uri or https://oauth2.googleapis.com/token)
	AccessToken     string // optional static bearer token
}

type vertexServiceAccount struct {
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
	ProjectID   string `json:"project_id"`
}

type vertexTokenProvider struct {
	mu      sync.Mutex
	sa      vertexServiceAccount
	rsaKey  *rsa.PrivateKey
	token   string
	expiry  time.Time
	tokURL  string
	static  string
	client  *http.Client
}

func newVertexTokenProvider(auth *VertexAuth) (*vertexTokenProvider, error) {
	if auth == nil {
		return nil, nil
	}
	p := &vertexTokenProvider{
		tokURL: strings.TrimSpace(auth.TokenURL),
		static: strings.TrimSpace(auth.AccessToken),
		client: &http.Client{Timeout: 10 * time.Second},
	}
	if len(auth.CredentialsJSON) > 0 {
		if err := json.Unmarshal(auth.CredentialsJSON, &p.sa); err != nil {
			return nil, err
		}
		if p.tokURL == "" {
			p.tokURL = p.sa.TokenURI
		}
		if p.sa.PrivateKey != "" {
			block, _ := pem.Decode([]byte(p.sa.PrivateKey))
			if block == nil {
				return nil, errors.New("quadwire: invalid vertex service account PEM private_key")
			}
			if keyAny, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
				if rk, ok := keyAny.(*rsa.PrivateKey); ok {
					p.rsaKey = rk
				}
			}
			if p.rsaKey == nil {
				rk, err := x509.ParsePKCS1PrivateKey(block.Bytes)
				if err != nil {
					return nil, err
				}
				p.rsaKey = rk
			}
		}
	}
	if p.tokURL == "" {
		p.tokURL = "https://oauth2.googleapis.com/token"
	}
	return p, nil
}

func (p *vertexTokenProvider) bearer(ctx context.Context, now time.Time) (string, error) {
	if p == nil {
		return "", nil
	}
	if p.static != "" {
		return p.static, nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.token != "" && now.Add(60*time.Second).Before(p.expiry) {
		return p.token, nil
	}
	if p.rsaKey == nil || p.sa.ClientEmail == "" {
		return "", errors.New("quadwire: vertex credentials missing client_email or private_key")
	}

	hdrB64 := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(struct {
		Iss   string `json:"iss"`
		Scope string `json:"scope"`
		Aud   string `json:"aud"`
		Iat   int64  `json:"iat"`
		Exp   int64  `json:"exp"`
	}{
		Iss:   p.sa.ClientEmail,
		Scope: "https://www.googleapis.com/auth/cloud-platform",
		Aud:   p.tokURL,
		Iat:   now.Unix(),
		Exp:   now.Add(time.Hour).Unix(),
	})
	signingInput := hdrB64 + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.rsaKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	jwt := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)

	form := url.Values{
		"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion":  {jwt},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := p.client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var tokResp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
	}
	if err := json.NewDecoder(res.Body).Decode(&tokResp); err != nil {
		return "", err
	}
	if res.StatusCode >= 400 || tokResp.AccessToken == "" {
		msg := tokResp.ErrorDesc
		if msg == "" {
			msg = tokResp.Error
		}
		return "", errors.New("quadwire: vertex token exchange failed: " + msg)
	}
	ttl := tokResp.ExpiresIn
	if ttl <= 0 {
		ttl = 3600
	}
	p.token = tokResp.AccessToken
	p.expiry = now.Add(time.Duration(ttl) * time.Second)
	return p.token, nil
}

func vertexPublisherURL(base, proto, model, project, location string, stream bool) string {
	trimmed := strings.TrimRight(base, "/")
	if location == "" {
		location = "us-central1"
	}
	if project == "" {
		project = "default"
	}
	publisher := "google"
	action := ":generateContent"
	if stream {
		action = ":streamGenerateContent?alt=sse"
	}
	if proto == PAnthropic {
		publisher = "anthropic"
		if stream {
			action = ":streamRawPredict"
		} else {
			action = ":rawPredict"
		}
	}
	if model == "" {
		model = "gemini-2.5-flash"
	}
	return trimmed + "/v1/projects/" + url.PathEscape(project) +
		"/locations/" + url.PathEscape(location) +
		"/publishers/" + publisher +
		"/models/" + url.PathEscape(model) + action
}

// buildVertexAnthropic adjusts an Anthropic JSON request body for Vertex AI's
// rawPredict endpoint ("anthropic_version":"vertex-2023-10-16" and omitting "model").
func buildVertexAnthropic(body []byte) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return body
	}
	delete(m, "model")
	m["anthropic_version"] = json.RawMessage(`"vertex-2023-10-16"`)
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return bytes.TrimSpace(out)
}
