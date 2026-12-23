package storeiap

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"
)

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCert(t *testing.T, name string, parent *testCA, isCA bool, marker []int, notAfter time.Time) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-48 * time.Hour),
		NotAfter:              notAfter,
		BasicConstraintsValid: true,
		IsCA:                  isCA,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	if marker != nil {
		template.ExtraExtensions = []pkix.Extension{{Id: marker, Value: []byte{0x05, 0x00}}}
	}
	signerCert, signerKey := template, key
	if parent != nil {
		signerCert, signerKey = parent.cert, parent.key
	}
	der, err := x509.CreateCertificate(rand.Reader, template, signerCert, &key.PublicKey, signerKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{cert: cert, key: key}
}

type testChain struct {
	root, intermediate, leaf *testCA
}

func newTestChain(t *testing.T) testChain {
	t.Helper()
	far := time.Now().Add(365 * 24 * time.Hour)
	root := newTestCert(t, "Test Root", nil, true, nil, far)
	intermediate := newTestCert(t, "Test WWDR", root, true, appleIntermediateMarkerOID, far)
	leaf := newTestCert(t, "Test Store Signing", intermediate, false, appleLeafMarkerOID, far)
	return testChain{root: root, intermediate: intermediate, leaf: leaf}
}

func signTestJWS(t *testing.T, signer *testCA, chain []*x509.Certificate, payload any) string {
	t.Helper()
	x5c := make([]string, 0, len(chain))
	for _, cert := range chain {
		x5c = append(x5c, base64.StdEncoding.EncodeToString(cert.Raw))
	}
	header, _ := json.Marshal(map[string]any{"alg": "ES256", "x5c": x5c})
	body, _ := json.Marshal(payload)
	signingInput := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, signer.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func (c testChain) sign(t *testing.T, payload any) string {
	return signTestJWS(t, c.leaf, []*x509.Certificate{c.leaf.cert, c.intermediate.cert, c.root.cert}, payload)
}

func TestEmbeddedAppleRootLoads(t *testing.T) {
	if _, err := NewAppleVerifier(); err != nil {
		t.Fatalf("embedded Apple root: %v", err)
	}
}

func TestAppleVerifierAcceptsChainToPinnedRoot(t *testing.T) {
	chain := newTestChain(t)
	verifier := NewAppleVerifierWithRoot(chain.root.cert, nil)
	token := chain.sign(t, map[string]any{
		"transactionId": "2000000123", "productId": "pro.month", "bundleId": "com.example",
		"type": AppleTypeAutoRenewable, "signedDate": time.Now().UnixMilli(),
	})
	transaction, err := verifier.VerifyTransaction(token)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if transaction.TransactionID != "2000000123" || transaction.ProductID != "pro.month" {
		t.Fatalf("decoded %+v", transaction)
	}
}

func TestAppleVerifierRejectsForgeries(t *testing.T) {
	chain := newTestChain(t)
	other := newTestChain(t)
	verifier := NewAppleVerifierWithRoot(chain.root.cert, nil)
	payload := map[string]any{"transactionId": "1", "productId": "p"}

	valid := chain.sign(t, payload)
	parts := strings.Split(valid, ".")
	tamperedBody, _ := json.Marshal(map[string]any{"transactionId": "2", "productId": "p"})
	tampered := parts[0] + "." + base64.RawURLEncoding.EncodeToString(tamperedBody) + "." + parts[2]

	noMarker := newTestCert(t, "Plain leaf", chain.intermediate, false, nil, time.Now().Add(time.Hour))
	cases := map[string]string{
		"tampered payload":     tampered,
		"another root":         other.sign(t, payload),
		"leaf without marker":  signTestJWS(t, noMarker, []*x509.Certificate{noMarker.cert, chain.intermediate.cert}, payload),
		"signed by wrong key":  signTestJWS(t, other.leaf, []*x509.Certificate{chain.leaf.cert, chain.intermediate.cert}, payload),
		"intermediate missing": signTestJWS(t, chain.leaf, []*x509.Certificate{chain.leaf.cert}, payload),
		"not a JWS":            "abc",
	}
	for name, token := range cases {
		if _, err := verifier.Verify(token); err == nil {
			t.Fatalf("%s: expected rejection", name)
		}
	}
	if _, err := verifier.Verify(cases["not a JWS"]); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("malformed: got %v", err)
	}
}

func TestAppleVerifierChecksChainAtSignedDate(t *testing.T) {
	far := time.Now().Add(365 * 24 * time.Hour)
	root := newTestCert(t, "Root", nil, true, nil, far)
	intermediate := newTestCert(t, "WWDR", root, true, appleIntermediateMarkerOID, far)
	shortLived := newTestCert(t, "Leaf", intermediate, false, appleLeafMarkerOID, time.Now().Add(-time.Hour))
	chain := []*x509.Certificate{shortLived.cert, intermediate.cert, root.cert}
	verifier := NewAppleVerifierWithRoot(root.cert, nil)

	// Signed while the leaf was valid: still accepted after it expired.
	old := signTestJWS(t, shortLived, chain, map[string]any{"transactionId": "1", "productId": "p", "signedDate": time.Now().Add(-24 * time.Hour).UnixMilli()})
	if _, err := verifier.Verify(old); err != nil {
		t.Fatalf("old transaction: %v", err)
	}
	// Claims to be signed now, after the leaf expired: refused.
	recent := signTestJWS(t, shortLived, chain, map[string]any{"transactionId": "1", "productId": "p", "signedDate": time.Now().UnixMilli()})
	if _, err := verifier.Verify(recent); err == nil {
		t.Fatal("expected a payload signed after the leaf expired to be refused")
	}
}

func TestAppleNotificationDecodes(t *testing.T) {
	chain := newTestChain(t)
	verifier := NewAppleVerifierWithRoot(chain.root.cert, nil)
	token := chain.sign(t, map[string]any{
		"notificationType": "DID_RENEW",
		"notificationUUID": "u-1",
		"data":             map[string]any{"bundleId": "com.example", "environment": "Sandbox", "signedTransactionInfo": "x.y.z"},
	})
	notification, err := verifier.VerifyNotification(token)
	if err != nil {
		t.Fatal(err)
	}
	if notification.NotificationType != "DID_RENEW" || notification.Data.BundleID != "com.example" || notification.Data.SignedTransactionInfo != "x.y.z" {
		t.Fatalf("decoded %+v", notification)
	}
}
