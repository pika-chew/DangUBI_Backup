package cinder

import (
	"context"
	"fmt"
	"net/http"
)

func (c *WriteClient) DeleteSnapshot(ctx context.Context, id string) error {
	if err := validID(id); err != nil {
		return err
	}
	token, err := c.token(ctx)
	if err != nil {
		return fmt.Errorf("삭제용 인증을 얻을 수 없습니다")
	}
	u := *c.base
	u.Path += "/snapshots/" + id
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("X-Auth-Token", token)
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("임시 스냅샷 삭제 접수 여부 확인 필요")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusAccepted || response.StatusCode == http.StatusNotFound {
		return nil
	}
	return &APIError{StatusCode: response.StatusCode}
}

// DeleteBackup는 호출자가 소유권·보존·증분 의존 관계를 대조한 단일 백업만 삭제합니다.
func (c *WriteClient) DeleteBackup(ctx context.Context, id string) error {
	if err := validID(id); err != nil {
		return err
	}
	token, err := c.token(ctx)
	if err != nil || token == "" {
		return fmt.Errorf("삭제용 인증을 얻을 수 없습니다")
	}
	u := *c.base
	u.Path += "/backups/" + id
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return err
	}
	request.Header.Set("X-Auth-Token", token)
	response, err := c.http.Do(request)
	if err != nil {
		return fmt.Errorf("백업 삭제 접수 여부 확인 필요")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusAccepted || response.StatusCode == http.StatusNotFound {
		return nil
	}
	return &APIError{StatusCode: response.StatusCode}
}
