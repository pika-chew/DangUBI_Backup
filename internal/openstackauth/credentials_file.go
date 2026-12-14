package openstackauth

import (
	"context"
	"volume-backup-manager/internal/config"
)

// FileCredentials는 인증·갱신 시 파일을 다시 읽고 생성·수정은 하지 않습니다.
func FileCredentials(path string) func(context.Context) (Credentials, error) {
	return func(ctx context.Context) (Credentials, error) {
		if err := ctx.Err(); err != nil {
			return Credentials{}, err
		}
		var c Credentials
		if err := config.ReadJSON(path, true, &c); err != nil {
			return Credentials{}, err
		}
		return c, nil
	}
}
