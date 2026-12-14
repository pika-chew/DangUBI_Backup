package openstackauth

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCredentialFileReloadedOnEachSupply(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials.private.json")
	if err := os.WriteFile(path, []byte(`{"method":"password","user_id":"test-user","password":"first-mock-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	provider := FileCredentials(path)
	c, err := provider(context.Background())
	if err != nil || c.Password != "first-mock-secret" {
		t.Fatal("인증 파일 읽기 실패")
	}
	if err := os.WriteFile(path, []byte(`{"method":"password","user_id":"test-user","password":"second-mock-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = provider(context.Background())
	if err != nil || c.Password != "second-mock-secret" {
		t.Fatal("인증 파일 갱신 미반영")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := provider(ctx); err == nil {
		t.Fatal("취소된 파일 읽기")
	}
}
