// Package cinder은 Cinder API 연결 규약과 읽기 전용 클라이언트를 제공합니다.
package cinder

import "context"

type Client interface {
	CreateSnapshot(context.Context, string, string) (string, error)
	SnapshotStatus(context.Context, string) (string, error)
	CreateBackup(context.Context, string, string, bool, string) (string, error)
	BackupStatus(context.Context, string) (string, error)
}

type Reader interface {
	GetVolume(context.Context, string) (Volume, error)
	GetSnapshot(context.Context, string) (Snapshot, error)
	GetBackup(context.Context, string) (Backup, error)
	ListBackups(context.Context, string) ([]Backup, error)
}
