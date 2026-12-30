package main

import (
	"regexp"
	"strings"
)

type frameKind int

const (
	frameCode frameKind = iota
	frameQuote
	frameHeredoc
)

// hclFrame は、HCL の字句の入れ子の1段です。文字列とヒアドキュメントは `${` と `%{` で式へ戻り、その式の中に、また文字列と
// ヒアドキュメントを置けます。
type hclFrame struct {
	kind frameKind
	// marker は、ヒアドキュメントを閉じる目印。
	marker string
	// depth は、式の中で開いている `{` の数。
	depth int
}

// hclStep は、読み進める1歩です。
type hclStep struct {
	size int
	emit string
	push *hclFrame
	pop  bool
}

// heredocHead は、ヒアドキュメントの始まり。目印は HCL の識別子で、コード点の列挙は、文字の種類で表せない Unicode の
// Other_ID_Start と Other_ID_Continue。
var heredocHead = regexp.MustCompile(`^<<-?([\p{L}\p{Nl}_\x{1885}\x{1886}\x{2118}\x{212E}\x{309B}\x{309C}]` +
	`[\p{L}\p{Nl}\p{Mn}\p{Mc}\p{Nd}\p{Pc}\x{2118}\x{212E}\x{309B}\x{309C}\x{B7}\x{387}\x{1369}-\x{1371}\x{19DA}-]*)\r?\n`)

// stripComments は、HCL の source からコメントを除きます。文字列とヒアドキュメントの中の `/*`・`#`・`//` はコメントではありません。
//
// 行の先頭のブロックコメントは続く空白ごと消し、ほかは空白1つにします。コメントの中の改行は残しません（HCL は、そこで行を
// 分けません）。hcl-input の読み取りとは別の経路で数えるための道具なので、HCL の構文の library は使いません。
func stripComments(src string) string {
	var out strings.Builder
	frames := []hclFrame{{kind: frameCode}}
	lineStart, head := true, true
	for i := 0; i < len(src); {
		top := &frames[len(frames)-1]
		var st hclStep
		if top.kind == frameCode {
			st = top.codeStep(src[i:], head, len(frames) > 1)
		} else {
			st = top.textStep(src[i:], lineStart)
		}
		out.WriteString(st.emit)
		i += st.size
		lineStart = strings.HasSuffix(st.emit, "\n")
		head = lineStart || head && strings.Trim(st.emit, " \t") == ""
		if st.pop {
			frames = frames[:len(frames)-1]
		}
		if st.push != nil {
			frames = append(frames, *st.push)
		}
	}

	return out.String()
}

// codeStep は、式の並びの1歩を読みます。head は行にまだ空白しか出していないこと、nested は文字列かヒアドキュメントの中の式で
// あることです。
func (f *hclFrame) codeStep(rest string, head, nested bool) hclStep {
	switch {
	case strings.HasPrefix(rest, "/*"):
		size := len(rest)
		if _, after, closed := strings.Cut(rest[2:], "*/"); closed {
			size -= len(after)
			if head {
				return hclStep{size: size + len(after) - len(strings.TrimLeft(after, " \t"))}
			}
		}
		return hclStep{size: size, emit: " "}
	case rest[0] == '#', strings.HasPrefix(rest, "//"):
		line, _, _ := strings.Cut(rest, "\n")
		return hclStep{size: len(line)}
	case rest[0] == '"':
		return hclStep{size: 1, emit: rest[:1], push: &hclFrame{kind: frameQuote}}
	case rest[0] == '{':
		f.depth++
	case rest[0] == '}' && f.depth == 0 && nested:
		return hclStep{size: 1, emit: rest[:1], pop: true}
	case rest[0] == '}':
		f.depth--
	}
	if m := heredocHead.FindStringSubmatch(rest); m != nil {
		return hclStep{size: len(m[0]), emit: m[0], push: &hclFrame{kind: frameHeredoc, marker: m[1]}}
	}
	return hclStep{size: 1, emit: rest[:1]}
}

// textStep は、文字列かヒアドキュメントの1歩を読みます。lineStart は、行の先頭であることです。
func (f *hclFrame) textStep(rest string, lineStart bool) hclStep {
	if f.kind == frameHeredoc && lineStart {
		if line, _, ok := strings.Cut(rest, "\n"); ok && strings.TrimSpace(line) == f.marker {
			return hclStep{size: len(line), emit: line, pop: true}
		}
	}
	size := 1
	switch {
	case f.kind == frameQuote && rest[0] == '"':
		return hclStep{size: 1, emit: rest[:1], pop: true}
	case f.kind == frameQuote && rest[0] == '\\' && len(rest) > 1 && rest[1] != '\n':
		size = 2
	case strings.HasPrefix(rest, "$${"), strings.HasPrefix(rest, "%%{"):
		size = 3
	case strings.HasPrefix(rest, "${"), strings.HasPrefix(rest, "%{"):
		return hclStep{size: 2, emit: rest[:2], push: &hclFrame{kind: frameCode}}
	}
	return hclStep{size: size, emit: rest[:size]}
}
