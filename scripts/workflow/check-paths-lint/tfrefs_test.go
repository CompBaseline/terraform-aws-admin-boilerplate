package main

import (
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/checksdecl"
)

// refsOf は、ファイル f の中身 src の式が読むものと、決められない式の文を返す。
func refsOf(t *testing.T, f, src string, tracked ...string) (map[string]string, []string) {
	t.Helper()
	files := map[string]string{f: src}
	for _, p := range tracked {
		files[p] = ""
	}
	refs, msgs, err := terraformRefs(writeRepo(t, files), append(tracked, f), append(tracked, f), true)
	require.NoError(t, err)
	return refs, msgs
}

func Test_terraformRefs(t *testing.T) {
	t.Parallel()

	t.Run("path.module からのパスと、テストの作業ディレクトリからのパスを解く", func(t *testing.T) {
		t.Parallel()
		refs, msgs := refsOf(t, "env/dev/main.tf", "locals {\n  a = file(\"${path.module}/../../conf/a.json\")\n}\n", "conf/a.json")
		assert.Empty(t, msgs)
		assert.Equal(t, map[string]string{"conf/a.json": "env/dev/main.tf:2"}, refs)
		refs, msgs = refsOf(t, "env/dev/tests/x.tftest.hcl", "run \"a\" {\n  assert {\n    condition = file(\"../../conf/a.json\") == file(\"main.tf\")\n    error_message = \"x\"\n  }\n}\n", "conf/a.json", "env/dev/main.tf")
		assert.Empty(t, msgs)
		assert.Equal(t, map[string]string{"conf/a.json": "env/dev/tests/x.tftest.hcl:3", "env/dev/main.tf": "env/dev/tests/x.tftest.hcl:3"}, refs)
	})

	t.Run("templatefile の読むテンプレートも返す", func(t *testing.T) {
		t.Parallel()
		refs, msgs := refsOf(t, "env/dev/main.tf", "locals {\n  a = templatefile(\"${path.module}/notice.md\", {})\n}\n", "env/dev/notice.md")
		assert.Empty(t, msgs)
		assert.Contains(t, refs, "env/dev/notice.md")
	})

	t.Run("テンプレートの中の式も読む", func(t *testing.T) {
		t.Parallel()
		refs, _ := refsOf(t, "usecases/a/t.tftpl", "x ${file(\"${path.module}/README.md\")}\n", "usecases/a/README.md")
		assert.Contains(t, refs, "usecases/a/README.md")
	})

	t.Run("テストを読まない検査では、テストの式を見ない", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"env/a.tftest.hcl": "run \"a\" {\n  x = file(var.p)\n}\n"})
		refs, msgs, err := terraformRefs(repo, []string{"env/a.tftest.hcl"}, []string{"env/a.tftest.hcl"}, false)
		require.NoError(t, err)
		assert.Empty(t, refs)
		assert.Empty(t, msgs)
	})

	for name, expr := range map[string]string{
		"引数を決められない file":                   `file(var.p)`,
		"作業ディレクトリに依る .tf の file":           `file("a.json")`,
		"追跡していないファイル":                      `file("${path.module}/none.json")`,
		"拡張子を限らない fileset":                 `fileset(path.module, "*")`,
		"md に当たる fileset":                  `fileset(path.module, "*.md")`,
		"木の外の fileset":                     `fileset("${path.module}/../../docs", "*.tf")`,
		"fileset でない並びを回す変数の file":         `[for f in var.fs : file(f)]`,
		"fileset の for の内側で束縛し直した変数の file": `[for f in fileset(path.module, "*.tf") : [for f in ["README.md"] : file(f)]]`,
		"fileset の for の内側のキーで束縛し直した file": `[for f, v in fileset(path.module, "*.tf") : [for f, w in var.x : file(f)]]`,
		"fileset の for の外の同じ名前の file":      `[[for f in fileset(path.module, "*.tf") : f], file(f)]`,
	} {
		t.Run(name+" は文を返す", func(t *testing.T) {
			t.Parallel()
			_, msgs := refsOf(t, "env/dev/main.tf", "locals {\n  a = "+expr+"\n}\n")
			require.Len(t, msgs, 1)
			assert.Contains(t, msgs[0], "env/dev/main.tf:2")
		})
	}

	t.Run("検査が読む拡張子だけの fileset を回す file は通す", func(t *testing.T) {
		t.Parallel()
		refs, msgs := refsOf(t, "env/dev/tests/x.tftest.hcl", "run \"a\" {\n  x = [for f in fileset(\".\", \"*.tf\") : file(f)]\n}\n")
		assert.Empty(t, msgs)
		assert.Equal(t, map[string]string{"env/dev/": "env/dev/tests/x.tftest.hcl:2"}, refs)
	})

	t.Run("内側の for の回す並びの中では、外側の束縛で読む", func(t *testing.T) {
		t.Parallel()
		_, msgs := refsOf(t, "env/dev/tests/x.tftest.hcl", "run \"a\" {\n  x = [for f in fileset(\".\", \"*.tf\") : [for f in [file(f)] : f]]\n}\n")
		assert.Empty(t, msgs)
	})

	t.Run("HCL として読めないか、ファイルが無ければ errUnreadable", func(t *testing.T) {
		t.Parallel()
		repo := writeRepo(t, map[string]string{"env/a.tf": "locals {\n"})
		for _, f := range []string{"env/a.tf", "env/none.tf"} {
			_, _, err := terraformRefs(repo, []string{f}, []string{f}, true)
			require.ErrorIs(t, err, errUnreadable, f)
		}
	})
}

func Test_tfRefs_read(t *testing.T) {
	t.Parallel()

	t.Run("cwd が真のときだけ、相対のパスを dir から引く", func(t *testing.T) {
		t.Parallel()
		for cwd, want := range map[bool]int{true: 0, false: 1} {
			r := &tfRefs{known: checksdecl.TrackedNames([]string{"env/a.json"}), refs: map[string]string{}}
			require.NoError(t, r.read("env/a.tf", "env", []byte("locals {\n  a = file(\"a.json\")\n}\n"), cwd))
			assert.Len(t, r.msgs, want)
			assert.Len(t, r.refs, 1-want)
		}
	})
}

func Test_tfRefs_add(t *testing.T) {
	t.Parallel()

	t.Run("最初に読んだ場所を残す", func(t *testing.T) {
		t.Parallel()
		r := &tfRefs{refs: map[string]string{}}
		r.add("a", "x:1")
		r.add("a", "y:2")
		assert.Equal(t, map[string]string{"a": "x:1"}, r.refs)
	})
}

// exprOf は、src を式として読む。
func exprOf(t *testing.T, src string) hclsyntax.Expression {
	t.Helper()
	e, diags := hclsyntax.ParseExpression([]byte(src), "x", hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())
	return e
}

func Test_refWalker_Enter(t *testing.T) {
	t.Parallel()

	t.Run("for の変数を、fileset を回すかとともに積む", func(t *testing.T) {
		t.Parallel()
		w := &refWalker{r: &tfRefs{}}
		_ = w.Enter(exprOf(t, `[for f in fileset(".", "*.tf") : f]`))
		_ = w.Enter(exprOf(t, `[for f in var.x : f]`))
		_ = w.Enter(exprOf(t, `[for i, f in fileset(".", "*.tf") : f]`))
		assert.Equal(t, []loopVars{{val: "f", fileset: true}, {val: "f"}, {key: "i", val: "f", fileset: true}}, w.fors)
		assert.Empty(t, w.loops)
		_ = w.Enter(hclsyntax.ChildScope{})
		assert.Equal(t, []loopVars{{key: "i", val: "f", fileset: true}}, w.loops)
	})
}

func Test_refWalker_fromFileset(t *testing.T) {
	t.Parallel()

	t.Run("最も内側の束縛で決める", func(t *testing.T) {
		t.Parallel()
		w := &refWalker{loops: []loopVars{{val: "f", fileset: true}, {val: "g", fileset: true}, {key: "f", val: "v"}}}
		assert.False(t, w.fromFileset("f"))
		assert.True(t, w.fromFileset("g"))
		assert.False(t, w.fromFileset("none"))
	})
}

func Test_refWalker_Exit(t *testing.T) {
	t.Parallel()

	t.Run("for の中の式を抜けると変数を降ろし、ほかの式では降ろさない", func(t *testing.T) {
		t.Parallel()
		w := &refWalker{loops: []loopVars{{val: "f"}}, fors: []loopVars{{val: "f"}}}
		_ = w.Exit(exprOf(t, `"a"`))
		assert.Len(t, w.loops, 1)
		_ = w.Exit(hclsyntax.ChildScope{})
		assert.Empty(t, w.loops)
		_ = w.Exit(exprOf(t, `[for f in var.x : f]`))
		assert.Empty(t, w.fors)
	})
}

func Test_refWalker_call(t *testing.T) {
	t.Parallel()

	t.Run("core:: を付けた関数も読み、ほかの関数は読まない", func(t *testing.T) {
		t.Parallel()
		w := &refWalker{r: &tfRefs{refs: map[string]string{}}, file: "env/a.tf"}
		for _, src := range []string{`core::file(var.p)`, `upper(var.p)`} {
			c, ok := exprOf(t, src).(*hclsyntax.FunctionCallExpr)
			require.True(t, ok)
			w.call(c)
		}
		require.Len(t, w.r.msgs, 1)
		assert.Contains(t, w.r.msgs[0], "file")
	})
}

func Test_refWalker_fileset(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]int{
		`fileset(path.module, "**/*.hcl")`:  0,
		`fileset(path.module, "*.tftpl")`:   1,
		`fileset(path.module, "*.{tf,md}")`: 1,
		`fileset(path.module, var.p)`:       1,
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			c, ok := exprOf(t, src).(*hclsyntax.FunctionCallExpr)
			require.True(t, ok)
			w := &refWalker{r: &tfRefs{refs: map[string]string{}}, dir: "env/dev"}
			w.fileset(c, "x:1")
			assert.Len(t, w.r.msgs, want)
			assert.Len(t, w.r.refs, 1-want, "通す fileset は、探すディレクトリを読むものに足す")
		})
	}
}

func Test_refWalker_resolve(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]string{
		`path.module`:                 "env/dev",
		`"${path.module}"`:            "env/dev",
		`"${path.module}/../a"`:       "env/a",
		`"b/c"`:                       "env/dev/b/c",
		`"/abs"`:                      "",
		`"${path.module}a"`:           "",
		`"${path.root}/a"`:            "",
		`"${path.module}/${var.x}/a"`: "",
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			got, ok := (&refWalker{dir: "env/dev", cwd: true}).resolve(exprOf(t, src))
			assert.Equal(t, want, got)
			assert.Equal(t, want != "", ok)
		})
	}
}

func Test_isPathModule(t *testing.T) {
	t.Parallel()

	t.Run("path.module だけを認める", func(t *testing.T) {
		t.Parallel()
		assert.True(t, isPathModule(exprOf(t, `path.module`)))
		assert.True(t, isPathModule(exprOf(t, `"${path.module}"`)))
		assert.False(t, isPathModule(exprOf(t, `path.root`)))
		assert.False(t, isPathModule(exprOf(t, `path.module.x`)))
	})
}

func Test_literal(t *testing.T) {
	t.Parallel()

	t.Run("補間の無い文字列だけを返す", func(t *testing.T) {
		t.Parallel()
		got, ok := literal(exprOf(t, `"a"`))
		assert.True(t, ok)
		assert.Equal(t, "a", got)
		for _, src := range []string{`"a${var.x}"`, `1`, `null`, `var.x`} {
			_, ok := literal(exprOf(t, src))
			assert.False(t, ok, src)
		}
	})
}
