package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/xerrors"
)

const (
	identityTest  = "/tests/imports.tftest.hcl"
	identityInput = "/tests/policy-input.tftest.hcl"
	// patternEnv は、払い出しを持たないことを見る run の見本にする env です。
	patternEnv = "security"

	deploymentCall = "module.deployment_identity"
	mainFile       = "/main.tf"
)

// serviceEnvs は、完成の木で払い出しを始めている env です。
var serviceEnvs = []string{"dev", "stg", "prd"}

// placedChanged は、段3 が中身を変えるファイルです。env のデプロイブランチの検査も変わる。
var placedChanged = []string{checksFile, policyDeclFile, driftFile, planGateFile, makeFile, channelsFile, egressFile}

// placedRegenerated は、段3 の後の作り直しだけが変えるファイルです。中身は、それぞれの生成の検査が見ます。
var placedRegenerated = []string{
	".claude/settings.json", ".codex/rules/make-targets.rules", ".makefiles/README.md",
	".github/settings/removal-scope.json", // remover:line
	".makefiles/README.ja.md",             // doc-pair:line
}

// runPlaced は、env の段3 の直後の木（index）を、直前の木 last と、完成の木 base に照らします。
func runPlaced(root, env, base, last string, exe runner, w io.Writer) error {
	complete, err := loadStage(root, base, stageComplete, exe)
	if err != nil {
		return err
	}

	before, err := loadStage(root, last, stagePartial, exe)
	if err != nil {
		return err
	}

	after, err := loadStage(root, "", stagePartial, exe)
	if err != nil {
		return err
	}

	if err := verdict(placedDifferences(complete, before, after, env)); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(w, "✅ %s の段3 の木を、直前の木と完成の木に照らしました（%d ファイルから %d ファイル）\n", env, len(before), len(after))

	return nil
}

// placedDifferences は、段3 の木 after に、足りないもの・余るもの・違うものを返します。足したファイルと env の deploy gate は完成の木 complete と、
// identity root の段3 で違う値はその期待値と、ほかの宣言は、直前の木 before に env の項目を足した形と同じはずです。
func placedDifferences(complete, before, after tree, env string) []string {
	gate := workflowDir + "deploy-gate-" + env + ".yaml"
	want := placedFiles(complete, env, gate)

	// 監査の証跡の書き手・読み手と運用の台帳は、log-archive を置いた後の段が足す。
	var withheld map[string][]string
	if env == logArchive {
		withheld = vaultWithheld
		want = slices.DeleteFunc(want, func(f string) bool { return f == ledgerRootTest })
	}

	gone, added, touched := fileChanges(before, after)
	out := append(sameSet("段3 が足すファイル", want, added), sameSet("段3 が消すファイル", nil, gone)...)

	changed := append(slices.Clone(placedChanged), gate)
	if env == logArchive {
		changed = append(changed, releaseFile)
		out = append(out, uncalledFindings(before, after)...)
	}

	out = append(out, sameSet("段3 が変えるファイル", changed, slices.DeleteFunc(slices.Clone(touched), func(f string) bool { return slices.Contains(placedRegenerated, f) }))...)

	root := identityRoot(env)
	special := map[string]bool{root + mainFile: true, root + "/imports.tf": true, root + identityTest: true, root + identityInput: true}

	for _, f := range append(want, gate) {
		if heads := withheld[f]; heads != nil {
			out = append(out, vaultFindings(f, complete[f], after[f], heads)...)
		} else if !special[f] && after[f] != complete[f] {
			out = append(out, f+": 完成の木の同じファイルと違います")
		}
	}

	out = append(out, placedRoot(complete, after, env)...)

	for _, f := range placedChanged {
		was := before[f]

		if env == logArchive && f == policyDeclFile {
			var err error
			if was, err = vaultDecl(was); err != nil {
				out = append(out, fmt.Sprintf("%s: 直前の木を読めません: %v", f, err))

				continue
			}
		}

		out = append(out, placedItems(f, complete[f], was, after[f], env)...)
	}

	return out
}

// placedFiles は、完成の木 complete の、env の2つの root のファイルと、gate のほかの env の workflow です。
func placedFiles(complete tree, env, gate string) []string {
	var out []string

	for f := range complete {
		if strings.HasPrefix(f, "env/"+env+"/") {
			out = append(out, f)
		}
	}

	for _, k := range goneWorkflows {
		if f := workflowDir + k + "-" + env + ".yaml"; f != gate {
			out = append(out, f)
		}
	}

	return out
}

// placedRoot は、env の identity root のうち、段3 が完成の木から変えるファイルを照らします。
func placedRoot(complete, after tree, env string) []string {
	root := identityRoot(env)

	expected := map[string]func(string) (string, error){
		root + mainFile: func(src string) (string, error) { return stagedMain(src, after[identityFile], env) },
		root + "/imports.tf": func(src string) (string, error) {
			return rewrite(src, map[string]string{"variable.import_bootstrap default": "true"})
		},
		root + identityTest: func(src string) (string, error) {
			return stagedTest(src, complete[identityRoot(patternEnv)+identityTest], env)
		},
		root + identityInput: func(src string) (string, error) { return stagedInput(src, env) },
	}

	// 外したものごと、vaultFindings が照らす。
	if env == logArchive {
		delete(expected, root+identityTest)
	}

	var out []string

	for _, f := range slices.Sorted(maps.Keys(expected)) {
		want, err := expected[f](complete[f])
		if err != nil {
			out = append(out, fmt.Sprintf("%s: 完成の木のファイルを読めません: %v", f, err))

			continue
		}

		if line := differingLine(want, after[f]); line != "" {
			out = append(out, fmt.Sprintf("%s: 段3 の形と違います（%s）", f, line))
		}
	}

	return append(out, ownRootFindings(after[root+mainFile], env)...)
}

// ownRootFindings は、identity root の main.tf が env のものでなければ返します。完成の木が誤っていれば、完成の木との照合は誤りごと通します。
func ownRootFindings(src, env string) []string {
	file, quoted := "env/"+env+"/identity/main.tf", `"`+env+`"`

	var out []string

	own, err := localValue(src, "env")
	if err != nil || own != quoted {
		out = append(out, fmt.Sprintf("%s: local.env が %s ではありません（%s）", file, quoted, own))
	}

	for _, block := range []string{deploymentCall, "module.state_backend"} {
		if got, err := argument(src, block, "env"); err != nil || got != quoted && got != "local.env" {
			out = append(out, fmt.Sprintf("%s: %s の env が %s ではありません（%s）", file, block, quoted, got))
		}
	}

	const lookup = "ops_ledger_key_lookup"
	if got, err := argument(src, deploymentCall, lookup); env != logArchive && (err != nil || got != "local."+lookup) {
		out = append(out, fmt.Sprintf("%s: module.deployment_identity の %s が、同じ名前の local を読んでいません（%s）", file, lookup, got))
	}

	return out
}

// stagedMain は、完成の木の main.tf に、段3 で違う値を当てます。admin は、いまの管理アカウントの identity root。
func stagedMain(src, admin, env string) (string, error) {
	repository, err := argument(admin, deploymentCall, "github")
	if err != nil {
		return "", err
	}

	if name, ok := strings.CutPrefix(repository, "local."); ok {
		if repository, err = localValue(admin, name); err != nil {
			return "", err
		}
	}

	edits := map[string]string{"module.deployment_identity github": repository}

	if env != logArchive {
		edits["locals ops_ledger_key_lookup"] = "false"
	}

	if slices.Contains(serviceEnvs, env) {
		maps.Copy(edits, map[string]string{
			"module.state_backend provision_service": "false", "module.state_backend service": "",
			"module.deployment_identity provision_service": "false", "module.deployment_identity service": "",
			"module.deployment_identity service_state_key_arn": "", "locals service_state_keys": "",
		})
	}

	return rewrite(src, edits)
}

// argument は、src の block の項目 name の字面です。ちょうど1つでなければ errHCL。
func argument(src, block, name string) (string, error) {
	bs, err := blocks(src)
	if err != nil {
		return "", err
	}

	var got []string

	for _, b := range bs {
		if b.name == block && b.body.Attributes[name] != nil {
			got = append(got, attrText(src, b, name))
		}
	}

	if len(got) != 1 {
		return "", xerrors.Wrapf(errHCL, "%s の %s が %d 個です", block, name, len(got))
	}

	return got[0], nil
}

// rewrite は、「<block> <項目>」ごとに、項目の値を替えます。値が空なら項目の行を除く。どれもちょうど1つでなければ errHCL です。
func rewrite(src string, edits map[string]string) (string, error) {
	type edit struct {
		start, end int
		text       string
	}

	bs, err := blocks(src)
	if err != nil {
		return "", err
	}

	var found []edit

	for _, at := range slices.Sorted(maps.Keys(edits)) {
		block, name, _ := strings.Cut(at, " ")
		n := 0

		for _, b := range bs {
			a := b.body.Attributes[name]
			if kind, _, _ := strings.Cut(b.name, "("); kind != block || a == nil {
				continue
			}

			n++

			if value := edits[at]; value != "" {
				found = append(found, edit{a.Expr.Range().Start.Byte, a.Expr.Range().End.Byte, value})
			} else {
				found = append(found, edit{a.SrcRange.Start.Byte, a.SrcRange.End.Byte, ""})
			}
		}

		if n != 1 {
			return "", xerrors.Wrapf(errHCL, "%s が %d 個です", at, n)
		}
	}

	slices.SortFunc(found, func(a, b edit) int { return b.start - a.start })

	for _, e := range found {
		src = src[:e.start] + e.text + src[e.end:]
	}

	return src, nil
}

// withoutBlocks は、names の block を、直前に続くコメントごと除き、最初に除いた所へ text を置きます。
func withoutBlocks(src string, names []string, text string) (string, error) {
	for i, name := range names {
		at := regexp.MustCompile(`(?m)(?:^#.*\n)*^` + regexp.QuoteMeta(name) + ` \{\n(?s:.*?)\n\}\n`)

		hits := at.FindAllStringIndex(src, -1)
		if len(hits) != 1 {
			return "", xerrors.Wrapf(errHCL, "%s が %d 個です", name, len(hits))
		}

		if i > 0 {
			text = ""
		}

		src = src[:hits[0][0]] + text + src[hits[0][1]:]
	}

	return src, nil
}

// stagedTest は、払い出しの中身を見る2つの run を、払い出しが無いことを見る run に替えます。後のものは、払い出さない env の見本 pattern と同じ形です。
func stagedTest(src, pattern, env string) (string, error) {
	if !slices.Contains(serviceEnvs, env) {
		return src, nil
	}

	absent := regexp.MustCompile(`(?m)(?:^#.*\n)*^run "no_service_provisioning" \{\n(?s:.*?)\n\}\n`).FindString(pattern)
	if absent == "" {
		return "", xerrors.Wrapf(errHCL, "%s のテストに、払い出しが無いことを見る run がありません", patternEnv)
	}

	return withoutBlocks(src, []string{`run "service_provisioning_counts"`, `run "service_handoff_value"`}, strings.ReplaceAll(absent, patternEnv, env))
}

// stagedInput は、払い出しの policy の override を除きます。
func stagedInput(src, env string) (string, error) {
	if !slices.Contains(serviceEnvs, env) {
		return src, nil
	}

	at := regexp.MustCompile(`override_resource \{\n  target +=[^\n]*\.aws_iam_policy\.service_read\n[^}]*\}\n\}\n`)
	if n := len(at.FindAllString(src, -1)); n != 1 {
		return "", xerrors.Wrapf(errHCL, "service_read の override が %d 個です", n)
	}

	return at.ReplaceAllString(src, ""), nil
}

// idShape は、アカウントの ID か、detector の ID の形です。
var idShape = regexp.MustCompile(`[0-9a-f]{32}|[0-9]{12}`)

// differingLine は、空行と桁を除いて比べ、最初に違う行を返します。同じなら空。行の中の ID は伏せます。
func differingLine(want, got string) string {
	return idShape.ReplaceAllString(rawDifference(want, got), "<ID>")
}

func rawDifference(want, got string) string {
	lines := func(src string) []string {
		var out []string

		for l := range strings.Lines(src) {
			if f := strings.Join(strings.Fields(l), " "); f != "" {
				out = append(out, f)
			}
		}

		return out
	}

	w, g := lines(want), lines(got)
	for i := range max(len(w), len(g)) {
		switch {
		case i >= len(w):
			return "余る行: " + g[i]
		case i >= len(g):
			return "足りない行: " + w[i]
		case w[i] != g[i]:
			return "在るべき行: " + w[i] + " / 在る行: " + g[i]
		}
	}

	return ""
}

// placedItems は、宣言 file を名前の付く項目に分け、env を名指す項目は完成の木と、ほかは直前の木と同じことを見ます。
func placedItems(file, complete, before, after, env string) []string {
	var sides [3]map[string]string

	for i, src := range []string{complete, before, after} {
		items, err := itemsOf(file, src)
		if err != nil {
			return []string{fmt.Sprintf("%s: 読めません: %v", file, err)}
		}

		sides[i] = items
	}

	want := maps.Clone(sides[1])
	mine := 0

	for name, text := range sides[0] {
		if namesEnv(name, env) {
			want[name] = text
			mine++
		}
	}

	if mine == 0 {
		return []string{fmt.Sprintf("%s: 完成の木に、%s を名指す項目がありません", file, env)}
	}

	var out []string

	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got, ok := sides[2][name]; !ok {
			out = append(out, fmt.Sprintf("%s: %s がありません", file, name))
		} else if got != want[name] {
			out = append(out, fmt.Sprintf("%s: %s の中身が違います", file, name))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(sides[2])) {
		if _, ok := want[name]; ok {
			continue
		}

		// 足した root の使う型の表だけは、env の名前を持たない。要るかどうかは egress-check が見る。
		if strings.HasPrefix(name, "type.") && sides[2][name] == sides[0][name] {
			continue
		}

		out = append(out, fmt.Sprintf("%s: 余る %s が在ります", file, name))
	}

	return out
}

// namesEnv は、項目の名前が env を語として含むかを返します。
func namesEnv(name, env string) bool {
	name = strings.ToLower(strings.ReplaceAll(name, "_", "-"))

	return regexp.MustCompile(`(?:^|[^a-z0-9])` + regexp.QuoteMeta(env) + `(?:$|[^a-z0-9])`).MatchString(name)
}

// itemsOf は、宣言 file の中身 src を、名前の付く項目に分けます。どの項目にも入らない所は、名前 rest の1つの項目です。
func itemsOf(file, src string) (map[string]string, error) {
	switch file {
	case checksFile:
		return jsonItems(src, []string{"checks"})
	case policyDeclFile:
		return jsonItems(src, []string{"policy_plan", "env_mock_roots"})
	case driftFile, planGateFile:
		return jobItems(src)
	case makeFile:
		return makeItems(src), nil
	case channelsFile:
		return channelItems(src), nil
	case egressFile:
		_, rows := tables(src)

		out := map[string]string{}
		for name, lines := range rows {
			out[name] = strings.Join(lines, "\n")
		}

		return out, nil
	default:
		return nil, xerrors.Newf("%s の分け方がありません", path.Base(file))
	}
}

// jsonItems は、where の指す行を1つずつの項目にします。array の行の名前は name。
func jsonItems(src string, where []string) (map[string]string, error) {
	var v any
	if err := json.Unmarshal([]byte(src), &v); err != nil {
		return nil, err
	}

	parent, ok := dig(v, where[:len(where)-1]...).(map[string]any)
	if !ok {
		return nil, xerrors.Newf("%s がありません", strings.Join(where, "."))
	}

	last := where[len(where)-1]
	rows := map[string]any{}

	switch kids := parent[last].(type) {
	case map[string]any:
		rows = kids
	case []any:
		for _, k := range kids {
			row, _ := k.(map[string]any)
			name, _ := row["name"].(string)

			if _, twice := rows[name]; twice || name == "" {
				return nil, xerrors.Newf("name が無いか、重なる行 %q が在ります", name)
			}

			rows[name] = k
		}
	}

	delete(parent, last)

	out := map[string]string{}
	rows["rest"] = v

	for name, row := range rows {
		b, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}

		out[name] = string(b)
	}

	return out, nil
}

// jobItems は、workflow の job を1つずつの項目にします。needs は、待つ相手ごとの別の項目にする。起動条件の paths は check-triggers-check が見ます。
func jobItems(src string) (map[string]string, error) {
	var w map[string]any
	if err := yaml.Unmarshal([]byte(src), &w); err != nil {
		return nil, err
	}

	jobs, ok := w["jobs"].(map[string]any)
	if !ok {
		return nil, xerrors.New("jobs がありません")
	}

	delete(w, "jobs")
	dropFilters(w["on"])

	all := map[string]any{"rest": w}

	for name, j := range jobs {
		job, _ := j.(map[string]any)
		if needs, ok := job["needs"].([]any); ok {
			for _, n := range needs {
				all[fmt.Sprintf("job %s の needs %v", name, n)] = true
			}

			delete(job, "needs")
		}

		all["job "+name] = job
	}

	out := map[string]string{}

	for name, v := range all {
		b, err := yaml.Marshal(v)
		if err != nil {
			return nil, err
		}

		out[name] = string(b)
	}

	return out, nil
}

// makeItems は、Makefile の CI の入口の target の区間と、Policy の一覧の行を、1つずつの項目にします。
func makeItems(src string) map[string]string {
	out := map[string]string{}
	open := ""

	for line := range strings.SplitSeq(src, "\n") {
		if m := makeTarget.FindStringSubmatch(line); m != nil {
			open = m[1]
		} else if line == "" {
			open = ""

			continue
		}

		name := open
		if m := policyRow.FindStringSubmatch(line); m != nil && name == "" {
			name = "Policy の一覧 " + m[1]
		}

		if name == "" {
			name = "rest"
		}

		out[name] += line + "\n"
	}

	return out
}

func channelItems(src string) map[string]string {
	out := map[string]string{}

	for line := range strings.Lines(src) {
		name := "rest"
		if m := channel.FindStringSubmatch(line); m != nil {
			name = m[1]
		}

		out[name] += line
	}

	return out
}
