// Package storeiap verifies App Store and Google Play in-app purchases.
//
// Apple signs every StoreKit 2 transaction and App Store Server Notification as a
// JWS (ES256) whose x5c header carries the signing chain up to Apple Root CA - G3.
// The verifier pins that root, so a payload is trusted only when Apple signed it;
// no call to Apple is needed. Google Play purchases are verified by asking the
// Google Play Developer API with a service account (google.go).
package storeiap

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/ports/storepurchase"
	"math/big"
	"strings"
	"time"
)

//go:embed apple_root_ca_g3.pem
var appleRootCAG3PEM []byte

// appleRootCAG3SHA256 is the published SHA-256 fingerprint of Apple Root CA - G3
// (https://www.apple.com/certificateauthority/), checked when the embedded copy loads.
const appleRootCAG3SHA256 = "63343abfb89a6a03ebb57e9b3f5fa7be7c4f5c756f3017b3a8c488c3653e9179"

// Apple marks the certificates that may sign App Store payloads with these
// extensions: the leaf (Mac App Store and iTunes Store receipt signing) and the
// intermediate (Apple Worldwide Developer Relations).
var (
	appleLeafMarkerOID         = []int{1, 2, 840, 113635, 100, 6, 11, 1}
	appleIntermediateMarkerOID = []int{1, 2, 840, 113635, 100, 6, 2, 1}
)

// Port types and errors, re-exported for callers of this package.
type (
	AppleTransaction      = storepurchase.AppleTransaction
	AppleNotification     = storepurchase.AppleNotification
	AppleNotificationData = storepurchase.AppleNotificationData
)

// Apple transaction types.
const (
	AppleTypeAutoRenewable = storepurchase.AppleTypeAutoRenewable
	AppleTypeConsumable    = storepurchase.AppleTypeConsumable
)

var (
	// ErrInvalidSignature means the token is not a valid App Store signature.
	ErrInvalidSignature = storepurchase.ErrInvalidSignature
	// ErrMalformedPayload means the verified payload could not be decoded.
	ErrMalformedPayload = storepurchase.ErrMalformedPayload
)

// AppleVerifier checks App Store JWS payloads against a pinned root.
type AppleVerifier struct {
	roots *x509.CertPool
	now   func() time.Time
}

// NewAppleVerifier pins the embedded Apple Root CA - G3.
func NewAppleVerifier() (*AppleVerifier, error) {
	block, _ := pem.Decode(appleRootCAG3PEM)
	if block == nil {
		return nil, errors.New("storeiap: embedded Apple root is not PEM")
	}
	sum := sha256.Sum256(block.Bytes)
	if fmt.Sprintf("%x", sum[:]) != appleRootCAG3SHA256 {
		return nil, errors.New("storeiap: embedded Apple root fingerprint mismatch")
	}
	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("storeiap: parse Apple root: %w", err)
	}
	return NewAppleVerifierWithRoot(root, time.Now), nil
}

// NewAppleVerifierWithRoot pins another root. Tests use it with their own chain.
func NewAppleVerifierWithRoot(root *x509.Certificate, now func() time.Time) *AppleVerifier {
	pool := x509.NewCertPool()
	pool.AddCert(root)
	if now == nil {
		now = time.Now
	}
	return &AppleVerifier{roots: pool, now: now}
}

type jwsHeader struct {
	Alg string   `json:"alg"`
	X5C []string `json:"x5c"`
}

// Verify checks the signature and chain of a compact JWS and returns its payload.
//
// The chain is validated at the time the payload claims it was signed
// (`signedDate`), falling back to now, because Apple keeps old transactions
// valid after the leaf certificate that signed them has expired.
func (v *AppleVerifier) Verify(token string) ([]byte, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil, ErrMalformedPayload
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrMalformedPayload
	}
	var header jwsHeader
	if err = json.Unmarshal(headerBytes, &header); err != nil || header.Alg != "ES256" || len(header.X5C) < 2 {
		return nil, ErrMalformedPayload
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrMalformedPayload
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(signature) != 64 {
		return nil, ErrInvalidSignature
	}

	certs := make([]*x509.Certificate, 0, len(header.X5C))
	for _, encoded := range header.X5C {
		der, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if decodeErr != nil {
			return nil, ErrMalformedPayload
		}
		cert, parseErr := x509.ParseCertificate(der)
		if parseErr != nil {
			return nil, ErrMalformedPayload
		}
		certs = append(certs, cert)
	}
	leaf := certs[0]
	if !hasExtension(leaf, appleLeafMarkerOID) || !hasExtension(certs[1], appleIntermediateMarkerOID) {
		return nil, ErrInvalidSignature
	}
	intermediates := x509.NewCertPool()
	for _, cert := range certs[1:] {
		intermediates.AddCert(cert)
	}
	if _, err = leaf.Verify(x509.VerifyOptions{
		Roots:         v.roots,
		Intermediates: intermediates,
		CurrentTime:   signedAt(payload, v.now()),
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}); err != nil {
		return nil, ErrInvalidSignature
	}

	key, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		return nil, ErrInvalidSignature
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r := new(big.Int).SetBytes(signature[:32])
	s := new(big.Int).SetBytes(signature[32:])
	if !ecdsa.Verify(key, digest[:], r, s) {
		return nil, ErrInvalidSignature
	}
	return payload, nil
}

func hasExtension(cert *x509.Certificate, oid []int) bool {
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(oid) {
			return true
		}
	}
	return false
}

// signedAt reads `signedDate` (milliseconds) from a payload; now when absent or in the future.
func signedAt(payload []byte, now time.Time) time.Time {
	var claims struct {
		SignedDate int64 `json:"signedDate"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.SignedDate <= 0 {
		return now
	}
	signed := time.UnixMilli(claims.SignedDate)
	if signed.After(now) {
		return now
	}
	return signed
}

// VerifyTransaction verifies and decodes a signed transaction (Transaction.jwsRepresentation
// on the device, signedTransactionInfo in notifications).
func (v *AppleVerifier) VerifyTransaction(token string) (*AppleTransaction, error) {
	payload, err := v.Verify(token)
	if err != nil {
		return nil, err
	}
	var transaction AppleTransaction
	if err = json.Unmarshal(payload, &transaction); err != nil || transaction.TransactionID == "" || transaction.ProductID == "" {
		return nil, ErrMalformedPayload
	}
	return &transaction, nil
}

// VerifyNotification verifies and decodes a notification's signedPayload.
func (v *AppleVerifier) VerifyNotification(signedPayload string) (*AppleNotification, error) {
	payload, err := v.Verify(signedPayload)
	if err != nil {
		return nil, err
	}
	var notification AppleNotification
	if err = json.Unmarshal(payload, &notification); err != nil || notification.NotificationType == "" {
		return nil, ErrMalformedPayload
	}
	return &notification, nil
}
