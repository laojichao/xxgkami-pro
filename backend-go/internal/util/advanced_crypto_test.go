package util

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func TestStrictDERAcceptsOwnSignatures(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	msg := "hello-advanced-card"
	sig, err := SignECDSA(priv, msg)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyECDSA(&priv.PublicKey, msg, sig) {
		t.Fatal("own signature rejected")
	}
	if VerifyECDSA(&priv.PublicKey, msg+"x", sig) {
		t.Fatal("signature verified for different message")
	}
}

func TestStrictDERRejectsTrailingAndMalleableInput(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := SignECDSA(priv, "m")
	if err != nil {
		t.Fatal(err)
	}
	der, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		t.Fatal(err)
	}
	// Trailing garbage after the SEQUENCE must be rejected.
	if r, s, err := decodeECDSASignature(append(der, 0x00)); err == nil {
		t.Fatalf("trailing byte accepted: r=%v s=%v", r, s)
	}
	// Truncated input must be rejected.
	if _, _, err := decodeECDSASignature(der[:len(der)-2]); err == nil {
		t.Fatal("truncated signature accepted")
	}
	// Empty/garbage input must be rejected.
	if _, _, err := decodeECDSASignature([]byte{0x30, 0x00}); err == nil {
		t.Fatal("empty sequence accepted")
	}
}
