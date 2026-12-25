// Package domain 定义领域模型和接口
package domain

import (
	"context"
	"time"
)

// SettingHistory 配置历史领域模型
type SettingHistory struct {
	ID            int64
	SettingID     int64
	VaultID       int64
	Path          string
	PathHash      string
	Content       string
	ContentHash   string
	Size          int64
	ClientName    string
	ClientType    string
	ClientVersion string
	Version       int64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// SettingHistoryRepository 配置历史仓储接口
type SettingHistoryRepository interface {
	GetByID(ctx context.Context, id, uid int64) (*SettingHistory, error)
	GetBySettingIDAndVersion(ctx context.Context, settingID, version, uid int64) (*SettingHistory, error)
	Create(ctx context.Context, history *SettingHistory, uid int64) (*SettingHistory, error)
	ListBySettingID(ctx context.Context, settingID int64, page, pageSize int, uid int64) ([]*SettingHistory, int64, error)
	GetLatestVersion(ctx context.Context, settingID, uid int64) (int64, error)
	MigrateSetting(ctx context.Context, oldSettingID, newSettingID int64, newPath, newPathHash string, uid int64) error
	DeleteExcessBySettingID(ctx context.Context, settingID int64, keepVersions int, uid int64) error
	DeleteByVaultID(ctx context.Context, vaultID, uid int64) error
}
