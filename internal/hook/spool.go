package hook

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"tokshare/internal/collect"
)

const (
	defaultSpoolMaxBytes = 1 << 20 // 单文件 1 MiB 后轮转
	defaultSpoolMaxFiles = 8       // 最多保留 8 个轮转文件，防止 agent 长期停止占满磁盘
	currentSpoolName     = "current.jsonl"
	rotatedPrefix        = "spool-"
)

var rotateSeq atomic.Uint64

// Spool 管理本地 hook 落盘目录：hook 追加并按大小轮转，agent 消费入库后删除已读文件。
type Spool struct {
	Dir      string
	MaxBytes int64
	MaxFiles int
}

// NewSpool 返回使用默认轮转阈值的 Spool。
func NewSpool(dir string) *Spool {
	return &Spool{
		Dir:      dir,
		MaxBytes: defaultSpoolMaxBytes,
		MaxFiles: defaultSpoolMaxFiles,
	}
}

func (s *Spool) maxBytes() int64 {
	if s.MaxBytes > 0 {
		return s.MaxBytes
	}
	return defaultSpoolMaxBytes
}

func (s *Spool) maxFiles() int {
	if s.MaxFiles > 0 {
		return s.MaxFiles
	}
	return defaultSpoolMaxFiles
}

// Append 将单条脱敏记录以 JSONL 追加到 spool，并在超过阈值时轮转。
func (s *Spool) Append(rec *Record) error {
	if rec == nil {
		return nil
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	line = append(line, '\n')

	curPath := filepath.Join(s.Dir, currentSpoolName)
	f, err := os.OpenFile(curPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(line)
	var size int64
	if werr == nil {
		if st, serr := f.Stat(); serr == nil {
			size = st.Size()
		}
	}
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return cerr
	}
	if size >= s.maxBytes() {
		_ = s.rotateCurrent()
		s.pruneRotated()
	}
	return nil
}

// Drain 轮转当前文件，读取所有已轮转文件并拼成 Batch 回调 consume；
// 仅在 consume 返回 nil 后删除已读取的 spool 文件。
func (s *Spool) Drain(consume func(collect.Batch) error) error {
	if _, err := os.Stat(s.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	_ = s.rotateCurrent()

	files, err := s.listRotated()
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}

	var recs []*Record
	var parseErrs int
	for _, p := range files {
		rs, pe, err := readSpoolFile(p)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		recs = append(recs, rs...)
		parseErrs += pe
	}

	batch := ToBatch(recs, parseErrs)
	if err := consume(batch); err != nil {
		return err
	}
	for _, p := range files {
		_ = os.Remove(p)
	}
	return nil
}

func (s *Spool) rotateCurrent() error {
	curPath := filepath.Join(s.Dir, currentSpoolName)
	st, err := os.Stat(curPath)
	if err != nil || st.Size() == 0 {
		return err
	}
	seq := rotateSeq.Add(1)
	dst := filepath.Join(s.Dir, fmt.Sprintf("%s%020d-%06d.jsonl", rotatedPrefix, time.Now().UTC().UnixNano(), seq))
	return os.Rename(curPath, dst)
}

func (s *Spool) listRotated() ([]string, error) {
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, rotatedPrefix) && strings.HasSuffix(name, ".jsonl") {
			out = append(out, filepath.Join(s.Dir, name))
		}
	}
	sort.Strings(out)
	return out, nil
}

func (s *Spool) pruneRotated() {
	files, err := s.listRotated()
	if err != nil {
		return
	}
	limit := s.maxFiles()
	for len(files) > limit {
		_ = os.Remove(files[0])
		files = files[1:]
	}
}

func readSpoolFile(path string) ([]*Record, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	var recs []*Record
	var parseErrs int
	br := bufio.NewReader(f)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if line[len(line)-1] != '\n' {
				// 忽略未以换行结尾的半行
				if errors.Is(err, io.EOF) {
					break
				}
			} else {
				trimmed := bytes.TrimSpace(line)
				if len(trimmed) > 0 {
					var rec Record
					if uerr := json.Unmarshal(trimmed, &rec); uerr != nil {
						parseErrs++
					} else {
						recs = append(recs, &rec)
					}
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return recs, parseErrs, err
		}
	}
	return recs, parseErrs, nil
}
