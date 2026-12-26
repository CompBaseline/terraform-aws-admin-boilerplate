package main

import (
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

	for name, c := range map[string]struct {
		en, ja string
		want   []string
	}{
		"正本に表が無ければ、正本を名指す":              {"# x\n", jaHead + "| plan | a |\n", []string{"x/README.md: 機械が読む表を読めません: role の表の見出しの行が 0 行です"}},
		"訳の表が英語の見出しなら、訳を名指す":            {enHead + "| plan | a |\n", enHead + "| plan | a |\n", []string{"x/README.ja.md: 機械が読む表を読めません: role の表の見出しの行が 0 行です"}},
		"訳の表が行をまたぐ HTML コメントの中なら、訳を名指す": {enHead + "| plan | a |\n", "<!--\n" + jaHead + "| plan | a |\n\n-->\n", []string{"x/README.ja.md: 機械が読む表を読めません: 1 行目: HTML コメントは1行の中で閉じてください"}},
		"両方を読めなければ、両方を名指す":              {"# x\n", jaHead, []string{"x/README.md: 機械が読む表を読めません: role の表の見出しの行が 0 行です", "x/README.ja.md: 機械が読む表を読めません: 1 行目: role の表が0行です"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			write(t, root, "x/README.md", c.en)
			write(t, root, "x/README.ja.md", c.ja)
			got, err := checkTables(root, pairs, table)
			require.NoError(t, err)
			require.Len(t, got, len(c.want), "%v", got)
			for i, w := range c.want {
				assert.Contains(t, got[i], w)
			}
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

	const (
		row   = "| --- | --- | --- |\n| `aws_x` | `y` | z |\n"
		roles = "| --- | --- |\n| plan | a |\n"
	)
	root := t.TempDir()
	write(t, root, ownedattrs.File, ownedattrs.HeaderRow(doclang.English)+"\n"+row)
	write(t, root, "attrs.ja.md", ownedattrs.HeaderRow(doclang.Japanese)+"\n"+row+"| `aws_x` | `w` | z |\n")
	write(t, root, cientry.ReadmeRolesFile, "| Role | Role name |\n"+roles+"| apply | b |\n")
	write(t, root, "roles.ja.md", "| 役割 | role 名 |\n"+roles)
	got, err := checkTables(root, []pair{{doc: ownedattrs.File, ja: "attrs.ja.md"}, {doc: cientry.ReadmeRolesFile, ja: "roles.ja.md"}}, machineTables)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"attrs.ja.md: 機械が読む表の項目が正本と食い違います（訳にだけ在る: aws_x.w）",
		"roles.ja.md: 機械が読む表の項目が正本と食い違います（正本にだけ在る: apply）",
	}, got)
}
