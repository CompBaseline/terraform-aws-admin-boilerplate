package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sampleOwner = "\nmodule \"trust\" {\n  owner         = \"someone\"\n  owner_id      = \"1\"\n  repository    = \"source-repo\"\n  repository_id = \"2\"\n}\n"

const otherOwner = "\nmodule \"other\" {\n  owner         = \"someone\"\n  owner_id      = \"1\"\n  repository    = \"service-repo\"\n  repository_id = \"3\"\n}\n"

const sampleLocals = "\nlocals {\n  bootstrap_executor_user_name = null\n  identity_center_enabled = true\n}\n"

const sampleSlack = "\nlocals {\n  notify = {\n    slack = { team_id = \"T1\", channel_id = \"C1\" }\n  }\n}\n"

var reviewersFirst = regexp.MustCompile(`("bringing_up_reviewers": \[[^\]]*\]),(\s*)("name": "[^"]*")`)

// chainSample は、sample の木に、利用者ごとに違う値と bootstrap の間だけ替わる値を足したものです。
func chainSample(t *testing.T, starting bool) tree {
	t.Helper()

	out := sample(t, starting)
	out[identityFile] += sampleOwner + sampleLocals
	out[adminMainFile] += sampleSlack
	out = swap(t, out, policyDeclFile, `"policy_plan": {`, `"policy_plan": {`+"\n    \"bootstrap_executor_user_name\": null,")
	// sample の鍵は辞書の順なので、承認者を、宣言と同じく名前の後に置く。
	out[environmentsFile] = reviewersFirst.ReplaceAllString(out[environmentsFile], "$3,$2$1")
	out[ownersFile] = "# 担当は @someone\ndocs/  @someone\nscripts/  @someone @other\n"
	out[notesDir+"/README.md"], out[notesDir+"/v0.0.0.md"], out[notesDir+"/v1.0.0.md"] = "x\n", "x\n", "x\n"

	return out
}

func Test_valuesOf(t *testing.T) {
	t.Parallel()

	t.Run("管理のリポジトリの値と detector を読み、別の例の値を作る", func(t *testing.T) {
		t.Parallel()

		origin, user, err := valuesOf(chainSample(t, false))
		require.NoError(t, err)
		assert.Equal(t, values{owner: [4]string{"someone", "1", "source-repo", "2"}, slack: [2]string{"T1", "C1"}, detectors: []string{sampleDetector}, regions: []string{"us-east-1"}}, origin)
		assert.Equal(t, values{owner: exampleOwner, slack: exampleSlack, detectors: []string{"00000000000000000000000000000001"}, regions: []string{"us-east-1"}}, user)
	})

	for name, broken := range map[string]func(*testing.T, tree) tree{
		"管理のリポジトリの値が無い": func(t *testing.T, in tree) tree {
			t.Helper()
			return swap(t, in, identityFile, "repository_id", "repository_no")
		},
		"Slack の宛先が無い": func(t *testing.T, in tree) tree { t.Helper(); return swap(t, in, adminMainFile, "team_id", "team_no") },
		"Slack の宛先が2つ在る": func(t *testing.T, in tree) tree {
			t.Helper()

			return swap(t, in, adminMainFile, sampleSlack, sampleSlack+sampleSlack)
		},
		"宣言を読めない": func(t *testing.T, in tree) tree { t.Helper(); return swap(t, in, policyDeclFile, "{", "") },
		"detector が無い": func(t *testing.T, in tree) tree {
			t.Helper()
			return swap(t, in, policyDeclFile, `"source_arns"`, `"other_arns"`)
		},
		"detector の形が違う": func(t *testing.T, in tree) tree {
			t.Helper()
			return swap(t, in, policyDeclFile, "detector/"+sampleDetector, "detector/x")
		},
	} {
		t.Run(name+"木は errChain", func(t *testing.T) {
			t.Parallel()

			_, _, err := valuesOf(broken(t, chainSample(t, false)))
			require.ErrorIs(t, err, errChain)
		})
	}
}

func Test_values_to(t *testing.T) {
	t.Parallel()

	origin, user, err := valuesOf(chainSample(t, false))
	require.NoError(t, err)

	src := sampleOwner + otherOwner + `"us-east-1" = "` + sampleDetector + `"` + "\n" + `"arn:x:detector/` + sampleDetector + `"`

	t.Run("往復で元に戻り、別のリポジトリの値は替えない", func(t *testing.T) {
		t.Parallel()

		got := origin.to(user, true, true)(src)
		assert.NotContains(t, got, "source-repo")
		assert.NotContains(t, got, sampleDetector)
		assert.Contains(t, got, otherOwner)
		assert.Contains(t, got, `  repository    = "example-admin"`)
		assert.Equal(t, src, user.to(origin, true, true)(got))
	})

	t.Run("4つの値のどれかが違う組は、替えない", func(t *testing.T) {
		t.Parallel()

		for _, from := range []string{`"someone"`, `"1"`, `"source-repo"`, `"2"`} {
			broken := strings.Replace(sampleOwner, from, `"x"`, 1)
			assert.Equal(t, broken, origin.to(user, true, true)(broken), from)
		}
	})

	t.Run("指定しない種類の値は替えない", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, src, origin.to(user, false, false)(src))
		assert.Contains(t, origin.to(user, true, false)(src), sampleDetector)
		assert.Contains(t, origin.to(user, false, true)(src), "source-repo")
	})
}

func Test_ownerOf(t *testing.T) {
	t.Parallel()

	t.Run("所有者・所有者の ID・リポジトリ・リポジトリの ID の順に取り出す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, [4]string{"someone", "1", "source-repo", "2"}, ownerOf(ownerBlock.FindStringSubmatch(sampleOwner)))
	})
}

func Test_values_toSlack(t *testing.T) {
	t.Parallel()

	t.Run("往復で元に戻り、自分の値でない宛先は替えない", func(t *testing.T) {
		t.Parallel()

		one, two := values{slack: [2]string{"T1", "C1"}}, values{slack: [2]string{"T2", "C2"}}
		got := one.toSlack(two)(sampleSlack)
		assert.Contains(t, got, `slack = { team_id = "T2", channel_id = "C2" }`)
		assert.Equal(t, sampleSlack, two.toSlack(one)(got))
		assert.Equal(t, got, one.toSlack(two)(got))
	})
}

func Test_values_sendsTo(t *testing.T) {
	t.Parallel()

	t.Run("2つの ID がどちらも自分のものの宛先だけを、自分の宛先とする", func(t *testing.T) {
		t.Parallel()
		assert.True(t, values{slack: [2]string{"T1", "C1"}}.sendsTo(sampleSlack))
		assert.False(t, values{slack: [2]string{"T1", "C2"}}.sendsTo(sampleSlack))
		assert.False(t, values{slack: [2]string{"T2", "C1"}}.sendsTo(sampleSlack))
		assert.False(t, values{}.sendsTo(""))
		assert.True(t, values{slack: [2]string{"T1", "C1"}}.sendsTo("# slack = { team_id = \"T2\", channel_id = \"C2\" }"+sampleSlack), "注釈の例は数えない")
		assert.False(t, values{slack: [2]string{"T1", "C1"}}.sendsTo(sampleSlack+strings.Replace(sampleSlack, "T1", "T2", 1)))
	})
}

func Test_values_mixed(t *testing.T) {
	t.Parallel()

	v := values{owner: [4]string{"someone", "1", "source-repo", "2"}}

	t.Run("自分の値だけの組と、別のリポジトリの組は名指さない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, v.mixed("a.tf", sampleOwner+otherOwner))
	})

	t.Run("リポジトリの名前か ID だけが自分のものの組を、ファイルと値で名指す", func(t *testing.T) {
		t.Parallel()

		for _, from := range []string{`"someone"`, `"1"`, `"source-repo"`, `"2"`} {
			got := v.mixed("a.tf", strings.Replace(sampleOwner, from, `"x"`, 1)+otherOwner)
			require.Len(t, got, 1, from)
			assert.Contains(t, got[0], "a.tf の管理のリポジトリの値に、ほかの値が混ざっています: ")
		}
	})
}

func Test_values_remains(t *testing.T) {
	t.Parallel()

	files := chainSample(t, false)
	origin, user, err := valuesOf(files)
	require.NoError(t, err)

	t.Run("替えた後に残る値を、ファイルごとに名指す", func(t *testing.T) {
		t.Parallel()

		got := strings.Join(origin.remains(files, user, true, true), "\n")
		assert.Contains(t, got, identityFile+" に、元の完成の木の値が在ります: source-repo")
		assert.Contains(t, got, vaultMain+" に、元の完成の木の値が在ります: "+sampleDetector)
		assert.Contains(t, got, policyDeclFile+" に、元の完成の木の値が在ります: "+sampleDetector)
	})

	t.Run("所有者を替えた後だけ、利用者の値に混ざった値を名指す", func(t *testing.T) {
		t.Parallel()

		mixed := swap(t, files, identityFile, `"source-repo"`, `"example-admin"`)
		assert.Contains(t, strings.Join(origin.remains(mixed, user, true, false), "\n"), "ほかの値が混ざっています: someone・1・example-admin・2")
		assert.Empty(t, origin.remains(mixed, user, false, false))
	})

	t.Run("替える前の種類と、無い値は名指さない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, origin.remains(files, user, false, false))
		assert.Empty(t, user.remains(files, origin, true, true))
	})
}

func Test_holdsValues(t *testing.T) {
	t.Parallel()

	t.Run("env の .tf と Policy の宣言だけ", func(t *testing.T) {
		t.Parallel()

		for f, want := range map[string]bool{policyDeclFile: true, identityFile: true, "env/dev/tests/a.tftest.hcl": false, "usecases/a/main.tf": false} {
			assert.Equal(t, want, holdsValues(f), f)
		}
	})
}

func Test_valueFiles(t *testing.T) {
	t.Parallel()

	t.Run("値を持つファイルを、写しから集める", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		place(t, dir, tree{"env/a/main.tf": "", "env/a/tests/a.tftest.hcl": "", "docs/a.md": ""})

		got, err := valueFiles(dir)
		require.NoError(t, err)
		assert.Equal(t, []string{policyDeclFile, "env/a/main.tf"}, got)
	})

	t.Run("env が無ければ errChain", func(t *testing.T) {
		t.Parallel()

		_, err := valueFiles(t.TempDir())
		require.ErrorIs(t, err, errChain)
	})
}

// making は、make の引数を書き取る chain と、書き取った先を返します。
func making(t *testing.T, files tree) (*chain, *[]string) {
	t.Helper()

	var calls []string

	c := &chain{dir: t.TempDir(), exe: func(_, name string, args ...string) (string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))

		return "", nil
	}}
	place(t, c.dir, files)

	return c, &calls
}

// cloneBases は、make に渡す、照らす木の位置です。
const cloneBases = " TF_BASE=. RT_BASE=. RO_BASE=. IC_BASE=."

func Test_chain_apply(t *testing.T) {
	t.Parallel()

	t.Run("bootstrap の間の値は、道具で入れてから、管理のリポジトリの値を替える", func(t *testing.T) {
		t.Parallel()

		c, calls := making(t, tree{identityFile: sampleOwner})
		record := c.exe
		c.exe = func(dir, name string, args ...string) (string, error) {
			// 道具は、index に載せていない変更が在れば始めない。
			got, err := os.ReadFile(filepath.Join(dir, identityFile))
			require.NoError(t, err)
			assert.Equal(t, sampleOwner, string(got))

			return record(dir, name, args...)
		}
		c.origin, c.user = values{owner: [4]string{"someone", "1", "source-repo", "2"}}, values{owner: exampleOwner}
		require.NoError(t, c.apply(chainStep{env: "admin", op: opValues}))
		require.Len(t, *calls, 1)
		assert.Contains(t, (*calls)[0], " make starting-tree-bring-up-values RUNNER_MODE=host")

		got, err := os.ReadFile(filepath.Join(c.dir, identityFile))
		require.NoError(t, err)
		assert.Contains(t, string(got), `"example-admin"`)
	})

	t.Run("一時の実行者は、root と Policy の宣言の両方で null に戻し、片方に無ければ errChain", func(t *testing.T) {
		t.Parallel()

		root, decl := "bootstrap_executor_user_name = \"x\"\n", "{\"bootstrap_executor_user_name\": \"x\"}"
		c, _ := making(t, tree{identityFile: root, policyDeclFile: decl})
		require.NoError(t, c.apply(chainStep{env: "admin", op: opExecutor}))

		for f, want := range map[string]string{identityFile: "bootstrap_executor_user_name = null\n", policyDeclFile: `{"bootstrap_executor_user_name": null}`} {
			got, err := os.ReadFile(filepath.Join(c.dir, f))
			require.NoError(t, err)
			assert.Equal(t, want, string(got))
		}

		for _, files := range []tree{{identityFile: "{}", policyDeclFile: decl}, {identityFile: root, policyDeclFile: "{}"}} {
			c, _ := making(t, files)
			require.ErrorIs(t, c.apply(chainStep{env: "admin", op: opExecutor}), errChain)
		}
	})

	t.Run("監査の段 config は、書いた検出器のファイルを渡し、書けなければ打たない", func(t *testing.T) {
		t.Parallel()

		c, calls := making(t, nil)
		c.user = values{regions: []string{"us-east-1"}, detectors: []string{"a"}}
		require.NoError(t, c.apply(chainStep{env: logArchive, op: opConfig}))

		got, err := os.ReadFile(filepath.Join(c.dir, detectorFile))
		require.NoError(t, err)
		assert.Equal(t, "\"us-east-1\" = \"a\"\n", string(got))
		require.Len(t, *calls, 1)
		assert.Contains(t, (*calls)[0], " DETECTORS_FILE="+detectorFile+" ")

		c, calls = making(t, tree{detectorFile + "/x": ""})
		require.ErrorIs(t, c.apply(chainStep{env: logArchive, op: opConfig}), errChain)
		assert.Empty(t, *calls)
	})

	for _, tc := range []struct {
		step chainStep
		want string
	}{
		{chainStep{env: "admin", op: opStart}, " make starting-tree-placed KEEP= RUNNER_MODE=host"},
		{chainStep{env: logArchive, op: stageOp(1)}, " make setup-member-tree ENV=log-archive STAGE=1 RUNNER_MODE=host"},
		{chainStep{env: "dev", op: stageOp(1)}, " make setup-member-tree ENV=dev STAGE=1 CONFIRMED=1 RUNNER_MODE=host"},
		{chainStep{env: "stg", op: stageOp(4)}, " make setup-member-tree ENV=stg STAGE=4 CONFIRMED=1 RUNNER_MODE=host"},
		{chainStep{env: "prd", op: stageOp(4)}, " make setup-member-tree ENV=prd STAGE=4 CONFIRMED=1 ISSUE=1 RUNNER_MODE=host"},
		{chainStep{env: logArchive, op: opConfig}, " make setup-audit-tree STEP=config CONFIRMED=1 DETECTORS_FILE=" + detectorFile + " RUNNER_MODE=host"},
		{chainStep{env: logArchive, op: opReader}, " make setup-audit-tree STEP=reader CONFIRMED=1 RUNNER_MODE=host"},
		{chainStep{env: logArchive, op: opLedger}, " make setup-audit-tree STEP=ledger CONFIRMED=1 RUNNER_MODE=host"},
		{chainStep{env: "admin", op: opLedgerKey}, " make setup-audit-tree STEP=ledger-key CONFIRMED=1 RUNNER_MODE=host"},
	} {
		t.Run(tc.step.String()+" は、人が打つ入口を打つ", func(t *testing.T) {
			t.Parallel()

			c, calls := making(t, nil)
			require.NoError(t, c.apply(tc.step))
			require.Len(t, *calls, 1)
			assert.True(t, strings.HasSuffix((*calls)[0], tc.want+cloneBases), (*calls)[0])
		})
	}

	marks := tree{
		ownersFile:       "# @someone\na @someone @other\n",
		identityFile:     sampleOwner + "a = 1\n  identity_center_enabled = false\n",
		adminMainFile:    sampleSlack,
		policyDeclFile:   "{\"a\": 1,\n \"creating\": {\n \"reason\": \"x\"}}",
		branchesFile:     `{"env": "dev", "bringing_up": true}`,
		environmentsFile: `{"name": "dev-plan", "bringing_up_reviewers": ["repository-owner"]}`,
	}

	for op, want := range map[string][2]string{
		opSlack:     {adminMainFile, strings.NewReplacer("T1", exampleSlack[0], "C1", exampleSlack[1]).Replace(sampleSlack)},
		opCenter:    {identityFile, sampleOwner + "a = 1\n  identity_center_enabled = true\n"},
		opOwners:    {ownersFile, "# @someone\na @example-owner @example-owner\n"},
		opCreating:  {policyDeclFile, `{"a": 1}`},
		opMark:      {branchesFile, `{"env": "dev"}`},
		opApprovers: {environmentsFile, `{"name": "dev-plan"}`},
	} {
		t.Run(op+"は、そこだけを直し、直す所が無ければ errChain", func(t *testing.T) {
			t.Parallel()

			user := values{slack: [2]string{"T1", "C1"}}
			c, calls := making(t, marks)
			c.origin, c.user = user, values{slack: exampleSlack}
			require.NoError(t, c.apply(chainStep{env: "dev", op: op}))

			got, err := os.ReadFile(filepath.Join(c.dir, want[0]))
			require.NoError(t, err)
			assert.Equal(t, want[1], string(got))

			if op == opMark || op == opApprovers {
				require.Len(t, *calls, 1)
				assert.Contains(t, (*calls)[0], " make starting-tree-regenerate RUNNER_MODE=host")
			} else {
				assert.Empty(t, *calls)
			}

			c, calls = making(t, tree{want[0]: "{}"})
			require.ErrorIs(t, c.apply(chainStep{env: "dev", op: op}), errChain)
			assert.Empty(t, *calls)
		})
	}

	t.Run("知らない操作は、何も打たずに errChain", func(t *testing.T) {
		t.Parallel()

		c, calls := making(t, nil)
		require.ErrorIs(t, c.apply(chainStep{env: "dev", op: "x"}), errChain)
		assert.Empty(t, *calls)
	})
}

func Test_chain_edit(t *testing.T) {
	t.Parallel()

	t.Run("変わらない直しと、無いファイルは errChain", func(t *testing.T) {
		t.Parallel()

		c, _ := making(t, tree{"a": "x"})
		require.ErrorIs(t, c.edit("a", func(s string) string { return s }), errChain)
		require.ErrorIs(t, c.edit("b", strings.ToUpper), errChain)
		require.NoError(t, c.edit("a", strings.ToUpper))

		got, err := os.ReadFile(filepath.Join(c.dir, "a"))
		require.NoError(t, err)
		assert.Equal(t, "X", string(got))
	})
}

func Test_chain_unmark(t *testing.T) {
	t.Parallel()

	t.Run("印だけを外し、作り直しの失敗を返す", func(t *testing.T) {
		t.Parallel()

		c, _ := making(t, tree{"a": `{"b": 1, "bringing_up": true}`})
		c.exe = func(string, string, ...string) (string, error) { return "", errRead }
		require.ErrorIs(t, c.unmark("a", bringingMark), errRead)

		got, err := os.ReadFile(filepath.Join(c.dir, "a"))
		require.NoError(t, err)
		assert.Equal(t, `{"b": 1}`, string(got))
	})
}

func Test_chain_replaceValues(t *testing.T) {
	t.Parallel()

	t.Run("管理アカウントの identity root の、管理のリポジトリの値を替える", func(t *testing.T) {
		t.Parallel()

		c, _ := making(t, tree{identityFile: sampleOwner + otherOwner})

		var err error
		c.origin, c.user, err = valuesOf(chainSample(t, false))
		require.NoError(t, err)
		require.NoError(t, c.replaceValues())

		got, err := os.ReadFile(filepath.Join(c.dir, identityFile))
		require.NoError(t, err)
		assert.Contains(t, string(got), `"example-admin"`)
		assert.Contains(t, string(got), otherOwner)
	})
}

func Test_chain_writeDetectors(t *testing.T) {
	t.Parallel()

	t.Run("リージョンと例の ID の行を、道具の読む形で書く", func(t *testing.T) {
		t.Parallel()

		c, _ := making(t, nil)
		c.user = values{regions: []string{"us-east-1", "eu-west-1"}, detectors: []string{"a", "b"}}
		require.NoError(t, c.writeDetectors())

		got, err := os.ReadFile(filepath.Join(c.dir, detectorFile))
		require.NoError(t, err)
		assert.Equal(t, "\"us-east-1\" = \"a\"\n\"eu-west-1\" = \"b\"\n", string(got))
	})

	t.Run("書けなければ errChain", func(t *testing.T) {
		t.Parallel()

		c, _ := making(t, tree{"tmp": "x"})
		require.ErrorIs(t, c.writeDetectors(), errChain)
	})
}

func Test_pruneNotes(t *testing.T) {
	t.Parallel()

	t.Run("最初の版と README のほかを消す", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		place(t, dir, chainSample(t, true))
		require.NoError(t, pruneNotes(dir))

		got, err := filepath.Glob(filepath.Join(dir, notesDir, "*"))
		require.NoError(t, err)
		assert.Equal(t, []string{filepath.Join(dir, notesDir, "README.md"), filepath.Join(dir, notesDir, "v0.0.0.md")}, got)
	})

	t.Run("置き場が無ければ errChain", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, pruneNotes(t.TempDir()), errChain)
	})
}
