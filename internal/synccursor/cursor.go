// Package synccursor protects incremental reads from writes that have picked
// a millisecond timestamp but have not committed in this server process yet.
//
// 写事务在闭包内先取 UpdatedTimestamp 再落库，提交可能晚于本轮 syncStartTime；
// 下轮查询用严格 > 比较，这类晚提交会被永久跳过。按 uid 登记在途写入后，
// 读入口把水位压到最早的在途写之前，下轮必重读（重复无害，客户端幂等去重）。
package synccursor

import (
	"sync"
	"time"
)

var mu sync.Mutex
var active = make(map[int64]map[int64]int)

// BeginWrite registers a writer before it can assign UpdatedTimestamp.
// The returned function must run after the database callback returns.
// BeginWrite 在写入闭包执行前登记在途写入；返回的函数必须在数据库回调返回后调用，
// 且只调用一次。
func BeginWrite(uid int64) func() {
	mu.Lock()
	start := time.Now().UnixMilli()
	if active[uid] == nil {
		active[uid] = make(map[int64]int)
	}
	active[uid][start]++
	mu.Unlock()
	// 用 once 保证重复调用 done 不会把计数减穿或在 map 已清理后 panic。
	var once sync.Once
	return func() {
		once.Do(func() {
			mu.Lock()
			defer mu.Unlock()
			writers := active[uid]
			if writers == nil {
				return
			}
			writers[start]--
			if writers[start] <= 0 {
				delete(writers, start)
			}
			if len(writers) == 0 {
				delete(active, uid)
			}
		})
	}
}

// BeforeRead is sampled before the query. The next query uses strict >,
// so include the entire boundary millisecond, even with no active writer.
// BeforeRead 在查询前取样水位。下轮查询为严格 >，所以把边界整毫秒也纳入：
// 没有在途写时取 now-1，有在途写时取最早的在途写开始时间 -1。
func BeforeRead(uid int64) int64 {
	mu.Lock()
	defer mu.Unlock()
	boundary := time.Now().UnixMilli()
	for start := range active[uid] {
		boundary = min(boundary, start)
	}
	return boundary - 1
}
