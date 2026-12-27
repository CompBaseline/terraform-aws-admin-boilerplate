package yamlnode

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func yamlNode(t *testing.T, src string) *yaml.Node {
	t.Helper()
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(src), &doc))
	return doc.Content[0]
}

func TestDocument(t *testing.T) {
	t.Parallel()

	t.Run("最上位の mapping を返す", func(t *testing.T) {
		t.Parallel()
		root, line, err := Document("a: 1\n")
		require.NoError(t, err)
		assert.Zero(t, line)
		assert.Equal(t, yaml.MappingNode, root.Kind)
	})

	for name, c := range map[string]struct {
		src  string
		line int
		want error
		msg  string
	}{
		"YAML として読めない": {"a: [\n", 1, ErrSyntax, "yaml: "},
		"空の文書":         {"", 1, ErrRoot, "最上位が mapping ではありません"},
		"最上位が並び":       {"- a\n", 1, ErrRoot, "最上位が mapping ではありません"},
		"同じキーの2つ目を持つ":  {"a:\n  b: 1\n  b: 2\n", 3, ErrOpaque, "同じキー（b）の2つ目は使えません"},
	} {
		t.Run(name+"なら、行と誤りを返す", func(t *testing.T) {
			t.Parallel()
			root, line, err := Document(c.src)
			require.ErrorIs(t, err, c.want)
			assert.Equal(t, c.line, line)
			assert.Nil(t, root)
			assert.True(t, strings.HasPrefix(err.Error(), c.msg), err.Error())
		})
	}
}

func Test_docError_Error(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "理由", docError{ErrOpaque, "理由"}.Error())
}

func Test_docError_Unwrap(t *testing.T) {
	t.Parallel()
	assert.Equal(t, ErrOpaque, docError{ErrOpaque, "理由"}.Unwrap())
}

func TestLines(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []int{1, 3}, Lines(yamlNode(t, "- a: 1\n  b: 2\n- c: 3\n")))
}

func TestLookup(t *testing.T) {
	t.Parallel()

	m := yamlNode(t, "a: 1\nb:\n  c: 2\n")

	t.Run("key と値の node を返す", func(t *testing.T) {
		t.Parallel()
		k, v := Lookup(m, "b")
		require.NotNil(t, k)
		assert.Equal(t, 2, k.Line)
		assert.Equal(t, yaml.MappingNode, v.Kind)
	})

	t.Run("無い key は両方 nil", func(t *testing.T) {
		t.Parallel()
		k, v := Lookup(m, "c")
		assert.Nil(t, k)
		assert.Nil(t, v)
	})

	t.Run("mapping でなければ両方 nil", func(t *testing.T) {
		t.Parallel()
		k, v := Lookup(yamlNode(t, "- a\n"), "a")
		assert.Nil(t, k)
		assert.Nil(t, v)
		k, v = Lookup(nil, "a")
		assert.Nil(t, k)
		assert.Nil(t, v)
	})
}

func TestScalar(t *testing.T) {
	t.Parallel()

	t.Run("スカラーの値だけを返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "a", Scalar(yamlNode(t, "a")))
		assert.Empty(t, Scalar(yamlNode(t, "[a]")))
		assert.Empty(t, Scalar(nil))
	})
}

func TestIsScalarMap(t *testing.T) {
	t.Parallel()

	t.Run("値がすべてスカラーで、過不足なく同じときだけ真", func(t *testing.T) {
		t.Parallel()
		want := map[string]string{"a": "1"}
		assert.True(t, IsScalarMap(yamlNode(t, "a: 1"), want))
		assert.False(t, IsScalarMap(yamlNode(t, "a: 1\nb: 2"), want))
		assert.False(t, IsScalarMap(yamlNode(t, "a: [1]"), want))
		assert.False(t, IsScalarMap(yamlNode(t, "[a]"), want))
		assert.False(t, IsScalarMap(nil, want))
		assert.False(t, IsScalarMap(nil, nil), "無いことを、空の mapping と同じとは読まない")
	})
}

func TestOnlyKeys(t *testing.T) {
	t.Parallel()
	m := yamlNode(t, "name: a\nrun: b\n")
	assert.True(t, OnlyKeys(m, "name", "run"))
	assert.False(t, OnlyKeys(m, "run"))
}

func TestJoinPairs(t *testing.T) {
	t.Parallel()

	t.Run("名前の順に並べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "`a: 1`、`b: 2`", JoinPairs(map[string]string{"b": "2", "a": "1"}))
	})
}

func TestNeeds(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src    string
		want   []string
		wantOK bool
	}{
		"単一値":         {"a", []string{"a"}, true},
		"配列":          {"[a, b]", []string{"a", "b"}, true},
		"空の配列":        {"[]", []string{}, true},
		"空（印のコメントだけ）": {"\n  # check-callers:begin needs\n  # check-callers:end\n", []string{}, true},
		"配列の要素が配列":    {"[[a]]", nil, false},
		"マッピング":       {"{a: b}", nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := Needs(yamlNode(t, "v: "+c.src).Content[1])
			assert.Equal(t, c.wantOK, ok)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestIfTerms(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want []string
		ok   bool
	}{
		"式の囲みを外して分ける":  {"${{ a && b }}\n", []string{"a", "b"}, true},
		"外側の || は読めない": {"a || b\n", nil, false},
		"スカラーでない":      {"[a]\n", nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, ok := IfTerms(yamlNode(t, c.src))
			assert.Equal(t, c.ok, ok)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestTopLevelAnd(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("括弧と引用符の中を除いて && で分ける", func(t *testing.T) {
			t.Parallel()
			got, ok := TopLevelAnd("(a && b) && c == 'x && y' && d")
			require.True(t, ok)
			assert.Equal(t, []string{"(a && b)", "c == 'x && y'", "d"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		t.Run("括弧の外に || があれば偽", func(t *testing.T) {
			t.Parallel()
			_, ok := TopLevelAnd("a || b && c")
			assert.False(t, ok)
		})
	})
}

func TestUnwrapExpr(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		in, want string
	}{
		"前後の空白を除く":         {"  always()  ", "always()"},
		"全体を囲む ${{ }} を除く": {"${{ always() }}", "always()"},
		"囲みの内側の空白が無くても除く":  {" ${{a}} ", "a"},
		"空の値は空のまま":         {"", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, UnwrapExpr(c.in))
		})
	}

	t.Run("2つの式を繋いだ値は、どちらか一方の式に縮めない", func(t *testing.T) {
		t.Parallel()
		got := UnwrapExpr("${{ always() }} && ${{ failure() }}")
		assert.NotEqual(t, "always()", got)
		assert.NotEqual(t, "failure()", got)
	})
}

func TestStepUses(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("uses: の値を返し、無いか mapping でなければ空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "actions/checkout@x", StepUses(yamlNode(t, "uses: actions/checkout@x\n")))
			assert.Empty(t, StepUses(yamlNode(t, "run: make a\n")))
			assert.Empty(t, StepUses(yamlNode(t, "- a\n")))
			assert.Empty(t, StepUses(yamlNode(t, "uses: [a]\n")))
		})
	})
}

func TestOpaque(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		line int
		what string
	}{
		"マージキーも別名も無ければ0":            {"a: &x [b]\nc:\n  - d: e\n", 0, ""},
		"深い mapping のマージキーの行を返す":    {"a:\n  b:\n    - c: 1\n      <<: {d: 2}\n", 4, "マージキー（<<）"},
		"配列の要素の別名の行を返す":             {"a: &x 1\nb:\n  - *x\n", 3, "別名（*）"},
		"スカラーでないキーの行を返す":            {"? [a]\n: x\n", 1, "スカラーでないキー"},
		"文書の順で最初のものを返す":             {"a: &x 1\nb: *x\n<<: {c: 1}\n", 2, "別名（*）"},
		"引用符付きの << はマージキーではない":      {"'<<': x\n", 0, ""},
		"深い mapping の2つ目の同じキーの行を返す": {"a:\n  - b: 1\n    c: 2\n    b: 3\n", 4, "同じキー（b）の2つ目"},
		"別の mapping の同じキーは2つ目ではない":  {"a:\n  b: 1\nc:\n  b: 2\n", 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			line, what := Opaque(yamlNode(t, c.src))
			assert.Equal(t, c.line, line)
			assert.Equal(t, c.what, what)
		})
	}
}
