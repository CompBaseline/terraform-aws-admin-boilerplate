package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
	"scripts/lib/removedtree"
)

// editorconfig-checker-disable -- raw string の fixture は埋め込んだ YAML の字下げを持つ。撤回: fixture を外部ファイルへ移したとき

const removedCalledSrc = `on:
  workflow_call:
    inputs:
      remove_samples:
        type: boolean
        default: false
jobs:
  a:
    runs-on: x
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@x
      - if: inputs.remove_samples
        uses: ./.github/actions/apply-sample-removal
        with:
          artifact: sample-removal-removed-tree-rest
      - run: make a
`

const removedCallerSrc = `on:
  workflow_call:
jobs:
  prepare-removal:
    runs-on: x
    steps:
      - run: make setup-remove-samples
      - uses: actions/upload-artifact@x
        with:
          name: sample-removal-removed-tree-rest
  # check-callers:begin jobs
  call-a:
    needs: [prepare-removal]
    uses: ./.github/workflows/a.yaml
    with:
      remove_samples: true
    permissions:
      contents: read
  # check-callers:end
`

// editorconfig-checker-enable

func removedDecl(extra ...checksdecl.Check) checksdecl.Decl {
	names := make([]string, 0, len(removedtree.Excluded))
	for n := range removedtree.Excluded {
		names = append(names, n)
	}
	names = append(names, removedtree.Verify.Names()...)
	slices.Sort(names)
	var cs []checksdecl.Check
	for _, n := range names {
		cs = append(cs, declCheck(n, n+".yaml", checksdecl.ScopeTree, true))
	}
	cs = append(cs, declCheck("a", "a.yaml", checksdecl.ScopeTree, true))
	return checksdecl.Decl{Checks: append(cs, extra...)}
}

// removedInput は、files に、もう一方の組（[removedtree.Verify]）の合格する workflow を足した入力を返す。
func removedInput(t *testing.T, decl checksdecl.Decl, files map[string]string) (gateInput, map[string]wfDoc) {
	t.Helper()
	const callA = "  call-a:\n    needs: [prepare-removal]\n    uses: ./.github/workflows/a.yaml\n    with:\n      remove_samples: true\n    permissions:\n      contents: read\n"
	require.Contains(t, removedCallerSrc, callA)
	var calls []string
	byName := map[string]wfDoc{}
	for _, n := range removedtree.Verify.Names() {
		calls = append(calls, strings.ReplaceAll(strings.ReplaceAll(callA, "call-a:", "call-"+n+":"), "/a.yaml", "/"+n+".yaml"))
		byName[n+".yaml"] = parsed(t, "wf/"+n+".yaml", strings.ReplaceAll(removedCalledSrc, removedtree.Rest.Artifact(), removedtree.Verify.Artifact()))
	}
	caller := strings.ReplaceAll(strings.Replace(removedCallerSrc, callA, strings.Join(calls, "\n"), 1), removedtree.Rest.Artifact(), removedtree.Verify.Artifact())
	byName[removedtree.Verify.Workflow] = parsed(t, "wf/"+removedtree.Verify.Workflow, caller)
	for name, src := range files {
		byName[name] = parsed(t, "wf/"+name, src)
	}
	return gateInput{decl: decl, checksPath: "checks.json", workflowsDir: "wf"}, byName
}

func Test_removedFindings(t *testing.T) {
	t.Parallel()

	files := map[string]string{removedtree.Rest.Workflow: removedCallerSrc, "a.yaml": removedCalledSrc}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("除外の外の木だけで決まる必須の検査をちょうど呼び、呼ばれる側が取り除きを当てれば通す", func(t *testing.T) {
			t.Parallel()
			in, byName := removedInput(t, removedDecl(), files)
			assert.Empty(t, removedFindings(in, byName, map[string]bool{}))
		})

		t.Run("宣言に取り除いた後の木の検査が無ければ何も見ない", func(t *testing.T) {
			t.Parallel()
			decl := removedDecl()
			decl.Checks = slices.DeleteFunc(decl.Checks, func(c checksdecl.Check) bool {
				return c.Name == removedtree.Verify.Check || c.Name == removedtree.Rest.Check
			})
			in, byName := removedInput(t, decl, nil)
			assert.Empty(t, removedFindings(in, byName, map[string]bool{}))
		})

		t.Run("workflow を読めなかったときは、ほかの検査が返すので何もしない", func(t *testing.T) {
			t.Parallel()
			in, byName := removedInput(t, removedDecl(), nil)
			assert.Empty(t, removedFindings(in, byName, map[string]bool{removedtree.Rest.Workflow: true}))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("select の job にも取り除きを当てなければ落とす", func(t *testing.T) {
			t.Parallel()
			src := removedCalledSrc + "  select:\n    runs-on: x\n    steps:\n      - uses: actions/checkout@x\n"
			in, byName := removedInput(t, removedDecl(), map[string]string{removedtree.Rest.Workflow: removedCallerSrc, "a.yaml": src})
			assert.Contains(t, messages(removedFindings(in, byName, map[string]bool{})), "の job `select` の checkout の直後に")
		})

		t.Run("除外の名前が木だけで決まる必須の検査に無ければ落とす", func(t *testing.T) {
			t.Parallel()
			decl := removedDecl()
			decl.Checks = slices.DeleteFunc(decl.Checks, func(c checksdecl.Check) bool { return c.Name == "kics" })
			in, byName := removedInput(t, decl, files)
			got := removedFindings(in, byName, map[string]bool{})
			require.Len(t, got, 1)
			assert.Contains(t, got[0].Message, "kics")
			assert.Contains(t, got[0].Message, removedtree.ErrStaleExclusion.Error())
		})

		t.Run("workflow が無ければ落とす", func(t *testing.T) {
			t.Parallel()
			in, byName := removedInput(t, removedDecl(), map[string]string{"a.yaml": removedCalledSrc})
			got := removedFindings(in, byName, map[string]bool{})
			require.Len(t, got, 1)
			assert.Contains(t, got[0].Message, removedtree.Rest.Workflow+" がありません")
		})

		// 先に見る組の指摘が、後の組の指摘に置き換わらずに残ることも確かめる。
		for name, c := range map[string]struct {
			change func(byName map[string]wfDoc)
			want   []string
		}{
			"Verify の workflow が無ければ落とす": {
				func(byName map[string]wfDoc) { delete(byName, removedtree.Verify.Workflow) },
				[]string{removedtree.Verify.Workflow + " がありません"},
			},
			"両方の workflow が無ければ、組ごとに落とす": {
				func(byName map[string]wfDoc) {
					delete(byName, removedtree.Verify.Workflow)
					delete(byName, removedtree.Rest.Workflow)
				},
				[]string{removedtree.Verify.Workflow + " がありません", removedtree.Rest.Workflow + " がありません"},
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				in, byName := removedInput(t, removedDecl(), files)
				c.change(byName)
				got := removedFindings(in, byName, map[string]bool{})
				require.Len(t, got, len(c.want), messages(got))
				for i, w := range c.want {
					assert.Contains(t, got[i].Message, w)
				}
			})
		}

		t.Run("Verify の検査を呼ぶ job が欠ければ、件数の差で落とす", func(t *testing.T) {
			t.Parallel()
			in, byName := removedInput(t, removedDecl(), files)
			d := byName[removedtree.Verify.Workflow]
			d.jobs = slices.DeleteFunc(slices.Clone(d.jobs), func(j wfJob) bool { return j.id == "call-go-test" })
			byName[removedtree.Verify.Workflow] = d
			got := removedFindings(in, byName, map[string]bool{})
			assert.Contains(t, messages(got), "call-* の job は 1 件、checks.json の検査は 2 件です")
			for _, f := range got {
				assert.Equal(t, "wf/"+removedtree.Verify.Workflow, f.File)
			}
		})

		t.Run("一方の workflow を読めなくても、もう一方は検査する", func(t *testing.T) {
			t.Parallel()
			in, byName := removedInput(t, removedDecl(), map[string]string{"a.yaml": removedCalledSrc})
			delete(byName, removedtree.Verify.Workflow)
			got := removedFindings(in, byName, map[string]bool{removedtree.Verify.Workflow: true})
			require.Len(t, got, 1, messages(got))
			assert.Contains(t, got[0].Message, removedtree.Rest.Workflow+" がありません")
		})

		t.Run("走らせる検査が0件なら落とす", func(t *testing.T) {
			t.Parallel()
			decl := removedDecl()
			decl.Checks = slices.DeleteFunc(decl.Checks, func(c checksdecl.Check) bool { return c.Name == "a" })
			in, byName := removedInput(t, decl, map[string]string{removedtree.Rest.Workflow: withoutJob(removedCallerSrc, "call-a")})
			assert.Contains(t, messages(removedFindings(in, byName, map[string]bool{})), "取り除いた後の木で走らせる検査が0件です")
		})

		t.Run("走らせる検査を呼ぶ job が無ければ、区間の違いと件数の差で落とす", func(t *testing.T) {
			t.Parallel()
			files := map[string]string{removedtree.Rest.Workflow: removedCallerSrc, "a.yaml": removedCalledSrc, "b.yaml": removedCalledSrc}
			in, byName := removedInput(t, removedDecl(declCheck("b", "b.yaml", checksdecl.ScopeTree, true)), files)
			msgs := messages(removedFindings(in, byName, map[string]bool{}))
			assert.Contains(t, msgs, removedtree.Rest.Workflow+" の check-callers の区間が、checks.json から作ったものと違います")
			assert.Contains(t, msgs, "call-* の job は 1 件、checks.json の検査は 2 件です")
		})

		for name, c := range map[string]struct{ old, new string }{
			"取り除きを待たない":   {"    needs: [prepare-removal]\n", ""},
			"入力に偽を渡す":     {"      remove_samples: true\n", "      remove_samples: false\n"},
			"if: を足す":     {"    needs: [prepare-removal]\n", "    needs: [prepare-removal]\n    if: false\n"},
			"secrets を足す": {"      contents: read\n  # check-callers:end", "      contents: read\n    secrets: inherit\n  # check-callers:end"},
		} {
			t.Run("呼び出しの job が"+name+"と、区間の違いとして落とす", func(t *testing.T) {
				t.Parallel()
				src := strings.Replace(removedCallerSrc, c.old, c.new, 1)
				require.NotEqual(t, removedCallerSrc, src)
				in, byName := removedInput(t, removedDecl(), map[string]string{removedtree.Rest.Workflow: src, "a.yaml": removedCalledSrc})
				got := removedFindings(in, byName, map[string]bool{})
				require.Len(t, got, 1, messages(got))
				assert.Equal(t, removedtree.Rest.Workflow+" の check-callers の区間が、checks.json から作ったものと違います。make check-callers-apply で書き直します", got[0].Message)
			})
		}

		t.Run("呼ばれる側を、区間の照合の後も呼び出しごとに検査する", func(t *testing.T) {
			t.Parallel()
			called := strings.Replace(removedCalledSrc, "        default: false\n", "        default: true\n", 1)
			in, byName := removedInput(t, removedDecl(), map[string]string{removedtree.Rest.Workflow: removedCallerSrc, "a.yaml": called})
			got := removedFindings(in, byName, map[string]bool{})
			require.Len(t, got, 1, messages(got))
			assert.Equal(t, "wf/a.yaml", got[0].File)
		})

		t.Run("取り除きの差分を別の名前で上げれば落とす", func(t *testing.T) {
			t.Parallel()
			src := strings.Replace(removedCallerSrc, removedtree.Rest.Artifact(), removedtree.Verify.Artifact(), 1)
			in, byName := removedInput(t, removedDecl(), map[string]string{removedtree.Rest.Workflow: src, "a.yaml": removedCalledSrc})
			got := removedFindings(in, byName, map[string]bool{})
			require.Len(t, got, 1, messages(got))
			assert.Contains(t, got[0].Message, "artifact `"+removedtree.Rest.Artifact()+"` へ上げる step がありません")
			assert.Equal(t, "wf/"+removedtree.Rest.Workflow, got[0].File)
		})

		t.Run("呼ばれる側がもう一方の組の差分を当てれば落とす", func(t *testing.T) {
			t.Parallel()
			called := strings.Replace(removedCalledSrc, removedtree.Rest.Artifact(), removedtree.Verify.Artifact(), 1)
			in, byName := removedInput(t, removedDecl(), map[string]string{removedtree.Rest.Workflow: removedCallerSrc, "a.yaml": called})
			got := removedFindings(in, byName, map[string]bool{})
			require.Len(t, got, 1, messages(got))
			assert.Contains(t, got[0].Message, "artifact `"+removedtree.Rest.Artifact()+"` を渡す step がありません")
			assert.Equal(t, "wf/a.yaml", got[0].File)
		})

		t.Run("取り除きの job が無ければ落とす", func(t *testing.T) {
			t.Parallel()
			in, byName := removedInput(t, removedDecl(), map[string]string{
				removedtree.Rest.Workflow: withoutJob(removedCallerSrc, prepareRemovalJob), "a.yaml": removedCalledSrc,
			})
			assert.Contains(t, messages(removedFindings(in, byName, map[string]bool{})), "job `prepare-removal` は 1 件必要です（実際: 0）")
		})

		t.Run("呼ばれる側が取り除きを当てなければ落とす", func(t *testing.T) {
			t.Parallel()
			called := strings.Replace(removedCalledSrc, "      - if: inputs.remove_samples\n        uses: ./.github/actions/apply-sample-removal\n        with:\n          artifact: sample-removal-removed-tree-rest\n", "", 1)
			in, byName := removedInput(t, removedDecl(), map[string]string{removedtree.Rest.Workflow: removedCallerSrc, "a.yaml": called})
			assert.Contains(t, messages(removedFindings(in, byName, map[string]bool{})), "checkout の直後に")
		})
	})
}

func Test_removedGroupFindings(t *testing.T) {
	t.Parallel()

	for _, g := range removedtree.Groups() {
		t.Run(g.Check+" の workflow が合格の形なら通し、取り除きの job が無ければその workflow を挙げて落とす", func(t *testing.T) {
			t.Parallel()
			in, byName := removedInput(t, removedDecl(), map[string]string{removedtree.Rest.Workflow: removedCallerSrc, "a.yaml": removedCalledSrc})
			checks, err := g.Checks(in.decl)
			require.NoError(t, err)
			assert.Empty(t, removedGroupFindings(in, byName, g, checks))

			d := byName[g.Workflow]
			d.jobs = slices.DeleteFunc(slices.Clone(d.jobs), func(j wfJob) bool { return j.id == prepareRemovalJob })
			byName[g.Workflow] = d
			got := removedGroupFindings(in, byName, g, checks)
			assert.Contains(t, messages(got), "artifact `"+g.Artifact()+"` へ上げる step がありません")
			for _, f := range got {
				assert.Equal(t, "wf/"+g.Workflow, f.File)
			}
		})
	}
}

func Test_uploadsRemoval(t *testing.T) {
	t.Parallel()
	const (
		upload = "      - uses: actions/upload-artifact@x\n        with:\n          name: d\n"
		job    = "  prepare-removal:\n    runs-on: x\n"
		other  = "  other:\n    runs-on: x\n    steps:\n"
	)

	for name, c := range map[string]struct {
		jobs string
		want bool
	}{
		"取り除きの job がその名前で上げれば真":      {job + "    steps:\n      - run: x\n" + upload, true},
		"別の job だけが上げれば偽":            {job + "    steps:\n      - run: x\n" + other + upload, false},
		"上げる action でない step の名前なら偽": {job + "    steps:\n" + strings.Replace(upload, "actions/upload-artifact@x", "actions/download-artifact@x", 1), false},
		"with の無い upload なら偽":        {job + "    steps:\n      - uses: actions/upload-artifact@x\n", false},
		"取り除きの job に step が無ければ偽":    {job + other + upload, false},
		"取り除きの job が無ければ偽":           {other + upload, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, uploadsRemoval(parsed(t, "wf/x.yaml", "on:\n  workflow_call:\njobs:\n"+c.jobs), "d"))
		})
	}
}

func Test_withValue(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ src, want string }{
		"値を返す":            {"with:\n  name: d\n", "d"},
		"with が無ければ空":     {"uses: x\n", ""},
		"with が対応表でなければ空": {"with: [name]\n", ""},
		"鍵が無ければ空":         {"with:\n  path: d\n", ""},
		"値がスカラーでなければ空":    {"with:\n  name: [d]\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, withValue(yamlNode(t, c.src), "name"))
		})
	}
}

func Test_removedCalledFindings(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("入力を持ち、checkout の直後に取り除きを当てれば通す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, removedCalledFindings(parsed(t, "a.yaml", removedCalledSrc), removedtree.Rest.Artifact()))
		})

		t.Run("artifact の名前が入力で分かれていれば通す", func(t *testing.T) {
			t.Parallel()
			src := removedCalledSrc + "      - uses: actions/upload-artifact@x\n        with:\n          name: report${{ inputs.remove_samples && '-removed' || '' }}\n"
			assert.Empty(t, removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact()))
		})

		t.Run("checkout しない job は見ない", func(t *testing.T) {
			t.Parallel()
			src := removedCalledSrc + "  b:\n    runs-on: x\n    steps:\n      - run: make b\n"
			assert.Empty(t, removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact()))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("checkout の直後でない位置に当てれば落とす", func(t *testing.T) {
			t.Parallel()
			src := strings.Replace(removedCalledSrc, "      - uses: actions/checkout@x\n", "      - uses: actions/checkout@x\n      - run: make prep\n", 1)
			assert.Contains(t, messages(removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact())), "の job `a` の checkout の直後に")
		})

		t.Run("呼ばれる側に checkout する job が1つも無ければ落とす", func(t *testing.T) {
			t.Parallel()
			src := "on:\n  workflow_call:\n    inputs:\n      remove_samples:\n        type: boolean\n        default: false\njobs:\n  a:\n    runs-on: x\n    steps:\n      - run: make a\n"
			assert.Contains(t, messages(removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact())), "に checkout する job が1つもありません")
		})

		t.Run("結果を書く job だけが checkout すれば、checkout する検査の job が無いものとして落とす", func(t *testing.T) {
			t.Parallel()
			src := "on:\n  workflow_call:\n    inputs:\n      remove_samples:\n        type: boolean\n        default: false\njobs:\n  a:\n    runs-on: x\n    steps:\n      - run: make a\n" +
				strings.Replace(commentSrc("a"), " == 'pull_request'\n", " == 'pull_request' && !inputs.remove_samples\n", 1)
			d := parsed(t, "a.yaml", src)
			require.True(t, isCommentJob(d, d.jobs[1]))
			got := removedCalledFindings(d, removedtree.Rest.Artifact())
			require.Len(t, got, 1, messages(got))
			assert.Contains(t, got[0].Message, "に checkout する job が1つもありません")
		})

		t.Run("steps が step の並びでなければ落とす", func(t *testing.T) {
			t.Parallel()
			src := removedCalledSrc + "  b:\n    runs-on: x\n    steps: x\n"
			assert.Contains(t, messages(removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact())), "の job `b` の steps を step の並びとして読めません")
		})

		t.Run("job が reusable workflow を呼べば落とす", func(t *testing.T) {
			t.Parallel()
			src := removedCalledSrc + "  b:\n    uses: ./.github/workflows/b.yaml\n"
			assert.Contains(t, messages(removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact())), "の job `b` が reusable workflow を呼びます")
		})

		t.Run("artifact の名前が入力で分かれていなければ落とす", func(t *testing.T) {
			t.Parallel()
			src := removedCalledSrc + "      - uses: actions/upload-artifact@x\n        with:\n          name: report\n"
			assert.Contains(t, messages(removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact())), "の job `a` の artifact の名前が入力 `remove_samples` で分かれていません")
		})

		t.Run("checkout が最後の step なら落とす", func(t *testing.T) {
			t.Parallel()
			src := removedCalledSrc + "  b:\n    runs-on: x\n    steps:\n      - uses: actions/checkout@x\n"
			assert.Contains(t, messages(removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact())), "の job `b` の checkout の直後に")
		})

		t.Run("入力が無ければ落とす", func(t *testing.T) {
			t.Parallel()
			src := strings.Replace(removedCalledSrc, "    inputs:\n      remove_samples:\n        type: boolean\n        default: false\n", "", 1)
			assert.Contains(t, messages(removedCalledFindings(parsed(t, "a.yaml", src), removedtree.Rest.Artifact())), "入力 `remove_samples` がありません")
		})
	})
}

func Test_inputFinding(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("boolean で既定が false なら空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, inputFinding(parsed(t, "a.yaml", removedCalledSrc)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for _, c := range []struct{ name, src, want string }{
			{"workflow_call が無ければ理由を返す", "on:\n  push:\njobs: {}\n", "がありません"},
			{"workflow_call が値を持たなければ理由を返す", "on:\n  workflow_call:\njobs: {}\n", "がありません"},
			{"inputs が mapping でなければ理由を返す", "on:\n  workflow_call:\n    inputs: x\njobs: {}\n", "がありません"},
			{"入力が無ければ理由を返す", "on:\n  workflow_call:\n    inputs:\n      other:\n        type: string\njobs: {}\n", "がありません"},
			{"型が boolean でなければ理由を返す", strings.Replace(removedCalledSrc, "type: boolean", "type: string", 1), "`type: boolean` と `default: false`"},
			{"既定が false でなければ理由を返す", strings.Replace(removedCalledSrc, "default: false", "default: true", 1), "`type: boolean` と `default: false`"},
			{"既定が無ければ理由を返す", strings.Replace(removedCalledSrc, "        default: false\n", "", 1), "`type: boolean` と `default: false`"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				assert.Contains(t, inputFinding(parsed(t, "a.yaml", c.src)), c.want)
			})
		}
	})
}

func Test_applyStep(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		for _, cond := range []string{"inputs.remove_samples", "${{ inputs.remove_samples }}"} {
			t.Run("if: が "+cond+" で取り除きの action を使えば真", func(t *testing.T) {
				t.Parallel()
				assert.True(t, applyStep(yamlNode(t, "if: "+cond+"\nuses: ./.github/actions/apply-sample-removal\nwith:\n  artifact: x\n"), "x"))
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for _, c := range []struct{ name, src string }{
			{"if: が無ければ偽", "uses: ./.github/actions/apply-sample-removal\nwith:\n  artifact: x\n"},
			{"artifact を渡さなければ偽", "if: inputs.remove_samples\nuses: ./.github/actions/apply-sample-removal\n"},
			{"別の artifact を渡せば偽", "if: inputs.remove_samples\nuses: ./.github/actions/apply-sample-removal\nwith:\n  artifact: y\n"},
			{"if: がほかの条件なら偽", "if: always()\nuses: ./.github/actions/apply-sample-removal\nwith:\n  artifact: x\n"},
			{"ほかの action なら偽", "if: inputs.remove_samples\nuses: ./.github/actions/other\n"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				assert.False(t, applyStep(yamlNode(t, c.src), "x"))
			})
		}
	})
}

func Test_calledJobFindings(t *testing.T) {
	t.Parallel()

	collect := func(t *testing.T, src string) (int, []string) {
		t.Helper()
		var msgs []string
		n := calledJobFindings(parsed(t, "a.yaml", src).jobs[0], removedtree.Rest.Artifact(), func(_ int, format string, args ...any) {
			msgs = append(msgs, fmt.Sprintf(format, args...))
		})
		return n, msgs
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("checkout の直後に当てる job は指摘なしで checkout の数を返す", func(t *testing.T) {
			t.Parallel()
			n, msgs := collect(t, removedCalledSrc)
			assert.Equal(t, 1, n)
			assert.Empty(t, msgs)
		})

		t.Run("Pull Request へ書く step を取り除いた後の木で止める job は指摘なし", func(t *testing.T) {
			t.Parallel()
			src := removedCalledSrc + "      - if: always() && !inputs.remove_samples\n        uses: ./.github/actions/upsert-pr-comment\n"
			_, msgs := collect(t, src)
			assert.Empty(t, msgs)
		})

		t.Run("checkout しない job は0を返す", func(t *testing.T) {
			t.Parallel()
			n, msgs := collect(t, "on:\n  workflow_call:\njobs:\n  a:\n    steps:\n      - run: x\n")
			assert.Zero(t, n)
			assert.Empty(t, msgs)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for _, c := range []struct{ name, src, want string }{
			{"job の uses: は0を返して指摘する", "on:\n  workflow_call:\njobs:\n  a:\n    uses: ./x.yaml\n", "reusable workflow を呼びます"},
			{"steps が無ければ0を返して指摘する", "on:\n  workflow_call:\njobs:\n  a:\n    runs-on: x\n", "steps を step の並びとして読めません"},
			{"Pull Request へ書く step が取り除いた後の木で止まらなければ指摘する", "on:\n  workflow_call:\njobs:\n  a:\n    steps:\n      - if: always()\n        uses: ./.github/actions/upsert-pr-comment\n", "Pull Request へ書く step の if:"},
			{"artifact/merge の名前が分かれていなければ指摘する", "on:\n  workflow_call:\njobs:\n  a:\n    steps:\n      - uses: actions/upload-artifact/merge@x\n        with:\n          name: r\n", "artifact の名前"},
			{"当てない checkout は数えて指摘する", "on:\n  workflow_call:\njobs:\n  a:\n    steps:\n      - uses: actions/checkout@x\n      - run: x\n", "checkout の直後に"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				_, msgs := collect(t, c.src)
				require.Len(t, msgs, 1)
				assert.Contains(t, msgs[0], c.want)
			})
		}
	})
}

func Test_splitByInput(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("with.name が入力を読めば真", func(t *testing.T) {
			t.Parallel()
			assert.True(t, splitByInput(yamlNode(t, "with:\n  name: r${{ inputs.remove_samples && '-x' || '' }}\n")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for _, c := range []struct{ name, src string }{
			{"with が無ければ偽", "uses: actions/upload-artifact@x\n"},
			{"with が mapping でなければ偽", "with: x\n"},
			{"name が無ければ偽", "with:\n  path: a\n"},
			{"name が入力を読まなければ偽", "with:\n  name: report\n"},
			{"両方の枝が同じ字面なら偽", "with:\n  name: r${{ inputs.remove_samples && '' || '' }}\n"},
			{"式の外の字面なら偽", "with:\n  name: trufflehog-inputs.remove_samples\n"},
			{"接頭辞が同じ別の入力なら偽", "with:\n  name: r${{ inputs.remove_samples_x && '-x' || '' }}\n"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				assert.False(t, splitByInput(yamlNode(t, c.src)))
			})
		}
	})
}

func Test_uploadsArtifact(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("upload-artifact とその下の action は真、ほかは偽", func(t *testing.T) {
			t.Parallel()
			assert.True(t, uploadsArtifact("actions/upload-artifact@x"))
			assert.True(t, uploadsArtifact("actions/upload-artifact/merge@x"))
			assert.False(t, uploadsArtifact("actions/upload-artifactx@x"))
			assert.False(t, uploadsArtifact("actions/download-artifact@x"))
		})
	})
}

func Test_skipsWhenRemoved(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		for _, cond := range []string{"always() && !inputs.remove_samples", "${{ !inputs.remove_samples }}", "a && !inputs.remove_samples && b", "(a || b) && !inputs.remove_samples", "c == 'x || y' && !inputs.remove_samples"} {
			t.Run("if: が "+cond+" なら真", func(t *testing.T) {
				t.Parallel()
				assert.True(t, skipsWhenRemoved(yamlNode(t, "if: "+cond+"\n")))
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for _, c := range []struct{ name, src string }{
			{"if: が無ければ偽", "uses: x\n"},
			{"if: が mapping なら偽", "if:\n  a: b\n"},
			{"積の項でなければ偽", "if: a || !inputs.remove_samples\n"},
			{"括弧の外の || の後の積の項なら偽", "if: always() || a && !inputs.remove_samples\n"},
			{"別の入力なら偽", "if: always() && !inputs.remove_samples_x\n"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				assert.False(t, skipsWhenRemoved(yamlNode(t, c.src)))
			})
		}
	})
}
