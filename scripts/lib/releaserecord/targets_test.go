package releaserecord

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/releasecheckdecl"
)

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

// commentFlow は、検査の job go と、その結果を Pull Request へ書くだけの job を持つ workflow。
const commentFlow = "on:\n" +
	"  workflow_call:\n" +
	"jobs:\n" +
	"  go:\n" +
	"    runs-on: x\n" +
	"    steps:\n" +
	"      - run: make go\n" +
	"  comment:\n" +
	"    needs: [go]\n" +
	"    if: always() && github.event_name == 'pull_request'\n" +
	"    runs-on: x\n" +
	"    continue-on-error: true\n" +
	"    permissions:\n" +
	"      contents: read\n" +
	"      pull-requests: write\n" +
	"    steps:\n" +
	"      - uses: actions/download-artifact@v8\n" +
	"        with:\n" +
	"          artifact-ids: ${{ needs.go.outputs.body }}\n" +
	"          path: ${{ runner.temp }}/comment\n" +
	"          merge-multiple: true\n" +
	"      - uses: ./.github/actions/upsert-pr-comment\n"

// treeFS は、finops を env/admin と env/prd/identity が呼ぶ木を返す。
func treeFS() fstest.MapFS {
	return fstest.MapFS{
		"usecases/finops/main.tf":                      file(""),
		"usecases/finops/tests/unit.tftest.hcl":        file(""),
		"usecases/finops/tests/fixture/main.tf":        file(""),
		"usecases/finops/.terraform/modules/x/main.tf": file(""),
		"usecases/finops/reference/main.tf":            file(""),
		"usecases/finops/reference/policy.tftest.hcl":  file(""),
		"usecases/finops/internal/budget/variables.tf": file(""),
		"usecases/finops/docs/README.md":               file(""),
		"env/admin/main.tf":                            file(`module "finops" { source = "../../usecases/finops" }`),
		"env/admin/tests/imports.tftest.hcl":           file(""),
		"env/prd/identity/main.tf":                     file(`module "finops" { source = "../../../usecases/finops" }`),
		"usecases/other/main.tf":                       file(""),
		".github/workflows/scheduled-verify.yaml":      file("jobs:\n  call-checkov:\n    uses: ./.github/workflows/checkov.yaml\n"),
		".github/workflows/checkov.yaml":               file("jobs:\n  checkov:\n    runs-on: x\n  extra:\n    name: named\n"),
	}
}

var finopsDecl = releasecheckdecl.Decl{
	CommonChecks: []string{"checkov"},
	Usecases:     map[string]releasecheckdecl.Usecase{"finops": {Packages: []string{"plan.finops"}}},
}

func TestReadTargets(t *testing.T) {
	t.Parallel()

	t.Run("usecase の Terraform のディレクトリと、test を持つものと、呼ぶ root を数える", func(t *testing.T) {
		t.Parallel()
		got, err := ReadTargets(treeFS(), finopsDecl)
		require.NoError(t, err)
		assert.Equal(t, Targets{
			Dirs:      map[string][]string{"finops": {"usecases/finops", "usecases/finops/internal/budget", "usecases/finops/reference"}},
			TestDirs:  map[string][]string{"finops": {"usecases/finops", "usecases/finops/reference"}},
			Roots:     map[string][]string{"finops": {"env/admin", "env/prd/identity"}},
			RootTests: map[string]bool{"env/admin": true, "env/prd/identity": false},
			CheckJobs: map[string][]CheckJob{"checkov": checks("checkov", "named")},
		}, got)
	})

	t.Run("宣言の usecase のディレクトリが無ければ ErrTargets", func(t *testing.T) {
		t.Parallel()
		d := releasecheckdecl.Decl{CommonChecks: []string{"checkov"}, Usecases: map[string]releasecheckdecl.Usecase{"gone": {Packages: []string{"plan.x"}}}}
		_, err := ReadTargets(treeFS(), d)
		require.ErrorIs(t, err, ErrTargets)
	})

	t.Run("usecase の下に .tf が1つも無ければ ErrTargets", func(t *testing.T) {
		t.Parallel()
		fsys := treeFS()
		fsys["usecases/empty/README.md"] = file("")
		d := releasecheckdecl.Decl{CommonChecks: []string{"checkov"}, Usecases: map[string]releasecheckdecl.Usecase{"empty": {Packages: []string{"plan.x"}}}}
		_, err := ReadTargets(fsys, d)
		require.ErrorIs(t, err, ErrTargets)
	})

	t.Run("env に usecase の呼び出しが1つも無ければ ErrNoCalls", func(t *testing.T) {
		t.Parallel()
		fsys := fstest.MapFS{"usecases/finops/main.tf": file(""), "env/admin/main.tf": file("")}
		_, err := ReadTargets(fsys, finopsDecl)
		require.ErrorIs(t, err, releasecheckdecl.ErrNoCalls)
	})
}

func Test_terraformDirs(t *testing.T) {
	t.Parallel()

	t.Run("tests と .terraform の下を数えない", func(t *testing.T) {
		t.Parallel()
		got, err := terraformDirs(treeFS(), "usecases/finops")
		require.NoError(t, err)
		assert.Equal(t, []string{"usecases/finops", "usecases/finops/internal/budget", "usecases/finops/reference"}, got)
	})

	t.Run("根が無ければ ErrTargets", func(t *testing.T) {
		t.Parallel()
		_, err := terraformDirs(treeFS(), "usecases/none")
		require.ErrorIs(t, err, ErrTargets)
	})
}

func Test_hasTests(t *testing.T) {
	t.Parallel()

	cases := map[string]bool{
		"usecases/finops":                 true,
		"usecases/finops/reference":       true,
		"usecases/finops/internal/budget": false,
		"env/prd/identity":                false,
		"no/such/dir":                     false,
	}
	for dir, want := range cases {
		t.Run(dir+" を見る", func(t *testing.T) {
			t.Parallel()
			got, err := hasTests(treeFS(), dir)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	t.Run("tests がディレクトリでなければ ErrTargets", func(t *testing.T) {
		t.Parallel()
		fsys := fstest.MapFS{"d/tests": file("")}
		_, err := hasTests(fsys, "d")
		require.ErrorIs(t, err, ErrTargets)
	})
}

func Test_checkJobs(t *testing.T) {
	t.Parallel()

	t.Run("呼ばれる workflow の job の名前か id を辞書順に返す", func(t *testing.T) {
		t.Parallel()
		got, err := checkJobs(treeFS(), []string{"checkov"})
		require.NoError(t, err)
		assert.Equal(t, map[string][]CheckJob{"checkov": checks("checkov", "named")}, got)
	})

	t.Run("matrix の job は展開した名前を返す", func(t *testing.T) {
		t.Parallel()
		fsys := treeFS()
		fsys[".github/workflows/checkov.yaml"] = file("jobs:\n  r:\n    name: r (${{ matrix.shard }}/${{ strategy.job-total }})\n    strategy:\n      fail-fast: false\n      matrix:\n        shard: [1, 2]\n")
		got, err := checkJobs(fsys, []string{"checkov"})
		require.NoError(t, err)
		assert.Equal(t, map[string][]CheckJob{"checkov": checks("r (1/2)", "r (2/2)")}, got)
	})

	t.Run("結果を書くだけの job を、検査の job と分けて返す", func(t *testing.T) {
		t.Parallel()
		fsys := treeFS()
		fsys[".github/workflows/checkov.yaml"] = file(commentFlow)
		got, err := checkJobs(fsys, []string{"checkov"})
		require.NoError(t, err)
		assert.Equal(t, map[string][]CheckJob{"checkov": {{Name: "comment", CommentOnly: true}, {Name: "go"}}}, got)
	})

	t.Run("書くことが無いときに飛ぶ job も、結果を書くだけの job として返し、検査の step を持てば検査の job として返す", func(t *testing.T) {
		t.Parallel()
		src := strings.Replace(commentFlow, "== 'pull_request'", "== 'pull_request' && (needs.go.result != 'success' || needs.go.outputs.comment-quiet != 'true' || needs.go.outputs.comment-status != 'success' || needs.go.outputs.body == '')", 1) +
			"        with:\n          marker: <!-- go -->\n          status: ${{ needs.go.outputs.comment-status }}\n          body-file: ${{ runner.temp }}/comment/go.md\n"
		for step, only := range map[string]bool{"": true, "      - run: make x\n": false} {
			fsys := treeFS()
			fsys[".github/workflows/checkov.yaml"] = file(src + step)
			got, err := checkJobs(fsys, []string{"checkov"})
			require.NoError(t, err)
			assert.Equal(t, map[string][]CheckJob{"checkov": {{Name: "comment", CommentOnly: only}, {Name: "go"}}}, got)
		}
	})

	t.Run("2つの job が同じ名前になれば ErrTargets", func(t *testing.T) {
		t.Parallel()
		fsys := treeFS()
		fsys[".github/workflows/checkov.yaml"] = file("jobs:\n  r:\n    name: r (${{ matrix.shard }}/${{ strategy.job-total }})\n    strategy:\n      matrix:\n        shard: [1, 2]\n  other:\n    name: r (1/2)\n")
		_, err := checkJobs(fsys, []string{"checkov"})
		require.ErrorIs(t, err, ErrTargets)
	})

	for name, job := range map[string]string{
		"呼び出しの job が名前を持つ":         "  call-kics:\n    name: x\n    uses: ./.github/workflows/checkov.yaml\n",
		"呼び出しの job が matrix を持つ":   "  call-kics:\n    uses: ./.github/workflows/checkov.yaml\n    strategy:\n      matrix:\n        a: [1]\n",
		"ほかの job が検査の job の名前を名乗る": "  other:\n    name: call-checkov / checkov\n    runs-on: x\n",
	} {
		t.Run(name+"なら、結果の出所を決められないので ErrTargets", func(t *testing.T) {
			t.Parallel()
			fsys := treeFS()
			fsys[VerifyWorkflow] = file(string(fsys[VerifyWorkflow].Data) + job)
			_, err := checkJobs(fsys, []string{"checkov"})
			require.ErrorIs(t, err, ErrTargets)
			assert.Contains(t, err.Error(), "name と strategy を持てません")
		})
	}

	t.Run("検査を呼ぶ job が無ければ ErrTargets", func(t *testing.T) {
		t.Parallel()
		_, err := checkJobs(treeFS(), []string{"kics"})
		require.ErrorIs(t, err, ErrTargets)
	})

	t.Run("リポジトリの外の workflow を呼べば ErrTargets", func(t *testing.T) {
		t.Parallel()
		fsys := treeFS()
		fsys[VerifyWorkflow] = file("jobs:\n  call-checkov:\n    uses: o/r/.github/workflows/checkov.yaml@main\n")
		_, err := checkJobs(fsys, []string{"checkov"})
		require.ErrorIs(t, err, ErrTargets)
	})

	t.Run("呼ばれる workflow が無ければ ErrTargets", func(t *testing.T) {
		t.Parallel()
		fsys := treeFS()
		delete(fsys, ".github/workflows/checkov.yaml")
		_, err := checkJobs(fsys, []string{"checkov"})
		require.ErrorIs(t, err, ErrTargets)
	})

	t.Run("scheduled-verify が無ければ ErrTargets", func(t *testing.T) {
		t.Parallel()
		fsys := treeFS()
		delete(fsys, VerifyWorkflow)
		_, err := checkJobs(fsys, []string{"checkov"})
		require.ErrorIs(t, err, ErrTargets)
	})
}
