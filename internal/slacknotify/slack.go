// Package slacknotify는 Incoming Webhook을 사용하며 연결 정보를 출력하지 않습니다.
package slacknotify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"volume-backup-manager/internal/config"
)

type Sender struct {
	endpoint string
	client   *http.Client
}

func Load(path string) (*Sender, error) {
	var secret struct {
		URL string `json:"webhook_url"`
	}
	if err := config.ReadJSON(path, true, &secret); err != nil {
		return nil, err
	}
	return New(secret.URL, nil)
}
func New(endpoint string, client *http.Client) (*Sender, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host != "hooks.slack.com" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !strings.HasPrefix(u.Path, "/services/") {
		return nil, fmt.Errorf("Slack Incoming Webhook 주소 형식 오류")
	}
	h := http.Client{}
	if client != nil {
		h = *client
	}
	h.Timeout = 10 * time.Second
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Sender{endpoint: endpoint, client: &h}, nil
}
func (s *Sender) Send(ctx context.Context, text string) error {
	if strings.TrimSpace(text) == "" || len(text) > 10000 {
		return fmt.Errorf("알림 내용 형식 오류")
	}
	data, _ := json.Marshal(map[string]string{"text": text})
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("Slack 요청 구성 실패")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := s.client.Do(request)
	if err != nil {
		return fmt.Errorf("Slack 전송 결과 확인 불가")
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1024))
	if err != nil || response.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "ok" {
		return fmt.Errorf("Slack 알림이 수락되지 않았습니다 (HTTP %d)", response.StatusCode)
	}
	return nil
}
