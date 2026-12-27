package checksdecl

import (
	"fmt"
	"slices"
)

const workflowsPrefix = ".github/workflows/"

// validSuccessor は、successor を持つ検査 c の形を検めます。部分を持つ検査と plan の検査は、引き継ぎを [HandoverGaps] で
// 照らせないので持てない。
func validSuccessor(c Check, at func(string, ...any) error) error {
	switch {
	case c.Successor == "":
		return nil
	case c.Removable == "":
		return at("successor は removable と一緒に置きます")
	case !nameRe.MatchString(c.Successor):
		return at("successor は検査の名前（小文字・数字・ハイフンだけ）にします")
	case c.Successor == c.Name:
		return at("successor に自分の名前は置けません")
	case c.Parts != nil || c.PlanEnv != "":
		return at("successor を持つ検査は parts と plan_env を持てません")
	}
	return nil
}

// HandoverGaps は、宣言 tree の検査 c.Successor が走る条件のうち、外れる検査 c より狭いものを返します。空なら、c が走る変更の
// どれでも引き継ぐ検査が走り、合否に数えられる。
//
// paths は字面で比べ、c の workflow のファイルは引き継ぐ検査の workflow のファイルに読み替える。引き継ぐ検査が部分を持つなら、
// c と同じ名前の部分の paths を比べる —— 検査の paths が広くても、その部分の step は走らないことがある。
func HandoverGaps(c Check, tree Decl) []string {
	i := slices.IndexFunc(tree.Checks, func(n Check) bool { return n.Name == c.Successor })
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
	if next.Select != c.Select {
		gaps = append(gaps, fmt.Sprintf("select が %q でない", c.Select))
	}
	for _, role := range []string{BaseLine, BaseDeploy} {
		if c.RunsOn(role) && !next.RunsOn(role) {
			gaps = append(gaps, fmt.Sprintf("bases に %q が無い", role))
		}
	}
	return append(gaps, pathGaps(c, next)...)
}

// pathGaps は、[HandoverGaps] のうち paths の分を返します。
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
