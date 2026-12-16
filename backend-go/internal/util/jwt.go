package util

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A compact JWT (HS256) implementation so the service has no external JWT
// dependency. Claim values follow the Java implementation: sub, role, type
// (access|refresh), exp, iat, iss.

type JWTClaims map[string]any

type JWTManager struct {
	Secret     []byte
	Issuer     string
	AccessTTL  time.Duration
	RefreshTTL time.Duration
}

func NewJWTManager(secret, issuer string, accessTTL, refreshTTL time.Duration) *JWTManager {
	return &JWTManager{Secret: []byte(secret), Issuer: issuer, AccessTTL: accessTTL, RefreshTTL: refreshTTL}
}

func (m *JWTManager) Sign(claims JWTClaims, subject string, ttl time.Duration) (string, error) {
	header := map[string]string{"alg": "HS256", "typ": "JWT"}
	now := time.Now()
	payload := map[string]any{}
	for k, v := range claims {
		payload[k] = v
	}
	payload["sub"] = subject
	payload["iss"] = m.Issuer
	payload["iat"] = now.Unix()
	payload["exp"] = now.Add(ttl).Unix()
	// A random JWT ID guarantees that two tokens issued in the same second
	// (for example an access/refresh rotation) are never byte-identical.
	payload["jti"] = RandomHex(16)

	hb, _ := json.Marshal(header)
	pb, _ := json.Marshal(payload)
	enc := base64.RawURLEncoding
	unsigned := enc.EncodeToString(hb) + "." + enc.EncodeToString(pb)
	mac := hmac.New(sha256.New, m.Secret)
	mac.Write([]byte(unsigned))
	sig := enc.EncodeToString(mac.Sum(nil))
	return unsigned + "." + sig, nil
}

func (m *JWTManager) Parse(token string) (JWTClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("invalid token format")
	}
	enc := base64.RawURLEncoding

	// Pin the algorithm before verifying the signature. Accepting the header's
	// alg value here would enable algorithm-confusion attacks.
	hb, err := enc.DecodeString(parts[0])
	if err != nil {
		return nil, errors.New("invalid token header")
	}
	var header struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(hb, &header); err != nil {
		return nil, errors.New("invalid token header")
	}
	if header.Alg != "HS256" {
		return nil, errors.New("unsupported token algorithm")
	}

	unsigned := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, m.Secret)
	mac.Write([]byte(unsigned))
	expected := enc.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(parts[2])) {
		return nil, errors.New("invalid token signature")
	}
	pb, err := enc.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims JWTClaims
	if err := json.Unmarshal(pb, &claims); err != nil {
		return nil, err
	}
	if ClaimString(claims, "iss") != m.Issuer {
		return nil, errors.New("invalid token issuer")
	}
	exp, ok := claims["exp"].(float64)
	if !ok || time.Now().Unix() > int64(exp) {
		return nil, errors.New("token expired")
	}
	return claims, nil
}

func (m *JWTManager) AccessToken(subject string, extra JWTClaims) (string, error) {
	c := JWTClaims{"type": "access"}
	for k, v := range extra {
		c[k] = v
	}
	return m.Sign(c, subject, m.AccessTTL)
}

func (m *JWTManager) RefreshToken(subject string, extra JWTClaims) (string, error) {
	c := JWTClaims{"type": "refresh"}
	for k, v := range extra {
		c[k] = v
	}
	return m.Sign(c, subject, m.RefreshTTL)
}

func ClaimString(c JWTClaims, key string) string {
	if v, ok := c[key]; ok {
		if s, ok := v.(string); ok {
			return s
		}
		return fmt.Sprint(v)
	}
	return ""
}

func ClaimInt(c JWTClaims, key string) int {
	if v, ok := c[key]; ok {
		switch n := v.(type) {
		case float64:
			return int(n)
		case int:
			return n
		case string:
			var i int
			fmt.Sscanf(n, "%d", &i)
			return i
		}
	}
	return 0
}
