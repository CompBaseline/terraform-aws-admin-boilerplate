package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/xerrors"
)

var (
	// errPeers は、完成の木から丸ごと置くファイルが、古い形かもしれないことです。
	errPeers = xerrors.New("❌ 完成の木の後に、先に在る env の同じ種類のファイルが変わっています")

	runsOnLine = regexp.MustCompile(`(?m)^    runs-on: .*\n`)

	// hardenSteps は、egress の宣言から作り直す step の名前です。
	hardenSteps = []string{"Harden the runner", "Prepare to retry hardening the runner", "Harden the runner (retry)"}
)

// peerFile は、丸ごと置くファイルの相手1つです。plain は、作り直しで最新になる部分を除きます。
type peerFile struct {
	path  string
	plain func(string) (string, error)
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

func peerFiles(t *tree, envs []string) ([]peerFile, error) {
	branches, err := deployBranches(t, envs)
	if err != nil {
		return nil, err
	}

	out := make([]peerFile, 0, 2*len(envs)) //nolint:mnd // env ごとに workflow と ruleset の2つ
	for i, env := range envs {
		out = append(out, peerFile{workflowDir + gateFile(env), plainGate}, peerFile{rulesetDir + branches[i] + ".json", plainRuleset})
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

// peerChange は、f が元から変わっていれば、f とその後の commit を並べて返します。seen の後に足したファイルは、seen に無いので、完成の木と比べます。
func peerChange(t *tree, f peerFile, complete, seen string) ([]string, error) {
	base := complete

	if seen != "" {
		if _, err := t.git("cat-file", "-e", seen+":"+f.path); err == nil {
			base = seen
		}
	}

	before, err := t.git("show", base+":"+f.path)
	if err != nil {
		return nil, err
	}

	after, err := t.read(f.path)
	if err != nil {
		return nil, err
	}

	if before, err = f.plain(before); err != nil {
		return nil, err
	}

	if after, err = f.plain(after); err != nil {
		return nil, err
	}

	if before == after {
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
