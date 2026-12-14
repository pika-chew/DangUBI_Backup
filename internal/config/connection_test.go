package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReadJSONRejectsUnknownTrailingAndLargeInput(t *testing.T) {
	for _, body := range []string{`{"secret_value":"private-content"}`, `{} {}`, `{`, strings.Repeat("x", 65537)} {
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		var c Connection
		err := ReadJSON(path, false, &c)
		if err == nil || strings.Contains(err.Error(), "private-content") {
			t.Fatal("잘못된 설정 수락 또는 원문 노출")
		}
	}
}
func TestPrivateFilePermissionsAndRegularFile(t *testing.T) {
	dir := t.TempDir()
	var out map[string]any
	if ReadJSON(dir, true, &out) == nil {
		t.Fatal("디렉터리 수락")
	}
	path := filepath.Join(dir, "credentials.private.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := ReadJSON(path, true, &out); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if ReadJSON(path, true, &out) == nil {
			t.Fatal("공개 자격정보 수락")
		}
	}
}
func TestConnectionRequiresFieldsAndRejectsDuplicateTargets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "connection.json")
	if err := os.WriteFile(path, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConnection(path); err == nil {
		t.Fatal("누락 연결 설정 수락")
	}
	if err := os.WriteFile(path, []byte(`[]`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTargets(path); err == nil {
		t.Fatal("빈 대상 수락")
	}
	body := `[{"name":"same","method":"cinder","version":1,"timezone":"Asia/Seoul"},{"name":"same","method":"cinder","version":1,"timezone":"Asia/Seoul"}]`
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTargets(path); err == nil {
		t.Fatal("대상 중복 수락")
	}
}
