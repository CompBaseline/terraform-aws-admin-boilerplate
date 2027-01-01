package main

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"

	"scripts/lib/xerrors"
)

var (
	// errPeers は、完成の木から丸ごと置くファイルが、古い形かもしれないことです。
	errPeers = xerrors.New("❌ 完成の木の後に、先に在る env の同じ種類のファイルが変わっています")

	runsOnLine = regexp.MustCompile(`(?m)^    runs-on: .*\n`)

	// hardenSteps は、egress の宣言から作り直す step の名前です。
	hardenSteps = []string{"Harden the runner", "Prepare to retry hardening the runner", "Harden the runner (retry)"}
)

// peerFile は、丸ごと置くファイルの相手1つです。env は、そのファイルを持つ env。plain は、作り直しで最新になる部分を除きます。
type peerFile struct {
	path, env string
	plain     func(string) (string, error)
}

// checkPeers は、段で丸ごと置くファイルと同じ種類の、先に在る env のファイルが、比べる元から変わっていれば errPeers です。元は完成の木 complete で、
// seen が空でなければ、人が見終えた commit seen。
func checkPeers(t *tree, complete, seen string, envs []string) error {
	files, err := peerFiles(t, envs)
	if err != nil {
		return err
	}

	if err := checkSeen(t, seen); err != nil {
		return err
	}

	return comparePeers(t, files, complete, seen)
}

// comparePeers は、files のどれかが元から変わっていれば errPeers です。
func comparePeers(t *tree, files []peerFile, complete, seen string) error {
	var changed []string

	for _, f := range files {
		lines, err := peerChange(t, f, complete, seen)
		if err != nil {
			return err
		}

		changed = append(changed, lines...)
	}

	if len(changed) != 0 {
		return xerrors.Wrapf(errPeers, "足す env にも要る変更かを見て、移すか、要らないと決めた後に、最後に見た commit を SEEN で渡してください\n%s", strings.Join(changed, "\n"))
	}

	return nil
}

// in は、f が commit の木に在るかを返します。
func (f peerFile) in(t *tree, commit string) (bool, error) {
	out, err := t.namesAt(commit, f.path)

	return len(out) == 1, err
}

func peerFiles(t *tree, envs []string) ([]peerFile, error) {
	branches, err := deployBranches(t, envs)
	if err != nil {
		return nil, err
	}

	out := make([]peerFile, 0, 2*len(envs)) //nolint:mnd // env ごとに workflow と ruleset の2つ
	for i, env := range envs {
		out = append(out, peerFile{workflowDir + gateFile(env), env, plainGate}, peerFile{rulesetDir + branches[i] + ".json", env, plainRuleset})
	}

	return out, nil
}

// checkSeen は、seen が、開始の木を作った後の、HEAD の祖先の commit であることを確かめます。
func checkSeen(t *tree, seen string) error {
	if seen == "" {
		return nil
	}

	if !objectID.MatchString(seen) {
		return xerrors.Wrap(errUsage, "-seen は commit の40桁の hash で渡してください")
	}

	if _, err := t.git("merge-base", "--is-ancestor", seen, "HEAD"); err != nil {
		return xerrors.Wrapf(errUsage, "-seen の %s は、HEAD の祖先の commit ではありません", seen)
	}

	if _, err := t.git("cat-file", "-e", seen+":"+recordFile); err != nil {
		return xerrors.Wrapf(errUsage, "-seen の %s は、開始の木を作る前の commit です", seen)
	}

	return nil
}

// peerChange は、f が元から変わっていれば、f とその後の commit を並べて返します。元は、seen の時に env の
// root が在れば seen、無ければ完成の木。seen の時に段の途中だった env のファイルは、置き終えた形とは違う。
func peerChange(t *tree, f peerFile, complete, seen string) ([]string, error) {
	base := complete

	if seen != "" {
		placed, err := placedAt(t, seen, f.env)
		if err != nil {
			return nil, err
		}

		if placed {
			base = seen
		}
	}

	// どちらか一方にだけ在るファイルも、変わったものとして数える。
	inBase, err := f.in(t, base)
	if err != nil {
		return nil, err
	}

	var before, after string

	if inBase {
		if before, err = t.git("show", base+":"+f.path); err != nil {
			return nil, err
		}

		if before, err = f.plain(before); err != nil {
			return nil, xerrors.Wrapf(err, "%s の %s", base, f.path)
		}
	}

	if t.has(f.path) {
		if after, err = t.read(f.path); err != nil {
			return nil, err
		}

		if after, err = f.plain(after); err != nil {
			return nil, xerrors.Wrap(err, f.path)
		}
	}

	if inBase == t.has(f.path) && before == after {
		return nil, nil
	}

	log, err := t.git("log", "--format=%H %s", base+"..HEAD", "--", f.path)
	if err != nil {
		return nil, err
	}

	out := []string{fmt.Sprintf("  - %s（元: %s）", f.path, base)}
	for line := range strings.Lines(log) {
		out = append(out, "      "+strings.TrimSpace(line))
	}

	return out, nil
}

// plainGate は、workflow から、runs-on の行と、egress の宣言から作る step を除きます。
func plainGate(src string) (string, error) {
	var out strings.Builder

	drop := false

	for line := range strings.SplitAfterSeq(runsOnLine.ReplaceAllString(src, ""), "\n") {
		if name, ok := strings.CutPrefix(line, "      - "); ok {
			drop = slices.Contains(hardenSteps, strings.TrimSpace(strings.TrimPrefix(name, "name: ")))
		} else if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, "        ") {
			drop = false
		}

		if !drop {
			out.WriteString(line)
		}
	}

	if _, err := jobNames(src); err != nil {
		return "", err
	}

	return out.String(), nil
}

// plainRuleset は、ruleset から、対象のブランチと、必須の context の一覧を除きます。
func plainRuleset(src string) (string, error) {
	var decl map[string]any
	if err := json.Unmarshal([]byte(src), &decl); err != nil {
		return "", xerrors.Join(errShape, err)
	}

	conditions, _ := decl["conditions"].(map[string]any)

	ref, ok := conditions["ref_name"].(map[string]any)
	if !ok {
		return "", xerrors.Wrap(errShape, "ruleset の対象のブランチを読めません")
	}

	delete(ref, "include")

	rules, _ := decl["rules"].([]any)
	checks := 0

	for _, r := range rules {
		rule, _ := r.(map[string]any)
		if rule["type"] != "required_status_checks" {
			continue
		}

		params, _ := rule["parameters"].(map[string]any)
		delete(params, "required_status_checks")

		checks++
	}

	if checks != 1 {
		return "", xerrors.Wrapf(errShape, "ruleset の required_status_checks が %d 個です", checks)
	}

	out, err := json.Marshal(decl)

	return string(out), err
}

// usesPin は、外の action を固定する hash と、その版のコメントです。pin の宣言から作り直す。
var usesPin = regexp.MustCompile(`(?m)^(\s*(?:- )?uses: [^\s@]+)@.*$`)

// adminWorkflows は、管理アカウントの、env ごとに置く種類の workflow です。
var adminWorkflows = []string{
	"deploy-gate-admin", "ops-migrate-admin", "terraform-apply", "terraform-lock-hold", "terraform-plan", "terraform-reimport", "terraform-unlock",
}

// stagedFiles は、env の identity root のうち、段によって中身の変わるファイルです。
var stagedFiles = []string{rootMain, "imports.tf", rootImportsTest, rootPolicyInput}

// placedAt は、commit の木に env の root が2つとも在るかを、placedMembers と同じ数え方で返します。管理アカウントの root は、いつも在る。
func placedAt(t *tree, commit, env string) (bool, error) {
	if env == managementEnv {
		return true, nil
	}

	for _, dir := range rootDirs(env) {
		out, err := t.namesAt(commit, dir)
		if err != nil {
			return false, err
		}

		if !slices.ContainsFunc(out, func(f string) bool { return path.Dir(f) == dir && strings.HasSuffix(f, ".tf") }) {
			return false, nil
		}
	}

	return true, nil
}

// rootPeers は、env の root と workflow を写すときの相手です。先に在るメンバーの env の root と workflow と、管理アカウントの workflow。lock は、
// providers の宣言から写し直すので比べません。
func rootPeers(t *tree, complete, seen string, placed []string) ([]peerFile, error) {
	var out []peerFile

	for _, f := range adminWorkflows {
		out = append(out, peerFile{workflowDir + f + ".yaml", managementEnv, plainWorkflow})
	}

	held, added, err := heldGroups(t, seen, placed)
	if err != nil {
		return nil, err
	}

	for _, env := range placed {
		dir := "env/" + env + "/"

		files, err := completeEntries(t, complete, dir)
		if err != nil {
			return nil, err
		}

		files = append(files, t.files(func(f string) bool { return strings.HasPrefix(f, dir) })...)

		// seen の後に消したファイルは、完成の木にも、いまの木にも無いことがある。
		if seen != "" {
			then, err := t.namesAt(seen, dir)
			if err != nil {
				return nil, err
			}

			files = append(files, then...)
		}

		slices.Sort(files)

		for _, f := range slices.Compact(files) {
			switch {
			case strings.HasSuffix(f, "/.terraform.lock.hcl"), slices.ContainsFunc(slices.Concat(held, added), func(g auditGroup) bool { return slices.Contains(g.files, f) }):
			case slices.Contains(stagedFiles, strings.TrimPrefix(f, dir+"identity/")):
				out = append(out, peerFile{f, env, plainIdentity})
			case slices.Contains(auditFiles(), f):
				from, err := completeFile(t, complete, f)
				if err != nil {
					return nil, err
				}

				out = append(out, peerFile{f, env, func(s string) (string, error) { return plainAudit(f, s, from, held, added) }})
			default:
				out = append(out, peerFile{f, env, func(s string) (string, error) { return s, nil }})
			}
		}

		for _, f := range workflowFiles(env) {
			out = append(out, peerFile{f, env, plainWorkflow})
		}
	}

	return out, nil
}

// plainWorkflow は、workflow から、宣言から作り直す所（runs-on、egress の step、action の pin）を除きます。
func plainWorkflow(src string) (string, error) {
	out, err := plainGate(src)

	return usesPin.ReplaceAllString(out, "$1"), err
}

// plainIdentity は、メンバーの identity root のファイルから、段3 が完成の木から写さない項目を除きます。払い出しと、管理のリポジトリと、
// 立ち上げの段で変わる値です。
func plainIdentity(src string) (string, error) {
	r, err := readSource(src)
	if err != nil {
		return "", err
	}

	type cut struct{ start, end int }

	var cuts []cut

	for _, b := range r.body.Blocks {
		if slices.ContainsFunc(append(slices.Clone(provisionedRuns), notProvisionedRun, provisionedOverride), func(w block) bool { return w.matches(src, b) }) {
			start, end, err := blockLines(src, block{kind: b.Type, labels: b.Labels, target: r.attr(b.Body, "target")})
			if err != nil {
				return "", err
			}

			cuts = append(cuts, cut{start, end})

			continue
		}

		for name, a := range b.Body.Attributes {
			if stagedAttr(b, name) {
				start, end := attrLines(src, a)
				cuts = append(cuts, cut{start, end})
			}
		}
	}

	slices.SortFunc(cuts, func(a, b cut) int { return b.start - a.start })

	for _, c := range cuts {
		src = src[:c.start] + src[c.end:]
	}

	return squeezedLines(src), nil
}

// squeezedLines は、空行と、行の中の空白の幅を除きます。項目を除くと、残る行の桁と空行が、除く項目の有無で変わるためです。
func squeezedLines(src string) string {
	var out []string

	for line := range strings.SplitSeq(src, "\n") {
		if f := strings.Fields(line); len(f) != 0 {
			out = append(out, strings.Join(f, " "))
		}
	}

	return strings.Join(out, "\n")
}

// stagedAttr は、b の項目 name が、立ち上げの段か組織ごとに変わるものかを返します。
func stagedAttr(b *hclsyntax.Block, name string) bool {
	switch b.Type {
	case "variable":
		return name == "default" && slices.Equal(b.Labels, []string{importSwitch})
	case "locals":
		return name == ledgerLookupName || slices.ContainsFunc(provisionedAttrs, func(p provisionedAttr) bool { return p.module == "" && p.name == name })
	case "module":
		return len(b.Labels) == 1 && (b.Labels[0] == deploymentIdentity && name == "github" ||
			slices.ContainsFunc(provisionedAttrs, func(p provisionedAttr) bool { return p.module == b.Labels[0] && p.name == name }))
	default:
		return false
	}
}
