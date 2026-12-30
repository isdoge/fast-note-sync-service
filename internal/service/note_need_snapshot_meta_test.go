package service_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/haierkeys/fast-note-sync-service/internal/domain"
	"github.com/haierkeys/fast-note-sync-service/internal/model"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
	"github.com/stretchr/testify/require"
)

// TestNoteService_ListNeedSnapshot_ToleratesGhostNote 验证启动历史续扫改走元数据查询后：
// 同一用户库里同时存在缺 content.txt 的幽灵笔记和正常笔记时，ListNeedSnapshot 返回两条
// 元数据且不报错；原有筛选条件（排除 delete、仅保留 content_hash != content_last_snapshot_hash）
// 保持不变。使用真实 SQLite DAO 临时库，确保覆盖 toDomain 读盘报错的真实路径。
func TestNoteService_ListNeedSnapshot_ToleratesGhostNote(t *testing.T) {
	noteSvc, _, _, noteRepo, _, _, daoInst, _ := collisionServicesWithDAO(t)
	ctx := context.Background()
	const uid = int64(1)
	const vaultID = int64(1)

	// 正常笔记：经仓储创建，磁盘上存在 content.txt；内容哈希与快照哈希不同，应被续扫命中。
	normal, err := noteRepo.Create(ctx, &domain.Note{
		VaultID:     vaultID,
		Action:      domain.NoteActionCreate,
		Path:        "notes/normal.md",
		PathHash:    util.EncodeHash32("notes/normal.md"),
		Content:     "正常正文",
		ContentHash: "hash-normal",
		Size:        12,
	}, uid)
	require.NoError(t, err)

	// 幽灵笔记：直接插库且不写 content.txt，满足 content_hash != content_last_snapshot_hash。
	userDB := daoInst.ResolveDB("user_" + fmt.Sprint(uid))
	require.NoError(t, userDB.AutoMigrate(&model.Note{}))
	ghost := model.Note{
		VaultID:                 vaultID,
		Action:                  "create",
		Path:                    "notes/ghost.md",
		PathHash:                util.EncodeHash32("notes/ghost.md"),
		ContentHash:             "hash-ghost",
		ContentLastSnapshotHash: "",
		Size:                    10,
		Version:                 1,
	}
	require.NoError(t, userDB.Create(&ghost).Error)

	_, exists, err := daoInst.LoadContentFromFile(daoInst.GetNoteFolderPath(uid, ghost.ID), "content.txt")
	require.NoError(t, err)
	require.False(t, exists, "幽灵笔记不应存在 content.txt")

	// 原筛选条件仍需生效：已删除行与哈希一致的行都不应返回。
	excluded := []model.Note{
		{
			VaultID:                 vaultID,
			Action:                  "delete",
			Path:                    "notes/deleted.md",
			PathHash:                util.EncodeHash32("notes/deleted.md"),
			ContentHash:             "hash-deleted",
			ContentLastSnapshotHash: "",
			Size:                    1,
			Version:                 1,
		},
		{
			VaultID:                 vaultID,
			Action:                  "modify",
			Path:                    "notes/unchanged.md",
			PathHash:                util.EncodeHash32("notes/unchanged.md"),
			ContentHash:             "hash-same",
			ContentLastSnapshotHash: "hash-same",
			Size:                    1,
			Version:                 1,
		},
	}
	require.NoError(t, userDB.Create(&excluded).Error)

	notes, err := noteSvc.ListNeedSnapshot(ctx, uid)
	require.NoError(t, err)
	require.Len(t, notes, 2)

	got := make(map[string]int64, len(notes))
	for _, n := range notes {
		got[n.Path] = n.ID
		require.Empty(t, n.Content, "ListNeedSnapshot 只返回元数据，不应读取正文")
	}
	require.Equal(t, ghost.ID, got["notes/ghost.md"])
	require.Equal(t, normal.ID, got["notes/normal.md"])
	require.NotContains(t, got, "notes/deleted.md")
	require.NotContains(t, got, "notes/unchanged.md")
}
