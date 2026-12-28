package main

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// compare は、完成の木 before から開始の木 after への差が、一覧に書いたものだけかを見ます。generated は、作り直しの段の後かどうか。
func compare(before, after tree, generated bool) []string {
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

	out := sameSet("消えるファイル", goneFiles(before), gone)
	out = append(out, sameSet("足されるファイル", nil, added)...)

	may := changed()
	if generated {
		may = append(may, regenerated...)
	}

	slices.Sort(touched)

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

	workflows := goneJobs()
	if generated {
		for _, f := range regenerated {
			if strings.HasPrefix(f, workflowDir) {
				workflows[f] = nil
			}
		}
	}

	for f, jobs := range workflows {
		out = append(out, compareWorkflow(f, before[f], after[f], jobs, generated)...)
	}

	slices.Sort(out)

	return out
}

// compareJSON は、宣言ごとに、完成の木の値へ書いてよい変更だけを当てたものと、開始の木の値を比べます。
func compareJSON(before, after tree) []string {
	byField := func(key, field string, gone func(string) bool) func(any) any {
		return func(v any) any {
			filter := func(rows any) any {
				list, _ := rows.([]any)

				return slices.DeleteFunc(slices.Clone(list), func(r any) bool {
					row, _ := r.(map[string]any)
					name, _ := row[field].(string)

					return gone(name)
				})
			}

			if key == "" {
				return filter(v)
			}

			if m, ok := v.(map[string]any); ok {
				m[key] = filter(m[key])
			}

			return v
		}
	}

	var out []string

	for file, apply := range map[string]func(any) any{
		checksFile:       byField("checks", "name", func(n string) bool { return slices.Contains(goneChecks, n) }),
		environmentsFile: byField("", "name", func(n string) bool { return !slices.Contains(wantEnvironments, n) }),
		branchesFile: func(v any) any {
			v = byField("deploy", "env", func(n string) bool { return n != "admin" })(v)
			if rows, ok := dig(v, "deploy").([]any); ok && len(rows) == 1 {
				if row, ok := rows[0].(map[string]any); ok {
					row["release_base"] = true
				}
			}

			return v
		},
		policyDeclFile: func(v any) any {
			if roots, ok := dig(v, "policy_plan", "env_mock_roots").(map[string]any); ok {
				maps.DeleteFunc(roots, func(k string, _ any) bool { return !slices.Contains(wantMockRoots, k) })
			}

			return v
		},
		rootDeclFile: func(v any) any {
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
		},
	} {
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
		g, ok := got.(map[string]any)
		if !ok {
			break
		}

		keys := slices.Sorted(maps.Keys(w))
		for k := range g {
			if _, ok := w[k]; !ok {
				keys = append(keys, k)
			}
		}

		for _, k := range keys {
			if !reflect.DeepEqual(w[k], g[k]) {
				return firstDifference(at+"."+k, w[k], g[k])
			}
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			break
		}

		for i := range w {
			if !reflect.DeepEqual(w[i], g[i]) {
				return firstDifference(fmt.Sprintf("%s[%d]", at, i), w[i], g[i])
			}
		}
	}

	return "（" + strings.TrimPrefix(at, ".") + "）"
}

// compareBlocks は、一覧のブロックだけが消え、残るブロックが、ops_ledger_key_lookup の true から false への1つを除いて、順も字面も同じかを見ます。
func compareBlocks(before, after tree) []string {
	files := maps.Clone(goneBlocks)
	files[identityFile] = nil

	var out []string

	for _, f := range slices.Sorted(maps.Keys(files)) {
		was, err := blocks(before[f])
		if err != nil {
			out = append(out, fmt.Sprintf("%s: %v", f, err))

			continue
		}

		is, err := blocks(after[f])
		if err != nil {
			out = append(out, fmt.Sprintf("%s: %v", f, err))

			continue
		}

		if len(was) == 0 {
			out = append(out, f+": 完成の木に、ブロックが1つもありません")

			continue
		}

		var gone, kept, got []string

		for _, b := range was {
			if slices.Contains(files[f], b.name) {
				gone = append(gone, b.name)
			} else {
				kept = append(kept, b.text)
			}
		}

		for _, b := range is {
			got = append(got, b.text)
		}

		out = append(out, sameSet(f+" の消えるブロック", files[f], gone)...)

		if f == identityFile {
			for i := range kept {
				kept[i] = strings.Replace(kept[i], "ops_ledger_key_lookup = true", "ops_ledger_key_lookup = false", 1)
			}
		}

		if !slices.Equal(kept, got) {
			out = append(out, f+": 残るブロックの中身か順が変わっています")
		}
	}

	return out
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

	for name, j := range all {
		job, _ := j.(map[string]any)
		if n, ok := job["needs"].(string); ok && slices.Contains(jobs, n) {
			return []string{fmt.Sprintf("%s: 残る job %s の needs が、消える %s だけを指しています", file, name, n)}
		}

		if needs, ok := job["needs"].([]any); ok {
			job["needs"] = slices.DeleteFunc(slices.Clone(needs), func(n any) bool {
				s, _ := n.(string)

				return slices.Contains(jobs, s)
			})
		}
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
