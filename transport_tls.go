package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"net"
	"sync"
	"time"
)

// A relay behind an HTTPS proxy never needs the website's private key.
// The device trusts one relay identity from its setup file, scoped to this
// connection. Nothing is installed in the OS or the browser trust store.
const transportKey = "transport.key"

func newRelayIdentity(now time.Time) (public, private string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	root := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "wt-scrcpy relay"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.AddDate(10, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage:    x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, root, root, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	secret, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(der), string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})), nil
}

func relayIdentity(public string) (*x509.Certificate, error) {
	invalid := errors.New("invalid relay identity in device setup")
	der, err := base64.StdEncoding.Strict().DecodeString(public)
	if err != nil {
		return nil, invalid
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil || !cert.IsCA || !cert.MaxPathLenZero || cert.CheckSignatureFrom(cert) != nil {
		return nil, invalid
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return nil, errors.New("relay identity is outside its validity period, check system clocks and setup")
	}
	return cert, nil
}

// WebTransport accepts short-lived ECDSA leaves by SHA-256 hash. Publish
// the successor before switching so a prepared page and an in-flight
// handshake can straddle a rotation. Only new connections see a change.
type pinnedTransport struct {
	host          string
	issuer        *tls.Certificate // nil for a USB gateway without a device leg
	mu            sync.Mutex
	current, next *tls.Certificate
}

func (p *pinnedTransport) leaf(now time.Time) (*tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	leaf := &x509.Certificate{
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(13 * 24 * time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(p.host); ip != nil {
		leaf.IPAddresses = []net.IP{ip}
	} else {
		leaf.DNSNames = []string{p.host}
	}
	parent, signer := leaf, any(key)
	if p.issuer != nil {
		parent, signer = p.issuer.Leaf, p.issuer.PrivateKey
		if !now.Before(parent.NotAfter) || now.Before(parent.NotBefore) {
			return nil, errors.New("relay identity is outside its validity period")
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, parent, &key.PublicKey, signer)
	if err != nil {
		return nil, err
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: parsed}, nil
}

func (p *pinnedTransport) pair(now time.Time) (*tls.Certificate, *tls.Certificate, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Rotate with a day in hand for clock skew. The web client can
	// prepare the public configuration up to 30 seconds before dialing.
	if p.current != nil && !now.Before(p.current.Leaf.NotAfter.Add(-24*time.Hour)) {
		p.current, p.next = p.next, nil
	}
	if p.current == nil || !now.Before(p.current.Leaf.NotAfter.Add(-24*time.Hour)) || now.Before(p.current.Leaf.NotBefore) {
		fresh, err := p.leaf(now)
		if err != nil {
			return nil, nil, err
		}
		p.current, p.next = fresh, nil
	}
	if p.next == nil && !now.Before(p.current.Leaf.NotAfter.Add(-25*time.Hour)) {
		next, err := p.leaf(now)
		if err != nil {
			return nil, nil, err
		}
		p.next = next
	}
	return p.current, p.next, nil
}

func (p *pinnedTransport) certificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	cert, _, err := p.pair(time.Now())
	return cert, err
}

func (p *pinnedTransport) hashes(now time.Time) ([]string, error) {
	if p == nil {
		return nil, nil
	}
	leaf, next, err := p.pair(now)
	if err != nil {
		return nil, err
	}
	hash := func(c *tls.Certificate) string {
		h := sha256.Sum256(c.Certificate[0])
		return base64.StdEncoding.EncodeToString(h[:])
	}
	pins := []string{hash(leaf)}
	if next != nil {
		pins = append(pins, hash(next))
	}
	return pins, nil
}
