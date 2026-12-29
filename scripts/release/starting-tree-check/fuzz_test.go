package main

import "testing"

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
