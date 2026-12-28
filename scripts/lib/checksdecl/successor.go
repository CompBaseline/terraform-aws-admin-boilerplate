package checksdecl

import (
	"encoding/json"
	"fmt"
	"slices"

	"scripts/lib/xerrors"
)

const workflowsPrefix = ".github/workflows/"

// CheckName は、[Check] の Successor の値で、検査の名前。宣言に無ければ空。
type CheckName string

// UnmarshalJSON は、検査の名前の形だけを読みます。null と空文字も誤りにする —— 省いたのと同じに読むと、引き継ぎを照らさずに
// 検査を外せる。
func (n *CheckName) UnmarshalJSON(raw []byte) error {
	var s *string
	if err := json.Unmarshal(raw, &s); err != nil {
		return xerrors.Wrapf(err, "successor の値 %s", raw)
	}
	if s == nil || !nameRe.MatchString(*s) {
		return xerrors.Newf("successor の値 %s は、検査の名前（小文字・数字・ハイフンだけ）にします", raw)
	}
	*n = CheckName(*s)
	return nil
}

// validSuccessor は、部分を持つ検査と plan の検査に successor を認めない —— 部分ごとの条件と plan の宛先を [HandoverGaps] が
// 比べられない。
func validSuccessor(c Check, at func(string, ...any) error) error {
	switch {
	case c.Successor == "":
		return nil
	case c.Removable == "":
		return at("successor は removable と一緒に置きます")
	case string(c.Successor) == c.Name:
		return at("successor に自分の名前は置けません")
	case c.Parts != nil || c.PlanEnv != "":
		return at("successor を持つ検査は parts と plan_env を持てません")
	}
	return nil
}

// HandoverGaps は、宣言 tree の検査 c.Successor が、外れる検査 c の走る条件か合否への算入を引き継げない点を返します。tree に
// 無いことも含む。
//
// paths は字面で比べ、c の workflow のファイルは引き継ぐ検査の workflow のファイルに読み替える。引き継ぐ検査が部分を持つなら、
// c と同じ名前の部分の paths を比べる —— 検査の paths が広くても、その部分の step は走らないことがある。
func HandoverGaps(c Check, tree Decl) []string {
	i := slices.IndexFunc(tree.Checks, func(n Check) bool { return n.Name == string(c.Successor) })
	if i < 0 {
		return []string{"宣言に無い"}
	}
	next := tree.Checks[i]
	var gaps []string
	if c.IsRequired() && !next.IsRequired() {
		gaps = append(gaps, "required が true でない")
	}
	if next.Scope != c.Scope {
		gaps = append(gaps, fmt.Sprintf("scope が %q でない", c.Scope))
	}
	if next.PlanEnv != "" {
		gaps = append(gaps, "plan_env を持つ")
	}
	if !selectCovers(next.Select, c.Select) {
		gaps = append(gaps, fmt.Sprintf("select が %q", next.Select))
	}
	for _, role := range []string{BaseLine, BaseDeploy} {
		if c.RunsOn(role) && !next.RunsOn(role) {
			gaps = append(gaps, fmt.Sprintf("bases に %q が無い", role))
		}
	}
	return append(gaps, pathGaps(c, next)...)
}

// selectCovers は、select が next の検査が、select が old の検査の走る変更のすべてで選ばれるかを返します。取り除きの機構を変える
// 変更は、どれも取り除きに関わる。
func selectCovers(next, old string) bool {
	return next == "" || next == old || next == SelectRemoval && old == SelectRemovalTool
}

func pathGaps(c, next Check) []string {
	paths := next.Paths
	if next.Parts != nil {
		i := slices.IndexFunc(next.Parts, func(p Part) bool { return p.Name == c.Name })
		if i < 0 {
			return []string{"部分 " + c.Name + " が無い"}
		}
		paths = next.Parts[i].Paths
	}
	if len(paths) == 0 {
		return nil
	}
	if len(c.Paths) == 0 {
		return []string{"paths が空（常に走る）でない"}
	}
	var gaps []string
	for _, p := range c.Paths {
		if p == workflowsPrefix+c.Workflow {
			p = workflowsPrefix + next.Workflow
		}
		if !slices.Contains(paths, p) {
			gaps = append(gaps, "paths に "+p+" が無い")
		}
	}
	return gaps
}
