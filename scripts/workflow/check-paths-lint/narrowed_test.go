package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/makedb"
)

func Test_deriversOf(t *testing.T) {
	t.Parallel()

	t.Run("plan_env を持つ検査と、宣言に無くても名前で決まる検査を導く", func(t *testing.T) {
		t.Parallel()
		got := deriversOf(checksdecl.Decl{Checks: []checksdecl.Check{{Name: "p", PlanEnv: "dev"}, {Name: "go-lint"}}})
		assert.ElementsMatch(t, append(checksdecl.NarrowedNames(), "p"), slices.Collect(maps.Keys(got)))
	})

	t.Run("plan_env を持つ検査も、読む入力の漏れを返す", func(t *testing.T) {
		t.Parallel()
		files := narrowedFiles()
		files[".github/workflows/plan-gate.yaml"] = "jobs:\n  j:\n    steps:\n      - run: make gate-b\n"
		files["scripts/terraform/extra/m.go"] = "package main\n"
		files["env/a/x.tf"] = "resource \"aws_kms_key\" \"k\" {\n  description = file(\"${path.module}/README.md\")\n}\n\nlocals {\n  b = fileset(\"${path.module}/../../modules/a\", \"*.tf\")\n}\n"
		files["env/a/README.md"] = "x\n"
		files["conftest/hcl/root/decl.json"] = `{"root_decl": {"management_env": "admin", "usecases": {"state-backend": "bootstrap", "deployment-identity": "bootstrap"}}}`
		c := narrowedCheck()
		c.Name, c.PlanEnv = "p", "a"
		decl := checksdecl.Decl{Checks: []checksdecl.Check{c}}
		ders := deriversOf(decl)
		_, blocking, _, err := derived(writeRepo(t, files), decl, mustDB(t), slices.Sorted(maps.Keys(files)), map[string]deriver{"p": ders["p"]})
		require.NoError(t, err)
		msgs := make([]string, 0, len(blocking))
		for _, b := range blocking {
			msgs = append(msgs, b.Message)
		}
		assert.Contains(t, strings.Join(msgs, "\n"), "env/a/README.md")
		assert.Contains(t, strings.Join(msgs, "\n"), "入力 modules/a/", "呼ばない module を fileset で読む")
		assert.Contains(t, strings.Join(msgs, "\n"), "plan-gate.yaml")
		assert.Contains(t, strings.Join(msgs, "\n"), "scripts/terraform/extra", "前の job だけが起動する道具")
	})

	t.Run("名前で決まる検査が宣言に無ければ、導く段が errUnreadable で落ちる", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := derived("", checksdecl.Decl{}, makedb.DB{}, nil, deriversOf(checksdecl.Decl{}))
		require.ErrorIs(t, err, errUnreadable)
	})
}

// narrowedFiles は、paths を導く検査 iac-scan の、食い違いの無い木です。
func narrowedFiles() map[string]string {
	files := map[string]string{
		".github/workflows/g.yaml":              "jobs:\n  j:\n    steps:\n      - uses: ./.github/actions/go-modules\n      - run: make gate-a\n",
		".github/actions/go-modules/action.yml": "runs:\n  steps: []\n",
		"scripts/terraform/gate/m.go":           "package main\n\nimport _ \"scripts/lib/x\"\n\nconst c = \"cfg/a.json\"\n",
		"scripts/lib/x/x.go":                    "package x\n\nconst c = \"cfg/b.json\"\n",
		"cfg/a.json":                            "{}\n",
		"cfg/b.json":                            "{}\n",
		"docker-compose.yaml":                   "\n",
		"docker/images-pin.toml":                "\n",
		"usecases/README.md":                    "x\n",
	}
	for _, tr := range checksdecl.InputTrees() {
		for _, e := range tr.Exts {
			if tr.Dir == ".github/workflows" {
				continue
			}
			files[tr.Dir+"/a/x."+e] = "\n"
		}
	}
	return files
}

func narrowedCheck() checksdecl.Check {
	return checksdecl.Check{Name: "iac-scan", Workflow: "g.yaml", Paths: []string{
		".github/workflows/g.yaml", checksdecl.File, ".github/actions/go-modules/**", "scripts/terraform/gate/**", "Makefile", "cfg/a.json", "cfg/b.json",
		"docker-compose.yaml", "docker/images-pin.toml", "scripts/go.mod", "scripts/go.sum",
	}}
}

// deriveIn は、files を木にして c の paths を導く。
func deriveIn(t *testing.T, files map[string]string, c checksdecl.Check) (want, findings []string) {
	t.Helper()
	want, findings, err := deriveNarrowed(writeRepo(t, files), checksdecl.Decl{}, c, mustDB(t), slices.Sorted(maps.Keys(files)))
	require.NoError(t, err)
	return want, findings
}

func Test_deriveNarrowed(t *testing.T) {
	t.Parallel()

	t.Run("入力がそろっていれば、手で書く部分に木の glob と lib を続け、食い違いを返さない", func(t *testing.T) {
		t.Parallel()
		c := narrowedCheck()
		want, findings := deriveIn(t, narrowedFiles(), c)
		assert.Empty(t, findings)
		assert.Equal(t, slices.Concat(c.Paths, treeGlobs(), []string{"scripts/lib/x/**"}), want)
	})

	for _, p := range narrowedCheck().Paths {
		t.Run("手で書く "+p+" が欠ければ文を返す", func(t *testing.T) {
			t.Parallel()
			c := narrowedCheck()
			c.Paths = slices.DeleteFunc(c.Paths, func(q string) bool { return q == p })
			_, findings := deriveIn(t, narrowedFiles(), c)
			require.NotEmpty(t, findings)
			assert.Contains(t, strings.Join(findings, "\n"), strings.TrimSuffix(p, "/**"))
		})
	}

	for name, tc := range map[string]struct {
		edit func(map[string]string)
		want string
	}{
		"道具のコードが、追跡しているファイルを新しく名指す": {func(f map[string]string) {
			f["cfg/new.json"] = "{}\n"
			f["scripts/terraform/gate/n.go"] = "package main\n\nconst n = \"cfg/new.json\"\n"
		}, "cfg/new.json"},
		"入れ子の action が、別の道具を起動する入口を呼ぶ": {func(f map[string]string) {
			f[".github/actions/go-modules/action.yml"] = "runs:\n  steps:\n    - run: make gate-b\n      shell: bash\n"
			f["scripts/terraform/extra/m.go"] = "package main\n"
		}, "scripts/terraform/extra"},
		".tf が木の外のファイルを読む": {func(f map[string]string) {
			f["conf/z.json"] = "{}\n"
			f["env/a/x.tf"] = "locals {\n  a = file(\"${path.module}/../../conf/z.json\")\n}\n"
		}, "conf/z.json"},
		"テンプレートが木の md を読む": {func(f map[string]string) {
			f["usecases/a/x.tftpl"] = "${file(\"${path.module}/../README.md\")}"
		}, "usecases/README.md"},
		".tf の式の読むファイルを決められない": {func(f map[string]string) {
			f["env/a/x.tf"] = "locals {\n  a = fileset(path.module, \"*.md\")\n}\n"
		}, "fileset"},
		"木の reference に md だけが在る": {func(f map[string]string) { f["usecases/new/reference/README.md"] = "x\n" }, "policy-input.tftest.hcl"},
		"木に新しい拡張子のファイルが在る":        {func(f map[string]string) { f["modules/a/x.json"] = "{}\n" }, "modules/a/x.json"},
	} {
		t.Run(name+"なら文を返す", func(t *testing.T) {
			t.Parallel()
			files := narrowedFiles()
			tc.edit(files)
			_, findings := deriveIn(t, files, narrowedCheck())
			assert.Contains(t, strings.Join(findings, "\n"), tc.want)
		})
	}

	t.Run("terraform のテストの式は、terraform-gates だけが読む", func(t *testing.T) {
		t.Parallel()
		files := narrowedFiles()
		files["fixtures/expected.md"] = "x\n"
		files["env/a/tests/x.tftest.hcl"] = "run \"a\" {\n  x = file(\"../../fixtures/expected.md\")\n}\n"
		c := narrowedCheck()
		_, scan := deriveIn(t, files, c)
		assert.NotContains(t, strings.Join(scan, "\n"), "fixtures/expected.md")
		c.Name = "terraform-gates"
		_, gates := deriveIn(t, files, c)
		assert.Contains(t, strings.Join(gates, "\n"), "fixtures/expected.md")
	})

	t.Run("道具が新しい lib を import すれば、導いた並びに入る", func(t *testing.T) {
		t.Parallel()
		files := narrowedFiles()
		files["scripts/lib/y/y.go"] = "package y\n"
		files["scripts/lib/x/x.go"] = "package x\n\nimport _ \"scripts/lib/y\"\n"
		want, _ := deriveIn(t, files, narrowedCheck())
		assert.Contains(t, want, "scripts/lib/y/**")
	})

	t.Run("workflow が無ければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		_, _, err := deriveNarrowed(t.TempDir(), checksdecl.Decl{}, narrowedCheck(), mustDB(t), nil)
		require.ErrorIs(t, err, errUnreadable)
	})
}

func Test_missingInputs(t *testing.T) {
	t.Parallel()

	t.Run("覆わない入力だけを、名前の順に返す", func(t *testing.T) {
		t.Parallel()
		got := missingInputs("c", []string{"b/**"}, map[string]string{"z": "Z", "b/x": "B", "a": "A"})
		assert.Equal(t, []string{"検査 c の入力 a（A）が paths にありません", "検査 c の入力 z（Z）が paths にありません"}, got)
	})
}

func Test_isTreeGlob(t *testing.T) {
	t.Parallel()

	t.Run("木の全体と拡張子の glob だけを導く部分とする", func(t *testing.T) {
		t.Parallel()
		for p, want := range map[string]bool{
			"env/**": true, "usecases/**/*.tf": true, "env/dev/**/*.tf": true, "env/admin/identity/*.tf": true,
			"modules/**/*.old": true, "modules/a/*.old": false, "usecases/a/README.md": false, "env/dev/**": false, "**/*.tf": false, "environment/**": false,
		} {
			assert.Equal(t, want, isTreeGlob(p), p)
		}
	})
}

func Test_isTerraform(t *testing.T) {
	t.Parallel()

	assert.True(t, isTerraform("env/dev/main.tf"))
	assert.False(t, isTerraform("environment/main.tf"))
	assert.False(t, isTerraform("conftest/hcl/a.rego"))
}

func Test_planGlobs(t *testing.T) {
	t.Parallel()

	repo := writeRepo(t, map[string]string{
		"conftest/hcl/root/decl.json": `{"root_decl": {"management_env": "admin", "usecases": {"state-backend": "bootstrap", "deployment-identity": "bootstrap"}}}`,
		"env/admin/main.tf":           "resource \"aws_kms_key\" \"k\" {}\n",
		"env/dev/main.tf":             "module \"a\" {\n  source = \"../../usecases/a\"\n}\n",
		"usecases/a/main.tf":          "resource \"aws_kms_key\" \"k\" {}\n",
		"usecases/b/main.tf":          "resource \"aws_kms_key\" \"k\" {}\n",
	})

	t.Run("plan でない検査は、木の全体の glob を返す", func(t *testing.T) {
		t.Parallel()
		got, err := planGlobs(repo, checksdecl.Check{Name: "iac-scan"})
		require.NoError(t, err)
		assert.Equal(t, treeGlobs(), got)
	})

	t.Run("plan は、env の root と、root が呼ぶ usecase だけを返す", func(t *testing.T) {
		t.Parallel()
		got, err := planGlobs(repo, checksdecl.Check{Name: "p", PlanEnv: "dev"})
		require.NoError(t, err)
		assert.Equal(t, []string{
			"usecases/a/**/*.tf", "usecases/a/**/*.hcl", "usecases/**/*.tftpl", "env/dev/**/*.tf", "env/dev/**/*.hcl", "env/admin/identity/*.tf",
		}, got)
	})

	t.Run("管理アカウントの plan は、どの env の identity root も返す", func(t *testing.T) {
		t.Parallel()
		got, err := planGlobs(repo, checksdecl.Check{Name: "p", PlanEnv: "admin"})
		require.NoError(t, err)
		assert.Contains(t, got, "env/*/identity/*.tf")
		assert.NotContains(t, got, "usecases/a/**/*.tf")
	})

	t.Run("root か宣言を読めなければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		_, err := planGlobs(repo, checksdecl.Check{Name: "p", PlanEnv: "none"})
		require.ErrorIs(t, err, errUnreadable)
		_, err = planGlobs(writeRepo(t, map[string]string{"env/dev/main.tf": "resource \"aws_kms_key\" \"k\" {}\n"}), checksdecl.Check{Name: "p", PlanEnv: "dev"})
		require.ErrorIs(t, err, errUnreadable)
	})
}

func Test_treeGlobs(t *testing.T) {
	t.Parallel()

	t.Run("木と拡張子の組を、宣言の順に並べる", func(t *testing.T) {
		t.Parallel()
		got := treeGlobs()
		assert.Equal(t, []string{"usecases/**/*.tf", "usecases/**/*.hcl", "usecases/**/*.tftpl", "modules/**/*.tf"}, got[:4])
	})
}

func Test_extGlobs(t *testing.T) {
	t.Parallel()

	got := extGlobs([]checksdecl.TerraformTree{{Dir: "a", Exts: []string{"x", "y"}}, {Dir: "b", Exts: []string{"x"}}})
	assert.Equal(t, []string{"a/**/*.x", "a/**/*.y", "b/**/*.x"}, got)
	assert.Empty(t, extGlobs(nil))
}

func Test_treeFindings(t *testing.T) {
	t.Parallel()

	tree := func(extra ...string) (string, []string) {
		files := map[string]string{}
		for _, f := range slices.Concat(slices.Sorted(maps.Keys(narrowedFiles())), extra) {
			files[f] = "\n"
		}
		return writeRepo(t, files), slices.Sorted(maps.Keys(files))
	}

	t.Run("普通の md と、木の外のファイルは通す", func(t *testing.T) {
		t.Parallel()
		repo, tracked := tree("usecases/a/docs/adr/0001-x.md", "docs/x.json")
		assert.Empty(t, treeFindings(repo, tracked))
	})

	t.Run("一覧に無い拡張子と、拡張子の無いファイルは文を返す", func(t *testing.T) {
		t.Parallel()
		repo, tracked := tree("env/a/x.json", "env/a/Makefile")
		assert.Len(t, treeFindings(repo, tracked), 2)
	})

	t.Run("当たるファイルの無くなった glob は文を返す", func(t *testing.T) {
		t.Parallel()
		repo, tracked := tree()
		tracked = slices.DeleteFunc(tracked, func(f string) bool { return strings.HasSuffix(f, ".tftpl") })
		got := treeFindings(repo, tracked)
		require.Len(t, got, 1)
		assert.Contains(t, got[0], "usecases/**/*.tftpl")
	})
}

func Test_docFinding(t *testing.T) {
	t.Parallel()

	for f, want := range map[string]string{
		"usecases/a/README.md":                 "",
		"usecases/a/bad.tf.json/README.md":     "bad.tf.json",
		"env/a/.terraform.lock.hcl/README.md":  ".terraform.lock.hcl",
		"usecases/new/reference/README.md":     "policy-input.tftest.hcl",
		"usecases/a/reference/README.md":       "",
		"usecases/a/reference/tests/README.md": "",
	} {
		t.Run(f, func(t *testing.T) {
			t.Parallel()
			got := docFinding(writeRepo(t, map[string]string{f: "x\n"}), f, []string{f, "usecases/a/reference/tests/policy-input.tftest.hcl"})
			if want == "" {
				assert.Empty(t, got)
				return
			}
			assert.Contains(t, got, want)
		})
	}

	t.Run("symlink の md と、無い md は文を返す", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"env/a.md": "x\n"})
		require.NoError(t, os.Symlink("a.md", filepath.Join(repo, "env", "b.md")))
		assert.Contains(t, docFinding(repo, "env/b.md", nil), "通常のファイルではない")
		assert.Contains(t, docFinding(repo, "env/none.md", nil), "確かめられません")
	})
}
