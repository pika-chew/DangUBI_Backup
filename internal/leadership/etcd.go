package leadership

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/client/v3/concurrency"
	"go.uber.org/zap"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const ElectionPrefix = "/volume-backup-manager/leader"

var ErrNotLeader = errors.New("Active 권한이 없거나 유지 여부를 확인할 수 없습니다")

type EtcdOptions struct {
	Endpoints      []string
	NodeID         string
	TTLSeconds     int
	RequestTimeout time.Duration
	TLS            *tls.Config
	AllowHTTP      bool
	Username       string
	Password       string
}

func (o EtcdOptions) Validate() error {
	if len(o.Endpoints) != 3 || strings.TrimSpace(o.NodeID) == "" || len(o.NodeID) > 128 || strings.ContainsAny(o.NodeID, "\x00\r\n") {
		return fmt.Errorf("서로 다른 etcd 접속점 세 개와 노드 식별자가 필요합니다")
	}
	if o.TTLSeconds < 5 || o.TTLSeconds > 300 || o.RequestTimeout <= 0 || o.RequestTimeout > 30*time.Second {
		return fmt.Errorf("lease 유효기간은 5~300초, 요청 제한시간은 0초 초과 30초 이하여야 합니다")
	}
	if (o.Username == "") != (o.Password == "") {
		return fmt.Errorf("etcd 사용자와 비밀번호를 함께 지정하십시오")
	}
	if o.TLS != nil && o.TLS.InsecureSkipVerify {
		return fmt.Errorf("etcd TLS 인증서 검증 생략은 허용하지 않습니다")
	}
	seen := map[string]bool{}
	scheme := ""
	for _, endpoint := range o.Endpoints {
		u, err := url.Parse(endpoint)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
			return fmt.Errorf("etcd 접속점 형식이 올바르지 않습니다")
		}
		if u.Scheme != "https" && !(u.Scheme == "http" && o.AllowHTTP && o.TLS == nil) {
			return fmt.Errorf("HTTPS 또는 명시적으로 허용한 내부 HTTP 접속점이 필요합니다")
		}
		if scheme != "" && scheme != u.Scheme {
			return fmt.Errorf("etcd 접속점의 통신 방식을 통일하십시오")
		}
		scheme = u.Scheme
		port := u.Port()
		if port == "" {
			if u.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		id := strings.ToLower(u.Hostname()) + ":" + port
		if seen[id] {
			return fmt.Errorf("etcd 접속점이 중복됐습니다")
		}
		seen[id] = true
	}
	return nil
}

// electionSession은 공식 concurrency 세션·선출을 시험 대역과 분리합니다.
type electionSession interface {
	Campaign(context.Context, string) error
	Current(context.Context) (Grant, error)
	Done() <-chan struct{}
	Resign(context.Context) error
	Stop()
}
type sessionFactory func(context.Context) (electionSession, error)
type tenure struct {
	s      electionSession
	grant  Grant
	lost   chan struct{}
	once   sync.Once
	usable atomic.Bool
	cancel context.CancelFunc
}

func (t *tenure) lose() {
	t.usable.Store(false)
	t.once.Do(func() {
		close(t.lost)
		if t.cancel != nil {
			t.cancel()
		}
	})
}
func (t *tenure) alive() bool {
	if !t.usable.Load() {
		return false
	}
	select {
	case <-t.s.Done():
		t.lose()
		return false
	default:
		return true
	}
}

type EtcdAuthority struct {
	mu            sync.Mutex
	owner         string
	timeout       time.Duration
	factory       sessionFactory
	current       *tenure
	client        *clientv3.Client
	closed        bool
	acquiring     bool
	pendingCancel context.CancelFunc
}

var _ Authority = (*EtcdAuthority)(nil)

// NewEtcd는 공식 클라이언트의 접속 시도를 시작할 수 있습니다. lease·선출은 Acquire에서 요청합니다.
func NewEtcd(o EtcdOptions) (*EtcdAuthority, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	var unique [16]byte
	if _, err := rand.Read(unique[:]); err != nil {
		return nil, fmt.Errorf("관리기 실행 식별자 생성 실패")
	}
	var tlsConfig *tls.Config
	if o.TLS != nil {
		tlsConfig = o.TLS.Clone()
		if tlsConfig.MinVersion < tls.VersionTLS12 {
			tlsConfig.MinVersion = tls.VersionTLS12
		}
	}
	if tlsConfig == nil && strings.HasPrefix(o.Endpoints[0], "https://") {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	c, err := clientv3.New(clientv3.Config{Endpoints: append([]string(nil), o.Endpoints...), DialTimeout: o.RequestTimeout, TLS: tlsConfig, Username: o.Username, Password: o.Password, Logger: zap.NewNop()})
	if err != nil {
		return nil, fmt.Errorf("etcd 클라이언트 구성 실패")
	}
	a := &EtcdAuthority{owner: o.NodeID + ":" + hex.EncodeToString(unique[:]), timeout: o.RequestTimeout, client: c}
	a.factory = func(ctx context.Context) (electionSession, error) {
		s, err := concurrency.NewSession(c, concurrency.WithTTL(o.TTLSeconds), concurrency.WithContext(ctx))
		if err != nil {
			return nil, err
		}
		return &officialSession{s: s, e: concurrency.NewElection(s, ElectionPrefix)}, nil
	}
	return a, nil
}

func (a *EtcdAuthority) Acquire(ctx context.Context) (Grant, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return Grant{}, ErrNotLeader
	}
	if a.acquiring || (a.current != nil && a.current.alive()) {
		a.mu.Unlock()
		return Grant{}, fmt.Errorf("권한 획득이 진행 중이거나 이미 권한을 보유합니다")
	}
	sessionCtx, sessionCancel := context.WithCancel(ctx)
	a.acquiring = true
	a.pendingCancel = sessionCancel
	a.mu.Unlock()
	success := false
	defer func() {
		a.mu.Lock()
		a.acquiring = false
		a.pendingCancel = nil
		a.mu.Unlock()
		if !success {
			sessionCancel()
		}
	}()
	s, err := a.factory(sessionCtx)
	if err != nil {
		return Grant{}, fmt.Errorf("etcd lease 확보 실패")
	}
	if err := s.Campaign(sessionCtx, a.owner); err != nil {
		s.Stop()
		return Grant{}, fmt.Errorf("Active 선출이 취소되거나 실패했습니다")
	}
	checkCtx, cancel := context.WithTimeout(sessionCtx, a.timeout)
	defer cancel()
	g, err := s.Current(checkCtx)
	if err != nil || g.Owner != a.owner || g.Generation <= 0 || sessionCtx.Err() != nil {
		s.Stop()
		return Grant{}, ErrNotLeader
	}
	t := &tenure{s: s, grant: g, lost: make(chan struct{}), cancel: sessionCancel}
	t.usable.Store(true)
	if !t.alive() {
		s.Stop()
		return Grant{}, ErrNotLeader
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		t.lose()
		s.Stop()
		return Grant{}, ErrNotLeader
	}
	a.current = t
	a.mu.Unlock()
	go func() { <-s.Done(); t.lose() }()
	success = true
	return g, nil
}

func (a *EtcdAuthority) Validate(ctx context.Context, g Grant) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.current
	if a.closed || t == nil || t.grant != g || !t.alive() {
		return ErrNotLeader
	}
	checkCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	actual, err := t.s.Current(checkCtx)
	if err != nil || checkCtx.Err() != nil || actual != g || !t.alive() {
		t.lose()
		t.s.Stop()
		return ErrNotLeader
	}
	return nil
}
func (a *EtcdAuthority) Release(ctx context.Context, g Grant) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.current
	if t == nil || t.grant != g {
		return ErrNotLeader
	}
	t.lose()
	checkCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	err := t.s.Resign(checkCtx)
	t.s.Stop()
	a.current = nil
	if err != nil {
		return fmt.Errorf("권한 반납 확인 실패: 로컬 실행은 중단했고 서버 lease 만료를 기다려야 합니다")
	}
	return nil
}

// Done은 권한 상실 시 닫힙니다. 권한이 없을 때는 이미 닫힌 채널입니다.
func (a *EtcdAuthority) Done() <-chan struct{} {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current != nil {
		return a.current.lost
	}
	closed := make(chan struct{})
	close(closed)
	return closed
}

// WorkContext는 진행 중 클라이언트 요청에 취소를 전달합니다. 외부 서버 작업 취소를 보장하지 않습니다.
func (a *EtcdAuthority) WorkContext(ctx context.Context, g Grant) (context.Context, context.CancelFunc, error) {
	if err := a.Validate(ctx, g); err != nil {
		return nil, nil, err
	}
	a.mu.Lock()
	t := a.current
	if t == nil || t.grant != g || !t.alive() {
		a.mu.Unlock()
		return nil, nil, ErrNotLeader
	}
	lost := t.lost
	a.mu.Unlock()
	work, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-lost:
			cancel()
		case <-work.Done():
		}
	}()
	return work, cancel, nil
}
func (a *EtcdAuthority) Close() error {
	a.mu.Lock()
	a.closed = true
	if a.pendingCancel != nil {
		a.pendingCancel()
	}
	t := a.current
	a.current = nil
	a.mu.Unlock()
	if t != nil {
		t.lose()
		t.s.Stop()
	}
	if a.client != nil && a.client.Close() != nil {
		return fmt.Errorf("etcd 연결 종료 실패")
	}
	return nil
}

type officialSession struct {
	s *concurrency.Session
	e *concurrency.Election
}

func (s *officialSession) Campaign(ctx context.Context, owner string) error {
	return s.e.Campaign(ctx, owner)
}
func (s *officialSession) Current(ctx context.Context) (Grant, error) {
	r, err := s.e.Leader(ctx)
	if err != nil {
		return Grant{}, err
	}
	if len(r.Kvs) != 1 || string(r.Kvs[0].Key) != s.e.Key() || r.Kvs[0].CreateRevision != s.e.Rev() || r.Kvs[0].Lease != int64(s.s.Lease()) {
		return Grant{}, ErrNotLeader
	}
	return Grant{Owner: string(r.Kvs[0].Value), Generation: r.Kvs[0].CreateRevision}, nil
}
func (s *officialSession) Done() <-chan struct{}            { return s.s.Done() }
func (s *officialSession) Resign(ctx context.Context) error { return s.e.Resign(ctx) }
func (s *officialSession) Stop()                            { s.s.Orphan() }
