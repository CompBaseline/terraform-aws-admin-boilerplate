package tffiles

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_IsConfigName(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{
		"main.tf": true, "a.tf.json": true, "x.tftest.hcl": true, "x.tftest.json": true,
		"README.md": false, ".terraform.lock.hcl": false, "x.tftpl": false, "tf": false,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, want, IsConfigName(name))
		})
	}
}
