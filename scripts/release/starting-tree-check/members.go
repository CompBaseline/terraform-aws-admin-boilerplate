package main

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/bringup"
)

// memberStage は、メンバーの env 1つの立ち上げの段を、3つの軸で表したものです。
type memberStage struct{ files, admin, marks string }

// 宣言の組の軸。
const (
	filesNone       = "無し"
	filesFoundation = "段2 の組"
	filesRoots      = "段3 の組"
)

// 管理アカウントの identity root の軸。
const (
	adminNone      = "無し"
	adminTemporary = "一時の module と provider"
	adminRemoved   = "一時の module を手放す removed"
)

// 立ち上げ中の印（bringing_up）と、承認者の名指し（bringing_up_reviewers）の軸。
const (
	marksNone  = "無し"
	marksBoth  = "印と名指し"
	marksNamed = "名指しだけ"
	marksOnly  = "印だけ"
)

// allowedStages は、在ってよい組み合わせです。ここに無い組み合わせは、段を途中まで戻したか、順を違えた木です。
var allowedStages = map[memberStage]string{
	{filesNone, adminNone, marksNone}:            "まだ置いていない",
	{filesFoundation, adminTemporary, marksBoth}: "段2 まで",
	{filesRoots, adminTemporary, marksBoth}:      "段3 まで",
	{filesRoots, adminTemporary, marksNamed}:     "段3 まで（印を外した後）",
	{filesRoots, adminTemporary, marksNone}:      "段3 まで（承認者も外した後）",
	// 承認者を外す順は、一時の module を手放す順と決まっていない。
	{filesRoots, adminRemoved, marksNamed}: "一時の module を手放す途中（承認者が残る）",
	{filesRoots, adminNone, marksNamed}:    "一時の module を手放した（承認者が残る）",
	{filesRoots, adminRemoved, marksNone}:  "一時の module を手放す途中",
	{filesRoots, adminNone, marksNone}:     "立ち上げを終えた",
}

var makeTarget = regexp.MustCompile(`(?m)^\.PHONY: (ci-\S+) ##`)

// memberFindings は、メンバーの env ごとの段を述べる行と、どの段の形でもない env の所見を返します。見るのは、段の組が揃っているかだけで、中身は
// 見ません。組織の木は、後の変更で完成の木から離れるので、照らすと正しい変更を拒みます。
func memberFindings(t tree) ([]string, []string) {
	have, bad := presentItems(t)
	if len(bad) != 0 {
		return nil, bad
	}

	var stages []string

	for _, env := range members {
		s := memberStage{admin: adminNone, marks: marksOf(have, env)}

		files, more := filesOf(have, env)
		bad = append(bad, more...)
		s.files = files

		admin, more := adminOf(have, env)
		bad = append(bad, more...)
		s.admin = admin

		if files == "" || admin == "" {
			continue
		}

		name, ok := allowedStages[s]
		if !ok {
			bad = append(bad, fmt.Sprintf("%s: 立ち上げのどの段の形でもありません（宣言: %s、管理アカウントの側: %s、印: %s）", env, s.files, s.admin, s.marks))

			continue
		}

		stages = append(stages, env+": "+name)
	}

	return stages, bad
}

// filesOf は、env の宣言の組を返します。組の一部だけが在れば、空と、無いものの所見です。
func filesOf(have map[string]bool, env string) (string, []string) {
	foundation, roots := foundationItems(env), rootItems(env)
	in := func(item string) bool { return have[item] }
	missing := func(items []string) []string {
		return slices.DeleteFunc(slices.Clone(items), in)
	}

	switch f, r := len(missing(foundation)), len(missing(roots)); {
	case f == len(foundation) && r == len(roots):
		return filesNone, nil
	case f == 0 && r == len(roots):
		return filesFoundation, nil
	case f == 0 && r == 0:
		return filesRoots, nil
	case r == len(roots):
		return "", missingItems(env, "段2", missing(foundation))
	default:
		return "", missingItems(env, "段3", missing(slices.Concat(foundation, roots)))
	}
}

func missingItems(env, stage string, items []string) []string {
	out := make([]string, 0, len(items))
	for _, i := range items {
		out = append(out, fmt.Sprintf("%s: %s の組のうち、%s がありません", env, stage, i))
	}

	return out
}

func adminOf(have map[string]bool, env string) (string, []string) {
	name := strings.ReplaceAll(env, "-", "_")
	temporary := []string{"module.state_backend_" + name, "module.deployment_identity_" + name, "provider " + env}
	removed := []string{"removed module.state_backend_" + name, "removed module.deployment_identity_" + name}
	in := func(item string) bool { return have[item] }

	left := slices.DeleteFunc(slices.Clone(temporary), in)
	gone := slices.DeleteFunc(slices.Clone(removed), in)

	switch {
	case len(left) == len(temporary) && len(gone) == len(removed):
		return adminNone, nil
	case len(left) == 0 && len(gone) == len(removed):
		return adminTemporary, nil
	// 手放す plan は、対象のアカウントの provider を要る。
	case len(gone) == 0 && slices.Equal(left, temporary[:2]):
		return adminRemoved, nil
	default:
		return "", []string{fmt.Sprintf("%s: %s の一時の module・provider・removed が揃っていません（在るもの: %s）", env, identityDir,
			strings.Join(slices.DeleteFunc(slices.Concat(temporary, removed), func(i string) bool { return !have[i] }), ", "))}
	}
}

func marksOf(have map[string]bool, env string) string {
	switch mark, named := have["bringing_up "+env], have["bringing_up_reviewers "+env]; {
	case mark && named:
		return marksBoth
	case named:
		return marksNamed
	case mark:
		return marksOnly
	default:
		return marksNone
	}
}

// presentItems は、木に在るものの名前の集合です。名前は foundationItems と rootItems のもの。
func presentItems(t tree) (map[string]bool, []string) {
	have := map[string]bool{}

	for f := range t {
		have[f] = true

		if strings.HasPrefix(f, "env/") && strings.HasSuffix(f, ".tf") {
			have["root "+path.Dir(f)] = true
		}
	}

	presentLines(t, have)

	return have, slices.Concat(presentRows(t, have), presentJobs(t, have), presentAdmin(t, have))
}

// presentRows は、JSON の宣言の行を集めます。
func presentRows(t tree, have map[string]bool) []string {
	var branches struct {
		Deploy []struct {
			Branch      string `json:"branch"`
			Env         string `json:"env"`
			ReleaseBase bool   `json:"release_base"`
			BringingUp  bool   `json:"bringing_up"`
		} `json:"deploy"`
	}

	var environments []struct {
		Name string `json:"name"`
	}

	var checks struct {
		Checks []checkRow `json:"checks"`
	}

	var policy struct {
		PolicyPlan struct {
			Roots map[string]struct {
				Dir string `json:"dir"`
			} `json:"env_mock_roots"`
		} `json:"policy_plan"`
	}

	bad := slices.Concat(decode(t, branchesFile, &branches), decode(t, environmentsFile, &environments), decode(t, checksFile, &checks), decode(t, policyDeclFile, &policy))
	if len(bad) != 0 {
		return bad
	}

	named, err := bringup.NamedEnv([]byte(t[environmentsFile]))
	if err != nil {
		return []string{fmt.Sprintf("%s: 読めません: %v", environmentsFile, err)}
	}

	have["bringing_up_reviewers "+named] = true

	if named != "" {
		bad = append(bad, approverFindings(t[environmentsFile], named)...)
	}

	for _, d := range branches.Deploy {
		have["デプロイブランチ "+d.Branch+"（"+d.Env+"）"] = true
		have["bringing_up "+d.Env] = d.BringingUp
		have["昇格の起点 "+d.Env] = d.ReleaseBase
	}

	for _, e := range environments {
		have["environment "+e.Name] = true
	}

	for _, c := range checks.Checks {
		for _, context := range c.Contexts {
			have["plan の検査 "+c.PlanEnv+" の "+context] = true
		}
	}

	for _, r := range policy.PolicyPlan.Roots {
		have["mock の plan "+r.Dir] = true
	}

	return bad
}

// approverFindings は、名指しの在る environment の組が、env の立ち上げの間の承認者の組（wantApprovers）と違えば返します。
func approverFindings(src, env string) []string {
	var rows []map[string]any
	if err := json.Unmarshal([]byte(src), &rows); err != nil {
		return []string{fmt.Sprintf("%s: 読めません: %v", environmentsFile, err)}
	}

	var want, got []string

	for _, name := range wantApprovers {
		want = append(want, env+strings.TrimPrefix(name, "admin"))
	}

	for _, r := range rows {
		if _, on := r["bringing_up_reviewers"]; on {
			got = append(got, fmt.Sprint(r["name"]))
		}
	}

	return sameSet(env+" の承認者の付く environment", want, got)
}

// presentJobs は、workflow の job と、job の needs を集めます。
func presentJobs(t tree, have map[string]bool) []string {
	files := []string{driftFile, planGateFile}
	for _, env := range members {
		if f := workflowDir + "deploy-gate-" + env + ".yaml"; have[f] {
			files = append(files, f)
		}
	}

	for _, f := range files {
		var w struct {
			Jobs map[string]struct {
				Needs any `yaml:"needs"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal([]byte(t[f]), &w); err != nil {
			return []string{fmt.Sprintf("%s: 読めません: %v", f, err)}
		}

		for name, job := range w.Jobs {
			have[f+" の job "+name] = true

			needs, _ := job.Needs.([]any)
			for _, n := range needs {
				have[fmt.Sprintf("%s の job %s の needs %v", f, name, n)] = true
			}
		}
	}

	return nil
}

// presentLines は、行で書く宣言（Makefile・通知の宛先・egress）を集めます。
func presentLines(t tree, have map[string]bool) {
	for _, m := range makeTarget.FindAllStringSubmatch(t[makeFile], -1) {
		have["make "+m[1]] = true
	}

	for _, m := range policyRow.FindAllStringSubmatch(t[makeFile], -1) {
		have["Policy の一覧 "+m[1]] = true
	}

	for line := range strings.Lines(t[channelsFile]) {
		if ref, ok := strings.CutPrefix(line, `"job:`); ok {
			ref, _, _ = strings.Cut(ref, `"`)
			have["通知の宛先 "+ref] = true
		}
	}

	for line := range strings.Lines(t[egressFile]) {
		if m := tableRow.FindStringSubmatch(strings.TrimSpace(line)); m != nil && m[1] == "root" {
			have["egress の root "+m[3]] = true
		}
	}
}

// presentAdmin は、管理アカウントの identity root の、module の呼び出し・provider の alias・手放す removed を集めます。
func presentAdmin(t tree, have map[string]bool) []string {
	for f, src := range t {
		if path.Dir(f) != identityDir || !strings.HasSuffix(f, ".tf") {
			continue
		}

		bs, err := blocks(src)
		if err != nil {
			return []string{fmt.Sprintf("%s: 読めません: %v", f, err)}
		}

		for _, b := range bs {
			switch {
			case strings.HasPrefix(b.name, "module."):
				have[b.name] = true
			case b.name == "provider.aws" && b.body.Attributes["alias"] != nil:
				have["provider "+strings.Trim(attrText(src, b, "alias"), `"`)] = true
			case b.name == "removed" && b.body.Attributes["from"] != nil:
				have["removed "+attrText(src, b, "from")] = true
			}
		}
	}

	return nil
}

func attrText(src string, b namedBlock, name string) string {
	r := b.body.Attributes[name].Expr.Range()

	return src[r.Start.Byte:r.End.Byte]
}
