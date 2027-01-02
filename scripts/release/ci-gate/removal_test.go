package main

import (
	"bytes"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/branchdecl"
	"scripts/lib/checksdecl"
	"scripts/lib/checktriggers"
	"scripts/lib/removaltouch"
	"scripts/lib/xerrors"
)

const selectDecl = `{"checks": [
	{"name": "always", "workflow": "always.yaml", "paths": [], "scope": "change", "required": true},
	{"name": "removed", "workflow": "removed.yaml", "paths": [], "scope": "tree", "required": true, "select": "removal"}
]}`

const bothDecl = `{"checks": [
	{"name": "removed", "workflow": "removed.yaml", "paths": [], "scope": "tree", "required": true, "select": "removal"},
	{"name": "rest", "workflow": "rest.yaml", "paths": [], "scope": "tree", "required": true, "select": "removal-tool"}
]}`

const toolScope = `{"namespaces": ["sample"], "terms": ["x-term"], "paths": ["decl.json", "tool/**"], "tool_paths": ["tool/**"]}`

const scopeDecl = `{"namespaces": ["sample"], "terms": ["securityhub-standards"], "paths": ["tool/**"]}`

// selectRepo は、select の検査と範囲の宣言を置いた base の commit を持つ実物のリポジトリを作り、head の commit で
// changes を変える。dir、base と head の SHA を返す。
func selectRepo(t *testing.T, base, changes map[string]string) (string, string, string) {
	t.Helper()
	files := map[string]string{checksdecl.File: selectDecl, branchdecl.File: branchesFixture, removaltouch.File: scopeDecl}
	for k, v := range base {
		files[k] = v
	}
	dir, baseSHA := commitRepo(t, files)
	for rel, body := range changes {
		if body == "" {
			require.NoError(t, os.Remove(filepath.Join(dir, rel)))
			continue
		}
		writeFile(t, dir, rel, body)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "head")
	return dir, baseSHA, gitIn(t, dir, "rev-parse", "HEAD")
}

func runChanges(t *testing.T, dir, base, head string) (string, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out")
	var w bytes.Buffer
	err := run([]string{"changes", "--decl-rev", base, "--base", base, "--head", head, "--base-ref", "release/v0.2.0", "--output", out}, hostGit(dir), envOf(nil), &w)
	if err != nil {
		return "", w.String(), err
	}
	got, rerr := os.ReadFile(out) //nolint:gosec // t.TempDir の下
	require.NoError(t, rerr)
	return string(got), w.String(), nil
}

func Test_run_changes_removal(t *testing.T) {
	t.Parallel()
	doc := "a\nb\nc\nd\ne\nf\ng # sample:line\nh\n"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		for name, c := range map[string]struct {
			base, changes map[string]string
			want, note    string
		}{
			"印から3行前の行を変えれば select の検査を走らせる": {
				map[string]string{"doc.md": doc}, map[string]string{"doc.md": strings.Replace(doc, "d\n", "D\n", 1)},
				`run=["always","removed"]`, "取り除きに関わる: はい（1 ファイル。最初: 区間か印の前後: doc.md:4",
			},
			"印から4行前の行を変えても select の検査を走らせない": {
				map[string]string{"doc.md": doc}, map[string]string{"doc.md": strings.Replace(doc, "c\n", "C\n", 1)},
				`run=["always"]`, "取り除きに関わる: いいえ",
			},
			"印の行を消せば select の検査を走らせる": {
				map[string]string{"doc.md": doc}, map[string]string{"doc.md": strings.Replace(doc, "g # sample:line\n", "", 1)},
				`run=["always","removed"]`, "印の行の増減: doc.md:7",
			},
			"範囲の宣言のパスを変えれば select の検査を走らせる": {
				map[string]string{"tool/a.go": "x\n"}, map[string]string{"tool/a.go": "y\n"},
				`run=["always","removed"]`, "取り除きの道具・宣言・消すパス: tool/a.go",
			},
			"足したファイルの行が名前を含めば select の検査を走らせる": {
				nil, map[string]string{"new.tf": "x\n# aws_securityhub_standards\n"},
				`run=["always","removed"]`, "取り除く対象の名前: new.tf:2",
			},
			"印を持つファイルを消せば select の検査を走らせる": {
				map[string]string{"doc.md": doc}, map[string]string{"doc.md": ""},
				`run=["always","removed"]`, "doc.md",
			},
			"取り除きの機構を変えれば、どちらの印の検査も走らせる": {
				map[string]string{"tool/a.go": "x\n", checksdecl.File: bothDecl, removaltouch.File: toolScope}, map[string]string{"tool/a.go": "y\n"},
				`run=["removed","rest"]`, "取り除きの機構を変える",
			},
			"取り除きに関わるだけなら、removal の検査だけを走らせる": {
				map[string]string{"decl.json": "x\n", checksdecl.File: bothDecl, removaltouch.File: toolScope}, map[string]string{"decl.json": "y\n"},
				`run=["removed"]`, "取り除きに関わる: はい",
			},
			"空白を含むパスのファイルも読む": {
				map[string]string{"a b.md": doc}, map[string]string{"a b.md": strings.Replace(doc, "f\n", "F\n", 1)},
				`run=["always","removed"]`, "a b.md:6",
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir, base, head := selectRepo(t, c.base, c.changes)
				got, out, err := runChanges(t, dir, base, head)
				require.NoError(t, err)
				assert.Equal(t, c.want+"\n", got)
				assert.Contains(t, out, c.note)
			})
		}

		t.Run("base の宣言が select の検査を持たなければ、範囲の宣言を head から読む", func(t *testing.T) {
			t.Parallel()
			dir, base := commitRepo(t, map[string]string{checksdecl.File: repoDecl, branchdecl.File: branchesFixture, "tool/a.go": "x\n"})
			writeFile(t, dir, checksdecl.File, selectDecl)
			writeFile(t, dir, removaltouch.File, scopeDecl)
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "head")
			head := gitIn(t, dir, "rev-parse", "HEAD")
			got, _, err := runChanges(t, dir, base, head)
			require.NoError(t, err)
			assert.Equal(t, `run=["always","removed"]`+"\n", got)
		})

		// 基点の版を base の先頭から読むと、分岐の後に base で消した印の前後の変更を見落とす。
		t.Run("base が分岐の後に進んでも、基点の版は merge-base で照らす", func(t *testing.T) {
			t.Parallel()
			dir, base := commitRepo(t, map[string]string{checksdecl.File: selectDecl, branchdecl.File: branchesFixture, removaltouch.File: scopeDecl, "doc.md": doc})
			gitIn(t, dir, "checkout", "-q", "-b", "topic")
			writeFile(t, dir, "doc.md", strings.Replace(doc, "e\n", "", 1))
			gitIn(t, dir, "commit", "-qam", "topic")
			head := gitIn(t, dir, "rev-parse", "HEAD")
			gitIn(t, dir, "checkout", "-q", base)
			writeFile(t, dir, "doc.md", strings.Replace(doc, "g # sample:line\n", "g\n", 1))
			gitIn(t, dir, "commit", "-qam", "base moved")
			got, out, err := runChanges(t, dir, gitIn(t, dir, "rev-parse", "HEAD"), head)
			require.NoError(t, err)
			assert.Equal(t, `run=["always","removed"]`+"\n", got)
			assert.Contains(t, out, "基点の版 の sample の印から 3 行以内")
		})

		t.Run("select の検査が無ければ範囲の宣言を読まない", func(t *testing.T) {
			t.Parallel()
			dir, base := commitRepo(t, map[string]string{checksdecl.File: repoDecl, branchdecl.File: branchesFixture})
			writeFile(t, dir, "a.md", "x\n")
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "head")
			_, out, err := runChanges(t, dir, base, gitIn(t, dir, "rev-parse", "HEAD"))
			require.NoError(t, err)
			assert.NotContains(t, out, "取り除きに関わる")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("poll は取り除きに関わる変更で select の検査をまとめる workflow の run が skipped なら不合格にする", func(t *testing.T) {
			t.Parallel()
			dir, base, head := selectRepo(t, map[string]string{"doc.md": doc}, map[string]string{"doc.md": strings.Replace(doc, "d\n", "D\n", 1)})
			always := done(1, ".github/workflows/always.yaml", "success")
			removal := done(2, ".github/workflows/"+checktriggers.RemovalWorkflow, "skipped")
			always.HeadSHA, removal.HeadSHA = head, head
			list, _ := listSeq(t, runsQuery{headSHA: head, event: "pull_request"}, runs(always, removal))
			api, _ := fakeAPI(list)
			var w bytes.Buffer
			err := runWith([]string{"poll", "--decl-rev", base, "--base", base, "--head", head, "--base-ref", prTarget}, hostGit(dir), prEnv(t, head), &w, api, newFakeClock().clock())
			require.ErrorIs(t, err, errFailed)
			assert.Contains(t, w.String(), "| removed | はい | はい | skipped（試行 1） | ❌ |")
			assert.Contains(t, w.String(), "取り除きに関わる: はい")
		})

		t.Run("範囲の宣言がどちらにも無ければ errNoScope", func(t *testing.T) {
			t.Parallel()
			dir, base := commitRepo(t, map[string]string{checksdecl.File: selectDecl, branchdecl.File: branchesFixture})
			writeFile(t, dir, "a.md", "x\n")
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "head")
			_, _, err := runChanges(t, dir, base, gitIn(t, dir, "rev-parse", "HEAD"))
			require.ErrorIs(t, err, errNoScope)
		})

		// base の読み取りに失敗して head へ落とすと、Pull Request が範囲の宣言を狭めて select の検査を省ける。
		t.Run("base の宣言が select の検査を持つのに範囲の宣言が base に無ければ、head に在っても errNoScope", func(t *testing.T) {
			t.Parallel()
			dir, base := commitRepo(t, map[string]string{checksdecl.File: selectDecl, branchdecl.File: branchesFixture})
			writeFile(t, dir, removaltouch.File, scopeDecl)
			gitIn(t, dir, "add", "-A")
			gitIn(t, dir, "commit", "-q", "-m", "head")
			_, _, err := runChanges(t, dir, base, gitIn(t, dir, "rev-parse", "HEAD"))
			require.ErrorIs(t, err, errNoScope)
		})

		t.Run("範囲の宣言を解釈できなければ ErrScope", func(t *testing.T) {
			t.Parallel()
			dir, base, head := selectRepo(t, map[string]string{removaltouch.File: `{"namespaces": []}`}, map[string]string{"a.md": "x\n"})
			_, _, err := runChanges(t, dir, base, head)
			require.ErrorIs(t, err, removaltouch.ErrScope)
		})
	})
}

func Test_removalTouched(t *testing.T) {
	t.Parallel()
	errBoom := xerrors.New("boom")
	scope := func(_, _ string) ([]byte, error) { return []byte(scopeDecl), nil }

	t.Run("merge-base を取れなければ誤りにする", func(t *testing.T) {
		t.Parallel()
		g := gitReader{show: scope, mergeBase: func(_, _ string) (string, error) { return "", errBoom }}
		_, _, err := removalTouched(g, true, "base", "base", "head", nil)
		require.ErrorIs(t, err, errBoom)
	})

	t.Run("差分を取れなければ誤りにする", func(t *testing.T) {
		t.Parallel()
		g := gitReader{show: scope, mergeBase: func(_, _ string) (string, error) { return "mb", nil }, patch: func(string) ([]byte, error) { return nil, errBoom }}
		_, _, err := removalTouched(g, true, "base", "base", "head", nil)
		require.ErrorIs(t, err, errBoom)
	})

	t.Run("差分のファイルが変更したファイルと食い違えば errPatch", func(t *testing.T) {
		t.Parallel()
		g := gitReader{show: scope, mergeBase: func(_, _ string) (string, error) { return "mb", nil }, patch: func(string) ([]byte, error) { return []byte("diff --git a/x b/x\n"), nil }}
		_, _, err := removalTouched(g, true, "base", "base", "head", []string{"x", "y"})
		require.ErrorIs(t, err, errPatch)
	})

	t.Run("先の版の中身だけ読めなくても誤りにする", func(t *testing.T) {
		t.Parallel()
		show := func(rev, path string) ([]byte, error) {
			if path == removaltouch.File {
				return []byte(scopeDecl), nil
			}
			if rev == "mb" {
				return []byte("a\n"), nil
			}
			return nil, errBoom
		}
		g := gitReader{show: show, mergeBase: func(_, _ string) (string, error) { return "mb", nil }, patch: func(string) ([]byte, error) { return []byte("diff --git a/x b/x\n@@ -1 +1 @@\n-a\n+b\n"), nil }}
		_, _, err := removalTouched(g, true, "base", "base", "head", []string{"x"})
		require.ErrorIs(t, err, errBoom)
	})

	t.Run("実物の git が merge-base を返せなければ errGit", func(t *testing.T) {
		t.Parallel()
		dir, base := commitRepo(t, map[string]string{removaltouch.File: scopeDecl})
		_, _, err := removalTouched(hostGit(dir), true, base, "0000000000000000000000000000000000000001", base, nil)
		require.ErrorIs(t, err, errGit)
	})

	t.Run("中身を読めなければ誤りにする", func(t *testing.T) {
		t.Parallel()
		show := func(_, path string) ([]byte, error) {
			if path == removaltouch.File {
				return []byte(scopeDecl), nil
			}
			return nil, errBoom
		}
		g := gitReader{show: show, mergeBase: func(_, _ string) (string, error) { return "mb", nil }, patch: func(string) ([]byte, error) { return []byte("diff --git a/x b/x\n@@ -1 +1 @@\n-a\n+b\n"), nil }}
		_, _, err := removalTouched(g, true, "base", "base", "head", []string{"x"})
		require.ErrorIs(t, err, errBoom)
	})
}

func Test_parsePatch(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		raw := "diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n@@ -3,2 +3 @@\n-a\n-b\n+c\n@@ -9,0 +9,2 @@ f\n+d\n+e\n" +
			"diff --git a/n b/n\nnew file mode 100644\n@@ -0,0 +1 @@\n+z\n" +
			"diff --git a/d b/d\ndeleted file mode 100644\n@@ -1 +0,0 @@\n-z\n" +
			"diff --git a/p.png b/p.png\nBinary files a/p.png and b/p.png differ\n" +
			"diff --git a/m b/m\nold mode 100644\nnew mode 100755\n" +
			"diff --git a/e b/e\nnew file mode 100644\nindex 0000000..e69de29\n" +
			"diff --git a/f b/f\ndeleted file mode 100644\nindex e69de29..0000000\n"
		got, err := parsePatch(raw)
		require.NoError(t, err)
		assert.Equal(t, []section{
			{path: "x", body: true, index: true, hunks: 2, baseLines: []removaltouch.Range{{Start: 3, Count: 2}}, headLines: []removaltouch.Range{{Start: 3, Count: 1}, {Start: 9, Count: 2}}},
			{path: "n", added: true, hunks: 1, headLines: []removaltouch.Range{{Start: 1, Count: 1}}},
			{path: "d", deleted: true, hunks: 1, baseLines: []removaltouch.Range{{Start: 1, Count: 1}}},
			{path: "p.png", binary: true},
			{path: "m"},
			{path: "e", added: true, index: true, emptyIndex: true},
			{path: "f", deleted: true, index: true, emptyIndex: true},
		}, got)
	})

	t.Run("差分が空なら0件", func(t *testing.T) {
		t.Parallel()
		got, err := parsePatch("")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, raw := range map[string]string{
			"引用符で囲まれたパス":           "diff --git \"a/x\\ty\" \"b/x\\ty\"\n",
			"a と b のパスが違う":         "diff --git a/x b/y\n",
			"読めない hunk の見出し":       "diff --git a/x b/x\n@@ bogus @@\n",
			"見出しの前の行":              "garbage\n",
			"短すぎる見出し":              "diff --git a\n",
			"中身の差分に hunk が無い":      "diff --git a/x b/x\nindex 1..2 100644\n--- a/x\n+++ b/x\n",
			"本文の行が見出しより少ない":        "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1 @@\n-a\n+b\ndiff --git a/y b/y\n",
			"本文の行が見出しより多い":         "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n+c\n",
			"両側が0行の hunk":          "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -0,0 +0,0 @@\n",
			"index の名前が空で本文が無い":    "diff --git a/x b/x\nindex ..\n",
			"中身の index があるのに本文が無い": "diff --git a/x b/x\nindex 1111111..2222222 100644\n",
			"本文が途中で終わる":            "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1,2 @@\n-a\n+b",
		} {
			t.Run(name+"なら errPatch", func(t *testing.T) {
				t.Parallel()
				_, err := parsePatch(raw)
				require.ErrorIs(t, err, errPatch)
			})
		}
	})
}

func Test_removalNote(t *testing.T) {
	t.Parallel()

	t.Run("理由が無ければいいえ", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "取り除きに関わる: いいえ", removalNote(nil, false))
	})

	t.Run("理由があれば件数と最初の理由", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "取り除きに関わる: はい（2 ファイル。最初: 取り除きの道具・宣言・消すパス: a（a））",
			removalNote([]removaltouch.Reason{{Rule: removaltouch.RulePath, File: "a", Detail: "a"}, {Rule: removaltouch.RuleTerm, File: "b"}}, false))
	})
}

func Test_hasSelect(t *testing.T) {
	t.Parallel()

	t.Run("select の検査が無ければ偽", func(t *testing.T) {
		t.Parallel()
		assert.False(t, hasSelect(checksdecl.Decl{Checks: []checksdecl.Check{{Name: "a"}}}))
	})

	for _, sel := range []string{checksdecl.SelectRemoval, checksdecl.SelectRemovalTool} {
		t.Run("select が "+sel+" の検査が1つでもあれば真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, hasSelect(checksdecl.Decl{Checks: []checksdecl.Check{{Name: "a"}, {Name: "b", Select: sel}}}))
		})
	}
}

func Test_headerPath(t *testing.T) {
	t.Parallel()

	t.Run("a/ と b/ の同じパスを切り出す", func(t *testing.T) {
		t.Parallel()
		got, err := headerPath("a/x y b/x y")
		require.NoError(t, err)
		assert.Equal(t, "x y", got)
	})

	for name, rest := range map[string]string{
		"引用符で始まる": `"a/x" "b/x"`,
		"長さが合わない": "a/x b/xy",
		"接頭辞が無い":  "c/x d/x",
	} {
		t.Run(name+"なら errPatch", func(t *testing.T) {
			t.Parallel()
			_, err := headerPath(rest)
			require.ErrorIs(t, err, errPatch)
		})
	}
}

func Test_parseHunk(t *testing.T) {
	t.Parallel()

	t.Run("数を省いた範囲は1行と読む", func(t *testing.T) {
		t.Parallel()
		b, h, err := parseHunk("@@ -3 +4,0 @@ f")
		require.NoError(t, err)
		assert.Equal(t, removaltouch.Range{Start: 3, Count: 1}, b)
		assert.Equal(t, removaltouch.Range{Start: 4, Count: 0}, h)
	})

	t.Run("読めない見出しは errPatch", func(t *testing.T) {
		t.Parallel()
		_, _, err := parseHunk("@@ x @@")
		require.ErrorIs(t, err, errPatch)
	})
}

func Test_sameFiles(t *testing.T) {
	t.Parallel()

	t.Run("並びが違っても同じ集合なら通す", func(t *testing.T) {
		t.Parallel()
		require.NoError(t, sameFiles([]string{"b", "a"}, []section{{path: "a"}, {path: "b"}}))
	})

	// 件数だけを比べると、一覧の x の変更を見ないまま y の差分で判定する。
	t.Run("件数が同じでもパスが違えば errPatch", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, sameFiles([]string{"x"}, []section{{path: "y"}}), errPatch)
	})
}

func Test_readScope(t *testing.T) {
	t.Parallel()

	t.Run("名指した rev の宣言を読む", func(t *testing.T) {
		t.Parallel()
		g := gitReader{show: func(rev, _ string) ([]byte, error) {
			if rev == "base" {
				return []byte(scopeDecl), nil
			}
			return nil, errGit
		}}
		s, err := readScope(g, "base")
		require.NoError(t, err)
		assert.Equal(t, []string{"sample"}, s.Namespaces)
	})

	t.Run("読めなければ errNoScope", func(t *testing.T) {
		t.Parallel()
		_, err := readScope(gitReader{show: func(_, _ string) ([]byte, error) { return nil, errGit }}, "base")
		require.ErrorIs(t, err, errNoScope)
	})
}

func Test_fileChange(t *testing.T) {
	t.Parallel()
	scope := removaltouch.Scope{Paths: []string{"tool/**"}}
	reads := func(seen *[]string) gitReader {
		return gitReader{show: func(rev, path string) ([]byte, error) {
			*seen = append(*seen, rev+":"+path)
			return []byte("a\nb\n"), nil
		}}
	}

	t.Run("範囲の宣言のパスに当たるファイルは中身を読まない", func(t *testing.T) {
		t.Parallel()
		var seen []string
		_, err := fileChange(reads(&seen), scope, "mb", "head", section{path: "tool/a", headLines: []removaltouch.Range{{Start: 1, Count: 1}}})
		require.NoError(t, err)
		assert.Empty(t, seen)
	})

	t.Run("基点の版は merge-base から、先の版は head から読む", func(t *testing.T) {
		t.Parallel()
		var seen []string
		fc, err := fileChange(reads(&seen), scope, "mb", "head", section{path: "x", baseLines: []removaltouch.Range{{Start: 1, Count: 1}}, headLines: []removaltouch.Range{{Start: 2, Count: 1}}})
		require.NoError(t, err)
		assert.Equal(t, []string{"mb:x", "head:x"}, seen)
		assert.Equal(t, "a\nb\n", fc.Head)
	})

	t.Run("モードだけの変更は先の版を読み、判定へ渡す", func(t *testing.T) {
		t.Parallel()
		var seen []string
		fc, err := fileChange(reads(&seen), scope, "mb", "head", section{path: "x"})
		require.NoError(t, err)
		assert.Equal(t, []string{"head:x"}, seen)
		assert.Equal(t, "a\nb\n", fc.Head)
	})

	t.Run("hunk の範囲が中身の行の数を超えれば errPatch", func(t *testing.T) {
		t.Parallel()
		var seen []string
		_, err := fileChange(reads(&seen), scope, "mb", "head", section{path: "x", headLines: []removaltouch.Range{{Start: 2, Count: 2}}})
		require.ErrorIs(t, err, errPatch)
	})
}

func Test_hasHunk(t *testing.T) {
	t.Parallel()

	t.Run("hunk を読んだファイルは真", func(t *testing.T) {
		t.Parallel()
		assert.True(t, hasHunk(section{hunks: 1}))
	})

	t.Run("hunk を読んでいないファイルは偽", func(t *testing.T) {
		t.Parallel()
		assert.False(t, hasHunk(section{}))
	})
}

func Test_emptyIndex(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		v    string
		want bool
	}{
		"空のファイルを足す":        {"0000000..e69de29", true},
		"空のファイルを消す":        {"e69de29..0000000 100644", true},
		"中身のあるファイルを変える":    {"1111111..2222222 100644", false},
		"中身のあるファイルを足す":     {"0000000..2222222", false},
		"区切りが無い":           {"1111111", false},
		"名前が空":             {"..", false},
		"省かない名前の空のファイルを足す": {"0000000000000000000000000000000000000000..e69de29bb2d1d6434b8b29ae775ad8c2e48c5391", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, emptyIndex(c.v))
		})
	}
}

func Test_readSide(t *testing.T) {
	t.Parallel()
	g := gitReader{show: func(_, _ string) ([]byte, error) { return []byte("a\nb"), nil }}

	t.Run("範囲が行の数に収まれば中身を返す（末尾の改行が無くても最後の行を数える）", func(t *testing.T) {
		t.Parallel()
		got, err := readSide(g, "head", "x", []removaltouch.Range{{Start: 2, Count: 1}})
		require.NoError(t, err)
		assert.Equal(t, "a\nb", got)
	})

	for name, r := range map[string]removaltouch.Range{
		"範囲の終わりが行の数を超える": {Start: 2, Count: 2},
		"開始が0":         {Start: 0, Count: 1},
		"開始が int の最大値": {Start: math.MaxInt, Count: 2},
	} {
		t.Run(name+"なら errPatch", func(t *testing.T) {
			t.Parallel()
			_, err := readSide(g, "head", "x", []removaltouch.Range{r})
			require.ErrorIs(t, err, errPatch)
		})
	}

	t.Run("読めなければ誤りを返す", func(t *testing.T) {
		t.Parallel()
		_, err := readSide(gitReader{show: func(_, _ string) ([]byte, error) { return nil, errGit }}, "head", "x", nil)
		require.ErrorIs(t, err, errGit)
	})
}

func Test_patchParser_open(t *testing.T) {
	t.Parallel()

	t.Run("読んでいない本文の行があれば開いている", func(t *testing.T) {
		t.Parallel()
		assert.True(t, (&patchParser{plus: 1}).open())
	})

	t.Run("本文を読み終えていれば閉じている", func(t *testing.T) {
		t.Parallel()
		assert.False(t, (&patchParser{}).open())
	})
}

func Test_patchParser_cur(t *testing.T) {
	t.Parallel()

	t.Run("最後に読んだファイルを指す", func(t *testing.T) {
		t.Parallel()
		p := &patchParser{out: []section{{path: "a"}, {path: "b"}}}
		p.cur().added = true
		assert.True(t, p.out[1].added)
		assert.False(t, p.out[0].added)
	})
}

func Test_patchParser_bodyLine(t *testing.T) {
	t.Parallel()

	t.Run("消した行と足した行を数える", func(t *testing.T) {
		t.Parallel()
		p := &patchParser{out: []section{{path: "a"}}, minus: 1, plus: 1}
		require.NoError(t, p.bodyLine("-x"))
		require.NoError(t, p.bodyLine(`\ No newline at end of file`))
		require.NoError(t, p.bodyLine("+y"))
		assert.False(t, p.open())
	})

	t.Run("見出しより多い消した行は errPatch", func(t *testing.T) {
		t.Parallel()
		p := &patchParser{out: []section{{path: "a"}}, plus: 1}
		require.ErrorIs(t, p.bodyLine("-x"), errPatch)
	})
}

func Test_patchParser_headLine(t *testing.T) {
	t.Parallel()

	t.Run("ファイルの見出しで新しいファイルを始め、属性を写す", func(t *testing.T) {
		t.Parallel()
		p := &patchParser{}
		require.NoError(t, p.headLine("diff --git a/x b/x"))
		require.NoError(t, p.headLine("new file mode 100644"))
		assert.Equal(t, []section{{path: "x", added: true}}, p.out)
	})

	t.Run("hunk を読んだ後の本文の行は errPatch", func(t *testing.T) {
		t.Parallel()
		p := &patchParser{out: []section{{path: "x", hunks: 1}}}
		require.ErrorIs(t, p.headLine("+z"), errPatch)
	})

	t.Run("見出しの前の行は errPatch", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, (&patchParser{}).headLine("x"), errPatch)
	})
}

func Test_patchParser_hunkLine(t *testing.T) {
	t.Parallel()

	t.Run("範囲を記録し、本文の行数を数え始める", func(t *testing.T) {
		t.Parallel()
		p := &patchParser{out: []section{{path: "x"}}}
		require.NoError(t, p.hunkLine("@@ -2,0 +3,2 @@"))
		assert.Equal(t, section{path: "x", hunks: 1, headLines: []removaltouch.Range{{Start: 3, Count: 2}}}, p.out[0])
		assert.Equal(t, 0, p.minus)
		assert.Equal(t, 2, p.plus)
	})

	t.Run("両側が0行なら errPatch", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, (&patchParser{out: []section{{path: "x"}}}).hunkLine("@@ -1,0 +1,0 @@"), errPatch)
	})
}

func Test_patchParser_finish(t *testing.T) {
	t.Parallel()

	t.Run("読み終えたファイルを返す", func(t *testing.T) {
		t.Parallel()
		got, err := (&patchParser{out: []section{{path: "m"}}}).finish()
		require.NoError(t, err)
		assert.Equal(t, []section{{path: "m"}}, got)
	})

	t.Run("本文が途中なら errPatch", func(t *testing.T) {
		t.Parallel()
		_, err := (&patchParser{out: []section{{path: "x"}}, minus: 1}).finish()
		require.ErrorIs(t, err, errPatch)
	})

	t.Run("中身の差分に hunk が無ければ errPatch", func(t *testing.T) {
		t.Parallel()
		_, err := (&patchParser{out: []section{{path: "x", body: true}}}).finish()
		require.ErrorIs(t, err, errPatch)
	})
}

func Test_section_attribute(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		line string
		want section
	}{
		"足したファイル":    {"new file mode 100644", section{added: true}},
		"消したファイル":    {"deleted file mode 100644", section{deleted: true}},
		"中身の差分":      {"--- a/x", section{body: true}},
		"空でない index": {"index 1111111..2222222 100644", section{index: true}},
		"バイナリ":       {"Binary files a/x and b/x differ", section{binary: true}},
		"ほかの行は読み飛ばす": {"old mode 100644", section{}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var s section
			s.attribute(c.line)
			assert.Equal(t, c.want, s)
		})
	}
}

func Test_selectChecks_baseSelect(t *testing.T) {
	t.Parallel()
	b, err := branchdecl.Read(filepath.Join(writeBranches(t), "branches.json"))
	require.NoError(t, err)
	base := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "removed", Select: checksdecl.SelectRemoval}}}
	tree := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "removed", Paths: []string{"never/**"}}}}
	for name, touched := range map[string]bool{"関われば選ぶ": true, "関わらなければ選ばない": false} {
		t.Run("base が取り除きで選ぶ検査を木が paths で選ぶ形に変えても、変更が取り除きに"+name, func(t *testing.T) {
			t.Parallel()
			got, err := selectChecks(tree, checksdecl.Change{Files: []string{"tool/a.go"}, RemovalTouched: touched}, prTarget, selector{base, b}, selector{tree, b})
			require.NoError(t, err)
			if touched {
				assert.Equal(t, []string{"removed"}, got)
				return
			}
			assert.Empty(t, got)
		})
	}
}

func writeBranches(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, dir, "branches.json", branchesFixture)
	return dir
}

func Test_startsVerify(t *testing.T) {
	t.Parallel()
	reasons := []removaltouch.Reason{{File: "a.md"}}
	one := func(name, path string) checksdecl.Decl {
		return checksdecl.Decl{Checks: []checksdecl.Check{{Name: name, Paths: []string{path}}}}
	}
	both := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "go-lint", Paths: []string{"x"}}, {Name: "go-test", Paths: []string{"x"}}}}

	t.Run("理由が無ければ起動しない", func(t *testing.T) {
		t.Parallel()
		assert.False(t, startsVerify(nil, both))
	})
	t.Run("どちらかの宣言で起動すれば起動する", func(t *testing.T) {
		t.Parallel()
		assert.False(t, startsVerify(reasons, both, both))
		assert.True(t, startsVerify(reasons, both, one("go-lint", "*.md")))
		assert.True(t, startsVerify(reasons, one("go-lint", "*.md"), both))
	})
	t.Run("どの宣言にも無い検査は、起動するとみなす", func(t *testing.T) {
		t.Parallel()
		assert.True(t, startsVerify(reasons, one("go-lint", "x")))
	})
}

func Test_prChange(t *testing.T) {
	t.Parallel()

	t.Run("select の検査が無ければ判定せず、添える行も無い", func(t *testing.T) {
		t.Parallel()
		ch, notes, err := prChange(gitReader{}, checksdecl.Decl{Checks: []checksdecl.Check{{Name: "a"}}}, checksdecl.Decl{}, options{}, []string{"x"})
		require.NoError(t, err)
		assert.Equal(t, checksdecl.Change{Files: []string{"x"}}, ch)
		assert.Empty(t, notes)
	})

	t.Run("select の検査が base にだけ在っても判定する", func(t *testing.T) {
		t.Parallel()
		dir, base, head := selectRepo(t, map[string]string{"tool/a.go": "x\n"}, map[string]string{"tool/a.go": "y\n"})
		d := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "removed", Select: checksdecl.SelectRemoval}}}
		ch, _, err := prChange(hostGit(dir), checksdecl.Decl{}, d, options{declRev: base, base: base, head: head}, []string{"tool/a.go"})
		require.NoError(t, err)
		assert.True(t, ch.RemovalTouched)
	})

	t.Run("select の検査があれば判定し、関わるかと理由の行を返す", func(t *testing.T) {
		t.Parallel()
		dir, base, head := selectRepo(t, map[string]string{"tool/a.go": "x\n"}, map[string]string{"tool/a.go": "y\n"})
		d := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "removed", Select: checksdecl.SelectRemoval}}}
		ch, notes, err := prChange(hostGit(dir), d, d, options{declRev: base, base: base, head: head}, []string{"tool/a.go"})
		require.NoError(t, err)
		assert.True(t, ch.RemovalTouched)
		require.Len(t, notes, 1)
		assert.Contains(t, notes[0], "取り除きに関わる: はい")
	})

	for name, c := range map[string]struct {
		file string
		want bool
	}{
		"機構のファイルを変えれば、取り除きの機構を変える":       {"tool/a.go", true},
		"取り除きに関わるだけのファイルなら、取り除きの機構を変えない": {"decl.json", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "removed", Select: checksdecl.SelectRemoval}, {Name: "rest", Select: checksdecl.SelectRemovalTool}}}
			dir, base, head := selectRepo(t, map[string]string{c.file: "x\n", removaltouch.File: toolScope}, map[string]string{c.file: "y\n"})
			ch, notes, err := prChange(hostGit(dir), d, d, options{declRev: base, base: base, head: head}, []string{c.file})
			require.NoError(t, err)
			assert.True(t, ch.RemovalTouched)
			assert.Equal(t, c.want, ch.RemovalToolTouched)
			assert.Equal(t, c.want, strings.Contains(notes[0], "取り除きの機構を変える"))
		})
	}

	for name, c := range map[string]struct {
		lint, test []string
		want       bool
	}{
		"関わるファイルが、走らせる検査のどれも起動しなければ、関わる変更とみなさない": {[]string{"**/*.go"}, []string{"scripts/**"}, false},
		"1つでも起動すれば、関わる変更とみなす":                    {[]string{"**/*.go"}, []string{"*.json"}, true},
		"paths が空の検査は常に起動する":                     {[]string{"**/*.go"}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "removed", Select: checksdecl.SelectRemoval}, {Name: "go-lint", Paths: c.lint}, {Name: "go-test", Paths: c.test}}}
			dir, base, head := selectRepo(t, map[string]string{"decl.json": "x\n", removaltouch.File: toolScope}, map[string]string{"decl.json": "y\n"})
			ch, notes, err := prChange(hostGit(dir), d, d, options{declRev: base, base: base, head: head}, []string{"decl.json"})
			require.NoError(t, err)
			assert.Equal(t, c.want, ch.RemovalTouched)
			assert.False(t, ch.RemovalToolTouched)
			assert.Equal(t, !c.want, strings.Contains(notes[0], "起動するファイルではない"))
		})
	}

	t.Run("機構を変える変更は、走らせる検査を起動しなくても関わる", func(t *testing.T) {
		t.Parallel()
		d := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "removed", Select: checksdecl.SelectRemoval}, {Name: "go-lint", Paths: []string{"x"}}, {Name: "go-test", Paths: []string{"x"}}}}
		dir, base, head := selectRepo(t, map[string]string{"tool/a.go": "x\n", removaltouch.File: toolScope}, map[string]string{"tool/a.go": "y\n"})
		ch, _, err := prChange(hostGit(dir), d, d, options{declRev: base, base: base, head: head}, []string{"tool/a.go"})
		require.NoError(t, err)
		assert.True(t, ch.RemovalTouched)
	})

	t.Run("判定に失敗すれば誤りを返す", func(t *testing.T) {
		t.Parallel()
		d := checksdecl.Decl{Checks: []checksdecl.Check{{Name: "removed", Select: checksdecl.SelectRemoval}}}
		g := gitReader{show: func(_, _ string) ([]byte, error) { return nil, errGit }}
		_, _, err := prChange(g, d, d, options{declRev: "base"}, nil)
		require.ErrorIs(t, err, errNoScope)
	})
}

// 選びの印を持つ検査は、昇格の前の手動の起動で走らせるので、線の検証は待たない（ADR-0603 決定37）。
func Test_runLinePoll_removal(t *testing.T) {
	t.Parallel()
	const (
		removed = `{"name": "removed", "workflow": "removed.yaml", "paths": [], "scope": "tree", "required": true, "select": "removal"}`
		rest    = `{"name": "rest", "workflow": "rest.yaml", "paths": [], "scope": "tree", "required": true, "select": "removal-tool"}`
		always  = `{"name": "always", "workflow": "always.yaml", "paths": [], "scope": "tree", "required": true}`
	)
	poll := func(t *testing.T, checks []string, rs ...wfRun) (string, error) {
		t.Helper()
		for i := range rs {
			rs[i].Event, rs[i].HeadSHA, rs[i].HeadBranch = "push", "head", "release/v0.2.0"
		}
		list, _ := listSeq(t, runsQuery{headSHA: "head", event: "push", branch: "release/v0.2.0"}, runs(rs...))
		api, _ := fakeAPI(list)
		var out bytes.Buffer
		err := runWith([]string{"line-poll", "--decl-rev", "head", "--event", "push", "--ref", "refs/heads/release/v0.2.0"},
			repoOf(`{"checks": [`+strings.Join(checks, ",")+`]}`, nil).reader(), ciEnv, &out, api, newFakeClock().clock())
		return out.String(), err
	}

	t.Run("束ねる workflow の run が無くても、ほかの検査が成功していれば合格し、待たない検査を成功と書かない", func(t *testing.T) {
		t.Parallel()
		out, err := poll(t, []string{removed, always, rest}, done(1, ".github/workflows/always.yaml", "success"))
		require.NoError(t, err)
		assert.Contains(t, out, "| always | はい | はい |")
		assert.NotContains(t, out, "| removed |")
		assert.NotContains(t, out, "| rest |")
	})
	t.Run("待つ検査が失敗なら落ちる", func(t *testing.T) {
		t.Parallel()
		_, err := poll(t, []string{removed, always}, done(1, ".github/workflows/always.yaml", "failure"))
		require.ErrorIs(t, err, errFailed)
	})
	t.Run("取り除きの検査を挟んだ2件目の検査が失敗しても落ちる", func(t *testing.T) {
		t.Parallel()
		second := strings.ReplaceAll(always, "always", "second")
		_, err := poll(t, []string{always, removed, second, rest}, done(1, ".github/workflows/always.yaml", "success"), done(2, ".github/workflows/second.yaml", "failure"))
		require.ErrorIs(t, err, errFailed)
		assert.ErrorContains(t, err, "second")
	})
	t.Run("待つ検査が1つも無ければ、合格にしない", func(t *testing.T) {
		t.Parallel()
		_, err := poll(t, []string{removed, rest})
		require.ErrorIs(t, err, checksdecl.ErrNoChecks)
	})
}

func Test_removalTool_grouped(t *testing.T) {
	t.Parallel()
	const decl = `{"checks": [
	{"name": "removed", "workflow": "removed.yaml", "paths": [], "scope": "tree", "required": true, "select": "removal"},
	{"name": "rest", "workflow": "rest.yaml", "paths": [], "scope": "tree", "required": true, "select": "removal-tool"}
]}`
	for name, c := range map[string]struct {
		file string
		want error
	}{
		"機構を変えたのに removal-tool の検査が飛ばされていれば落ちる":      {"tool/a.go", errNotGrouped},
		"取り除きに関わるだけの変更なら、removal-tool の検査は飛ばされていてよい": {"decl.json", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			world := func() *verdictWorld {
				w := newVerdictWorld()
				w.git = repoOf(decl, map[string]string{c.file: "x\n"})
				for _, rev := range []string{"base", "head"} {
					w.git.trees[rev][removaltouch.File] = toolScope
				}
				w.git.trees["m"] = maps.Clone(w.git.trees["head"])
				maps.Copy(w.git.trees["m"], callTree(checktriggers.RemovalWorkflow, "removed", "rest"))
				w.runs = []wfRun{verdictRun(1, strings.TrimSuffix(checktriggers.RemovalWorkflow, ".yaml"), "success")}
				w.jobs = map[runKey][]runJob{{1, 1}: {okJob("call-removed / removed"), {Name: "call-rest", Conclusion: "skipped"}}}
				return w
			}
			out, err := world().run()
			require.ErrorIs(t, err, c.want, out)

			w := world()
			api := w.api()
			base, _ := fakeAPI(nil)
			api.created = base.created
			var b bytes.Buffer
			err = runWith([]string{"poll", "--merge", "m", "--head", "head", "--base-ref", prTarget}, w.reader(), prEnv(t, "head"), &b, api, newFakeClock().clock())
			require.ErrorIs(t, err, c.want, b.String())
		})
	}
}

func Test_selectChecks_promotionRemoval(t *testing.T) {
	t.Parallel()
	b, err := branchdecl.Read(filepath.Join(writeBranches(t), "branches.json"))
	require.NoError(t, err)
	ch := checksdecl.Change{RemovalTouched: true, RemovalToolTouched: true}
	current := checksdecl.Decl{Checks: []checksdecl.Check{
		{Name: "sample-remove-check"},
		{Name: "removed", Select: checksdecl.SelectPromotionRemoval},
	}}
	legacy := checksdecl.Decl{Checks: []checksdecl.Check{
		{Name: "sample-remove-check"},
		{Name: "removed", Select: checksdecl.SelectRemoval},
	}}
	got, notes, err := prChange(gitReader{}, current, current, options{}, []string{"tool/a.go"})
	require.NoError(t, err)
	assert.Equal(t, checksdecl.Change{Files: []string{"tool/a.go"}}, got)
	assert.Empty(t, notes)

	selected, err := selectChecks(current, ch, prTarget, selector{current, b}, selector{current, b})
	require.NoError(t, err)
	assert.Equal(t, []string{"sample-remove-check"}, selected)

	selected, err = selectChecks(current, ch, prTarget, selector{legacy, b}, selector{current, b})
	require.NoError(t, err)
	assert.Equal(t, []string{"sample-remove-check", "removed"}, selected)
}
