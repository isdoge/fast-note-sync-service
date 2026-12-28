#!/bin/sh

# 检查环境变量
if [ -z "$P_NAME" ] || [ -z "$P_BIN" ]; then
    echo "Error: P_NAME or P_BIN not set"
    exit 1
fi

# 切换目录
cd "/${P_NAME}/" || { echo "Failed to cd to /${P_NAME}/"; exit 1; }

# 创建日志目录和文件
mkdir -p storage/logs || { echo "Failed to create logs dir"; exit 1; }
if [ -f storage/logs/c.log ]; then
    mv storage/logs/c.log "storage/logs/c_$(date '+%Y%m%d%H%M%S').log" || { echo "Failed to rename log"; exit 1; }
fi

# 使用命名管道 + 信号转发运行程序：
# 1. docker stop/restart 发给 PID 1 的 SIGTERM/SIGINT 会立即转发给 Go 主进程，触发优雅关闭（避免误报非正常退出）
# 2. 原地升级 syscall.Exec 复用同一 APP_PID 与标准输出管道，日志继续写入 c.log 与 docker logs
FIFO="/tmp/fns-log-$$.fifo"
rm -f "$FIFO"
mkfifo "$FIFO" || { echo "Failed to create log fifo"; exit 1; }

tee storage/logs/c.log < "$FIFO" &
TEE_PID=$!

"/${P_NAME}/${P_BIN}" run > "$FIFO" 2>&1 &
APP_PID=$!

forward_signal() {
    kill -TERM "$APP_PID" 2>/dev/null || true
}
trap forward_signal TERM INT

wait "$APP_PID"
STATUS=$?
wait "$TEE_PID" 2>/dev/null || true
rm -f "$FIFO"
exit "$STATUS"
