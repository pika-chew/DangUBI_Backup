package cinder

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func reader(t *testing.T, h http.HandlerFunc) *ReadClient {
	t.Helper()
	c, err := NewReader(Options{Endpoint: "http://mock.invalid/v3/project", ProjectID: "project", AllowHTTP: true, HTTPClient: &http.Client{Transport: handlerTransport{handler: h}}, Token: func(context.Context) (string, error) { return "mock-token", nil }})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// 실제 소켓이나 외부 인증 없이 HTTP 요청·응답을 메모리에서 시험합니다.
type handlerTransport struct{ handler http.Handler }

func (h handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	response := w.Result()
	response.Request = r
	return response, nil
}
func TestReadEndpointsAndHeaders(t *testing.T) {
	c := reader(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-Auth-Token") != "mock-token" {
			t.Error("메서드 또는 인증 헤더 오류")
		}
		switch r.URL.Path {
		case "/v3/project/volumes/v1":
			fmt.Fprint(w, `{"volume":{"id":"v1","status":"in-use","size":30,"volume_type":"lvm-fixture"}}`)
		case "/v3/project/snapshots/s1":
			fmt.Fprint(w, `{"snapshot":{"id":"s1","volume_id":"v1","status":"available"}}`)
		case "/v3/project/backups/b1":
			fmt.Fprint(w, `{"backup":{"id":"b1","volume_id":"v1","status":"available","is_incremental":false}}`)
		default:
			t.Error("예상하지 못한 경로")
			http.NotFound(w, r)
		}
	})
	v, err := c.GetVolume(context.Background(), "v1")
	if err != nil || v.Size != 30 {
		t.Fatalf("볼륨 조회 오류: %v", err)
	}
	if _, err := c.GetSnapshot(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	b, err := c.GetBackup(context.Background(), "b1")
	if err != nil || b.ParentID != nil || b.IsIncremental == nil || *b.IsIncremental {
		t.Fatalf("백업 조회 또는 미제공 정보 처리 오류: %+v %v", b, err)
	}
}
func TestPaginationFiltersOnlyAfterReadingAllPages(t *testing.T) {
	var calls int
	c := reader(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Query().Get("marker") {
		case "":
			fmt.Fprint(w, `{"backups":[{"id":"a","volume_id":"other","status":"available"}]}`)
		case "a":
			fmt.Fprint(w, `{"backups":[{"id":"b","volume_id":"v1","status":"creating"}]}`)
		case "b":
			fmt.Fprint(w, `{"backups":[]}`)
		default:
			t.Error("잘못된 페이지 요청")
		}
	})
	items, err := c.ListBackups(context.Background(), "v1")
	if err != nil || calls != 3 || len(items) != 1 || items[0].ID != "b" {
		t.Fatalf("페이지 누락: %+v %v", items, err)
	}
}
func TestPaginationFailureNeverReturnsPartialList(t *testing.T) {
	for _, failure := range []string{"중복", "오류", "필드누락"} {
		t.Run(failure, func(t *testing.T) {
			c := reader(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("marker") == "" || failure == "중복" {
					fmt.Fprint(w, `{"backups":[{"id":"a","volume_id":"v1","status":"available"}]}`)
					return
				}
				if failure == "오류" {
					w.WriteHeader(503)
				} else {
					fmt.Fprint(w, `{}`)
				}
			})
			items, err := c.ListBackups(context.Background(), "v1")
			if err == nil || items != nil {
				t.Fatal("부분 목록을 정상 반환했습니다")
			}
		})
	}
}
func TestErrorsDoNotExposeResponseSecrets(t *testing.T) {
	for _, code := range []int{401, 403, 404, 429, 500, 503} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			c := reader(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code); fmt.Fprint(w, "숨겨야할비밀") })
			_, err := c.GetVolume(context.Background(), "v1")
			var api *APIError
			if !errors.As(err, &api) || api.StatusCode != code || strings.Contains(err.Error(), "숨겨야할비밀") {
				t.Fatalf("오류 분류 또는 비밀 노출: %v", err)
			}
		})
	}
}
func TestRedirectDoesNotForwardToken(t *testing.T) {
	var calls int
	c := reader(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Redirect(w, r, "https://untrusted.invalid/", 302)
	})
	if _, err := c.GetVolume(context.Background(), "v1"); err == nil || calls != 1 {
		t.Fatal("리다이렉트로 요청을 전달했습니다")
	}
}
func TestMalformedResponseAndInvalidID(t *testing.T) {
	for _, body := range []string{`{`, `{}`, `{"volume":{"id":"wrong","status":"available"}}`} {
		c := reader(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) })
		if _, err := c.GetVolume(context.Background(), "v1"); err == nil {
			t.Fatal("잘못된 응답 수락")
		}
	}
	c := reader(t, func(w http.ResponseWriter, r *http.Request) { t.Error("잘못된 ID로 서버 요청") })
	if _, err := c.GetVolume(context.Background(), "../backups"); err == nil {
		t.Fatal("경로 변경 허용")
	}
}
func TestProjectAndTransportValidation(t *testing.T) {
	for _, endpoint := range []string{"http://host/v3/project", "https://host/v3/other", "https://user:password@host/v3/project", "https://host/v3/project?token=secret"} {
		_, err := NewReader(Options{Endpoint: endpoint, ProjectID: "project", Token: func(context.Context) (string, error) { return "token", nil }})
		if err == nil {
			t.Fatal("허용하지 않는 endpoint 수락")
		}
	}
}
func TestCancellationAndTokenFailure(t *testing.T) {
	c := reader(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{}`) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.GetVolume(ctx, "v1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("취소 원인 소실: %v", err)
	}
	c.token = func(context.Context) (string, error) { return "", fmt.Errorf("숨겨야할비밀") }
	if _, err := c.GetVolume(context.Background(), "v1"); err == nil || strings.Contains(err.Error(), "숨겨야할비밀") {
		t.Fatal("토큰 오류 누출")
	}
}
func TestTimeoutAndResponseLimit(t *testing.T) {
	c := reader(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	c.http.Timeout = 20 * time.Millisecond
	if _, err := c.GetVolume(context.Background(), "v1"); err == nil {
		t.Fatal("제한시간 미적용")
	}
	c = reader(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, strings.Repeat("x", (4<<20)+1)) })
	if _, err := c.GetVolume(context.Background(), "v1"); err == nil {
		t.Fatal("응답 크기 제한 미적용")
	}
}
