package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"volume-backup-manager/internal/cinder"
	"volume-backup-manager/internal/config"
)

type fakeReader struct {
	fail    bool
	volumes int
	lists   int
}

func (f *fakeReader) GetVolume(ctx context.Context, id string) (cinder.Volume, error) {
	f.volumes++
	if f.fail {
		return cinder.Volume{}, fmt.Errorf("모의 조회 실패")
	}
	return cinder.Volume{ID: id, Status: "in-use", Size: 30}, nil
}
func (f *fakeReader) GetSnapshot(context.Context, string) (cinder.Snapshot, error) {
	return cinder.Snapshot{}, fmt.Errorf("시험에 없는 요청")
}
func (f *fakeReader) GetBackup(context.Context, string) (cinder.Backup, error) {
	return cinder.Backup{}, fmt.Errorf("시험에 없는 요청")
}
func (f *fakeReader) ListBackups(context.Context, string) ([]cinder.Backup, error) {
	f.lists++
	if f.fail {
		return nil, fmt.Errorf("모의 목록 실패")
	}
	return nil, nil
}

func connectionFile(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	targets := config.Defaults()
	targets[1].VolumeID = "fixture-volume"
	data, err := json.Marshal(targets)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "targets.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "connection.json")
	data = []byte(`{"auth_url":"https://identity.invalid/v3","project_id":"project","region":"RegionOne","interface":"internal","credentials_file":"credentials.private.json","targets_file":"targets.json"}`)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestDefaultsNeedsNoCredentials(t *testing.T) {
	var out, errs bytes.Buffer
	code := run([]string{"defaults"}, &out, &errs, func(context.Context, config.Connection) (cinder.Reader, error) {
		t.Fatal("기본값 출력 중 인증")
		return nil, nil
	})
	if code != 0 || !strings.Contains(out.String(), `"automatic": false`) {
		t.Fatal("기본값 출력 실패")
	}
}
func TestStatusReportsCinderNotManagerHistory(t *testing.T) {
	path := connectionFile(t)
	var out, errs bytes.Buffer
	fake := &fakeReader{}
	code := run([]string{"status", "--connection", path}, &out, &errs, func(ctx context.Context, c config.Connection) (cinder.Reader, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("전체 기한 미설정")
		}
		if !filepath.IsAbs(c.CredentialsFile) {
			t.Error("상대 경로 해석 실패")
		}
		return fake, nil
	})
	if code != 0 || fake.volumes != 1 || !strings.Contains(out.String(), "미설정") || !strings.Contains(out.String(), "Galera 이력 미연결") {
		t.Fatalf("조회 구분 실패: %s %s", out.String(), errs.String())
	}
}
func TestListEmptyAndErrorsHaveNoPartialOutput(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprint(failure), func(t *testing.T) {
			var out, errs bytes.Buffer
			fake := &fakeReader{fail: failure}
			code := run([]string{"list", "--connection", connectionFile(t), "jenkins"}, &out, &errs, func(context.Context, config.Connection) (cinder.Reader, error) { return fake, nil })
			if failure {
				if code != 1 || out.Len() != 0 {
					t.Fatal("실패 목록의 부분 출력")
				}
			} else if code != 0 || !strings.Contains(out.String(), `"백업": []`) {
				t.Fatal("빈 목록 출력 실패")
			}
		})
	}
}
func TestInvalidCommandsNeverAuthenticate(t *testing.T) {
	path := connectionFile(t)
	for _, args := range [][]string{{"run", "jenkins"}, {"status", "--connection", path, "unknown"}, {"list", "--connection", path, "mysql"}, {"list", "--connection", path}, {"status", "jenkins", "--connection", path}} {
		var out, errs bytes.Buffer
		code := run(args, &out, &errs, func(context.Context, config.Connection) (cinder.Reader, error) {
			t.Error("잘못된 요청에서 인증")
			return nil, nil
		})
		if code != 2 {
			t.Fatalf("인자 오류 종료 코드: %v %d", args, code)
		}
	}
}
func TestUnconfiguredTargetRequiresNoAuthentication(t *testing.T) {
	var out, errs bytes.Buffer
	code := run([]string{"status", "--connection", connectionFile(t), "mysql"}, &out, &errs, func(context.Context, config.Connection) (cinder.Reader, error) {
		t.Error("볼륨 미설정인데 인증")
		return nil, nil
	})
	if code != 0 || !strings.Contains(out.String(), "미설정") {
		t.Fatal("미설정 대상 상태 오류")
	}
}
