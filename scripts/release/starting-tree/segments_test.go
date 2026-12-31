package main

import (
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const segmentSrc = `# 先頭の注。
locals {
  a = 1
  # b の注。
  b = {
    x = 1

    # y の注。
    y = {
      z = 2
    }
  }
}

module "m" {
  source = "./m"
}

run "r" {
  assert {
    condition = local.a == 1
  }

  # 2つ目。
  assert {
    condition = length(local.b.y) == 1
  }
}

override_module {
  target = module.m
}
`

// segmentPaths は、segmentSrc の、名前で指せるかたまり。
var segmentPaths = [][]string{
	{"locals.a"},
	{"locals.b", "a"},
	{"locals.a", "b"},
	{"locals.b", "b", "x"},
	{"locals.b", "b", "y"},
	{"locals.b", "b", "y", "z"},
	{"module m"},
	{"module m", "source"},
	{"run r", "assert local.a"},
	{"run r", "assert local.b.y"},
	{"override_module module.m"},
}

func Test_cutSegment(t *testing.T) {
	t.Parallel()

	got, err := cutSegment(segmentSrc, "locals.b", "b", "y")
	require.NoError(t, err)
	assert.Contains(t, got, "  b = {\n    x = 1\n  }\n}\n")
	assert.NotContains(t, got, "y の注")

	got, err = cutSegment(segmentSrc, "run r", "assert local.b.y")
	require.NoError(t, err)
	assert.NotContains(t, got, "2つ目")
	assert.Contains(t, got, "local.a == 1")

	for name, path := range map[string][]string{
		"無い名前":       {"locals.c"},
		"入れ物が無い":     {"module n", "source"},
		"中を持たないかたまり": {"locals.a", "a", "x"},
	} {
		_, err := cutSegment(segmentSrc, path...)
		require.ErrorIs(t, err, errShape, name)
	}

	_, err = cutSegment(segmentSrc+"\nmodule \"m\" {}\n", "module m")
	require.ErrorIs(t, err, errShape)
}

func Test_pasteSegment(t *testing.T) {
	t.Parallel()

	for _, path := range segmentPaths {
		off, err := cutSegment(segmentSrc, path...)
		require.NoError(t, err, path)

		got, err := pasteSegment(off, segmentSrc, path...)
		require.NoError(t, err, path)
		assert.Equal(t, segmentSrc, got, path)

		_, err = pasteSegment(segmentSrc, segmentSrc, path...)
		require.ErrorIs(t, err, errShape, path)
	}

	// 直前のかたまりも無ければ、さらに前のかたまりの後に置く。
	got, err := pasteSegment("a = 1\n", "a = 1\nb = 2\nc = 3\n", "c")
	require.NoError(t, err)
	assert.Equal(t, "a = 1\nc = 3\n", got)

	_, err = pasteSegment("a = 1\n", "a = 1\n", "c")
	require.ErrorIs(t, err, errShape)
	// 入れ物を指す項目そのものを外すと、入れ物を見つけられない。
	off, err := cutSegment(segmentSrc, "locals.a", "a")
	require.NoError(t, err)
	_, err = pasteSegment(off, segmentSrc, "locals.a", "a")
	require.ErrorIs(t, err, errShape)

	_, err = pasteSegment("a = 1\n", segmentSrc, "module m", "source")
	require.ErrorIs(t, err, errShape)
}

func Test_nullSegment(t *testing.T) {
	t.Parallel()

	const src = "a = {\n  x = null\n}\n\n# null の注。\nb = null\nc = \"null\"\ne = (null)\n"

	for name, want := range map[string]bool{"a": false, "b": true, "c": false, "e": true} {
		got, err := nullSegment(src, name)
		require.NoError(t, err)
		assert.Equal(t, want, got, name)
	}

	_, err := nullSegment(src, "d")
	require.ErrorIs(t, err, errShape)
	_, err = nullSegment(src, "c", "x")
	require.ErrorIs(t, err, errShape)
}

func Test_hasSegment(t *testing.T) {
	t.Parallel()

	for _, path := range segmentPaths {
		got, err := hasSegment(segmentSrc, path...)
		require.NoError(t, err)
		assert.True(t, got, path)
	}

	for _, path := range [][]string{{"locals.c"}, {"module n", "source"}} {
		got, err := hasSegment(segmentSrc, path...)
		require.NoError(t, err)
		assert.False(t, got, path)
	}

	_, err := hasSegment("a {", "a")
	require.ErrorIs(t, err, errShape)
}

func Test_segmentsIn(t *testing.T) {
	t.Parallel()

	all, from, err := segmentsIn(segmentSrc, nil)
	require.NoError(t, err)
	assert.Zero(t, from)
	require.Len(t, all, 4)
	assert.Equal(t, len(segmentSrc), all[3].end)

	for i := range all[1:] {
		assert.Equal(t, all[i].end, all[i+1].start)
	}

	all, from, err = segmentsIn(segmentSrc, []string{"module m"})
	require.NoError(t, err)
	require.Len(t, all, 1)
	assert.Equal(t, "  source = \"./m\"\n", segmentSrc[from:all[0].end])

	_, _, err = segmentsIn(segmentSrc, []string{"module m", "source"})
	require.ErrorIs(t, err, errShape)
	_, _, err = segmentsIn("a {", nil)
	require.ErrorIs(t, err, errShape)
}

func Test_onlySegment(t *testing.T) {
	t.Parallel()

	all := []segment{{names: []string{"a"}}, {names: []string{"b"}}, {names: []string{"b"}}}

	got, err := onlySegment(all, []string{"x", "a"})
	require.NoError(t, err)
	assert.Zero(t, got)

	for _, name := range []string{"b", "c"} {
		_, err := onlySegment(all, []string{name})
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_named(t *testing.T) {
	t.Parallel()

	all := []segment{{names: []string{"a", "b"}}, {names: []string{"c"}}, {names: []string{"b"}}}
	assert.Equal(t, []int{0, 2}, named(all, []string{"b"}))
	assert.Equal(t, []int{0, 1}, named(all, []string{"a", "c"}))
	assert.Empty(t, named(all, nil))
}

func Test_bodySegments(t *testing.T) {
	t.Parallel()

	const src = "b = { x = 1 }\n\na \"l\" {}\n"

	body, err := parseHCL(src)
	require.NoError(t, err)

	got := bodySegments(src, body, 0)
	require.Len(t, got, 2)
	assert.Equal(t, []string{"b"}, got[0].names)
	assert.NotNil(t, got[0].object)
	assert.Equal(t, []string{"a l"}, got[1].names)
	assert.NotNil(t, got[1].body)
}

func Test_objectSegments(t *testing.T) {
	t.Parallel()

	const src = "a = {\n  \"k\" = 1\n  n = {}\n}\n"

	body, err := parseHCL(src)
	require.NoError(t, err)

	object, ok := body.Attributes["a"].Expr.(*hclsyntax.ObjectConsExpr)
	require.True(t, ok)

	got := objectSegments(src, object, 6)
	require.Len(t, got, 2)
	assert.Equal(t, []string{`"k"`}, got[0].names)
	assert.Nil(t, got[0].object)
	assert.Equal(t, []string{"n"}, got[1].names)
	assert.NotNil(t, got[1].object)
}

func Test_joined(t *testing.T) {
	t.Parallel()

	const src = "a = 1\n\nb = 2 # 注\n"

	got := joined(src, []segment{{start: 7, end: 12}, {start: 0, end: 5}}, 0)
	assert.Equal(t, []segment{{start: 0, end: 6}, {start: 6, end: len(src)}}, got)
}

func Test_blockNames(t *testing.T) {
	t.Parallel()

	for src, want := range map[string][]string{
		"locals {\n  a = 1\n  b = 2\n}\n":             {"locals.a", "locals.b"},
		"data \"t\" \"n\" {}\n":                       {"data t n"},
		"override_data {\n  target = data.t.n\n}\n":   {"override_data data.t.n"},
		"assert {\n  condition = local.a.b == 1\n}\n": {"assert local.a.b"},
		"assert {\n  condition = true\n}\n":           {"assert"},
	} {
		body, err := parseHCL(src)
		require.NoError(t, err)
		assert.ElementsMatch(t, want, blockNames(src, body.Blocks[0]), src)
	}
}

func Test_textOf(t *testing.T) {
	t.Parallel()

	const src = "a = local.x\n"

	body, err := parseHCL(src)
	require.NoError(t, err)
	assert.Equal(t, "local.x", textOf(src, body.Attributes["a"].Expr.Range()))
}

func Test_nextLine(t *testing.T) {
	t.Parallel()

	assert.Equal(t, 3, nextLine("ab\ncd", 0))
	assert.Equal(t, 5, nextLine("ab\ncd", 3))
}
