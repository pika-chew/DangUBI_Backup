package statestore

import (
	"context"
	"crypto/x509"
	"database/sql"
	"errors"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"io"
	"log"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"volume-backup-manager/internal/config"
)

// 전용 이름을 고정해 기존 OpenStack DB·서비스 계정의 오지정을 차단합니다.
const DedicatedDatabase = "volume_backup_manager"
const DedicatedUser = "volume_backup_manager"

type MariaDBSettings struct {
	Host               string `json:"host"`
	Port               int    `json:"port"`
	Database           string `json:"database"`
	Username           string `json:"username"`
	CredentialsFile    string `json:"credentials_file"`
	AllowPlaintext     bool   `json:"allow_plaintext"`
	MaxOpenConnections int    `json:"max_open_connections"`
	TimeoutSeconds     int    `json:"timeout_seconds"`
	TLSMode            string `json:"tls_mode,omitempty"`
	CertificateSHA256  string `json:"certificate_sha256,omitempty"`
}
type DBSecret struct {
	Password string `json:"password"`
}

func (DBSecret) String() string { return "DB 인증 정보 비공개" }

func (s MariaDBSettings) Validate() error {
	if _, err := databaseTLS(s); err != nil {
		return err
	}
	if s.Database != DedicatedDatabase || s.Username != DedicatedUser {
		return fmt.Errorf("관리기 전용 DB·계정만 사용할 수 있습니다")
	}
	if s.Host == "" || strings.TrimSpace(s.Host) != s.Host || strings.ContainsAny(s.Host, "/\\@?#\x00\r\n") || s.Port < 1 || s.Port > 65535 {
		return fmt.Errorf("DB 호스트 또는 포트가 올바르지 않습니다")
	}
	if s.CredentialsFile == "" || s.MaxOpenConnections < 1 || s.MaxOpenConnections > 4 || s.TimeoutSeconds < 1 || s.TimeoutSeconds > 60 {
		return fmt.Errorf("자격정보·연결 수·제한시간 설정을 확인하십시오")
	}
	return nil
}
func LoadMariaDBSettings(path string) (MariaDBSettings, error) {
	var s MariaDBSettings
	if err := config.ReadJSON(path, false, &s); err != nil {
		return s, err
	}
	if s.Port == 0 {
		s.Port = 3306
	}
	if s.MaxOpenConnections == 0 {
		s.MaxOpenConnections = 2
	}
	if s.TimeoutSeconds == 0 {
		s.TimeoutSeconds = 10
	}
	if err := s.Validate(); err != nil {
		return s, err
	}
	if !filepath.IsAbs(s.CredentialsFile) {
		base, err := filepath.Abs(filepath.Dir(path))
		if err != nil {
			return s, fmt.Errorf("DB 설정 기준 경로 오류")
		}
		s.CredentialsFile = filepath.Join(base, s.CredentialsFile)
	}
	return s, nil
}

func driverConfig(s MariaDBSettings, secret DBSecret) (*mysql.Config, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if secret.Password == "" {
		return nil, fmt.Errorf("DB 비밀번호가 비어 있습니다")
	}
	c := mysql.NewConfig()
	c.User = s.Username
	c.Passwd = secret.Password
	c.Net = "tcp"
	c.Addr = net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	c.DBName = DedicatedDatabase
	c.Timeout = time.Duration(s.TimeoutSeconds) * time.Second
	c.ReadTimeout = c.Timeout
	c.WriteTimeout = c.Timeout
	c.MultiStatements = false
	c.InterpolateParams = false
	c.AllowAllFiles = false
	c.AllowCleartextPasswords = false
	c.AllowFallbackToPlaintext = false
	c.RejectReadOnly = true
	c.Logger = log.New(io.Discard, "", 0)
	c.TLSConfig = "true"
	if s.AllowPlaintext {
		c.TLSConfig = "false"
	}
	if s.TLSMode == "certificate-pin" {
		value, err := databaseTLS(s)
		if err != nil {
			return nil, err
		}
		c.TLS = value
	}
	return c, nil
}

// OpenMariaDB는 접속·DB 선택만 검증하며 스키마·권한·테이블·데이터를 만들거나 변경하지 않습니다.
func OpenMariaDB(ctx context.Context, s MariaDBSettings) (*SQLStore, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	var secret DBSecret
	if err := config.ReadJSON(s.CredentialsFile, true, &secret); err != nil {
		return nil, err
	}
	c, err := driverConfig(s, secret)
	if err != nil {
		return nil, err
	}
	connector, err := mysql.NewConnector(c)
	if err != nil {
		return nil, fmt.Errorf("DB 드라이버 구성 실패")
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(s.MaxOpenConnections)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(5 * time.Minute)
	checkCtx, cancel := context.WithTimeout(ctx, time.Duration(s.TimeoutSeconds)*time.Second)
	defer cancel()
	if err := verifyDatabase(checkCtx, db); err != nil {
		db.Close()
		return nil, err
	}
	return newSQL(db)
}

func verifyDatabase(ctx context.Context, db *sql.DB) error {
	// 데이터베이스 이름 확인만 수행하며 세션의 기본 DB를 변경하는 USE는 실행하지 않습니다.
	var name sql.NullString
	if err := db.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&name); err != nil {
		return databaseConnectionError(err)
	}
	if !name.Valid || name.String != DedicatedDatabase {
		return fmt.Errorf("접속된 DB가 관리기 전용 DB와 다릅니다")
	}
	return nil
}

// 원본 오류의 주소·인증정보·SQL은 노출하지 않고 필요한 원인만 구분합니다.
func databaseConnectionError(err error) error {
	var unknown x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var certificate x509.CertificateInvalidError
	var database *mysql.MySQLError
	var network net.Error
	switch {
	case errors.Is(err, errCertificatePin):
		return fmt.Errorf("DB 인증서 지문이 승인값과 일치하지 않습니다. 자동 갱신하지 않습니다")
	case errors.Is(err, errPinnedCertificate):
		return fmt.Errorf("DB 지문 인증서의 유효기간 또는 서버 용도가 올바르지 않습니다")
	case errors.As(err, &unknown):
		return fmt.Errorf("DB TLS 인증서의 발급자를 신뢰할 수 없습니다. CA 신뢰 설정을 확인하십시오")
	case errors.As(err, &hostname):
		return fmt.Errorf("DB TLS 인증서 이름이 접속 주소와 일치하지 않습니다")
	case errors.As(err, &certificate):
		return fmt.Errorf("DB TLS 인증서 유효성 검증에 실패했습니다. 유효기간과 인증서 조건을 확인하십시오")
	case errors.As(err, &database):
		switch database.Number {
		case 1045:
			return fmt.Errorf("DB 인증이 거부됐습니다 (1045). 암호·접속 호스트·계정 TLS 조건을 확인하십시오")
		case 1130:
			return fmt.Errorf("DB 계정에 현재 접속 호스트가 허용되지 않았습니다 (1130)")
		case 1044:
			return fmt.Errorf("관리기 전용 DB 접근 권한이 없습니다 (1044)")
		case 1049:
			return fmt.Errorf("관리기 전용 DB가 접속 대상에 없습니다 (1049)")
		default:
			return fmt.Errorf("DB 서버가 접속 확인을 거부했습니다 (오류 코드 %d)", database.Number)
		}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return fmt.Errorf("DB 접속 확인이 취소되거나 제한시간을 초과했습니다")
	case errors.As(err, &network):
		return fmt.Errorf("DB 네트워크 연결에 실패했습니다. VIP·포트·연결 제한시간을 확인하십시오")
	default:
		return fmt.Errorf("관리기 전용 DB 접속 확인 실패: 인증·TLS 협상·연결 상태를 추가 확인해야 합니다")
	}
}
func (s *SQLStore) Close() error {
	if s.db.Close() != nil {
		return fmt.Errorf("DB 연결 종료 실패")
	}
	return nil
}
