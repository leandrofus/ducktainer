package config

import (
	"crypto/subtle"
	"time"

	"ducktainer/internal/i18n"
)

// APIToken is a named API token limited to a set of scopes and, optionally,
// to some endpoints and containers. Only its hash is stored; the value is
// shown once, when it is created or rotated.
type APIToken struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Hash        string   `json:"hash"`
	Scopes      []string `json:"scopes"`
	// Endpoints limits the token to these endpoint names (empty: all).
	Endpoints []string `json:"endpoints,omitempty"`
	// Containers limits the token to containers whose name matches one of
	// these globs or that carry a label, written "label:key" or "label:key=value" (empty:
	// all).
	Containers []string `json:"containers,omitempty"`
	Created    int64    `json:"created"`
	// Expires is a unix time; 0 means it never expires.
	Expires int64 `json:"expires,omitempty"`
}

func (t APIToken) Expired(now time.Time) bool {
	return t.Expires != 0 && now.Unix() >= t.Expires
}

func cloneAPITokens(in []APIToken) []APIToken {
	out := make([]APIToken, len(in))
	for i, t := range in {
		t.Scopes = append([]string(nil), t.Scopes...)
		t.Endpoints = append([]string(nil), t.Endpoints...)
		t.Containers = append([]string(nil), t.Containers...)
		out[i] = t
	}
	return out
}

// FindAPIToken returns the unexpired scoped token matching t.
func (c *Config) FindAPIToken(t string) (APIToken, bool) {
	if t == "" {
		return APIToken{}, false
	}
	h := []byte(HashToken(t))
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, at := range c.APITokens {
		if subtle.ConstantTimeCompare(h, []byte(at.Hash)) == 1 {
			if at.Expired(time.Now()) {
				return APIToken{}, false
			}
			return cloneAPITokens([]APIToken{at})[0], true
		}
	}
	return APIToken{}, false
}

// AddAPIToken stores a new scoped token (call inside Update) and returns it
// along with its value in clear.
func (c *Config) AddAPIToken(at APIToken) (APIToken, string, error) {
	for _, o := range c.APITokens {
		if o.Name == at.Name {
			return at, "", i18n.Errorf("a token named %q already exists", at.Name)
		}
	}
	secret := NewToken()
	at.ID = NewToken()[:8]
	at.Hash = HashToken(secret)
	at.Created = time.Now().Unix()
	c.APITokens = append(c.APITokens, at)
	return at, secret, nil
}

// RotateAPIToken gives the token id a new value (call inside Update).
func (c *Config) RotateAPIToken(id string) (string, error) {
	for i := range c.APITokens {
		if c.APITokens[i].ID == id || c.APITokens[i].Name == id {
			secret := NewToken()
			c.APITokens[i].Hash = HashToken(secret)
			return secret, nil
		}
	}
	return "", i18n.Errorf("unknown token: %s", id)
}

// RevokeAPIToken deletes a scoped token by id or name (call inside Update).
func (c *Config) RevokeAPIToken(id string) error {
	for i := range c.APITokens {
		if c.APITokens[i].ID == id || c.APITokens[i].Name == id {
			c.APITokens = append(c.APITokens[:i], c.APITokens[i+1:]...)
			return nil
		}
	}
	return i18n.Errorf("unknown token: %s", id)
}
