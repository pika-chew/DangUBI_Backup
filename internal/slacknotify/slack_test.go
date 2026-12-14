package slacknotify

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestWebhookPayloadAndRedirectDoNotExposeSecrets(t *testing.T) {
	for _, status := range []int{200, 302} {
		calls := 0
		client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			calls++
			body, _ := io.ReadAll(r.Body)
			if r.Method != "POST" || !strings.Contains(string(body), "백업 완료") {
				t.Fatal("알림 형식 오류")
			}
			return &http.Response{StatusCode: status, Header: http.Header{"Location": []string{"https://other.invalid/"}}, Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
		})}
		sender, err := New("https://hooks.slack.com/services/test/secret", client)
		if err != nil {
			t.Fatal(err)
		}
		err = sender.Send(context.Background(), "백업 완료")
		if (status == 200 && err != nil) || (status != 200 && err == nil) || calls != 1 {
			t.Fatal("전송 결과 또는 리다이렉트 차단 오류", err)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Fatal("비밀 주소가 오류에 노출됐습니다")
		}
	}
}
