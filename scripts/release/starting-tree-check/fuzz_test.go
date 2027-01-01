package main

import (
	"slices"
	"strings"
	"testing"
)

// FuzzTables は、tables が panic せずに返り、見出しの数が入力の行の数を越えないことを見る。
// compareEgress と compareMake も panic せずに返る。
func FuzzTables(f *testing.F) {
	for _, s := range []string{"", "[class.a]\nhosts = [\"a\"]\n", "[job.\"x.yaml:y\"]\nclasses = [\n  \"aws\",\n]", "[a.b]\n[a.b]", "[[x]]"} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		order, rows := tables(s)
		if len(order) > len(s) || len(rows) > len(order)+1 {
			t.Fatalf("見出し %d 個、表 %d 個は入力より多い", len(order), len(rows))
		}

		_ = compareEgress(s, s)
		_ = compareMake(s, s)
	})
}

// FuzzParseRaw は、git の差分のどの行も、変更か所見のどちらか1つになることを見る。
func FuzzParseRaw(f *testing.F) {
	line := raw("100644", "100644", "M", "a")
	for _, s := range []string{"", line, line + "x\n" + line, strings.TrimSuffix(line, "\n"), "\n"} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		changes, bad := parseRaw(s)
		if n := len(slices.Collect(strings.Lines(s))); len(changes)+len(bad) != n {
			t.Fatalf("変更 %d 件と所見 %d 件が、入力の %d 行と合わない", len(changes), len(bad), n)
		}
	})
}
