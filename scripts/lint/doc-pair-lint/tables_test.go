package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/cientry"
	"scripts/lib/doclang"
	"scripts/lib/mddoc"
	"scripts/lib/ownedattrs"
)

func Test_checkTables(t *testing.T) {
	t.Parallel()

	const (
		enHead = "| Role | Role name |\n| --- | --- |\n"
		jaHead = "| 役割 | role 名 |\n| --- | --- |\n"
	)
	table := []machineTable{{doc: "x/README.md", read: cientry.ParseReadmeRoles}}
	pairs := []pair{{doc: "x/README.md", ja: "x/README.ja.md"}}

	for name, c := range map[string]struct {
		en, ja string
		want   []string
	}{
		"項目の集合が一致すれば、並びが違っても問題は無い": {enHead + "| plan | a |\n| apply | b |\n", jaHead + "| apply | b |\n| plan | a |\n", nil},
		"訳の行の欠けを名指す":               {enHead + "| plan | a |\n| apply | b |\n", jaHead + "| plan | a |\n", []string{"x/README.ja.md: 機械が読む表の項目が正本と食い違います（正本にだけ在る: apply）"}},
		"訳の余りを名指す":                 {enHead + "| plan | a |\n", jaHead + "| plan | a |\n| unlock | b |\n", []string{"x/README.ja.md: 機械が読む表の項目が正本と食い違います（訳にだけ在る: unlock）"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			write(t, root, "x/README.md", c.en)
			write(t, root, "x/README.ja.md", c.ja)
			got, err := checkTables(root, pairs, table)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	for name, c := range map[string]struct{ en, ja, want string }{
		"正本の表を読めなければ、正本を名指す": {"# x\n", jaHead + "| plan | a |\n", "x/README.md: 機械が読む表を読めません"},
		"訳の表が英語の見出しなら、訳を名指す": {enHead + "| plan | a |\n", enHead + "| plan | a |\n", "x/README.ja.md: 機械が読む表を読めません"},
		"訳の表が0行なら、訳を名指す":     {enHead + "| plan | a |\n", jaHead, "x/README.ja.md: 機械が読む表を読めません"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			write(t, root, "x/README.md", c.en)
			write(t, root, "x/README.ja.md", c.ja)
			got, err := checkTables(root, pairs, table)
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Contains(t, got[0], c.want)
		})
	}

	t.Run("対が無ければ、照らさずに通さない", func(t *testing.T) {
		t.Parallel()
		got, err := checkTables(t.TempDir(), nil, table)
		require.NoError(t, err)
		assert.Equal(t, []string{"x/README.md: 機械が読む表を持つ文書に、正本と訳の対がありません"}, got)
	})

	t.Run("対のどちらかを読めなければ mddoc.ErrRead", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		_, err := checkTables(root, pairs, table)
		require.ErrorIs(t, err, mddoc.ErrRead)
		write(t, root, "x/README.md", enHead+"| plan | a |\n")
		_, err = checkTables(root, pairs, table)
		require.ErrorIs(t, err, mddoc.ErrRead)
	})
}

func Test_diffSet(t *testing.T) {
	t.Parallel()

	assert.Empty(t, diffSet(nil, nil))
	assert.Empty(t, diffSet([]string{"a", "b"}, []string{"b", "a"}))
	assert.Equal(t, "正本にだけ在る: a、c", diffSet([]string{"a", "b", "c"}, []string{"b"}))
	assert.Equal(t, "訳にだけ在る: d", diffSet([]string{"b"}, []string{"b", "d"}))
}

func Test_machineTables(t *testing.T) {
	t.Parallel()

	t.Run("組を type と属性をつないだ項目にする", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		row := "| --- | --- | --- |\n| `aws_x` | `y` | z |\n"
		write(t, root, ownedattrs.File, ownedattrs.HeaderRow(doclang.Current)+"\n"+row)
		write(t, root, "ja.md", ownedattrs.HeaderRow(doclang.Japanese)+"\n"+row+"| `aws_x` | `w` | z |\n")
		got, err := checkTables(root, []pair{{doc: ownedattrs.File, ja: "ja.md"}}, machineTables[:1])
		require.NoError(t, err)
		assert.Equal(t, []string{"ja.md: 機械が読む表の項目が正本と食い違います（訳にだけ在る: aws_x.w）"}, got)
	})

	// 写しと正本のずれを検出する検査は、正本の実物を読んでよい（ADR-0702 決定17）。
	t.Run("一覧の文書は、どれも正本の言語の表として読める", func(t *testing.T) {
		t.Parallel()
		require.NotEmpty(t, machineTables)
		for _, m := range machineTables {
			src, err := mddoc.ReadRegular(filepath.Join("..", "..", ".."), m.doc)
			require.NoError(t, err)
			got, err := m.read(doclang.Current, src)
			require.NoError(t, err)
			assert.NotEmpty(t, got)
		}
	})
}
