package main

import (
	"path/filepath"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// topBlocks は、HCL の構文の library が読んだトップレベルの block の数を返します。
func topBlocks(t *testing.T, src string) int {
	t.Helper()
	f, diags := hclsyntax.ParseConfig([]byte(src), "a.tf", hcl.InitialPos)
	require.False(t, diags.HasErrors(), diags.Error())
	body, ok := f.Body.(*hclsyntax.Body)
	require.True(t, ok)
	return len(body.Blocks)
}

func Test_stripComments(t *testing.T) {
	t.Parallel()

	count := func(t *testing.T, src string) int {
		t.Helper()
		p := filepath.Join(writeTree(t, map[string]string{"a.tf": src}), "a.tf")
		n, err := countLines(p, blockLine)
		require.NoError(t, err)
		return n
	}
	const tail = "output \"kept\" {\n  value = 1\n}\n"

	for name, src := range map[string]string{
		"ヒアドキュメントの行頭の /*":        "locals {\n  a = <<EOT\n/*\nEOT\n}\n" + tail,
		"中点を含む目印":                "locals {\n  a = <<A·B\n/*\nA·B\n}\n" + tail,
		"文字の種類の外で始まる目印":          "locals {\n  a = <<℘\n/*\n℘\n}\n" + tail,
		"字下げを除くヒアドキュメントの /*":     "locals {\n  a = <<-EOT\n    /*\n    EOT\n}\n" + tail,
		"終わりの目印の前後の空白":           "locals {\n  a = <<EOT\n/*\n  EOT \t\n}\n" + tail,
		"CRLF のヒアドキュメント":         "locals {\r\n  a = <<EOT\r\n/*\r\nEOT\r\n}\r\n" + tail,
		"目印を含むだけの行では終わらない":       "locals {\n  a = <<EOT\nEOT x\n/*\nEOT\n}\n" + tail,
		"同じ目印の入れ子のヒアドキュメント":      "locals {\n  a = <<E\n${<<E\ninner\nE\n}\n/*\nE\n}\n" + tail,
		"補間の後ろの目印では終わらない":        "locals {\n  a = <<E\n${1}E\n/*\nE\n}\n" + tail,
		"引用の中の /*":               "locals {\n  a = \"/*\"\n}\n" + tail,
		"引用の中のエスケープした引用符":        "locals {\n  a = \"\\\"/*\"\n}\n" + tail,
		"補間の中の引用の /*":            "locals {\n  a = \"${\"/*\"}/*\"\n}\n" + tail,
		"補間の中の波括弧":               "locals {\n  a = \"${{ b = \"}\" }.b}/*\"\n}\n" + tail,
		"エスケープした補間":              "locals {\n  a = \"$${/*\"\n  b = \"%%{/*\"\n}\n" + tail,
		"指令の中の引用の /*":            "locals {\n  a = \"%{ if \"/*\" == \"\" }x%{ endif }\"\n}\n" + tail,
		"行の途中で始まるコメント":           "locals {\n  a = 1 /* x\nignored {}\n*/\n}\n" + tail,
		"ラベルと { の間のコメント":         "module \"m\" /* note */ {\n}\n" + tail,
		"ラベルと { の間の、行をまたぐコメント":   "module \"m\" /* a\nb */ {\n}\n" + tail,
		"# の後の /*":               "# /*\n" + tail,
		"// の後の /*":              "// /*\n" + tail,
		"# の後のヒアドキュメントの始まり":      "# <<EOT\n" + tail,
		"閉じる記号と重ならない開く記号":        "/*/ x\nignored {}\n*/\n" + tail,
		"字下げしたコメントの後の入れ子の block": "terraform {\n  /* note */ backend \"s3\" {}\n}\n" + tail,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, topBlocks(t, src), count(t, src))
		})
	}

	t.Run("ヒアドキュメントの中の、block に見える行は数え過ぎる", func(t *testing.T) {
		t.Parallel()
		src := "locals {\n  a = <<EOT\nmodule \"fake\" {\nEOT\n}\n" + tail
		assert.Equal(t, topBlocks(t, src)+1, count(t, src))
	})
}

func Test_hclFrame_codeStep(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct {
		rest         string
		head, nested bool
		want         hclStep
	}{
		"行の先頭のコメントは続く空白ごと消す": {rest: "/* a */ \tb", head: true, want: hclStep{size: 9}},
		"途中のコメントは空白1つ":       {rest: "/* a */ b", want: hclStep{size: 7, emit: " "}},
		"閉じないコメントは最後まで":      {rest: "/* a\nb", head: true, want: hclStep{size: 6, emit: " "}},
		"行のコメントは改行を残す":       {rest: "# a\nb", want: hclStep{size: 3}},
		"引用を開く":              {rest: `"a`, want: hclStep{size: 1, emit: `"`, push: &hclFrame{kind: frameQuote}}},
		"ヒアドキュメントを開く":        {rest: "<<-E_1\nx", want: hclStep{size: 7, emit: "<<-E_1\n", push: &hclFrame{kind: frameHeredoc, marker: "E_1"}}},
		"入れ子の式を閉じる":          {rest: "}", nested: true, want: hclStep{size: 1, emit: "}", pop: true}},
		"外側の } では戻らない":       {rest: "}", want: hclStep{size: 1, emit: "}"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, (&hclFrame{}).codeStep(tt.rest, tt.head, tt.nested))
		})
	}

	t.Run("開いた { を閉じるまで、入れ子の式を閉じない", func(t *testing.T) {
		t.Parallel()
		f := &hclFrame{}
		assert.False(t, f.codeStep("{", false, true).pop)
		assert.False(t, f.codeStep("}", false, true).pop)
		assert.True(t, f.codeStep("}", false, true).pop)
	})
}

func Test_hclFrame_textStep(t *testing.T) {
	t.Parallel()

	quote, heredoc := hclFrame{kind: frameQuote}, hclFrame{kind: frameHeredoc, marker: "E"}
	for name, tt := range map[string]struct {
		frame     hclFrame
		rest      string
		lineStart bool
		want      hclStep
	}{
		"引用を閉じる":             {frame: quote, rest: `"a`, want: hclStep{size: 1, emit: `"`, pop: true}},
		"エスケープは2文字で読む":       {frame: quote, rest: `\"a`, want: hclStep{size: 2, emit: `\"`}},
		"最後の1文字の逆斜線":         {frame: quote, rest: `\`, want: hclStep{size: 1, emit: `\`}},
		"ヒアドキュメントの引用符は文字":    {frame: heredoc, rest: `"a`, want: hclStep{size: 1, emit: `"`}},
		"補間を開く":              {frame: heredoc, rest: "${a", want: hclStep{size: 2, emit: "${", push: &hclFrame{}}},
		"エスケープした指令":          {frame: quote, rest: "%%{a", want: hclStep{size: 3, emit: "%%{"}},
		"目印の行で閉じ、改行を残す":      {frame: heredoc, rest: " E \nb", lineStart: true, want: hclStep{size: 3, emit: " E ", pop: true}},
		"行の途中の目印では閉じない":      {frame: heredoc, rest: "E\nb", want: hclStep{size: 1, emit: "E"}},
		"改行で終わらない目印の行では閉じない": {frame: heredoc, rest: "E", lineStart: true, want: hclStep{size: 1, emit: "E"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, tt.frame.textStep(tt.rest, tt.lineStart))
		})
	}
}

// FuzzStripComments は、HCL として読める source で、コメントを除いても、コメントが残らず、HCL として読めたまま、
// コメントと改行のほかの字句の並びが変わらないことを見る。
func FuzzStripComments(f *testing.F) {
	for _, s := range []string{
		"", "a = 1 # x\n", "/* a */ b {}\n", "module \"m\" /* a\nb */ {\n}\n", "a = \"${\"/*\"}\"\n",
		"a = <<E\n${<<E\ninner\nE\n}\n/*\nE\n", "a = <<-E\n  $${/*\n  E\n",
	} {
		f.Add(s)
	}
	words := func(src string) []string {
		tokens, _ := hclsyntax.LexConfig([]byte(src), "a.tf", hcl.InitialPos)
		var out []string
		for _, tok := range tokens {
			if tok.Type != hclsyntax.TokenComment && tok.Type != hclsyntax.TokenNewline {
				out = append(out, string(tok.Bytes))
			}
		}
		return out
	}
	f.Fuzz(func(t *testing.T, src string) {
		got := stripComments(src)
		if _, diags := hclsyntax.ParseConfig([]byte(src), "a.tf", hcl.InitialPos); diags.HasErrors() {
			return
		}
		assert.Equal(t, words(src), words(got))
		_, diags := hclsyntax.ParseConfig([]byte(got), "a.tf", hcl.InitialPos)
		assert.False(t, diags.HasErrors(), diags.Error())
		tokens, _ := hclsyntax.LexConfig([]byte(got), "a.tf", hcl.InitialPos)
		for _, tok := range tokens {
			assert.NotEqual(t, hclsyntax.TokenComment, tok.Type)
		}
	})
}
