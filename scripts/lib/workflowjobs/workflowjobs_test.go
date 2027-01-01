package workflowjobs

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"scripts/lib/harden"
	"scripts/lib/removedtree" // remover:line
)

type files map[string]string

func (f files) read(p string) ([]byte, error) {
	body, ok := f[p]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(body), nil
}

const (
	groupFile = ".github/workflows/group.yaml"
	aFile     = ".github/workflows/a.yaml"
	bFile     = ".github/workflows/b.yaml"
)

// commentFlow は、検査の job go と、その結果を Pull Request へ書くだけの job を持つ workflow。
const commentFlow = "on:\n" +
	"  workflow_call:\n" +
	"jobs:\n" +
	"  go:\n" +
	"    runs-on: x\n" +
	"    steps:\n" +
	"      - run: make go\n" +
	"  comment:\n" +
	"    needs: [go]\n" +
	"    if: always() && github.event_name == 'pull_request'\n" +
	"    runs-on: x\n" +
	"    continue-on-error: true\n" +
	"    permissions:\n" +
	"      contents: read\n" +
	"      pull-requests: write\n" +
	"    steps:\n" +
	"      - uses: actions/download-artifact@v8\n" +
	"        with:\n" +
	"          artifact-ids: ${{ needs.go.outputs.body }}\n" +
	"          path: ${{ runner.temp }}/comment\n" +
	"          merge-multiple: true\n" +
	"      - uses: ./.github/actions/upsert-pr-comment\n"

func Test_readJobs(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"job が無い":         "on: push\n",
		"jobs が空":         "jobs: {}\n",
		"1つの job だけ型が違う":  "jobs:\n  a: {}\n  b:\n    name: [x]\n",
		"YAML でない":        "jobs: [\n",
		"step に同じキーが2つ在る": "jobs:\n  a:\n    steps:\n      - run: x\n        run: y\n",
		"別名を持つ":           "jobs:\n  a: &a\n    name: x\n  b: *a\n",
		"job が重なっている":     "jobs:\n  a:\n    name: x\n  a:\n    name: y\n",
	}
	for name, body := range cases {
		t.Run(name+"なら ErrJobs", func(t *testing.T) {
			t.Parallel()
			_, err := readJobs(files{"w.yaml": body}.read, "w.yaml")
			require.ErrorIs(t, err, ErrJobs)
		})
	}

	t.Run("無ければ ErrJobs", func(t *testing.T) {
		t.Parallel()
		_, err := readJobs(files{}.read, "w.yaml")
		require.ErrorIs(t, err, ErrJobs)
	})
}

func Test_jobNames(t *testing.T) {
	t.Parallel()

	node := func(t *testing.T, src string) *yaml.Node {
		t.Helper()
		var doc yaml.Node
		require.NoError(t, yaml.Unmarshal([]byte(src), &doc))
		return doc.Content[0]
	}

	t.Run("matrix が無ければ名前か id を1つ返す", func(t *testing.T) {
		t.Parallel()
		got, err := jobNames("w", "j", "", nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"j"}, got)
		got, err = jobNames("w", "j", "named", nil)
		require.NoError(t, err)
		assert.Equal(t, []string{"named"}, got)
	})

	t.Run("名前の式を展開ごとの値と job の数で置き換える", func(t *testing.T) {
		t.Parallel()
		got, err := jobNames("w", "j", "r (${{ matrix.shard }}/${{strategy.job-total}})", node(t, "shard: [1, 2]\n"))
		require.NoError(t, err)
		assert.Equal(t, []string{"r (1/2)", "r (2/2)"}, got)
	})

	t.Run("名前が無ければ、キーの順の値を括弧に並べる", func(t *testing.T) {
		t.Parallel()
		got, err := jobNames("w", "j", "", node(t, "a: [1, 2]\nb: [x]\n"))
		require.NoError(t, err)
		assert.Equal(t, []string{"j (1, x)", "j (2, x)"}, got)
	})

	bad := map[string]struct{ name, matrix string }{
		"include を持つ": {"", "a: [1]\ninclude:\n  - a: 2\n"},
		"exclude を持つ": {"", "a: [1, 2]\nexclude:\n  - a: 2\n"},
		"式の matrix":   {"", "${{ fromJSON(x) }}\n"},
		"列が式":         {"", "a: ${{ fromJSON(x) }}\n"},
		"列の値が式":       {"", "a: [1, '${{ x }}']\n"},
		"空の列":         {"", "a: []\n"},
		"名前が matrix に無いキーを指す": {"r (${{ matrix.b }})", "a: [1]\n"},
		"名前に置き換えられない式がある":     {"r (${{ github.ref }})", "a: [1]\n"},
		"展開すると名前が重なる":         {"r", "a: [1, 2]\n"},
		"列の値が小数":              {"", "a: [1.0, 2.0]\n"},
		"列の値が真偽値":             {"", "a: [true, false]\n"},
	}
	for name, c := range bad {
		t.Run(name+"なら ErrJobs", func(t *testing.T) {
			t.Parallel()
			_, err := jobNames("w", "j", c.name, node(t, c.matrix))
			require.ErrorIs(t, err, ErrJobs)
		})
	}

	t.Run("matrix が無いのに名前に式があれば ErrJobs", func(t *testing.T) {
		t.Parallel()
		_, err := jobNames("w", "j", "r (${{ matrix.a }})", nil)
		require.ErrorIs(t, err, ErrJobs)
	})
}

func matrixNode(t *testing.T, src string) *yaml.Node {
	t.Helper()
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal([]byte(src), &doc))
	return doc.Content[0]
}

func Test_plainJobName(t *testing.T) {
	t.Parallel()

	t.Run("名前が無ければ id を返す", func(t *testing.T) {
		t.Parallel()
		got, err := plainJobName("w", "j", "")
		require.NoError(t, err)
		assert.Equal(t, []string{"j"}, got)
	})

	t.Run("名前が在れば名前を返す", func(t *testing.T) {
		t.Parallel()
		got, err := plainJobName("w", "j", "named")
		require.NoError(t, err)
		assert.Equal(t, []string{"named"}, got)
	})

	t.Run("式を持つ名前は ErrJobs", func(t *testing.T) {
		t.Parallel()
		_, err := plainJobName("w", "j", "x ${{ github.ref }}")
		require.ErrorIs(t, err, ErrJobs)
	})
}

func Test_matrixValues(t *testing.T) {
	t.Parallel()

	t.Run("キーを書かれた順に、値の字面の列とともに返す", func(t *testing.T) {
		t.Parallel()
		keys, values, err := matrixValues("w", "j", matrixNode(t, "os: [linux, mac]\nshard: [1, 2]\n"))
		require.NoError(t, err)
		assert.Equal(t, []string{"os", "shard"}, keys)
		assert.Equal(t, map[string][]string{"os": {"linux", "mac"}, "shard": {"1", "2"}}, values)
	})

	for name, src := range map[string]string{
		"include":    "include: [{a: 1}]\n",
		"exclude":    "a: [1]\nexclude: [{a: 1}]\n",
		"空の列":        "a: []\n",
		"列でない値":      "a: 1\n",
		"小数":         "a: [1.5]\n",
		"真偽値":        "a: [true]\n",
		"式の値":        "a: ['${{ x }}']\n",
		"mapping の値": "a: [{b: 1}]\n",
	} {
		t.Run(name+"は ErrJobs", func(t *testing.T) {
			t.Parallel()
			_, _, err := matrixValues("w", "j", matrixNode(t, src))
			require.ErrorIs(t, err, ErrJobs)
		})
	}
}

func Test_matrixCombos(t *testing.T) {
	t.Parallel()

	t.Run("前のキーほど外側に回して組み合わせる", func(t *testing.T) {
		t.Parallel()
		got := matrixCombos([]string{"a", "b"}, map[string][]string{"a": {"1", "2"}, "b": {"x", "y"}})
		assert.Equal(t, [][]string{{"1", "x"}, {"1", "y"}, {"2", "x"}, {"2", "y"}}, got)
	})

	t.Run("キーが無ければ空の展開を1つ返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, [][]string{{}}, matrixCombos(nil, nil))
	})
}

func Test_expandJobName(t *testing.T) {
	t.Parallel()

	keys := []string{"os", "shard"}
	combo := []string{"linux", "2"}

	t.Run("名前が無ければ id と値を並べる", func(t *testing.T) {
		t.Parallel()
		got, err := expandJobName("w", "j", "", keys, combo, "4")
		require.NoError(t, err)
		assert.Equal(t, "j (linux, 2)", got)
	})

	t.Run("matrix の値と job の数を置き換える", func(t *testing.T) {
		t.Parallel()
		got, err := expandJobName("w", "j", "r ${{ matrix.os }} ${{matrix.shard}}/${{ strategy.job-total }}", keys, combo, "4")
		require.NoError(t, err)
		assert.Equal(t, "r linux 2/4", got)
	})

	t.Run("matrix に無いキーは ErrJobs", func(t *testing.T) {
		t.Parallel()
		_, err := expandJobName("w", "j", "r ${{ matrix.arch }}", keys, combo, "4")
		require.ErrorIs(t, err, ErrJobs)
		assert.Contains(t, err.Error(), "w の j の名前が matrix に無いキー arch を指します")
	})

	t.Run("置き換えられない式は ErrJobs", func(t *testing.T) {
		t.Parallel()
		_, err := expandJobName("w", "j", "r ${{ github.ref }}", keys, combo, "4")
		require.ErrorIs(t, err, ErrJobs)
	})
}

func Test_workflowJob_names(t *testing.T) {
	t.Parallel()

	t.Run("matrix が在れば展開し、無ければ名前を1つ返す", func(t *testing.T) {
		t.Parallel()
		var w workflowJobs
		require.NoError(t, yaml.Unmarshal([]byte("jobs:\n  m:\n    strategy:\n      matrix:\n        s: [1, 2]\n  p:\n    name: n\n"), &w))
		got, err := w.Jobs["m"].names("w", "m")
		require.NoError(t, err)
		assert.Equal(t, []string{"m (1)", "m (2)"}, got)
		got, err = w.Jobs["p"].names("w", "p")
		require.NoError(t, err)
		assert.Equal(t, []string{"n"}, got)
	})
}

func TestCalled(t *testing.T) {
	t.Parallel()

	tree := files{groupFile: "jobs:\n  call-a:\n    uses: ./.github/workflows/a.yaml\n"}

	t.Run("呼ばれる workflow の位置を返す", func(t *testing.T) {
		t.Parallel()
		got, err := Called(tree.read, groupFile, "call-a")
		require.NoError(t, err)
		assert.Equal(t, aFile, got)
	})

	t.Run("job か workflow が無ければ ErrJobs", func(t *testing.T) {
		t.Parallel()
		_, err := Called(tree.read, groupFile, "call-b")
		require.ErrorIs(t, err, ErrJobs)
		_, err = Called(tree.read, aFile, "call-a")
		require.ErrorIs(t, err, ErrJobs)
	})
}

func Test_calledPath(t *testing.T) {
	t.Parallel()

	t.Run("workflows の直下のファイルの位置を返す", func(t *testing.T) {
		t.Parallel()
		got, err := calledPath("w", "j", "./.github/workflows/a.yaml")
		require.NoError(t, err)
		assert.Equal(t, aFile, got)
	})

	for name, uses := range map[string]string{
		"リポジトリの外の workflow":   "o/r/.github/workflows/a.yaml@main",
		"workflows の外のファイル":   "./scripts/a.yaml",
		"workflows の外へ出る位置":   "./.github/workflows/../a.yaml",
		"uses を持たない job（空の値）": "",
	} {
		t.Run(name+"は ErrJobs", func(t *testing.T) {
			t.Parallel()
			_, err := calledPath("p.yaml", "job-a", uses)
			require.ErrorIs(t, err, ErrJobs)
			assert.Contains(t, err.Error(), "p.yaml の job-a が")
		})
	}
}

func jobs(names ...string) []Job {
	out := make([]Job, 0, len(names))
	for _, n := range names {
		out = append(out, Job{Name: n})
	}
	return out
}

func TestRenamed(t *testing.T) {
	t.Parallel()

	t.Run("name か strategy を持つ job の id だけを辞書順で返す", func(t *testing.T) {
		t.Parallel()
		got, err := Renamed(files{aFile: "jobs:\n  z:\n    strategy:\n      matrix:\n        s: [1]\n  plain:\n    runs-on: x\n  b:\n    name: n\n"}.read, aFile)
		require.NoError(t, err)
		assert.Equal(t, []string{"b", "z"}, got)
	})

	t.Run("どの job も持たなければ空", func(t *testing.T) {
		t.Parallel()
		got, err := Renamed(files{aFile: "jobs:\n  a:\n    runs-on: x\n"}.read, aFile)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("読めなければ ErrJobs", func(t *testing.T) {
		t.Parallel()
		_, err := Renamed(files{}.read, aFile)
		require.ErrorIs(t, err, ErrJobs)
	})
}

func TestJobs(t *testing.T) {
	t.Parallel()

	t.Run("job の名前を辞書順で返す", func(t *testing.T) {
		t.Parallel()
		got, err := Jobs(files{aFile: "jobs:\n  z:\n    strategy:\n      matrix:\n        s: [2, 1]\n  b:\n    name: n\n"}.read, aFile)
		require.NoError(t, err)
		assert.Equal(t, jobs("n", "z (1)", "z (2)"), got)
	})

	t.Run("別の workflow を呼ぶ job は、呼ばれる job まで展開する", func(t *testing.T) {
		t.Parallel()
		got, err := Jobs(files{
			aFile: "jobs:\n  prepare:\n    runs-on: x\n  call-b:\n    uses: ./.github/workflows/b.yaml\n",
			bFile: "jobs:\n  b:\n    runs-on: x\n",
		}.read, aFile)
		require.NoError(t, err)
		assert.Equal(t, jobs("call-b / b", "prepare"), got)
	})

	for name, body := range map[string]string{
		"2つの job が同じ名前になる":  "jobs:\n  a:\n    name: x\n  b:\n    name: x\n",
		"自分を呼ぶ":             "jobs:\n  a:\n    uses: ./.github/workflows/a.yaml\n",
		"呼ばれる workflow が無い": "jobs:\n  ok:\n    runs-on: x\n  z:\n    uses: ./.github/workflows/b.yaml\n",
		"リポジトリの外を呼ぶ":        "jobs:\n  ok:\n    runs-on: x\n  z:\n    uses: o/r/.github/workflows/b.yaml@main\n",
		"展開した名前が重なる":        "jobs:\n  a:\n    name: c / b\n  b:\n    name: c / b\n",
		"名前を決められない":         "jobs:\n  a:\n    name: ${{ github.ref }}\n",
		"job が無い":           "on: push\n",
	} {
		t.Run(name+"なら ErrJobs", func(t *testing.T) {
			t.Parallel()
			_, err := Jobs(files{aFile: body}.read, aFile)
			require.ErrorIs(t, err, ErrJobs)
		})
	}
}

func TestJobs_cycle(t *testing.T) {
	t.Parallel()
	_, err := Jobs(files{
		aFile: "jobs:\n  a:\n    uses: ./.github/workflows/b.yaml\n",
		bFile: "jobs:\n  b:\n    uses: ./.github/workflows/a.yaml\n",
	}.read, aFile)
	require.ErrorIs(t, err, ErrJobs)
	assert.Contains(t, err.Error(), "輪になっています")
}

func TestJobs_missingFile(t *testing.T) {
	t.Parallel()
	_, err := Jobs(files{}.read, aFile)
	require.ErrorIs(t, err, ErrJobs)
}

func TestJobs_commentOnly(t *testing.T) {
	t.Parallel()

	const outer = "jobs:\n  call-b:\n    uses: ./.github/workflows/b.yaml\n"

	t.Run("結果を書くだけの job は、直接でも入れ子でも、その形で決める", func(t *testing.T) {
		t.Parallel()
		tree := files{aFile: outer, bFile: commentFlow}
		got, err := Jobs(tree.read, bFile)
		require.NoError(t, err)
		assert.Equal(t, []Job{{Name: "comment", CommentOnly: true}, {Name: "go"}}, got)
		got, err = Jobs(tree.read, aFile)
		require.NoError(t, err)
		assert.Equal(t, []Job{{Name: "call-b / comment", CommentOnly: true}, {Name: "call-b / go"}}, got)
	})

	for name, src := range map[string]string{
		"id が comment で、検査の step を持つ job":   commentFlow + "      - run: make x\n",
		"Pull Request の外でも走るはずの job":        strings.Replace(commentFlow, " && github.event_name == 'pull_request'", "", 1),
		"検査の job が comment を名乗り、id は違う job": strings.Replace(commentFlow, "  comment:\n", "  other:\n    name: comment\n", 1),
	} {
		t.Run(name+"は、書くだけの job でない", func(t *testing.T) {
			t.Parallel()
			require.NotEqual(t, commentFlow, src)
			got, err := Jobs(files{aFile: src}.read, aFile)
			require.NoError(t, err)
			assert.Equal(t, jobs("comment", "go"), got)
		})
	}

	t.Run("三つ組の前に、行で分けると見えない検査の step を置いた job は、書くだけの job でない", func(t *testing.T) {
		t.Parallel()
		triple := strings.Join(harden.Render("        uses: "+harden.Action+"@x", nil), "\n") + "\n"
		with := func(head string) []Job {
			i := strings.LastIndex(commentFlow, "    steps:\n") + len("    steps:\n")
			got, err := Jobs(files{aFile: commentFlow[:i] + head + commentFlow[i:]}.read, aFile)
			require.NoError(t, err)
			return got
		}
		assert.Equal(t, []Job{{Name: "comment", CommentOnly: true}, {Name: "go"}}, with(triple))
		assert.Equal(t, jobs("comment", "go"), with("      -\n        run: echo x\n"+triple))
	})

	t.Run("reusable workflow を呼ぶ job の id が comment でも、呼ばれる job で決める", func(t *testing.T) {
		t.Parallel()
		got, err := Jobs(files{aFile: strings.Replace(outer, "call-b", "comment", 1), bFile: "jobs:\n  b:\n    runs-on: x\n"}.read, aFile)
		require.NoError(t, err)
		assert.Equal(t, jobs("comment / b"), got)
	})

	for name, tree := range map[string]files{
		"検査の job が書くだけの job の名前を名乗る":  {aFile: strings.Replace(commentFlow, "  go:\n", "  go:\n    name: comment\n", 1)},
		"入れ子を展開した後で、別の job がその名前を名乗る": {aFile: outer + "  other:\n    name: call-b / comment\n    runs-on: x\n", bFile: commentFlow},
	} {
		t.Run(name+"なら ErrJobs", func(t *testing.T) {
			t.Parallel()
			_, err := Jobs(tree.read, aFile)
			require.ErrorIs(t, err, ErrJobs)
			assert.Contains(t, err.Error(), "同じ名前")
		})
	}
}

// remover:begin

func TestCallRows_removedTree(t *testing.T) {
	t.Parallel()

	const term = " && !inputs." + removedtree.Input
	called := strings.Replace(commentFlow, "  workflow_call:\n", "  workflow_call:\n    inputs:\n      "+removedtree.Input+":\n        type: boolean\n        default: false\n", 1)
	withTerm := strings.Replace(called, "'pull_request'\n", "'pull_request'"+term+"\n", 1)
	rows := func(t *testing.T, src string) Rows {
		t.Helper()
		got, err := CallRows(files{groupFile: "jobs:\n  call-a:\n    uses: ./.github/workflows/a.yaml\n", aFile: src}.read, groupFile, "call-a")
		require.NoError(t, err)
		return got
	}

	t.Run("取り除いた後の木の入力を持つ workflow では、その入力の項を持つ job だけが、書くだけの job", func(t *testing.T) {
		t.Parallel()
		require.NotEqual(t, commentFlow, called)
		require.NotEqual(t, called, withTerm)
		assert.Equal(t, Rows{Call: "call-a", Checks: []string{"call-a / go"}, Comments: []string{"call-a / comment"}}, rows(t, withTerm))
		assert.Equal(t, Rows{Call: "call-a", Checks: []string{"call-a / comment", "call-a / go"}}, rows(t, called))
	})
}

// remover:end

func Test_sortedUnique(t *testing.T) {
	t.Parallel()

	t.Run("辞書順で返し、重なれば ErrJobs", func(t *testing.T) {
		t.Parallel()
		got, err := sortedUnique("w", []string{"b", "a"})
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b"}, got)
		_, err = sortedUnique("w", []string{"b", "a", "b"})
		require.ErrorIs(t, err, ErrJobs)
	})
}

func TestRows_Owns(t *testing.T) {
	t.Parallel()

	t.Run("呼び出しの行とその下の行だけを持ち、名前が前方で重なる別の呼び出しを持たない", func(t *testing.T) {
		t.Parallel()
		r := Rows{Call: "call-go"}
		for _, n := range []string{"call-go", "call-go / a", "call-go / call-b / c"} {
			assert.True(t, r.Owns(n), n)
		}
		for _, n := range []string{"call-go-test", "call-go-test / a", "x / call-go / a", "go"} {
			assert.False(t, r.Owns(n), n)
		}
	})
}

func TestCallRows(t *testing.T) {
	t.Parallel()

	t.Run("matrix と入れ子をたどり、結果を書くだけの job を分ける", func(t *testing.T) {
		t.Parallel()
		tree := files{
			groupFile: "jobs:\n  select:\n    runs-on: x\n  call-a:\n    uses: ./.github/workflows/a.yaml\n",
			aFile:     "jobs:\n  prepare:\n    runs-on: x\n  m:\n    strategy:\n      matrix:\n        s: [1, 2]\n  call-b:\n    uses: ./.github/workflows/b.yaml\n",
			bFile:     commentFlow,
		}
		got, err := CallRows(tree.read, groupFile, "call-a")
		require.NoError(t, err)
		assert.Equal(t, Rows{
			Call:     "call-a",
			Checks:   []string{"call-a / call-b / go", "call-a / m (1)", "call-a / m (2)", "call-a / prepare"},
			Comments: []string{"call-a / call-b / comment"},
		}, got)
	})

	t.Run("書くことが無いときに飛ぶ comment も書くだけの job で、飛ばす条件が欠ければ検査の job として扱う", func(t *testing.T) {
		t.Parallel()
		const term = " && (needs.go.result != 'success' || needs.go.outputs.comment-quiet != 'true' || needs.go.outputs.comment-status != 'success' || needs.go.outputs.body == '')"
		posts := commentFlow + "        with:\n          marker: <!-- go -->\n          status: ${{ needs.go.outputs.comment-status }}\n          body-file: ${{ runner.temp }}/comment/go.md\n"
		rows := func(cond string) Rows {
			got, err := CallRows(files{
				groupFile: "jobs:\n  call-a:\n    uses: ./.github/workflows/a.yaml\n",
				aFile:     strings.Replace(posts, "== 'pull_request'", "== 'pull_request'"+cond, 1),
			}.read, groupFile, "call-a")
			require.NoError(t, err)
			return got
		}
		assert.Equal(t, Rows{Call: "call-a", Checks: []string{"call-a / go"}, Comments: []string{"call-a / comment"}}, rows(term))
		assert.Equal(t, Rows{Call: "call-a", Checks: []string{"call-a / comment", "call-a / go"}}, rows(strings.Replace(term, "needs.go.outputs.comment-status != 'success' || ", "", 1)))
	})

	t.Run("書くだけの job の形でない comment は、検査の job として扱う", func(t *testing.T) {
		t.Parallel()
		got, err := CallRows(files{
			groupFile: "jobs:\n  call-a:\n    uses: ./.github/workflows/a.yaml\n",
			aFile:     "jobs:\n  comment:\n    runs-on: x\n    continue-on-error: true\n",
		}.read, groupFile, "call-a")
		require.NoError(t, err)
		assert.Equal(t, []string{"call-a / comment"}, got.Checks)
		assert.Empty(t, got.Comments)
	})

	t.Run("呼び出しに名前が在れば、接頭辞に名前を使う", func(t *testing.T) {
		t.Parallel()
		got, err := CallRows(files{
			groupFile: "jobs:\n  call-a:\n    name: outer\n    uses: ./.github/workflows/a.yaml\n",
			aFile:     "jobs:\n  call-b:\n    name: inner\n    uses: ./.github/workflows/b.yaml\n",
			bFile:     "jobs:\n  b:\n    runs-on: x\n",
		}.read, groupFile, "call-a")
		require.NoError(t, err)
		assert.Equal(t, Rows{Call: "outer", Checks: []string{"outer / inner / b"}}, got)
	})

	call := "jobs:\n  call-a:\n    uses: ./.github/workflows/a.yaml\n"
	for name, tree := range map[string]files{
		"呼び出しの job が無い":                    {groupFile: "jobs:\n  x:\n    runs-on: x\n"},
		"まとめる workflow が無い":                {},
		"呼ばれる workflow が無い":                {groupFile: call},
		"呼び出しでない job":                      {groupFile: "jobs:\n  call-a:\n    runs-on: x\n"},
		"呼び出しが matrix を持つ":                 {groupFile: call + "    strategy:\n      matrix:\n        s: [1]\n", aFile: "jobs:\n  a:\n    runs-on: x\n"},
		"入れ子の呼び出しが matrix を持つ":             {groupFile: call, aFile: "jobs:\n  call-b:\n    uses: ./.github/workflows/b.yaml\n    strategy:\n      matrix:\n        s: [1]\n", bFile: "jobs:\n  b:\n    runs-on: x\n"},
		"互いに呼び合う":                          {groupFile: call, aFile: "jobs:\n  call-a:\n    uses: ./.github/workflows/a.yaml\n"},
		"名前が重なる":                           {groupFile: call, aFile: "jobs:\n  a:\n    name: x\n  b:\n    name: x\n"},
		"名前を決められない":                        {groupFile: call, aFile: "jobs:\n  a:\n    name: ${{ inputs.x }}\n"},
		"呼び出しの名前を決められない":                   {groupFile: call + "    name: ${{ inputs.x }}\n", aFile: "jobs:\n  a:\n    runs-on: x\n"},
		"matrix が空の map":                   {groupFile: call, aFile: "jobs:\n  a:\n    strategy:\n      matrix: {}\n"},
		"正常な job の隣の、入れ子の呼び出し先が無い":         {groupFile: call, aFile: "jobs:\n  a-ok:\n    runs-on: x\n  z-call:\n    uses: ./.github/workflows/b.yaml\n"},
		"正常な job の隣の、入れ子の呼び出しが matrix を持つ": {groupFile: call, aFile: "jobs:\n  a-ok:\n    runs-on: x\n  z-call:\n    uses: ./.github/workflows/b.yaml\n    strategy:\n      matrix:\n        s: [1]\n", bFile: "jobs:\n  b:\n    runs-on: x\n"},
		"正常な job の隣の job の名前を決められない":       {groupFile: call, aFile: "jobs:\n  a-ok:\n    runs-on: x\n  z:\n    name: ${{ inputs.x }}\n"},
	} {
		t.Run(name+"なら ErrJobs", func(t *testing.T) {
			t.Parallel()
			_, err := CallRows(tree.read, groupFile, "call-a")
			require.ErrorIs(t, err, ErrJobs)
		})
	}
}

func Test_callName(t *testing.T) {
	t.Parallel()

	t.Run("名前か id を返し、strategy を持てば ErrJobs", func(t *testing.T) {
		t.Parallel()
		got, err := callName("w", "call-a", workflowJob{})
		require.NoError(t, err)
		assert.Equal(t, "call-a", got)
		var w workflowJobs
		require.NoError(t, yaml.Unmarshal([]byte("jobs:\n  a:\n    strategy:\n      fail-fast: false\n"), &w))
		_, err = callName("w", "a", w.Jobs["a"])
		require.ErrorIs(t, err, ErrJobs)
	})
}

func TestRows_add(t *testing.T) {
	t.Parallel()

	t.Run("呼び出し元に在る workflow を足せば、輪として ErrJobs", func(t *testing.T) {
		t.Parallel()
		tree := files{aFile: "jobs:\n  a:\n    runs-on: x\n"}
		var r Rows
		require.NoError(t, r.add(tree.read, aFile, "p / ", bFile))
		assert.Equal(t, []string{"p / a"}, r.Checks)
		err := r.add(tree.read, aFile, "p / ", bFile, aFile)
		require.ErrorIs(t, err, ErrJobs)
		assert.Contains(t, err.Error(), "輪になっています")
	})
}

func TestRows_addCall(t *testing.T) {
	t.Parallel()

	t.Run("呼び出しの名前を接頭辞に足して、呼ばれる job を加える", func(t *testing.T) {
		t.Parallel()
		tree := files{aFile: "jobs:\n  a:\n    runs-on: x\n"}
		var r Rows
		require.NoError(t, r.addCall(tree.read, "w", "j", workflowJob{Uses: "./" + aFile}, "p / "))
		assert.Equal(t, []string{"p / j / a"}, r.Checks)
		require.ErrorIs(t, r.addCall(tree.read, "w", "j", workflowJob{Uses: "o/r/x.yaml@v1"}, "p / "), ErrJobs)
	})
}
