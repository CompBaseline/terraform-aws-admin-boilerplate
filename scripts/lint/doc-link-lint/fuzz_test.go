package main

import "testing"

// FuzzNaiveLinkCount は、素朴な数え（naiveLinkCount）が任意の入力で panic せずに返り、件数が負にならないことを固定します。
func FuzzNaiveLinkCount(f *testing.F) {
	for _, seed := range []string{
		"[長い\n文字](x)\n",
		"```a`b\n[x](y)\n````\n```\n",
		"<!-- [a](b)\n```\n--> [c](d \"e ]( f\")\n",
		"`` ` `` \\[a](b) <a href=c>",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, content string) {
		if n := naiveLinkCount(content, 0); n < 0 {
			t.Fatalf("素朴な数えが負です: %d", n)
		}
	})
}
