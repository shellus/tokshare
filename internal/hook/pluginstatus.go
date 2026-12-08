package hook

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"time"
	"unicode/utf8"

	"tokshare/internal/protocol"
)

const (
	maxDiagFieldDepth = 4
	maxDiagFields     = 120
	maxDiagBuckets    = 20
	maxDiagTextRunes  = 300
)

// fileStamp 用大小与修改时间识别可执行文件是否被替换。
type fileStamp struct {
	size    int64
	modTime time.Time
}

func (f fileStamp) zero() bool { return f.size == 0 && f.modTime.IsZero() }

func statFile(p string) (fileStamp, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return fileStamp{}, err
	}
	return fileStamp{size: fi.Size(), modTime: fi.ModTime()}, nil
}

// WritePluginStatus 原子写入插件状态文件（先写临时文件再改名）。
func WritePluginStatus(p string, st protocol.PluginStatus) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ReadPluginStatus 读取插件状态文件；文件不存在时返回 (nil, nil)。
func ReadPluginStatus(p string) (*protocol.PluginStatus, error) {
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st protocol.PluginStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// JSONFieldPaths 列出 JSON 文档的字段路径（数组以 [] 表示并只展开首个元素），不含任何值。
// 用于远程判断本机 LS 响应结构是否变化；无法解析时返回 nil。
func JSONFieldPaths(body []byte, maxDepth, maxFields int) []string {
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil
	}
	out := make([]string, 0, 16)
	var walk func(v any, prefix string, depth int)
	walk = func(v any, prefix string, depth int) {
		if len(out) >= maxFields || depth > maxDepth {
			return
		}
		switch t := v.(type) {
		case map[string]any:
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if len(out) >= maxFields {
					return
				}
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				out = append(out, p)
				walk(t[k], p, depth+1)
			}
		case []any:
			if len(t) > 0 {
				walk(t[0], prefix+"[]", depth)
			}
		}
	}
	walk(doc, "", 1)
	return out
}

func truncateDiagText(s string) string {
	if utf8.RuneCountInString(s) <= maxDiagTextRunes {
		return s
	}
	r := []rune(s)
	return string(r[:maxDiagTextRunes]) + "…"
}
