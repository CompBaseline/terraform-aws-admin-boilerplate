package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/doclang"
	"scripts/lib/mddoc"
	"scripts/lib/testenv"
	"scripts/lib/xerrors"
)

const goodDecl = `[[exempt]]
path = "CLAUDE.md"
reason = "参照だけ"

[[pending]]
paths = ["todo/**"]
expires = "2027-01-31"
reason = "未訳"
`

var today = func() time.Time { return time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC) }

// repo は宣言と files（パスから中身）を書いた木を作り、root を返します。
func repo(t *testing.T, declBody string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	write(t, root, declFile, declBody)
	for f, body := range files {
		write(t, root, f, body)
	}

	return root
}

func write(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
}

// goodFiles は goodDecl の下で問題の無い木: 対が3組（a/SKILL.md と、そのリンクの指し先の b/README.md・a/c.md）、免除が1件、
// 猶予が1件。
func goodFiles() map[string]string {
	return map[string]string{
		"CLAUDE.md":      "@AGENTS.md\n",
		"a/SKILL.md":     pairDoc,
		"a/SKILL.ja.md":  pairJa,
		"a/c.md":         "# C\n",
		"a/c.ja.md":      "> このファイルは `c.md`（正本・英語）の日本語の訳です。\n\n# シー\n",
		"b/README.md":    "# B\n\n## Usage\n",
		"b/README.ja.md": "> このファイルは `README.md`（正本・英語）の日本語の訳です。\n\n# ビー\n\n## 使い方\n",
		"todo/x.md":      "# x\n",
		"other.txt":      "x\n",
	}
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

func fixed(files ...string) lister {
	return func(string) ([]string, error) { return files, nil }
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("git の木で問題が無ければ、文書と対と免除と猶予の数を出して 0", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		root := repo(t, goodDecl, files)
		gitInit(t, root, keys(files)...)
		write(t, root, "untracked/y.md", "# 未追跡は問わない\n")
		var out bytes.Buffer
		err := run([]string{"-root", root}, &out, mddoc.TrackedFiles, parseDecl, today, nil)
		require.NoError(t, err)
		assert.Equal(t, 0, exitCode(err))
		assert.Equal(t, "✅ doc-pair-lint: 文書 5 件のうち、対 3 組を照らし、免除 1 件・未訳の猶予 1 件に問題はありません\n", out.String())
	})

	t.Run("追跡されているのに作業ツリーに無い猶予の文書は、読めないものとして 2", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		root := repo(t, goodDecl, files)
		gitInit(t, root, keys(files)...)
		require.NoError(t, os.Remove(filepath.Join(root, "todo", "x.md")))
		err := run([]string{"-root", root}, io.Discard, mddoc.TrackedFiles, parseDecl, today, nil)
		require.ErrorIs(t, err, mddoc.ErrRead)
		assert.Equal(t, 2, exitCode(err))
	})

	t.Run("追跡されている文書が symlink なら、読めないものとして 2", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		root := repo(t, goodDecl, files)
		require.NoError(t, os.Remove(filepath.Join(root, "todo", "x.md")))
		require.NoError(t, os.Symlink("../CLAUDE.md", filepath.Join(root, "todo", "x.md")))
		err := run([]string{"-root", root}, io.Discard, fixed(append(keys(files), declFile)...), parseDecl, today, nil)
		require.ErrorIs(t, err, mddoc.ErrRead)
	})

	for name, tc := range map[string]struct {
		decl  string
		edit  func(map[string]string)
		want  string
		clock func() time.Time
	}{
		"訳の無い文書": {
			edit: func(f map[string]string) { f["d/README.md"] = "# d\n" },
			want: "d/README.md: 訳 d/README.ja.md がありません（免除にも未訳の猶予にも当たりません）",
		},
		"正本の無い訳": {
			edit: func(f map[string]string) { f["c/README.ja.md"] = "> README.md の訳\n" },
			want: "c/README.ja.md: 正本 c/README.md がありません",
		},
		"訳を持つ免除の文書": {
			edit: func(f map[string]string) { f["CLAUDE.ja.md"] = "> CLAUDE.md の訳\n\n@AGENTS.md\n" },
			want: "CLAUDE.md: 免除（" + declFile + " 1 行目）の文書が訳 CLAUDE.ja.md を持ちます",
		},
		"どの文書にも当たらない免除": {
			decl: goodDecl + "\n[[exempt]]\npath = \"gone/*.md\"\nreason = \"r\"\n",
			want: declFile + " 10 行目: 免除 \"gone/*.md\" はどの文書にも当たりません",
		},
		"訳の無い文書に当たらない猶予": {
			edit: func(f map[string]string) { f["todo/x.ja.md"] = "> `x.md` の訳\n\n# x\n" },
			want: declFile + " 5 行目: 未訳の猶予 \"todo/**\" は、訳の無い（免除でない）文書に当たりません",
		},
		"期限を過ぎた猶予": {
			clock: func() time.Time { return time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC) },
			want:  "未訳の猶予の期限 2027-01-31 を過ぎています（今日 2027-02-01）",
		},
		"理由の無い免除": {
			decl: strings.Replace(goodDecl, "reason = \"参照だけ\"\n", "", 1),
			want: declFile + " 1 行目: 免除に reason がありません",
		},
		"同じ path の2度の宣言": {
			decl: goodDecl + "\n[[exempt]]\npath = \"CLAUDE.md\"\nreason = \"r\"\n",
			want: "path \"CLAUDE.md\" は 1 行目の表でも宣言されています",
		},
		"front matter を持つ訳": {
			edit: func(f map[string]string) { f["a/SKILL.ja.md"] = "---\nname: x\n---\n" + pairJa },
			want: "a/SKILL.ja.md: 訳が front matter",
		},
		"注記の無い訳": {
			edit: func(f map[string]string) { f["a/SKILL.ja.md"] = strings.SplitN(pairJa, "\n\n", 2)[1] },
			want: "a/SKILL.ja.md: 訳の最初の空でない行が、正本 SKILL.md を名指す引用",
		},
		"訳の残した日本語のアンカー": {
			edit: func(f map[string]string) {
				f["a/SKILL.ja.md"] = strings.Replace(pairJa, "(../b/README.md#usage)", "(../b/README.md#使い方)", 1)
			},
			want: "a/SKILL.ja.md: リンクのアンカーの並びが食い違います",
		},
		"見出しの食い違う対": {
			edit: func(f map[string]string) {
				f["a/SKILL.ja.md"] = strings.Replace(pairJa, "## 使い方", "### 使い方", 1)
			},
			want: "a/SKILL.ja.md: 見出しの階層の並びが食い違います",
		},
	} {
		t.Run(name+"は errFindings（終了コード 1）", func(t *testing.T) {
			t.Parallel()
			files := goodFiles()
			if tc.edit != nil {
				tc.edit(files)
			}
			d := goodDecl
			if tc.decl != "" {
				d = tc.decl
			}
			clock := today
			if tc.clock != nil {
				clock = tc.clock
			}
			root := repo(t, d, files)
			err := run([]string{"-root", root}, &bytes.Buffer{}, fixed(keys(files)...), parseDecl, clock, nil)
			require.ErrorIs(t, err, errFindings)
			assert.Equal(t, 1, exitCode(err))
			assert.Contains(t, err.Error(), tc.want)
		})
	}

	t.Run("問題をすべて挙げ、件数を添える", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		files["d/README.md"] = "# d\n"
		files["c/README.ja.md"] = "> README.md\n"
		err := run([]string{"-root", repo(t, goodDecl, files)}, &bytes.Buffer{}, fixed(keys(files)...), parseDecl, today, nil)
		require.ErrorIs(t, err, errFindings)
		assert.Contains(t, err.Error(), "2 件")
		assert.Contains(t, err.Error(), "d/README.md: 訳")
		assert.Contains(t, err.Error(), "c/README.ja.md: 正本")
	})

	t.Run("機械が読む表の食い違いは、ほかの問題と一緒に errFindings", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		files["x/orphan.ja.md"] = "# x\n"
		read := func(lang doclang.Lang, _ []byte) ([]string, error) { return []string{string(lang)}, nil }
		err := run([]string{"-root", repo(t, goodDecl, files)}, &bytes.Buffer{}, fixed(keys(files)...), parseDecl, today,
			[]machineTable{{doc: "a/SKILL.md", read: read}})
		require.ErrorIs(t, err, errFindings)
		assert.Contains(t, err.Error(), "a/SKILL.ja.md: 機械が読む表の項目が正本と食い違います（正本にだけ在る: en。訳にだけ在る: ja）")
		assert.Contains(t, err.Error(), "x/orphan.ja.md")
	})

	t.Run("文書が0件なら errNoDocs（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		err := run([]string{"-root", repo(t, goodDecl, nil)}, &bytes.Buffer{}, fixed("other.txt", "x.ja.md"), parseDecl, today, nil)
		require.ErrorIs(t, err, errNoDocs)
		assert.Equal(t, 2, exitCode(err))
	})

	t.Run("パーサーが表を読み飛ばせば errCount（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		dropPending := func(b []byte) (decl, error) {
			d, err := parseDecl(b)
			d.pending = nil

			return d, err
		}
		files := goodFiles()
		err := run([]string{"-root", repo(t, goodDecl, files)}, &bytes.Buffer{}, fixed(keys(files)...), dropPending, today, nil)
		require.ErrorIs(t, err, errCount)
		assert.Equal(t, 2, exitCode(err))
		assert.Contains(t, err.Error(), "見出し exempt 1・pending 1、読んだ表 exempt 1・pending 0")
	})

	t.Run("宣言に読めない行があれば errDecl（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		err := run([]string{"-root", repo(t, goodDecl+"broken\n", files)}, &bytes.Buffer{}, fixed(keys(files)...), parseDecl, today, nil)
		require.ErrorIs(t, err, errDecl)
		assert.Equal(t, 2, exitCode(err))
	})

	t.Run("宣言が無ければ mddoc.ErrRead（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		err := run([]string{"-root", t.TempDir()}, &bytes.Buffer{}, fixed("a.md"), parseDecl, today, nil)
		require.ErrorIs(t, err, mddoc.ErrRead)
		assert.Equal(t, 2, exitCode(err))
	})

	t.Run("宣言が symlink なら mddoc.ErrRead", func(t *testing.T) {
		t.Parallel()
		root := repo(t, goodDecl, nil)
		outside := filepath.Join(t.TempDir(), "d.toml")
		require.NoError(t, os.WriteFile(outside, []byte(goodDecl), 0o600))
		p := filepath.Join(root, filepath.FromSlash(declFile))
		require.NoError(t, os.Remove(p))
		require.NoError(t, os.Symlink(outside, p))
		err := run([]string{"-root", root}, &bytes.Buffer{}, fixed("a.md"), parseDecl, today, nil)
		require.ErrorIs(t, err, mddoc.ErrRead)
		assert.Contains(t, err.Error(), "通常のファイルではありません")
	})

	t.Run("追跡された対の片方が作業ツリーに無ければ mddoc.ErrRead（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		root := repo(t, goodDecl, files)
		require.NoError(t, os.Remove(filepath.Join(root, "a", "SKILL.ja.md")))
		err := run([]string{"-root", root}, &bytes.Buffer{}, fixed(keys(files)...), parseDecl, today, nil)
		require.ErrorIs(t, err, mddoc.ErrRead)
		assert.Equal(t, 2, exitCode(err))
		assert.Contains(t, err.Error(), "a/SKILL.ja.md")
	})

	t.Run("追跡されているのに作業ツリーに無い孤立した訳は、正本の欠けより先に読めないものとして 2", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		root := repo(t, goodDecl, files)
		err := run([]string{"-root", root}, &bytes.Buffer{}, fixed(append(keys(files), "c/README.ja.md")...), parseDecl, today, nil)
		require.ErrorIs(t, err, mddoc.ErrRead)
		assert.Equal(t, 2, exitCode(err))
		assert.Contains(t, err.Error(), "c/README.ja.md")
	})

	t.Run("在るが読めない訳は、対を照らすところで mddoc.ErrRead（終了コード 2）", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		root := repo(t, goodDecl, files)
		ja := filepath.Join(root, "a", "SKILL.ja.md")
		testenv.RequireNonRoot(t, "読めないファイルを root は読めてしまう")
		require.NoError(t, os.Chmod(ja, 0o000))
		t.Cleanup(func() { _ = os.Chmod(ja, 0o600) })
		err := run([]string{"-root", root}, &bytes.Buffer{}, fixed(keys(files)...), parseDecl, today, nil)
		require.ErrorIs(t, err, mddoc.ErrRead)
		assert.Equal(t, 2, exitCode(err))
		assert.Contains(t, err.Error(), "a/SKILL.ja.md")
	})

	t.Run("2組目以降の対も照らす", func(t *testing.T) {
		t.Parallel()
		files := goodFiles()
		files["b/SKILL.md"] = pairDoc
		files["b/SKILL.ja.md"] = strings.Replace(pairJa, "## 使い方", "### 使い方", 1)
		files["b/c.md"] = files["a/c.md"]
		files["b/c.ja.md"] = files["a/c.ja.md"]
		err := run([]string{"-root", repo(t, goodDecl, files)}, &bytes.Buffer{}, fixed(keys(files)...), parseDecl, today, nil)
		require.ErrorIs(t, err, errFindings)
		assert.True(t, strings.HasPrefix(err.Error(), "1 件\n"), err.Error())
		assert.Contains(t, err.Error(), "b/SKILL.ja.md: 見出しの階層の並びが食い違います")
	})

	t.Run("追跡の列挙が失敗すればそのエラー", func(t *testing.T) {
		t.Parallel()
		boom := xerrors.New("git の失敗")
		err := run([]string{"-root", repo(t, goodDecl, nil)}, &bytes.Buffer{}, func(string) ([]string, error) { return nil, boom }, parseDecl, today, nil)
		require.ErrorIs(t, err, boom)
		assert.Equal(t, 2, exitCode(err))
	})

	t.Run("知らない引数は errUsage", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, run([]string{"-x"}, &bytes.Buffer{}, fixed(), parseDecl, today, nil), errUsage)
		require.ErrorIs(t, run([]string{"extra"}, &bytes.Buffer{}, fixed(), parseDecl, today, nil), errUsage)
	})
}

func Test_plan(t *testing.T) {
	t.Parallel()

	d := decl{
		exempt:  []exemptEntry{{line: 1, path: ".github/release/*.md", reason: "r"}},
		pending: []pendingEntry{{line: 5, paths: []string{".github/**", "docs/**"}, expires: "2027-01-31", reason: "r"}},
	}

	t.Run("免除は猶予より先に効き、免除の文書は猶予の当たりに数えない", func(t *testing.T) {
		t.Parallel()
		r := plan(d, []string{".github/release/v0.1.0.md", "docs/a.md"}, nil, today())
		assert.Equal(t, 1, r.exempt)
		assert.Equal(t, 1, r.pending)
		assert.Equal(t, []string{declFile + " 5 行目: 未訳の猶予 \".github/**\" は、訳の無い（免除でない）文書に当たりません"}, r.findings)
	})

	t.Run("猶予に当たっても訳が在れば対として照らす", func(t *testing.T) {
		t.Parallel()
		r := plan(d, []string{".github/release/v0.1.0.md", ".github/x.md", "docs/a.md", "docs/b.md"}, []string{"docs/b.ja.md"}, today())
		assert.Empty(t, r.findings)
		assert.Equal(t, []pair{{doc: "docs/b.md", ja: "docs/b.ja.md"}}, r.pairs)
		assert.Equal(t, 2, r.pending)
	})

	t.Run("形の読めない glob は当てず、宣言の問題として1度だけ挙げる", func(t *testing.T) {
		t.Parallel()
		bad := decl{exempt: []exemptEntry{{line: 1, path: "a/**b", reason: "r"}}}
		r := plan(bad, []string{"a/xb"}, nil, today())
		require.Len(t, r.findings, 2)
		assert.Contains(t, r.findings[0], "免除の path を読めません")
		assert.Contains(t, r.findings[1], "a/xb: 訳 a/xb.ja.md がありません")
	})

	t.Run("形の読めない猶予の glob も当てず、宣言の問題として1度だけ挙げる", func(t *testing.T) {
		t.Parallel()
		bad := decl{pending: []pendingEntry{{line: 1, paths: []string{"a/**b"}, expires: "2027-01-31", reason: "r"}}}
		r := plan(bad, []string{"a/xb"}, nil, today())
		require.Len(t, r.findings, 2)
		assert.Contains(t, r.findings[0], "未訳の猶予の path を読めません")
		assert.Contains(t, r.findings[1], "a/xb: 訳 a/xb.ja.md がありません")
		assert.Zero(t, r.pending)
	})

	t.Run("1つの文書が重なる猶予の glob の両方に当たれば、どちらも古くない", func(t *testing.T) {
		t.Parallel()
		overlap := decl{pending: []pendingEntry{{line: 1, paths: []string{"docs/adr/**", "docs/**"}, expires: "2027-01-31", reason: "r"}}}
		r := plan(overlap, []string{"docs/adr/x.md"}, nil, today())
		assert.Empty(t, r.findings)
		assert.Equal(t, 1, r.pending)
	})

	t.Run("先の免除に取られた文書に当たる後の免除は古くない", func(t *testing.T) {
		t.Parallel()
		overlap := decl{exempt: []exemptEntry{{line: 1, path: "docs/*.md", reason: "r"}, {line: 4, path: "docs/a.md", reason: "r"}}}
		r := plan(overlap, []string{"docs/a.md"}, nil, today())
		assert.Empty(t, r.findings)
		assert.Equal(t, 1, r.exempt)
	})
}

func Test_split(t *testing.T) {
	t.Parallel()

	docs, trans := split([]string{"z.md", "a.ja.md", "b.txt", "a.md", "x.MD", "dir/c.ja.md"})
	assert.Equal(t, []string{"a.md", "z.md"}, docs)
	assert.Equal(t, []string{"a.ja.md", "dir/c.ja.md"}, trans)
}

func Test_exitCode(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"nil は 0":  {err: nil, want: 0},
		"問題は 1":    {err: xerrors.Wrapf(errFindings, "x"), want: 1},
		"番兵は 2":    {err: errCount, want: 2},
		"読めないのは 2": {err: mddoc.ErrRead, want: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, exitCode(tc.err))
		})
	}
}

// gitInit は root を git のリポジトリにし、tracked を追跡させます。
func gitInit(t *testing.T, root string, tracked ...string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q"}, append([]string{"add"}, tracked...)} {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
		cmd.Dir = root
		cmd.Env = cleanEnv()
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
}

// cleanEnv は、GIT_ で始まる変数を外した env を返します。
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}

	return env
}

func Test_jaOf(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a/README.ja.md", jaOf("a/README.md"))
	assert.Equal(t, "x.y.ja.md", jaOf("x.y.md"))
}

func Test_matchExempt(t *testing.T) {
	t.Parallel()

	d := decl{exempt: []exemptEntry{{path: "a/**b"}, {path: "docs/*.md"}, {path: "docs/**"}}}
	assert.Equal(t, 1, matchExempt(d, "docs/x.md"), "形の読めない glob を飛ばし、最初に当たる位置")
	assert.Equal(t, 2, matchExempt(d, "docs/a/x.md"))
	assert.Equal(t, -1, matchExempt(d, "x.md"))
}

func Test_result_classify(t *testing.T) {
	t.Parallel()

	d := decl{
		exempt:  []exemptEntry{{line: 1, path: "x/*.md", reason: "r"}},
		pending: []pendingEntry{{line: 4, paths: []string{"docs/**"}, expires: "2027-01-31", reason: "r"}},
	}
	newHits := func() hits { return hits{exempt: make([]int, 1), pending: [][]int{make([]int, 1)}} }

	t.Run("免除の文書は免除に数え、訳を持てば挙げる", func(t *testing.T) {
		t.Parallel()
		var r result
		h := newHits()
		r.classify(d, "x/a.md", true, h)
		assert.Equal(t, 1, r.exempt)
		assert.Equal(t, []int{1}, h.exempt)
		assert.Equal(t, []string{"x/a.md: 免除（" + declFile + " 1 行目）の文書が訳 x/a.ja.md を持ちます"}, r.findings)
		assert.Empty(t, r.pairs)
	})

	t.Run("訳の在る文書は猶予に当たっても対にし、猶予に数えない", func(t *testing.T) {
		t.Parallel()
		var r result
		h := newHits()
		r.classify(d, "docs/a.md", true, h)
		assert.Equal(t, []pair{{doc: "docs/a.md", ja: "docs/a.ja.md"}}, r.pairs)
		assert.Zero(t, r.pending)
		assert.Equal(t, [][]int{{0}}, h.pending)
	})

	t.Run("訳の無い文書は猶予に当たれば猶予に数える", func(t *testing.T) {
		t.Parallel()
		var r result
		h := newHits()
		r.classify(d, "docs/a.md", false, h)
		assert.Equal(t, 1, r.pending)
		assert.Equal(t, [][]int{{1}}, h.pending)
		assert.Empty(t, r.findings)
	})

	t.Run("どれにも当たらない訳の無い文書は欠けを挙げる", func(t *testing.T) {
		t.Parallel()
		var r result
		r.classify(d, "a.md", false, newHits())
		assert.Equal(t, []string{"a.md: 訳 a.ja.md がありません（免除にも未訳の猶予にも当たりません）"}, r.findings)
	})
}

func Test_hits_matchPending(t *testing.T) {
	t.Parallel()

	d := decl{pending: []pendingEntry{
		{line: 1, paths: []string{"docs/**", "a/**b", "x.md"}},
		{line: 5, paths: []string{"docs/adr/*.md"}},
	}}
	newHits := func() hits { return hits{pending: [][]int{make([]int, 3), make([]int, 1)}} }

	t.Run("当たる path をすべて数える", func(t *testing.T) {
		t.Parallel()
		h := newHits()
		assert.True(t, h.matchPending(d, "docs/adr/a.md"))
		assert.Equal(t, [][]int{{1, 0, 0}, {1}}, h.pending)
	})

	t.Run("glob の形でない path は当てない", func(t *testing.T) {
		t.Parallel()
		h := newHits()
		assert.False(t, h.matchPending(d, "a/xb"))
		assert.Equal(t, [][]int{{0, 0, 0}, {0}}, h.pending)
	})
}

func Test_orphanTranslations(t *testing.T) {
	t.Parallel()

	assert.Nil(t, orphanTranslations([]string{"a.md"}, []string{"a.ja.md"}))
	assert.Equal(t, []string{"b.ja.md: 正本 b.md がありません", "c/d.ja.md: 正本 c/d.md がありません"},
		orphanTranslations([]string{"a.md"}, []string{"a.ja.md", "b.ja.md", "c/d.ja.md"}))
}

func Test_staleDecls(t *testing.T) {
	t.Parallel()

	d := decl{
		exempt:  []exemptEntry{{line: 1, path: "x/*.md"}, {line: 3, path: "y.md"}, {line: 5, path: "a/**b"}},
		pending: []pendingEntry{{line: 7, paths: []string{"docs/**", "z/**", "a/**b"}}},
	}

	t.Run("当たりの無い免除と猶予の path を挙げ、glob の形でないものは挙げない", func(t *testing.T) {
		t.Parallel()
		h := hits{exempt: []int{0, 0, 0}, pending: [][]int{{1, 0, 0}}}
		assert.Equal(t, []string{
			declFile + " 3 行目: 免除 \"y.md\" はどの文書にも当たりません",
			declFile + " 7 行目: 未訳の猶予 \"z/**\" は、訳の無い（免除でない）文書に当たりません",
		}, staleDecls(d, []string{"x/a.md"}, h))
	})

	t.Run("当たりに数えていなくても、文書に当たる免除は古くない", func(t *testing.T) {
		t.Parallel()
		h := hits{exempt: []int{0, 0, 0}, pending: [][]int{{1, 1, 0}}}
		assert.Nil(t, staleDecls(d, []string{"x/a.md", "y.md"}, h))
	})

	t.Run("当たりに数えた免除は古くない", func(t *testing.T) {
		t.Parallel()
		h := hits{exempt: []int{1, 1, 0}, pending: [][]int{{1, 1, 0}}}
		assert.Nil(t, staleDecls(d, nil, h))
	})
}
