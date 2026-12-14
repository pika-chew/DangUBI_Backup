package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDBCheckRejectsOpenStackDatabaseWithoutConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "database.json")
	if err := os.WriteFile(path, []byte(`{"host":"database.invalid","database":"cinder","username":"volume_backup_manager","credentials_file":"not-created.private.json"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if code := dbCheck([]string{"--settings", path}, &out, &errs); code != 1 || out.Len() != 0 {
		t.Fatal("기존 OpenStack DB 접속 설정 수락")
	}
}
func TestDBCheckRequiresSettings(t *testing.T) {
	var out, errs bytes.Buffer
	if dbCheck(nil, &out, &errs) != 2 {
		t.Fatal("설정 없는 접속 시도")
	}
}
