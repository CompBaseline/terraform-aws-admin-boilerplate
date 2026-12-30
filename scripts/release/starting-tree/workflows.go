package main

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/xerrors"
	"scripts/lib/yamlnode"
)

const (
	workflowDir  = ".github/workflows/"
	driftFile    = workflowDir + "terraform-drift.yaml"
	planGateFile = workflowDir + "plan-gate.yaml"
	makeFile     = ".makefiles/terraform/operation/ci.mk"
)

// workflowKinds は、env ごとに置く workflow の種類です。env の名前で終わるファイルがほかに在れば止めます。
var workflowKinds = []string{
	"deploy-gate", "ops-migrate", "terraform-apply", "terraform-lock-hold", "terraform-plan", "terraform-reimport", "terraform-unlock",
}

// makeKinds は、env ごとの入口の make target の種類です。値は、root ごとに置くかどうか。
var makeKinds = map[string]bool{
	"plan": true, "apply": true, "unlock": true, "hold": true, "drift": true,
	"opsplan": false, "opsapply": false, "opsverify": false,
}

var (
	jobLine    = regexp.MustCompile(`^  [A-Za-z_][A-Za-z0-9_-]*:\s*$`)
	needsLine  = regexp.MustCompile(`^(    needs: \[)([^\]]*)(\]\s*)$`)
	targetLine = regexp.MustCompile(`^\.PHONY: (\S+) ## `)
	recipeCall = regexp.MustCompile(`^\t@\$\(call CI_[A-Z_]+,([a-z-]+)[,)]`)
	policyList = regexp.MustCompile(`^POLICY_NAMESPACES_([A-Z_]+)_(IDENTITY|WORKLOAD) := `)
)

func dropWorkflows(t *tree, members []string) error {
	want := make([]string, 0, len(members)*len(workflowKinds))

	for _, env := range members {
		want = append(want, workflowFiles(env)...)
	}

	if err := knownWorkflows(t.files(func(string) bool { return true }), members); err != nil {
		return err
	}

	for _, f := range want {
		if err := t.remove(f); err != nil {
			return err
		}
	}

	if err := t.edit(driftFile, func(s string) (string, error) { return dropJobs(s, driftJobs(members)) }); err != nil {
		return err
	}

	return t.edit(planGateFile, func(s string) (string, error) { return dropJobs(s, planGateJobs(members)) })
}

// workflowFiles は、env ごとに置く workflow のファイルです。
func workflowFiles(env string) []string {
	out := make([]string, 0, len(workflowKinds))
	for _, k := range workflowKinds {
		out = append(out, workflowDir+k+"-"+env+".yaml")
	}

	return out
}

// knownWorkflows は、files のうち名前が env で終わる workflow が、どれも workflowKinds のものであることを確かめます。
func knownWorkflows(files, envs []string) error {
	for _, f := range files {
		for _, env := range envs {
			if strings.HasPrefix(f, workflowDir) && strings.HasSuffix(f, "-"+env+".yaml") && !slices.Contains(workflowFiles(env), f) {
				return xerrors.Wrapf(errShape, "%s は、このツールの知らない種類の workflow です", f)
			}
		}
	}

	return nil
}

func driftJobs(members []string) []string {
	out := make([]string, 0, 4*len(members)) //nolint:mnd // 下で足す4つ
	for _, env := range members {
		out = append(out, "drift-target-"+env, "drift-infra-code-gate-"+env, "drift-"+env+"-identity", "drift-"+env+"-workload")
	}

	return out
}

func planGateJobs(members []string) []string {
	out := make([]string, 0, len(members))
	for _, env := range members {
		out = append(out, "call-terraform-plan-"+env)
	}

	return out
}

// jobNames は、workflow の job の名前を、書かれた順に返します。
func jobNames(src string) ([]string, error) {
	doc, _, err := yamlnode.Document(src)
	if err != nil {
		return nil, xerrors.Join(errShape, err)
	}

	_, jobs := yamlnode.Lookup(doc, "jobs")
	if jobs == nil || jobs.Kind != yaml.MappingNode {
		return nil, xerrors.Wrap(errShape, "jobs を読めません")
	}

	var out []string
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		out = append(out, jobs.Content[i].Value)
	}

	return out, nil
}

// dropJobs は、names の job を、直前のコメントごと外し、残る job の needs からも外します。
func dropJobs(src string, names []string) (string, error) {
	before, err := jobNames(src)
	if err != nil {
		return "", err
	}

	for _, n := range names {
		if !slices.Contains(before, n) {
			return "", xerrors.Wrapf(errShape, "job %s がありません", n)
		}
	}

	var (
		out, pending   []string
		inJobs, inDrop bool
	)

	for line := range strings.SplitSeq(src, "\n") {
		switch {
		case !inJobs:
			inJobs = line == "jobs:"
		case strings.HasPrefix(line, "  #"):
			// job の頭のコメントは、次の job がどちらになるかで行き先が決まる。
			pending = append(pending, line)

			continue
		case jobLine.MatchString(line):
			inDrop = slices.Contains(names, strings.TrimSuffix(strings.TrimSpace(line), ":"))
			if inDrop {
				pending = nil
			}
		}

		if !inDrop {
			out = append(append(out, pending...), dropNeeds(line, names))
		}

		pending = nil
	}

	joined := strings.TrimRight(strings.Join(append(out, pending...), "\n"), "\n") + "\n"

	after, err := jobNames(joined)
	if err != nil {
		return "", err
	}

	if want := slices.DeleteFunc(slices.Clone(before), func(n string) bool { return slices.Contains(names, n) }); !slices.Equal(after, want) {
		return "", xerrors.Wrapf(errShape, "残った job が %v で、残すべき %v と違います", after, want)
	}

	return joined, checkNeeds(joined, names)
}

func dropNeeds(line string, names []string) string {
	m := needsLine.FindStringSubmatch(line)
	if m == nil {
		return line
	}

	kept := slices.DeleteFunc(strings.Split(m[2], ", "), func(n string) bool { return slices.Contains(names, n) })

	return m[1] + strings.Join(kept, ", ") + m[3]
}

// checkNeeds は、消した job を needs が指していないことを、YAML として読んで確かめます。行の形が変わると、
// 上の行の書き換えは黙って外し損ねます。
func checkNeeds(src string, names []string) error {
	doc, _, err := yamlnode.Document(src)
	if err != nil {
		return xerrors.Join(errShape, err)
	}

	_, jobs := yamlnode.Lookup(doc, "jobs")
	for i := 0; i+1 < len(jobs.Content); i += 2 {
		_, needs := yamlnode.Lookup(jobs.Content[i+1], "needs")
		if needs == nil {
			continue
		}

		list, ok := yamlnode.Needs(needs)
		if !ok || len(list) == 0 {
			return xerrors.Wrapf(errShape, "job %s の needs を読めません", jobs.Content[i].Value)
		}

		for _, n := range list {
			if slices.Contains(names, n) {
				return xerrors.Wrapf(errShape, "job %s の needs に、消した %s が残っています", jobs.Content[i].Value, n)
			}
		}
	}

	return nil
}

// dropMakeTargets は、メンバーの env の入口の target の区間（.PHONY の行から次の空行まで）と、Policy の名前空間の一覧の行を外します。
func dropMakeTargets(t *tree, members []string) error {
	return t.edit(makeFile, func(src string) (string, error) { return dropMakeSections(src, members) })
}

func dropMakeSections(src string, members []string) (string, error) {
	targets, lists := makeNames(members)
	c := makeCut{targets: targets, lists: lists, allTargets: maps.Clone(targets), allLists: maps.Clone(lists)}

	var out []string

	for line := range strings.SplitSeq(src, "\n") {
		gone, err := c.drops(line)
		if err != nil {
			return "", err
		}

		if !gone {
			out = append(out, line)
		}
	}

	if len(targets) != 0 || len(lists) != 0 {
		return "", xerrors.Wrapf(errShape, "見つからない target が %d 個、Policy の一覧が %d 個あります: %s", len(targets), len(lists), missing(targets, lists))
	}

	return strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n", nil
}

// makeCut は、Makefile を上から読むときの状態です。targets と lists はまだ見つけていないもの、all の付く方は探すものの全部、
// drop と env は、いま外している区間の target とその env です。
type makeCut struct {
	targets, allTargets map[string]string
	lists, allLists     map[string]bool
	drop, env           string
}

// drops は、line を外すかを返します。
func (c *makeCut) drops(line string) (bool, error) {
	if m := targetLine.FindStringSubmatch(line); m != nil {
		if env, ok := c.targets[m[1]]; ok {
			delete(c.targets, m[1])

			c.drop, c.env = m[1], env

			return true, nil
		}

		if _, twice := c.allTargets[m[1]]; twice {
			return false, xerrors.Wrapf(errShape, "target %s が2つ以上在ります", m[1])
		}
	}

	if c.drop != "" {
		return true, c.inside(line)
	}

	m := policyList.FindStringSubmatch(line)
	if m == nil || !c.allLists[m[1]+"_"+m[2]] {
		return false, nil
	}

	if !c.lists[m[1]+"_"+m[2]] {
		return false, xerrors.Wrapf(errShape, "Policy の一覧 %s_%s が2つ以上在ります", m[1], m[2])
	}

	delete(c.lists, m[1]+"_"+m[2])

	return true, nil
}

// inside は、外している区間の行が、その target のものかを確かめます。空行で区間が終わります。
func (c *makeCut) inside(line string) error {
	if m := recipeCall.FindStringSubmatch(line); m != nil && m[1] != c.env {
		return xerrors.Wrapf(errShape, "target %s が env %s を呼んでいます", c.drop, m[1])
	}

	if line == "" {
		c.drop = ""

		return nil
	}

	if !strings.HasPrefix(line, c.drop+":") && !strings.HasPrefix(line, "\t") && !strings.HasPrefix(line, "#") {
		return xerrors.Wrapf(errShape, "target %s の区間に、ほかの行が在ります: %s", c.drop, line)
	}

	return nil
}

func missing(targets map[string]string, lists map[string]bool) string {
	names := slices.AppendSeq(slices.Collect(maps.Keys(targets)), maps.Keys(lists))
	slices.Sort(names)

	return strings.Join(names, ", ")
}

func makeNames(members []string) (map[string]string, map[string]bool) {
	targets, lists := map[string]string{}, map[string]bool{}

	for _, env := range members {
		for kind, perRoot := range makeKinds {
			if !perRoot {
				targets[fmt.Sprintf("ci-%s-%s", kind, env)] = env

				continue
			}

			for _, r := range []string{"identity", "workload"} {
				targets[fmt.Sprintf("ci-%s-%s-%s", kind, env, r)] = env
			}
		}

		// メンバーの identity root は、取り込み直す型を持たない。
		targets["ci-reimport-"+env+"-workload"] = env

		upper := strings.ToUpper(strings.ReplaceAll(env, "-", "_"))
		lists[upper+"_IDENTITY"], lists[upper+"_WORKLOAD"] = true, true
	}

	return targets, lists
}
