package mddoc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"scripts/lib/gitenv"
	"scripts/lib/xerrors"
)

// pathErrFormat は、読めないファイルのパスと理由を ErrRead に添える書式。
const pathErrFormat = "%s: %v"

// ErrRead は、ファイルを読めないことを表します。
var ErrRead = xerrors.New("読めないファイルがあります")

// ReadRegular は、root からの相対パス rel を、root の外へ出ずに、末尾が symlink でない通常のファイルとして読みます。
func ReadRegular(root, rel string) ([]byte, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, xerrors.Wrapf(ErrRead, pathErrFormat, rel, err)
	}
	defer func() { _ = r.Close() }()
	name := filepath.FromSlash(rel)
	info, err := r.Lstat(name)
	if err != nil {
		return nil, xerrors.Wrapf(ErrRead, pathErrFormat, rel, err)
	}
	if !info.Mode().IsRegular() {
		return nil, xerrors.Wrapf(ErrRead, "%s: 通常のファイルではありません", rel)
	}
	b, err := r.ReadFile(name)
	if err != nil {
		return nil, xerrors.Wrapf(ErrRead, pathErrFormat, rel, err)
	}

	return b, nil
}

// StatRegular は、root からの相対パス rel が、root の外へ出ずに、末尾が symlink でない通常のファイルとして在ることを確かめます。
func StatRegular(root, rel string) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return xerrors.Wrapf(ErrRead, pathErrFormat, rel, err)
	}
	defer func() { _ = r.Close() }()
	info, err := r.Lstat(filepath.FromSlash(rel))
	if err != nil {
		return xerrors.Wrapf(ErrRead, pathErrFormat, rel, err)
	}
	if !info.Mode().IsRegular() {
		return xerrors.Wrapf(ErrRead, "%s: 通常のファイルではありません", rel)
	}

	return nil
}

// TrackedFiles は、root の下で git が追跡するファイルを返します。hook が渡す GIT_DIR・GIT_INDEX_FILE を外した env で
// 起動する。
func TrackedFiles(root string) ([]string, error) {
	env, err := gitenv.Env(os.Environ())
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(context.Background(), "git", "-c", "core.hooksPath=/dev/null", "-c", "core.quotepath=false", "ls-files", "-z")
	cmd.Dir = root
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return nil, xerrors.Wrapf(err, "git ls-files")
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}

	return files, nil
}

// FrontMatterEnd は、頭の行が `---` なら、次の `---` か `...` の行までの行の数を返します。無ければ 0。
func FrontMatterEnd(lines []string) int {
	if len(lines) == 0 || strings.TrimSpace(strings.TrimPrefix(lines[0], "\xef\xbb\xbf")) != "---" {
		return 0
	}
	for i := 1; i < len(lines); i++ {
		if t := strings.TrimSpace(lines[i]); t == "---" || t == "..." {
			return i + 1
		}
	}

	return 0
}
