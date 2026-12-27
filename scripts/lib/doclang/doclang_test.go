package doclang

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_Pick(t *testing.T) {
	t.Parallel()

	t.Run("言語の側の値を返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "Role", Pick(English, "Role", "役割"))
		assert.Equal(t, "役割", Pick(Japanese, "Role", "役割"))
	})

	t.Run("知らない言語は panic する", func(t *testing.T) {
		t.Parallel()
		assert.Panics(t, func() { Pick(Lang("fr"), 1, 2) })
		assert.Panics(t, func() { Pick(Lang(""), 1, 2) })
	})

	t.Run("正本の言語は、知っている言語である", func(t *testing.T) {
		t.Parallel()
		assert.NotPanics(t, func() { Pick(Current, 1, 2) })
	})
}
