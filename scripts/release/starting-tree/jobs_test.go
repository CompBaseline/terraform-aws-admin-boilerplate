package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/egressdecl"
	"scripts/lib/pendingenvs"
)

func Test_part_list(t *testing.T) {
	t.Parallel()

	t.Run("1行でも複数行でも読み、無ければ空", func(t *testing.T) {
		t.Parallel()
		p := part{body: []string{"[class.a]", `includes = ["x"]`, "hosts = [", `  "h1",`, `  "h2",`, "]"}}
		assert.Equal(t, []string{"x"}, p.list("includes"))
		assert.Equal(t, []string{"h1", "h2"}, p.list("hosts"))
		assert.Empty(t, p.list("ips"))
	})
}

func Test_part_setList(t *testing.T) {
	t.Parallel()

	t.Run("1行の一覧を替え、複数行なら errShape", func(t *testing.T) {
		t.Parallel()
		p := part{body: []string{`jobs = ["a", "b"]`, "hosts = [", "]"}}
		require.NoError(t, p.setList("jobs", []string{"b"}))
		assert.Equal(t, `jobs = ["b"]`, p.body[0])
		require.ErrorIs(t, p.setList("hosts", nil), errShape)
	})

	t.Run("空の一覧は [] と書く", func(t *testing.T) {
		t.Parallel()
		p := part{body: []string{`classes = ["a"]`}}
		require.NoError(t, p.setList("classes", nil))
		assert.Equal(t, `classes = []`, p.body[0])
	})
}

func Test_tree_goneJob(t *testing.T) {
	t.Parallel()

	t.Run("消した workflow の job と、残る workflow から消した job を指すときだけ真", func(t *testing.T) {
		t.Parallel()
		gone := (&tree{removed: map[string]bool{workflowDir + "x-dev.yaml": true}}).goneJob([]string{"dev"})
		assert.True(t, gone("x-dev.yaml:any"))
		assert.True(t, gone("terraform-drift.yaml:drift-dev-identity"))
		assert.True(t, gone("plan-gate.yaml:call-terraform-plan-dev"))
		assert.False(t, gone("terraform-drift.yaml:drift-admin-identity"))
		assert.False(t, gone("x.yaml:drift-dev-identity"))
	})
}

func planned(t *testing.T, files map[string]string) *tree {
	t.Helper()

	tr := opened(t, files)
	require.NoError(t, editAdmin(tr))
	require.NoError(t, dropWorkflows(tr, pendingenvs.Members()))

	return tr
}

func Test_editJobDeclarations(t *testing.T) {
	t.Parallel()

	t.Run("消した job の通知と宛先を外す", func(t *testing.T) {
		t.Parallel()

		tr := planned(t, completeFiles())
		require.NoError(t, editJobDeclarations(tr, removing(pendingenvs.Members()...)))
		assert.Equal(t, "[channels]\n\"job:terraform-apply.yaml:apply-admin-workload\" = \"c\"\n", tr.edits[channelsFile])

		_, err := egressdecl.Parse(tr.edits[egressdecl.File])
		require.NoError(t, err)
	})

	t.Run("通知の宣言に外す行が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		files[channelsFile] = "[channels]\n"
		require.ErrorIs(t, editJobDeclarations(planned(t, files), removing(pendingenvs.Members()...)), errShape)
	})
}

func Test_dropChannels(t *testing.T) {
	t.Parallel()

	gone := func(ref string) bool { return ref == "a.yaml:x" }

	t.Run("消した job の行だけを外し、job でない行は残す", func(t *testing.T) {
		t.Parallel()
		got, err := dropChannels("[channels]\n\"job:a.yaml:x\" = \"c\"\n\"job:a.yaml:y\" = \"c\"\ndefault = \"c\"", gone)
		require.NoError(t, err)
		assert.Equal(t, "[channels]\n\"job:a.yaml:y\" = \"c\"\ndefault = \"c\"", got)
	})

	for name, line := range map[string]string{"字下げした": `  "job:a.yaml:x" = "c"`, "一重引用符の": `'job:a.yaml:x' = "c"`, "job の無い": `"job:a.yaml" = "c"`} {
		t.Run(name+"行は errShape", func(t *testing.T) {
			t.Parallel()
			_, err := dropChannels(line, gone)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_usedTypes(t *testing.T) {
	t.Parallel()

	t.Run("変更を当てた後の root が使う型だけを返す", func(t *testing.T) {
		t.Parallel()
		got, err := usedTypes(planned(t, completeFiles()), []string{"admin"})
		require.NoError(t, err)
		assert.Equal(t, map[string][]string{"env/admin": {"aws_sns_"}, "env/admin/identity": {"aws_iam_"}}, got)
	})

	t.Run("型の表に無い型を使っていれば、その誤りを返す", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		files[adminOutputs] += "\nresource \"aws_unknown_x\" \"x\" {}\n"
		_, err := usedTypes(planned(t, files), []string{"admin"})
		require.ErrorIs(t, err, egressdecl.ErrTypeUnmapped)
	})
}

func Test_splitParts(t *testing.T) {
	t.Parallel()

	const src = "# 頭\n[class.a]\nips = [\"1\"]\n# 中の注\nhosts = []\n\n# 次の説明\n[job.\"x.yaml:y\"]\n[region_set.r]\nmatches = \"z\"\n"

	t.Run("すぐ上のコメントを次の表に付け、つなげば元に戻る", func(t *testing.T) {
		t.Parallel()

		head, parts := splitParts(src)
		require.Len(t, parts, 3)
		assert.Equal(t, []string{"# 次の説明"}, parts[1].lead)
		assert.Equal(t, "x.yaml:y", parts[1].name)
		assert.Equal(t, "region_set", parts[2].kind)

		out := head
		for _, p := range parts {
			out = append(append(out, p.lead...), p.body...)
		}

		assert.Equal(t, src, strings.Join(out, "\n"))
	})
}

func Test_editEgress(t *testing.T) {
	t.Parallel()

	used := map[string][]string{"env/admin": {"aws_sns_"}, "env/admin/identity": {"aws_iam_"}}
	gone := func(ref string) bool { return strings.Contains(ref, "-dev") }

	const src = `[class.aws]
hosts = ["a"]
[region_set.r]
matches = "z"
[root."env/admin"]
jobs = ["a.yaml:x", "a.yaml:x-dev"]
[root."env/dev"]
jobs = ["a.yaml:x-dev"]
[root."env/dev/identity"]
jobs = ["a.yaml:x-dev"]
[type.aws_sns_]
hosts = ["sns"]
[type.aws_config_]
hosts = ["config"]
[job."a.yaml:x"]
classes = ["aws"]
[job."a.yaml:x-dev"]
classes = ["aws"]
`

	t.Run("消した env の表と使わない型の表を外し、ほかの表は残す", func(t *testing.T) {
		t.Parallel()
		got, err := editEgress(src, []string{"dev"}, gone, used)
		require.NoError(t, err)
		assert.Equal(t, `[class.aws]
hosts = ["a"]
[region_set.r]
matches = "z"
[root."env/admin"]
jobs = ["a.yaml:x"]
[type.aws_sns_]
hosts = ["sns"]
[job."a.yaml:x"]
classes = ["aws"]
`, got)
	})

	for name, change := range map[string]func(string) string{
		"消す root の表が1つ無い": func(s string) string {
			return strings.Replace(s, "[root.\"env/dev/identity\"]\njobs = [\"a.yaml:x-dev\"]\n", "", 1)
		},
		"表の見出しが字下げされている": func(s string) string { return strings.Replace(s, "[root.\"env/dev\"]", "  [root.\"env/dev\"]", 1) },
		"残る root の jobs が複数行": func(s string) string {
			return strings.Replace(s, "jobs = [\"a.yaml:x\", \"a.yaml:x-dev\"]", "jobs = [\n  \"a.yaml:x\",\n]", 1)
		},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, err := editEgress(change(src), []string{"dev"}, gone, used)
			require.ErrorIs(t, err, errShape)
		})
	}

	t.Run("残る root の使う型が分からなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := editEgress(src, []string{"dev"}, gone, map[string][]string{})
		require.ErrorIs(t, err, errShape)
	})

	t.Run("残る root の job がすべて消えていれば errShape", func(t *testing.T) {
		t.Parallel()
		_, err := editEgress(src, []string{"dev"}, func(string) bool { return true }, used)
		require.ErrorIs(t, err, errShape)
	})
}

func Test_dropClasses(t *testing.T) {
	t.Parallel()

	t.Run("宛先を使わなくなった usecase のクラスだけを、root の job から外す", func(t *testing.T) {
		t.Parallel()

		_, parts := splitParts(`[class.aws]
hosts = ["sts"]
[class.terraform]
includes = ["mise"]
hosts = ["registry"]
[class.aws-n]
includes = ["aws"]
hosts = ["sns"]
[class.aws-b]
includes = ["aws"]
hosts = ["config.{used-regions}"]
[job."a"]
classes = ["terraform", "aws-n", "aws-b"]
[job."other"]
classes = ["aws-b"]`)
		require.NoError(t, dropClasses(parts, map[string][]string{"a": {"sns"}}))
		assert.Equal(t, []string{"terraform", "aws-n"}, parts[4].list("classes"))
		assert.Equal(t, []string{"aws-b"}, parts[5].list("classes"))

		require.NoError(t, dropClasses(parts, map[string][]string{"other": {"config.{used-regions}"}}))
		assert.Equal(t, []string{"aws-b"}, parts[5].list("classes"))
	})

	t.Run("外すクラスの一覧が複数行なら errShape", func(t *testing.T) {
		t.Parallel()
		_, parts := splitParts("[class.aws-b]\nincludes = [\"aws\"]\nhosts = [\"config\"]\n[job.\"a\"]\nclasses = [\n  \"aws-b\",\n]")
		// list は、行頭の鍵から閉じ括弧までを読む。
		require.Equal(t, []string{"aws-b"}, parts[1].list("classes"))
		require.ErrorIs(t, dropClasses(parts, map[string][]string{"a": {"sns"}}), errShape)
	})
}

func Test_checkSections(t *testing.T) {
	t.Parallel()

	require.NoError(t, checkSections("# 注\n[job.\"a.yaml:b\"]\nclasses = [\"aws\"]\n"))
	require.ErrorIs(t, checkSections("[job.'a.yaml:b']\n"), errShape)
}

func Test_narrowRoots(t *testing.T) {
	t.Parallel()

	gone := func(ref string) bool { return ref == "gone" }
	parts := func(jobs string) []part {
		return []part{
			{kind: "root", name: "env/admin", body: []string{"[root.x]", "jobs = [" + jobs + "]"}},
			{kind: "type", name: "aws_a_", body: []string{"[type.aws_a_]", `hosts = ["a.test"]`}},
		}
	}

	t.Run("消した job を外し、残る job の要る宛先を返す", func(t *testing.T) {
		t.Parallel()

		ps := parts(`"keep", "gone"`)
		need, err := narrowRoots(ps, gone, map[string][]string{"env/admin": {"aws_a_"}})
		require.NoError(t, err)
		assert.Equal(t, map[string][]string{"keep": {"a.test"}}, need)
		assert.Equal(t, []string{"keep"}, ps[0].list("jobs"))
	})

	t.Run("置き終えた env の root は、消した job だけを外し、job の要る宛先を返さない", func(t *testing.T) {
		t.Parallel()

		ps := parts(`"keep", "gone"`)
		ps[0].name = "env/dev"
		need, err := narrowRoots(ps, gone, map[string][]string{"env/dev": {"aws_a_"}})
		require.NoError(t, err)
		assert.Empty(t, need)
		assert.Equal(t, []string{"keep"}, ps[0].list("jobs"))
	})

	t.Run("残る job が無ければ拒む", func(t *testing.T) {
		t.Parallel()

		_, err := narrowRoots(parts(`"gone"`), gone, map[string][]string{"env/admin": {"aws_a_"}})
		require.ErrorIs(t, err, errShape)
	})

	t.Run("root の使う型が分からなければ拒む", func(t *testing.T) {
		t.Parallel()

		_, err := narrowRoots(parts(`"keep"`), gone, nil)
		require.ErrorIs(t, err, errShape)
	})
}

func Test_typeHosts(t *testing.T) {
	t.Parallel()

	parts := []part{
		{kind: "type", name: "aws_a_", body: []string{`hosts = ["a.test"]`}},
		{kind: "type", name: "aws_b_", body: []string{`hosts = ["b.test"]`}},
		{kind: "class", name: "aws_a_", body: []string{`hosts = ["c.test"]`}},
	}
	assert.Equal(t, []string{"a.test"}, typeHosts(parts, []string{"aws_a_"}))
}

func Test_sharedJob(t *testing.T) {
	t.Parallel()

	got := sharedJob([]string{"dev"})
	for ref, want := range map[string]bool{
		"terraform-drift.yaml:drift-dev-identity": true, "plan-gate.yaml:call-terraform-plan-dev": true,
		"terraform-drift.yaml:drift-stg-identity": false, "terraform-drift.yaml:report": false, "terraform-apply-dev.yaml:apply": false,
	} {
		assert.Equal(t, want, got(ref), ref)
	}
}

func Test_envJob(t *testing.T) {
	t.Parallel()

	got := envJob("dev")
	for ref, want := range map[string]bool{
		"terraform-drift.yaml:drift-dev-identity": true, "terraform-apply-dev.yaml:apply": true, "deploy-gate-dev.yaml:x": true,
		"terraform-apply-stg.yaml:apply": false, "terraform-apply.yaml:apply": false,
	} {
		assert.Equal(t, want, got(ref), ref)
	}
}
