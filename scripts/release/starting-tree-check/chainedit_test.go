package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sampleOwner = "\nmodule \"trust\" {\n  owner         = \"someone\"\n  owner_id      = \"1\"\n  repository    = \"source-repo\"\n  repository_id = \"2\"\n}\n"

const otherOwner = "\nmodule \"other\" {\n  owner         = \"someone\"\n  owner_id      = \"1\"\n  repository    = \"service-repo\"\n  repository_id = \"3\"\n}\n"

// chainSample は、sample の木に、利用者ごとに違う値を足したものです。
func chainSample(t *testing.T, starting bool) tree {
	t.Helper()

	out := sample(t, starting)
	out[identityFile] += sampleOwner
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
		assert.Equal(t, values{owner: [4]string{"someone", "1", "source-repo", "2"}, detectors: []string{sampleDetector}, regions: []string{"us-east-1"}}, origin)
		assert.Equal(t, values{owner: exampleOwner, detectors: []string{"00000000000000000000000000000001"}, regions: []string{"us-east-1"}}, user)
	})

	for name, broken := range map[string]func(tree) tree{
		"管理のリポジトリの値が無い":  func(in tree) tree { return swap(t, in, identityFile, "repository_id", "repository_no") },
		"宣言を読めない":        func(in tree) tree { return swap(t, in, policyDeclFile, "{", "") },
		"detector が無い":   func(in tree) tree { return swap(t, in, policyDeclFile, `"source_arns"`, `"other_arns"`) },
		"detector の形が違う": func(in tree) tree { return swap(t, in, policyDeclFile, "detector/"+sampleDetector, "detector/x") },
	} {
		t.Run(name+"木は errChain", func(t *testing.T) {
			t.Parallel()

			_, _, err := valuesOf(broken(chainSample(t, false)))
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

	t.Run("指定しない種類の値は替えない", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, src, origin.to(user, false, false)(src))
		assert.Contains(t, origin.to(user, true, false)(src), sampleDetector)
		assert.Contains(t, origin.to(user, false, true)(src), "source-repo")
	})
}

func Test_values_remains(t *testing.T) {
	t.Parallel()

	files := chainSample(t, false)
	origin, user, err := valuesOf(files)
	require.NoError(t, err)

	t.Run("替えた後に残る値を、ファイルごとに名指す", func(t *testing.T) {
		t.Parallel()

		got := strings.Join(origin.remains(files, true, true), "\n")
		assert.Contains(t, got, identityFile+" に、元の完成の木の値が在ります: source-repo")
		assert.Contains(t, got, vaultMain+" に、元の完成の木の値が在ります: "+sampleDetector)
		assert.Contains(t, got, policyDeclFile+" に、元の完成の木の値が在ります: "+sampleDetector)
	})

	t.Run("替える前の種類と、無い値は名指さない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, origin.remains(files, false, false))
		assert.Empty(t, user.remains(files, true, true))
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

func Test_chain_apply(t *testing.T) {
	t.Parallel()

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
			assert.True(t, strings.HasSuffix((*calls)[0], tc.want), (*calls)[0])
		})
	}

	marks := tree{
		ownersFile:       "# @someone\na @someone @other\n",
		identityFile:     sampleOwner,
		policyDeclFile:   "{\"a\": 1,\n \"creating\": {\n \"reason\": \"x\"}}",
		branchesFile:     `{"env": "dev", "bringing_up": true}`,
		environmentsFile: `{"name": "dev-plan", "bringing_up_reviewers": ["repository-owner"]}`,
	}

	for op, want := range map[string][2]string{
		opOwners:    {ownersFile, "# @someone\na @example-owner @example-owner\n"},
		opCreating:  {policyDeclFile, `{"a": 1}`},
		opMark:      {branchesFile, `{"env": "dev"}`},
		opApprovers: {environmentsFile, `{"name": "dev-plan"}`},
	} {
		t.Run(op+"は、そこだけを直し、直す所が無ければ errChain", func(t *testing.T) {
			t.Parallel()

			c, _ := making(t, marks)
			require.NoError(t, c.apply(chainStep{env: "dev", op: op}))

			got, err := os.ReadFile(filepath.Join(c.dir, want[0]))
			require.NoError(t, err)
			assert.Equal(t, want[1], string(got))

			c, calls := making(t, tree{want[0]: "{}"})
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
