package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_compare(t *testing.T) {
	t.Parallel()

	t.Run("一覧どおりの差に所見は無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, compare(sample(t, false), sample(t, true), sampleID, false))
		assert.Empty(t, compare(sample(t, false), sample(t, true), sampleID, true))
	})

	for name, c := range map[string]struct {
		change func(*testing.T, tree) tree
		want   string
	}{
		"残す検査の paths を狭めた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, checksFile, "scripts/**", "scripts/a/**")
		}, checksFile + ": 書いてよい変更のほか"},
		"残す検査を1つ余分に外した": {func(t *testing.T, s tree) tree { t.Helper(); return swap(t, s, checksFile, `"go-test"`, `"other"`) }, checksFile},
		"usecase を変えた": {func(_ *testing.T, s tree) tree {
			s["usecases/finops/main.tf"] = "y\n"

			return s
		}, "usecases/finops/main.tf: 変わってよいファイルの一覧にありません"},
		"ファイルを1つ余分に消した": {func(_ *testing.T, s tree) tree { return without(s, "README.md") }, "消えるファイル: 一覧に無い README.md が在ります"},
		"消すファイルを残した": {func(_ *testing.T, s tree) tree {
			s["env/dev/main.tf"] = ""

			return s
		}, "消えるファイル: env/dev/main.tf がありません"},
		"ファイルを足した": {func(_ *testing.T, s tree) tree {
			s["new"] = ""

			return s
		}, "足されるファイル: 一覧に無い new が在ります"},
		"記録を足さなかった": {func(_ *testing.T, s tree) tree { return without(s, recordFile) }, "足されるファイル: " + recordFile + " がありません"},
		"残すテストの assert を変えた": {func(t *testing.T, s tree) tree {
			t.Helper()

			return swap(t, s, "env/admin/tests/wiring.tftest.hcl", "condition = true", "condition = false")
		}, "env/admin/tests/wiring.tftest.hcl: 残るブロックの中身か順が変わっています"},
		"残すテストの run を消した": {func(_ *testing.T, s tree) tree {
			s["env/admin/tests/wiring.tftest.hcl"] = ""

			return s
		}, "env/admin/tests/wiring.tftest.hcl: 残るブロック"},
		"Policy の宣言のほかの値を変えた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, policyDeclFile, `"other": 1`, `"other": 2`)
		}, policyDeclFile + ": 書いてよい変更のほかに、値が変わっています（policy_plan.other）"},
		"残す job の中身を変えた": {func(t *testing.T, s tree) tree {
			t.Helper()
			return swap(t, s, planGateFile, `"runs-on": "x"`, `"runs-on": "y"`)
		}, planGateFile + ": 消える job のほか"},
		"残す target を消した": {func(t *testing.T, s tree) tree { t.Helper(); return swap(t, s, makeFile, "ci-opsplan-admin:\n", "") }, makeFile},
		"残す root の job を減らした": {func(t *testing.T, s tree) tree {
			t.Helper()

			return swap(t, s, egressFile, `, "terraform-drift.yaml:drift-admin-identity"`, "")
		}, egressFile + ": 残る表 root.env/admin"},
	} {
		t.Run(name+"木は、名指して落ちる", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, joined(compare(sample(t, false), c.change(t, sample(t, true)), sampleID, false)), c.want)
		})
	}

	t.Run("生成物の変更は、作り直しの後だけ通す", func(t *testing.T) {
		t.Parallel()

		before, after := sample(t, false), sample(t, true)
		before[".makefiles/README.md"], after[".makefiles/README.md"] = "1", "2"
		assert.Empty(t, compare(before, after, sampleID, true))
		assert.Len(t, compare(before, after, sampleID, false), 1)
	})
}

func Test_compareRecord(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src, id string
		bad     bool
	}{
		"元の木の hash だけ": {`{"complete_tree": "` + sampleID + `"}`, sampleID, false},
		"別の hash":      {sampleRecord, strings.Repeat("a", 40), true},
		"hash でない":     {`{"complete_tree": "x"}`, "x", true},
		"鍵の重なり":        {`{"complete_tree": "x", "complete_tree": "` + sampleID + `"}`, sampleID, true},
		"39桁":          {`{"complete_tree": "` + sampleID[1:] + `"}`, sampleID[1:], true},
		"余分な鍵":         {`{"complete_tree": "` + sampleID + `", "x": "y"}`, sampleID, true},
		"鍵が無い":         {`{}`, "", true},
		"元の hash が空":   {`{"complete_tree": ""}`, "", true},
		"別の JSON が続く":  {sampleRecord + "{}", sampleID, true},
		"JSON に無い空白":   {"{\f" + sampleRecord[1:], sampleID, true},
		"読めない":         {`{`, sampleID, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.bad, len(compareRecord(c.src, c.id)) != 0)
		})
	}
}

func Test_recordedID(t *testing.T) {
	t.Parallel()

	t.Run("名指す hash を返す", func(t *testing.T) {
		t.Parallel()

		got, err := recordedID(sampleRecord)
		require.NoError(t, err)
		assert.Equal(t, sampleID, got)
	})

	t.Run("形が違えば errRecordShape", func(t *testing.T) {
		t.Parallel()

		_, err := recordedID("{}")
		require.ErrorIs(t, err, errRecordShape)
	})
}

func Test_compareJSON(t *testing.T) {
	t.Parallel()

	t.Run("読めない宣言は、ファイルごとに所見になる", func(t *testing.T) {
		t.Parallel()
		assert.Len(t, compareJSON(tree{}, tree{}), 2*5)
	})

	t.Run("残る行の、名前のほかの値が変われば落ちる", func(t *testing.T) {
		t.Parallel()
		for file, c := range map[string][2]string{
			environmentsFile: {`"name": "admin-ops-approve"`, `"name": "admin-ops-approve", "reviewers": ["o"]`},
			branchesFile:     {`"env": "admin"`, `"env": "admin", "from": ["x"]`},
			rootDeclFile:     {`"management_env": "admin"`, `"management_env": "other"`},
			checksFile:       {`"scripts/**"`, `"other/**"`},
		} {
			assert.Contains(t, joined(compareJSON(sample(t, false), swap(t, sample(t, true), file, c[0], c[1]))), file)
		}
	})
}

func Test_namedBringingUp(t *testing.T) {
	t.Parallel()

	t.Run("承認者を置く行にだけ鍵を足し、渡した行は書き換えない", func(t *testing.T) {
		t.Parallel()
		in := []any{map[string]any{"name": "admin-plan"}, map[string]any{"name": "admin-apply", "deploy_from": "x"}}
		got := namedBringingUp(slices.Clone(in))
		assert.Equal(t, []any{
			map[string]any{"name": "admin-plan"},
			map[string]any{"name": "admin-apply", "deploy_from": "x", "bringing_up_reviewers": []any{"repository-owner"}},
		}, got)
		assert.NotContains(t, in[1], "bringing_up_reviewers")
	})

	const named = `"bringing_up_reviewers": [` + "\n      " + `"repository-owner"` + "\n    ],\n    " + `"name": "admin-apply"`

	for name, change := range map[string][2]string{
		"承認者の値が違う":       {named, strings.Replace(named, "repository-owner", "someone", 1)},
		"承認者が空":          {named, `"bringing_up_reviewers": [], "name": "admin-apply"`},
		"1つの行に鍵が無い":      {named, `"name": "admin-apply"`},
		"plan の行に鍵が在る":   {`"name": "admin-plan"`, `"bringing_up_reviewers": ["repository-owner"], "name": "admin-plan"`},
		"承認の行に鍵が在る":      {`"name": "admin-ops-approve"`, `"bringing_up_reviewers": ["repository-owner"], "name": "admin-ops-approve"`},
		"env の無い行に鍵が在る":  {`"name": "copilot"`, `"bringing_up_reviewers": ["repository-owner"], "name": "copilot"`},
		"承認者を常設の鍵に置いている": {named, strings.Replace(named, "bringing_up_reviewers", "reviewers", 1)},
	} {
		t.Run("開始の木の"+name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			got := compareJSON(sample(t, false), swap(t, sample(t, true), environmentsFile, change[0], change[1]))
			assert.Contains(t, joined(got), environmentsFile)
		})
	}
}

func Test_dig(t *testing.T) {
	t.Parallel()

	t.Run("途中が object でなければ nil", func(t *testing.T) {
		t.Parallel()
		v := map[string]any{"a": map[string]any{"b": 1}}
		assert.Equal(t, 1, dig(v, "a", "b"))
		assert.Nil(t, dig(v, "a", "b", "c"))
	})
}

func Test_firstDifference(t *testing.T) {
	t.Parallel()

	t.Run("最初に違う場所を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "（a[1].b）", firstDifference("", map[string]any{"a": []any{1, map[string]any{"b": 1}}}, map[string]any{"a": []any{1, map[string]any{"b": 2}}}))
		assert.Equal(t, "（a）", firstDifference("", map[string]any{"a": []any{1}}, map[string]any{"a": []any{}}))
		assert.Equal(t, "（b）", firstDifference("", map[string]any{}, map[string]any{"b": 1}))
	})

	t.Run("ファイルが丸ごと無いときも、欠けた key を返す", func(t *testing.T) {
		t.Parallel()

		var gone map[string]any

		assert.Equal(t, "（jobs）", firstDifference("", map[string]any{"jobs": 1}, gone))
	})

	t.Run("map でない値に替わったときは、その場所を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "（a）", firstDifference("", map[string]any{"a": map[string]any{"b": 1}}, map[string]any{"a": "x"}))
	})
}

func Test_compareBlocks(t *testing.T) {
	t.Parallel()

	t.Run("消すブロックが残れば、中身の違いとして落ちる", func(t *testing.T) {
		t.Parallel()
		after := sample(t, true)
		after["env/admin/outputs.tf"] += "\noutput \"config_delivery\" {}\n"
		assert.Equal(t, "env/admin/outputs.tf: 残るブロックの中身か順が変わっています", joined(compareBlocks(sample(t, false), after)))
	})

	t.Run("完成の木に消すブロックが無ければ落ちる", func(t *testing.T) {
		t.Parallel()
		before := swap(t, sample(t, false), "env/admin/outputs.tf", "output \"config_delivery\" {}\n", "")
		assert.Contains(t, joined(compareBlocks(before, sample(t, true))), "output.config_delivery がありません")
	})

	t.Run("前後とも空なら落ちる", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, joined(compareBlocks(tree{}, tree{})), identityFile+": 完成の木に、ブロックが1つもありません")
	})

	t.Run("鍵の参照のほかの値を変えれば落ちる", func(t *testing.T) {
		t.Parallel()
		after := swap(t, sample(t, true), identityFile, "state-backend", "state-other")
		assert.Contains(t, joined(compareBlocks(sample(t, false), after)), identityFile)
	})

	t.Run("読めない HCL は所見になる", func(t *testing.T) {
		t.Parallel()
		before, after := sample(t, false), sample(t, true)
		before[identityFile], after["env/admin/main.tf"] = "x {", "x {"
		assert.Len(t, compareBlocks(before, after), 2)
	})
}

func Test_compareRegistry(t *testing.T) {
	t.Parallel()

	t.Run("3種別のほかの行が変われば落ちる", func(t *testing.T) {
		t.Parallel()
		after := sample(t, true)
		assert.Empty(t, compareRegistry(sample(t, false), after))
		after[registryFile] += "x\n"
		assert.Len(t, compareRegistry(sample(t, false), after), 1)
		assert.Len(t, compareRegistry(tree{}, tree{}), 1, "宣言が無い")
	})
}

func Test_compareMake(t *testing.T) {
	t.Parallel()

	const before = ".PHONY: ci-x-dev ## a\nci-x-dev:\n\t@x\n\n# 見出し\n.PHONY: ci-x-admin ## a\nci-x-admin:\n\t@x\n"

	t.Run("消える区間の次の見出しは残る", func(t *testing.T) {
		t.Parallel()
		_, kept, _ := strings.Cut(before, "\n\n")
		assert.Empty(t, compareMake(before, kept))
		assert.Len(t, compareMake(before, strings.TrimPrefix(kept, "# 見出し\n")), 1)
		assert.Len(t, compareMake("", ""), 1, "ファイルが無い")
	})

	t.Run("ci- で始まらない target は、env の名前で終わっても残す", func(t *testing.T) {
		t.Parallel()
		const src = ".PHONY: setup-dev ## a\nsetup-dev:\n\t@x\n"
		assert.Empty(t, compareMake(src, src))
	})
}

func Test_filled(t *testing.T) {
	t.Parallel()

	t.Run("空行だけを除く", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a", " b"}, filled([]string{"a", "", " \t", " b"}))
	})
}

func Test_goneRef(t *testing.T) {
	t.Parallel()

	t.Run("消える workflow と job だけが真", func(t *testing.T) {
		t.Parallel()
		assert.True(t, goneRef("deploy-gate-log-archive.yaml:x"))
		assert.True(t, goneRef("terraform-drift.yaml:drift-prd-workload"))
		assert.False(t, goneRef("deploy-gate-admin.yaml:x"))
		assert.False(t, goneRef("terraform-drift.yaml:report"))
	})
}

func Test_compareChannels(t *testing.T) {
	t.Parallel()

	t.Run("残る行の宛先が変われば落ちる", func(t *testing.T) {
		t.Parallel()
		before := "\"job:deploy-gate-dev.yaml:a\" = \"x\"\n\"job:a.yaml:b\" = \"x\""
		assert.Empty(t, compareChannels(before, "\"job:a.yaml:b\" = \"x\""))
		assert.Len(t, compareChannels(before, "\"job:a.yaml:b\" = \"y\""), 1)
		assert.Len(t, compareChannels("", ""), 1, "宣言が無い")
	})
}

func Test_tables(t *testing.T) {
	t.Parallel()

	t.Run("見出しの順と、注釈を除いた行を返す", func(t *testing.T) {
		t.Parallel()
		order, rows := tables("# 注\n[class.a]\nx = 1\n\n[job.\"b.yaml:c\"]\n  # 注\n  y = 2\n[region_set.d]\n")
		assert.Equal(t, []string{"class.a", "job.b.yaml:c", "region_set.d"}, order)
		assert.Equal(t, map[string][]string{"class.a": {"x = 1"}, "job.b.yaml:c": {"y = 2"}}, rows)
	})
}

func Test_compareEgress(t *testing.T) {
	t.Parallel()

	const before = "[class.aws]\nhosts = [\"a\"]\n[job.\"a.yaml:b\"]\nclasses = [\"aws\", \"aws-baseline\"]\n[type.aws_iam_]\nhosts = [\"i\"]\n"

	t.Run("宛先を足した表も、一覧に無い型を消した木も落ちる", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, compareEgress(before, strings.Replace(before, `, "aws-baseline"`, "", 1)))
		assert.Contains(t, joined(compareEgress(before, strings.Replace(before, `"a"]`, `"a", "evil"]`, 1))), "class.aws")
		assert.Contains(t, joined(compareEgress(before, strings.Replace(before, `classes = ["aws", `, `classes = [`, 1))), "job.a.yaml:b")
		assert.Contains(t, joined(compareEgress(before, before)), "job.a.yaml:b", "外し忘れ")
		assert.Contains(t, joined(compareEgress(before+"n = 1\n", strings.Replace(before, `, "aws-baseline"`, "", 1)+"n = 2\n")), "type.aws_iam_")
		assert.Contains(t, joined(compareEgress(before, strings.Split(before, "[type.")[0])), "type.aws_iam_ がありません")
		assert.Len(t, compareEgress("", ""), 1, "宣言が無い")
	})

	t.Run("残る root から、消えた job の参照だけが減るのは通す", func(t *testing.T) {
		t.Parallel()
		const src = "[root.\"env/admin\"]\njobs = [\"terraform-drift.yaml:drift-admin-workload\", \"terraform-drift.yaml:drift-dev-workload\"]\n"
		assert.Empty(t, compareEgress(src, strings.Replace(src, ", \"terraform-drift.yaml:drift-dev-workload\"", "", 1)))
		assert.Len(t, compareEgress(src, src), 1, "外し忘れ")
	})

	t.Run("引用符の無い値の変化も落ちる", func(t *testing.T) {
		t.Parallel()
		assert.Len(t, compareEgress("[class.a]\nhosts = []\n", "[class.a]\nincludes = []\n"), 1)
		assert.Len(t, compareEgress("[class.a]\nhosts = [\"a\"]\n", "[class.a]\nhosts = [\"a\"\n"), 1)
	})
}

func Test_wordsOf(t *testing.T) {
	t.Parallel()

	t.Run("引用符の中だけを順に返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"a", "b"}, wordsOf([]string{`x = ["a",`, `"b"]`}))
	})
}

func Test_compareWorkflow(t *testing.T) {
	t.Parallel()

	const before = "on: {push: {paths: [p]}, workflow_dispatch: {}}\njobs:\n  a: {}\n  b:\n    needs: [a, c]\n    steps:\n      - run: x\n        with: {allowed-domains: d}\n  c: {}\n"

	after := strings.Replace(strings.Replace(before, "  a: {}\n", "", 1), "[a, c]", "[c]", 1)

	t.Run("消える job とその needs だけの差は通す", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, compareWorkflow("f", before, after, []string{"a"}, false))
	})

	t.Run("残る step の変更は、作り直しの後でも落ちる", func(t *testing.T) {
		t.Parallel()
		assert.Len(t, compareWorkflow("f", before, strings.Replace(after, "run: x", "run: y", 1), []string{"a"}, true), 1)
	})

	t.Run("起動条件の絞り込みの変更と宛先の減りは、作り直しの後だけ通し、足された宛先と消えた起動は落とす", func(t *testing.T) {
		t.Parallel()
		wide := strings.Replace(before, "domains: d", "domains: d e", 1)
		got := strings.Replace(after, "paths: [p]", "", 1)
		assert.Empty(t, compareWorkflow("f", wide, got, []string{"a"}, true))
		assert.Len(t, compareWorkflow("f", wide, got, []string{"a"}, false), 1)
		assert.Len(t, compareWorkflow("f", before, strings.Replace(got, "domains: d", "domains: d e", 1), []string{"a"}, true), 1)
		assert.Len(t, compareWorkflow("f", before, strings.Replace(after, ", workflow_dispatch: {}", "", 1), []string{"a"}, true), 1)
	})

	t.Run("残る job の1つだけの needs が消える job を指せば落ちる", func(t *testing.T) {
		t.Parallel()
		one := strings.Replace(before, "[a, c]", "a", 1)
		assert.Contains(t, joined(compareWorkflow("f", one, strings.Replace(one, "  a: {}\n", "", 1), []string{"a"}, false)), "needs")
	})

	t.Run("消えるはずの job が完成の木に無いか、読めなければ所見になる", func(t *testing.T) {
		t.Parallel()
		assert.Len(t, compareWorkflow("f", before, after, []string{"z"}, false), 1)
		assert.Len(t, compareWorkflow("f", before, "a: [", []string{"a"}, false), 1)
	})

	t.Run("前後が同じなら所見は無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, compareWorkflow("f", before, before, nil, true))
	})
}

func Test_dropFilters(t *testing.T) {
	t.Parallel()

	t.Run("絞り込みだけを外し、起動の種類とほかの欄は残す", func(t *testing.T) {
		t.Parallel()

		on := map[string]any{"push": map[string]any{"branches": 1, "paths": 1, "tags": 1}, "workflow_dispatch": nil}
		dropFilters(on)
		dropFilters("push")
		assert.Equal(t, map[string]any{"push": map[string]any{"tags": 1}, "workflow_dispatch": nil}, on)
	})
}

func Test_narrow(t *testing.T) {
	t.Parallel()

	in := func(domains string) map[string]any {
		return map[string]any{"steps": []any{map[string]any{"with": map[string]any{"allowed-domains": domains}}}}
	}

	t.Run("狭まった宛先だけを揃え、足された宛先は揃えない", func(t *testing.T) {
		t.Parallel()

		was := in("a\nb\n")
		narrow(was, in("b\n"))
		assert.Equal(t, in("b\n"), was)

		was = in("a\nb\n")
		narrow(was, in("b\nevil\n"))
		assert.Equal(t, in("a\nb\n"), was)
	})

	t.Run("形が違えば何もしない", func(t *testing.T) {
		t.Parallel()

		was := in("a")
		narrow(was, map[string]any{"steps": []any{}})
		narrow(was, "x")
		assert.Equal(t, in("a"), was)
	})
}

func Test_fileChanges(t *testing.T) {
	t.Parallel()

	gone, added, touched := fileChanges(tree{"keep": "a", "gone": "a", "z": "a", "b": "a"}, tree{"keep": "a", "new": "a", "z": "b", "b": "b"})
	assert.Equal(t, []string{"gone"}, gone)
	assert.Equal(t, []string{"new"}, added)
	assert.Equal(t, []string{"b", "z"}, touched)
}

func Test_comparedWorkflows(t *testing.T) {
	t.Parallel()

	assert.Equal(t, goneJobs(), comparedWorkflows(false))

	got := comparedWorkflows(true)
	assert.Greater(t, len(got), len(goneJobs()))

	for f := range got {
		assert.True(t, strings.HasPrefix(f, workflowDir), f)
	}
}

func Test_withoutRows(t *testing.T) {
	t.Parallel()

	gone := func(n string) bool { return n == "a" }
	assert.Equal(t, []any{map[string]any{"name": "b"}}, withoutRows([]any{map[string]any{"name": "a"}, map[string]any{"name": "b"}}, "name", gone))
	assert.Empty(t, withoutRows("列でない", "name", gone))
}

func Test_dropRows(t *testing.T) {
	t.Parallel()

	gone := func(n string) bool { return n == "a" }
	assert.Equal(t, map[string]any{"rows": []any{}, "other": 1}, dropRows(map[string]any{"rows": []any{map[string]any{"name": "a"}}, "other": 1}, "rows", "name", gone))
	assert.Equal(t, "表でない", dropRows("表でない", "rows", "name", gone))
}

func Test_onlyAdminBranch(t *testing.T) {
	t.Parallel()

	admin, dev := map[string]any{"env": "admin"}, map[string]any{"env": "dev"}
	assert.Equal(t, map[string]any{"deploy": []any{map[string]any{"env": "admin", "release_base": true}}}, onlyAdminBranch(map[string]any{"deploy": []any{admin, dev}}))

	t.Run("admin の行が無ければ、印を付けない", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, map[string]any{"deploy": []any{}}, onlyAdminBranch(map[string]any{"deploy": []any{map[string]any{"env": "dev"}}}))
	})
}

func Test_allPending(t *testing.T) {
	t.Parallel()

	got := allPending(map[string]any{"root_decl": map[string]any{"required_callers": map[string]any{"account-baseline": map[string]any{"except": []any{}}}}})
	assert.Equal(t, []any{"admin"}, dig(got, "root_decl", "required_callers", "account-baseline", "except"))
	assert.Len(t, dig(got, "root_decl", "pending_envs"), len(members))
	assert.Equal(t, map[string]any{}, allPending(map[string]any{}))
}

func Test_differingKey(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		want, got map[string]any
		key       string
	}{
		"同じなら無い":         {map[string]any{"a": 1}, map[string]any{"a": 1}, ""},
		"値の違う key":       {map[string]any{"a": 1, "b": 1}, map[string]any{"a": 1, "b": 2}, "b"},
		"消えた key":        {map[string]any{"a": 1}, map[string]any{}, "a"},
		"足された key も見つける": {map[string]any{"a": 1}, map[string]any{"a": 1, "z": 1}, "z"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			key, ok := differingKey(c.want, c.got)
			assert.Equal(t, c.key, key)
			assert.Equal(t, c.key != "", ok)
		})
	}
}

func Test_differingIndex(t *testing.T) {
	t.Parallel()

	assert.Equal(t, -1, differingIndex([]any{1, 2}, []any{1, 2}))
	assert.Equal(t, 1, differingIndex([]any{1, 2}, []any{1, 3}))
	assert.Equal(t, -1, differingIndex([]any{1}, []any{1, 3}))
}

func Test_compareFileBlocks(t *testing.T) {
	t.Parallel()

	const two = "output \"a\" {}\n\noutput \"b\" {}\n"

	for name, c := range map[string]struct{ before, after, want string }{
		"一覧のブロックだけが消えた":   {two, "output \"b\" {}\n", ""},
		"一覧のブロックが残った":     {two, two, "残るブロックの中身か順"},
		"一覧に無いブロックが消えた":   {two, "", "残るブロックの中身か順"},
		"完成の木にブロックが無い":    {"", "", "ブロックが1つもありません"},
		"完成の木の HCL が読めない": {"output {", "", "f.tf: "},
		"開始の木の HCL が読めない": {two, "output {", "f.tf: "},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := joined(compareFileBlocks("f.tf", c.before, c.after, []string{"output.a"}))
			if c.want == "" {
				assert.Empty(t, got)

				return
			}

			assert.Contains(t, got, c.want)
		})
	}
}

func Test_allowedText(t *testing.T) {
	t.Parallel()

	const on = "ops_ledger_key_lookup = true"
	assert.Equal(t, "ops_ledger_key_lookup = false", allowedText(identityFile, on))
	assert.Equal(t, on, allowedText("env/admin/main.tf", on))
}

func Test_dropNeeds(t *testing.T) {
	t.Parallel()

	jobs := map[string]any{"report": map[string]any{"needs": []any{"a", "b"}}, "alone": map[string]any{"needs": "b"}, "free": map[string]any{}}
	assert.Empty(t, dropNeeds("f", jobs, []string{"a"}))
	assert.Equal(t, []any{"b"}, dig(jobs, "report", "needs"))
	assert.Equal(t, "b", dig(jobs, "alone", "needs"))
	assert.Contains(t, joined(dropNeeds("f", jobs, []string{"b"})), "残る job alone の needs が、消える b だけを指しています")
}
