// Package openstackauth는 Keystone 인증과 프로젝트·서비스 접속점 검증을 담당합니다.
package openstackauth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Credentials는 호출 시 외부에서 공급합니다. 기본 인증 방식이나 실제 계정은 지정하지 않습니다.
type Credentials struct {
	Method                      string `json:"method"`
	UserID                      string `json:"user_id,omitempty"`
	Username                    string `json:"username,omitempty"`
	UserDomain                  string `json:"user_domain,omitempty"`
	Password                    string `json:"password,omitempty"`
	ApplicationCredentialID     string `json:"application_credential_id,omitempty"`
	ApplicationCredentialSecret string `json:"application_credential_secret,omitempty"`
}

func (Credentials) String() string { return "인증 정보 비공개" }

type Options struct {
	AuthURL     string
	ProjectID   string
	Region      string
	Interface   string
	AllowHTTP   bool
	Credentials func(context.Context) (Credentials, error)
	HTTPClient  *http.Client
	Timeout     time.Duration
}

// Session의 토큰은 구조체 출력에 포함하지 않습니다.
type Session struct {
	ProjectID string
	Endpoint  string
	ExpiresAt time.Time
	token     string
}

func (s Session) String() string { return "검증된 OpenStack 인증 세션" }
func (s Session) Token() string  { return s.token }

type Authenticator struct {
	mu      sync.Mutex
	options Options
	http    *http.Client
	authURL string
	cached  *Session
}

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func New(o Options) (*Authenticator, error) {
	u, err := url.Parse(o.AuthURL)
	if err != nil || !validURL(u, o.AllowHTTP) || strings.TrimRight(u.Path, "/") != "/v3" {
		return nil, fmt.Errorf("Keystone v3 인증 주소가 올바르지 않습니다")
	}
	if !idPattern.MatchString(o.ProjectID) || o.Region == "" || o.Credentials == nil {
		return nil, fmt.Errorf("기대 프로젝트·리전·인증 공급자가 필요합니다")
	}
	if o.Interface != "internal" && o.Interface != "public" {
		return nil, fmt.Errorf("서비스 인터페이스는 internal 또는 public으로 지정하십시오")
	}
	u.Path = "/v3/auth/tokens"
	h := http.Client{}
	if o.HTTPClient != nil {
		h = *o.HTTPClient
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	h.Timeout = o.Timeout
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Authenticator{options: o, http: &h, authURL: u.String()}, nil
}

func validURL(u *url.URL, allowHTTP bool) bool {
	return u != nil && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && u.RawPath == "" && (u.Scheme == "https" || (u.Scheme == "http" && allowHTTP))
}

func payload(c Credentials, project string) ([]byte, error) {
	var identity map[string]any
	switch c.Method {
	case "password":
		if c.Password == "" || (c.UserID == "" && (c.Username == "" || c.UserDomain == "")) || (c.UserID != "" && (c.Username != "" || c.UserDomain != "")) || c.ApplicationCredentialID != "" || c.ApplicationCredentialSecret != "" {
			return nil, fmt.Errorf("password 인증 정보가 누락되거나 혼합됐습니다")
		}
		user := map[string]any{"password": c.Password}
		if c.UserID != "" {
			user["id"] = c.UserID
		} else {
			user["name"] = c.Username
			user["domain"] = map[string]string{"name": c.UserDomain}
		}
		identity = map[string]any{"methods": []string{"password"}, "password": map[string]any{"user": user}}
	case "application_credential":
		if c.ApplicationCredentialID == "" || c.ApplicationCredentialSecret == "" || c.Password != "" || c.UserID != "" || c.Username != "" || c.UserDomain != "" {
			return nil, fmt.Errorf("application credential 인증 정보가 누락되거나 혼합됐습니다")
		}
		identity = map[string]any{"methods": []string{"application_credential"}, "application_credential": map[string]string{"id": c.ApplicationCredentialID, "secret": c.ApplicationCredentialSecret}}
	default:
		return nil, fmt.Errorf("인증 방식을 명시하십시오")
	}
	auth := map[string]any{"identity": identity}
	// Application credential은 생성 당시 프로젝트에 귀속되므로 scope를 덧붙이지 않습니다.
	if c.Method == "password" {
		auth["scope"] = map[string]any{"project": map[string]string{"id": project}}
	}
	return json.Marshal(map[string]any{"auth": auth})
}

type tokenResponse struct {
	Token struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
		ExpiresAt time.Time `json:"expires_at"`
		Catalog   []struct {
			Type      string `json:"type"`
			Endpoints []struct {
				Interface string `json:"interface"`
				Region    string `json:"region"`
				RegionID  string `json:"region_id"`
				URL       string `json:"url"`
			} `json:"endpoints"`
		} `json:"catalog"`
	} `json:"token"`
}

func (a *Authenticator) Authenticate(ctx context.Context) (Session, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return Session{}, fmt.Errorf("인증이 취소됐습니다: %w", err)
	}
	if a.cached != nil && time.Now().Add(time.Minute).Before(a.cached.ExpiresAt) {
		return *a.cached, nil
	}
	credentials, err := a.options.Credentials(ctx)
	if err != nil {
		return Session{}, fmt.Errorf("인증 정보를 얻을 수 없습니다")
	}
	body, err := payload(credentials, a.options.ProjectID)
	if err != nil {
		return Session{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.authURL, bytes.NewReader(body))
	if err != nil {
		return Session{}, fmt.Errorf("인증 요청 구성 실패")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := a.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Session{}, fmt.Errorf("인증이 취소되거나 제한시간을 초과했습니다: %w", ctx.Err())
		}
		return Session{}, fmt.Errorf("Keystone 통신 실패 또는 제한시간 초과")
	}
	defer res.Body.Close()
	if res.StatusCode != 201 {
		return Session{}, fmt.Errorf("Keystone 인증 실패 (HTTP %d)", res.StatusCode)
	}
	const maxBody = 4 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(data) > maxBody {
		return Session{}, fmt.Errorf("인증 응답 크기 또는 읽기 오류")
	}
	var out tokenResponse
	if json.Unmarshal(data, &out) != nil {
		return Session{}, fmt.Errorf("인증 응답 JSON 오류")
	}
	token := res.Header.Get("X-Subject-Token")
	if token == "" || strings.ContainsAny(token, "\r\n") || out.Token.Project.ID != a.options.ProjectID || !time.Now().Add(time.Minute).Before(out.Token.ExpiresAt) {
		return Session{}, fmt.Errorf("인증 토큰·기대 프로젝트·유효기간 검증 실패")
	}
	endpoints := map[string]bool{}
	for _, service := range out.Token.Catalog {
		if service.Type != "volumev3" && service.Type != "block-storage" {
			continue
		}
		for _, endpoint := range service.Endpoints {
			region := endpoint.RegionID
			if region == "" {
				region = endpoint.Region
			}
			if region != a.options.Region || endpoint.Interface != a.options.Interface {
				continue
			}
			u, err := url.Parse(endpoint.URL)
			if err != nil || !validURL(u, a.options.AllowHTTP) {
				return Session{}, fmt.Errorf("Cinder 카탈로그 접속점이 기대 프로젝트 또는 통신 조건과 다릅니다")
			}
			path := strings.TrimRight(u.Path, "/")
			// 프로젝트 생략형 카탈로그도 허용하되, 조회 연결은 검증된 토큰 프로젝트로 고정합니다.
			if path == "/v3" {
				path += "/" + a.options.ProjectID
			}
			if path != "/v3/"+a.options.ProjectID {
				return Session{}, fmt.Errorf("Cinder 카탈로그 접속점이 기대 프로젝트 또는 통신 조건과 다릅니다")
			}
			u.Path = path
			endpoints[u.String()] = true
		}
	}
	if len(endpoints) != 1 {
		return Session{}, fmt.Errorf("선택한 리전·인터페이스의 Cinder 접속점이 없거나 모호합니다")
	}
	var endpoint string
	for value := range endpoints {
		endpoint = value
	}
	s := Session{ProjectID: a.options.ProjectID, Endpoint: endpoint, ExpiresAt: out.Token.ExpiresAt, token: token}
	a.cached = &s
	return s, nil
}

// Reject는 실제 거부된 토큰만 캐시에서 제거합니다.
func (a *Authenticator) Reject(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cached != nil && a.cached.token == token {
		a.cached = nil
	}
}
