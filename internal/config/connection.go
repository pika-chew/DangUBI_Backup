package config

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type Connection struct {
	AuthURL         string `json:"auth_url"`
	ProjectID       string `json:"project_id"`
	Region          string `json:"region"`
	Interface       string `json:"interface"`
	AllowHTTP       bool   `json:"allow_http"`
	CredentialsFile string `json:"credentials_file"`
	TargetsFile     string `json:"targets_file"`
	TimeoutSeconds  int    `json:"timeout_seconds"`
}

// ReadJSON은 오류에 파일 내용이나 실제 경로를 포함하지 않습니다.
func ReadJSON(path string, private bool, out any) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("설정 파일을 읽을 수 없거나 일반 파일이 아닙니다")
	}
	if private && runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("자격정보 파일은 다른 사용자·그룹의 접근을 제한하십시오")
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("설정 파일 열기 실패")
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return fmt.Errorf("설정 파일이 조회 중 변경됐습니다")
	}
	if private && runtime.GOOS != "windows" && opened.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("자격정보 파일 접근 권한이 올바르지 않습니다")
	}
	const maxSize = 64 << 10
	body, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(body) > maxSize {
		return fmt.Errorf("설정 파일 읽기 또는 크기 제한 오류")
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(out) != nil {
		return fmt.Errorf("설정 JSON 형식 또는 필드가 올바르지 않습니다")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return fmt.Errorf("설정 파일에 추가 JSON이 있습니다")
	}
	return nil
}

func LoadConnection(path string) (Connection, error) {
	var c Connection
	if err := ReadJSON(path, false, &c); err != nil {
		return c, err
	}
	if c.AuthURL == "" || c.ProjectID == "" || c.Region == "" || c.Interface == "" || c.CredentialsFile == "" || c.TargetsFile == "" {
		return c, fmt.Errorf("접속 설정의 필수 항목이 누락됐습니다")
	}
	if c.TimeoutSeconds == 0 {
		c.TimeoutSeconds = 30
	}
	if c.TimeoutSeconds < 1 || c.TimeoutSeconds > 600 {
		return c, fmt.Errorf("전체 조회 제한시간은 1~600초로 지정하십시오")
	}
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return c, fmt.Errorf("설정 기준 경로를 확인할 수 없습니다")
	}
	for _, p := range []*string{&c.CredentialsFile, &c.TargetsFile} {
		if !filepath.IsAbs(*p) {
			*p = filepath.Join(base, *p)
		}
	}
	return c, nil
}

func LoadTargets(path string) ([]Target, error) {
	var targets []Target
	if err := ReadJSON(path, false, &targets); err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("등록된 대상이 없습니다")
	}
	seen := map[string]bool{}
	for _, target := range targets {
		if err := target.Validate(); err != nil {
			return nil, err
		}
		if seen[target.Name] {
			return nil, fmt.Errorf("대상 이름이 중복됐습니다")
		}
		seen[target.Name] = true
	}
	return targets, nil
}
