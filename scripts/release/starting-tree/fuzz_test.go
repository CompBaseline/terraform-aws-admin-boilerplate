package main

import (
	"slices"
	"strings"
	"testing"
)

// FuzzDropJobs は、dropJobs が panic せずに返り、エラーでないとき、残る job に消した名前が無いことを見る。
func FuzzDropJobs(f *testing.F) {
	for _, s := range []string{
		"", "jobs:\n  a:\n    x: 1\n  b:\n    needs: [a, c]\n  c: {}\n", "jobs:\n  \"a\": {}\n", "jobs: {a: {}}\n", "jobs:\n  # x\n  a:\n#\n  b:\n    needs: a\n",
	} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		out, err := dropJobs(s, []string{"a"})
		if err != nil {
			return
		}

		names, err := jobNames(out)
		if err != nil || slices.Contains(names, "a") {
			t.Fatalf("消したはずの job が残っています: %v, %v", names, err)
		}
	})
}

// FuzzSplitParts は、splitParts が行を落とさず、足さず、順も変えないことを見る。
func FuzzSplitParts(f *testing.F) {
	for _, s := range []string{"", "# a\n[class.x]\nhosts = [\"a\"]\n# b\n[job.\"y.yaml:z\"]", "[class.x", "[a.b]\n[a.b]"} {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		out, parts := splitParts(s)
		for _, p := range parts {
			_ = p.list("hosts")

			out = slices.Concat(out, p.lead, p.body)
		}

		if got := strings.Join(out, "\n"); got != s {
			t.Fatalf("つなぐと元に戻りません: %q", got)
		}
	})
}
