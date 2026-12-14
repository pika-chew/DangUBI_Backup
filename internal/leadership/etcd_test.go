package leadership

import (
	"context"
	"crypto/tls"
	"errors"
	"sync"
	"testing"
	"time"
)

type fakeElectionSession struct {
	grant       Grant
	done        chan struct{}
	once        sync.Once
	currentErr  error
	campaignErr error
	resignErr   error
	resigns     int
	wait        bool
	started     chan struct{}
}

func fakeSession() *fakeElectionSession {
	return &fakeElectionSession{grant: Grant{Generation: 10}, done: make(chan struct{})}
}
func (s *fakeElectionSession) Campaign(ctx context.Context, owner string) error {
	if s.started != nil {
		close(s.started)
	}
	if s.wait {
		<-ctx.Done()
		return ctx.Err()
	}
	s.grant.Owner = owner
	return s.campaignErr
}
func (s *fakeElectionSession) Current(ctx context.Context) (Grant, error) {
	if err := ctx.Err(); err != nil {
		return Grant{}, err
	}
	return s.grant, s.currentErr
}
func (s *fakeElectionSession) Done() <-chan struct{}        { return s.done }
func (s *fakeElectionSession) Resign(context.Context) error { s.resigns++; return s.resignErr }
func (s *fakeElectionSession) Stop()                        { s.once.Do(func() { close(s.done) }) }
func authority(t *testing.T, s *fakeElectionSession) *EtcdAuthority {
	t.Helper()
	a := &EtcdAuthority{owner: "node-a:mock-run", timeout: time.Second, factory: func(context.Context) (electionSession, error) { return s, nil }}
	t.Cleanup(func() { a.Close() })
	return a
}
func acquire(t *testing.T, a *EtcdAuthority) Grant {
	t.Helper()
	g, err := a.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestEtcdAcquireValidateRelease(t *testing.T) {
	s := fakeSession()
	a := authority(t, s)
	g := acquire(t, a)
	if err := a.Validate(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Acquire(context.Background()); err == nil {
		t.Fatal("동일 관리기의 이중 획득 허용")
	}
	done := a.Done()
	if err := a.Release(context.Background(), g); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	default:
		t.Fatal("반납 후 중단 신호 없음")
	}
	if s.resigns != 1 || a.Validate(context.Background(), g) == nil {
		t.Fatal("반납한 권한 재사용")
	}
}
func TestEtcdSessionLossCancelsWork(t *testing.T) {
	s := fakeSession()
	a := authority(t, s)
	g := acquire(t, a)
	ctx, cancel, err := a.WorkContext(context.Background(), g)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	s.Stop()
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("권한 상실 후 작업 취소 미전달")
	}
	if a.Validate(context.Background(), g) == nil {
		t.Fatal("상실된 세션으로 진행")
	}
}
func TestEtcdUncertainValidationFailsClosed(t *testing.T) {
	s := fakeSession()
	a := authority(t, s)
	g := acquire(t, a)
	s.currentErr = errors.New("mock-secret")
	if err := a.Validate(context.Background(), g); !errors.Is(err, ErrNotLeader) {
		t.Fatal("권한 불명확을 정상 처리")
	}
	s.currentErr = nil
	if a.Validate(context.Background(), g) == nil {
		t.Fatal("한 번 상실한 lease를 다시 신뢰")
	}
}
func TestEtcdOldGrantCannotReleaseCurrent(t *testing.T) {
	s := fakeSession()
	a := authority(t, s)
	g := acquire(t, a)
	old := g
	old.Generation--
	if a.Release(context.Background(), old) == nil || s.resigns != 0 {
		t.Fatal("오래된 세대가 현재 권한 반납")
	}
	if err := a.Validate(context.Background(), g); err != nil {
		t.Fatal("오래된 요청이 현재 권한 손상")
	}
}
func TestEtcdChangedLeaderInvalidatesLocalGrant(t *testing.T) {
	s := fakeSession()
	a := authority(t, s)
	g := acquire(t, a)
	s.grant = Grant{Owner: "node-b:mock-run", Generation: 11}
	if a.Validate(context.Background(), g) == nil {
		t.Fatal("다른 리더를 확인하고도 진행")
	}
}
func TestEtcdFailedReleaseStillStopsLocalWork(t *testing.T) {
	s := fakeSession()
	a := authority(t, s)
	g := acquire(t, a)
	s.resignErr = errors.New("응답단절")
	if a.Release(context.Background(), g) == nil {
		t.Fatal("반납 불명 누락")
	}
	if a.Validate(context.Background(), g) == nil {
		t.Fatal("반납 불명 후 로컬 작업 허용")
	}
}
func TestEtcdCloseCancelsWaitingCampaign(t *testing.T) {
	s := fakeSession()
	s.wait = true
	s.started = make(chan struct{})
	a := authority(t, s)
	finished := make(chan error, 1)
	go func() { _, err := a.Acquire(context.Background()); finished <- err }()
	select {
	case <-s.started:
	case <-time.After(time.Second):
		t.Fatal("선출 대기 시작 실패")
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("닫힌 관리기가 선출 성공")
		}
	case <-time.After(time.Second):
		t.Fatal("닫기 요청이 선출 대기를 취소하지 않음")
	}
}
func TestEtcdCampaignFailureAndDeadSessionDoNotGrant(t *testing.T) {
	for _, dead := range []bool{false, true} {
		s := fakeSession()
		if dead {
			s.Stop()
		} else {
			s.campaignErr = errors.New("mock-secret")
		}
		a := authority(t, s)
		if _, err := a.Acquire(context.Background()); err == nil {
			t.Fatal("실패한 선출에 권한 부여")
		}
	}
}
func TestEtcdSettingsRequireThreeDistinctEndpointsAndVerifiedTLS(t *testing.T) {
	base := EtcdOptions{Endpoints: []string{"https://a.invalid:2379", "https://b.invalid:2379", "https://c.invalid:2379"}, NodeID: "node-a", TTLSeconds: 30, RequestTimeout: 5 * time.Second}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := base
	bad.Endpoints = []string{base.Endpoints[0], base.Endpoints[0], base.Endpoints[2]}
	if bad.Validate() == nil {
		t.Fatal("중복 접속점 허용")
	}
	bad = base
	bad.TLS = &tls.Config{InsecureSkipVerify: true}
	if bad.Validate() == nil {
		t.Fatal("인증서 검증 생략 허용")
	}
	bad = base
	bad.Endpoints = []string{"http://a.invalid:2379", "http://b.invalid:2379", "http://c.invalid:2379"}
	if bad.Validate() == nil {
		t.Fatal("기본 평문 접속 허용")
	}
	bad.AllowHTTP = true
	if err := bad.Validate(); err != nil {
		t.Fatal(err)
	}
	bad.Endpoints[2] = "https://c.invalid:2379"
	if bad.Validate() == nil {
		t.Fatal("혼합 프로토콜 허용")
	}
}
