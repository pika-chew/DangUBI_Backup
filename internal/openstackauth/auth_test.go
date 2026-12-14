package openstackauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func TestProjectlessCatalogNormalization(t *testing.T) {
	for _, path := range []string{"/v3", "/v3/", "/v3/project", "/v3/project/", "/v3/other", "/v3/project/volumes"} {
		a, e := New(options(func(w http.ResponseWriter, r *http.Request) {
			response(w, "project", "https://volume.invalid"+path, time.Now().Add(time.Hour))
		}))
		if e != nil {
			t.Fatal(e)
		}
		s, e := a.Authenticate(context.Background())
		valid := path == "/v3" || path == "/v3/" || path == "/v3/project" || path == "/v3/project/"
		if valid {
			if e != nil || s.Endpoint != "https://volume.invalid/v3/project" {
				t.Fatal(path, e)
			}
		} else if e == nil {
			t.Fatal("다른 프로젝트 또는 자원 경로 허용")
		}
	}
}

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Context().Err() != nil {
		return nil, r.Context().Err()
	}
	return f(r)
}
func options(handler http.HandlerFunc) Options {
	return Options{AuthURL: "https://identity.invalid/v3", ProjectID: "project", Region: "RegionOne", Interface: "internal", Credentials: func(context.Context) (Credentials, error) {
		return Credentials{Method: "password", Username: "test-user", UserDomain: "Default", Password: "mock-secret"}, nil
	}, HTTPClient: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		handler(w, r)
		return w.Result(), nil
	})}}
}
func response(w http.ResponseWriter, project, endpoint string, expiry time.Time) {
	w.Header().Set("X-Subject-Token", "mock-token")
	w.WriteHeader(201)
	fmt.Fprintf(w, `{"token":{"project":{"id":%q},"expires_at":%q,"catalog":[{"type":"volumev3","endpoints":[{"region":"RegionOne","interface":"internal","url":%q}]}]}}`, project, expiry.Format(time.RFC3339Nano), endpoint)
}
func TestPasswordProjectAndCatalog(t *testing.T) {
	var calls int
	a, err := New(options(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.URL.Path != "/v3/auth/tokens" {
			t.Error("인증 요청 경로 오류")
		}
		var body struct {
			Auth struct {
				Scope    struct{ Project struct{ ID string } }
				Identity struct {
					Methods  []string
					Password struct {
						User struct {
							Name     string
							Password string
						}
					}
				}
			}
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Auth.Scope.Project.ID != "project" || body.Auth.Identity.Password.User.Password != "mock-secret" {
			t.Error("인증 payload 오류")
		}
		response(w, "project", "https://volume.invalid/v3/project", time.Now().Add(time.Hour))
	}))
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.Authenticate(context.Background())
	if err != nil || s.Endpoint != "https://volume.invalid/v3/project" || s.Token() != "mock-token" {
		t.Fatalf("인증 검증 실패: %v", err)
	}
	if _, err := a.Authenticate(context.Background()); err != nil || calls != 1 {
		t.Fatal("유효 세션 캐시 실패")
	}
	if strings.Contains(fmt.Sprint(s), "mock-token") || strings.Contains(fmt.Sprint(Credentials{Password: "mock-secret"}), "mock-secret") {
		t.Fatal("구조체 출력 비밀 노출")
	}
}
func TestApplicationCredentialHasNoScope(t *testing.T) {
	o := options(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]map[string]json.RawMessage
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Fatal("요청 JSON 오류")
		}
		if _, ok := body["auth"]["scope"]; ok {
			t.Error("앱 자격정보에 별도 scope 추가")
		}
		response(w, "project", "https://volume.invalid/v3/project", time.Now().Add(time.Hour))
	})
	o.Credentials = func(context.Context) (Credentials, error) {
		return Credentials{Method: "application_credential", ApplicationCredentialID: "app-id", ApplicationCredentialSecret: "mock-secret"}, nil
	}
	a, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestRejectProjectExpiryAndEndpoint(t *testing.T) {
	for _, name := range []string{"프로젝트", "만료", "접속점프로젝트", "평문", "빈토큰", "리전", "누락카탈로그"} {
		t.Run(name, func(t *testing.T) {
			o := options(func(w http.ResponseWriter, r *http.Request) {
				project := "project"
				endpoint := "https://volume.invalid/v3/project"
				expiry := time.Now().Add(time.Hour)
				switch name {
				case "프로젝트":
					project = "other"
				case "만료":
					expiry = time.Now()
				case "접속점프로젝트":
					endpoint = "https://volume.invalid/v3/other"
				case "평문":
					endpoint = "http://volume.invalid/v3/project"
				}
				if name == "빈토큰" {
					w.WriteHeader(201)
					fmt.Fprint(w, `{}`)
					return
				}
				if name == "누락카탈로그" {
					w.Header().Set("X-Subject-Token", "mock-token")
					w.WriteHeader(201)
					fmt.Fprintf(w, `{"token":{"project":{"id":"project"},"expires_at":%q}}`, expiry.Format(time.RFC3339))
					return
				}
				response(w, project, endpoint, expiry)
			})
			if name == "리전" {
				o.Region = "other"
			}
			a, err := New(o)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.Authenticate(context.Background()); err == nil {
				t.Fatal("검증 실패 조건 허용")
			}
		})
	}
}
func TestRejectAmbiguousCatalog(t *testing.T) {
	a, err := New(options(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Subject-Token", "mock-token")
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"token":{"project":{"id":"project"},"expires_at":%q,"catalog":[{"type":"volumev3","endpoints":[{"region":"RegionOne","interface":"internal","url":"https://a.invalid/v3/project"},{"region":"RegionOne","interface":"internal","url":"https://b.invalid/v3/project"}]}]}}`, time.Now().Add(time.Hour).Format(time.RFC3339))
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(context.Background()); err == nil {
		t.Fatal("모호한 접속점 허용")
	}
}
func TestRefreshAndConcurrentCache(t *testing.T) {
	var calls int
	a, err := New(options(func(w http.ResponseWriter, r *http.Request) {
		calls++
		response(w, "project", "https://volume.invalid/v3/project", time.Now().Add(time.Hour))
	}))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.Authenticate(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if calls != 1 {
		t.Fatal("동시 인증 중복")
	}
	a.Reject("other-token")
	if _, err := a.Authenticate(context.Background()); err != nil || calls != 1 {
		t.Fatal("다른 토큰으로 캐시 삭제")
	}
	a.Reject("mock-token")
	if _, err := a.Authenticate(context.Background()); err != nil || calls != 2 {
		t.Fatal("거부 토큰 재인증 실패")
	}
	a.cached.ExpiresAt = time.Now().Add(30 * time.Second)
	if _, err := a.Authenticate(context.Background()); err != nil || calls != 3 {
		t.Fatal("만료 전 갱신 실패")
	}
}
func TestErrorsRedactSecretsAndRejectRedirect(t *testing.T) {
	for _, code := range []int{302, 401, 403, 500} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			calls := 0
			a, err := New(options(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Location", "https://other.invalid")
				w.WriteHeader(code)
				fmt.Fprint(w, "mock-secret")
			}))
			if err != nil {
				t.Fatal(err)
			}
			_, err = a.Authenticate(context.Background())
			if err == nil || strings.Contains(err.Error(), "mock-secret") || calls != 1 {
				t.Fatal("오류 노출 또는 재전송")
			}
		})
	}
}
func TestCredentialsAndConfigurationValidation(t *testing.T) {
	for _, c := range []Credentials{{}, {Method: "password", Password: "x"}, {Method: "password", UserID: "u", Password: "x", ApplicationCredentialID: "a"}, {Method: "application_credential", ApplicationCredentialID: "a"}} {
		if _, err := payload(c, "project"); err == nil {
			t.Fatal("잘못된 인증 구성 허용")
		}
	}
	for _, authURL := range []string{"http://identity.invalid/v3", "https://identity.invalid/v2", "https://user:secret@identity.invalid/v3"} {
		o := options(nil)
		o.AuthURL = authURL
		if _, err := New(o); err == nil {
			t.Fatal("잘못된 인증 주소 허용")
		}
	}
	o := options(nil)
	o.Credentials = func(context.Context) (Credentials, error) { return Credentials{}, fmt.Errorf("mock-secret") }
	a, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Authenticate(context.Background()); err == nil || strings.Contains(err.Error(), "mock-secret") {
		t.Fatal("공급자 오류 노출")
	}
}
func TestCancelledAuthentication(t *testing.T) {
	a, err := New(options(func(w http.ResponseWriter, r *http.Request) { t.Error("취소된 인증 요청 전송") }))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.Authenticate(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("취소 원인 손실")
	}
}
