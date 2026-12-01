package ota

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatingLogWriter_CapsSizeAndRotates(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent.log")
	w, err := NewRotatingLogWriter(p, 100)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	chunk := strings.Repeat("A", 60) + "\n"
	for i := 0; i < 5; i++ {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > 100 {
		t.Fatalf("active log exceeded cap: size=%d > 100", fi.Size())
	}
	bakFi, err := os.Stat(p + ".1")
	if err != nil {
		t.Fatalf("expected rotated backup log .1: %v", err)
	}
	if bakFi.Size() == 0 || bakFi.Size() > 100 {
		t.Fatalf("unexpected rotated backup size: %d", bakFi.Size())
	}
}
