package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/checkset"
	"scripts/lib/makedb"
)

// derivedDB は、入口 gate-a が mk の a.mk の recipe で道具 terraform/gate を起動し、変数 RUN_SCRIPT を runner.mk が定義する
// データベース。
const derivedDB = "# makefile (from `.makefiles/runner.mk', line 1)\n" +
	"RUN_SCRIPT = go run ./$(1)\n" +
	"# Files\n\n" +
	"gate-a:\n" +
	"#  recipe to execute (from `.makefiles/a.mk', line 1):\n" +
	"\t@$(call RUN_SCRIPT,terraform/gate)\n\n" +
	"gate-b:\n" +
	"#  recipe to execute (from `.makefiles/b.mk', line 1):\n" +
	"\t@$(call RUN_SCRIPT,terraform/extra)\n\n" +
	"# VPATH Search Paths\n"

// derivedRepo は、workflow が make gate-a を起動し、道具 terraform/gate が scripts/lib/x を import する木を返す。
func derivedRepo(t *testing.T, target string) string {
	t.Helper()
	return writeRepo(t, map[string]string{
		".github/workflows/g.yaml":     "jobs:\n  j:\n    steps:\n      - run: make " + target + " RUNNER_MODE=host\n",
		"scripts/terraform/gate/m.go":  "package main\n\nimport _ \"scripts/lib/x\"\n",
		"scripts/terraform/extra/m.go": "package main\n",
		"scripts/lib/x/x.go":           "package x\n",
	})
}

func mustDB(t *testing.T) makedb.DB {
	t.Helper()
	db, err := makedb.Parse(derivedDB)
	require.NoError(t, err)
	return db
}

func mustWalk(t *testing.T, repo string) checksdecl.Run {
	t.Helper()
	w, err := checksdecl.WalkRun(repo, "g.yaml")
	require.NoError(t, err)
	return w
}

func Test_entryTargets(t *testing.T) {
	t.Parallel()

	t.Run("option と代入を除き、重ねずに並べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a", "b"}, entryTargets([]string{"make a RUNNER_MODE=host", "make -k b a"}))
	})
}

func Test_checksetTargets(t *testing.T) {
	t.Parallel()

	t.Run("検査の組の道具を起動する recipe は、組の入口を返す", func(t *testing.T) {
		t.Parallel()
		got, err := checksetTargets("tf-static-check", []string{`@$(call RUN_SCRIPT_HOST,release/check-set,run -set $@)`})
		require.NoError(t, err)
		assert.Contains(t, got, "tf-lint")
	})

	t.Run("ほかの recipe は何も返さない", func(t *testing.T) {
		t.Parallel()
		got, err := checksetTargets("x", []string{"@true"})
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("知らない組は checkset.ErrUnknown", func(t *testing.T) {
		t.Parallel()
		_, err := checksetTargets("none", []string{"release/check-set"})
		require.ErrorIs(t, err, checkset.ErrUnknown)
	})
}

func Test_derivePaths(t *testing.T) {
	t.Parallel()

	t.Run("手で書く部分（.makefiles も含む）の後に、木の拡張子の glob と、import の閉包の lib を続ける", func(t *testing.T) {
		t.Parallel()
		repo := derivedRepo(t, "gate-a")
		c := checksdecl.Check{Name: "g", Paths: []string{"scripts/terraform/gate/**", "scripts/lib/**", ".makefiles/**", "Makefile", "env/**", "env/**/*.old", "conftest/**"}}
		want, findings, launched, err := derivePaths(repo, c, mustWalk(t, repo), mustDB(t))
		require.NoError(t, err)
		assert.Empty(t, findings)
		assert.Equal(t, slices.Concat([]string{"scripts/terraform/gate/**", ".makefiles/**", "Makefile", "conftest/**"}, treeGlobs(), []string{"scripts/lib/x/**"}), want)
		assert.Equal(t, []string{"scripts/terraform/gate"}, launched)
	})

	t.Run("make の入口を起動する検査の paths に Makefile が無ければ文を返す", func(t *testing.T) {
		t.Parallel()
		repo := derivedRepo(t, "gate-a")
		c := checksdecl.Check{Name: "g", Paths: []string{"scripts/terraform/gate/**"}}
		_, findings, _, err := derivePaths(repo, c, mustWalk(t, repo), mustDB(t))
		require.NoError(t, err)
		require.Len(t, findings, 1)
		assert.Contains(t, findings[0], "Makefile")
	})

	// workflow が make を通さずに直に build する道具は、make のデータベースに現れない。
	t.Run("workflow が go build で起動する道具が paths に無ければ文を返す", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{
			".github/workflows/g.yaml":     "jobs:\n  j:\n    steps:\n      - run: GOWORK=off go -C scripts build -o ../tmp/bin/x ./terraform/extra\n      - run: make gate-a RUNNER_MODE=host\n",
			"scripts/terraform/gate/m.go":  "package main\n",
			"scripts/terraform/extra/m.go": "package main\n",
		})
		c := checksdecl.Check{Name: "g", Paths: []string{"scripts/terraform/gate/**", ".makefiles/**", "Makefile"}}
		_, findings, _, err := derivePaths(repo, c, mustWalk(t, repo), mustDB(t))
		require.NoError(t, err)
		require.Len(t, findings, 1)
		assert.Contains(t, findings[0], "go build で起動する道具 scripts/terraform/extra")
	})

	// make が起動する道具が paths に無いと、その道具の変更で検査が走らない。
	t.Run("make が起動する道具が paths に無ければ文を返す", func(t *testing.T) {
		t.Parallel()
		repo := derivedRepo(t, "gate-b")
		c := checksdecl.Check{Name: "g", Paths: []string{"env/**", ".makefiles/**", "Makefile"}}
		_, findings, _, err := derivePaths(repo, c, mustWalk(t, repo), mustDB(t))
		require.NoError(t, err)
		require.Len(t, findings, 1)
		assert.Contains(t, findings[0], "scripts/terraform/extra")
	})

	t.Run("workflow に make の起動が無ければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{".github/workflows/g.yaml": "jobs:\n  j:\n    steps:\n      - run: echo x\n"})
		_, _, _, err := derivePaths(repo, checksdecl.Check{Name: "g"}, mustWalk(t, repo), mustDB(t))
		require.ErrorIs(t, err, errUnreadable)
	})

	t.Run("make の入口がデータベースに無ければ errMakeDB", func(t *testing.T) {
		t.Parallel()
		repo := derivedRepo(t, "none")
		_, _, _, err := derivePaths(repo, checksdecl.Check{Name: "g"}, mustWalk(t, repo), mustDB(t))
		require.ErrorIs(t, err, errMakeDB)
	})
}

func Test_derived(t *testing.T) {
	t.Parallel()
	fixed := func(_ string, _ checksdecl.Check, _ makedb.DB, _ []string) ([]string, []string, error) {
		return []string{"x/**"}, []string{"道具の文"}, nil
	}
	ders := map[string]deriver{"a": fixed}

	t.Run("導いたものと違えば、導く途中の文を blocking に、違いを drift に返す", func(t *testing.T) {
		t.Parallel()
		decl := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "a", Paths: []string{"y/**"}}}}
		wants, blocking, drift, err := derived("", decl, makedb.DB{}, nil, ders)
		require.NoError(t, err)
		assert.Equal(t, map[string][]string{"a": {"x/**"}}, wants)
		require.Len(t, blocking, 1)
		assert.Equal(t, "道具の文", blocking[0].Message)
		require.Len(t, drift, 1)
		assert.Contains(t, drift[0].Message, "make check-paths-apply")
	})

	t.Run("導いたものと同じなら drift は無い", func(t *testing.T) {
		t.Parallel()
		decl := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "a", Paths: []string{"x/**"}}}}
		_, blocking, drift, err := derived("", decl, makedb.DB{}, nil, ders)
		require.NoError(t, err)
		assert.Len(t, blocking, 1)
		assert.Empty(t, drift)
	})

	t.Run("立ち上げの途中の木でも、足りない glob は drift にし、余る glob だけなら drift は無い", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{startingRecord: "{}\n"})
		wide := func(_ string, _ checksdecl.Check, _ makedb.DB, _ []string) ([]string, []string, error) {
			return []string{"usecases/a/**/*.tf"}, nil, nil
		}
		for p, want := range map[string]int{"usecases/a/**/*.tf": 0, "usecases/c/**/*.tf": 1} {
			decl := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "a", PlanEnv: "x", Paths: []string{p, "usecases/b/**/*.tf"}}}}
			_, _, drift, err := derived(repo, decl, makedb.DB{}, nil, map[string]deriver{"a": wide})
			require.NoError(t, err)
			assert.Len(t, drift, want, p)
		}
	})

	t.Run("導く検査が宣言に無ければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		_, _, _, err := derived("", checksdecl.Decl{}, makedb.DB{}, nil, ders)
		require.ErrorIs(t, err, errUnreadable)
	})
}

func Test_comparedPaths(t *testing.T) {
	t.Parallel()
	plan := checksdecl.Check{Name: "p", PlanEnv: "a", Paths: []string{"Makefile", "env/**", "usecases/a/**/*.tf", "usecases/b/**/*.tf"}}
	want := []string{"Makefile", "usecases/a/**/*.tf", "modules/c/**/*.tf"}
	record := map[string]string{startingRecord: "{}\n"}

	t.Run("立ち上げの途中の木では、plan の検査の余る拡張子の glob だけを除く", func(t *testing.T) {
		t.Parallel()
		got, err := comparedPaths(writeRepo(t, record), plan, want)
		require.NoError(t, err)
		assert.Equal(t, []string{"Makefile", "env/**", "usecases/a/**/*.tf"}, got)
		assert.Len(t, plan.Paths, 4, "渡した宣言は変えない")
	})

	t.Run("記録の無い木では除かない", func(t *testing.T) {
		t.Parallel()
		got, err := comparedPaths(t.TempDir(), plan, want)
		require.NoError(t, err)
		assert.Equal(t, plan.Paths, got)
	})

	t.Run("plan でない検査では、途中の木でも除かない", func(t *testing.T) {
		t.Parallel()
		c := checksdecl.Check{Name: "g", Paths: plan.Paths}
		got, err := comparedPaths(writeRepo(t, record), c, want)
		require.NoError(t, err)
		assert.Equal(t, plan.Paths, got)
	})

	t.Run("記録の在否を確かめられなければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		_, err := comparedPaths(writeRepo(t, map[string]string{".github": "x"}), plan, want)
		require.ErrorIs(t, err, errUnreadable)
	})
}

func Test_apply(t *testing.T) {
	t.Parallel()

	t.Run("導く検査の paths だけを替えて書き直す", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{checksdecl.File: "{}\n"})
		yes := true
		decl := checksdecl.Decl{Checks: []checksdecl.Check{
			{Name: "a", Workflow: "a.yaml", Paths: []string{"old/**"}, Scope: checksdecl.ScopeTree, Required: &yes},
			{Name: "b", Workflow: "b.yaml", Paths: []string{"keep/**"}, Scope: checksdecl.ScopeTree, Required: &yes},
		}}
		require.NoError(t, apply(repo, decl, map[string][]string{"a": {"new/**"}}))
		got, err := checksdecl.ReadDecl(repo)
		require.NoError(t, err)
		assert.Equal(t, []string{"new/**"}, got.Checks[0].Paths)
		assert.Equal(t, []string{"keep/**"}, got.Checks[1].Paths)
	})

	t.Run("読めない宣言になるなら書かない", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{checksdecl.File: "{}\n"})
		require.ErrorIs(t, apply(repo, checksdecl.Decl{}, nil), errUnreadable)
		raw, err := os.ReadFile(filepath.Join(repo, checksdecl.File)) //nolint:gosec // t.TempDir の下
		require.NoError(t, err)
		assert.Equal(t, "{}\n", string(raw))
	})
}

func Test_makeDatabase(t *testing.T) {
	t.Parallel()

	t.Run("入口を名指さずにデータベースを読む", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"Makefile": "a:\n\t@touch should-not-run\n"})
		db, err := makeDatabase(repo)
		require.NoError(t, err)
		assert.Contains(t, db.Rules, "a")
		assert.NoFileExists(t, filepath.Join(repo, "should-not-run"))
	})

	t.Run("make が入口の無いこと以外で落ちれば errMakeDB", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"Makefile": "$(error broken)\n"})
		_, err := makeDatabase(repo)
		require.ErrorIs(t, err, errMakeDB)
	})
}

func fixedDers(ders map[string]deriver) func(checksdecl.Decl) map[string]deriver {
	return func(checksdecl.Decl) map[string]deriver { return ders }
}

func Test_run_apply(t *testing.T) {
	t.Parallel()
	decl := "{\n  \"checks\": [\n    {\n      \"name\": \"a\",\n      \"workflow\": \"a.yaml\",\n      \"paths\": [\n        \"old/**\"\n      ],\n      \"scope\": \"tree\",\n      \"required\": true\n    }\n  ]\n}\n"
	db := func(string) (makedb.DB, error) { return makedb.DB{}, nil }
	ls := func(tracked ...string) lsFunc { return func(string) ([]string, error) { return tracked, nil } }

	t.Run("-apply は導いた paths を書く", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{checksdecl.File: decl})
		ders := map[string]deriver{"a": func(string, checksdecl.Check, makedb.DB, []string) ([]string, []string, error) {
			return []string{"new/**"}, nil, nil
		}}
		require.NoError(t, run([]string{"-repo", repo, "-apply"}, &bytes.Buffer{}, ls("a"), nil, db, fixedDers(ders)))
		got, err := checksdecl.ReadDecl(repo)
		require.NoError(t, err)
		assert.Equal(t, []string{"new/**"}, got.Checks[0].Paths)
	})

	// 導く途中の食い違いを残したまま書くと、書いた宣言が道具の入力を欠いたまま成功を報告する。
	t.Run("-apply は導く途中の食い違いがあれば書かずに落ちる", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{checksdecl.File: decl})
		ders := map[string]deriver{"a": func(string, checksdecl.Check, makedb.DB, []string) ([]string, []string, error) {
			return []string{"new/**"}, []string{"道具が paths にありません"}, nil
		}}
		err := run([]string{"-repo", repo, "-apply"}, &bytes.Buffer{}, ls("a"), nil, db, fixedDers(ders))
		require.ErrorIs(t, err, errFindings)
		raw, rerr := os.ReadFile(filepath.Join(repo, checksdecl.File)) //nolint:gosec // t.TempDir の下
		require.NoError(t, rerr)
		assert.Equal(t, decl, string(raw))
	})

	t.Run("make のデータベースを読めなければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{checksdecl.File: decl})
		bad := func(string) (makedb.DB, error) { return makedb.DB{}, errMakeDB }
		err := run([]string{"-repo", repo}, &bytes.Buffer{}, ls("a"), nil, bad, fixedDers(map[string]deriver{"a": nil}))
		require.ErrorIs(t, err, errUnreadable)
	})
}

func Test_goBuildTools(t *testing.T) {
	t.Parallel()

	t.Run("1行の複数の package を全部拾い、コメントの行と go build でない行は見ない", func(t *testing.T) {
		t.Parallel()
		got := goBuildTools([]string{
			"GOWORK=off go -C scripts build -o ../tmp/bin/ ./terraform/a ./terraform/b\n# go -C scripts build ./terraform/c\necho ./terraform/d",
			"go -C scripts build ./terraform/a",
		})
		assert.Equal(t, []string{"scripts/terraform/a", "scripts/terraform/b"}, got)
	})
}

func Test_run_blocking(t *testing.T) {
	t.Parallel()
	decl := "{\n  \"checks\": [\n    {\n      \"name\": \"a\",\n      \"workflow\": \"a.yaml\",\n      \"paths\": [\n        \"x/**\"\n      ],\n      \"scope\": \"tree\",\n      \"required\": true\n    }\n  ]\n}\n"

	// 導いたものと同じでも、paths に無い道具を見逃すと、その道具の変更で検査が走らない。
	t.Run("導いたものとの違いが無くても、導く途中の食い違いがあれば落とす", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{checksdecl.File: decl})
		ders := map[string]deriver{"a": func(string, checksdecl.Check, makedb.DB, []string) ([]string, []string, error) {
			return []string{"x/**"}, []string{"道具 scripts/terraform/z が paths にありません"}, nil
		}}
		var out bytes.Buffer
		err := run([]string{"-repo", repo}, &out, func(string) ([]string, error) { return []string{"x/a"}, nil }, nil,
			func(string) (makedb.DB, error) { return makedb.DB{}, nil }, fixedDers(ders))
		require.ErrorIs(t, err, errFindings)
		assert.Contains(t, out.String(), "scripts/terraform/z")
	})
}

func Test_splitManual(t *testing.T) {
	t.Parallel()

	t.Run("scripts/lib と Terraform の木の glob を除いた手で書く部分と、名指した道具の package を返す", func(t *testing.T) {
		t.Parallel()
		manual, tools := splitManual([]string{"scripts/terraform/gate/**", "scripts/lib/x/**", "env/**", "scripts/go.mod"})
		assert.Equal(t, []string{"scripts/terraform/gate/**", "scripts/go.mod"}, manual)
		assert.Equal(t, []string{"scripts/terraform/gate"}, tools)
	})
}

func Test_launchedTools(t *testing.T) {
	t.Parallel()

	t.Run("make の入口の recipe と workflow の go build が起動する道具を、起動の仕方とともに返す", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{
			".github/workflows/g.yaml": "jobs:\n  j:\n    steps:\n      - run: go -C scripts build ./terraform/built\n      - run: make gate-a RUNNER_MODE=host\n",
		})
		got, err := launchedTools(mustWalk(t, repo), mustDB(t))
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"scripts/terraform/gate": "make の入口が起動する", "scripts/terraform/built": "workflow が go build で起動する"}, got)
	})

	t.Run("入れ子の action の make の入口が起動する道具も返す", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{
			".github/workflows/g.yaml":     "jobs:\n  j:\n    steps:\n      - uses: ./.github/actions/a\n",
			".github/actions/a/action.yml": "runs:\n  steps:\n    - run: make gate-b\n      shell: bash\n",
		})
		got, err := launchedTools(mustWalk(t, repo), mustDB(t))
		require.NoError(t, err)
		assert.Contains(t, got, "scripts/terraform/extra")
	})

	t.Run("run を Bash として読めなければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{".github/workflows/g.yaml": "jobs:\n  j:\n    steps:\n      - run: \"make 'x\"\n"})
		_, err := launchedTools(mustWalk(t, repo), mustDB(t))
		require.ErrorIs(t, err, errUnreadable)
	})
}
