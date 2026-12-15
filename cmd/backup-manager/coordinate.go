package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	"volume-backup-manager/internal/backupworker"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/config"
	"volume-backup-manager/internal/coordinator"
	"volume-backup-manager/internal/jobmanager"
	"volume-backup-manager/internal/leadership"
	"volume-backup-manager/internal/openstackauth"
	"volume-backup-manager/internal/servicecontrol"
	"volume-backup-manager/internal/slacknotify"
	"volume-backup-manager/internal/statestore"
)

type coordinationSettings struct {
	Backup      *backupSettings `json:"backup,omitempty"`
	NodeID      string          `json:"node_id"`
	Endpoints   []string        `json:"endpoints"`
	CA          string          `json:"ca_file"`
	Certificate string          `json:"certificate_file"`
	Key         string          `json:"key_file"`
	Database    string          `json:"database_settings"`
	TTL         int             `json:"lease_ttl_seconds"`
	Request     int             `json:"request_timeout_seconds"`
	Interval    int             `json:"validation_interval_seconds"`
}

type backupSettings struct {
	ScheduleSince         string `json:"schedule_since,omitempty"`
	RetentionEnabled      bool   `json:"retention_enabled,omitempty"`
	RetentionVerification string `json:"retention_verification,omitempty"`
	SlackEnabled          bool   `json:"slack_enabled,omitempty"`
	SlackSettings         string `json:"slack_settings_file,omitempty"`
	JenkinsGuest          string `json:"jenkins_guest_file,omitempty"`
	Connection            string `json:"connection_file"`
	Freeze                int    `json:"freeze_timeout_seconds"`
	Health                int    `json:"health_timeout_seconds"`
	Backup                int    `json:"backup_timeout_seconds"`
}

func coordinate(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("coordinate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	path := fs.String("settings", "", "상주 권한 설정")
	if fs.Parse(args) != nil || *path == "" || fs.NArg() != 0 {
		return fmt.Errorf("사용법: backup-manager --coordinate --settings <파일>")
	}
	var s coordinationSettings
	if err := config.ReadJSON(*path, false, &s); err != nil {
		return err
	}
	if s.Interval < 1 || s.Interval > 30 || s.Request < 1 || s.Request > 30 || s.Interval+s.Request >= s.TTL {
		return fmt.Errorf("검사 간격·요청 제한시간을 lease보다 짧게 지정해야 합니다")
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
	key, err := os.Lstat(resolve(s.Key))
	if err != nil || !key.Mode().IsRegular() || key.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("클라이언트 개인키는 일반 파일이며 권한 0600이어야 합니다")
	}
	pem, err := os.ReadFile(resolve(s.CA))
	if err != nil {
		return fmt.Errorf("etcd CA 읽기 실패")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return fmt.Errorf("etcd CA 형식 오류")
	}
	pair, err := tls.LoadX509KeyPair(resolve(s.Certificate), resolve(s.Key))
	if err != nil {
		return fmt.Errorf("etcd 클라이언트 인증서 읽기 실패")
	}
	options := leadership.EtcdOptions{Endpoints: s.Endpoints, NodeID: s.NodeID, TTLSeconds: s.TTL, RequestTimeout: time.Duration(s.Request) * time.Second, TLS: &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}}
	if err := options.Validate(); err != nil {
		return err
	}
	db, err := statestore.LoadMariaDBSettings(resolve(s.Database))
	if err != nil {
		return err
	}
	if db.AllowPlaintext || db.TLSMode != "certificate-pin" {
		return fmt.Errorf("현재 상주 모드는 승인 지문의 DB TLS 연결만 사용합니다")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	store, err := statestore.OpenMariaDB(ctx, db)
	if err != nil {
		return err
	}
	defer store.Close()
	a, err := leadership.NewEtcd(options)
	if err != nil {
		return err
	}
	defer a.Close()
	var bound *statestore.SQLStore
	var worker *backupworker.Worker
	var work context.Context
	var cancel context.CancelFunc
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	encoder := json.NewEncoder(out)
	emit := func(state string, generation int64) {
		encoder.Encode(map[string]any{"노드": s.NodeID, "상태": state, "권한_세대": generation, "백업_실행": false})
	}
	activate := func(ctx context.Context, g leadership.Grant) error {
		var err error
		work, cancel, err = a.WorkContext(ctx, g)
		if err != nil {
			return err
		}
		bound, err = store.WithAuthority(work, a, g)
		if err != nil {
			return fmt.Errorf("DB 실행 권한 등록: %w", err)
		}
		manager, err := jobmanager.New(work, a, g, bound)
		if err != nil {
			return fmt.Errorf("미해결 작업 인계 조회: %w", err)
		}
		if s.Backup != nil {
			b := s.Backup
			guestFile := b.JenkinsGuest
			if guestFile == "" {
				guestFile = servicecontrol.JenkinsGuestFile
			}
			guest, runner, err := servicecontrol.LoadJenkinsGuest(resolve(guestFile))
			if err != nil {
				return err
			}
			if b.Connection == "" || b.Freeze < 30 || b.Freeze > 900 || b.Health < 30 || b.Health > 900 || b.Backup < 300 || b.Backup > 86400 {
				return fmt.Errorf("백업 연결과 단계별 제한시간 설정을 확인하십시오")
			}
			connection, err := config.LoadConnection(resolve(b.Connection))
			if err != nil {
				return err
			}
			targets, err := config.LoadTargets(connection.TargetsFile)
			if err != nil {
				return err
			}
			selected := map[string]config.Target{}
			for _, t := range targets {
				if t.Name != "jenkins" {
					continue
				}
				if t.Incremental || t.Preparation != "jenkins-stop-freeze" || t.Ready() != nil {
					return fmt.Errorf("현재 운영 연결은 준비된 Jenkins 전체 백업만 허용합니다")
				}
				if err = bound.SaveTarget(work, t); err != nil {
					return fmt.Errorf("대상 설정 등록: %w", err)
				}
				selected[t.Name] = t
			}
			if len(selected) != 1 {
				return fmt.Errorf("Jenkins 백업 대상 설정이 필요합니다")
			}
			var since time.Time
			if b.ScheduleSince != "" {
				since, err = time.Parse(time.RFC3339, b.ScheduleSince)
				if err != nil {
					return fmt.Errorf("예약 시작 기준은 RFC3339 시각이어야 합니다")
				}
			}
			if selected["jenkins"].Automatic && since.IsZero() {
				return fmt.Errorf("예약 활성화에는 schedule_since 기준 시각이 필요합니다")
			}
			verification := b.RetentionVerification
			if verification == "" {
				verification = "restore"
			}
			if verification != "restore" && verification != "metadata" {
				return fmt.Errorf("보존 검증 기준은 restore 또는 metadata여야 합니다")
			}
			var notifier interface {
				Send(context.Context, string) error
			}
			if b.SlackEnabled {
				if b.SlackSettings == "" {
					return fmt.Errorf("Slack 비밀 설정 경로가 필요합니다")
				}
				notifier, err = slacknotify.Load(resolve(b.SlackSettings))
				if err != nil {
					return err
				}
			}
			auth, err := openstackauth.New(openstackauth.Options{AuthURL: connection.AuthURL, ProjectID: connection.ProjectID, Region: connection.Region, Interface: connection.Interface, AllowHTTP: connection.AllowHTTP, Credentials: openstackauth.FileCredentials(connection.CredentialsFile)})
			if err != nil {
				return err
			}
			api, err := cinder.NewAuthenticatedWriter(work, auth, nil, 15*time.Second, connection.AllowHTTP)
			if err != nil {
				return err
			}
			worker = &backupworker.Worker{Store: bound, Manager: manager, Authority: a, Grant: g, API: api, Targets: selected, Guest: guest, Runner: runner, FreezeSeconds: b.Freeze, HealthSeconds: b.Health, BackupSeconds: b.Backup}
			worker.ScheduleSince = since
			worker.RetentionEnabled = b.RetentionEnabled
			worker.RetentionVerification = verification
			worker.Notifier = notifier
			return encoder.Encode(map[string]any{"노드": s.NodeID, "수동_백업": "활성", "예약_실행": selected["jenkins"].Automatic, "보존_삭제": b.RetentionEnabled, "Slack_알림": b.SlackEnabled, "미해결_작업수": len(manager.Pending())})
		}
		return encoder.Encode(map[string]any{"노드": s.NodeID, "미해결_작업수": len(manager.Pending()), "처리": "자동 진행하지 않고 대조 대기"})
	}
	check := func(context.Context, leadership.Grant) error {
		_, err := bound.ListUnresolvedJobs(work)
		if err != nil {
			return err
		}
		if worker != nil {
			if err = worker.Tick(work); err != nil {
				if work.Err() != nil {
					return work.Err()
				}
				encoder.Encode(map[string]any{"노드": s.NodeID, "백업_처리_안내": err.Error()})
			}
		}
		return nil
	}
	return coordinator.Run(ctx, a, time.Duration(s.Interval)*time.Second, activate, check, emit)
}
