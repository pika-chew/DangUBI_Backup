package cinder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestCreateRequests(t *testing.T) {
	for _, incremental := range []bool{false, true} {
		calls := 0
		c := &WriteClient{reader(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			if r.Method != "POST" || r.Header.Get("X-Auth-Token") != "mock-token" {
				t.Error("요청 헤더 오류")
			}
			var body map[string]map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Fatal("요청 본문 오류")
			}
			kind, id := "snapshot", "s1"
			if r.URL.Path == "/v3/project/backups" {
				kind, id = "backup", "b1"
				if body[kind]["snapshot_id"] != "s1" || body[kind]["incremental"] != incremental {
					t.Error("백업 원본 또는 방식 오류")
				}
			} else if r.URL.Path != "/v3/project/snapshots" {
				t.Error("경로 오류")
			}
			if body[kind]["volume_id"] != "v1" || body[kind]["force"] != true || body[kind]["name"] != "job1" {
				t.Error("생성 항목 오류")
			}
			w.WriteHeader(202)
			fmt.Fprintf(w, `{"%s":{"id":"%s"}}`, kind, id)
		})}
		if id, e := c.CreateSnapshot(context.Background(), "v1", "job1"); e != nil || id != "s1" {
			t.Fatalf("스냅샷: %s %v", id, e)
		}
		if id, e := c.CreateBackup(context.Background(), "v1", "s1", incremental, "job1"); e != nil || id != "b1" {
			t.Fatalf("백업: %s %v", id, e)
		}
		if calls != 2 {
			t.Fatal("생성 요청 횟수 오류")
		}
	}
}
func TestCreateNeverRetries(t *testing.T) {
	for _, code := range []int{401, 403, 408, 429, 500, 302, 200, 202} {
		calls := 0
		c := &WriteClient{reader(t, func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(code)
			fmt.Fprint(w, `{"secret":"숨김"}`)
		})}
		_, e := c.CreateSnapshot(context.Background(), "v1", "job1")
		var ce *CreateError
		if !errors.As(e, &ce) || calls != 1 {
			t.Fatalf("코드 %d: %v 횟수 %d", code, e, calls)
		}
		want := !(code >= 400 && code < 500 && code != 408)
		if ce.Uncertain != want {
			t.Fatalf("코드 %d 접수 판단 오류", code)
		}
	}
}
func TestCreateValidationAndCancellation(t *testing.T) {
	calls := 0
	c := &WriteClient{reader(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls > 0 {
			t.Error("전송하면 안 됩니다")
		}
	})}
	if _, e := c.CreateBackup(context.Background(), "v1", "", false, "job1"); e == nil {
		t.Fatal("스냅샷 누락 허용")
	}
	if _, e := c.CreateSnapshot(context.Background(), "v1", ""); e == nil {
		t.Fatal("이름 누락 허용")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := c.CreateSnapshot(ctx, "v1", "job1"); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestCreateInterruptedResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	c := &WriteClient{reader(t, func(w http.ResponseWriter, r *http.Request) { calls++; cancel() })}
	_, e := c.CreateSnapshot(ctx, "v1", "job1")
	var ce *CreateError
	if !errors.As(e, &ce) || !ce.Uncertain || calls != 1 {
		t.Fatalf("단절 처리 오류: %v", e)
	}
}
func TestWaitAvailable(t *testing.T) {
	n := 0
	if e := WaitAvailable(context.Background(), time.Nanosecond, func(context.Context) (string, error) {
		n++
		if n == 1 {
			return "creating", nil
		}
		return "available", nil
	}); e != nil || n != 2 {
		t.Fatal(e)
	}
	for _, s := range []string{"error", "deleting", "unknown"} {
		if e := WaitAvailable(context.Background(), time.Nanosecond, func(context.Context) (string, error) { return s, nil }); e == nil {
			t.Fatal("상태 확인 누락")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := WaitAvailable(ctx, time.Hour, func(context.Context) (string, error) { cancel(); return "creating", nil })
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
