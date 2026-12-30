package websocket_router

import (
	"context"
	"sync"

	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

// 仅在当页副本中回填正文，避免未确认末页时重传队列长期持有整库正文。
// 重传会重新读盘；读不到或已换版时不能把空白或新版正文配上旧哈希发出去。
func fillSyncNotePage(ctx context.Context, queued []dto.WSQueuedMessage, fill func(context.Context, int64) (*dto.NoteDTO, error)) ([]dto.WSQueuedMessage, bool) {
	page := append([]dto.WSQueuedMessage(nil), queued...)
	var wg sync.WaitGroup
	for i, msg := range queued {
		if msg.NoteID == 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			note, ok := msg.Data.(dto.NoteSyncModifyMessage)
			if !ok {
				page[i].Data = nil
				return
			}
			// Submit 在取消时可能先于任务返回。任务只写私有变量，成功后才发布给当页。
			var current *dto.NoteDTO
			err := noteContentFillPool.Submit(ctx, func(taskCtx context.Context) error {
				var err error
				current, err = fill(taskCtx, msg.NoteID)
				return err
			})
			if err != nil || current == nil || current.ID != msg.NoteID || current.Path != note.Path {
				page[i].Data = nil
				return
			}
			// 建队后发生编辑或软删除时，同一条记录的状态和正文必须一起刷新。
			// 不把读取失败推断成删除，也不把改名后的正文写到旧路径。
			if current.Action == "delete" {
				page[i].Action = NoteSyncDelete
				page[i].Data = dto.NoteSyncDeleteMessage{
					Path: current.Path, PathHash: current.PathHash, ContentHash: current.ContentHash,
					Ctime: current.Ctime, Mtime: current.Mtime, Size: current.Size,
					UpdatedTimestamp: current.UpdatedTimestamp, Revision: current.Revision,
				}
				return
			}
			hash := util.EncodeHash32(current.Content)
			if current.ContentHash != "" && current.ContentHash != hash &&
				!(util.HasNonBMPRune(current.Content) && util.EncodeHash32Codepoint(current.Content) == current.ContentHash) {
				page[i].Data = nil
				return
			}
			page[i].Data = dto.NoteSyncModifyMessage{
				Path: current.Path, PathHash: current.PathHash, Content: current.Content,
				ContentHash: hash, Ctime: current.Ctime, Mtime: current.Mtime,
				UpdatedTimestamp: current.UpdatedTimestamp, Revision: current.Revision,
			}
		}()
	}
	wg.Wait()
	for _, msg := range page {
		if msg.NoteID != 0 && msg.Data == nil {
			return nil, false
		}
	}
	return page, true
}
