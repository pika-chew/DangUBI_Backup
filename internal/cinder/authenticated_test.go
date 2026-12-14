package cinder

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
	"volume-backup-manager/internal/openstackauth"
)

func TestProjectlessBlockStorageCatalogRead(t *testing.T) {
	reads := 0
	h := &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "identity.invalid" {
			w.Header().Set("X-Subject-Token", "mock-token")
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"token":{"project":{"id":"project"},"expires_at":%q,"catalog":[{"type":"block-storage","endpoints":[{"region":"RegionOne","interface":"internal","url":"http://volume.invalid/v3"}]}]}}`, time.Now().Add(time.Hour).Format(time.RFC3339))
			return
		}
		reads++
		if r.Method != "GET" || r.URL.Path != "/v3/project/volumes/v1" || r.Header.Get("X-Auth-Token") != "mock-token" {
			t.Error("고정된 프로젝트로 조회하지 않았습니다")
		}
		fmt.Fprint(w, `{"volume":{"id":"v1","status":"in-use","size":30}}`)
	})}}
	a, e := openstackauth.New(openstackauth.Options{AuthURL: "http://identity.invalid/v3", ProjectID: "project", Region: "RegionOne", Interface: "internal", AllowHTTP: true, HTTPClient: h, Credentials: func(context.Context) (openstackauth.Credentials, error) {
		return openstackauth.Credentials{Method: "password", UserID: "user", Password: "mock-secret"}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	c, e := NewAuthenticatedReader(context.Background(), a, h, time.Second, true)
	if e != nil {
		t.Fatal(e)
	}
	if v, e := c.GetVolume(context.Background(), "v1"); e != nil || v.Size != 30 || reads != 1 {
		t.Fatal(e)
	}
}

func TestAuthenticationRefreshWiredToReadOnlyCinder(t *testing.T) {
	for _, code := range []int{401, 403} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			authCalls, readCalls := 0, 0
			h := &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Host == "identity.invalid" {
					authCalls++
					w.Header().Set("X-Subject-Token", fmt.Sprintf("token-%d", authCalls))
					w.WriteHeader(201)
					fmt.Fprintf(w, `{"token":{"project":{"id":"project"},"expires_at":%q,"catalog":[{"type":"volumev3","endpoints":[{"region":"RegionOne","interface":"internal","url":"https://volume.invalid/v3/project"}]}]}}`, time.Now().Add(time.Hour).Format(time.RFC3339))
					return
				}
				readCalls++
				if r.Method != "GET" {
					t.Error("읽기 외 요청")
				}
				if readCalls == 1 {
					w.WriteHeader(code)
					return
				}
				if r.Header.Get("X-Auth-Token") != "token-2" {
					t.Error("갱신 토큰 누락")
				}
				fmt.Fprint(w, `{"volume":{"id":"v1","status":"in-use","size":30}}`)
			})}}
			a, err := openstackauth.New(openstackauth.Options{AuthURL: "https://identity.invalid/v3", ProjectID: "project", Region: "RegionOne", Interface: "internal", HTTPClient: h, Credentials: func(context.Context) (openstackauth.Credentials, error) {
				return openstackauth.Credentials{Method: "password", UserID: "user", Password: "mock-secret"}, nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			c, err := NewAuthenticatedReader(context.Background(), a, h, time.Second, false)
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.GetVolume(context.Background(), "v1")
			if code == 401 {
				if err != nil || authCalls != 2 || readCalls != 2 {
					t.Fatalf("제한 재인증 실패: %v", err)
				}
			} else if err == nil || authCalls != 1 || readCalls != 1 {
				t.Fatal("권한 오류 반복")
			}
		})
	}
}

func TestPersistentUnauthorizedRetriesOnlyOnce(t *testing.T) {
	requests, invalidations := 0, 0
	c := reader(t, func(w http.ResponseWriter, r *http.Request) { requests++; w.WriteHeader(401) })
	c.rejectToken = func(string) { invalidations++ }
	if _, err := c.GetVolume(context.Background(), "v1"); err == nil || requests != 2 || invalidations != 1 {
		t.Fatal("401 무한 재시도 또는 오류 누락")
	}
}

func TestChangedCatalogDoesNotSendNewTokenToOldEndpoint(t *testing.T) {
	authCalls, readCalls := 0, 0
	h := &http.Client{Transport: handlerTransport{handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "identity.invalid" {
			authCalls++
			host := "volume.invalid"
			if authCalls > 1 {
				host = "new-volume.invalid"
			}
			w.Header().Set("X-Subject-Token", fmt.Sprintf("token-%d", authCalls))
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"token":{"project":{"id":"project"},"expires_at":%q,"catalog":[{"type":"volumev3","endpoints":[{"region":"RegionOne","interface":"internal","url":"https://%s/v3/project"}]}]}}`, time.Now().Add(time.Hour).Format(time.RFC3339), host)
			return
		}
		readCalls++
		w.WriteHeader(401)
	})}}
	a, err := openstackauth.New(openstackauth.Options{AuthURL: "https://identity.invalid/v3", ProjectID: "project", Region: "RegionOne", Interface: "internal", HTTPClient: h, Credentials: func(context.Context) (openstackauth.Credentials, error) {
		return openstackauth.Credentials{Method: "password", UserID: "user", Password: "mock-secret"}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewAuthenticatedReader(context.Background(), a, h, time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetVolume(context.Background(), "v1"); err == nil || authCalls != 2 || readCalls != 1 {
		t.Fatal("접속점 변경 후 이전 주소로 토큰을 전송했습니다")
	}
}
