package main

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/restartcheck"
	"volume-backup-manager/internal/servicecontrol"
	"volume-backup-manager/internal/statestore"
)

type settings struct {
	Endpoints   []string `json:"endpoints"`
	CA          string   `json:"ca_file"`
	Certificate string   `json:"certificate_file"`
	Key         string   `json:"key_file"`
	Databases   []string `json:"database_settings"`
}

func run() error {
	if os.Geteuid() == 0 {
		return fmt.Errorf("pika1 계정으로 실행하십시오")
	}
	path := flag.String("settings", "", "운영 검증 설정")
	flag.Parse()
	if *path == "" || flag.NArg() != 0 {
		return fmt.Errorf("사용법: backup-jenkins-restart-check --settings <파일>")
	}
	var s settings
	if err := config.ReadJSON(*path, false, &s); err != nil {
		return err
	}
	if len(s.Databases) != 3 {
		return fmt.Errorf("서로 다른 DB 접속 설정 3개가 필요합니다")
	}
	base, err := filepath.Abs(filepath.Dir(*path))
	if err != nil {
		return fmt.Errorf("설정 경로 오류")
	}
	resolve := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(base, p)
	}
	info, err := os.Lstat(resolve(s.Key))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("클라이언트 개인키는 일반 파일이며 권한 0600이어야 합니다")
	}
	ca, err := os.ReadFile(resolve(s.CA))
	if err != nil {
		return fmt.Errorf("etcd CA 읽기 실패")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return fmt.Errorf("etcd CA 형식 오류")
	}
	pair, err := tls.LoadX509KeyPair(resolve(s.Certificate), resolve(s.Key))
	if err != nil {
		return fmt.Errorf("etcd 클라이언트 인증서 읽기 실패")
	}
	a, err := leadership.NewEtcd(leadership.EtcdOptions{Endpoints: s.Endpoints, NodeID: "os-ctl1-restart-validation-A", TTLSeconds: 15, RequestTimeout: 5 * time.Second, TLS: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}})
	if err != nil {
		return err
	}
	defer a.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	stores := []*statestore.SQLStore{}
	defer func() {
		for _, store := range stores {
			store.Close()
		}
	}()
	readers := []restartcheck.Reader{}
	seen := map[string]bool{}
	for _, p := range s.Databases {
		db, err := statestore.LoadMariaDBSettings(resolve(p))
		if err != nil {
			return err
		}
		if seen[db.Host] {
			return fmt.Errorf("DB 호스트가 중복됐습니다")
		}
		seen[db.Host] = true
		if db.TLSMode != "certificate-pin" || db.AllowPlaintext {
			return fmt.Errorf("이번 검증은 승인 지문의 직접 DB TLS 연결만 허용합니다")
		}
		store, err := statestore.OpenMariaDB(ctx, db)
		if err != nil {
			return err
		}
		stores = append(stores, store)
		readers = append(readers, store)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return fmt.Errorf("시험 식별자 생성 실패")
	}
	second, err := leadership.NewEtcd(leadership.EtcdOptions{Endpoints: s.Endpoints, NodeID: "os-ctl1-restart-validation-B", TTLSeconds: 15, RequestTimeout: 5 * time.Second, TLS: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}})
	if err != nil {
		return err
	}
	defer second.Close()
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	runner := servicecontrol.SSHRunner{Destination: "ubuntu@10.20.0.130", IdentityFile: filepath.Join(home, "volume-backup-manager-coordinator/ssh/id_ed25519"), KnownHostsFile: filepath.Join(home, "volume-backup-manager-coordinator/ssh/known_hosts")}
	report, err := restartcheck.Run(ctx, a, second, func(authority leadership.Authority, g leadership.Grant) (restartcheck.Store, error) {
		return stores[0].WithAuthority(ctx, authority, g)
	}, readers, runner, hex.EncodeToString(nonce[:]))
	if err != nil {
		if report.JobID != "" {
			encoder := json.NewEncoder(os.Stdout)
			encoder.SetIndent("", "  ")
			_ = encoder.Encode(report)
		}
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(report)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "운영 검증 중단:", err)
		fmt.Fprintln(os.Stderr, "실제 Jenkins 종료 시험입니다. 출력의 정상 재개 및 오류시 재개 결과를 확인하십시오. 실패하면 자동 재실행하지 마십시오. 동결·백업은 수행하지 않습니다.")
		os.Exit(1)
	}
}
