package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const insertComplete = "{\n  \"rows\": [\n    { \"n\": \"a\" },\n    { \"n\": \"b\", \"x\": [1, 2] },\n    { \"n\": \"b2\" },\n    { \"n\": \"c\" }\n  ]\n}\n"

func Test_insertByField(t *testing.T) {
	t.Parallel()

	for name, gone := range map[string][]string{"先頭": {"a"}, "途中の続く2行": {"b", "b2"}, "末尾": {"c"}, "離れた2行": {"a", "c"}, "1行だけ残る": {"a", "b", "b2"}} {
		t.Run(name+"を外して差し込むと、字面まで元に戻る", func(t *testing.T) {
			t.Parallel()

			src, err := dropByField(insertComplete, "n", gone, "rows")
			require.NoError(t, err)
			require.NotEqual(t, insertComplete, src)

			got, err := insertByField(src, insertComplete, "n", gone, "rows")
			require.NoError(t, err)
			assert.Equal(t, insertComplete, got)
		})
	}

	t.Run("object の子は、鍵ごと差し込む", func(t *testing.T) {
		t.Parallel()

		got, err := insertByField(`{"r": { "x": { "n": "a" } }}`, `{"r": { "x": { "n": "a" }, "y": { "n": "b" } }}`, "n", []string{"b"}, "r")
		require.NoError(t, err)
		assert.JSONEq(t, `{"r": { "x": { "n": "a" }, "y": { "n": "b" } }}`, got)
	})

	t.Run("既に在る行の中身を、完成の木の形へ戻さない", func(t *testing.T) {
		t.Parallel()

		got, err := insertByField(`[{ "n": "a", "new": 1 }]`, `[{ "n": "a" }, { "n": "b" }]`, "n", []string{"b"})
		require.NoError(t, err)
		assert.JSONEq(t, `[{ "n": "a", "new": 1 }, { "n": "b" }]`, got)
	})

	for name, c := range map[string]struct{ src, complete string }{
		"既に在る行":          {`[{"n": "a"}, {"n": "b"}]`, `[{"n": "a"}, {"n": "b"}]`},
		"完成の木に無い行":       {`[{"n": "a"}]`, `[{"n": "a"}]`},
		"完成の木に2つ在る行":     {`[{"n": "a"}]`, `[{"n": "b"}, {"n": "b"}]`},
		"差し込む先が空":        {`[]`, `[{"n": "b"}]`},
		"差し込む先を読めない":     {`[`, `[{"n": "b"}]`},
		"完成の木を読めない":      {`[{"n": "a"}]`, `[`},
		"差し込む先の値が文字列でない": {`[{"n": 1}]`, `[{"n": "b"}]`},
		"完成の木の値が文字列でない":  {`[{"n": "a"}]`, `[{"n": 1}, {"n": "b"}]`},
	} {
		t.Run(name+"は errShape", func(t *testing.T) {
			t.Parallel()
			_, err := insertByField(c.src, c.complete, "n", []string{"b"})
			require.ErrorIs(t, err, errShape)
		})
	}
}

func Test_insertAfter(t *testing.T) {
	t.Parallel()

	t.Run("直前の行が無ければ、その前の行の後へ入れる", func(t *testing.T) {
		t.Parallel()

		got, err := insertAfter(`[{"n": "a"}, {"n": "d"}]`, ` {"n": "c"}`, "n", "c", []string{"a", "b"})
		require.NoError(t, err)
		assert.Equal(t, `[{"n": "a"}, {"n": "c"}, {"n": "d"}]`, got)
	})

	t.Run("field の無い行を、直前の行の相手にしない", func(t *testing.T) {
		t.Parallel()

		got, err := insertAfter(`[{"m": "x"}, {"n": "a"}]`, `{"n": "c"}`, "n", "c", []string{""})
		require.NoError(t, err)
		assert.Equal(t, `[{"n": "c"},{"m": "x"}, {"n": "a"}]`, got)
	})
}

func Test_rowIDs(t *testing.T) {
	t.Parallel()

	t.Run("field の無い行は空にする", func(t *testing.T) {
		t.Parallel()

		const src = `[{"n": "a"}, {"m": "x"}]`

		rows, _, err := children(src)
		require.NoError(t, err)

		got, err := rowIDs(src, "n", rows)
		require.NoError(t, err)
		assert.Equal(t, []string{"a", ""}, got)
	})
}

func Test_indentOf(t *testing.T) {
	t.Parallel()

	t.Run("改行と字下げを返す", func(t *testing.T) {
		t.Parallel()

		const src = "[\n    {}]"

		rows, _, err := children(src)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, "\n    ", indentOf(src, rows[0]))
	})
}

func Test_count(t *testing.T) {
	t.Parallel()

	t.Run("同じ値の数を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, 2, count([]string{"a", "b", "a"}, "a"))
		assert.Zero(t, count(nil, "a"))
	})
}
