package main

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/xerrors"
)

// compare は、完成の木 before から開始の木 after への差が、一覧に書いたものだけかを見ます。id は before の git の tree の hash、generated は、
// 作り直しの段の後かどうか。
func compare(before, after tree, id string, generated bool) []string {
	gone, added, touched := fileChanges(before, after)

	out := sameSet("消えるファイル", goneFiles(before), gone)
	out = append(out, sameSet("足されるファイル", addedFiles, added)...)
	out = append(out, compareRecord(after[recordFile], id)...)

	may := changed()
	if generated {
		may = append(may, regenerated...)
	}

	for _, f := range touched {
		if !slices.Contains(may, f) {
			out = append(out, f+": 変わってよいファイルの一覧にありません")
		}
	}

	out = append(out, compareJSON(before, after)...)
	out = append(out, compareBlocks(before, after)...)
	out = append(out, compareRegistry(before, after)...)
	out = append(out, compareMake(before[makeFile], after[makeFile])...)
	out = append(out, compareChannels(before[channelsFile], after[channelsFile])...)
	out = append(out, compareEgress(before[egressFile], after[egressFile])...)

	for f, jobs := range comparedWorkflows(generated) {
		out = append(out, compareWorkflow(f, before[f], after[f], jobs, generated)...)
	}

	slices.Sort(out)

	return out
}

// compareRecord は、完成の木の記録が、id だけを名指すかを見ます。
func compareRecord(src, id string) []string {
	got, err := recordedID(src)
	if err != nil {
		return []string{err.Error()}
	}

	if id == "" || got != id {
		return []string{fmt.Sprintf("%s: 記録が、元の完成の木 %q ではなく %q を名指しています", recordFile, id, got)}
	}

	return nil
}

// recordedID は、記録が名指す tree の hash を返します。complete_tree の1つだけでないか（重なりを含む）、値が hash でなければ誤りです。
func recordedID(src string) (string, error) {
	m := recordShape.FindStringSubmatch(src)
	if m == nil {
		return "", xerrors.Wrapf(errRecordShape, "%s: complete_tree に tree の hash が1つだけ在る形ではありません", recordFile)
	}

	return m[1], nil
}

// fileChanges は、before から after へ、消えたファイル、足されたファイル、中身の変わったファイルを返します。
func fileChanges(before, after tree) ([]string, []string, []string) {
	var gone, added, touched []string

	for f, s := range before {
		switch got, ok := after[f]; {
		case !ok:
			gone = append(gone, f)
		case got != s:
			touched = append(touched, f)
		}
	}

	for f := range after {
		if _, ok := before[f]; !ok {
			added = append(added, f)
		}
	}

	slices.Sort(touched)

	return gone, added, touched
}

// comparedWorkflows は、中身を比べる workflow と、そこから消えてよい job です。作り直しの後は、作り直しの段が書く workflow も比べます。
func comparedWorkflows(generated bool) map[string][]string {
	workflows := goneJobs()
	if !generated {
		return workflows
	}

	for _, f := range regenerated {
		if strings.HasPrefix(f, workflowDir) {
			workflows[f] = nil
		}
	}

	return workflows
}

// allowedEdits は、宣言ごとの、書いてよい変更です。完成の木の値に当てて使います。
var allowedEdits = map[string]func(any) any{
	checksFile: func(v any) any {
		return dropRows(v, "checks", "name", func(n string) bool { return slices.Contains(goneChecks, n) })
	},
	environmentsFile: func(v any) any {
		return namedBringingUp(withoutRows(v, "name", func(n string) bool { return !slices.Contains(wantEnvironments, n) }))
	},
	branchesFile: onlyAdminBranch,
	policyDeclFile: func(v any) any {
		if roots, ok := dig(v, "policy_plan", "env_mock_roots").(map[string]any); ok {
			maps.DeleteFunc(roots, func(k string, _ any) bool { return !slices.Contains(wantMockRoots, k) })
		}

		return v
	},
	rootDeclFile: allPending,
}

func namedBringingUp(rows any) any {
	list, _ := rows.([]any)

	for i, r := range list {
		row, _ := r.(map[string]any)
		if name, _ := row["name"].(string); slices.Contains(wantApprovers, name) {
			named := maps.Clone(row)
			named["bringing_up_reviewers"] = []any{"repository-owner"}
			list[i] = named
		}
	}

	return list
}

// compareJSON は、宣言ごとに、完成の木の値へ書いてよい変更だけを当てたものと、開始の木の値を比べます。
func compareJSON(before, after tree) []string {
	var out []string

	for file, apply := range allowedEdits {
		var was, is any

		if bad := append(decode(before, file, &was), decode(after, file, &is)...); len(bad) != 0 {
			out = append(out, bad...)

			continue
		}

		if want := apply(was); !reflect.DeepEqual(want, is) {
			out = append(out, fmt.Sprintf("%s: 書いてよい変更のほかに、値が変わっています%s", file, firstDifference("", want, is)))
		}
	}

	return out
}

// withoutRows は、行の列 rows から、field の値が gone に当たる行を除きます。
func withoutRows(rows any, field string, gone func(string) bool) any {
	list, _ := rows.([]any)

	return slices.DeleteFunc(slices.Clone(list), func(r any) bool {
		row, _ := r.(map[string]any)
		name, _ := row[field].(string)

		return gone(name)
	})
}

// dropRows は、v の key の行の列に withoutRows を当てます。
func dropRows(v any, key, field string, gone func(string) bool) any {
	if m, ok := v.(map[string]any); ok {
		m[key] = withoutRows(m[key], field, gone)
	}

	return v
}

// onlyAdminBranch は、デプロイブランチを admin の1行にし、リリースの起点の印を付けます。
func onlyAdminBranch(v any) any {
	v = dropRows(v, "deploy", "env", func(n string) bool { return n != "admin" })

	rows, _ := dig(v, "deploy").([]any)
	if len(rows) != 1 {
		return v
	}

	if row, ok := rows[0].(map[string]any); ok {
		row["release_base"] = true
	}

	return v
}

// allPending は、メンバーの全部を、まだ置いていない env とし、admin を account-baseline の呼び出しの例外にします。
func allPending(v any) any {
	if decl, ok := dig(v, "root_decl").(map[string]any); ok {
		pending := make([]any, 0, len(members))
		for _, m := range members {
			pending = append(pending, m)
		}

		decl["pending_envs"] = pending
	}

	if row, ok := dig(v, "root_decl", "required_callers", "account-baseline").(map[string]any); ok {
		row["except"] = []any{"admin"}
	}

	return v
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}

		v = m[k]
	}

	return v
}

func firstDifference(at string, want, got any) string {
	switch w := want.(type) {
	case map[string]any:
		g, isMap := got.(map[string]any)
		if k, ok := differingKey(w, g); ok && isMap {
			return firstDifference(at+"."+k, w[k], g[k])
		}
	case []any:
		g, _ := got.([]any)
		if i := differingIndex(w, g); i >= 0 {
			return firstDifference(fmt.Sprintf("%s[%d]", at, i), w[i], g[i])
		}
	}

	return "（" + strings.TrimPrefix(at, ".") + "）"
}

// differingKey は、値の違う最初の key を返します。want の key を先に、got だけに在る key を後に見ます。
func differingKey(want, got map[string]any) (string, bool) {
	keys := slices.Sorted(maps.Keys(want))

	for _, k := range slices.Sorted(maps.Keys(got)) {
		if _, ok := want[k]; !ok {
			keys = append(keys, k)
		}
	}

	i := slices.IndexFunc(keys, func(k string) bool { return !reflect.DeepEqual(want[k], got[k]) })
	if i < 0 {
		return "", false
	}

	return keys[i], true
}

// differingIndex は、値の違う最初の位置を返します。長さが違うか、違う位置が無ければ -1。
func differingIndex(want, got []any) int {
	if len(want) != len(got) {
		return -1
	}

	for i := range want {
		if !reflect.DeepEqual(want[i], got[i]) {
			return i
		}
	}

	return -1
}

// compareBlocks は、一覧のブロックだけが消え、残るブロックが、ops_ledger_key_lookup の true から false への1つを除いて、順も字面も同じかを見ます。
func compareBlocks(before, after tree) []string {
	files := maps.Clone(goneBlocks)
	files[identityFile] = nil

	out := make([]string, 0, len(files))

	for _, f := range slices.Sorted(maps.Keys(files)) {
		out = append(out, compareFileBlocks(f, before[f], after[f], files[f])...)
	}

	return out
}

func compareFileBlocks(file, before, after string, mayGo []string) []string {
	was, err := blocks(before)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", file, err)}
	}

	is, err := blocks(after)
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", file, err)}
	}

	if len(was) == 0 {
		return []string{file + ": 完成の木に、ブロックが1つもありません"}
	}

	var gone, kept, got []string

	for _, b := range was {
		if slices.Contains(mayGo, b.name) {
			gone = append(gone, b.name)
		} else {
			kept = append(kept, allowedText(file, b.text))
		}
	}

	for _, b := range is {
		got = append(got, b.text)
	}

	out := sameSet(file+" の消えるブロック", mayGo, gone)
	if !slices.Equal(kept, got) {
		out = append(out, file+": 残るブロックの中身か順が変わっています")
	}

	return out
}

// allowedText は、残るブロックの字面に、書いてよい変更を当てます。
func allowedText(file, text string) string {
	if file != identityFile {
		return text
	}

	return strings.Replace(text, "ops_ledger_key_lookup = true", "ops_ledger_key_lookup = false", 1)
}

func compareRegistry(before, after tree) []string {
	want := strings.ReplaceAll(before[registryFile], "AssumeDeniedFrom: DeniedAlways}", "AssumeDeniedFrom: DeniedAfterStage2}")
	if want != after[registryFile] || want == "" {
		return []string{registryFile + ": 運用の変更の3種別のほかが変わったか、宣言がありません"}
	}

	return nil
}

var makeBlock = regexp.MustCompile(`^\.PHONY: (\S+) ## `)

// compareMake は、メンバーの env の target と Policy の一覧だけが消え、残る行が、空白だけの行を除いて、順も中身も同じかを見ます。
func compareMake(before, after string) []string {
	suffix := make([]string, 0, len(members)*3)
	lists := make([]string, 0, len(members))

	for _, env := range members {
		suffix = append(suffix, "-"+env, "-"+env+"-identity", "-"+env+"-workload")
		lists = append(lists, "POLICY_NAMESPACES_"+strings.ToUpper(strings.ReplaceAll(env, "-", "_"))+"_")
	}

	var want []string

	drop := false

	for line := range strings.SplitSeq(before, "\n") {
		if m := makeBlock.FindStringSubmatch(line); m != nil {
			drop = strings.HasPrefix(m[1], "ci-") && slices.ContainsFunc(suffix, func(s string) bool { return strings.HasSuffix(m[1], s) })
		} else if line == "" {
			// 空行の後の注釈は、次の target の見出しなので残す。
			drop = false
		}

		if drop || slices.ContainsFunc(lists, func(l string) bool { return strings.HasPrefix(line, l) }) {
			continue
		}

		want = append(want, line)
	}

	if len(filled(want)) == 0 || !slices.Equal(filled(want), filled(strings.Split(after, "\n"))) {
		return []string{makeFile + ": メンバーの env の target と Policy の一覧のほかが変わったか、中身がありません"}
	}

	return nil
}

// filled は、空白だけの行を除きます。区間を外すと、間の空行の数だけは変わりうる。
func filled(lines []string) []string {
	return slices.DeleteFunc(slices.Clone(lines), func(l string) bool { return strings.TrimSpace(l) == "" })
}

// goneRef は、`<workflow>:<job>` の形の参照が、消える workflow か job を指すかを返します。
func goneRef(ref string) bool {
	file, job, _ := strings.Cut(ref, ":")
	if slices.Contains(goneJobs()[workflowDir+file], job) {
		return true
	}

	return slices.ContainsFunc(members, func(env string) bool {
		return slices.ContainsFunc(goneWorkflows, func(k string) bool { return file == k+"-"+env+".yaml" })
	})
}

var channel = regexp.MustCompile(`^"job:([^"]+)"`)

func compareChannels(before, after string) []string {
	var want []string

	for line := range strings.SplitSeq(before, "\n") {
		if m := channel.FindStringSubmatch(line); m == nil || !goneRef(m[1]) {
			want = append(want, line)
		}
	}

	if len(filled(want)) == 0 || !slices.Equal(want, strings.Split(after, "\n")) {
		return []string{channelsFile + ": 消える job の行のほかが変わったか、中身がありません"}
	}

	return nil
}

var (
	tableRow = regexp.MustCompile(`^\[([a-z_]+)\.("?)([^"\]]+)"?\]$`)
	wordRow  = regexp.MustCompile(`"([^"]*)"`)
)

// tables は、egress の宣言の表を、見出しと中身の行（注釈と空行を除く）に分けます。
func tables(src string) ([]string, map[string][]string) {
	var (
		order []string
		name  string
	)

	rows := map[string][]string{}

	for line := range strings.SplitSeq(src, "\n") {
		text := strings.TrimSpace(line)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}

		if m := tableRow.FindStringSubmatch(text); m != nil {
			name = m[1] + "." + m[3]
			order = append(order, name)

			continue
		}

		rows[name] = append(rows[name], text)
	}

	return order, rows
}

// compareEgress は、消えてよい表だけが消え、残る表は、消えた job の参照と aws-baseline のクラスのほかが同じかを見ます。
func compareEgress(before, after string) []string {
	order, was := tables(before)
	got, is := tables(after)

	want := slices.DeleteFunc(slices.Clone(order), func(n string) bool {
		kind, name, _ := strings.Cut(n, ".")

		switch kind {
		case "job":
			return goneRef(name)
		case "type":
			return slices.Contains(goneTypes, name)
		case "root":
			return slices.ContainsFunc(members, func(env string) bool { return name == "env/"+env || name == "env/"+env+"/identity" })
		default:
			return false
		}
	})

	if len(order) == 0 {
		return []string{egressFile + ": 表を1つも読めません"}
	}

	out := sameSet(egressFile+" の表", want, got)

	for _, n := range want {
		lost := func(w string) bool { return strings.HasPrefix(n, "root.") && goneRef(w) }
		if strings.HasPrefix(n, "job.") {
			// 管理アカウントの workload root は account-baseline を呼ばなくなるので、その宛先のクラスが要らない。
			lost = func(w string) bool { return w == "aws-baseline" }
		}

		words := slices.DeleteFunc(wordsOf(was[n]), lost)

		same := slices.Equal(was[n], is[n])
		if len(words) != len(wordsOf(was[n])) {
			same = len(words) != 0 && slices.Equal(words, wordsOf(is[n]))
		}

		if !same {
			out = append(out, fmt.Sprintf("%s: 残る表 %s の中身が変わっています", egressFile, n))
		}
	}

	return out
}

func wordsOf(rows []string) []string {
	words := wordRow.FindAllStringSubmatch(strings.Join(rows, "\n"), -1)
	out := make([]string, 0, len(words))

	for _, m := range words {
		out = append(out, m[1])
	}

	return out
}

// compareWorkflow は、jobs だけが消え、残る job が、消えた job への needs のほかは同じかを見ます。作り直しの後は、
// 起動条件の絞り込み（branches・paths）が変わり、egress の宛先が狭まる。その中身は check-triggers-check と egress-check が見ます。
func compareWorkflow(file, before, after string, jobs []string, generated bool) []string {
	var was, is map[string]any

	for _, side := range []struct {
		src string
		to  *map[string]any
	}{{before, &was}, {after, &is}} {
		if err := yaml.Unmarshal([]byte(side.src), side.to); err != nil {
			return []string{fmt.Sprintf("%s: 読めません: %v", file, err)}
		}
	}

	all, _ := was["jobs"].(map[string]any)
	for _, j := range jobs {
		if _, ok := all[j]; !ok {
			return []string{fmt.Sprintf("%s: 完成の木に、消えるはずの job %s がありません", file, j)}
		}

		delete(all, j)
	}

	if bad := dropNeeds(file, all, jobs); len(bad) != 0 {
		return bad
	}

	if generated {
		for _, w := range []map[string]any{was, is} {
			dropFilters(w["on"])
		}

		narrow(was, is)
	}

	if !reflect.DeepEqual(was, is) {
		return []string{fmt.Sprintf("%s: 消える job のほかが変わっています%s", file, firstDifference("", was, is))}
	}

	return nil
}

// dropNeeds は、残る job（all）の needs から、消える job（gone）を外します。needs が消える job だけを指す job は所見にします。
func dropNeeds(file string, all map[string]any, gone []string) []string {
	for name, j := range all {
		job, _ := j.(map[string]any)

		switch needs := job["needs"].(type) {
		case string:
			if slices.Contains(gone, needs) {
				return []string{fmt.Sprintf("%s: 残る job %s の needs が、消える %s だけを指しています", file, name, needs)}
			}
		case []any:
			job["needs"] = slices.DeleteFunc(slices.Clone(needs), func(n any) bool {
				s, _ := n.(string)

				return slices.Contains(gone, s)
			})
		}
	}

	return nil
}

// dropFilters は、workflow の起動条件から、作り直しの段が書き換える絞り込み（branches・paths）だけを外します。
func dropFilters(on any) {
	events, _ := on.(map[string]any)
	for _, e := range events {
		if event, ok := e.(map[string]any); ok {
			delete(event, "branches")
			delete(event, "paths")
		}
	}
}

// narrow は、was と is の同じ位置の egress の宛先（allowed-domains）を、is が was の一部なら is に揃えます。広がった宛先は差に出ます。
func narrow(was, is any) {
	const key = "allowed-domains"

	switch w := was.(type) {
	case map[string]any:
		i, ok := is.(map[string]any)
		if !ok {
			return
		}

		from, okFrom := w[key].(string)
		to, okTo := i[key].(string)

		if okFrom && okTo && !slices.ContainsFunc(strings.Fields(to), func(d string) bool { return !slices.Contains(strings.Fields(from), d) }) {
			w[key] = to
		}

		for k := range w {
			narrow(w[k], i[k])
		}
	case []any:
		if i, ok := is.([]any); ok && len(i) == len(w) {
			for n := range w {
				narrow(w[n], i[n])
			}
		}
	}
}
