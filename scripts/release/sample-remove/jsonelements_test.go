package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const elementsFixture = "[\n  { \"name\": \"a\", \"x\": [1, 2] },\n  { \"name\": \"b\" },\n  { \"name\": \"c\" }\n]\n"

func Test_dropJSONElements(t *testing.T) {
	t.Parallel()

	ds := func(names ...string) []domain {
		d := domain{name: "x"}
		for _, n := range names {
			d.jsonElements = append(d.jsonElements, jsonElement{file: "e.json", name: n})
		}
		return []domain{d}
	}

	t.Run("名指した要素だけを外し、報告に加える", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTree(t, root, map[string]string{"e.json": elementsFixture})
		p := plan{writes: map[string]string{}}
		require.NoError(t, dropJSONElements(root, ds("a", "c"), &p))
		assert.Equal(t, "[\n  { \"name\": \"b\" }\n]\n", p.writes["e.json"])
		assert.Equal(t, []string{"e.json: a", "e.json: c"}, p.droppedJSONKeys)
	})

	t.Run("名指しが無ければ何も書き換えない", func(t *testing.T) {
		t.Parallel()
		p := plan{writes: map[string]string{}}
		require.NoError(t, dropJSONElements(t.TempDir(), ds(), &p))
		assert.Empty(t, p.writes)
	})

	t.Run("1つでも外せなければ plan に何も加えない", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTree(t, root, map[string]string{"e.json": elementsFixture})
		p := plan{writes: map[string]string{}}
		require.ErrorIs(t, dropJSONElements(root, ds("a", "z"), &p), errJSONElement)
		assert.Empty(t, p.writes)
		assert.Empty(t, p.droppedJSONKeys)
	})

	t.Run("後のファイルで外せなければ、先のファイルの書き換えも加えない", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTree(t, root, map[string]string{"e.json": elementsFixture, "f.json": elementsFixture})
		p := plan{writes: map[string]string{}}
		two := append(ds("a"), domain{name: "y", jsonElements: []jsonElement{{file: "f.json", name: "z"}}})
		require.ErrorIs(t, dropJSONElements(root, two, &p), errJSONElement)
		assert.Empty(t, p.writes)
		assert.Empty(t, p.droppedJSONKeys)
	})

	t.Run("先に計画した書き換えの上から外す", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeTree(t, root, map[string]string{"e.json": elementsFixture})
		p := plan{writes: map[string]string{"e.json": `[{"name": "a"}, {"name": "new"}]`}}
		require.NoError(t, dropJSONElements(root, ds("a"), &p))
		assert.Equal(t, `[ {"name": "new"}]`, p.writes["e.json"])
	})

	t.Run("ファイルが無ければ errRead", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, dropJSONElements(t.TempDir(), ds("a"), &plan{writes: map[string]string{}}), errRead)
	})
}

func Test_removeElement(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ raw, drop, want string }{
		"最初の要素":   {elementsFixture, "a", "[\n  { \"name\": \"b\" },\n  { \"name\": \"c\" }\n]\n"},
		"途中の要素":   {elementsFixture, "b", "[\n  { \"name\": \"a\", \"x\": [1, 2] },\n  { \"name\": \"c\" }\n]\n"},
		"最後の要素":   {elementsFixture, "c", "[\n  { \"name\": \"a\", \"x\": [1, 2] },\n  { \"name\": \"b\" }\n]\n"},
		"ただ1つの要素": {`[{"name": "a"}]`, "a", `[]`},
	} {
		t.Run(name+"を外す", func(t *testing.T) {
			t.Parallel()
			got, err := removeElement([]byte(c.raw), c.drop)
			require.NoError(t, err)
			assert.Equal(t, c.want, string(got))
		})
	}

	for name, c := range map[string]struct {
		raw  string
		want error
	}{
		"0件":             {`[{"name": "b"}]`, errJSONElement},
		"空の配列":           {`[]`, errJSONElement},
		"複数":             {`[{"name": "a"}, {"name": "b"}, {"name": "a"}]`, errJSONElement},
		"name の無い要素が混ざる": {`[{"name": "a"}, {}]`, errJSONShape},
		"null の要素が混ざる":   {`[{"name": "a"}, null]`, errJSONShape},
		"name が空の要素が混ざる": {`[{"name": "a"}, {"name": ""}]`, errJSONShape},
		"配列でない":          {`{"name": "a"}`, errJSONShape},
		"JSON として読めない":   {`[{"name": "a"},]`, errJSONShape},
	} {
		t.Run(name+"なら落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := removeElement([]byte(c.raw), "a")
			require.ErrorIs(t, err, c.want)
		})
	}
}

func Test_elements(t *testing.T) {
	t.Parallel()

	t.Run("書かれた順で name を返す", func(t *testing.T) {
		t.Parallel()
		got, err := elements([]byte(elementsFixture))
		require.NoError(t, err)
		require.Len(t, got, 3)
		assert.Equal(t, "a", got[0].name)
	})

	t.Run("要素が object でなければ errJSONShape", func(t *testing.T) {
		t.Parallel()
		_, err := elements([]byte(`["a"]`))
		require.ErrorIs(t, err, errJSONShape)
	})
}

func Test_elementTexts(t *testing.T) {
	t.Parallel()

	t.Run("位置が指す字面を返す", func(t *testing.T) {
		t.Parallel()
		raw := []byte(`[{"name": "a"}, {"name": "b"}]`)
		spans, err := elements(raw)
		require.NoError(t, err)
		assert.Equal(t, []string{`{"name": "a"}`, `{"name": "b"}`}, elementTexts(raw, spans))
	})
}
