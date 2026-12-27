package commentjob

import (
	"cmp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"scripts/lib/harden"
	"scripts/lib/lintreport"
	"scripts/lib/yamlnode"
)

const (
	commentIf    = "    if: always() && github.event_name == 'pull_request'\n"
	commentWrite = "      - if: " + harden.Guard + " && always()\n        continue-on-error: true\n        uses: ./.github/actions/upsert-pr-comment\n"
	commentFetch = "      - if: " + harden.Guard + " && always() && needs.a.outputs.body != ''\n        uses: actions/download-artifact@v8\n" + commentWith
	commentWith  = "        with:\n          artifact-ids: ${{ needs.a.outputs.body }}\n          path: ${{ runner.temp }}/comment\n          merge-multiple: true\n"
)

// commentSrc は、job needs を待つ、正しい形の結果を書く job の YAML です。jobs: の並びの末尾に続ける。
func commentSrc(needs string) string {
	return "  comment:\n    needs: [" + needs + "]\n" + commentIf +
		"    runs-on: x\n    timeout-minutes: 10\n    continue-on-error: true\n    permissions:\n      contents: read\n      pull-requests: write\n" +
		"    steps:\n      - uses: actions/checkout@v4\n" + commentFetch + commentWrite
}

func commentDoc() string {
	return "on:\n  workflow_call:\njobs:\n  a:\n    runs-on: x\n    steps:\n      - id: scan\n        run: make scan\n" + commentSrc("a")
}

func triple() string {
	return strings.Join(harden.Render("        uses: "+harden.Action+"@x", nil), "\n") + "\n"
}

func parsed(t *testing.T, src string) Workflow {
	t.Helper()
	w, err := Read("wf/a.yaml", src)
	require.NoError(t, err)
	return w
}

func commentOf(t *testing.T, src string) (Workflow, Job) {
	t.Helper()
	w := parsed(t, src)
	return w, w.Jobs[len(w.Jobs)-1]
}

func yamlNode(t *testing.T, src string) *yaml.Node {
	t.Helper()
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(src), &doc))
	return doc.Content[0]
}

func messages(findings []lintreport.Finding) string {
	out := make([]string, 0, len(findings))
	for _, f := range findings {
		out = append(out, f.Message)
	}
	return strings.Join(out, "\n")
}

func TestRead(t *testing.T) {
	t.Parallel()

	t.Run("job を書かれた順に、行とともに返す", func(t *testing.T) {
		t.Parallel()
		w := parsed(t, commentDoc())
		require.Len(t, w.Jobs, 2)
		assert.Equal(t, "a", w.Jobs[0].ID)
		assert.Equal(t, ID, w.Jobs[1].ID)
		assert.Equal(t, 9, w.Jobs[1].Line)
		assert.Equal(t, commentDoc(), w.Source)
	})

	for name, c := range map[string]struct {
		src  string
		want error
	}{
		"jobs: が無い":         {"on: push\n", ErrJobs},
		"jobs: が並び":         {"jobs: [a]\n", ErrJobs},
		"job が mapping でない": {"jobs:\n  a: x\n", ErrJobs},
		"step に同じキーが2つ在る":   {"jobs:\n  a:\n    steps:\n      - run: x\n        run: y\n", yamlnode.ErrOpaque},
		"最上位が mapping でない":  {"- a\n", yamlnode.ErrRoot},
	} {
		t.Run(name+"なら誤り", func(t *testing.T) {
			t.Parallel()
			_, err := Read("a.yaml", c.src)
			require.ErrorIs(t, err, c.want)
		})
	}
}

func TestJob_get(t *testing.T) {
	t.Parallel()
	_, j := commentOf(t, commentDoc())
	k, v := j.get("timeout-minutes")
	require.NotNil(t, k)
	assert.Equal(t, "10", v.Value)
	k, _ = j.get("env")
	assert.Nil(t, k)
}

func TestIs(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want bool
	}{
		"正しい形の job comment":      {commentDoc(), true},
		"形が同じでも名前が違う job":        {strings.Replace(commentDoc(), "  comment:\n", "  report:\n", 1), false},
		"検査の step を持つ、名前だけの job": {commentDoc() + "      - run: make x\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, j := commentOf(t, c.src)
			assert.Equal(t, c.want, Is(w, j))
		})
	}
}

func TestFindings(t *testing.T) {
	t.Parallel()

	for name, src := range map[string]string{
		"正しい形":           commentDoc(),
		"if: の項の順序は問わない": strings.Replace(commentDoc(), commentIf, "    if: ${{ github.event_name == 'pull_request' && always() }}\n", 1),
		"三つ組を持つ":         strings.Replace(commentDoc(), "    steps:\n      - uses: actions/checkout", "    steps:\n"+triple()+"      - uses: actions/checkout", 1),
	} {
		t.Run(name+"なら違反0件", func(t *testing.T) {
			t.Parallel()
			w, j := commentOf(t, src)
			got := Findings(w, j)
			assert.Empty(t, got, messages(got))
		})
	}

	for name, c := range map[string]struct{ from, to, want string }{
		"ほかの key を足す":               {"    timeout-minutes: 10\n", "    timeout-minutes: 10\n    env: {}\n", "に置ける key は"},
		"needs が無い":                 {"    needs: [a]\n", "", "の needs に"},
		"needs が空":                  {"    needs: [a]\n", "    needs: []\n", "の needs に"},
		"needs が無い job を待つ":         {"    needs: [a]\n", "    needs: [a, b]\n", "の needs に"},
		"if: が無い":                   {commentIf, "", "の if: は `always() && github.event_name == 'pull_request'` にします"},
		"if: が always() だけ":         {commentIf, "    if: always()\n", "の if: は"},
		"if: に項を足す":                 {commentIf, strings.TrimSuffix(commentIf, "\n") + " && x\n", "の if: は"},
		"if: に || を足す":              {commentIf, strings.TrimSuffix(commentIf, "\n") + " || x\n", "の if: は"},
		"continue-on-error が無い":     {"    continue-on-error: true\n    permissions", "    permissions", "に `continue-on-error: true` がありません"},
		"continue-on-error が false": {"    continue-on-error: true\n    permissions", "    continue-on-error: false\n    permissions", "に `continue-on-error: true` がありません"},
		"権限を足す":                     {"      pull-requests: write\n", "      pull-requests: write\n      actions: read\n", "の permissions は `contents: read`、`pull-requests: write` だけにします"},
		"権限が write-all":             {"    permissions:\n      contents: read\n      pull-requests: write\n", "    permissions: write-all\n", "の permissions は"},
		"run: の step を足す":           {commentFetch, commentFetch + "      - run: make x\n", "に、結果を取って書くほかの step があります"},
		"ほかの action を足す":            {commentFetch, commentFetch + "      - uses: x/y@v1\n", "に、結果を取って書くほかの step があります"},
		"名前が前方一致する action を足す":      {commentFetch, commentFetch + "      - uses: actions/checkout-x@v1\n", "に、結果を取って書くほかの step があります"},
		"本文を取る step が無い":            {commentFetch, "", "に、本文を取る step"},
		"本文を workspace へ展開する":       {"${{ runner.temp }}/comment", ".", "の actions/download-artifact の with: は"},
		"展開先を書かない":                  {"          path: ${{ runner.temp }}/comment\n", "", "の actions/download-artifact の with: は"},
		"artifact を name で名指す":      {"          artifact-ids: ${{ needs.a.outputs.body }}\n", "          name: body\n", "の actions/download-artifact の with: は"},
		"権限を書かない":                   {"    permissions:\n      contents: read\n      pull-requests: write\n", "", "の permissions は"},
		"書く step の後にほかの action を足す": {commentWrite, commentWrite + "      - uses: x/y@v1\n", "に、結果を取って書くほかの step があります"},
		"書く step が無い":               {commentWrite, "", "に、Pull Request へ書く step"},
	} {
		t.Run(name+"と違反", func(t *testing.T) {
			t.Parallel()
			src := strings.Replace(commentDoc(), c.from, c.to, 1)
			require.NotEqual(t, commentDoc(), src)
			w, j := commentOf(t, src)
			got := Findings(w, j)
			require.Len(t, got, 1, messages(got))
			assert.Equal(t, "wf/a.yaml", got[0].File)
			assert.Contains(t, got[0].Message, "結果を Pull Request へ書く job `comment` "+c.want)
		})
	}
}

func TestAdder(t *testing.T) {
	t.Parallel()

	var got []lintreport.Finding
	Adder("a.yaml", &got)(3, "の %s", "x")
	assert.Equal(t, []lintreport.Finding{{File: "a.yaml", Line: 3, Message: "結果を Pull Request へ書く job `comment` の x"}}, got)
}

func Test_terms(t *testing.T) {
	t.Parallel()

	t.Run("待つ job を持つ検査の job が無ければ、always() とイベントだけ", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"always()", PullRequest}, terms(parsed(t, commentDoc())))
	})

	t.Run("needs を持つ検査の job が飛んでいないことを足す", func(t *testing.T) {
		t.Parallel()
		src := commentDoc() + "  b:\n    needs: a\n    runs-on: x\n"
		assert.Equal(t, []string{"always()", PullRequest, "needs.b.result != 'skipped'"}, terms(parsed(t, src)))
	})
	// remover:begin

	t.Run("取り除いた後の木でも呼ばれるなら、その入力でないことを足す", func(t *testing.T) {
		t.Parallel()
		src := strings.Replace(commentDoc(), "  workflow_call:\n", "  workflow_call:\n    inputs:\n      remove_samples:\n        type: boolean\n        default: false\n", 1)
		assert.Equal(t, []string{"always()", PullRequest, "!inputs.remove_samples"}, terms(parsed(t, src)))
	})
	// remover:end
}

func Test_sameTerms(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want bool
	}{
		"順序だけが違う": {"b && a\n", true},
		"項が足りない":  {"a\n", false},
		"項が重なる":   {"a && b && b\n", false},
		"または":     {"a || b\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, sameTerms(yamlNode(t, c.src), []string{"a", "b"}))
		})
	}

	t.Run("if: が無い", func(t *testing.T) {
		t.Parallel()
		assert.False(t, sameTerms(nil, []string{"a", "b"}))
	})
}

func Test_sameSet(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		a, b []string
		want bool
	}{
		"順序だけが違う": {[]string{"b", "a"}, []string{"a", "b"}, true},
		"片方に足りない": {[]string{"b", "a"}, []string{"a"}, false},
		"重なりを数える": {[]string{"a", "a"}, []string{"a", "b"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, sameSet(c.a, c.b))
		})
	}

	t.Run("渡した並びを変えない", func(t *testing.T) {
		t.Parallel()
		a := []string{"b", "a"}
		sameSet(a, []string{"a", "b"})
		assert.Equal(t, []string{"b", "a"}, a)
	})
}

func Test_needsAllOthers(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		needs string
		want  bool
	}{
		"ほかの job をすべて並べる": {"[b, a]\n", true},
		"待たない job が在る":    {"a\n", false},
		"同じ job を2度並べる":   {"[a, b, b]\n", false},
		"並びとして読めない":       {"{a: b}\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := parsed(t, commentDoc()+"  b:\n    runs-on: x\n")
			assert.Equal(t, c.want, needsAllOthers(w, yamlNode(t, c.needs)))
		})
	}

	t.Run("needs が無い", func(t *testing.T) {
		t.Parallel()
		assert.False(t, needsAllOthers(parsed(t, commentDoc()), nil))
	})

	t.Run("待つ検査の job が1つも無い", func(t *testing.T) {
		t.Parallel()
		w := parsed(t, "on: workflow_call\njobs:\n"+commentSrc(""))
		assert.False(t, needsAllOthers(w, yamlNode(t, "[]\n")))
	})
}

func Test_stepFindings(t *testing.T) {
	t.Parallel()

	find := func(t *testing.T, src string) (lines []int, msgs []string) {
		t.Helper()
		w, j := commentOf(t, src)
		stepFindings(w, j, func(line int, format string, _ ...any) {
			lines = append(lines, line)
			msgs = append(msgs, format)
		})
		return lines, msgs
	}

	t.Run("取って書くだけなら違反0件", func(t *testing.T) {
		t.Parallel()
		_, msgs := find(t, commentDoc())
		assert.Empty(t, msgs)
	})

	t.Run("書く action の uses: と run: を併せ持つ step は、その行に違反", func(t *testing.T) {
		t.Parallel()
		lines, msgs := find(t, commentDoc()+"        run: make x\n")
		require.Len(t, msgs, 1)
		assert.Equal(t, 26, lines[0])
	})

	t.Run("steps を読めなければ、job の行に違反", func(t *testing.T) {
		t.Parallel()
		lines, msgs := find(t, "on: workflow_call\njobs:\n  comment:\n    steps: {}\n")
		require.Len(t, msgs, 1)
		assert.Equal(t, 3, lines[0])
		assert.Contains(t, msgs[0], "の steps を step の並びとして読めません")
	})
}

func TestBodyRef(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct{ from, to, want string }{
		"決まった形":         {"", "", "needs.a.outputs.body"},
		"key を足す":       {"          merge-multiple: true\n", "          merge-multiple: true\n          run-id: 1\n", ""},
		"平らに展開しない":      {"merge-multiple: true", "merge-multiple: false", ""},
		"複数の出力を名指す":     {"outputs.body }}", "outputs.body }},${{ needs.b.outputs.body }}", ""},
		"自分の step を名指す": {"needs.a.outputs.body", "steps.a.outputs.body", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := strings.Replace(commentWith, c.from, c.to, 1)
			assert.Equal(t, c.want, BodyRef(yamlNode(t, strings.ReplaceAll(src, "\n        ", "\n")[8:])))
		})
	}

	t.Run("with: が無い", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, BodyRef(yamlNode(t, "uses: x\n")))
	})
}

func Test_allowedUses(t *testing.T) {
	t.Parallel()

	for uses, want := range map[string]bool{
		PostAction:                     true,
		"actions/checkout@v4":          true,
		"actions/download-artifact@v8": true,
		"actions/upload-artifact@v7":   false,
		PostAction + "-v2":             false,
		"":                             false,
	} {
		t.Run(cmp.Or(uses, "uses: が無い"), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, allowedUses(uses))
		})
	}
}

// remover:begin

const inputSrc = "on:\n  workflow_call:\n    inputs:\n      remove_samples:\n        type: boolean\n        default: false\njobs: {}\n"

func TestInputFinding(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()

		t.Run("boolean で既定が false なら空を返す", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, InputFinding(yamlNode(t, inputSrc)))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()

		for _, c := range []struct{ name, src, want string }{
			{"workflow_call が無ければ理由を返す", "on:\n  push:\njobs: {}\n", "がありません"},
			{"workflow_call が値を持たなければ理由を返す", "on:\n  workflow_call:\njobs: {}\n", "がありません"},
			{"inputs が mapping でなければ理由を返す", "on:\n  workflow_call:\n    inputs: x\njobs: {}\n", "がありません"},
			{"入力が無ければ理由を返す", "on:\n  workflow_call:\n    inputs:\n      other:\n        type: string\njobs: {}\n", "がありません"},
			{"型が boolean でなければ理由を返す", strings.Replace(inputSrc, "type: boolean", "type: string", 1), "`type: boolean` と `default: false`"},
			{"既定が false でなければ理由を返す", strings.Replace(inputSrc, "default: false", "default: true", 1), "`type: boolean` と `default: false`"},
			{"既定が無ければ理由を返す", strings.Replace(inputSrc, "        default: false\n", "", 1), "`type: boolean` と `default: false`"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				assert.Contains(t, InputFinding(yamlNode(t, c.src)), c.want)
			})
		}
	})
}

// remover:end
