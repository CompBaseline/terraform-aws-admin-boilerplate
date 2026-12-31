package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"scripts/lib/atomicwrite"
	"scripts/lib/xerrors"
)

const lsFiles = "ls-files"

const (
	filePerm = 0o644
	dirPerm  = 0o750
)

// tree は、git が追跡するファイルと、まだ書いていない変更を持ちます。追跡していないファイルは、読みも消しもしません。
type tree struct {
	root    string
	git     gitFunc
	tracked map[string]bool
	edits   map[string]string
	removed map[string]bool
	created map[string]string
}

// openTree は、作業ツリーに変更も追跡していないファイルも無いことを確かめて木を開きます。在ると、失敗した後に戻せません。後の作り直しは、
// 追跡していない生成物（.codex/rules/ の下など）を消しうる。
func openTree(root string, git gitFunc) (*tree, error) {
	status, err := git("status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return nil, err
	}

	if status != "" {
		return nil, xerrors.Wrap(errDirty, strings.TrimSpace(strings.SplitN(status, "\n", 2)[0]))
	}

	return trackedTree(root, git)
}

// trackedTree は、変更が無いことを確かめずに木を開きます。確かめるのは呼ぶ側です。
func trackedTree(root string, git gitFunc) (*tree, error) {
	out, err := git(lsFiles, "-z")
	if err != nil {
		return nil, err
	}

	t := &tree{root: root, git: git, tracked: map[string]bool{}, edits: map[string]string{}, removed: map[string]bool{}, created: map[string]string{}}
	for _, f := range split0(out) {
		t.tracked[f] = true
	}

	return t, nil
}

// clone は、まだ書いていない変更ごと写した木です。写しを変えても、t は変わりません。
func (t *tree) clone() *tree {
	return &tree{
		root: t.root, git: t.git, tracked: maps.Clone(t.tracked),
		edits: maps.Clone(t.edits), removed: maps.Clone(t.removed), created: maps.Clone(t.created),
	}
}

// settled は、開始の木が、作り直しで書き換えても失うものの無い木かを確かめます。index に載っていない変更か追跡していないファイルが在れば
// errDirty、消したはずのファイルが残っていれば errState です。
func settled(git gitFunc, members []string) error {
	status, err := git("status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return err
	}

	for line := range strings.Lines(status) {
		if len(line) < 2 || line[1] != ' ' {
			return xerrors.Wrapf(errDirty, "%s（index に載せるか、%s で index の木に戻す。追跡していないファイルは残るので、要らなければ消す）", strings.TrimSpace(line), restore)
		}
	}

	args := []string{lsFiles, "-z", "--"}

	for _, env := range members {
		args = append(args, "env/"+env)
		for _, k := range workflowKinds {
			args = append(args, workflowDir+k+"-"+env+".yaml")
		}
	}

	left, err := git(args...)
	if err != nil {
		return err
	}

	if files := split0(left); len(files) != 0 {
		return xerrors.Wrapf(errState, "root は無いのに %s が残っています。消すか、git restore --source=HEAD --staged --worktree -- . で commit の木に戻す（commit していない変更はすべて消える）", files[0])
	}

	return nil
}

func split0(s string) []string {
	return slices.DeleteFunc(strings.Split(s, "\x00"), func(f string) bool { return f == "" })
}

// files は、残っているファイルと足す予定のファイルのうち keep が真のものを、名前の順に返します。
func (t *tree) files(keep func(string) bool) []string {
	var out []string

	for _, f := range slices.Sorted(maps.Keys(t.tracked)) {
		if !t.removed[f] && keep(f) {
			out = append(out, f)
		}
	}

	for f := range t.created {
		if keep(f) {
			out = append(out, f)
		}
	}

	slices.Sort(out)

	return out
}

func (t *tree) read(file string) (string, error) {
	if s, ok := t.edits[file]; ok {
		return s, nil
	}

	if s, ok := t.created[file]; ok {
		return s, nil
	}

	if !t.tracked[file] || t.removed[file] {
		return "", xerrors.Wrapf(errShape, "%s がありません", file)
	}

	if err := t.regular(file); err != nil {
		return "", err
	}

	b, err := os.ReadFile(filepath.Join(t.root, file)) //nolint:gosec // git が追跡する通常のファイルだけを読む
	if err != nil {
		return "", xerrors.Wrap(err, file)
	}

	return string(b), nil
}

// regular は、リンクを辿って木の外を読み書きしないよう、通常のファイルだけを通します。
func (t *tree) regular(file string) error {
	info, err := os.Lstat(filepath.Join(t.root, file))
	if err != nil {
		return xerrors.Wrap(err, file)
	}

	if !info.Mode().IsRegular() {
		return xerrors.Wrapf(errShape, "%s は通常のファイルではありません", file)
	}

	return nil
}

// edit は、file の中身を f の結果に替えます。中身が変わらなければ errShape（替えるべきものが無かった）。
func (t *tree) edit(file string, f func(string) (string, error)) error {
	before, err := t.read(file)
	if err != nil {
		return err
	}

	after, err := f(before)
	if err != nil {
		return xerrors.Wrap(err, file)
	}

	if after == before {
		return xerrors.Wrapf(errShape, "%s に外すものがありません", file)
	}

	if _, ok := t.created[file]; ok {
		t.created[file] = after
	} else {
		t.edits[file] = after
	}

	return nil
}

// create は、木に無い file を足します。追跡していなくても、置き先に何か在れば errShape です。
func (t *tree) create(file, body string) error {
	if _, err := os.Lstat(filepath.Join(t.root, file)); err == nil || t.tracked[file] || t.has(file) {
		return xerrors.Wrapf(errShape, "足す %s が既に在ります", file)
	} else if !os.IsNotExist(err) {
		return xerrors.Wrap(err, file)
	}

	t.created[file] = body

	return nil
}

// has は、file が木に在る（消す予定でなく、足す予定のものも含む）かを返します。
func (t *tree) has(file string) bool {
	_, ok := t.created[file]

	return ok || t.tracked[file] && !t.removed[file]
}

func (t *tree) remove(file string) error {
	// まだ書いていないファイルは、足すのをやめるだけでよい。
	if _, ok := t.created[file]; ok {
		delete(t.created, file)

		return nil
	}

	if !t.tracked[file] || t.removed[file] {
		return xerrors.Wrapf(errShape, "消す %s がありません", file)
	}

	if err := t.regular(file); err != nil {
		return err
	}

	t.removed[file] = true

	return nil
}

// removeDir は、dir の下の追跡するファイルをすべて消す予定に加えます。追跡していないファイルが（.terraform/ の下を除いて）在れば errShape。
func (t *tree) removeDir(dir string) error {
	out, err := t.git(lsFiles, "-z", "--others", "--", dir)
	if err != nil {
		return err
	}

	for _, f := range split0(out) {
		if !strings.Contains("/"+f, "/.terraform/") {
			return xerrors.Wrapf(errShape, "%s は git が追跡していません。退避するか消してから始めてください", f)
		}
	}

	files := t.files(func(f string) bool { return strings.HasPrefix(f, dir+"/") })
	if len(files) == 0 {
		return xerrors.Wrapf(errShape, "%s に消すファイルがありません", dir)
	}

	for _, f := range files {
		if err := t.remove(f); err != nil {
			return err
		}
	}

	return nil
}

func (t *tree) report(w io.Writer) {
	for _, f := range slices.Sorted(maps.Keys(t.removed)) {
		_, _ = fmt.Fprintln(w, "消す:   "+f)
	}

	for _, f := range slices.Sorted(maps.Keys(t.edits)) {
		_, _ = fmt.Fprintln(w, "変える: "+f)
	}

	for _, f := range slices.Sorted(maps.Keys(t.created)) {
		_, _ = fmt.Fprintln(w, "足す:   "+f)
	}

	_, _ = fmt.Fprintf(w, "合計: 消す %d 件、変える %d 件、足す %d 件\n", len(t.removed), len(t.edits), len(t.created))
}

// write は、決めた変更を作業ツリーへ書きます。失敗したら、足したファイルを消そうとします（残ったものは git restore では消えない）。
func (t *tree) write() (err error) {
	missing, err := t.missingDirs()
	if err != nil {
		return err
	}

	defer func() {
		if err == nil {
			return
		}

		for f := range t.created {
			_ = os.Remove(filepath.Join(t.root, f))
		}

		// 空でなければ Remove は失敗し、そのまま残る。
		for _, d := range slices.Backward(missing) {
			_ = os.Remove(filepath.Join(t.root, d))
		}
	}()

	for _, d := range missing {
		if err := os.Mkdir(filepath.Join(t.root, d), dirPerm); err != nil {
			return err
		}
	}

	changes := map[string]string{}
	for f, s := range t.created {
		changes[filepath.Join(t.root, f)] = s
	}

	for f, s := range t.edits {
		changes[filepath.Join(t.root, f)] = s
	}

	if err := atomicwrite.Apply(changes, filePerm); err != nil {
		return err
	}

	for _, f := range slices.Sorted(maps.Keys(t.removed)) {
		if err := os.Remove(filepath.Join(t.root, f)); err != nil {
			return err
		}
	}

	// 空になったディレクトリを残すと、root が在ると読む道具が出る。空でなければ Remove は失敗し、そのまま残る。
	for _, d := range t.emptied() {
		_ = os.Remove(filepath.Join(t.root, d))
	}

	return nil
}

// namesAt は、commit の木の、at そのものか at の下のファイルを返します。
func (t *tree) namesAt(commit, at string) ([]string, error) {
	out, err := t.git("ls-tree", "-r", "-z", "--name-only", commit, "--", at)

	return split0(out), err
}

// missingDirs は、足すファイルの親のディレクトリのうち無いものを、浅い順に返します。途中にディレクトリでないもの（リンクを含む）が在れば
// errShape です。リンクを辿ると、木の外へ書く。
func (t *tree) missingDirs() ([]string, error) {
	dirs := map[string]bool{}

	for f := range t.created {
		for d := filepath.Dir(f); d != "."; d = filepath.Dir(d) {
			dirs[d] = true
		}
	}

	var out []string

	for _, d := range slices.Sorted(maps.Keys(dirs)) {
		info, err := os.Lstat(filepath.Join(t.root, d))

		switch {
		case os.IsNotExist(err):
			out = append(out, d)
		case err != nil:
			return nil, err
		case !info.IsDir():
			return nil, xerrors.Wrapf(errShape, "%s はディレクトリではありません", d)
		}
	}

	return out, nil
}

// emptied は、消したファイルの親のディレクトリを、深い順に返します。
func (t *tree) emptied() []string {
	dirs := map[string]bool{}

	for f := range t.removed {
		for d := filepath.Dir(f); d != "."; d = filepath.Dir(d) {
			dirs[d] = true
		}
	}

	return slices.SortedFunc(maps.Keys(dirs), func(a, b string) int { return len(b) - len(a) })
}
