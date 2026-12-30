package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/egressdecl"
)

func lineUnits(keys ...string) []unit {
	out := make([]unit, 0, len(keys))
	for _, k := range keys {
		out = append(out, unit{k, []string{k}})
	}

	return out
}

// withoutDev は、完成の木の file から dev のものを外した、差し込む前の中身と、完成の中身です。
func withoutDev(t *testing.T, file string, drop func(string) (string, error)) (before, complete string) {
	t.Helper()

	complete = completeFiles()[file]
	before, err := drop(complete)
	require.NoError(t, err)
	require.NotEqual(t, complete, before)

	return before, complete
}

func Test_insertUnits(t *testing.T) {
	t.Parallel()

	all := lineUnits("a", "b", "c", "d")

	for name, c := range map[string]struct {
		src  []unit
		keys []string
		want string
	}{
		"直前のかたまりの後":         {lineUnits("a", "c", "d"), []string{"b"}, "a\nb\nc\nd\n"},
		"続く2つを、書かれた順に":      {lineUnits("a", "d"), []string{"c", "b"}, "a\nb\nc\nd\n"},
		"直前が無ければ、さらに前のものの後": {lineUnits("a", "x", "d"), []string{"c"}, "a\nc\nx\nd\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := insertUnits(c.src, all, c.keys)
			require.NoError(t, err)
			assert.Equal(t, c.want, joinUnits(got))
		})
	}

	for name, c := range map[string]struct {
		src, complete []unit
		key           string
	}{
		"完成の木に無い":   {lineUnits("a"), all, "z"},
		"完成の木に2つ在る": {lineUnits("a"), lineUnits("a", "b", "b"), "b"},
		"既に在る":      {lineUnits("a", "b"), all, "b"},
		"前のものが無い":   {lineUnits("d"), all, "a"},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := insertUnits(c.src, c.complete, []string{c.key})
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_countUnits(t *testing.T) {
	t.Parallel()
	assert.Equal(t, 2, countUnits(lineUnits("a", "b", "a"), "a"))
	assert.Zero(t, countUnits(nil, "a"))
}

func Test_joinUnits(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "a\n\nb\n", joinUnits([]unit{{"x", []string{"a", ""}}, {"", []string{"b", "", ""}}}))
}

func Test_restored(t *testing.T) {
	t.Parallel()
	require.NoError(t, restored("a", "a"))
	require.ErrorIs(t, restored("a", "b"), errShape)
}

func Test_placeMakeTargets(t *testing.T) {
	t.Parallel()

	before, complete := withoutDev(t, makeFile, func(s string) (string, error) { return dropMakeSections(s, []string{"dev"}) })

	t.Run("外したものを、完成の木の位置へ戻す", func(t *testing.T) {
		t.Parallel()

		got, err := placeMakeTargets(before, complete, "dev")
		require.NoError(t, err)

		// 一覧の行の後の空行の位置だけは戻らない。
		filled := func(s string) []string {
			return slices.DeleteFunc(strings.Split(s, "\n"), func(l string) bool { return l == "" })
		}
		assert.Equal(t, filled(complete), filled(got))
	})

	t.Run("既に在るか、完成の木に無ければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeMakeTargets(complete, complete, "dev")
		require.ErrorIs(t, err, errShape)
		_, err = placeMakeTargets(before, before, "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_makeUnits(t *testing.T) {
	t.Parallel()

	got := makeUnits("# 頭\nPOLICY_NAMESPACES_DEV_IDENTITY := a\n.PHONY: ci-plan-dev ## x\nci-plan-dev:\n\t@y\n\nz:\n")
	assert.Equal(t, []unit{
		{"", []string{"# 頭"}}, {policyKey + "DEV_IDENTITY", []string{"POLICY_NAMESPACES_DEV_IDENTITY := a"}},
		{"ci-plan-dev", []string{".PHONY: ci-plan-dev ## x", "ci-plan-dev:", "\t@y", ""}}, {"", []string{"z:"}}, {"", []string{""}},
	}, got)
}

func Test_placeChannels(t *testing.T) {
	t.Parallel()

	before, complete := withoutDev(t, channelsFile, func(s string) (string, error) { return dropChannels(s, envJob("dev")) })

	got, err := placeChannels(before, complete, "dev")
	require.NoError(t, err)
	assert.Equal(t, complete, got)

	_, err = placeChannels(complete, complete, "dev")
	require.ErrorIs(t, err, errShape)
	_, err = placeChannels(before, before, "dev")
	require.ErrorIs(t, err, errShape)
}

func Test_channelUnits(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []unit{{"", []string{"[channels]"}}, {"a.yaml:b", []string{`"job:a.yaml:b" = "c"`}}}, channelUnits("[channels]\n\"job:a.yaml:b\" = \"c\""))
}

func Test_placeJobs(t *testing.T) {
	t.Parallel()

	names := driftJobs([]string{"dev"})
	before, complete := withoutDev(t, driftFile, func(s string) (string, error) { return dropJobs(s, names) })

	t.Run("job と、それを待つ needs の名前を、完成の木の位置へ戻す", func(t *testing.T) {
		t.Parallel()

		got, err := placeJobs(before, complete, names)
		require.NoError(t, err)
		assert.Equal(t, complete, got)
	})

	t.Run("最後の job の後にも足せる", func(t *testing.T) {
		t.Parallel()

		gate := completeFiles()[planGateFile]
		off, err := dropJobs(gate, []string{"call-terraform-plan-prd"})
		require.NoError(t, err)

		got, err := placeJobs(off, gate, []string{"call-terraform-plan-prd"})
		require.NoError(t, err)
		assert.Equal(t, strings.TrimRight(gate, "\n")+"\n", got)
	})

	t.Run("needs が行の形でなければ、黙って足し損ねずに errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeJobs(strings.Replace(before, "    needs: [", "    needs:\n      [", 1), complete, names)
		require.ErrorIs(t, err, errShape)
	})

	t.Run("既に在れば errShape", func(t *testing.T) {
		t.Parallel()

		_, err := placeJobs(complete, complete, names)
		require.ErrorIs(t, err, errShape)
	})
}

func Test_jobUnits(t *testing.T) {
	t.Parallel()

	got := jobUnits("on: {}\n  # 頭\njobs:\n  a:\n    x: 1\n\n  # b の説明\n  b:\n    y: 1\n  # 終わり\n")
	assert.Equal(t, []unit{
		{"", []string{"on: {}", "  # 頭", "jobs:"}},
		{"a", []string{"  a:", "    x: 1", ""}},
		{"b", []string{"  # b の説明", "  b:", "    y: 1", "  # 終わり", ""}},
	}, got)
}

func Test_placeNeeds(t *testing.T) {
	t.Parallel()

	from := unit{"r", []string{"  r:", "    needs: [a, b, c]"}}

	for have, want := range map[string]string{"a, c": "a, b, c", "c": "b, c", "a, x, c": "a, b, x, c"} {
		u := unit{"r", []string{"  r:", "    needs: [" + have + "]"}}
		require.NoError(t, placeNeeds(&u, from, []string{"b"}))
		assert.Equal(t, "    needs: ["+want+"]", u.lines[1])
	}

	bare := unit{"r", []string{"  r:"}}
	require.ErrorIs(t, placeNeeds(&bare, from, []string{"b"}), errShape)
	require.NoError(t, placeNeeds(&bare, from, []string{"z"}))
}

func Test_needsOf(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"a", "b"}, needsOf(unit{"r", []string{"  r:", "    needs: [a, b]"}}))
	assert.Empty(t, needsOf(unit{"r", []string{"  r:"}}))
}

func Test_sameNeeds(t *testing.T) {
	t.Parallel()

	const complete = "jobs:\n  a: {}\n  b:\n    needs: [a]\n  gone: {}\n"

	require.NoError(t, sameNeeds("jobs:\n  a: {}\n  b:\n    needs: a\n", complete, []string{"a"}))
	require.ErrorIs(t, sameNeeds("jobs:\n  a: {}\n  b: {}\n", complete, []string{"a"}), errShape)
	require.ErrorIs(t, sameNeeds("jobs:\n  a: {}\n", complete, []string{"a"}), errShape, "待つ job が無い")
	require.ErrorIs(t, sameNeeds("jobs: 1\n", complete, []string{"a"}), errShape)
	require.ErrorIs(t, sameNeeds(complete, "jobs: 1\n", []string{"a"}), errShape)
}

func Test_waiting(t *testing.T) {
	t.Parallel()

	got, err := waiting("jobs:\n  a: {}\n  b:\n    needs: [z, c, a]\n", []string{"a", "c"})
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"a": nil, "b": {"a", "c"}}, got)

	for _, bad := range []string{"{", "on: {}\n", "jobs:\n  a:\n    needs: {}\n"} {
		_, err := waiting(bad, nil)
		require.ErrorIs(t, err, errShape, bad)
	}
}

// egressBefore は、段2 の後の egress の宣言と、完成の木の宣言です。
func egressBefore(t *testing.T) (before, complete string) {
	t.Helper()

	complete = foundationFiles()[egressdecl.File]
	mine, gate := envJob("dev"), gatePlaceholders("dev")

	head, parts := splitParts(complete)
	parts = slices.DeleteFunc(parts, func(p part) bool {
		return p.kind == "root" && slices.Contains(rootDirs("dev"), p.name) || p.kind == "type" && p.name == "aws_ssm_" ||
			p.kind == "job" && mine(p.name) && !slices.Contains(gate, p.name)
	})

	for i := range parts {
		if parts[i].kind == "job" && slices.Contains(gate[1:], parts[i].name) {
			parts[i].body = slices.Clone(parts[i].body)
			require.NoError(t, parts[i].setList("classes", nil))
		}
	}

	return joinParts(head, parts), complete
}

func Test_placeEnvEgress(t *testing.T) {
	t.Parallel()

	before, complete := egressBefore(t)

	t.Run("表を完成の木の位置へ戻し、足した型を返す", func(t *testing.T) {
		t.Parallel()

		got, types, err := placeEnvEgress(before, complete, "dev")
		require.NoError(t, err)
		assert.Equal(t, complete, got)
		assert.Equal(t, []string{"aws_ssm_"}, types)
	})

	_, parts := splitParts(before)
	gate := parts[partIndex(parts, "job", gatePlaceholders("dev")[1])]

	for name, src := range map[string]string{
		"既に在る":      complete,
		"仮の形の表が無い":  strings.Replace(before, joinParts(nil, []part{gate}), "", 1),
		"差し込む位置が無い": "[class.aws]\nhosts = []\n",
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			require.NotEqual(t, before, src)

			_, _, err := placeEnvEgress(src, complete, "dev")
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_gatePlaceholders(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"deploy-gate-dev.yaml:deploy-source-check-dev", "deploy-gate-dev.yaml:plan-dev-identity", "deploy-gate-dev.yaml:plan-dev-workload"}, gatePlaceholders("dev"))
}

func Test_dropTypes(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "[type.b]\nhosts = []\n\n[job.\"a\"]\nclasses = []\n", dropTypes("[type.a]\nhosts = []\n\n[type.b]\nhosts = []\n\n[job.\"a\"]\nclasses = []\n", []string{"a"}))
}

func Test_undoneEgress(t *testing.T) {
	t.Parallel()

	before, complete := egressBefore(t)
	require.NoError(t, undoneEgress(before, complete, "dev", []string{"aws_ssm_"}))
	require.ErrorIs(t, undoneEgress(before, complete, "dev", nil), errShape)
	require.ErrorIs(t, undoneEgress(before, strings.Replace(complete, "sts.test", "x.test", 1), "dev", []string{"aws_ssm_"}), errShape)
}

func Test_lastPresent(t *testing.T) {
	t.Parallel()

	units := []unit{{key: "a"}, {key: "b"}, {key: "c"}}
	assert.Equal(t, 1, lastPresent(units, []unit{{key: "a"}, {key: "b"}, {key: ""}, {key: "x"}}))
	assert.Equal(t, -1, lastPresent(units, []unit{{key: ""}, {key: "x"}}))
}
