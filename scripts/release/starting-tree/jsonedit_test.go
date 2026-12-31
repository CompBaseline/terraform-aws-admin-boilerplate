package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_children(t *testing.T) {
	t.Parallel()

	t.Run("path を辿り、子の字面の位置を返す", func(t *testing.T) {
		t.Parallel()

		src := `{"a": 1, "b": {"c": [ 10, {"d": "]"} ]}}`
		kids, closing, err := children(src, "b", "c")
		require.NoError(t, err)
		require.Len(t, kids, 2)
		assert.Equal(t, `{"d": "]"}`, src[kids[1].value:kids[1].end])
		assert.Equal(t, `]}}`, src[closing:])
	})

	for name, c := range map[string][]string{
		"鍵が無い":  {`{"a": {}}`, "b"},
		"鍵が重複":  {`{"a": {}, "a": {}}`, "a"},
		"途中が値":  {`{"a": 1}`, "a", "b"},
		"最後が値":  {`{"a": 1}`, "a"},
		"壊れている": {`{"a": `, "a"},
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()
			_, _, err := children(c[0], c[1:]...)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_childrenAt(t *testing.T) {
	t.Parallel()

	t.Run("途中の位置から読み、object の子に key を付ける", func(t *testing.T) {
		t.Parallel()

		src := `[0, {"k" : "v"}]`
		kids, _, err := childrenAt(src, strings.Index(src, "{"))
		require.NoError(t, err)
		require.Len(t, kids, 1)
		assert.Equal(t, "k", kids[0].key)
		assert.Equal(t, `"k" : "v"`, src[kids[0].start:kids[0].end])
	})

	t.Run("閉じていなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, _, err := childrenAt(`[1`, 0)
		require.ErrorIs(t, err, errShape)
	})

	for name, src := range map[string]string{
		"空文字列":       "",
		"文字列でない key": "{1:2}",
	} {
		t.Run(name+"は errShape", func(t *testing.T) {
			t.Parallel()
			_, _, err := childrenAt(src, 0)
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_skip(t *testing.T) {
	t.Parallel()

	t.Run("空白と区切りを飛ばし、終わりで止まる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, 4, skip(" ,\n:x", 0))
		assert.Equal(t, 2, skip("  ", 0))
	})
}

func Test_dropChildren(t *testing.T) {
	t.Parallel()

	is := func(vs ...string) func(string, string) (bool, error) {
		return func(_, v string) (bool, error) {
			for _, x := range vs {
				if x == v {
					return true, nil
				}
			}

			return false, nil
		}
	}

	for name, c := range map[string]struct {
		drop []string
		want string
		n    int
	}{
		"先頭": {[]string{"1"}, "{\n  \"a\": [\n    2,\n    3\n  ]\n}", 1},
		"途中": {[]string{"2"}, "{\n  \"a\": [\n    1,\n    3\n  ]\n}", 1},
		"末尾": {[]string{"3"}, "{\n  \"a\": [\n    1,\n    2\n  ]\n}", 1},
		"全部": {[]string{"1", "2", "3"}, "{\n  \"a\": []\n}", 3},
		"無し": {nil, "{\n  \"a\": [\n    1,\n    2,\n    3\n  ]\n}", 0},
	} {
		t.Run(name+"を外しても、残りの改行と字下げが変わらない", func(t *testing.T) {
			t.Parallel()
			got, n, err := dropChildren("{\n  \"a\": [\n    1,\n    2,\n    3\n  ]\n}", is(c.drop...), "a")
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
			assert.Equal(t, c.n, n)
		})
	}

	t.Run("空の array はそのまま返す", func(t *testing.T) {
		t.Parallel()
		got, n, err := dropChildren(`{"a": []}`, is("1"), "a")
		require.NoError(t, err)
		assert.Equal(t, `{"a": []}`, got)
		assert.Zero(t, n)
	})

	t.Run("判定の誤りを返す", func(t *testing.T) {
		t.Parallel()
		_, _, err := dropChildren(`[1]`, func(string, string) (bool, error) { return false, errShape })
		require.ErrorIs(t, err, errShape)
	})

	t.Run("指す先が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, _, err := dropChildren(`{"a": []}`, func(string, string) (bool, error) { return false, nil }, "b")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_replaceValue(t *testing.T) {
	t.Parallel()

	t.Run("値だけを替える", func(t *testing.T) {
		t.Parallel()
		got, err := replaceValue(`{"a": {"b": [], "c": 1}}`, `["x"]`, "a", "b")
		require.NoError(t, err)
		assert.Equal(t, `{"a": {"b": ["x"], "c": 1}}`, got)
	})

	t.Run("鍵が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := replaceValue(`{"a": 1}`, "2", "b")
		require.ErrorIs(t, err, errShape)
	})

	t.Run("親が object でなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := replaceValue(`{"a": 1}`, "2", "a", "b")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_appendMember(t *testing.T) {
	t.Parallel()

	t.Run("最後の子の字下げに合わせて足す", func(t *testing.T) {
		t.Parallel()
		got, err := appendMember("{\n  \"a\": 1,\n  \"b\": 2\n}", `"c": 3`)
		require.NoError(t, err)
		assert.Equal(t, "{\n  \"a\": 1,\n  \"b\": 2,\n  \"c\": 3\n}", got)
	})

	t.Run("空の object は errShape", func(t *testing.T) {
		t.Parallel()
		_, err := appendMember("{}", `"c": 3`)
		require.ErrorIs(t, err, errShape)
	})

	t.Run("足す先が object でなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := appendMember(`{"a": 1}`, `"b": 1`, "a")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_addItems(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		path []string
		want string
	}{
		"空の array は、開く行に合わせて字下げする": {"{\n  \"a\": []\n}", []string{"a"}, "{\n  \"a\": [\n    1,\n    2\n  ]\n}"},
		"在る要素の後ろに、同じ字下げで足す":        {"{\n  \"a\": [\n    0\n  ]\n}", []string{"a"}, "{\n  \"a\": [\n    0,\n    1,\n    2\n  ]\n}"},
		"1行の array は1行のまま":         {`{"a": [0, 0]}`, []string{"a"}, `{"a": [0, 0, 1, 2]}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := addItems(c.src, []string{"1", "2"}, c.path...)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("空の object に、鍵と値を足す", func(t *testing.T) {
		t.Parallel()
		got, err := addItems(`{"a": {}}`, []string{`"b": 1`}, "a")
		require.NoError(t, err)
		assert.JSONEq(t, `{"a": {"b": 1}}`, got)
	})

	t.Run("足す先が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := addItems(`{}`, []string{"1"}, "a")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_jsonRow(t *testing.T) {
	t.Parallel()

	t.Run("並びを保ち、引用符だけを逃がす", func(t *testing.T) {
		t.Parallel()
		got, err := jsonRow([][2]any{{"b", `x["y"]`}, {"a", []string{"<z>"}}, {"n", 1}})
		require.NoError(t, err)
		assert.Equal(t, `{"b": "x[\"y\"]", "a": ["<z>"], "n": 1}`, got)
	})

	t.Run("JSON にできない値は errShape", func(t *testing.T) {
		t.Parallel()
		_, err := jsonRow([][2]any{{"a", func() {}}})
		require.ErrorIs(t, err, errShape)
	})
}

func Test_valid(t *testing.T) {
	t.Parallel()

	t.Run("読めない JSON は errShape", func(t *testing.T) {
		t.Parallel()
		got, err := valid("{}\n")
		require.NoError(t, err)
		assert.Equal(t, "{}\n", got)
		_, err = valid(`{"a": 1,}`)
		require.ErrorIs(t, err, errShape)
	})
}
