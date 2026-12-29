package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// editorconfig-checker-disable -- raw string の fixture は埋め込んだ JSON・YAML の字下げを持つ。撤回: fixture を外部ファイルへ移したとき

const branchesJSON = `{
  "deploy": [
    { "branch": "admin", "env": "admin", "from": ["release/"] },
    { "branch": "production", "env": "prd", "from": ["release/"], "release_base": true, "after": ["develop"] },
    { "branch": "develop", "env": "dev", "from": ["release/"] }
  ],
  "lines": { "release": "release/", "hotfix": "hotfix/" },
  "line_version": "v<major>.<minor>.<patch>",
  "revert": "revert/"
}
`

const gateYAML = `name: G
on:
  pull_request:
jobs:
  deploy-source-check-%s:
    runs-on: ubuntu-24.04
    steps:
      - uses: actions/checkout@abc
        with:
          ref: ${{ github.event.pull_request.base.sha }}
      - run: make deploy-source-check RUNNER_MODE=host
      - id: promotion-lock
        env:
          PROMOTION_LOCK_FILE: ${{ runner.temp }}/promotion-lock/promotion-lock.json
        run: make promotion-lock-gate RUNNER_MODE=host
      - uses: actions/upload-artifact@abc
        with:
          name: promotion-lock-${{ github.run_attempt }}
          path: ${{ runner.temp }}/promotion-lock/promotion-lock.json
      - run: echo ${{ steps.promotion-lock.outputs.pr }} ${{ steps.promotion-lock.outputs.mode }}
`

const applyYAML = `name: A
on:
  push:
jobs:
  apply-%[1]s-identity:
    runs-on: ubuntu-24.04
    steps: []
  apply-%[1]s-workload:
    runs-on: ubuntu-24.04
    steps: []
`

const recoveryYAML = `name: R
run-name: admin-recovery base=${{ inputs.base }} pr=${{ inputs.pr }}
on: workflow_dispatch
jobs:
  record:
    runs-on: ubuntu-24.04
    steps: []
`

const lineVerifyYAML = `name: Line Verify
on:
  push:
    branches:
      - 'release/**'
jobs:
  line-gate:
    runs-on: ubuntu-24.04
    steps: []
`

const makefile = "include .makefiles/a.mk\n"

const makeMK = `.PHONY: deploy-source-check ## a
deploy-source-check:
	@true
.PHONY: promotion-lock-gate ## b
promotion-lock-gate:
	@true
`

// editorconfig-checker-enable

// tree は、木の fixture（リポジトリ直下からのパス → 本文）。
type tree map[string]string

// baseTree は、3つのデプロイブランチ（admin・production・develop）の宣言と workflow と Makefile を持つ木。
func baseTree() tree {
	tr := tree{
		".github/settings/branches.json":                branchesJSON,
		".github/workflows/terraform-apply-dev.yaml":    strings.ReplaceAll(applyYAML, "%[1]s", "dev"),
		".github/workflows/terraform-apply.yaml":        strings.ReplaceAll(applyYAML, "%[1]s", "admin"),
		".github/workflows/terraform-apply-prd.yaml":    strings.ReplaceAll(applyYAML, "%[1]s", "prd"),
		".github/workflows/admin-recovery-approve.yaml": recoveryYAML,
		".github/workflows/line-verify.yaml":            lineVerifyYAML,
		".github/settings/checks.json":                  `{"checks": [{"name": "a"}]}`,
		"Makefile":                                      makefile,
		".makefiles/a.mk":                               makeMK,
		"scripts/go.mod":                                "module x\n",
	}
	for _, env := range []string{"admin", "prd", "dev"} {
		tr[".github/workflows/deploy-gate-"+env+".yaml"] = strings.Replace(gateYAML, "%s", env, 1)
	}
	return tr
}

func (tr tree) with(path, body string) tree {
	c := tree{}
	for k, v := range tr {
		c[k] = v
	}
	if body == "" {
		delete(c, path)
	} else {
		c[path] = body
	}
	return c
}

func gitT(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// repo は、fixture のリポジトリ。
type repo struct {
	t   *testing.T
	dir string
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	dir := t.TempDir()
	gitT(t, dir, "init", "-q")
	gitT(t, dir, "config", "core.attributesFile", os.DevNull)
	return &repo{t: t, dir: dir}
}

// commit は、作業ツリーを tr だけにして commit し、SHA を返します。
func (r *repo) commit(tr tree) string {
	r.t.Helper()
	root, err := os.OpenRoot(r.dir)
	require.NoError(r.t, err)
	defer func() { _ = root.Close() }()
	entries, err := os.ReadDir(r.dir)
	require.NoError(r.t, err)
	for _, e := range entries {
		if e.Name() != ".git" {
			require.NoError(r.t, root.RemoveAll(e.Name()))
		}
	}
	for p, body := range tr {
		full := filepath.Join(r.dir, p)
		require.NoError(r.t, os.MkdirAll(filepath.Dir(full), 0o750))
		require.NoError(r.t, os.WriteFile(full, []byte(body), 0o600))
	}
	gitT(r.t, r.dir, "add", "-A")
	gitT(r.t, r.dir, "commit", "-q", "--allow-empty", "-m", "c")
	return gitT(r.t, r.dir, "rev-parse", "HEAD")
}

// tips は、デプロイブランチの先頭を refs/remotes/origin/<branch> に置きます。
func (r *repo) tips(m map[string]string) {
	r.t.Helper()
	for b, sha := range m {
		gitT(r.t, r.dir, "update-ref", "refs/remotes/origin/"+b, sha)
	}
}

// world は、base・merge の commit と、全デプロイブランチを tip に置いたリポジトリ。
func world(t *testing.T, base, merge, tip tree) (r *repo, baseSHA, mergeSHA string) {
	t.Helper()
	r = newRepo(t)
	baseSHA = r.commit(base)
	tipSHA := r.commit(tip)
	mergeSHA = r.commit(merge)
	r.tips(map[string]string{"admin": tipSHA, "production": tipSHA, "develop": tipSHA})
	return r, baseSHA, mergeSHA
}

// fakeTools は、build と道具の起動の偽物。outputs は「道具 サブコマンド」→ {出力, 終了コード}。登録の無い呼び出しは、
// 終了コード 99 の「登録の無い呼び出し」を返し、成功に読ませない。
type fakeTools struct {
	builds  []string
	failPkg string
	outputs map[string]result
	calls   []string
	runs    []call
}

// call は、道具の起動1回の記録。
type call struct {
	tool, cwd string
	env, args []string
	// decl は、起動の時点で cwd に在った branches.json の本文（無ければ空）。
	decl string
}

type result struct {
	out  string
	code int
}

// orderOld・lockOld・egressOld は起動のイベントの行を持たない先頭の出力で、orderOK・lockOK・egressOK はそれを持つ先頭の出力。
const orderOld = "promotion-order: contract production develop terraform-apply-dev.yaml apply-dev-identity\n" +
	"promotion-order: contract production develop terraform-apply-dev.yaml apply-dev-workload\npromotion-order: verdict accept\n"

const orderOK = orderOld + "promotion-order: contract event terraform-apply-dev.yaml push\n"

const lockOld = "promotion-lock: contract job terraform-apply.yaml apply-admin-identity\n" +
	"promotion-lock: contract job terraform-apply.yaml apply-admin-workload\n" +
	"promotion-lock: contract job deploy-gate-admin.yaml deploy-source-check-admin\n" +
	"promotion-lock: contract artifact-file deploy-gate-admin.yaml promotion-lock.json\n" +
	"promotion-lock: contract artifact-name deploy-gate-admin.yaml promotion-lock-${{ github.run_attempt }}\n" +
	"promotion-lock: contract run-name admin-recovery-approve.yaml admin-recovery base=${{ inputs.base }} pr=${{ inputs.pr }}\n" +
	"promotion-lock: contract output deploy-gate-admin.yaml pr\n" +
	"promotion-lock: contract output deploy-gate-admin.yaml mode\n"

const lockOK = lockOld + "promotion-lock: contract event terraform-apply.yaml push\n" +
	"promotion-lock: contract event deploy-gate-admin.yaml pull_request\n" +
	"promotion-lock: contract event admin-recovery-approve.yaml workflow_dispatch\n"

// egressOld と egressOK の <env>・<base>・<head> は偽の起動が引数の値に、<workflow> はその env の apply の workflow の名前に替える。
const egressOld = "promotion-egress: read <env> base <base> jobs 4\npromotion-egress: read <env> head <head> jobs 4\npromotion-egress: verdict accept\n"

const egressOK = "promotion-egress: read <env> base <base> jobs 4 event <workflow> push apply \"apply-<env>-identity\" \"apply-<env>-workload\"\n" +
	"promotion-egress: read <env> head <head> jobs 4\npromotion-egress: verdict accept\n"

const sourceOK = "repo-settings: contract event line-verify.yaml push\nrepo-settings: contract job line-verify.yaml line-gate\n"

func okTools() *fakeTools {
	return &fakeTools{outputs: map[string]result{
		"promotion-egress read":    {out: egressOK},
		"promotion-order contract": {out: orderOK},
		"promotion-lock contract":  {out: lockOK},
		"repo-settings contract":   {out: sourceOK},
	}}
}

func (f *fakeTools) deps() deps {
	return deps{
		git: realGit,
		lsRemote: func(dir string) ([]byte, error) {
			return realGit(dir, "for-each-ref", "--format=%(objectname)%09refs/heads/%(refname:lstrip=3)", originPrefix)
		},
		build: func(_, pkg, out string) error {
			f.builds = append(f.builds, pkg+"@"+filepath.Base(filepath.Dir(out)))
			if pkg == f.failPkg {
				return os.ErrInvalid
			}
			return nil
		},
		exec: func(bin, cwd string, env []string, args ...string) (string, int, error) {
			key := filepath.Base(bin) + " " + args[0]
			f.calls = append(f.calls, key)
			decl, _ := os.ReadFile(filepath.Join(cwd, ".github", "settings", "branches.json")) //nolint:gosec // テストの一時ディレクトリ
			f.runs = append(f.runs, call{tool: filepath.Base(bin), cwd: cwd, env: env, args: args, decl: string(decl)})
			r, ok := f.outputs[key]
			if !ok {
				return "登録の無い呼び出し " + key + "\n", 99, nil
			}
			return fillArgs(r.out, args), r.code, nil
		},
	}
}

// fillArgs は、out の <env>・<base>・<head>・<workflow> を、read の引数 args の値から決まる字面に替えます。
func fillArgs(out string, args []string) string {
	for flag, mark := range map[string]string{"--env": "<env>", "--base-sha": "<base>", "--head-sha": "<head>"} {
		if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
			out = strings.ReplaceAll(out, mark, args[i+1])
			if flag == "--env" {
				out = strings.ReplaceAll(out, "<workflow>", map[string]string{"admin": "terraform-apply.yaml", "prd": "terraform-apply-prd.yaml", "dev": "terraform-apply-dev.yaml"}[args[i+1]])
			}
		}
	}
	return out
}
