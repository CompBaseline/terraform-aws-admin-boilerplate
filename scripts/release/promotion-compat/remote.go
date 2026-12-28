package main

import (
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"slices"
	"strings"

	"scripts/lib/gitenv"
	"scripts/lib/xerrors"
)

const (
	headsPrefix  = "refs/heads/"
	originPrefix = "refs/remotes/origin/"
)

// errRemote は、remote のブランチを読み切れないか、手元の参照と食い違うこと。
var errRemote = xerrors.New("remote のブランチを読み切れません")

// tokenNames は、remote を読むときのほかに、起動するものへ渡さない環境変数。
var tokenNames = []string{"GH_TOKEN", "GITHUB_TOKEN"}

// withoutToken は、environ から tokenNames を除いた写しを返します。先頭のコードの build と起動は、この環境で行う。
func withoutToken(environ []string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(tokenNames, name)
	})
}

// remoteEnv は、remote を読む git の環境。environ の GH_TOKEN が空でなければ、server への認証の header を、引数ではなく git の
// 設定の環境変数で渡す（引数は、同じ機械のほかのプロセスから読める）。
func remoteEnv(environ []string) ([]string, error) {
	var token string
	server := "https://github.com"
	for _, kv := range environ {
		switch name, v, _ := strings.Cut(kv, "="); {
		case name == "GH_TOKEN":
			token = v
		case name == "GITHUB_SERVER_URL" && v != "":
			server = v
		}
	}
	env, err := gitenv.Env(withoutToken(environ))
	if err != nil {
		return nil, err
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0")
	if token == "" {
		return env, nil
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	return append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http."+server+"/.extraheader", "GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+basic), nil
}

func realLsRemote(dir string) ([]byte, error) {
	env, err := remoteEnv(os.Environ())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "ls-remote", "--heads", "origin")
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.Output()
	return out, xerrors.Wrap(err, "git ls-remote --heads origin")
}

// remoteBranches は、remote のブランチの名前 → 先頭の SHA を読み切ります。
func remoteBranches(d deps, dir string) (map[string]string, error) {
	out, err := d.lsRemote(dir)
	if err != nil {
		return nil, xerrors.Wrapf(errRemote, "%v", err)
	}
	return parseRefs(string(out), "\t", headsPrefix)
}

// localBranches は、手元の refs/remotes/origin のブランチの名前 → 先頭の SHA。origin/HEAD は除く。
func localBranches(d deps, dir string) (map[string]string, error) {
	out, err := d.git(dir, "for-each-ref", "--format=%(objectname) %(refname)", originPrefix)
	if err != nil {
		return nil, xerrors.Wrapf(errRemote, "手元の参照: %v", err)
	}
	refs, err := parseRefs(string(out), " ", originPrefix)
	if err != nil {
		return nil, xerrors.Wrap(err, "手元の参照")
	}
	delete(refs, "HEAD")
	return refs, nil
}

// parseRefs は、`<SHA><sep><prefix><名前>` の行の一覧を読みます。読めない行、同じ名前の重複、0件は errRemote。
func parseRefs(out, sep, prefix string) (map[string]string, error) {
	refs := map[string]string{}
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		sha, ref, _ := strings.Cut(l, sep)
		name, ok := strings.CutPrefix(ref, prefix)
		if !ok || name == "" || !fullSHA.MatchString(sha) {
			return nil, xerrors.Wrapf(errRemote, "行 %q を読めません", l)
		}
		if _, dup := refs[name]; dup {
			return nil, xerrors.Wrapf(errRemote, "%s が重複しています", ref)
		}
		refs[name] = sha
	}
	return refs, nil
}

// agreedTips は、names のうち remote に在るブランチの先頭を返します。names のどれかの有無か SHA が、手元の参照と違えば
// errRemote（ADR-0603 決定50）。
func agreedTips(d deps, dir string, names []string) (map[string]string, error) {
	remote, err := remoteBranches(d, dir)
	if err != nil {
		return nil, err
	}
	local, err := localBranches(d, dir)
	if err != nil {
		return nil, err
	}
	tips := map[string]string{}
	for _, name := range names {
		if remote[name] != local[name] {
			return nil, xerrors.Wrapf(errRemote, "デプロイブランチ %s の先頭が、remote（%s）と手元（%s）で違います。検査の間に動いたのなら、走らせ直してください", name, orNone(remote[name]), orNone(local[name]))
		}
		if sha := remote[name]; sha != "" {
			tips[name] = sha
		}
	}
	return tips, nil
}

func orNone(sha string) string {
	if sha == "" {
		return "無し"
	}
	return sha
}
