package statestore

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func testPinnedCertificate(t *testing.T, expired bool) (tls.Certificate, *x509.Certificate, string) {
	t.Helper()
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	end := now.Add(time.Hour)
	if expired {
		end = now.Add(-time.Minute)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: end, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, e := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if e != nil {
		t.Fatal(e)
	}
	private, e := x509.MarshalECPrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	pair, e := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: private}))
	if e != nil {
		t.Fatal(e)
	}
	cert, e := x509.ParseCertificate(der)
	if e != nil {
		t.Fatal(e)
	}
	digest := sha256.Sum256(der)
	return pair, cert, hex.EncodeToString(digest[:])
}
func TestPinnedTLSHandshakeChecksActualCertificate(t *testing.T) {
	pair, _, pin := testPinnedCertificate(t, false)
	for _, match := range []bool{true, false} {
		expected := pin
		if !match {
			expected = strings.Repeat("0", 64)
		}
		s := dbSettings()
		s.TLSMode = "certificate-pin"
		s.CertificateSHA256 = expected
		driver, e := driverConfig(s, DBSecret{Password: "mock-secret"})
		if e != nil {
			t.Fatal(e)
		}
		if driver.TLS == nil || driver.TLS.VerifyConnection == nil || driver.TLS.MinVersion < tls.VersionTLS12 || driver.AllowFallbackToPlaintext {
			t.Fatal("필수 TLS 검사 또는 평문 차단 누락")
		}
		left, right := net.Pipe()
		left.SetDeadline(time.Now().Add(2 * time.Second))
		right.SetDeadline(time.Now().Add(2 * time.Second))
		client := tls.Client(left, driver.TLS)
		server := tls.Server(right, &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12})
		done := make(chan error, 1)
		go func() { done <- server.Handshake() }()
		e = client.Handshake()
		left.Close()
		right.Close()
		<-done
		if match && e != nil {
			t.Fatal(e)
		}
		if !match && !errors.Is(e, errCertificatePin) {
			t.Fatalf("잘못된 인증서 허용: %v", e)
		}
	}
}
func TestPinnedTLSRejectsExpiredAndWrongPurpose(t *testing.T) {
	_, cert, pin := testPinnedCertificate(t, true)
	s := dbSettings()
	s.TLSMode = "certificate-pin"
	s.CertificateSHA256 = pin
	c, e := databaseTLS(s)
	if e != nil {
		t.Fatal(e)
	}
	if !errors.Is(c.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}), errPinnedCertificate) {
		t.Fatal("만료 인증서 허용")
	}
	if !errors.Is(c.VerifyConnection(tls.ConnectionState{}), errCertificatePin) {
		t.Fatal("인증서 없는 연결 허용")
	}
	_, cert, pin = testPinnedCertificate(t, false)
	s.CertificateSHA256 = pin
	c, e = databaseTLS(s)
	if e != nil {
		t.Fatal(e)
	}
	cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	if !errors.Is(c.VerifyConnection(tls.ConnectionState{PeerCertificates: []*x509.Certificate{cert}}), errPinnedCertificate) {
		t.Fatal("서버 용도 아닌 인증서 허용")
	}
}
func TestPinnedTLSSettingsMustBeExplicitAndValid(t *testing.T) {
	for _, change := range []func(*MariaDBSettings){
		func(s *MariaDBSettings) { s.CertificateSHA256 = strings.Repeat("a", 64) },
		func(s *MariaDBSettings) { s.TLSMode = "certificate-pin" },
		func(s *MariaDBSettings) {
			s.TLSMode = "certificate-pin"
			s.CertificateSHA256 = strings.Repeat("a", 64)
			s.AllowPlaintext = true
		},
		func(s *MariaDBSettings) { s.TLSMode = "skip-verify" },
		func(s *MariaDBSettings) { s.TLSMode = "certificate-pin"; s.CertificateSHA256 = strings.Repeat("x", 64) },
	} {
		s := dbSettings()
		change(&s)
		if s.Validate() == nil {
			t.Fatal("잘못된 TLS 설정 허용")
		}
	}
}
