package statestore

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

var errCertificatePin = errors.New("승인된 DB 인증서 지문 불일치")
var errPinnedCertificate = errors.New("DB 지문 인증서 유효성 오류")

func databaseTLS(s MariaDBSettings) (*tls.Config, error) {
	switch s.TLSMode {
	case "", "verify-full":
		if s.CertificateSHA256 != "" {
			return nil, fmt.Errorf("인증서 지문을 사용하려면 certificate-pin 모드를 명시해야 합니다")
		}
		if s.TLSMode == "verify-full" && s.AllowPlaintext {
			return nil, fmt.Errorf("TLS 검증 모드와 평문 허용을 함께 사용할 수 없습니다")
		}
		return nil, nil
	case "certificate-pin":
		if s.AllowPlaintext {
			return nil, fmt.Errorf("지문 검증과 평문 허용을 함께 사용할 수 없습니다")
		}
	default:
		return nil, fmt.Errorf("지원하지 않는 DB TLS 검증 모드입니다")
	}
	raw := strings.ReplaceAll(s.CertificateSHA256, ":", "")
	pin, err := hex.DecodeString(raw)
	if err != nil || len(pin) != sha256.Size {
		return nil, fmt.Errorf("SHA256 인증서 지문 32바이트가 필요합니다")
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		// CA·이름 검사 대신 아래 필수 콜백에서 승인된 인증서 전체 지문과 유효성을 검사합니다.
		// 이 설정을 콜백 없이 사용하거나 알 수 없는 지문을 자동 수용하지 않습니다.
		InsecureSkipVerify: true,
		VerifyConnection: func(connection tls.ConnectionState) error {
			if len(connection.PeerCertificates) == 0 {
				return errCertificatePin
			}
			certificate := connection.PeerCertificates[0]
			digest := sha256.Sum256(certificate.Raw)
			if subtle.ConstantTimeCompare(digest[:], pin) != 1 {
				return errCertificatePin
			}
			now := time.Now()
			if now.Before(certificate.NotBefore) || now.After(certificate.NotAfter) || len(certificate.UnhandledCriticalExtensions) > 0 {
				return errPinnedCertificate
			}
			if len(certificate.ExtKeyUsage) > 0 || len(certificate.UnknownExtKeyUsage) > 0 {
				server := false
				for _, usage := range certificate.ExtKeyUsage {
					if usage == x509.ExtKeyUsageServerAuth || usage == x509.ExtKeyUsageAny {
						server = true
					}
				}
				if !server {
					return errPinnedCertificate
				}
			}
			return nil
		},
	}, nil
}
