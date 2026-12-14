package statestore

import (
	"context"
	"crypto/x509"
	"database/sql/driver"
	"fmt"
	"github.com/go-sql-driver/mysql"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDatabaseConnectionErrorClassificationAndRedaction(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{fmt.Errorf("내부 오류: %w", x509.UnknownAuthorityError{}), "발급자"},
		{x509.HostnameError{Host: "mock-secret"}, "이름"},
		{x509.CertificateInvalidError{}, "유효성"},
		{&mysql.MySQLError{Number: 1045, Message: "mock-secret"}, "1045"},
		{&mysql.MySQLError{Number: 1130, Message: "mock-secret"}, "1130"},
		{&mysql.MySQLError{Number: 1044, Message: "mock-secret"}, "1044"},
		{&mysql.MySQLError{Number: 1049, Message: "mock-secret"}, "1049"},
		{&mysql.MySQLError{Number: 2000, Message: "mock-secret"}, "2000"},
		{context.DeadlineExceeded, "제한시간"},
		{&net.OpError{Op: "dial", Net: "tcp", Err: fmt.Errorf("mock-secret")}, "네트워크"},
		{fmt.Errorf("mock-secret"), "추가 확인"},
	}
	for _, c := range cases {
		message := databaseConnectionError(c.err).Error()
		if !strings.Contains(message, c.want) || strings.Contains(message, "mock-secret") {
			t.Fatal("원인 분류 또는 비밀값 차단 오류")
		}
	}
}

func dbSettings() MariaDBSettings {
	return MariaDBSettings{Host: "database.invalid", Port: 3306, Database: DedicatedDatabase, Username: DedicatedUser, CredentialsFile: "not-created.private.json", MaxOpenConnections: 2, TimeoutSeconds: 10}
}
func TestMariaDBRejectsExistingServiceDatabaseBeforeConnecting(t *testing.T) {
	for _, db := range []string{"cinder", "nova", "neutron", "keystone", "glance", "mysql", "information_schema", ""} {
		s := dbSettings()
		s.Database = db
		if _, err := OpenMariaDB(context.Background(), s); err == nil || !strings.Contains(err.Error(), "전용") {
			t.Fatal("기존 서비스 DB 지정 차단 실패")
		}
	}
	for _, user := range []string{"root", "cinder", "nova", "admin", ""} {
		s := dbSettings()
		s.Username = user
		if _, err := OpenMariaDB(context.Background(), s); err == nil {
			t.Fatal("기존 계정 지정 차단 실패")
		}
	}
}
func TestMariaDBDriverDisablesUnsafeOptions(t *testing.T) {
	c, err := driverConfig(dbSettings(), DBSecret{Password: "mock-secret"})
	if err != nil {
		t.Fatal(err)
	}
	if c.DBName != DedicatedDatabase || c.MultiStatements || c.InterpolateParams || c.AllowAllFiles || c.AllowCleartextPasswords || c.AllowFallbackToPlaintext || c.TLSConfig != "true" {
		t.Fatal("드라이버 격리·TLS 기본값 오류")
	}
	s := dbSettings()
	s.AllowPlaintext = true
	c, err = driverConfig(s, DBSecret{Password: "mock-secret"})
	if err != nil || c.TLSConfig != "false" {
		t.Fatal("명시적 내부 평문 설정 오류")
	}
	if _, err := driverConfig(s, DBSecret{}); err == nil {
		t.Fatal("빈 비밀번호 허용")
	}
}
func TestVerifyDatabaseUsesSelectOnly(t *testing.T) {
	for _, name := range []driver.Value{DedicatedDatabase, "cinder", nil} {
		r := repository(t, sqlStep{kind: "query", contains: "SELECT DATABASE()", columns: []string{"DATABASE()"}, rows: [][]driver.Value{{name}}})
		err := verifyDatabase(context.Background(), r.db)
		if name == DedicatedDatabase {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil {
			t.Fatal("실제 선택 DB 불일치 허용")
		}
	}
}
func TestLoadMariaDBSettingsDefaultsAndBoundedPool(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "database.json")
	body := `{"host":"database.invalid","database":"volume_backup_manager","username":"volume_backup_manager","credentials_file":"mariadb.private.json"}`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadMariaDBSettings(path)
	if err != nil || s.Port != 3306 || s.MaxOpenConnections != 2 || s.AllowPlaintext || !filepath.IsAbs(s.CredentialsFile) {
		t.Fatalf("안전 기본값 오류: %v", err)
	}
	s.MaxOpenConnections = 100
	if s.Validate() == nil {
		t.Fatal("과도한 접속 풀 허용")
	}
}
func TestSchemaNamesOnlyDedicatedDatabase(t *testing.T) {
	// 실제 SQL 실행을 검증하는 시험은 아니며 수동 적용 파일의 대상 오지정만 탐지합니다.
	for _, line := range strings.Split(Schema, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "CREATE TABLE ") && !strings.HasPrefix(trimmed, "CREATE TABLE "+DedicatedDatabase+".") {
			t.Fatal("대상 DB가 빠진 DDL")
		}
	}
}
