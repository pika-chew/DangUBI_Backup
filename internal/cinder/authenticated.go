package cinder

import (
	"context"
	"fmt"
	"net/http"
	"time"
	"volume-backup-manager/internal/openstackauth"
)

// NewAuthenticatedReader는 검증된 카탈로그 주소와 토큰 공급자를 연결합니다.
// 연결 주소가 갱신 중 바뀌면 재구성을 요구하고 이전 주소로 새 토큰을 보내지 않습니다.
func NewAuthenticatedReader(ctx context.Context, a *openstackauth.Authenticator, httpClient *http.Client, timeout time.Duration, allowHTTP bool) (*ReadClient, error) {
	if a == nil {
		return nil, fmt.Errorf("인증 연결이 필요합니다")
	}
	s, err := a.Authenticate(ctx)
	if err != nil {
		return nil, err
	}
	provider := func(ctx context.Context) (string, error) {
		current, err := a.Authenticate(ctx)
		if err != nil {
			return "", err
		}
		if current.Endpoint != s.Endpoint || current.ProjectID != s.ProjectID {
			return "", fmt.Errorf("인증 접속점이 변경되어 조회 연결을 다시 구성해야 합니다")
		}
		return current.Token(), nil
	}
	return NewReader(Options{Endpoint: s.Endpoint, ProjectID: s.ProjectID, Token: provider, HTTPClient: httpClient, Timeout: timeout, AllowHTTP: allowHTTP, RejectToken: a.Reject})
}

func NewAuthenticatedWriter(ctx context.Context, a *openstackauth.Authenticator, h *http.Client, timeout time.Duration, allowHTTP bool) (*WriteClient, error) {
	r, err := NewAuthenticatedReader(ctx, a, h, timeout, allowHTTP)
	if err != nil {
		return nil, err
	}
	return &WriteClient{r}, nil
}
