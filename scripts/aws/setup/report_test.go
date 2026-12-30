package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/xerrors"
)

func Test_newReport(t *testing.T) {
	t.Parallel()

	t.Run("見出しを出す", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		newReport(&out, "T")
		assert.Equal(t, "# T\n", out.String())
	})
}

func Test_report_check(t *testing.T) {
	t.Parallel()

	t.Run("真は ✅、偽は ❌ を付けて数える", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		r := newReport(&out, "T")
		r.check(true, "a")
		r.check(false, "b")
		assert.Equal(t, "# T\n✅ a\n❌ b\n", out.String())
		assert.Equal(t, 2, r.count)
		assert.Equal(t, 1, r.ngs)
	})
}

func Test_report_ng(t *testing.T) {
	t.Parallel()

	t.Run("❌ として数える", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		r := newReport(&out, "T")
		r.ng("x")
		require.ErrorIs(t, r.result(), errNG)
		assert.Contains(t, out.String(), "❌ x\n")
	})
}

func Test_report_result(t *testing.T) {
	t.Parallel()

	t.Run("すべて ✅ なら nil", func(t *testing.T) {
		t.Parallel()

		r := newReport(&bytes.Buffer{}, "T")
		r.check(true, "a")
		require.NoError(t, r.result())
	})

	t.Run("1件も確かめていなければ errNG", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		r := newReport(&out, "T")
		require.ErrorIs(t, r.result(), errNG)
		assert.Contains(t, out.String(), "❌ 確かめた項目がありません")
	})

	t.Run("確かめていないものが在れば、成否を変えずに、終わりの行で件数と名前を挙げる", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		r := newReport(&out, "T")
		r.check(true, "a")
		r.unverified("x")
		r.unverified("y")
		require.NoError(t, r.result())
		assert.True(t, strings.HasSuffix(out.String(), "⚠️ 途中の段の確認です。確かめていないものが 2 件在ります: x、y\n"))

		r.ng("b")
		require.ErrorIs(t, r.result(), errNG)
	})

	t.Run("確かめていないものを挙げただけなら errNG", func(t *testing.T) {
		t.Parallel()

		r := newReport(&bytes.Buffer{}, "T")
		r.unverified("x")
		require.ErrorIs(t, r.result(), errNG)
	})
}

func Test_report_unverified(t *testing.T) {
	t.Parallel()

	t.Run("✅ の付かない行で出し、確かめた件数に入れない", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer

		r := newReport(&out, "T")
		r.unverified("x")
		assert.Equal(t, "# T\n  確かめていません: x\n", out.String())
		assert.Zero(t, r.count)
	})
}

func Test_unreadable(t *testing.T) {
	t.Parallel()

	t.Run("失敗が無ければ、行の文をそのまま返す", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "行", unreadable("行", nil))
	})

	t.Run("失敗が在れば、読めないと添える", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "行（読めない: x）", unreadable("行", xerrors.New("x")))
	})
}

func Test_setDiff(t *testing.T) {
	t.Parallel()

	t.Run("足りないものと余るものを整列して返し、余るものの重複をまとめる", func(t *testing.T) {
		t.Parallel()

		missing, extra := setDiff([]string{"b", "a", "c"}, []string{"c", "z", "y", "z"})
		assert.Equal(t, []string{"a", "b"}, missing)
		assert.Equal(t, []string{"y", "z"}, extra)
	})
}
