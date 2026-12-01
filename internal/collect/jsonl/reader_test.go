package jsonl

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tokshare/internal/collect"
)

func TestIncrementalPartialLineTruncateAndReplace(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.jsonl")

	// 1. 写入 1 个完整行 + 1 个无换行的半行（总长度小于 128 字节）
	if err := os.WriteFile(p, []byte("{\"n\":1}\n{\"n\":2"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	src := collect.Source{Path: p, Size: fi.Size(), ModTime: fi.ModTime().UnixMilli()}

	f, hdr, skip, err := OpenAndSeek(src, collect.Cursor{}, "")
	if err != nil || skip || !hdr.Reset {
		if f != nil {
			f.Close()
		}
		t.Fatalf("unexpected open: hdr=%+v skip=%v err=%v", hdr, skip, err)
	}
	var lines []string
	off, err := ScanLines(context.Background(), f, hdr.Offset, func(line []byte, _ int64) error {
		lines = append(lines, string(line))
		return nil
	})
	prevPrefix := PrefixHashAt(f, off)
	f.Close()
	if err != nil || len(lines) != 1 || off != int64(len("{\"n\":1}\n")) {
		t.Fatalf("partial line should not advance offset: lines=%v off=%d err=%v", lines, off, err)
	}
	cur := collect.Cursor{Path: p, Size: hdr.Size, ModTime: hdr.ModTime, Offset: off}

	// 2. 补完半行后增量续读，仅读出第 2 行，不得误判替换
	wf, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = wf.WriteString("}\n")
	wf.Close()
	fi, _ = os.Stat(p)
	src = collect.Source{Path: p, Size: fi.Size(), ModTime: fi.ModTime().UnixMilli()}

	f, hdr, skip, err = OpenAndSeek(src, cur, prevPrefix)
	if err != nil || skip || hdr.Reset {
		if f != nil {
			f.Close()
		}
		t.Fatalf("expected incremental read, hdr=%+v skip=%v err=%v", hdr, skip, err)
	}
	lines = nil
	off, err = ScanLines(context.Background(), f, hdr.Offset, func(line []byte, _ int64) error {
		lines = append(lines, string(line))
		return nil
	})
	prevPrefix = PrefixHashAt(f, off)
	f.Close()
	if err != nil || len(lines) != 1 || lines[0] != "{\"n\":2}\n" {
		t.Fatalf("want second line only, got %v err=%v", lines, err)
	}
	cur = collect.Cursor{Path: p, Size: hdr.Size, ModTime: hdr.ModTime, Offset: off}

	// 3. 文件被替换为更大的新文件（前缀不同）-> 必须检测到 Reset 并从头读
	if err := os.WriteFile(p, []byte("{\"replaced\":true}\n{\"n\":99}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(p, now, now)
	fi, _ = os.Stat(p)
	src = collect.Source{Path: p, Size: fi.Size(), ModTime: fi.ModTime().UnixMilli()}

	f, hdr, skip, err = OpenAndSeek(src, cur, prevPrefix)
	if err != nil || skip || !hdr.Reset || hdr.Offset != 0 {
		if f != nil {
			f.Close()
		}
		t.Fatalf("larger replacement should trigger reset: hdr=%+v skip=%v err=%v", hdr, skip, err)
	}
	prevPrefix = PrefixHashAt(f, hdr.Size)
	f.Close()

	// 4. 文件被截断变小 -> 必须检测到 Reset 并从头读
	cur = collect.Cursor{Path: p, Size: hdr.Size, ModTime: hdr.ModTime, Offset: hdr.Size}
	if err := os.WriteFile(p, []byte("{\"short\":1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fi, _ = os.Stat(p)
	src = collect.Source{Path: p, Size: fi.Size(), ModTime: fi.ModTime().UnixMilli()}
	f, hdr, skip, err = OpenAndSeek(src, cur, prevPrefix)
	if f != nil {
		f.Close()
	}
	if err != nil || skip || !hdr.Reset || hdr.Offset != 0 {
		t.Fatalf("truncation should trigger reset: hdr=%+v skip=%v err=%v", hdr, skip, err)
	}
}
