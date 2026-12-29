package main

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const someID = "0123456789abcdef0123456789abcdef01234567"

func Test_addRecord(t *testing.T) {
	t.Parallel()

	t.Run("HEAD の tree の hash を足す", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		want, err := tr.git("write-tree")
		require.NoError(t, err)
		require.NoError(t, addRecord(tr))
		assert.JSONEq(t, `{"complete_tree": "`+strings.TrimSpace(want)+`"}`, tr.created[recordFile])
	})

	t.Run("記録が既に在れば errShape、hash を読めなければ errRecord", func(t *testing.T) {
		t.Parallel()

		require.ErrorIs(t, addRecord(opened(t, map[string]string{recordFile: "{}"})), errShape)

		tr := opened(t, map[string]string{"a": "1"})
		tr.git = func(...string) (string, error) { return "x\n", nil }
		require.ErrorIs(t, addRecord(tr), errRecord)
		assert.Empty(t, tr.created)
	})

	t.Run("git が落ちれば、その誤りを返し、記録を足さない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{"a": "1"})
		tr.git = func(...string) (string, error) { return "", os.ErrPermission }
		require.ErrorIs(t, addRecord(tr), os.ErrPermission)
		assert.Empty(t, tr.created)
	})
}

func Test_recorded(t *testing.T) {
	t.Parallel()

	t.Run("記録の hash を返す", func(t *testing.T) {
		t.Parallel()

		got, err := recorded(opened(t, map[string]string{recordFile: `{"complete_tree": "` + someID + `"}`}))
		require.NoError(t, err)
		assert.Equal(t, someID, got)
	})

	for name, src := range map[string]string{
		"JSON でない": "{", "鍵が無い": "{}", "hash でない": `{"complete_tree": "HEAD"}`, "鍵が余分": `{"complete_tree": "` + someID + `", "x": "y"}`,
		"鍵が重なる": `{"complete_tree": "` + someID + `", "complete_tree": "` + someID + `"}`, "別の JSON が続く": `{"complete_tree": "` + someID + `"}{}`, "JSON に無い空白を挟む": "{\f\"complete_tree\": \"" + someID + "\"}", "39桁の": `{"complete_tree": "` + someID[1:] + `"}`, "41桁の": `{"complete_tree": "` + someID + `0"}`,
	} {
		t.Run(name+"記録は errRecord", func(t *testing.T) {
			t.Parallel()
			_, err := recorded(opened(t, map[string]string{recordFile: src}))
			require.ErrorIs(t, err, errRecord)
		})
	}

	t.Run("記録が無ければ errRecord", func(t *testing.T) {
		t.Parallel()
		_, err := recorded(opened(t, map[string]string{"a": ""}))
		require.ErrorIs(t, err, errRecord)
	})
}

func Test_findComplete(t *testing.T) {
	t.Parallel()

	setup := func(t *testing.T) (*tree, string, string) {
		t.Helper()

		tr := opened(t, map[string]string{".github/a": "1"})
		complete := head(t, tr.root)
		require.NoError(t, addRecord(tr))
		require.NoError(t, tr.write())
		commitAll(t, tr.root)

		next, err := openTree(tr.root, tr.git)
		require.NoError(t, err)

		return next, complete, head(t, tr.root)
	}

	t.Run("履歴から、tree が記録と一致する commit を返す", func(t *testing.T) {
		t.Parallel()

		tr, complete, _ := setup(t)
		got, err := findComplete(tr, "")
		require.NoError(t, err)
		assert.Equal(t, complete, got)
	})

	t.Run("渡した commit は、tree が一致するときだけ通す", func(t *testing.T) {
		t.Parallel()

		tr, complete, other := setup(t)
		got, err := findComplete(tr, complete)
		require.NoError(t, err)
		assert.Equal(t, complete, got)

		_, err = findComplete(tr, other)
		require.ErrorIs(t, err, errRecord)
		_, err = findComplete(tr, someID)
		require.ErrorIs(t, err, errRecord)
	})

	for name, given := range map[string]string{"名前": "HEAD", "39桁": someID[1:], "41桁": someID + "0"} {
		t.Run(name+"で渡せば errUsage", func(t *testing.T) {
			t.Parallel()

			tr, _, _ := setup(t)
			_, err := findComplete(tr, given)
			require.ErrorIs(t, err, errUsage)
		})
	}

	t.Run("祖先でなくても、tree の同じ commit は通す", func(t *testing.T) {
		t.Parallel()

		tr, complete, _ := setup(t)
		out, err := tr.git("-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit-tree", complete+"^{tree}", "-m", "別の履歴")
		require.NoError(t, err)

		other := strings.TrimSpace(out)
		require.NotEqual(t, complete, other)

		got, err := findComplete(tr, other)
		require.NoError(t, err)
		assert.Equal(t, other, got)
	})

	t.Run("記録の tree 自体の hash は、commit でないので errRecord", func(t *testing.T) {
		t.Parallel()

		tr, _, _ := setup(t)
		id, err := recorded(tr)
		require.NoError(t, err)

		_, err = findComplete(tr, id)
		require.ErrorIs(t, err, errRecord)
		require.ErrorContains(t, err, "commit ではなく")
	})

	t.Run("履歴を読めなければ、見つからないとは言わず、git の誤りを返す", func(t *testing.T) {
		t.Parallel()

		tr, _, _ := setup(t)
		tr.git = func(...string) (string, error) { return "", os.ErrPermission }
		_, err := findComplete(tr, "")
		require.ErrorIs(t, err, os.ErrPermission)
		require.NotErrorIs(t, err, errRecord)
	})

	t.Run("履歴に無ければ、渡し方を述べて errRecord", func(t *testing.T) {
		t.Parallel()

		_, err := findComplete(opened(t, map[string]string{recordFile: `{"complete_tree": "` + someID + `"}`}), "")
		require.ErrorIs(t, err, errRecord)
		require.ErrorContains(t, err, "COMPLETE=")
	})
}
