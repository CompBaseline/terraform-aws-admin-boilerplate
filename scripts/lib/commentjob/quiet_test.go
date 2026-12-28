package commentjob

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	quietTerm = "(needs.a.result != 'success' || needs.a.outputs.comment-quiet != 'true' || needs.a.outputs.x-comment-status != 'success' || needs.a.outputs.y-comment-status != 'success' || needs.a.outputs.x-artifact == '' || needs.a.outputs.y-artifact == '')"
	quietStep = "      - id: quiet\n        uses: ./.github/actions/find-pr-comments\n        with:\n          github-token: ${{ secrets.GITHUB_TOKEN }}\n          markers: |\n            <!-- x -->\n            <!-- y -->\n          statuses: |\n            ${{ steps.scan.outputs.x }}\n            ${{ steps.scan.outputs.y }}\n          body-files: |\n            /tmp/x.log\n            y.md\n"
	quietIf   = "    if: always() && github.event_name == 'pull_request' && " + quietTerm + "\n"
)

// quietDoc は、2つの結果を書き、書くことが無いときに job comment を飛ばす、正しい形の workflow。
func quietDoc() string {
	post := func(n, body string) string {
		return "      - uses: ./.github/actions/upsert-pr-comment\n        with:\n          marker: '<!-- " + n + " -->'\n          status: ${{ needs.a.outputs." + n + "-comment-status }}\n          body-file: ${{ runner.temp }}/comment/" + body + "\n"
	}
	fetch := func(n string) string {
		return "      - uses: actions/download-artifact@v8\n" + strings.ReplaceAll(commentWith, "outputs.body", "outputs."+n+"-artifact")
	}
	return "on:\n  workflow_call:\njobs:\n  a:\n    runs-on: x\n    permissions:\n      contents: read\n      pull-requests: read\n    outputs:\n" +
		"      comment-quiet: ${{ steps.quiet.outputs.quiet }}\n" +
		"      x-comment-status: ${{ steps.scan.outputs.x }}\n      y-comment-status: ${{ steps.scan.outputs.y }}\n      x-status: ${{ steps.scan.outcome }}\n" +
		"      x-artifact: ${{ steps.up-x.outputs.artifact-id }}\n      y-artifact: ${{ steps.up-y.outputs.artifact-id }}\n" +
		"    steps:\n      - id: scan\n        run: make scan\n" +
		"      - id: up-x\n        uses: actions/upload-artifact@v7\n        with:\n          path: /tmp/x.log\n" +
		"      - id: up-y\n        uses: actions/upload-artifact@v7\n        with:\n          path: |\n            y.json\n            y.md\n" +
		quietStep +
		"  comment:\n    needs: [a]\n" + quietIf +
		"    runs-on: x\n    timeout-minutes: 10\n    continue-on-error: true\n    permissions:\n      contents: read\n      pull-requests: write\n" +
		"    steps:\n      - uses: actions/checkout@v4\n" + fetch("x") + fetch("y") + post("x", "x.log") + post("y", "y.md")
}

func edit(t *testing.T, src, from, to string) string {
	t.Helper()
	require.Contains(t, src, from)
	return strings.Replace(src, from, to, 1)
}

func collect() (*[]string, func(int, string, ...any)) {
	var got []string
	return &got, func(_ int, format string, args ...any) { got = append(got, fmt.Sprintf(format, args...)) }
}

func quietSource(t *testing.T) source {
	t.Helper()
	_, j := commentOf(t, quietDoc())
	s, ok := sourceOf(j)
	require.True(t, ok)
	return s
}

func TestFindings_quiet(t *testing.T) {
	t.Parallel()

	for name, src := range map[string]string{
		"飛ばす項を足した形":  quietDoc(),
		"飛ばす項を持たない形": strings.Replace(quietDoc(), " && "+quietTerm, "", 1),
	} {
		t.Run(name+"は、どちらも違反0件", func(t *testing.T) {
			t.Parallel()
			w, j := commentOf(t, src)
			got := Findings(w, j)
			assert.Empty(t, got, messages(got))
			assert.True(t, Is(w, j))
		})
	}

	for name, to := range map[string]string{
		"result を問わない":        strings.Replace(quietTerm, "needs.a.result != 'success' || ", "", 1),
		"答えを問わない":             strings.Replace(quietTerm, "needs.a.outputs.comment-quiet != 'true' || ", "", 1),
		"空の答えで飛ばす":            strings.Replace(quietTerm, "comment-quiet != 'true'", "comment-quiet == 'false'", 1),
		"2つ目の status を問わない":   strings.Replace(quietTerm, "needs.a.outputs.y-comment-status != 'success' || ", "", 1),
		"status を定数にする":       strings.Replace(quietTerm, "needs.a.outputs.y-comment-status", "'success'", 1),
		"成否の出力を問う":            strings.Replace(quietTerm, "outputs.x-comment-status", "outputs.x-status", 1),
		"1つ目の artifact を問わない": strings.Replace(quietTerm, "needs.a.outputs.x-artifact == '' || ", "", 1),
		"2つ目の artifact を問わない": strings.Replace(quietTerm, " || needs.a.outputs.y-artifact == ''", "", 1),
		"答えと別の出力を問う":          strings.Replace(quietTerm, "outputs.comment-quiet", "outputs.other", 1),
		"答えの向きを反転する":          strings.Replace(quietTerm, "comment-quiet != 'true'", "comment-quiet == 'true'", 1),
		"artifact の向きを反転する":   strings.Replace(quietTerm, "x-artifact == ''", "x-artifact != ''", 1),
		"1つ目の status を2度問う":   strings.Replace(quietTerm, "outputs.y-comment-status", "outputs.x-comment-status", 1),
		"artifact をどれも問わない":   strings.Replace(quietTerm, " || needs.a.outputs.x-artifact == '' || needs.a.outputs.y-artifact == ''", "", 1),
		"&& でつなぐ":             strings.Replace(quietTerm, " || ", " && ", 1),
		"項を重ねる":               quietTerm + " && " + quietTerm,
		"別の job を問う":          strings.Replace(quietTerm, "needs.a.result", "needs.b.result", 1),
	} {
		t.Run("飛ばす項が"+name+"と違反", func(t *testing.T) {
			t.Parallel()
			require.NotEqual(t, quietTerm, to)
			w, j := commentOf(t, edit(t, quietDoc(), quietTerm, to))
			got := Findings(w, j)
			require.Len(t, got, 1, messages(got))
			assert.Contains(t, got[0].Message, "項 `"+quietTerm+"` だけを足します")
			assert.False(t, Is(w, j), "飛んでよい job に数えない")
		})
	}

	for name, c := range map[string]struct{ from, to string }{
		"検査の step を足した job": {"      - uses: actions/checkout@v4\n", "      - uses: actions/checkout@v4\n      - run: make scan\n"},
		"名前が違う job":         {"  comment:\n", "  report:\n"},
	} {
		t.Run("飛ばす項を持っても、"+name+"は、書くだけの job に数えない", func(t *testing.T) {
			t.Parallel()
			w, j := commentOf(t, edit(t, quietDoc(), c.from, c.to))
			assert.False(t, Is(w, j))
		})
	}

	t.Run("needs を持つ検査の job が渡すなら、それが飛んでいないことの項と、飛ばす項を両方持つ", func(t *testing.T) {
		t.Parallel()
		src := edit(t, quietDoc(), "  a:\n    runs-on: x\n", "  z:\n    runs-on: x\n  a:\n    needs: [z]\n    runs-on: x\n")
		src = edit(t, src, "  comment:\n    needs: [a]\n", "  comment:\n    needs: [z, a]\n")
		w, j := commentOf(t, src)
		require.Len(t, Findings(w, j), 1)
		w, j = commentOf(t, edit(t, src, quietTerm, "needs.a.result != 'skipped' && "+quietTerm))
		got := append(Findings(w, j), QuietFindings(w)...)
		assert.Empty(t, got, messages(got))
	})

	t.Run("書く step の status が成否の出力なら、飛ばす項を受けない", func(t *testing.T) {
		t.Parallel()
		src := strings.ReplaceAll(quietDoc(), "needs.a.outputs.x-comment-status", "needs.a.outputs.x-status")
		w, j := commentOf(t, src)
		require.Len(t, Findings(w, j), 1)
	})
	// remover:begin

	t.Run("取り除いた後の木でも呼ばれるなら、その入力の項と飛ばす項を両方持つ", func(t *testing.T) {
		t.Parallel()
		src := edit(t, quietDoc(), "  workflow_call:\n", "  workflow_call:\n    inputs:\n      remove_samples:\n        type: boolean\n        default: false\n")
		w, j := commentOf(t, src)
		require.Len(t, Findings(w, j), 1, "入力の項が無い")
		w, j = commentOf(t, edit(t, src, quietTerm, "!inputs.remove_samples && "+quietTerm))
		got := Findings(w, j)
		assert.Empty(t, got, messages(got))
	})
	// remover:end
}

func TestQuietFindings(t *testing.T) {
	t.Parallel()

	other := "  b:\n    runs-on: x\n    steps:\n      - run: y\n"
	withB := func(b string) string {
		return strings.Replace(quietDoc(), "  comment:\n    needs: [a]\n", b+"  comment:\n    needs: [a, b]\n", 1)
	}

	for name, src := range map[string]string{
		"飛ばす形を最後まで持つ":                    quietDoc(),
		"掲載の判定の出力の名前が、ほかの2つの形":           strings.NewReplacer("x-comment-status", "comment-status", "y-comment-status", "comment-status-kics").Replace(quietDoc()),
		"action の step の id が quiet でない": strings.NewReplacer("id: quiet", "id: lookup", "steps.quiet.", "steps.lookup.").Replace(strings.Replace(quietDoc(), "      - id: scan\n", "      - id: other\n        run: y\n      - id: scan\n", 1)),
		"飛ばす形をどこも持たない":                   commentDoc(),
		"結果を書く job が無い":                  "on: push\njobs:\n  a:\n    runs-on: x\n",
		"ほかの検査の job が在る":                 withB(other),
		"呼ぶ job が読む権限を渡す":                withB("  b:\n    uses: ./.github/workflows/c.yaml\n    permissions:\n      pull-requests: read\n"),
	} {
		t.Run(name+"なら違反0件", func(t *testing.T) {
			t.Parallel()
			got := QuietFindings(parsed(t, src))
			assert.Empty(t, got, messages(got))
		})
	}

	noStep := strings.Replace(strings.Replace(quietDoc(), quietStep, "", 1), "      pull-requests: read\n", "", 1)
	for name, c := range map[string]struct{ src, want string }{
		"条件だけを持つ":                       {strings.Replace(noStep, "      comment-quiet: ${{ steps.quiet.outputs.quiet }}\n", "", 1), "を、最後に1つだけ持つ必要があります"},
		"出力だけを持つ":                       {strings.Replace(noStep, " && "+quietTerm, "", 1), "の if: に、項 `" + quietTerm + "` がありません"},
		"action と出力だけを持つ":               {strings.Replace(quietDoc(), " && "+quietTerm, "", 1), "の if: に、項 `" + quietTerm + "` がありません"},
		"action だけを持つ":                  {strings.Replace(strings.Replace(quietDoc(), "      comment-quiet: ${{ steps.quiet.outputs.quiet }}\n", "", 1), " && "+quietTerm, "", 1), "の if: に、項 `" + quietTerm + "` がありません"},
		"型の違う出力だけを持つ":                   {strings.Replace(commentDoc(), "    steps:\n", "    outputs:\n      comment-quiet: []\n    steps:\n", 1), "1つの検査の job への参照として読めません"},
		"印が足りない":                        {strings.Replace(quietDoc(), "            <!-- y -->\n", "", 1), "の markers が"},
		"本文が artifact の下のディレクトリに来る":     {strings.ReplaceAll(quietDoc(), "            y.md\n", "            reports/y.md\n"), "の `reports/y.md` を"},
		"comment が無く、action だけを持つ":      {"on: push\njobs:\n  a:\n    steps:\n" + quietStep, "1つの検査の job への参照として読めません"},
		"comment が無く、出力だけを持つ":           {"on: push\njobs:\n  a:\n    outputs:\n      comment-quiet: ''\n", "1つの検査の job への参照として読めません"},
		"comment の後ろの job も action を持つ": {strings.Replace(quietDoc(), "    needs: [a]\n", "    needs: [a, b]\n", 1) + strings.Replace(other, "      - run: y\n", quietStep, 1), "job `b` が、出力 `comment-quiet` か"},
		"飛ばす形を持たず、最上位が読む権限を持つ":          {"permissions:\n  pull-requests: read\n" + commentDoc(), "最上位の permissions が、Pull Request を読む権限"},
		"飛ばす形を持たず、検査の job が読む権限を持つ":     {strings.Replace(commentDoc(), "  a:\n", "  a:\n    permissions:\n      pull-requests: read\n", 1), "job `a` が、Pull Request を読む権限"},
		"書く step を読めない":                 {strings.Replace(quietDoc(), "          marker: '<!-- x -->'\n", "", 1), "1つの検査の job への参照として読めません"},
		"別の job も action を持つ":           {withB(strings.Replace(other, "      - run: y\n", quietStep, 1)), "job `b` が、出力 `comment-quiet` か"},
		"空の出力だけを持つ":                     {strings.Replace(commentDoc(), "    steps:\n", "    outputs:\n      comment-quiet: ''\n    steps:\n", 1), "1つの検査の job への参照として読めません"},
		"読む job が無い":                    {strings.ReplaceAll(noStep, "needs.a.", "needs.A."), "が読む job `A` がありません"},
		"別の job も出力を持つ":                 {withB(strings.Replace(other, "    steps:\n", "    outputs:\n      comment-quiet: 'true'\n    steps:\n", 1)), "job `b` が、出力 `comment-quiet` か"},
		"別の job が読む権限を持つ":               {withB(strings.Replace(other, "    steps:\n", "    permissions:\n      pull-requests: read\n    steps:\n", 1)), "job `b` が、Pull Request を読む権限"},
	} {
		t.Run(name+"と違反", func(t *testing.T) {
			t.Parallel()
			got := QuietFindings(parsed(t, c.src))
			require.NotEmpty(t, got)
			assert.Contains(t, messages(got), c.want)
			assert.Equal(t, "wf/a.yaml", got[0].File)
		})
	}
}

func Test_sourceOf(t *testing.T) {
	t.Parallel()

	t.Run("書くものと、渡す job を step の順に読む", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, source{
			job: "a", statuses: []string{"x-comment-status", "y-comment-status"}, artifacts: []string{"x-artifact", "y-artifact"},
			markers: []string{"<!-- x -->", "<!-- y -->"}, bodies: []string{"x.log", "y.md"},
		}, quietSource(t))
	})

	for name, c := range map[string]struct{ from, to string }{
		"status が別の job を指す":     {"needs.a.outputs.y-comment-status }}", "needs.b.outputs.y-comment-status }}"},
		"artifact が別の job を指す":   {"needs.a.outputs.y-artifact }}", "needs.b.outputs.y-artifact }}"},
		"取り出す step が決まった形でない":    {"          merge-multiple: true\n", ""},
		"書く step が status を持たない": {"          status: ${{ needs.a.outputs.x-comment-status }}\n", ""},
	} {
		t.Run(name+"なら読まない", func(t *testing.T) {
			t.Parallel()
			_, j := commentOf(t, edit(t, quietDoc(), c.from, c.to))
			_, ok := sourceOf(j)
			assert.False(t, ok)
		})
	}

	for name, uses := range map[string]string{
		"書く step":   "      - uses: ./.github/actions/upsert-pr-comment\n",
		"取り出す step": "      - uses: actions/download-artifact@v8\n",
	} {
		t.Run(name+"が無ければ読まない", func(t *testing.T) {
			t.Parallel()
			_, j := commentOf(t, strings.ReplaceAll(quietDoc(), uses, "      - uses: actions/checkout@v4\n"))
			_, ok := sourceOf(j)
			assert.False(t, ok)
		})
	}

	t.Run("書く step も取り出す step も無ければ読まない", func(t *testing.T) {
		t.Parallel()
		_, ok := sourceOf(Job{Node: yamlNode(t, "steps:\n  - uses: actions/checkout@v4\n")})
		assert.False(t, ok)
	})
}

func Test_source_addPost(t *testing.T) {
	t.Parallel()
	const post = "with:\n  marker: <!-- m -->\n  status: ${{ needs.a.outputs.comment-status }}\n  body-file: ${{ runner.temp }}/comment/x.md\n"

	for name, c := range map[string]struct {
		from, to string
		want     bool
	}{
		"掲載の判定の出力":      {"", "", true},
		"名前を後ろに持つ出力":    {"outputs.comment-status", "outputs.comment-status-kics", true},
		"名前を前に持つ出力":     {"outputs.comment-status", "outputs.md-lint-comment-status", true},
		"実行の成否の出力":      {"outputs.comment-status", "outputs.trivy-fs-status", false},
		"名前に続きが在る出力":    {"outputs.comment-status", "outputs.comment-statuses", false},
		"定数の status":    {"${{ needs.a.outputs.comment-status }}", "success", false},
		"条件を足した status": {"comment-status }}", "comment-status || 'success' }}", false},
		"印が無い":          {"  marker: <!-- m -->\n", "", false},
		"式を含む印":         {"marker: <!-- m -->", "marker: '<!-- ${{ github.job }} -->'", false},
		"コメントの形でない印":    {"marker: <!-- m -->", "marker: m", false},
		"展開先の外の本文":      {"${{ runner.temp }}/comment/x.md", "x.md", false},
		"file 名が無い本文":   {"comment/x.md", "comment/", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var s source
			assert.Equal(t, c.want, s.addPost(yamlNode(t, strings.Replace(post, c.from, c.to, 1))))
		})
	}

	t.Run("同じ出力を2度読まない", func(t *testing.T) {
		t.Parallel()
		var s source
		require.True(t, s.addPost(yamlNode(t, post)))
		assert.False(t, s.addPost(yamlNode(t, post)))
	})
}

func Test_source_addFetch(t *testing.T) {
	t.Parallel()
	fetch := yamlNode(t, "with:\n  artifact-ids: ${{ needs.a.outputs.body }}\n  path: ${{ runner.temp }}/comment\n  merge-multiple: true\n")
	var s source
	require.True(t, s.addFetch(fetch))
	assert.Equal(t, source{job: "a", artifacts: []string{"body"}}, s)
	assert.False(t, s.addFetch(fetch), "同じ artifact を2度取る")
	assert.False(t, s.addFetch(yamlNode(t, "uses: x\n")))
}

func Test_source_from(t *testing.T) {
	t.Parallel()
	var s source
	assert.True(t, s.from("a"))
	assert.True(t, s.from("a"))
	assert.False(t, s.from("b"))
}

func Test_source_term(t *testing.T) {
	t.Parallel()
	assert.Equal(t, quietTerm, quietSource(t).term())
}

func Test_readGrants(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want string
	}{
		"action の step を持つ job は読める": {quietDoc(), ""},
		"最上位は読めない":                   {"permissions:\n  pull-requests: read\n" + quietDoc(), "最上位の permissions が、Pull Request を読む権限"},
		"action を持たない job は読めない":     {strings.Replace(quietDoc(), quietStep, "", 1), "job `a` が、Pull Request を読む権限"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, add := collect()
			readGrants(parsed(t, c.src), add)
			if c.want == "" {
				assert.Empty(t, *got)
				return
			}
			require.Len(t, *got, 1)
			assert.Contains(t, (*got)[0], c.want)
		})
	}
}

func TestReadsPullRequests(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]bool{
		"pull-requests: read\n": true, "pull-requests: write\n": false, "contents: read\n": false, "read-all\n": true, "write-all\n": false,
	} {
		assert.Equal(t, want, ReadsPullRequests(yamlNode(t, src)), src)
	}
}

func Test_quietJob(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ from, to, want string }{
		"正しい形":            {"", "", ""},
		"後ろに step が在る":    {quietStep, quietStep + "      - run: y\n", "を、最後に1つだけ持つ必要があります"},
		"step を2つ持つ":      {quietStep, quietStep + strings.Replace(quietStep, "id: quiet", "id: again", 1), "を、最後に1つだけ持つ必要があります"},
		"step が id を持たない": {"      - id: quiet\n        uses: ./.github/actions/find-pr-comments\n", "      - uses: ./.github/actions/find-pr-comments\n", "の step は id を持ち"},
		"権限が read-all":    {"    permissions:\n      contents: read\n      pull-requests: read\n", "    permissions: read-all\n", "に `pull-requests: read` がありません"},
		"step が if: を持つ":  {"      - id: quiet\n", "      - id: quiet\n        if: always()\n", "の step は id を持ち"},
		"step が失敗を許す":     {"      - id: quiet\n", "      - id: quiet\n        continue-on-error: true\n", "の step は id を持ち"},
		"permissions が無い": {"    permissions:\n      contents: read\n      pull-requests: read\n", "", "に `pull-requests: read` がありません"},
		"出力が定数":           {"${{ steps.quiet.outputs.quiet }}", "'true'", "の出力 `comment-quiet` は"},
		"出力が、答えと同じ名前の id の別の step": {"      - id: quiet\n", "      - id: lookup\n", "の出力 `comment-quiet` は `${{ steps.lookup.outputs.quiet }}`"},
		"出力が別の step": {"${{ steps.quiet.outputs.quiet }}", "${{ steps.scan.outputs.quiet }}", "の出力 `comment-quiet` は"},
		"どの書く step も読まない掲載の判定が在る": {"      x-status:", "      z-comment-status:", "の掲載の判定の出力（x-comment-status、y-comment-status、z-comment-status）と"},
		"読む権限が無い": {"      pull-requests: read\n", "", "に `pull-requests: read` がありません"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := parsed(t, edit(t, quietDoc(), c.from, c.to))
			got, add := collect()
			quietJob(w.Jobs[0], quietSource(t), add)
			if c.want == "" {
				assert.Empty(t, *got)
				return
			}
			require.Len(t, *got, 1, strings.Join(*got, "\n"))
			assert.Contains(t, (*got)[0], c.want)
		})
	}
}

func Test_quietJob_missingStatus(t *testing.T) {
	t.Parallel()

	t.Run("書く step が読む出力が無ければ、出力と statuses の両方に違反", func(t *testing.T) {
		t.Parallel()
		w := parsed(t, edit(t, quietDoc(), "      x-comment-status: ${{ steps.scan.outputs.x }}\n", ""))
		got, add := collect()
		quietJob(w.Jobs[0], quietSource(t), add)
		require.Len(t, *got, 2)
		assert.Contains(t, (*got)[0], "の掲載の判定の出力（y-comment-status）と")
		assert.Contains(t, (*got)[1], "の statuses が")
	})
}

func Test_quietInputs(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		from, to string
		want     []string
	}{
		"正しい形":         {"", "", nil},
		"印が足りない":       {"            <!-- y -->\n", "", []string{"の markers が"}},
		"別の印":          {"            <!-- y -->\n", "            <!-- z -->\n", []string{"の markers が"}},
		"status が足りない": {"            ${{ steps.scan.outputs.y }}\n", "", []string{"の statuses が"}},
		"status の大文字と小文字だけが違う": {"            ${{ steps.scan.outputs.y }}\n", "            ${{ steps.scan.outputs.Y }}\n", []string{"の statuses が"}},
		"status が定数":        {"            ${{ steps.scan.outputs.y }}\n", "            success\n", []string{"の statuses が"}},
		"本文が足りない":           {"            /tmp/x.log\n            y.md\n", "            /tmp/x.log\n", []string{"の file 名が"}},
		"同じ名前の別の file":      {"            /tmp/x.log\n            y.md\n", "            x.log\n            y.md\n", []string{"の `x.log` を"}},
		"artifact に無い file": {"            /tmp/x.log\n            y.md\n", "            /tmp/x.log\n            z.md\n", []string{"の `z.md` を", "の file 名が"}},
		"ほかの入力を足す":          {"          markers: |\n", "          limit: 1\n          markers: |\n", []string{"の with: は"}},
		"別の token":          {"${{ secrets.GITHUB_TOKEN }}", "${{ secrets.OTHER }}", []string{"の with: は"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := parsed(t, edit(t, quietDoc(), c.from, c.to)).Jobs[0]
			got, add := collect()
			quietInputs(j, stepsOf(j)[quietSteps(j)[0]], quietSource(t), add)
			require.Len(t, *got, len(c.want), strings.Join(*got, "\n"))
			for i, w := range c.want {
				assert.Contains(t, (*got)[i], w)
			}
		})
	}
}

func Test_quietInputs_missingWith(t *testing.T) {
	t.Parallel()

	t.Run("with: が無ければ、入力のすべてに違反", func(t *testing.T) {
		t.Parallel()
		j := parsed(t, edit(t, quietDoc(), quietStep, "      - id: quiet\n        uses: ./.github/actions/find-pr-comments\n")).Jobs[0]
		got, add := collect()
		quietInputs(j, stepsOf(j)[quietSteps(j)[0]], quietSource(t), add)
		require.Len(t, *got, 4, strings.Join(*got, "\n"))
		for i, w := range []string{"の with: は", "の markers が", "の statuses が", "の file 名が"} {
			assert.Contains(t, (*got)[i], w)
		}
	})
}

func Test_quietInputs_statusExpr(t *testing.T) {
	t.Parallel()
	const from = "${{ steps.scan.outputs.x }}"

	for name, c := range map[string]struct {
		to   string
		want bool
	}{
		"件数を比べて語にする式": {"${{ steps.scan.outputs.n == '0' && 'success' || 'findings' }}", true},
		"2つの出力を比べる式":  {"${{ steps.scan.outputs.n == '0' && steps.scan.outputs.s == 'success' && 'success' || 'findings' }}", true},
		"定数":          {"${{ 'SUCCESS' }}", false},
		"成功の語が大文字":    {"${{ steps.scan.outputs.n == '0' && 'SUCCESS' || 'findings' }}", false},
		"評価の時点で変わる式":  {"${{ contains(toJSON(steps), 'quiet') && 'SUCCESS' || 'success' }}", false},
		"step の結果":    {"${{ steps.scan.outcome }}", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := parsed(t, strings.ReplaceAll(quietDoc(), from, c.to)).Jobs[0]
			got, add := collect()
			quietInputs(j, stepsOf(j)[quietSteps(j)[0]], quietSource(t), add)
			if c.want {
				assert.Empty(t, *got)
				return
			}
			require.Len(t, *got, 1, strings.Join(*got, "\n"))
			assert.Contains(t, (*got)[0], "の出力 `x-comment-status` は、")
		})
	}
}

func Test_uploads(t *testing.T) {
	t.Parallel()
	j := parsed(t, quietDoc()).Jobs[0]
	assert.Equal(t, [][]string{{"/tmp/x.log"}, {"y.json", "y.md"}}, uploads(j, []string{"x-artifact", "y-artifact"}))
	assert.Equal(t, [][]string{{"/tmp/x.log"}}, uploads(j, []string{"x-artifact"}), "取り出さない artifact の path: は数えない")
	assert.Empty(t, uploads(j, []string{"x-status", "none"}))
	url := parsed(t, edit(t, quietDoc(), "steps.up-x.outputs.artifact-id", "steps.up-x.outputs.artifact-url")).Jobs[0]
	assert.Empty(t, uploads(url, []string{"x-artifact"}), "ID でない出力")
	j = parsed(t, edit(t, quietDoc(), "id: up-x\n        uses: actions/upload-artifact@v7", "id: up-x\n        uses: actions/cache@v5")).Jobs[0]
	assert.Empty(t, uploads(j, []string{"x-artifact"}), "artifact を送らない step")
}

func Test_atRoot(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		f     string
		paths []string
		want  bool
	}{
		"1つの file": {"/tmp/x.log", []string{"/tmp/x.log"}, true},
		"同じディレクトリの file と、その下のディレクトリ": {"x.md", []string{"tmp/out/", "x.md"}, true},
		"式で始まる同じディレクトリ":               {"${{ runner.temp }}/x.md", []string{"${{ runner.temp }}/x.md", "${{ runner.temp }}/y"}, true},
		"path: に無い":                  {"x.md", []string{"y.md"}, false},
		"下のディレクトリの file":             {"reports/x.md", []string{"reports/x.md", "y.json"}, false},
		"別のディレクトリの file が並ぶ":         {"/tmp/a/x.log", []string{"/tmp/a/x.log", "/tmp/y"}, false},
		"名前が前方で重なる別のディレクトリ":          {"/tmp/x.log", []string{"/tmp/x.log", "/tmpy/z"}, false},
		"相対の file と絶対の file が並ぶ":     {"x.md", []string{"x.md", "/tmp/y"}, false},
		"相対の file と home の file が並ぶ": {"x.md", []string{"x.md", "~/y"}, false},
		"相対の file と式の file が並ぶ":      {"x.md", []string{"x.md", "${{ runner.temp }}/y"}, false},
		"上のディレクトリへ出る":                {"x.md", []string{"x.md", "a/../../y"}, false},
		"式が途中に在る":                    {"reports/x.md", []string{"reports/x.md", "reports/${{ env.X }}"}, false},
		"先頭の runner.temp の後ろにも式が在る":  {"${{ runner.temp }}/x.md", []string{"${{ runner.temp }}/x.md", "${{ runner.temp }}/${{ env.X }}"}, false},
		"除く行が在る":                     {"x.md", []string{"x.md", "!x.md"}, false},
		"glob が在る":                   {"x.md", []string{"x.md", "*.json"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, atRoot(c.paths, c.f))
		})
	}
}

func Test_hasTerms(t *testing.T) {
	t.Parallel()
	j := Job{Node: yamlNode(t, "if: b && a\n")}
	assert.True(t, hasTerms(j, []string{"a", "b"}))
	assert.False(t, hasTerms(j, []string{"a"}))
	assert.False(t, hasTerms(Job{Node: yamlNode(t, "steps: []\n")}, []string{"a"}))
}

func Test_givesQuiet(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]bool{
		"outputs:\n  comment-quiet: ''\n":                            true,
		"outputs:\n  comment-quiet: x\n":                             true,
		"steps:\n  - uses: ./.github/actions/find-pr-comments\n":     true,
		"outputs:\n  comment-status: x\nsteps:\n  - uses: ./other\n": false,
	} {
		assert.Equal(t, want, givesQuiet(Job{Node: yamlNode(t, src)}), src)
	}
}

func Test_quietSteps(t *testing.T) {
	t.Parallel()
	j := Job{Node: yamlNode(t, "steps:\n  - run: a\n  - uses: ./.github/actions/find-pr-comments\n  - uses: ./.github/actions/find-pr-comments-x\n")}
	assert.Equal(t, []int{1}, quietSteps(j))
}

func Test_stepsOf(t *testing.T) {
	t.Parallel()
	assert.Len(t, stepsOf(Job{Node: yamlNode(t, "steps:\n  - run: a\n  - run: b\n")}), 2)
	assert.Empty(t, stepsOf(Job{Node: yamlNode(t, "steps: {}\n")}))
	assert.Empty(t, stepsOf(Job{Node: yamlNode(t, "runs-on: x\n")}))
}

func Test_output(t *testing.T) {
	t.Parallel()
	j := Job{Node: yamlNode(t, "outputs:\n  a: ' x '\n")}
	assert.Equal(t, "x", output(j, "a"))
	assert.Empty(t, output(j, "b"))
	assert.Empty(t, output(Job{Node: &yaml.Node{Kind: yaml.MappingNode}}, "a"))
}

func Test_statusOutputs(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"x-comment-status", "y-comment-status"}, statusOutputs(parsed(t, quietDoc()).Jobs[0]))
	assert.Empty(t, statusOutputs(Job{Node: yamlNode(t, "outputs: x\n")}))
	assert.Empty(t, statusOutputs(Job{Node: yamlNode(t, "steps: []\n")}))
}

func Test_withValue(t *testing.T) {
	t.Parallel()
	st := yamlNode(t, "with:\n  a: |\n    x\n  b: [y]\n")
	assert.Equal(t, "x", withValue(st, "a"))
	assert.Empty(t, withValue(st, "b"))
	assert.Empty(t, withValue(yamlNode(t, "run: x\n"), "a"))
}

func Test_lines(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"a", "b"}, lines(" a \n\n  b"))
	assert.Empty(t, lines(" \n"))
}

// 飛ばす形の workflow を、gate とリリースの記録が読む入口（[Read] と [Is]）でも同じに読む。
func TestIs_quiet(t *testing.T) {
	t.Parallel()
	w, err := Read("a.yaml", quietDoc())
	require.NoError(t, err)
	ids := map[string]bool{}
	for _, j := range w.Jobs {
		ids[j.ID] = Is(w, j)
	}
	assert.Equal(t, map[string]bool{"a": false, "comment": true}, ids)
}
