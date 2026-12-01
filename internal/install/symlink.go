package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"tokshare/internal/config"
)

const maxSymlinkHops = 40

// resolveWriteTarget 解析路径末端的符号链接，返回最终真实目标路径。
// 若 path 本身是符号链接（包括指向尚未存在文件的悬空链接），会追踪到最终目标，
// 使写入与还原作用于目标文件而不替换符号链接本身。
func resolveWriteTarget(path string) (target string, isLink bool, err error) {
	cur := path
	for hop := 0; hop < maxSymlinkHops; hop++ {
		fi, lerr := os.Lstat(cur)
		if errors.Is(lerr, os.ErrNotExist) {
			return cur, isLink, nil
		}
		if lerr != nil {
			return "", isLink, lerr
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			return cur, isLink, nil
		}
		isLink = true
		linkDest, rerr := os.Readlink(cur)
		if rerr != nil {
			return "", true, rerr
		}
		if !filepath.IsAbs(linkDest) {
			linkDest = filepath.Join(filepath.Dir(cur), linkDest)
		}
		cur = filepath.Clean(linkDest)
	}
	return "", isLink, fmt.Errorf("符号链接层级过深或存在循环: %s", path)
}

// writeFileAtomicFollowSymlink 原子写入文件；若 path 是符号链接则写入其最终目标，保持符号链接本身不变。
func writeFileAtomicFollowSymlink(path string, data []byte, mode os.FileMode) error {
	target, _, err := resolveWriteTarget(path)
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(target, data, mode)
}

// removeFileFollowSymlink 删除目标文件；若 path 是符号链接则仅删除目标文件（保留符号链接本身）。
func removeFileFollowSymlink(path string) error {
	target, _, err := resolveWriteTarget(path)
	if err != nil {
		return err
	}
	err = os.Remove(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// pathOrSymlinkExists 报告路径或其符号链接目标是否存在；若为悬空符号链接，existedTarget=false, isLink=true。
func statFollowSymlink(path string) (target string, existedTarget bool, isLink bool, mode os.FileMode, err error) {
	target, isLink, err = resolveWriteTarget(path)
	if err != nil {
		return "", false, isLink, 0, err
	}
	fi, serr := os.Stat(target)
	if errors.Is(serr, os.ErrNotExist) {
		return target, false, isLink, 0o600, nil
	}
	if serr != nil {
		return target, false, isLink, 0, serr
	}
	return target, true, isLink, fi.Mode().Perm(), nil
}
