//go:build race

package server

// raceEnabled 标记竞态检测构建；其墙钟耗时约为正常的 10 倍，不能用于性能阈值。
const raceEnabled = true
