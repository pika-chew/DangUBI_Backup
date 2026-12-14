package cinder

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Volume struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Size       int    `json:"size"`
	VolumeType string `json:"volume_type"`
}
type Snapshot struct {
	Name      string `json:"name"`
	CreatedAt string `json:"created_at"`
	ID        string `json:"id"`
	VolumeID  string `json:"volume_id"`
	Status    string `json:"status"`
}
type Backup struct {
	DataTimestamp       string  `json:"data_timestamp"`
	ID                  string  `json:"id"`
	VolumeID            string  `json:"volume_id"`
	SnapshotID          *string `json:"snapshot_id"`
	Status              string  `json:"status"`
	CreatedAt           string  `json:"created_at"`
	IsIncremental       *bool   `json:"is_incremental"`
	HasDependentBackups *bool   `json:"has_dependent_backups"`
	// 부모 정보가 생략된 응답은 전체백업으로 추정하지 않습니다.
	ParentID *string `json:"parent_id"`
}

type Options struct {
	Endpoint    string
	ProjectID   string
	Token       func(context.Context) (string, error)
	RejectToken func(string)
	HTTPClient  *http.Client
	Timeout     time.Duration
	AllowHTTP   bool
}
type ReadClient struct {
	base        *url.URL
	token       func(context.Context) (string, error)
	http        *http.Client
	rejectToken func(string)
}

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
var _ Reader = (*ReadClient)(nil)

// NewReader는 프로젝트 경로가 명시된 v3 endpoint만 허용합니다. 실제 인증은 호출자가 제공합니다.
func NewReader(o Options) (*ReadClient, error) {
	u, err := url.Parse(o.Endpoint)
	if err != nil || u == nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return nil, fmt.Errorf("Cinder 접속 주소가 올바르지 않습니다")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && o.AllowHTTP) {
		return nil, fmt.Errorf("HTTPS 또는 명시적으로 허용한 내부 HTTP 주소가 필요합니다")
	}
	if !identifier.MatchString(o.ProjectID) || strings.TrimRight(u.Path, "/") != "/v3/"+o.ProjectID {
		return nil, fmt.Errorf("접속 주소의 프로젝트가 지정한 프로젝트와 다릅니다")
	}
	if o.Token == nil {
		return nil, fmt.Errorf("토큰 공급 함수가 필요합니다")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	h := http.Client{}
	if o.HTTPClient != nil {
		h = *o.HTTPClient
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	h.Timeout = o.Timeout
	// 다른 주소로 토큰이 전달되지 않도록 모든 리다이렉트를 거부합니다.
	h.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &ReadClient{base: u, token: o.Token, http: &h, rejectToken: o.RejectToken}, nil
}

type APIError struct{ StatusCode int }

func (e *APIError) Error() string {
	switch e.StatusCode {
	case 401:
		return "Cinder 인증이 만료됐거나 거부됐습니다 (401)"
	case 403:
		return "Cinder 조회 권한이 없습니다 (403)"
	case 404:
		return "Cinder 자원을 찾을 수 없습니다 (404)"
	case 429:
		return "Cinder 요청 한도에 도달했습니다 (429)"
	default:
		return fmt.Sprintf("Cinder 조회가 실패했습니다 (HTTP %d)", e.StatusCode)
	}
}

func (c *ReadClient) get(ctx context.Context, path string, query url.Values, out any) error {
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.getOnce(ctx, path, query, out)
		api, ok := err.(*APIError)
		if !ok || api.StatusCode != 401 || c.rejectToken == nil || attempt == 1 {
			return err
		}
		c.rejectToken(token)
	}
	return fmt.Errorf("인증 재시도 횟수를 초과했습니다")
}

func (c *ReadClient) getOnce(ctx context.Context, path string, query url.Values, out any) (string, error) {
	token, err := c.token(ctx)
	if err != nil || strings.TrimSpace(token) == "" {
		return "", fmt.Errorf("조회용 토큰을 얻을 수 없습니다")
	}
	u := *c.base
	u.Path += path
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return token, fmt.Errorf("조회 요청을 구성할 수 없습니다")
	}
	req.Header.Set("X-Auth-Token", token)
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return token, fmt.Errorf("조회가 취소되거나 제한시간을 초과했습니다: %w", ctx.Err())
		}
		return token, fmt.Errorf("Cinder 통신 실패 또는 요청 제한시간 초과")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return token, &APIError{StatusCode: res.StatusCode}
	}
	const maxBody = 4 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return token, fmt.Errorf("조회 응답을 읽을 수 없거나 크기 제한을 초과했습니다")
	}
	if err := json.Unmarshal(body, out); err != nil {
		return token, fmt.Errorf("Cinder 응답 JSON이 올바르지 않습니다")
	}
	return token, nil
}
func validID(id string) error {
	if !identifier.MatchString(id) {
		return fmt.Errorf("자원 식별자가 올바르지 않습니다")
	}
	return nil
}
func (c *ReadClient) GetVolume(ctx context.Context, id string) (Volume, error) {
	var out struct {
		Volume Volume `json:"volume"`
	}
	if err := validID(id); err != nil {
		return out.Volume, err
	}
	if err := c.get(ctx, "/volumes/"+id, nil, &out); err != nil {
		return Volume{}, err
	}
	if out.Volume.ID != id || out.Volume.Status == "" {
		return Volume{}, fmt.Errorf("볼륨 응답의 식별자 또는 상태가 올바르지 않습니다")
	}
	return out.Volume, nil
}
func (c *ReadClient) GetSnapshot(ctx context.Context, id string) (Snapshot, error) {
	var out struct {
		Snapshot Snapshot `json:"snapshot"`
	}
	if err := validID(id); err != nil {
		return out.Snapshot, err
	}
	if err := c.get(ctx, "/snapshots/"+id, nil, &out); err != nil {
		return Snapshot{}, err
	}
	if out.Snapshot.ID != id || out.Snapshot.Status == "" || out.Snapshot.VolumeID == "" {
		return Snapshot{}, fmt.Errorf("스냅샷 응답의 필수 정보가 없습니다")
	}
	return out.Snapshot, nil
}
func (c *ReadClient) GetBackup(ctx context.Context, id string) (Backup, error) {
	var out struct {
		Backup Backup `json:"backup"`
	}
	if err := validID(id); err != nil {
		return out.Backup, err
	}
	if err := c.get(ctx, "/backups/"+id, nil, &out); err != nil {
		return Backup{}, err
	}
	if out.Backup.ID != id || out.Backup.Status == "" || out.Backup.VolumeID == "" {
		return Backup{}, fmt.Errorf("백업 응답의 필수 정보가 없습니다")
	}
	return out.Backup, nil
}

// ListBackups는 프로젝트 전체 페이지를 조회한 후 볼륨을 필터링합니다.
// 중간 오류·중복 ID·반복 페이지가 있으면 부분 목록을 정상 결과로 반환하지 않습니다.
func (c *ReadClient) ListBackups(ctx context.Context, volumeID string) ([]Backup, error) {
	if err := validID(volumeID); err != nil {
		return nil, err
	}
	var result []Backup
	seen := map[string]bool{}
	marker := ""
	for page := 0; page < 1000; page++ {
		query := url.Values{"limit": {"100"}, "sort_key": {"id"}, "sort_dir": {"asc"}}
		if marker != "" {
			query.Set("marker", marker)
		}
		var out struct {
			Backups *[]Backup `json:"backups"`
		}
		if err := c.get(ctx, "/backups/detail", query, &out); err != nil {
			return nil, err
		}
		if out.Backups == nil {
			return nil, fmt.Errorf("백업 목록 필드가 없습니다")
		}
		if len(*out.Backups) == 0 {
			return result, nil
		}
		for _, b := range *out.Backups {
			if validID(b.ID) != nil || b.VolumeID == "" || b.Status == "" || seen[b.ID] {
				return nil, fmt.Errorf("백업 목록 필수 정보 누락 또는 중복이 있습니다")
			}
			seen[b.ID] = true
			marker = b.ID
			if b.VolumeID == volumeID {
				result = append(result, b)
			}
		}
	}
	return nil, fmt.Errorf("백업 목록의 최대 페이지 수를 초과했습니다")
}
