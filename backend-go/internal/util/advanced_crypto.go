package util

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/argon2"
)

// KeyManager owns the AES/ECDSA/pepper keys used for advanced card encryption.
// Files are generated on first start, mirroring KeyManagerService.java.
type KeyManager struct {
	AESKey  []byte
	ECCPub  *ecdsa.PublicKey
	ECCPriv *ecdsa.PrivateKey
	Pepper  []byte
}

func LoadOrCreateKeyManager(dir string) (*KeyManager, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	km := &KeyManager{}

	aesPath := filepath.Join(dir, "aes.key")
	if data, err := os.ReadFile(aesPath); err == nil {
		key, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
		if decodeErr != nil || len(key) != 32 {
			return nil, fmt.Errorf("invalid AES key file %s: expected base64-encoded 32 bytes", aesPath)
		}
		km.AESKey = key
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read AES key file %s: %w", aesPath, err)
	} else {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		km.AESKey = key
		if err := os.WriteFile(aesPath, []byte(base64.StdEncoding.EncodeToString(key)), 0o600); err != nil {
			return nil, err
		}
	}

	privPath := filepath.Join(dir, "ecc_priv.key")
	pubPath := filepath.Join(dir, "ecc_pub.key")
	if data, err := os.ReadFile(privPath); err == nil {
		der := data
		if block, _ := pem.Decode(data); block != nil {
			der = block.Bytes
		} else if decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data))); decErr == nil {
			// Java KeyManagerService stored PKCS#8 keys as Base64 text.
			der = decoded
		}
		key, parseErr := x509.ParsePKCS8PrivateKey(der)
		if parseErr != nil {
			return nil, fmt.Errorf("invalid ECDSA private key file %s: %w", privPath, parseErr)
		}
		ec, ok := key.(*ecdsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("invalid ECDSA private key file %s: unexpected key type %T", privPath, key)
		}
		km.ECCPriv = ec
		km.ECCPub = &ec.PublicKey
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read ECDSA private key file %s: %w", privPath, err)
	} else {
		key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
		if err != nil {
			return nil, err
		}
		der, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(privPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
			return nil, err
		}
		pubDER, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(pubPath, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}), 0o644); err != nil {
			return nil, err
		}
		km.ECCPriv = key
		km.ECCPub = &key.PublicKey
	}

	pepperPath := filepath.Join(dir, "pepper.key")
	if data, err := os.ReadFile(pepperPath); err == nil {
		pepper := strings.TrimSpace(string(data))
		if pepper == "" {
			return nil, fmt.Errorf("invalid pepper key file %s: file is empty", pepperPath)
		}
		km.Pepper = []byte(pepper)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read pepper key file %s: %w", pepperPath, err)
	} else {
		km.Pepper = []byte(RandomHex(32))
		if err := os.WriteFile(pepperPath, km.Pepper, 0o600); err != nil {
			return nil, err
		}
	}
	return km, nil
}

// argon2Sem caps concurrent Argon2id work. Each derivation uses ~64 MiB and is
// reachable from public card-verification endpoints, so unbounded concurrency
// would let a small number of requests exhaust server memory.
var argon2Sem = make(chan struct{}, 2)

// Argon2Hash derives a 32-byte key using Argon2id, matching the Java params
// (iterations=3, memory=65536 KiB, parallelism=1, 32-byte output).
func Argon2Hash(input, salt []byte) []byte {
	argon2Sem <- struct{}{}
	defer func() { <-argon2Sem }()
	return argon2.IDKey(input, salt, 3, 65536, 1, 32)
}

// EncryptGCM encrypts plaintext and returns (cipherBase64, ivBase64).
func EncryptGCM(key, plaintext []byte) (string, string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return "", "", err
	}
	ciphertext := gcm.Seal(nil, iv, plaintext, nil)
	return base64.StdEncoding.EncodeToString(ciphertext), base64.StdEncoding.EncodeToString(iv), nil
}

func DecryptGCM(key []byte, cipherB64, ivB64 string) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	iv, err := base64.StdEncoding.DecodeString(ivB64)
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(cipherB64)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, iv, data, nil)
}

// SignECDSA signs the UTF-8 message with SHA-384 / ECDSA P-384.
func SignECDSA(priv *ecdsa.PrivateKey, message string) (string, error) {
	digest := sha512.Sum384([]byte(message))
	r, s, err := ecdsa.Sign(rand.Reader, priv, digest[:])
	if err != nil {
		return "", err
	}
	der, err := encodeECDSASignature(r, s)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(der), nil
}

func VerifyECDSA(pub *ecdsa.PublicKey, message, sigB64 string) bool {
	der, err := base64.StdEncoding.DecodeString(sigB64)
	if err != nil {
		return false
	}
	r, s, err := decodeECDSASignature(der)
	if err != nil {
		return false
	}
	digest := sha512.Sum384([]byte(message))
	return ecdsa.Verify(pub, digest[:], r, s)
}

// encodeECDSASignature produces an ASN.1 DER sequence r||s.
func encodeECDSASignature(r, s *big.Int) ([]byte, error) {
	return asn1MarshalSignature(r.Bytes(), s.Bytes())
}

// asn1MarshalSignature is a tiny DER encoder that avoids importing encoding/asn1
// in multiple files.
func asn1MarshalSignature(r, s []byte) ([]byte, error) {
	encInt := func(b []byte) []byte {
		if len(b) > 0 && b[0]&0x80 != 0 {
			b = append([]byte{0}, b...)
		}
		return append([]byte{0x02, byte(len(b))}, b...)
	}
	body := append(encInt(r), encInt(s)...)
	return append([]byte{0x30, byte(len(body))}, body...), nil
}

func decodeECDSASignature(der []byte) (r, s *big.Int, err error) {
	// Strict DER: a single SEQUENCE of exactly two INTEGERs with no trailing
	// bytes. Multi-byte lengths are honored; any surplus data is rejected so
	// malleated/concatenated signatures cannot verify.
	var outer asn1.RawValue
	rest, err := asn1.Unmarshal(der, &outer)
	if err != nil || outer.Class != asn1.ClassUniversal || outer.Tag != asn1.TagSequence {
		return nil, nil, errors.New("invalid DER signature")
	}
	if len(rest) != 0 {
		return nil, nil, errors.New("trailing data after DER signature")
	}
	inner := outer.Bytes
	var ri, si asn1.RawValue
	rest, err = asn1.Unmarshal(inner, &ri)
	if err != nil || ri.Class != asn1.ClassUniversal || ri.Tag != asn1.TagInteger {
		return nil, nil, errors.New("invalid INTEGER r")
	}
	rest2, err := asn1.Unmarshal(rest, &si)
	if err != nil || si.Class != asn1.ClassUniversal || si.Tag != asn1.TagInteger {
		return nil, nil, errors.New("invalid INTEGER s")
	}
	if len(rest2) != 0 {
		return nil, nil, errors.New("trailing data inside DER signature")
	}
	return new(big.Int).SetBytes(ri.Bytes), new(big.Int).SetBytes(si.Bytes), nil
}

// AdvancedCardPayload is encrypted into advanced card keys.
type AdvancedCardPayload struct {
	CardID     string `json:"cardId"`
	ExpireTime int64  `json:"expireTime"`
	TotalCount int    `json:"totalCount"`
	Nonce      string `json:"nonce"`
}

// BuildAdvancedCardKey returns cardKey, cardHash.
func (km *KeyManager) BuildAdvancedCardKey(payload AdvancedCardPayload) (string, string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", "", err
	}
	cipherB64, ivB64, err := EncryptGCM(km.AESKey, raw)
	if err != nil {
		return "", "", err
	}
	sig, err := SignECDSA(km.ECCPriv, ivB64+"."+cipherB64)
	if err != nil {
		return "", "", err
	}
	cardKey := fmt.Sprintf("%s$%s$%s", ivB64, cipherB64, sig)
	hash := fmt.Sprintf("%x", Argon2Hash([]byte(payload.CardID), km.Pepper))
	return cardKey, hash, nil
}

// ParseAdvancedCardKey verifies signature and decrypts an advanced card key.
func (km *KeyManager) ParseAdvancedCardKey(cardKey string) (AdvancedCardPayload, string, error) {
	var payload AdvancedCardPayload
	parts := strings.Split(strings.ReplaceAll(cardKey, " ", "+"), "$")
	if len(parts) != 3 {
		return payload, "", errors.New("Invalid card format")
	}
	if !VerifyECDSA(km.ECCPub, parts[0]+"."+parts[1], parts[2]) {
		return payload, "", errors.New("卡密签名验证失败，可能已被篡改")
	}
	plain, err := DecryptGCM(km.AESKey, parts[1], parts[0])
	if err != nil {
		return payload, "", errors.New("卡密解密失败")
	}
	if err := json.Unmarshal(plain, &payload); err != nil {
		return payload, "", errors.New("卡密数据格式错误")
	}
	hash := fmt.Sprintf("%x", Argon2Hash([]byte(payload.CardID), km.Pepper))
	return payload, hash, nil
}
