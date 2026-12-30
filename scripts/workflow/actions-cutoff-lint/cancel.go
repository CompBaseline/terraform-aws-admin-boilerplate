package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/yamlnode"
)

// maxCondCases は、式の真偽を確かめるために試す値の組み合わせの上限。
const maxCondCases = 1 << 16

// maxCondBytes は、読む式の長さの上限。入れ子の深さと、読み直しの量も、これで抑える。
const maxCondBytes = 4096

// otherText は、式に出るどの文字列とも等しくない出力の値の代わり。改行を含む文字列は [condLiteral] が読まないので、重ならない。
const otherText = "\n"

const (
	resultSuccess   = "success"
	resultCancelled = "cancelled"
	refJobStatus    = "job.status"
	refEventName    = "github.event_name"
)

const condForms = "always()・cancelled()・failure()・success()・true・false・inputs.<名前>・contains(fromJSON(needs.<job>.outputs.<名前>), '<文字列>') と、" +
	"github.event_name・job.status（step だけ）・needs.<job>.result・needs.<job>.outputs.<名前>・steps.<id>.outcome・steps.<id>.conclusion・steps.<id>.outputs.<名前>（steps は step だけ）を文字列と == か != で比べる形"

var (
	condToken    = regexp.MustCompile(`^(?:&&|\|\||==|!=|[!(),]|'(?:[^']|'')*'|[A-Za-z_][A-Za-z0-9_-]*(?:\.[A-Za-z_][A-Za-z0-9_-]*)*)`)
	refResult    = regexp.MustCompile(`^needs\.[^.]+\.result$`)
	refStep      = regexp.MustCompile(`^steps\.[^.]+\.(?:outcome|conclusion)$`)
	refOutput    = regexp.MustCompile(`^(needs|steps)\.[^.]+\.outputs\.[^.]+$`)
	refInput     = regexp.MustCompile(`^inputs\.[^.]+$`)
	stepStatuses = []string{resultSuccess, "failure", resultCancelled, "skipped"}
	boolTexts    = []string{"true", "false"}
)

type condEval func(env map[string]string) bool

type cutoffCond struct {
	eval    condEval
	domains map[string][]string
	// reach は、式に always() か cancelled() が在るか。
	reach  bool
	unread []string
}

// cutoffProblem は、if: の式 expr が、打ち切りの後に真になりうると言えない理由を返す。言えるなら空。
//
// needs は、job の if: では待つ job の一覧、step の if: では nil。job の if: は、待つ job を1つずつ打ち切られたものとして見る。
func cutoffProblem(expr string, needs []string) string {
	src := yamlnode.UnwrapExpr(expr)
	if len(src) > maxCondBytes {
		return fmt.Sprintf("式が %d バイトを超え、この検査では確かめられません。式を短くしてください", maxCondBytes)
	}
	c := parseCond(src, needs == nil)
	if len(c.unread) > 0 {
		return fmt.Sprintf("この検査が読めない項 `%s` があります。使える形は %s です。形を足すなら scripts/workflow/actions-cutoff-lint/cancel.go に書きます",
			strings.Join(c.unread, "`・`"), condForms)
	}
	if !c.reach {
		return "always() / cancelled() が要ります。failure() は cancelled では false です"
	}
	return c.sceneProblem(needs)
}

// togetherProblem は、それぞれ [cutoffProblem] を通った job の if: と、その中の step の if: が、待つ job needs のどれか1つが打ち切られた
// ときに、同時に真になりうると言えない理由を返す。言えるなら空。
func togetherProblem(jobIf, stepIf string, needs []string) string {
	both, step := parseCond(yamlnode.UnwrapExpr(jobIf), false), parseCond(yamlnode.UnwrapExpr(stepIf), true)
	for ref, values := range step.domains {
		for _, v := range values {
			if !slices.Contains(both.domains[ref], v) {
				both.domains[ref] = append(slices.Clone(both.domains[ref]), v)
			}
		}
	}
	job := both.eval
	both.eval = func(env map[string]string) bool { return job(env) && step.eval(env) }
	return both.sceneProblem(needs)
}

// sceneProblem は、式が打ち切りの場面で真になりうると言えない理由を返す。needs が在れば、その1つずつを打ち切られたものとして見る。
func (c cutoffCond) sceneProblem(needs []string) string {
	type scene struct {
		fixed map[string]string
		never string
	}
	scenes := []scene{{never: "job が打ち切られると、必ず偽になります"}}
	if len(needs) > 0 {
		scenes = make([]scene, 0, len(needs))
		for _, id := range needs {
			scenes = append(scenes, scene{
				fixed: map[string]string{"needs." + strings.ToLower(id) + ".result": resultCancelled},
				never: fmt.Sprintf("待つ job `%s` が打ち切られると、必ず偽になります", id),
			})
		}
	}
	for _, s := range scenes {
		ok, tooMany := c.canHold(s.fixed)
		switch {
		case tooMany:
			return fmt.Sprintf("値の組み合わせが %d 通りを超え、この検査では確かめられません。式を短くしてください", maxCondCases)
		case !ok:
			return s.never
		}
	}
	return ""
}

// canHold は、fixed の値を固定し、残りの参照に取りうる値を割り当てて、式が真になる割り当てが在るかを返す。
func (c cutoffCond) canHold(fixed map[string]string) (ok, tooMany bool) {
	env := map[string]string{}
	maps.Copy(env, fixed)
	var free []string
	cases := 1
	for _, ref := range slices.Sorted(maps.Keys(c.domains)) {
		if _, set := env[ref]; set {
			continue
		}
		free = append(free, ref)
		if cases *= len(c.domains[ref]); cases > maxCondCases {
			return false, true
		}
	}
	for n := range cases {
		for _, ref := range free {
			d := c.domains[ref]
			env[ref] = d[n%len(d)]
			n /= len(d)
		}
		if c.eval(env) {
			return true, false
		}
	}
	return false, false
}

type condTok struct {
	text     string
	from, to int
}

type condParser struct {
	src  string
	toks []condTok
	pos  int
	step bool
	out  *cutoffCond
}

// parseCond は、式 src を読む。step は、step の if: かどうか。
func parseCond(src string, step bool) cutoffCond {
	out := cutoffCond{domains: map[string][]string{}}
	src = strings.TrimSpace(src)
	if src == "" {
		out.eval = func(map[string]string) bool { return false }
		return out
	}
	p := &condParser{src: src, step: step, out: &out}
	p.tokenize()
	out.eval = p.or()
	if p.pos < len(p.toks) {
		out.unread = append(out.unread, src)
	}
	return out
}

// tokenize は、式を字句に分ける。知らない文字は1文字の字句にして、項の読み取りで落とす。
func (p *condParser) tokenize() {
	for i := 0; i < len(p.src); {
		if strings.ContainsRune(" \t\r\n", rune(p.src[i])) {
			i++
			continue
		}
		size := len(condToken.FindString(p.src[i:]))
		if size == 0 {
			size = 1
		}
		p.toks = append(p.toks, condTok{p.src[i : i+size], i, i + size})
		i += size
	}
}

func (p *condParser) peek() string {
	if p.pos < len(p.toks) {
		return p.toks[p.pos].text
	}
	return ""
}

// take は、次の字句の並びが want（空の要素は、どの字句でもよい）に合えば読み進め、その字句を小文字で返す。
func (p *condParser) take(want ...string) ([]string, bool) {
	if p.pos+len(want) > len(p.toks) {
		return nil, false
	}
	got := make([]string, 0, len(want))
	for i, w := range want {
		t := strings.ToLower(p.toks[p.pos+i].text)
		if w != "" && t != w {
			return nil, false
		}
		got = append(got, t)
	}
	p.pos += len(want)
	return got, true
}

func (p *condParser) or() condEval {
	left := p.and()
	for {
		if _, ok := p.take("||"); !ok {
			return left
		}
		l, r := left, p.and()
		left = func(env map[string]string) bool { return l(env) || r(env) }
	}
}

func (p *condParser) and() condEval {
	left := p.operand()
	for {
		if _, ok := p.take("&&"); !ok {
			return left
		}
		l, r := left, p.operand()
		left = func(env map[string]string) bool { return l(env) && r(env) }
	}
}

// operand は、論理演算子の間の1つの項を読む。読めなければ、次の論理演算子か閉じ括弧までを読めない項として控える。
func (p *condParser) operand() condEval {
	start := p.pos
	known := len(p.out.unread)
	eval, ok := p.unary()
	if ok && slices.Contains([]string{"", "&&", "||", ")"}, p.peek()) {
		return eval
	}
	p.pos = start
	p.skip()
	if len(p.out.unread) == known {
		text := p.src
		if start < p.pos {
			text = p.src[p.toks[start].from:p.toks[p.pos-1].to]
		}
		if !slices.Contains(p.out.unread, text) {
			p.out.unread = append(p.out.unread, text)
		}
	}
	return func(map[string]string) bool { return false }
}

// skip は、いまの深さの論理演算子か閉じ括弧の手前まで読み飛ばす。
func (p *condParser) skip() {
	for depth := 0; p.pos < len(p.toks); p.pos++ {
		switch t := p.peek(); {
		case t == "(":
			depth++
		case t == ")" && depth > 0:
			depth--
		case depth == 0 && (t == ")" || t == "&&" || t == "||"):
			return
		}
	}
}

func (p *condParser) unary() (condEval, bool) {
	if _, ok := p.take("!"); ok {
		// `!` は比較より強く結び付くので、比較を伴う項は読まない。
		eval, ok := p.unary()
		if !ok || p.toks[p.pos-1].text[0] == '\'' {
			return nil, false
		}
		return func(env map[string]string) bool { return !eval(env) }, true
	}
	if _, ok := p.take("("); ok {
		eval := p.or()
		_, closed := p.take(")")
		return eval, closed
	}
	return p.term()
}

func (p *condParser) term() (condEval, bool) {
	if got, ok := p.take("", "(", ")"); ok {
		switch got[0] {
		case "always", resultCancelled:
			p.out.reach = true
			return constCond(true), true
		case "failure", resultSuccess:
			return constCond(false), true
		}
		return nil, false
	}
	if got, ok := p.take("contains", "(", "fromjson", "(", "", ")", ",", "", ")"); ok {
		want, literal := condLiteral(got[7])
		if m := refOutput.FindStringSubmatch(got[4]); m == nil || m[1] != "needs" || !literal {
			return nil, false
		}
		return p.listed(got[4], want), true
	}
	got, ok := p.take("")
	if !ok {
		return nil, false
	}
	ref := got[0]
	switch {
	case ref == "true", ref == "false":
		return constCond(ref == "true"), true
	case refInput.MatchString(ref):
		return p.flag(ref), true
	}
	return p.compare(ref)
}

func (p *condParser) compare(ref string) (condEval, bool) {
	got, ok := p.take("", "")
	if !ok || got[0] != "==" && got[0] != "!=" {
		return nil, false
	}
	want, ok := condLiteral(got[1])
	if !ok {
		return nil, false
	}
	domain := p.domain(ref, want)
	if domain == nil {
		return nil, false
	}
	p.out.domains[ref] = domain
	equal := got[0] == "=="
	return func(env map[string]string) bool { return (env[ref] == want) == equal }, true
}

// domain は、want と比べる参照 ref が、打ち切りの場面で取りうる値を返す。読まない参照なら nil。
func (p *condParser) domain(ref, want string) []string {
	switch m := refOutput.FindStringSubmatch(ref); {
	case ref == refEventName:
		return []string{"pull_request"} // コメントは Pull Request にだけ書く
	case ref == refJobStatus && p.step:
		return []string{resultCancelled}
	case refResult.MatchString(ref), refStep.MatchString(ref) && p.step:
		return stepStatuses
	case m != nil && (m[1] == "needs" || p.step):
		seen := p.out.domains[ref]
		if seen == nil {
			seen = []string{otherText}
		}
		if !slices.Contains(seen, want) {
			seen = append(seen, want)
		}
		return seen
	}
	return nil
}

// listed は、出力 ref の JSON の配列に want が在るかを読む。ref が、式の比べる文字列のどれかなら、その文字列の中身で決まる。
func (p *condParser) listed(ref, want string) condEval {
	if p.out.domains[ref] == nil {
		p.out.domains[ref] = []string{otherText}
	}
	other := p.flag("contains " + ref + " " + want)
	known := map[string]bool{}
	return func(env map[string]string) bool {
		text := env[ref]
		if text == otherText {
			return other(env)
		}
		has, seen := known[text]
		if !seen {
			var list []any
			has = json.Unmarshal([]byte(text), &list) == nil && slices.ContainsFunc(list, func(v any) bool {
				s, ok := v.(string)
				return ok && strings.EqualFold(s, want)
			})
			known[text] = has
		}
		return has
	}
}

func (p *condParser) flag(ref string) condEval {
	p.out.domains[ref] = boolTexts
	return func(env map[string]string) bool { return env[ref] == "true" }
}

// condLiteral は、字句 tok が、閉じた、改行を含まない文字列なら、その中身を返す。
func condLiteral(tok string) (string, bool) {
	if len(tok) < 2 || tok[0] != '\'' || strings.Contains(tok, otherText) {
		return "", false
	}
	return strings.ReplaceAll(tok[1:len(tok)-1], "''", "'"), true
}

func constCond(v bool) condEval { return func(map[string]string) bool { return v } }
