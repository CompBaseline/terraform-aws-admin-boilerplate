package publishedrelease

import (
	"context"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

// CommandTimeout は、git / gh 1 コマンドあたりの上限。ネットワーク越しの呼び出しを、対話が無い前提で余裕を持って待つ。
const CommandTimeout = 120 * time.Second

// LsRemoteNotFound は `git ls-remote --exit-code` が「一致が無い」ときに返す終了コード。
const LsRemoteNotFound = 2

// Host は、作業ディレクトリ dir（空なら今の場所）で、ホストの git と gh へ問う口。
func Host(dir string) Runner {
	out := func(name string, args ...string) (string, error) { return output(dir, name, args...) }

	return Runner{
		Output:    out,
		RemoteRef: func(ref string) (string, bool, error) { return remoteRef(out, ref) },
		FetchTag: func(tag string) error {
			_, err := out("git", FetchTagArgs(tag)...)

			return err
		},
	}
}

// FetchTagArgs は、origin のタグ tag だけを手元へ取り寄せる git の引数を返す。refspec に + を付けないので、手元に違う
// 同名のタグが在れば git が拒む。
func FetchTagArgs(tag string) []string {
	ref := tagsPrefix + tag

	return []string{"fetch", "--no-tags", "origin", ref + ":" + ref}
}

// RemoteTag は、origin のタグの1つ。
type RemoteTag struct {
	// Name は、refs/tags/ を除いた名前。
	Name string
	// Object は ref の指す object（annotated tag ならタグの object）、Commit は剥がした先の object。
	Object, Commit string
}

// RemoteTags は、out で git に問い、origin のすべてのタグを名前の順に返す。タグが無ければ空。照会の失敗と読めない行は、
// 「無い」にせずに ErrRemoteRef を返す。
func RemoteTags(out func(name string, args ...string) (string, error)) ([]RemoteTag, error) {
	refs, err := out("git", "ls-remote", "--tags", "origin")
	if err != nil {
		return nil, xerrors.Wrapf(ErrRemoteRef, "git ls-remote --tags origin（origin へ照会できません）: %v", err)
	}

	return parseTags(refs)
}

// parseTags は、`git ls-remote --tags` の出力をタグごとにまとめる。形の違う行、refs/tags/ の外の名前、同じ名前の
// 違う object、ref の行を欠いた ref^{} は ErrRemoteRef。
func parseTags(out string) ([]RemoteTag, error) {
	if out == "" {
		return nil, nil
	}

	direct, peeled := map[string]string{}, map[string]string{}

	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		sha, name, peel, err := splitTagLine(line)
		if err != nil {
			return nil, err
		}

		slot := direct
		if peel {
			slot = peeled
		}

		if old, ok := slot[name]; ok && old != sha {
			return nil, xerrors.Wrapf(ErrRemoteRef, "git ls-remote --tags の行 %q と同じ名前が、違う object %s でもあります", line, old)
		}

		slot[name] = sha
	}

	for name := range peeled {
		if _, ok := direct[name]; !ok {
			return nil, xerrors.Wrapf(ErrRemoteRef, "%s%s があり %s がありません", name, peelSuffix, name)
		}
	}

	tags := make([]RemoteTag, 0, len(direct))

	for _, name := range slices.Sorted(maps.Keys(direct)) {
		t := RemoteTag{Name: name, Object: direct[name], Commit: direct[name]}
		if c, ok := peeled[name]; ok {
			t.Commit = c
		}

		tags = append(tags, t)
	}

	return tags, nil
}

// splitTagLine は、`git ls-remote --tags` の1行を、object とタグの名前と、剥がした先の行（ref^{}）かに分ける。タグの行の形で
// なければ ErrRemoteRef。
func splitTagLine(line string) (sha, name string, peel bool, err error) {
	sha, ref, err := splitRefLine(line)
	if err != nil {
		return "", "", false, err
	}

	name, ok := strings.CutPrefix(ref, tagsPrefix)
	if !ok {
		return "", "", false, xerrors.Wrapf(ErrRemoteRef, "git ls-remote --tags の行 %q はタグではありません", line)
	}

	name, peel = strings.CutSuffix(name, peelSuffix)
	if name == "" {
		return "", "", false, xerrors.Wrapf(ErrRemoteRef, "git ls-remote --tags の行 %q に名前がありません", line)
	}

	return sha, name, peel, nil
}

// splitRefLine は、`git ls-remote` の1行を object と ref の名前に分ける。形が違えば ErrRemoteRef。
func splitRefLine(line string) (string, string, error) {
	sha, name, ok := strings.Cut(line, "\t")
	if !ok || !ghactions.FullSHA.MatchString(sha) || name == "" || strings.ContainsAny(name, " \t\r\n\v\f") {
		return "", "", xerrors.Wrapf(ErrRemoteRef, "git ls-remote の行 %q を読めません", line)
	}

	return sha, name, nil
}

// remoteRef は、out で git に問い、origin の ref（完全名）の commit を返す。annotated tag は commit まで剥がす。
// 「無い」（found が偽）と「確認できなかった」（エラー）を畳まない。
func remoteRef(out func(name string, args ...string) (string, error), ref string) (string, bool, error) {
	refs, err := out("git", "ls-remote", "--exit-code", "origin", ref, ref+peelSuffix)
	if err != nil {
		var exit *exec.ExitError
		if xerrors.As(err, &exit) && exit.ExitCode() == LsRemoteNotFound {
			return "", false, nil
		}

		return "", false, xerrors.Wrapf(ErrRemoteRef, "git ls-remote origin %s（origin へ照会できません）: %v", ref, err)
	}

	return parseLsRemote(refs, ref)
}

// parseLsRemote は、`git ls-remote` の出力から ref の commit を返す。ref^{} があればそちらを優先し、別名の行は数えない。
// 一致する行が無ければ found は偽。空白だけの行や名前に空白・CR を含む行など、形の違う行は ErrRemoteRef。
// 同じ対象名に異なる commit があるときや、ref の行を欠いた ref^{} があるときも ErrRemoteRef。
func parseLsRemote(out, ref string) (string, bool, error) {
	if out == "" {
		return "", false, nil
	}

	var direct, peeled string

	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		sha, name, err := splitRefLine(line)
		if err != nil {
			return "", false, err
		}

		var slot *string

		switch name {
		case ref:
			slot = &direct
		case ref + peelSuffix:
			slot = &peeled
		default:
			continue
		}

		if *slot != "" && *slot != sha {
			return "", false, xerrors.Wrapf(ErrRemoteRef, "%s が違う commit で2つあります（%s・%s）", name, *slot, sha)
		}

		*slot = sha
	}

	switch {
	case peeled != "" && direct == "":
		return "", false, xerrors.Wrapf(ErrRemoteRef, "%s^{} があり %s がありません", ref, ref)
	case peeled != "":
		return peeled, true, nil
	case direct != "":
		return direct, true, nil
	default:
		return "", false, nil
	}
}

// Output は、今の場所で走らせたコマンドの標準出力を返す。失敗しても、それまでの標準出力を誤りと一緒に返す（`gh api --include` の状態行を
// 読むため）。標準エラー出力は誤りの exec.ExitError が持つ。
func Output(name string, args ...string) (string, error) { return output("", name, args...) }

func output(dir, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // 引数は呼び手の固定値と、宣言とタグの版から組み立てた名前
	cmd.Dir = dir

	out, err := cmd.Output()
	if err != nil {
		return string(out), xerrors.Wrap(err, "failed: "+name+" "+strings.Join(args, " "))
	}

	return string(out), nil
}

// ExitStderr は、err が終了したコマンドの誤りなら、その標準エラー出力を返す。
func ExitStderr(err error) string {
	var exit *exec.ExitError
	if xerrors.As(err, &exit) {
		return string(exit.Stderr)
	}

	return ""
}
