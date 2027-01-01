package main

import (
	"bytes"
	_ "embed"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	//go:embed testdata/complete-main.txt
	completeMain string
	//go:embed testdata/staged-main.txt
	stagedMainText string
	//go:embed testdata/complete-runs.txt
	completeRuns string
	//go:embed testdata/sample-runs.txt
	sampleRuns string
	//go:embed testdata/complete-input.txt
	completeInput string
)

const (
	devRoot     = "env/dev/identity"
	devGate     = workflowDir + "deploy-gate-dev.yaml"
	nowIdentity = "module \"deployment_identity\" {\n  github = {\n    owner = \"now\"\n  }\n}\n"
	importsText = "variable \"import_bootstrap\" {\n  default = false\n}\n"
)

// declarationsOf は、admin と、names の env の行を持つ7つの宣言です。
func declarationsOf(names ...string) tree {
	var checks, mocks, drift, needs, gate, makes, channels, egress []string

	for _, n := range append([]string{"admin"}, names...) {
		upper := strings.ToUpper(n)
		checks = append(checks, `{"name": "terraform-plan-`+n+`"}`)
		mocks = append(mocks, `"env-`+n+`-identity": {"dir": "env/`+n+`/identity"}`)
		drift = append(drift, "  drift-"+n+"-identity:\n    runs-on: x\n")
		needs = append(needs, "drift-"+n+"-identity")
		gate = append(gate, "  call-terraform-plan-"+n+":\n    uses: ./x\n")
		makes = append(makes, "POLICY_NAMESPACES_"+upper+"_IDENTITY := a\n.PHONY: ci-plan-"+n+"-identity ## x\nci-plan-"+n+"-identity:\n\t@x\n\n")
		channels = append(channels, "\"job:terraform-apply-"+n+".yaml:apply\" = \"c\"\n")
		egress = append(egress, "[root.\"env/"+n+"\"]\njobs = []\n", "[job.\"terraform-apply-"+n+".yaml:apply\"]\nclasses = []\n")
	}

	return tree{
		checksFile:     `{"checks": [` + strings.Join(checks, ",") + `]}`,
		policyDeclFile: `{"policy_plan": {"env_mock_roots": {` + strings.Join(mocks, ",") + `}}}`,
		driftFile:      "on: {}\njobs:\n" + strings.Join(drift, "") + "  report:\n    needs: [" + strings.Join(needs, ", ") + "]\n",
		planGateFile:   "on: {}\njobs:\n" + strings.Join(gate, ""),
		makeFile:       strings.Join(makes, ""),
		channelsFile:   "[channels]\n" + strings.Join(channels, ""),
		egressFile:     strings.Join(egress, ""),
	}
}

// placedTrees は、dev の段3 の、完成の木・直前の木・直後の木です。
func placedTrees() (complete, before, after tree) {
	complete = declarationsOf("dev", "stg")
	maps.Copy(complete, tree{
		devRoot + "/main.tf": completeMain, devRoot + "/imports.tf": importsText, devRoot + "/versions.tf": "terraform {}\n",
		devRoot + identityTest: completeRuns, devRoot + identityInput: completeInput, "env/dev/main.tf": "locals {}\n",
		"env/security/identity" + identityTest: sampleRuns, identityFile: nowIdentity,
	})

	for _, k := range goneWorkflows {
		complete[workflowDir+k+"-dev.yaml"] = "on: {}\n"
	}

	before = declarationsOf()
	before[identityFile], before[devGate], before["README.md"] = nowIdentity, "placeholder\n", "x\n"

	after = maps.Clone(before)
	maps.Copy(after, declarationsOf("dev"))

	for f, body := range complete {
		if strings.HasPrefix(f, "env/dev/") || strings.HasSuffix(f, "-dev.yaml") {
			after[f] = body
		}
	}

	after[devRoot+"/main.tf"] = stagedMainText
	after[devRoot+"/imports.tf"] = strings.Replace(importsText, "false", "true", 1)
	after[devRoot+identityTest], _, _ = strings.Cut(completeRuns, "# 数。")
	after[devRoot+identityTest] += strings.Replace(sampleRuns, "security", "dev", 1)
	after[devRoot+identityInput], _, _ = strings.Cut(completeInput, "\noverride_resource {\n  target          =")

	return complete, before, after
}

func Test_placedFiles(t *testing.T) {
	t.Parallel()

	got := placedFiles(tree{"env/dev/main.tf": "", "env/dev/identity/main.tf": "", "env/dev2/main.tf": "", "README.md": ""}, "dev", devGate)

	want := []string{"env/dev/main.tf", "env/dev/identity/main.tf"}
	for _, k := range goneWorkflows {
		want = append(want, workflowDir+k+"-dev.yaml")
	}

	require.Contains(t, want, devGate)
	assert.ElementsMatch(t, slices.DeleteFunc(want, func(f string) bool { return f == devGate }), got)
}

func Test_placedDifferences(t *testing.T) {
	t.Parallel()

	complete, before, after := placedTrees()

	t.Run("足したものが完成の木と、ほかが直前の木と同じなら、所見は無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, placedDifferences(complete, before, after, "dev"))
	})

	t.Run("足すファイルのどれを1つ抜いても、書き換えても、名指して落ちる", func(t *testing.T) {
		t.Parallel()

		for f := range after {
			if _, was := before[f]; was {
				continue
			}

			assert.Contains(t, joined(placedDifferences(complete, before, without(after, f), "dev")), f)

			wrong := maps.Clone(after)
			wrong[f] += "# 余分\n"
			assert.Contains(t, joined(placedDifferences(complete, before, wrong, "dev")), f)
		}
	})

	t.Run("宣言の dev の行のどれを抜いても落ちる", func(t *testing.T) {
		t.Parallel()

		for _, f := range placedChanged {
			wrong := maps.Clone(after)
			wrong[f] = before[f]
			assert.Contains(t, joined(placedDifferences(complete, before, wrong, "dev")), f)
		}
	})

	for name, c := range map[string]struct {
		change func(tree)
		want   string
	}{
		"信頼するリポジトリが完成の木のもの": {func(f tree) { f[devRoot+"/main.tf"] = strings.Replace(stagedMainText, "now", "old", 1) }, "段3 の形と違います"},
		"払い出しを止めていない":       {func(f tree) { f[devRoot+"/main.tf"] = completeMain }, "段3 の形と違います"},
		"関わりのないファイルが変わった":   {func(f tree) { f["README.md"] = "y\n" }, "README.md"},
		"消えたファイルが在る":        {func(f tree) { delete(f, "README.md") }, "README.md"},
		"置いていない env の行も足した": {func(f tree) { maps.Copy(f, declarationsOf("dev", "stg")) }, "余る"},
		"検査が仮の形のまま":         {func(f tree) { f[devGate] = "placeholder\n" }, devGate},
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()

			wrong := maps.Clone(after)
			c.change(wrong)
			assert.Contains(t, joined(placedDifferences(complete, before, wrong, "dev")), c.want)
		})
	}

	t.Run("log-archive では、必須の検査の宣言も照らす", func(t *testing.T) {
		t.Parallel()

		still := tree{releaseFile: `{"usecases": {"ops-ledger": {"packages": ["p"]}}, "excluded_usecases": {}, "excluded_packages": {}}`}
		assert.Contains(t, joined(placedDifferences(tree{}, still, still, logArchive)), "excluded_usecases に ops-ledger がありません")
		assert.NotContains(t, joined(placedDifferences(tree{}, still, still, "dev")), "excluded_usecases")
	})

	t.Run("作り直しだけが変えるファイルは、変わってよい", func(t *testing.T) {
		t.Parallel()

		was, is := maps.Clone(before), maps.Clone(after)
		for _, f := range placedRegenerated {
			was[f], is[f] = "1", "2"
		}

		assert.Empty(t, placedDifferences(complete, was, is, "dev"))
	})
}

func Test_runPlaced(t *testing.T) {
	t.Parallel()

	t.Run("完成の木でない commit を渡せば errStage", func(t *testing.T) {
		t.Parallel()

		dir := commitTree(t, sample(t, true))
		id, err := command(t.Context(), dir, "git", "rev-parse", "HEAD")
		require.NoError(t, err)

		id = strings.TrimSpace(id)
		require.ErrorIs(t, run([]string{"placed", "-env", "dev", "-base", id, "-before", id}, dir, under(t.Context()), &bytes.Buffer{}), errStage)
	})

	for name, args := range map[string][]string{
		"env が無い":          {"placed", "-base", sampleID, "-before", sampleID},
		"管理アカウント":          {"placed", "-env", "admin", "-base", sampleID, "-before", sampleID},
		"直前の木が無い":          {"placed", "-env", "dev", "-base", sampleID},
		"完成の木が commit でない": {"placed", "-env", "dev", "-base", "HEAD", "-before", sampleID},
		"ほかの命令に env":       {"check", "-env", "dev"},
	} {
		t.Run(name+"なら errUsage", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(args, ".", under(t.Context()), &bytes.Buffer{}), errUsage)
		})
	}
}

func Test_placedRoot(t *testing.T) {
	t.Parallel()

	complete, _, after := placedTrees()
	assert.Empty(t, placedRoot(complete, after, "dev"))
	assert.Contains(t, joined(placedRoot(complete, swap(t, after, devRoot+"/imports.tf", "true", "false"), "dev")), "imports.tf")
	assert.Contains(t, joined(placedRoot(swap(t, complete, devRoot+"/main.tf", "service_state_keys", "other"), after, "dev")), "読めません")
}

func Test_ownRootFindings(t *testing.T) {
	t.Parallel()

	assert.Empty(t, ownRootFindings(stagedMainText, "dev"))
	assert.Len(t, ownRootFindings(stagedMainText, "stg"), 3)
	assert.Empty(t, ownRootFindings(strings.ReplaceAll(stagedMainText, `env               = "dev"`, "env = local.env"), "dev"))
	assert.Contains(t, joined(ownRootFindings(strings.Replace(stagedMainText, `env = "dev"`, `env = "stg"`, 1), "dev")), "local.env")
	assert.Contains(t, joined(ownRootFindings(strings.Replace(stagedMainText, "= local.ops_ledger_key_lookup", "= true", 1), "dev")), "ops_ledger_key_lookup")
}

func Test_stagedMain(t *testing.T) {
	t.Parallel()

	got, err := stagedMain(completeMain, nowIdentity, "dev")
	require.NoError(t, err)
	assert.Empty(t, differingLine(stagedMainText, got))

	got, err = stagedMain(completeMain, nowIdentity, "log-archive")
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(completeMain, "\"old\"", "\"now\"", 1), got)

	// 道具は local を解いて写す。
	got, err = stagedMain(completeMain, "locals {\n  repo = { owner = \"now\" }\n}\nmodule \"deployment_identity\" {\n  github = local.repo\n}\n", "dev")
	require.NoError(t, err)
	assert.Contains(t, got, `{ owner = "now" }`)

	_, err = stagedMain(completeMain, "locals {}\n", "dev")
	require.ErrorIs(t, err, errHCL)
}

func Test_argument(t *testing.T) {
	t.Parallel()

	got, err := argument("module \"a\" {\n  x = [1]\n}\n", "module.a", "x")
	require.NoError(t, err)
	assert.Equal(t, "[1]", got)

	for _, src := range []string{"", "module \"a\" {}\n", "module \"a\" {\n  x = 1\n}\nmodule \"a\" {\n  x = 1\n}\n", "a {"} {
		_, err := argument(src, "module.a", "x")
		require.ErrorIs(t, err, errHCL, src)
	}
}

func Test_rewrite(t *testing.T) {
	t.Parallel()

	const src = "locals {\n  a = 1\n  b = 2\n}\nmodule \"m\" {\n  a = 3\n}\n"

	got, err := rewrite(src, map[string]string{"locals a": "9", "locals b": "", "module.m a": "8"})
	require.NoError(t, err)
	assert.Equal(t, "locals {\n  a = 9\n  \n}\nmodule \"m\" {\n  a = 8\n}\n", got)

	for _, at := range []string{"locals z", "module.n a"} {
		_, err := rewrite(src, map[string]string{at: "1"})
		require.ErrorIs(t, err, errHCL, at)
	}

	_, err = rewrite("a {", nil)
	require.ErrorIs(t, err, errHCL)
}

func Test_withoutBlocks(t *testing.T) {
	t.Parallel()

	const src = "a {\n  x = 1\n}\n\n# 注\nb {\n  y {\n  }\n}\n\nc {\n  z = 1\n}\n"

	got, err := withoutBlocks(src, []string{"b", "c"}, "new\n")
	require.NoError(t, err)
	assert.Equal(t, "a {\n  x = 1\n}\n\nnew\n\n", got)

	_, err = withoutBlocks(src, []string{"z"}, "")
	require.ErrorIs(t, err, errHCL)
	_, err = withoutBlocks(src+src, []string{"b"}, "")
	require.ErrorIs(t, err, errHCL)
}

func Test_stagedTest(t *testing.T) {
	t.Parallel()

	got, err := stagedTest(completeRuns, sampleRuns, "dev")
	require.NoError(t, err)
	assert.Contains(t, got, "dev に在ります。")
	assert.NotContains(t, got, "service_provisioning_counts")
	assert.NotContains(t, got, "service_handoff_value")

	got, err = stagedTest(completeRuns, "", "security")
	require.NoError(t, err)
	assert.Equal(t, completeRuns, got)

	_, err = stagedTest(completeRuns, "", "dev")
	require.ErrorIs(t, err, errHCL)
}

func Test_stagedInput(t *testing.T) {
	t.Parallel()

	got, err := stagedInput(completeInput, "dev")
	require.NoError(t, err)
	assert.Contains(t, got, "aws_iam_policy.other")
	assert.NotContains(t, got, "service_read")

	got, err = stagedInput("x", "security")
	require.NoError(t, err)
	assert.Equal(t, "x", got)

	_, err = stagedInput("x", "dev")
	require.ErrorIs(t, err, errHCL)
}

func Test_differingLine(t *testing.T) {
	t.Parallel()

	assert.Empty(t, differingLine("a  = 1\n\nb\n", "a = 1\nb\n\n"))
	assert.Equal(t, "足りない行: b", differingLine("a\nb\n", "a\n"))
	assert.Equal(t, "余る行: b", differingLine("a\n", "a\nb\n"))
	assert.Equal(t, "在るべき行: a / 在る行: c", differingLine("a\n", "c\n"))
	assert.Equal(t, "余る行: a = \"<ID>\"", differingLine("", "a = \"000000000000\"\n"), "ID を出さない")
}

func Test_rawDifference(t *testing.T) {
	t.Parallel()

	assert.Empty(t, rawDifference("a\n", "a\n"))
	assert.Equal(t, "余る行: 000000000000", rawDifference("", "000000000000\n"))
}

func Test_placedItems(t *testing.T) {
	t.Parallel()

	complete, before, after := declarationsOf("dev", "stg"), declarationsOf(), declarationsOf("dev")

	for _, f := range placedChanged {
		t.Run(f, func(t *testing.T) {
			t.Parallel()

			assert.Empty(t, placedItems(f, complete[f], before[f], after[f], "dev"))
			assert.NotEmpty(t, placedItems(f, complete[f], before[f], before[f], "dev"))
			assert.NotEmpty(t, placedItems(f, complete[f], before[f], complete[f], "dev"))
			assert.NotEmpty(t, placedItems(f, before[f], before[f], before[f], "dev"), "完成の木に dev の項目が無い")
		})
	}

	t.Run("完成の木と同じ型の表は余ってよく、違えば落ちる", func(t *testing.T) {
		t.Parallel()

		const table = "[type.aws_x_]\nhosts = [\"a\"]\n"

		assert.Empty(t, placedItems(egressFile, complete[egressFile]+table, before[egressFile], after[egressFile]+table, "dev"))
		assert.NotEmpty(t, placedItems(egressFile, complete[egressFile]+table, before[egressFile], after[egressFile]+strings.Replace(table, "a\"", "b\"", 1), "dev"))
	})

	t.Run("読めなければ落ちる", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, joined(placedItems(checksFile, complete[checksFile], before[checksFile], "{", "dev")), "読めません")
	})
}

func Test_namesEnv(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{
		"env-dev-identity": true, "Policy の一覧 DEV_IDENTITY": true, "root.env/dev": true, "job drift-dev-identity": true, "terraform-apply-dev.yaml:apply": true,
		"develop": false, "job device": false, "env-stg-identity": false,
	} {
		assert.Equal(t, want, namesEnv(name, "dev"), name)
	}

	assert.True(t, namesEnv("Policy の一覧 LOG_ARCHIVE_IDENTITY", "log-archive"))
}

func Test_itemsOf(t *testing.T) {
	t.Parallel()

	for _, f := range placedChanged {
		got, err := itemsOf(f, declarationsOf("dev")[f])
		require.NoError(t, err, f)
		assert.True(t, slices.ContainsFunc(slices.Collect(maps.Keys(got)), func(n string) bool { return namesEnv(n, "dev") }), f)
	}

	_, err := itemsOf("README.md", "")
	require.Error(t, err)
}

func Test_jsonItems(t *testing.T) {
	t.Parallel()

	got, err := jsonItems(`{"a": {"rows": [{"name": "x", "v": 1}], "b": 2}}`, []string{"a", "rows"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"x": `{"name":"x","v":1}`, "rest": `{"a":{"b":2}}`}, got)

	for _, src := range []string{"{", `{"b": 1}`, `{"a": {"rows": [{}]}}`, `{"a": {"rows": [{"name": "x"}, {"name": "x"}]}}`} {
		_, err := jsonItems(src, []string{"a", "rows"})
		require.Error(t, err, src)
	}
}

func Test_jobItems(t *testing.T) {
	t.Parallel()

	got, err := jobItems("on:\n  push:\n    paths: [a]\njobs:\n  a:\n    x: 1\n  b:\n    needs: [a]\n")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"rest": "\"on\":\n    push: {}\n", "job a": "x: 1\n", "job b": "{}\n", "job b の needs a": "true\n"}, got)

	for _, src := range []string{"{", "on: {}\n"} {
		_, err := jobItems(src)
		require.Error(t, err, src)
	}
}

func Test_makeItems(t *testing.T) {
	t.Parallel()

	got := makeItems("# 頭\nPOLICY_NAMESPACES_DEV_IDENTITY := a\n\n.PHONY: ci-plan-dev ## x\nci-plan-dev:\n\t@y\n\nz:\n")
	assert.Equal(t, map[string]string{"rest": "# 頭\nz:\n", "Policy の一覧 DEV_IDENTITY": "POLICY_NAMESPACES_DEV_IDENTITY := a\n", "ci-plan-dev": ".PHONY: ci-plan-dev ## x\nci-plan-dev:\n\t@y\n"}, got)
}

func Test_channelItems(t *testing.T) {
	t.Parallel()
	assert.Equal(t, map[string]string{"rest": "[channels]\n", "a.yaml:b": "\"job:a.yaml:b\" = \"c\"\n"}, channelItems("[channels]\n\"job:a.yaml:b\" = \"c\"\n"))
}
