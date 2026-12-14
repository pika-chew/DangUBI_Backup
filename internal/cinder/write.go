package cinder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// WriteClient는 읽기 전용 CLI와 분리합니다. 호출자는 실행 권한과 서비스 정리를 먼저 확인해야 합니다.
type WriteClient struct{ *ReadClient }

var _ Client = (*WriteClient)(nil)

func NewWriter(o Options) (*WriteClient, error) {
	c, err := NewReader(o)
	if err != nil {
		return nil, err
	}
	return &WriteClient{c}, nil
}

// CreateError의 Uncertain은 접수 여부 확인이 필요하다는 뜻입니다. 생성 요청은 자동 재전송하지 않습니다.
type CreateError struct {
	Uncertain  bool
	StatusCode int
}

func (e *CreateError) Error() string {
	if e.Uncertain {
		return "Cinder 생성 요청의 접수 여부를 확인해야 합니다"
	}
	return fmt.Sprintf("Cinder 생성 요청이 거부됐습니다 (HTTP %d)", e.StatusCode)
}

func (c *WriteClient) create(ctx context.Context, path, kind string, fields map[string]any) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	token, err := c.token(ctx)
	if err != nil || strings.TrimSpace(token) == "" {
		return "", fmt.Errorf("생성용 토큰을 얻을 수 없습니다")
	}
	body, err := json.Marshal(map[string]any{kind: fields})
	if err != nil {
		return "", fmt.Errorf("생성 요청을 구성할 수 없습니다")
	}
	u := *c.base
	u.Path += path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("생성 요청을 구성할 수 없습니다")
	}
	req.Header.Set("X-Auth-Token", token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return "", &CreateError{Uncertain: true}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		// 프록시 오류·예상 밖 성공 응답은 실제 접수를 배제할 수 없습니다.
		rejected := res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != 408
		return "", &CreateError{Uncertain: !rejected, StatusCode: res.StatusCode}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if err != nil || len(data) > 4<<20 {
		return "", &CreateError{Uncertain: true}
	}
	var envelope map[string]struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &envelope) != nil {
		return "", &CreateError{Uncertain: true}
	}
	id := envelope[kind].ID
	if validID(id) != nil {
		return "", &CreateError{Uncertain: true}
	}
	return id, nil
}

func (c *WriteClient) CreateSnapshot(ctx context.Context, volumeID, name string) (string, error) {
	if err := validID(volumeID); err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" || len(name) > 255 {
		return "", fmt.Errorf("작업을 식별할 스냅샷 이름이 필요합니다")
	}
	return c.create(ctx, "/snapshots", "snapshot", map[string]any{"volume_id": volumeID, "name": name, "force": true})
}
func (c *WriteClient) CreateBackup(ctx context.Context, volumeID, snapshotID string, incremental bool, name string) (string, error) {
	if err := validID(volumeID); err != nil {
		return "", err
	}
	if err := validID(snapshotID); err != nil {
		return "", err
	}
	if strings.TrimSpace(name) == "" || len(name) > 255 {
		return "", fmt.Errorf("작업을 식별할 백업 이름이 필요합니다")
	}
	return c.create(ctx, "/backups", "backup", map[string]any{"volume_id": volumeID, "snapshot_id": snapshotID, "incremental": incremental, "name": name, "force": true})
}
func (c *WriteClient) SnapshotStatus(ctx context.Context, id string) (string, error) {
	v, e := c.GetSnapshot(ctx, id)
	return v.Status, e
}
func (c *WriteClient) BackupStatus(ctx context.Context, id string) (string, error) {
	v, e := c.GetBackup(ctx, id)
	return v.Status, e
}

// WaitAvailable은 이미 저장한 ID만 조회합니다. 오류나 시간 초과는 생성 재시도의 근거가 아닙니다.
func WaitAvailable(ctx context.Context, interval time.Duration, status func(context.Context) (string, error)) error {
	if interval <= 0 || status == nil {
		return fmt.Errorf("조회 간격과 조회 함수가 필요합니다")
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		s, err := status(ctx)
		if err != nil {
			return err
		}
		switch s {
		case "available":
			return nil
		case "creating", "backing-up":
		case "error":
			return fmt.Errorf("Cinder 자원이 오류 상태로 종료됐습니다")
		default:
			return fmt.Errorf("Cinder 자원 상태를 확인해야 합니다")
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
