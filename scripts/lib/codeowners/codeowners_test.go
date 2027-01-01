package codeowners

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSoleUser(t *testing.T) {
	t.Parallel()

	got, err := SoleUser(strings.NewReader("# CODEOWNERS\n* @owner\n.github/ @owner\n"))
	require.NoError(t, err)
	require.Equal(t, "owner", got)

	for _, input := range []string{"", "*\n", "* @org/team\n", "* @owner @other\n", strings.Repeat("x", 70*1024)} {
		_, err := SoleUser(strings.NewReader(input))
		require.Error(t, err)
	}
}
