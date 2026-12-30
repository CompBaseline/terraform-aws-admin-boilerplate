// Package tffiles は、Terraform が構成ファイルとして読む名前の決まりを持つ。
package tffiles

import (
	"slices"
	"strings"
)

// configSuffixes は、Terraform が構成ファイルとして読む名前の接尾辞。
var configSuffixes = []string{".tf", ".tf.json", ".tftest.hcl", ".tftest.json"}

// IsConfigName は、名前 name が構成ファイルの接尾辞で終わるかを返す。
func IsConfigName(name string) bool {
	return slices.ContainsFunc(configSuffixes, func(s string) bool { return strings.HasSuffix(name, s) })
}
