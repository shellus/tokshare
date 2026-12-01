// Package jsonl 提供四个采集器共用的只读增量 JSONL 读取能力：
// 支持文件截断/替换检测（大小、修改时间与已读前缀哈希），严格只处理以换行结尾的完整行。
package jsonl

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"tokshare/internal/collect"
)

const (
	prefixSampleBytes = 128
	defaultBufSize    = 64 * 1024
)

// FileHeader 描述打开的只读源文件元数据与是否需要重置状态。
type FileHeader struct {
	Path    string
	Size    int64
	ModTime int64
	Offset  int64
	Reset   bool
}

// PrefixHashAt 计算文件开头前 min(128, offset) 字节的短 SHA-256，不改变文件当前读写偏移。
// 仅哈希已消费偏移以内的前缀，避免文件小于 128 字节追加写入时误判替换。
func PrefixHashAt(f *os.File, offset int64) string {
	if f == nil || offset <= 0 {
		return ""
	}
	n := int64(prefixSampleBytes)
	if offset < n {
		n = offset
	}
	buf := make([]byte, n)
	readN, err := f.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	if readN == 0 {
		return ""
	}
	sum := sha256.Sum256(buf[:readN])
	return hex.EncodeToString(sum[:8])
}

// OpenAndSeek 只读打开源文件，对比游标与已读前缀哈希决定从游标续读还是从头重读。
// 返回 skip=true 表示文件无新增内容且无需读取。
func OpenAndSeek(src collect.Source, cur collect.Cursor, prevPrefix string) (*os.File, FileHeader, bool, error) {
	f, err := os.Open(src.Path)
	if err != nil {
		return nil, FileHeader{}, false, err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, FileHeader{}, false, err
	}
	size := fi.Size()
	modTime := fi.ModTime().UnixMilli()

	// 快速路径：路径、大小、修改时间与游标完全一致且已读到文件尾
	if cur.Path == src.Path && cur.Offset == size && cur.Size == size && cur.ModTime == modTime && size > 0 {
		f.Close()
		return nil, FileHeader{Path: src.Path, Size: size, ModTime: modTime, Offset: cur.Offset}, true, nil
	}
	if size == 0 {
		f.Close()
		reset := cur.Offset > 0 || cur.Size > 0
		return nil, FileHeader{Path: src.Path, Size: 0, ModTime: modTime, Offset: 0, Reset: reset}, !reset, nil
	}

	offset := cur.Offset
	reset := false
	switch {
	case cur.Path != src.Path:
		offset = 0
		reset = true
	case cur.Offset < 0 || cur.Offset > size:
		offset = 0
		reset = true
	case cur.Size > 0 && size < cur.Size:
		offset = 0
		reset = true
	case cur.Size > 0 && size == cur.Size && cur.ModTime > 0 && modTime != cur.ModTime:
		offset = 0
		reset = true
	case cur.Offset > 0 && prevPrefix != "":
		if PrefixHashAt(f, cur.Offset) != prevPrefix {
			offset = 0
			reset = true
		}
	}

	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		f.Close()
		return nil, FileHeader{}, false, err
	}
	return f, FileHeader{
		Path:    src.Path,
		Size:    size,
		ModTime: modTime,
		Offset:  offset,
		Reset:   reset,
	}, false, nil
}

// ScanLines 从当前文件位置读取所有以 '\n' 结尾的完整行。
// 遇到 EOF 且最后一段没有 '\n' 时，不回调也不推进 offset，留待下次轮询读取。
func ScanLines(ctx context.Context, f *os.File, startOffset int64, handle func(line []byte, nextOffset int64) error) (int64, error) {
	br := bufio.NewReaderSize(f, defaultBufSize)
	offset := startOffset
	for {
		if err := ctx.Err(); err != nil {
			return offset, err
		}
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if line[len(line)-1] != '\n' {
				if errors.Is(err, io.EOF) {
					return offset, nil
				}
			} else {
				nextOffset := offset + int64(len(line))
				if herr := handle(line, nextOffset); herr != nil {
					return offset, herr
				}
				offset = nextOffset
			}
		}
		if errors.Is(err, io.EOF) {
			return offset, nil
		}
		if err != nil {
			return offset, err
		}
	}
}
