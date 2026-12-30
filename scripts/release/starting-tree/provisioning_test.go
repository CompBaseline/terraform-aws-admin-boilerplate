package main

import (
	_ "embed"
	"maps"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	//go:embed testdata/provisioned-main.txt
	provisionedMain string
	//go:embed testdata/withheld-main.txt
	withheldMain string
	//go:embed testdata/provisioned-runs.txt
	provisionedTest string
	//go:embed testdata/not-provisioned-runs.txt
	notProvisionedTest string
	//go:embed testdata/provisioned-input.txt
	provisionedInput string
)

func provisionedRoot() rootFiles {
	return rootFiles{rootMain: provisionedMain, rootImportsTest: provisionedTest, rootPolicyInput: provisionedInput}
}

func absentText(t *testing.T) string {
	t.Helper()

	got, err := absentRun(notProvisionedTest, "security", "dev")
	require.NoError(t, err)

	return got
}

func withheldRoot(t *testing.T) rootFiles {
	t.Helper()

	got, err := withhold(provisionedRoot(), absentText(t), "dev")
	require.NoError(t, err)

	return got
}

func Test_provisions(t *testing.T) {
	t.Parallel()

	for env, want := range map[string]bool{"log-archive": false, "security": false, "dev": true, "stg": true, "prd": true, "admin": false} {
		assert.Equal(t, want, provisions(env), env)
	}
}

func Test_withhold(t *testing.T) {
	t.Parallel()

	t.Run("払い出しの項目と run と override だけを外し、無いことを見る run を置く", func(t *testing.T) {
		t.Parallel()

		got := withheldRoot(t)
		assert.Equal(t, withheldMain, got[rootMain])
		assert.Equal(t, "run \"first\" {\n  command = plan\n}\n\n"+absentText(t)+"\nrun \"last\" {\n  command = plan\n}\n", got[rootImportsTest])
		assert.NotContains(t, got[rootPolicyInput], "service_read")
		assert.Contains(t, got[rootPolicyInput], "aws_iam_policy.a")
	})

	t.Run("払い出さない env は変えず、その形でなければ errShape", func(t *testing.T) {
		t.Parallel()

		off := withheldRoot(t)
		got, err := withhold(off, "", "security")
		require.NoError(t, err)
		assert.Equal(t, off, got)

		_, err = withhold(provisionedRoot(), "", "security")
		require.ErrorIs(t, err, errShape)
	})

	for file, from := range map[string]string{rootMain: "provision_service = true", rootImportsTest: "service_handoff_value", rootPolicyInput: "service_read"} {
		t.Run(file+" が知らない形なら errShape", func(t *testing.T) {
			t.Parallel()

			files := provisionedRoot()
			files[file] = strings.Replace(files[file], from, "other = 1", 1)

			_, err := withhold(files, absentText(t), "dev")
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("local を別の所でも使っていれば、外した後に残るので errShape", func(t *testing.T) {
		t.Parallel()

		files := provisionedRoot()
		files[rootMain] += "\noutput \"x\" {\n  value = local.service_state_keys\n}\n"

		_, err := withhold(files, absentText(t), "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_reprovision(t *testing.T) {
	t.Parallel()

	t.Run("外したものを、元の位置へ戻す", func(t *testing.T) {
		t.Parallel()

		got, err := reprovision(withheldRoot(t), provisionedRoot(), absentText(t))
		require.NoError(t, err)
		assert.Equal(t, provisionedRoot(), got)
	})

	t.Run("人が足した行は残す", func(t *testing.T) {
		t.Parallel()

		now := withheldRoot(t)
		now[rootMain] += "\nlocals {\n  mine = 1\n}\n"

		got, err := reprovision(now, provisionedRoot(), absentText(t))
		require.NoError(t, err)
		assert.Equal(t, provisionedMain+"\nlocals {\n  mine = 1\n}\n", got[rootMain])
	})

	t.Run("既に払い出している root は errShape", func(t *testing.T) {
		t.Parallel()

		_, err := reprovision(provisionedRoot(), provisionedRoot(), absentText(t))
		require.ErrorIs(t, err, errShape)
	})
}

func Test_withheld(t *testing.T) {
	t.Parallel()

	require.NoError(t, withheld(withheldRoot(t)))

	for name, change := range map[string]func(rootFiles){
		"項目が1つ残る":    func(f rootFiles) { f[rootMain] = strings.Replace(f[rootMain], "= false", "= true", 1) },
		"参照が残る":      func(f rootFiles) { f[rootMain] += "\nlocals {\n  x = module.a.service_role_arns\n}\n" },
		"無いことを見ない":   func(f rootFiles) { f[rootImportsTest] = strings.Replace(f[rootImportsTest], notProvisioned, "x", 1) },
		"中身を見る run":  func(f rootFiles) { f[rootImportsTest] += "\nrun \"service_handoff_value\" {}\n" },
		"override":   func(f rootFiles) { f[rootPolicyInput] = provisionedInput },
		"module が無い": func(f rootFiles) { f[rootMain] = "locals {}\n" },
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			files := maps.Clone(withheldRoot(t))
			change(files)
			require.ErrorIs(t, withheld(files), errShape)
		})
	}

	for _, file := range []string{rootMain, rootImportsTest, rootPolicyInput} {
		files := withheldRoot(t)
		files[file] = "a {"
		require.Error(t, withheld(files), file)
	}
}

func Test_provisionedAttr_String(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "module.state_backend の service", provisionedAttr{module: stateBackend, name: "service"}.String())
	assert.Equal(t, "local.service_state_keys", provisionedAttr{name: "service_state_keys"}.String())
}

func Test_rootSource_holder(t *testing.T) {
	t.Parallel()

	r, err := readSource(withheldMain)
	require.NoError(t, err)

	for _, p := range provisionedAttrs {
		body, err := r.holder(p)
		require.NoError(t, err, p.String())
		assert.NotEmpty(t, body.Attributes, p.String())
	}

	empty, err := readSource("")
	require.NoError(t, err)

	for _, p := range provisionedAttrs {
		_, err := empty.holder(p)
		require.ErrorIs(t, err, errShape, p.String())
	}
}

func Test_withholdMain(t *testing.T) {
	t.Parallel()

	got, err := withholdMain(provisionedMain)
	require.NoError(t, err)
	assert.Equal(t, withheldMain, got)

	for _, gone := range []string{"  service_state_keys = [\"service\"]\n", "  service_state_key_arn = module.state_backend.service_state_key_arn\n", "  provision_service = true\n"} {
		_, err := withholdMain(strings.Replace(provisionedMain, gone, "", 1))
		require.ErrorIs(t, err, errShape, gone)
	}
}

func Test_restoreMain(t *testing.T) {
	t.Parallel()

	got, err := restoreMain(withheldMain, provisionedMain)
	require.NoError(t, err)
	assert.Equal(t, provisionedMain, got)

	_, err = restoreMain(withheldMain, strings.Replace(provisionedMain, "  service_state_keys = [\"service\"]\n", "", 1))
	require.ErrorIs(t, err, errShape)
}

func Test_attrSlot(t *testing.T) {
	t.Parallel()

	const complete = "locals {\n  a = 1\n  b = 2\n  c = 3\n}\n"

	from, err := readSource(complete)
	require.NoError(t, err)

	origin := from.body.Blocks[0].Body

	for name, c := range map[string]struct{ src, add, want string }{
		"直前の項目の後":       {"locals {\n  a = 1\n  c = 3\n}\n", "b", "locals {\n  a = 1\n"},
		"直前が無ければさらに前の後": {"locals {\n  a = 1\n  x = 9\n}\n", "c", "locals {\n  a = 1\n"},
		"前に何も無ければ最初の行":  {"locals {\n  c = 3\n}\n", "a", "locals {\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			r, err := readSource(c.src)
			require.NoError(t, err)

			at, err := attrSlot(c.src, r.body.Blocks[0].Body, origin, origin.Attributes[c.add])
			require.NoError(t, err)
			assert.Equal(t, c.want, c.src[:at])
		})
	}

	t.Run("空の block なら errShape", func(t *testing.T) {
		t.Parallel()

		r, err := readSource("locals {}\n")
		require.NoError(t, err)

		_, err = attrSlot("locals {}\n", r.body.Blocks[0].Body, origin, origin.Attributes["a"])
		require.ErrorIs(t, err, errShape)
	})
}

func Test_attrLines(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]string{
		"locals {\n  a = 1\n  b = {\n    c = 1\n  } # 注\n  d = 1\n}\n": "  b = {\n    c = 1\n  } # 注\n",
		"locals {\n  b = 1\n}": "  b = 1\n",
	} {
		r, err := readSource(src)
		require.NoError(t, err)

		start, end := attrLines(src, r.body.Blocks[0].Body.Attributes["b"])
		assert.Equal(t, want, src[start:end])
	}
}

func Test_withholdRuns(t *testing.T) {
	t.Parallel()

	got, err := withholdRuns(provisionedTest, "# 置いた\n")
	require.NoError(t, err)
	assert.Equal(t, "run \"first\" {\n  command = plan\n}\n\n# 置いた\n\nrun \"last\" {\n  command = plan\n}\n", got)

	_, err = withholdRuns(notProvisionedTest, "x")
	require.ErrorIs(t, err, errShape)
}

func Test_restoreRuns(t *testing.T) {
	t.Parallel()

	absent := absentText(t)
	off, err := withholdRuns(provisionedTest, absent)
	require.NoError(t, err)

	got, err := restoreRuns(off, provisionedTest, absent)
	require.NoError(t, err)
	assert.Equal(t, provisionedTest, got)

	for name, c := range map[string][2]string{
		"置いた run が変わっている":     {strings.Replace(off, "= true", "= false", 1), provisionedTest},
		"置いた run が無い":         {provisionedTest, provisionedTest},
		"完成の木に、中身を見る run が無い": {off, notProvisionedTest},
	} {
		_, err := restoreRuns(c[0], c[1], absent)
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_restoreOverride(t *testing.T) {
	t.Parallel()

	off, err := dropBlocks(provisionedInput, []block{provisionedOverride})
	require.NoError(t, err)

	got, err := restoreOverride(off, provisionedInput)
	require.NoError(t, err)
	assert.Equal(t, provisionedInput, got)

	_, first, _ := strings.Cut(provisionedInput, "\n\n")

	for name, c := range map[string][2]string{
		"前の block が無い":       {off, first},
		"前の block が消えている":    {"run \"input\" {}\n", provisionedInput},
		"完成の木に override が無い": {off, off},
	} {
		_, err := restoreOverride(c[0], c[1])
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_blockLines(t *testing.T) {
	t.Parallel()

	start, end, err := blockLines(provisionedTest, provisionedRuns[0])
	require.NoError(t, err)
	assert.Equal(t, "# 払い出しの数。\n# 2行目。\nrun \"service_provisioning_counts\" {\n  command = plan\n}\n", provisionedTest[start:end])

	const only = "# 頭\nrun \"service_provisioning_counts\" {}"

	start, end, err = blockLines(only, provisionedRuns[0])
	require.NoError(t, err)
	assert.Equal(t, only, only[start:end])

	_, _, err = blockLines("", provisionedRuns[0])
	require.ErrorIs(t, err, errShape)
}

func Test_blockText(t *testing.T) {
	t.Parallel()

	got, err := blockText(provisionedTest, provisionedRuns[1])
	require.NoError(t, err)
	assert.Equal(t, "# 引き渡しの値。\nrun \"service_handoff_value\" {\n  command = plan\n}\n", got)

	_, err = blockText("a {", provisionedRuns[1])
	require.Error(t, err)
}

func Test_replaceBlock(t *testing.T) {
	t.Parallel()

	got, err := replaceBlock("a {}\n# 注\nrun \"service_handoff_value\" {}\nb {}\n", provisionedRuns[1], "c {}\n")
	require.NoError(t, err)
	assert.Equal(t, "a {}\nc {}\nb {}\n", got)

	_, err = replaceBlock("a {}\n", provisionedRuns[1], "")
	require.ErrorIs(t, err, errShape)
}

func Test_absentRun(t *testing.T) {
	t.Parallel()

	got := absentText(t)
	assert.True(t, strings.HasPrefix(got, "# 払い出しが無い。\nrun \"no_service_provisioning\" {\n"))
	assert.Contains(t, got, "dev に、払い出しがあります。")
	assert.NotContains(t, got, "security")

	for name, src := range map[string]string{
		"run が無い":      provisionedTest,
		"env の名前が無い":   strings.Replace(notProvisionedTest, "security", "x", 1),
		"env の名前が2つ在る": strings.Replace(notProvisionedTest, "security", "security security", 1),
	} {
		_, err := absentRun(src, "security", "dev")
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_codeTokens(t *testing.T) {
	t.Parallel()

	got, err := codeTokens("# 注\na = 1\n")
	require.NoError(t, err)
	assert.Len(t, got, 3)

	_, err = codeTokens("output \"x\" {\n  value = = 1\n}\n")
	require.ErrorIs(t, err, errShape)
}

func Test_provisionedNamesIn(t *testing.T) {
	t.Parallel()

	got, err := provisionedNamesIn(`# local.service_state_keys は注釈
output "service_role_arns" {
  value = [(module.deployment_identity).service_handoff, module.state_backend.service_bucket_names["x"], "${local.service_state_keys}"]
}
output "b" {
  value = [module.state_backend.state_key_arn, "service_role_arns", local.break_glass_arn]
}
`)
	require.NoError(t, err)
	assert.Equal(t, []string{"service_handoff", "service_bucket_names", "service_state_keys"}, got)
}

// 名前は手で並べるので、module に払い出しの出力が増えたら、ここで足りないことが分かる。
func Test_provisionedNames(t *testing.T) {
	t.Parallel()

	for _, name := range []string{stateBackend, deploymentIdentity} {
		body, err := os.ReadFile("../../../usecases/" + strings.ReplaceAll(name, "_", "-") + "/outputs.tf")
		require.NoError(t, err)

		for _, m := range regexp.MustCompile(`(?m)^output "(service_[^"]*)"`).FindAllStringSubmatch(string(body), -1) {
			assert.Contains(t, provisionedNames, m[1], name)
		}
	}
}
