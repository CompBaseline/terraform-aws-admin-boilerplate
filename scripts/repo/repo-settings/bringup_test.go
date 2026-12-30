package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/bootstrapclose"
	"scripts/lib/branchdecl"
	"scripts/lib/checksdecl"
	"scripts/lib/pendingenvs"
	"scripts/lib/testenv"
)

func planRow() checksdecl.Check {
	yes := true
	return checksdecl.Check{
		Name: "terraform-plan-dev", Workflow: "terraform-plan-dev.yaml", Paths: []string{"env/**", "usecases/**", "modules/**"}, Scope: checksdecl.ScopeTree,
		Required: &yes, PlanEnv: "dev", Contexts: []string{"plan-dev-identity", "plan-dev-workload"},
	}
}

// treeGlobs は、Terraform の木の拡張子の glob を、without を除いて返す。
func treeGlobs(without string) []string {
	var out []string
	for _, t := range checksdecl.TerraformTrees() {
		for _, e := range t.Exts {
			if g := t.Glob(e); g != without {
				out = append(out, g)
			}
		}
	}
	return out
}

func Test_checkPlanRows(t *testing.T) {
	t.Parallel()
	b := lineBranches(branchdecl.DeployBranch{Branch: "develop", Env: "dev", From: []string{"release/", "hotfix/"}})
	row := func(edit func(*checksdecl.Check)) []checksdecl.Check {
		c := planRow()
		edit(&c)
		return []checksdecl.Check{c}
	}
	same := func(*checksdecl.Check) {}
	no := false

	for name, c := range map[string]struct {
		rows     []checksdecl.Check
		unplaced string
		want     string
	}{
		"必須の検査が在れば通る":                 {row(same), "", ""},
		"paths が空（常に走る）なら通る":          {row(func(c *checksdecl.Check) { c.Paths = nil }), "", ""},
		"その env の下だけを覆う paths でも通る":   {row(func(c *checksdecl.Check) { c.Paths = []string{"env/dev/**", "usecases/**", "modules/**"} }), "", ""},
		"拡張子の glob を全部並べた paths でも通る": {row(func(c *checksdecl.Check) { c.Paths = treeGlobs("") }), "", ""},
		"拡張子が1つ欠ければ落ちる":               {row(func(c *checksdecl.Check) { c.Paths = treeGlobs("modules/**/*.hcl") }), "", "modules/ の下の、検査が読む拡張子の全部を覆いません"},
		"いま在るファイルだけを並べれば落ちる": {row(func(c *checksdecl.Check) {
			c.Paths = []string{"env/dev/main.tf", "usecases/a/main.tf", "modules/b/main.tf"}
		}), "", "の下の、検査が読む拡張子の全部を覆いません"},
		"paths が usecases/ を覆わなければ落ちる": {row(func(c *checksdecl.Check) { c.Paths = []string{"env/**", "modules/**"} }), "", "usecases/ の下の、検査が読む拡張子の全部を覆いません"},
		"paths が modules/ を覆わなければ落ちる":  {row(func(c *checksdecl.Check) { c.Paths = []string{"env/**", "usecases/**"} }), "", "modules/ の下の、検査が読む拡張子の全部を覆いません"},
		"検査が無ければ落ちる":                   {nil, "", "検査が 0 件"},
		"検査が2件なら落ちる":                   {append(row(same), row(func(c *checksdecl.Check) { c.Name = "other" })...), "", "検査が 2 件"},
		"required が偽なら落ちる":             {row(func(c *checksdecl.Check) { c.Required = &no }), "", "required が true ではありません"},
		"デプロイブランチの base だけなら落ちる":       {row(func(c *checksdecl.Check) { c.Bases = []string{checksdecl.BaseDeploy} }), "", "線 release/ への Pull Request で"},
		"取り除きの変更だけで選ばれるなら落ちる":          {row(func(c *checksdecl.Check) { c.Select = checksdecl.SelectRemoval }), "", "選ばれません"},
		"片方の root だけを覆う paths なら落ちる":   {row(func(c *checksdecl.Check) { c.Paths = []string{"env/dev/identity/**"} }), "", "全部を覆いません"},
		"代表のファイルにだけ当たる paths なら落ちる":    {row(func(c *checksdecl.Check) { c.Paths = []string{"env/dev/main.tf", "env/dev/identity/main.tf"} }), "", "全部を覆いません"},
		"context が1つ足りなければ落ちる":         {row(func(c *checksdecl.Check) { c.Contexts = c.Contexts[:1] }), "", "contexts は"},
		"root の無い印つきの env は、検査が無くてよい":  {nil, "dev", ""},
		"root の無い印つきの env に検査が在れば落ちる":  {row(same), "dev", "足している途中で root が無い"},
		"ほかの env の例外は使えない":             {nil, "stg", "検査が 0 件"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			err := checkPlanRows(b, checksdecl.Decl{Checks: c.rows}, c.unplaced)
			if c.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, errPlanRow)
			assert.ErrorContains(t, err, c.want)
		})
	}

	t.Run("例外の env の後ろの env も検査する", func(t *testing.T) {
		t.Parallel()
		two := lineBranches(
			branchdecl.DeployBranch{Branch: "staging", Env: "stg", From: []string{"release/"}},
			branchdecl.DeployBranch{Branch: "develop", Env: "dev", From: []string{"release/"}})
		err := checkPlanRows(two, checksdecl.Decl{}, "stg")
		require.ErrorIs(t, err, errPlanRow)
		assert.ErrorContains(t, err, `plan_env "dev"`)
	})

	t.Run("from のどれか1つが線の接頭辞でなければ、選ばれるかを決められずに落ちる", func(t *testing.T) {
		t.Parallel()
		only := lineBranches(branchdecl.DeployBranch{Branch: "develop", Env: "dev", From: []string{"release/", "other/"}})
		require.ErrorIs(t, checkPlanRows(only, checksdecl.Decl{Checks: row(same)}, ""), checksdecl.ErrBase)
	})
}

func Test_unplacedMarked(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		marked bool
		files  []string
		want   string
	}{
		"印が在り、root がどちらも無い":          {true, nil, "dev"},
		"印が在っても、.tf の無い場所は root でない": {true, []string{"env/dev/README.md"}, "dev"},
		"identity root だけが在る":        {true, []string{"env/dev/identity/main.tf"}, ""},
		"workload root だけが在る":        {true, []string{"env/dev/main.tf"}, ""},
		"印が無ければ、root が無くても例外でない":     {false, nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for _, f := range c.files {
				writeFile(t, root, f, "x")
			}
			got, err := unplacedMarked(root, lineBranches(branchdecl.DeployBranch{Branch: "develop", Env: "dev", BringingUp: c.marked}))
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("root の有無を確かめられなければ失敗する", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, root, "env/dev", "x")
		_, err := unplacedMarked(root, lineBranches(branchdecl.DeployBranch{Branch: "develop", Env: "dev", BringingUp: true}))
		require.ErrorIs(t, err, syscall.ENOTDIR)
	})
}

func Test_checkBringingUpReviewers_unreadable(t *testing.T) {
	t.Parallel()
	t.Run("読めない宣言を、名指しなしと読まない", func(t *testing.T) {
		t.Parallel()
		_, err := checkBringingUpReviewers(filepath.Join(t.TempDir(), "e.json"), nil)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
	t.Run("形の誤った鍵を拒む", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, root, "e.json", `[{"name": "dev-apply", "bringing_up_reviewers": null}]`)
		_, err := checkBringingUpReviewers(filepath.Join(root, "e.json"), nil)
		require.ErrorIs(t, err, errDeclaration)
	})
}

// Test_readRulesets_planEnv は、対象の env の無い plan_env を、ruleset を組む入口が拒むことを確かめます。
func Test_readRulesets_planEnv(t *testing.T) {
	t.Parallel()
	root := writeRequirementRepo(t)
	b, err := readBranches(root)
	require.NoError(t, err)
	checks, err := readChecks(root)
	require.NoError(t, err)
	c := planRow()
	c.Name, c.PlanEnv = "plan-other", "other"
	checks.Checks = append(checks.Checks, c)
	src, err := json.Marshal(checks)
	require.NoError(t, err)
	writeFile(t, root, checksdecl.File, string(src))
	_, err = readRulesets(root, b)
	require.ErrorIs(t, err, errRulesetSpec)
	assert.ErrorContains(t, err, `plan_env "other"`)
}

func Test_checkNamedPending(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		marked  bool
		named   string
		pending []string
		want    string
		is      error
	}{
		"印も名指しも無い":             {false, "", nil, "", nil},
		"立ち上げ中の env を名指す":      {false, "dev", []string{"stg", "dev"}, "", nil},
		"立ち上げ中の env に印と名指しが在る": {true, "dev", []string{"dev"}, "", nil},
		"管理アカウントを名指す":          {false, "admin", nil, "", nil},
		"閉じた env の名指しが残る":      {false, "dev", []string{"stg"}, "名指す env dev が", errDeclaration},
		"pending_envs が無い":     {false, "dev", nil, "名指す env dev が", errDeclaration},
		"閉じた env に印が残る":        {true, "dev", []string{"stg"}, "印の付いた env dev が", errDeclaration},
		"pending_envs が読めない":   {false, "dev", []string{"admin"}, "pending_envs", pendingenvs.ErrDecl},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			writeRootDecl(t, root, "admin", c.pending...)
			err := checkNamedPending(root, lineBranches(branchdecl.DeployBranch{Branch: "develop", Env: "dev", BringingUp: c.marked}), c.named)
			if c.is == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, c.is)
			assert.ErrorContains(t, err, c.want)
		})
	}

	t.Run("宣言が無いか壊れていれば失敗する", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		require.ErrorIs(t, checkNamedPending(root, branches{}, "dev"), os.ErrNotExist)
		writeFile(t, root, bootstrapclose.DeclFile, "{")
		require.ErrorIs(t, checkNamedPending(root, branches{}, "dev"), bootstrapclose.ErrInput)
		require.NoError(t, checkNamedPending(root, branches{}, ""), "名指しも印も無ければ読まない")
	})
}

// Test_bringingUpTrees は、env stg を足す段の木ごとに、check の結果と、stg の ruleset が plan を求め続けることを確かめます。
func Test_bringingUpTrees(t *testing.T) {
	t.Parallel()
	setMark := func(t *testing.T, root string) {
		t.Helper()
		writeFile(t, root, branchesFile, mustReplace(t, requirementBranches, `{"branch": "staging", "env": "stg", "from": ["release/"]}`, `{"branch": "staging", "env": "stg", "from": ["release/"], "bringing_up": true}`))
	}
	nameStg := func(t *testing.T, root string) {
		t.Helper()
		src, err := os.ReadFile(filepath.Join(root, environmentsFile)) //nolint:gosec // テストの一時ディレクトリ
		require.NoError(t, err)
		var rows []map[string]any
		require.NoError(t, json.Unmarshal(src, &rows))
		for _, r := range rows {
			if name, _ := r["name"].(string); slices.Contains([]string{"stg-apply", "stg-apply-identity", "stg-unlock-identity", "stg-unlock", "stg-ops-plan", "stg-ops-apply", "stg-ops-verify"}, name) {
				r["bringing_up_reviewers"] = []string{"repository-owner"}
			}
		}
		writeFile(t, root, environmentsFile, mustJSON(t, rows))
	}
	dropRow := func(t *testing.T, root string) {
		t.Helper()
		checks, err := readChecks(root)
		require.NoError(t, err)
		checks.Checks = slices.DeleteFunc(checks.Checks, func(c checksdecl.Check) bool { return c.PlanEnv == "stg" })
		src, err := json.Marshal(checks)
		require.NoError(t, err)
		writeFile(t, root, checksdecl.File, string(src))
	}
	dropRoot := func(t *testing.T, root string) {
		t.Helper()
		testenv.RemoveUnder(t, root, "env/stg")
	}

	identityFirst := func(t *testing.T, root string) {
		t.Helper()
		writeFile(t, root, "env/admin/identity/stg.tf", mustReplace(t, identityRootFixture, `"x"`, `"stg"`))
	}

	closeStg := func(t *testing.T, root string) {
		t.Helper()
		writeRootDecl(t, root, "admin")
	}

	for name, c := range map[string]struct {
		edits []func(*testing.T, string)
		want  error
	}{
		"土台で、ほかの root が stg の identity を先に宣言している": {[]func(*testing.T, string){setMark, nameStg, dropRow, dropRoot, identityFirst}, nil},
		"土台（印・root なし・検査なし）":                      {[]func(*testing.T, string){setMark, nameStg, dropRow, dropRoot}, nil},
		"root を足した後（印・root・検査）":                   {[]func(*testing.T, string){setMark, nameStg}, nil},
		"印を外し、承認者をまだ残す":                           {[]func(*testing.T, string){nameStg}, nil},
		"閉じた env に承認者が残る":                         {[]func(*testing.T, string){nameStg, closeStg}, errDeclaration},
		"承認者を外して閉じた後":                             {[]func(*testing.T, string){closeStg}, nil},
		"印だけで、名指しを忘れる":                            {[]func(*testing.T, string){setMark}, errDeclaration},
		"印を外した後":                                  {nil, nil},
		"土台で印を忘れる":                                {[]func(*testing.T, string){dropRow, dropRoot}, errEnvironmentMismatch},
		"root を足して検査を忘れる":                         {[]func(*testing.T, string){setMark, nameStg, dropRow}, errPlanRow},
		"印を外した後に検査が無い":                            {[]func(*testing.T, string){dropRow}, errPlanRow},
		"土台に検査だけ在る":                               {[]func(*testing.T, string){setMark, nameStg, dropRoot}, errPlanRow},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := writeRequirementRepo(t)
			writeRootDecl(t, root, "admin", "stg")
			writeFile(t, root, "env/stg/main.tf", "locals {}\n")
			checks, err := readChecks(root)
			require.NoError(t, err)
			yes := true
			checks.Checks = append(checks.Checks, checksdecl.Check{Name: "repo-settings-check", Workflow: "lint.yaml", Paths: []string{}, Scope: checksdecl.ScopeTree, Required: &yes})
			src, err := json.Marshal(checks)
			require.NoError(t, err)
			writeFile(t, root, checksdecl.File, string(src))
			for _, e := range c.edits {
				e(t, root)
			}
			err = run([]string{"check"}, func() (string, error) { return root, nil }, githubClient{}, &bytes.Buffer{})
			if c.want != nil {
				require.ErrorIs(t, err, c.want)
				return
			}
			require.NoError(t, err)
			got, err := os.ReadFile(filepath.Join(root, ".github/settings/rulesets/staging.json")) //nolint:gosec // テストの一時ディレクトリ
			require.NoError(t, err)
			for _, ctx := range []string{"plan-stg-identity", "plan-stg-workload"} {
				assert.Equal(t, 1, strings.Count(string(got), `"`+ctx+`"`))
			}
		})
	}
}

func Test_checkPlanRow(t *testing.T) {
	t.Parallel()
	d := branchdecl.DeployBranch{Branch: "develop", Env: "dev", From: []string{"release/"}}

	t.Run("2つの root の plan を必須とすれば通る", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, checkPlanRow(lineBranches(d), d, planRow()))
	})

	t.Run("required の無い検査は必須でない", func(t *testing.T) {
		t.Parallel()
		c := planRow()
		c.Required = nil
		require.ErrorIs(t, checkPlanRow(lineBranches(d), d, c), errPlanRow)
	})

	t.Run("contexts の順が ruleset と違えば落ちる", func(t *testing.T) {
		t.Parallel()
		c := planRow()
		c.Contexts = []string{"plan-dev-workload", "plan-dev-identity"}
		require.ErrorIs(t, checkPlanRow(lineBranches(d), d, c), errPlanRow)
	})
}

func Test_planContextNames(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"plan-log-archive-identity", "plan-log-archive-workload"}, planContextNames("log-archive"))
}
