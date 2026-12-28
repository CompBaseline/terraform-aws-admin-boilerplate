package publishedrelease

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"scripts/lib/ghactions"
	"scripts/lib/xerrors"
)

// CommandTimeout は、git / gh 1 コマンドあたりの上限。ネットワーク越しの呼び出しを、対話が無い前提で余裕を持って待つ。
const CommandTimeout = 120 * time.Second

// LsRemoteNotFound は `git ls-remote --exit-code` が「一致が無い」ときに返す終了コード。
const LsRemoteNotFound = 2

// Host は、ホストの git と gh へ問う口。
func Host() Runner {
	return Runner{Output: Output, RemoteRef: RemoteRef, FetchTags: func() error {
		_, err := Output("git", "fetch", "--tags", "origin")

		return err
	}}
}

// RemoteRef は、origin の ref（完全名）の commit を返す。annotated tag は commit まで剥がす。
// 「無い」（found が偽）と「確認できなかった」（エラー）を畳まない。
func RemoteRef(ref string) (string, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()

	//nolint:gosec // ref は宣言とタグの版から組み立てた名前
	out, err := exec.CommandContext(ctx, "git", "ls-remote", "--exit-code", "origin", ref, ref+"^{}").Output()
	if err != nil {
		var exit *exec.ExitError
		if xerrors.As(err, &exit) && exit.ExitCode() == LsRemoteNotFound {
			return "", false, nil
		}

		return "", false, xerrors.Wrapf(ErrRemoteRef, "git ls-remote origin %s（origin へ照会できません）: %v", ref, err)
	}

	return parseLsRemote(string(out), ref)
}

// parseLsRemote は、`git ls-remote` の出力 out から、名前がちょうど ref の行の commit を返す。剥がした行（ref^{}）が
// あればそちらを返す。空の出力だけが「無い」。形の正しい別の ref の行は数えない。`<commit>\t<名前>` の形でない行（空白
// だけの行、名前の末尾に CR や空白のある行を含む）、同じ名前で commit の違う行、剥がす前の行の無い剥がした行は
// ErrRemoteRef。
func parseLsRemote(out, ref string) (string, bool, error) {
	if out == "" {
		return "", false, nil
	}

	var direct, peeled string

	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		sha, name, ok := strings.Cut(line, "\t")
		if !ok || !ghactions.FullSHA.MatchString(sha) || name == "" || strings.ContainsAny(name, " \t\r\n\v\f") {
			return "", false, xerrors.Wrapf(ErrRemoteRef, "git ls-remote の行 %q を読めません", line)
		}

		var slot *string

		switch name {
		case ref:
			slot = &direct
		case ref + "^{}":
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

// Output は、コマンドの標準出力を返す。失敗しても、それまでの標準出力を誤りと一緒に返す（`gh api --include` の状態行を
// 読むため）。標準エラー出力は誤りの exec.ExitError が持つ。
func Output(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), CommandTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, name, args...).Output() //nolint:gosec // 引数は呼び手の固定値と、宣言とタグの版から組み立てた名前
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
