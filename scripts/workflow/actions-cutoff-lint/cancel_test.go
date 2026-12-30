package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newParser(src string) *condParser {
	p := &condParser{src: src, step: true, out: &cutoffCond{domains: map[string][]string{}}}
	p.tokenize()
	return p
}

func Test_cutoffProblem(t *testing.T) {
	t.Parallel()

	const (
		noReach = "always() / cancelled() が要ります"
		dead    = "必ず偽になります"
		unread  = "この検査が読めない項"
	)
	for name, tt := range map[string]struct {
		cond string
		want string
	}{
		"always()":                      {"always()", ""},
		"cancelled()":                   {"cancelled()", ""},
		"空白入りの呼び出し":                     {"always( )", ""},
		"関数名の大小を問わない":                   {"Always() || CANCELLED()", ""},
		"failure() は cancelled で false": {"failure()", noReach},
		"success() だけ":                  {"success()", noReach},
		"条件を書かない（暗黙の success()）":        {"", noReach},
		"否定した failure() だけ":             {"!failure()", noReach},
		"接尾辞一致の識別子":                     {"myalways()", unread},
		"否定した always()":                 {"!always()", dead},
		"否定した cancelled()":              {"!cancelled()", dead},
		"打ち切りと矛盾する積":                    {"always() && (!cancelled() || false)", dead},
		"括弧と否定の組み合わせ":                   {"${{ !(failure() || !cancelled()) }}", ""},
		"関数と真偽の比較":                      {"always() && cancelled() == false", unread},
		"準備の確認を伴う条件":                    {"(steps.setup.outcome == 'success' || steps.retry.outcome == 'success') && always()", ""},
		"選びを読む条件":                       {"always() && (needs.a.outputs.run == '' || contains(fromJSON(needs.a.outputs.run), 'a:b'))", ""},
		"文字列の中の状態関数":                    {"github.event_name == 'cancelled() || always()'", noReach},
		"文字列の大小を問わない比較":                 {"always() && github.event_name == 'Pull_Request'", ""},
		"同じ step の2つの結果":                {"always() && steps.a.outcome == 'success' && steps.a.outcome == 'failure'", dead},
		"ありえない結果の名前":                    {"always() && steps.a.outcome == 'passed'", dead},
		"表に無い context":                  {"always() && runner.os == 'Linux'", unread},
		"真偽でない参照だけの項":                   {"always() && needs.a.outputs.run", unread},
		"式の外の文字":                        {"${{ always() }} && true", unread},
		"空の配列と、その中の値":                   {"always() && needs.a.outputs.l == '[]' && contains(fromJSON(needs.a.outputs.l), 'x')", dead},
		"配列の字面と、その中の値":                  {"always() && needs.a.outputs.l == '[\"x\"]' && contains(fromJSON(needs.a.outputs.l), 'X')", ""},
		"改行を含む文字列":                      {"always() && steps.a.outputs.x != '\n'", unread},
		"閉じない文字列":                       {"always() && contains(fromJSON(needs.a.outputs.l), ')", unread},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := cutoffProblem(tt.cond, nil)
			if tt.want == "" {
				assert.Empty(t, got)
				return
			}
			assert.Contains(t, got, tt.want)
		})
	}

	t.Run("読めない項だけを名指す", func(t *testing.T) {
		t.Parallel()
		got := cutoffProblem("always() && (runner.debug || inputs.a) && !hashFiles('x')", nil)
		assert.Contains(t, got, "読めない項 `runner.debug`・`!hashFiles('x')` が")
	})

	t.Run("組み合わせが上限を超える式だけを落とす", func(t *testing.T) {
		t.Parallel()
		terms := []string{"always()"}
		for _, c := range "abcdefghijklmnop" {
			terms = append(terms, "inputs."+string(c))
		}
		assert.Empty(t, cutoffProblem(strings.Join(terms, " && "), nil))
		terms = append(terms, "inputs.q")
		assert.Contains(t, cutoffProblem(strings.Join(terms, " && "), nil), "通りを超え")
	})

	t.Run("長すぎる式を読まずに落とす", func(t *testing.T) {
		t.Parallel()
		const pad = maxCondBytes - len("always()")
		assert.Empty(t, cutoffProblem(strings.Repeat("(", pad/2)+"always()"+strings.Repeat(")", pad/2), nil))
		assert.Contains(t, cutoffProblem(strings.Repeat("(", pad+1)+"always()", nil), "バイトを超え")
	})

	t.Run("同じ字面の読めない項は1度だけ名指す", func(t *testing.T) {
		t.Parallel()
		assert.Contains(t, cutoffProblem("&& &&", nil), "読めない項 `&& &&` が")
	})

	t.Run("job の if: は、待つ job を1つずつ打ち切って見る", func(t *testing.T) {
		t.Parallel()
		needs := []string{"scan", "Findings"}
		assert.Empty(t, cutoffProblem("always() && needs.Findings.result != 'skipped'", needs))
		assert.Empty(t, cutoffProblem("always() && (needs.scan.result == 'cancelled' || needs.Findings.result == 'cancelled')", needs))
		assert.Contains(t, cutoffProblem("always() && needs.Findings.result == 'success'", needs), "待つ job `Findings` が打ち切られると")
	})

	t.Run("job の if: では、step だけの参照を読まない", func(t *testing.T) {
		t.Parallel()
		for _, term := range []string{"job.status == 'cancelled'", "steps.a.outcome == 'success'", "steps.a.outputs.b == 'c'"} {
			assert.Empty(t, cutoffProblem("always() && "+term, nil), term)
			assert.Contains(t, cutoffProblem("always() && "+term, []string{}), unread, term)
		}
	})
}

func Test_togetherProblem(t *testing.T) {
	t.Parallel()
	const job = "always() && needs.a.outputs.m == 'on'"
	needs := []string{"a"}
	dead := "待つ job `a` が打ち切られると"
	assert.Contains(t, togetherProblem(job, "always() && needs.a.outputs.m != 'on'", needs), dead)
	assert.Contains(t, togetherProblem(job, "always() && needs.a.outputs.m == 'off'", needs), dead)
	assert.Empty(t, togetherProblem(job, "always() && needs.a.outputs.m != 'off'", needs))
	assert.Empty(t, togetherProblem("${{ always() }}", "always() && steps.a.outcome == 'failure'", needs))
	assert.Contains(t, togetherProblem("always()", "always() && needs.a.result == 'success'", needs), dead)

	inputs := func(names string) string {
		terms := []string{"always()"}
		for _, c := range names {
			terms = append(terms, "inputs."+string(c))
		}
		return strings.Join(terms, " && ")
	}
	assert.Contains(t, togetherProblem(inputs("abcdefghi"), inputs("jklmnopq"), needs), "通りを超え")
}

func Test_cutoffCond_sceneProblem(t *testing.T) {
	t.Parallel()
	c := parseCond("needs.a.result == 'success'", false)
	assert.Empty(t, c.sceneProblem(nil))
	assert.Empty(t, c.sceneProblem([]string{"b"}))
	assert.Contains(t, c.sceneProblem([]string{"b", "A"}), "待つ job `A` が打ち切られると")
	assert.Contains(t, parseCond("false", true).sceneProblem(nil), "job が打ち切られると")
}

func Test_cutoffCond_canHold(t *testing.T) {
	t.Parallel()
	c := cutoffCond{
		eval:    func(env map[string]string) bool { return env["a"] == "2" && env["b"] == "y" },
		domains: map[string][]string{"a": {"1", "2"}, "b": {"x", "y"}},
	}
	ok, tooMany := c.canHold(nil)
	assert.True(t, ok, "最後の組み合わせまで試す")
	assert.False(t, tooMany)
	ok, _ = c.canHold(map[string]string{"a": "1"})
	assert.False(t, ok, "固定した値を変えない")
	c.domains["c"] = make([]string, maxCondCases)
	_, tooMany = c.canHold(nil)
	assert.True(t, tooMany)
}

func Test_parseCond(t *testing.T) {
	t.Parallel()
	c := parseCond("always() && inputs.a", true)
	assert.True(t, c.reach)
	assert.Empty(t, c.unread)
	assert.Equal(t, map[string][]string{"inputs.a": boolTexts}, c.domains)
	assert.False(t, c.eval(map[string]string{"inputs.a": "false"}))
	assert.Equal(t, []string{"always())"}, parseCond("always())", true).unread, "余った字句を残さない")
	assert.False(t, parseCond(" ", true).eval(nil))
}

func Test_condParser_tokenize(t *testing.T) {
	t.Parallel()
	texts := func(src string) []string {
		var out []string
		for _, tok := range newParser(src).toks {
			assert.Equal(t, tok.text, src[tok.from:tok.to])
			out = append(out, tok.text)
		}
		return out
	}
	assert.Equal(t, []string{"!", "a.b-c", "==", "'x && ''y'' '"}, texts("!a.b-c == 'x && ''y'' '"))
	assert.Equal(t, []string{"0", "'", "a"}, texts("0 'a"), "知らない文字は1文字ずつ")
}

func Test_condParser_peek(t *testing.T) {
	t.Parallel()
	p := newParser("a")
	assert.Equal(t, "a", p.peek())
	p.pos++
	assert.Empty(t, p.peek())
}

func Test_condParser_take(t *testing.T) {
	t.Parallel()
	p := newParser("Always()")
	_, ok := p.take("", ")")
	assert.False(t, ok)
	assert.Zero(t, p.pos, "合わなければ進めない")
	got, ok := p.take("", "(", ")")
	assert.True(t, ok)
	assert.Equal(t, []string{"always", "(", ")"}, got)
	_, ok = p.take("")
	assert.False(t, ok, "字句が尽きた")
}

func Test_condParser_or(t *testing.T) {
	t.Parallel()
	assert.True(t, newParser("true || false && false").or()(nil), "&& が先に結び付く")
	assert.False(t, newParser("false || false").or()(nil))
}

func Test_condParser_and(t *testing.T) {
	t.Parallel()
	p := newParser("true && true || false")
	assert.True(t, p.and()(nil))
	assert.Equal(t, "||", p.peek())
	assert.False(t, newParser("true && false").and()(nil))
}

func Test_condParser_operand(t *testing.T) {
	t.Parallel()
	p := newParser("f(a && b) == 'c' && true")
	assert.False(t, p.operand()(nil))
	assert.Equal(t, []string{"f(a && b) == 'c'"}, p.out.unread)
	assert.Equal(t, "&&", p.peek())

	p = newParser("(runner.os)")
	p.operand()
	assert.Equal(t, []string{"runner.os"}, p.out.unread, "内側の項だけを名指す")
}

func Test_condParser_skip(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{"a(b || c) || d": "||", "a) && b": ")", "a b": ""} {
		p := newParser(src)
		p.skip()
		assert.Equal(t, want, p.peek(), src)
	}
}

func Test_condParser_unary(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]bool{"!false": true, "!!false": false, "!(true && false)": true} {
		eval, ok := newParser(src).unary()
		require.True(t, ok, src)
		assert.Equal(t, want, eval(nil), src)
	}
	for _, src := range []string{"!job.status == 'x'", "(true", "!"} {
		_, ok := newParser(src).unary()
		assert.False(t, ok, src)
	}
}

func Test_condParser_term(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]bool{"always()": true, "cancelled()": true, "failure()": false, "success()": false, "true": true, "FALSE": false} {
		p := newParser(src)
		eval, ok := p.term()
		require.True(t, ok, src)
		assert.Equal(t, want, eval(nil), src)
		assert.Equal(t, src == "always()" || src == "cancelled()", p.out.reach, src)
	}
	for _, src := range []string{"", "f()", "null", "contains(fromJSON(steps.a.outputs.b), 'x')", "contains(fromJSON(needs.a.outputs.b), inputs.x)"} {
		_, ok := newParser(src).term()
		assert.False(t, ok, src)
	}
}

func Test_condParser_compare(t *testing.T) {
	t.Parallel()
	const ref = "steps.a.outputs.b"
	p := newParser("== 'it''s'")
	eval, ok := p.compare(ref)
	require.True(t, ok)
	assert.True(t, eval(map[string]string{ref: "it's"}))
	assert.Equal(t, []string{otherText, "it's"}, p.out.domains[ref])

	eval, ok = newParser("!= 'x'").compare(ref)
	require.True(t, ok)
	assert.False(t, eval(map[string]string{ref: "x"}))

	for _, src := range []string{"", "== true", "&& 'x'", "== '"} {
		_, ok := newParser(src).compare(ref)
		assert.False(t, ok, src)
	}
	_, ok = newParser("== 'x'").compare("'x'")
	assert.False(t, ok, "リテラルどうしは読まない")
}

func Test_condParser_domain(t *testing.T) {
	t.Parallel()
	p := newParser("")
	assert.Equal(t, []string{"pull_request"}, p.domain(refEventName, "push"))
	assert.Equal(t, []string{resultCancelled}, p.domain(refJobStatus, "x"))
	assert.Equal(t, stepStatuses, p.domain("needs.a.result", "x"))
	assert.Equal(t, stepStatuses, p.domain("steps.a.conclusion", "x"))
	p.out.domains["needs.a.outputs.b"] = []string{otherText, "x"}
	assert.Equal(t, []string{otherText, "x"}, p.domain("needs.a.outputs.b", "x"), "同じ文字列を2度足さない")
	assert.Equal(t, []string{otherText, "x", "y"}, p.domain("needs.a.outputs.b", "y"))
	assert.Nil(t, p.domain("env.a", "x"))
}

func Test_condParser_listed(t *testing.T) {
	t.Parallel()
	const ref = "needs.a.outputs.l"
	p := newParser("")
	eval := p.listed(ref, "x")
	assert.Equal(t, []string{otherText}, p.out.domains[ref])
	flag := "contains " + ref + " x"
	assert.Equal(t, boolTexts, p.out.domains[flag])
	for text, want := range map[string]bool{otherText: true, `["x"]`: true, `["\u0058"]`: true, `[1]`: false, `["y"]`: false, "": false} {
		assert.Equal(t, want, eval(map[string]string{ref: text, flag: "true"}), text)
	}
	assert.False(t, eval(map[string]string{ref: otherText, flag: "false"}))

	p.out.domains[ref] = []string{otherText, "y"}
	p.listed(ref, "x")
	assert.Equal(t, []string{otherText, "y"}, p.out.domains[ref], "比べる文字列を消さない")
}

func Test_condParser_flag(t *testing.T) {
	t.Parallel()
	p := newParser("")
	eval := p.flag("inputs.a")
	assert.Equal(t, boolTexts, p.out.domains["inputs.a"])
	assert.True(t, eval(map[string]string{"inputs.a": "true"}))
	assert.False(t, eval(map[string]string{"inputs.a": "false"}))
}

func Test_condLiteral(t *testing.T) {
	t.Parallel()
	got, ok := condLiteral("'it''s'")
	assert.True(t, ok)
	assert.Equal(t, "it's", got)
	got, ok = condLiteral("''")
	assert.True(t, ok)
	assert.Empty(t, got)
	for _, tok := range []string{"", "'", "a", "inputs.x", "'a\nb'"} {
		_, ok := condLiteral(tok)
		assert.False(t, ok, tok)
	}
}

func Test_constCond(t *testing.T) {
	t.Parallel()
	assert.True(t, constCond(true)(nil))
	assert.False(t, constCond(false)(nil))
}

// FuzzParseCond は、任意の入力の読み取りと真偽の探索が panic せず、読めない項の字面が入力に含まれることを見る。
func FuzzParseCond(f *testing.F) {
	for _, s := range []string{
		"", "always() && !cancelled()", "always() && 'a' == 'b'", "(steps.a.outcome == 'success') && always()",
		"contains(fromJSON(needs.a.outputs.b), 'x')", "always())", "((", "'", "!a == 'b'",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		c := parseCond(src, true)
		c.canHold(nil)
		for _, u := range c.unread {
			if !strings.Contains(src, u) {
				t.Fatalf("読めない項 %q が式 %q の中にありません", u, src)
			}
		}
	})
}

func Test_scanWorkflow_stepIf(t *testing.T) {
	t.Parallel()

	src := func(cond string) string {
		return "jobs:\n  lint:\n    timeout-minutes: 1\n    steps:\n      - uses: ./.github/actions/upsert-pr-comment\n        if: " +
			cond + "\n        with:\n          title: \"CUT OFF\"\n"
	}

	t.Run("YAML の値として読む", func(t *testing.T) {
		t.Parallel()
		for name, cond := range map[string]string{
			"行末のコメント":   "always() # note",
			"二重引用符":     `"always()"`,
			"一重引用符":     "'!cancelled() || always()'",
			"次の行への折り畳み": ">-\n          always() &&\n          github.event_name == 'pull_request'",
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				assert.Empty(t, scanWorkflow("a.yaml", src(cond)).findings)
			})
		}
	})

	t.Run("打ち切りの場面で必ず偽になる条件と、読めない項を落とす", func(t *testing.T) {
		t.Parallel()
		for name, cond := range map[string]string{
			"行末のコメントの付いた矛盾":    "always() && !cancelled() # note",
			"Pull Request でない": "always() && github.event_name != 'pull_request'",
			"job が成功":          "always() && job.status == 'success'",
			"リテラルどうしの比較":       "always() && 'a' == 'b'",
			"数だけの項":            "always() && 0",
			"同じ参照の矛盾":          "always() && inputs.ready && !inputs.ready",
			"短絡する側の読めない項":      "always() || runner.debug",
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				assert.Len(t, scanWorkflow("a.yaml", src(cond)).findings, 1)
			})
		}
	})
}
