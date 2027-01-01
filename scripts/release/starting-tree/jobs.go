package main

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"scripts/lib/egressdecl"
	"scripts/lib/workdir"
	"scripts/lib/xerrors"
)

const channelsFile = ".github/notify-channels.toml"

var (
	section    = regexp.MustCompile(`^\[([a-z_]+)\.(?:"([^"]+)"|([A-Za-z0-9_-]+))\]\s*$`)
	quotedWord = regexp.MustCompile(`"([^"]*)"`)
	channelRow = regexp.MustCompile(`^"job:([^:"]+):([^"]+)"\s*=`)
	jobKey     = regexp.MustCompile(`^\s*["']?job:`)
)

// part は、egress の宣言の1つの表です。lead は、すぐ上に続くコメントです。
type part struct {
	kind, name string
	lead, body []string
}

func (p part) list(key string) []string {
	text := strings.Join(p.body, "\n")

	i := strings.Index("\n"+text, "\n"+key+" = [")
	if i < 0 {
		return nil
	}

	rest := text[i:]

	var out []string
	for _, m := range quotedWord.FindAllStringSubmatch(rest[:strings.Index(rest, "]")+1], -1) {
		out = append(out, m[1])
	}

	return out
}

// setList は、1行で書いた key の一覧を values に替えます。
func (p *part) setList(key string, values []string) error {
	list := `[]`
	if len(values) != 0 {
		list = `["` + strings.Join(values, `", "`) + `"]`
	}

	for i, l := range p.body {
		if strings.HasPrefix(l, key+" = [") && strings.HasSuffix(l, "]") {
			p.body[i] = key + " = " + list

			return nil
		}
	}

	return xerrors.Wrapf(errShape, "%s の %s が1行ではありません", p.name, key)
}

// goneJob は、`<ファイル>:<job>` の形の参照が、消した workflow か消した job を指すかを判定する関数を返します。
func (t *tree) goneJob(members []string) func(ref string) bool {
	shared := sharedJob(members)

	return func(ref string) bool {
		file, _, _ := strings.Cut(ref, ":")

		return t.removed[workflowDir+file] || shared(ref)
	}
}

// sharedJob は、`<ファイル>:<job>` の形の参照が、env をまたぐ workflow の、members の job を指すかを判定する関数を返します。
func sharedJob(members []string) func(ref string) bool {
	jobs := map[string][]string{driftFile: driftJobs(members), planGateFile: planGateJobs(members)}

	return func(ref string) bool {
		file, job, _ := strings.Cut(ref, ":")

		return slices.Contains(jobs[workflowDir+file], job)
	}
}

// envJob は、`<ファイル>:<job>` の形の参照が、env の job を指すかを判定する関数を返します。
func envJob(env string) func(ref string) bool {
	shared := sharedJob([]string{env})

	return func(ref string) bool {
		file, _, _ := strings.Cut(ref, ":")

		return slices.Contains(workflowFiles(env), workflowDir+file) || shared(ref)
	}
}

// dropChannels は、消した job の通知先の行を外します。job の行なのに決まった形で書かれていない行は errShape（外し損ねる）。
func dropChannels(src string, gone func(string) bool) (string, error) {
	var out []string

	for line := range strings.SplitSeq(src, "\n") {
		m := channelRow.FindStringSubmatch(line)

		switch {
		case m == nil && jobKey.MatchString(line):
			return "", xerrors.Wrapf(errShape, "通知先の行を読めません: %s", line)
		case m == nil || !gone(m[1]+":"+m[2]):
			out = append(out, line)
		}
	}

	return strings.Join(out, "\n"), nil
}

func editJobDeclarations(t *tree, s scope) error {
	gone := t.goneJob(s.gone)

	if err := t.edit(channelsFile, func(src string) (string, error) {
		return dropChannels(src, gone)
	}); err != nil {
		return err
	}

	used, err := usedTypes(t, s.envs())
	if err != nil {
		return err
	}

	return t.edit(egressdecl.File, func(src string) (string, error) { return editEgress(src, s.gone, gone, used) })
}

// usedTypes は、残る root ごとに、使う型の表の名前を返します。egressdecl は木をディスクから読むので、変更を当てた .tf と宣言だけの
// 写しを読ませます。
func usedTypes(t *tree, envs []string) (map[string][]string, error) {
	dir, cleanup, err := workdir.Temp("", "starting-tree-")
	if err != nil {
		return nil, err
	}

	defer cleanup()

	for _, f := range t.files(func(f string) bool { return strings.HasSuffix(f, ".tf") || f == egressdecl.File }) {
		s, err := t.read(f)
		if err != nil {
			return nil, err
		}

		to := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return nil, err
		}

		if err := os.WriteFile(to, []byte(s), 0o600); err != nil {
			return nil, err
		}
	}

	decl, err := egressdecl.Read(dir)
	if err != nil {
		return nil, err
	}

	out := map[string][]string{}

	for _, env := range envs {
		for _, root := range rootDirs(env) {
			hosts, err := decl.RootHosts(dir, root)
			if err != nil {
				return nil, err
			}

			out[root] = slices.Sorted(maps.Keys(hosts))
		}
	}

	return out, nil
}

func splitParts(src string) ([]string, []part) {
	var (
		head, pending []string
		parts         []part
	)

	attach := func(lines ...string) {
		if len(parts) == 0 {
			head = append(head, lines...)
		} else {
			last := &parts[len(parts)-1]
			last.body = append(last.body, lines...)
		}
	}

	flush := func() {
		attach(pending...)

		pending = nil
	}

	for line := range strings.SplitSeq(src, "\n") {
		m := section.FindStringSubmatch(line)

		switch {
		case m != nil:
			parts = append(parts, part{kind: m[1], name: m[2] + m[3], lead: pending, body: []string{line}})
			pending = nil
		case strings.HasPrefix(line, "#"):
			pending = slices.Concat(pending, []string{line})
		default:
			flush()
			attach(line)
		}
	}

	flush()

	return head, parts
}

// editEgress は、消した root と job の表を外し、残る root がどれも使わない型の表と、残る job が要らなくなったクラスを外します。
func editEgress(src string, members []string, gone func(string) bool, used map[string][]string) (string, error) {
	if err := checkSections(src); err != nil {
		return "", err
	}

	head, parts := splitParts(src)

	goneRoots := make([]string, 0, 2*len(members)) //nolint:mnd // env ごとに workload と identity の2つ
	for _, env := range members {
		goneRoots = append(goneRoots, rootDirs(env)...)
	}

	for _, root := range goneRoots {
		if !slices.ContainsFunc(parts, func(p part) bool { return p.kind == "root" && p.name == root }) {
			return "", xerrors.Wrapf(errShape, "root %s の表がありません", root)
		}
	}

	parts = slices.DeleteFunc(parts, func(p part) bool {
		switch p.kind {
		case "root":
			return slices.Contains(goneRoots, p.name)
		case "job":
			return gone(p.name)
		case "type":
			return !slices.Contains(slices.Concat(slices.Collect(maps.Values(used))...), p.name)
		default:
			return false
		}
	})

	need, err := narrowRoots(parts, gone, used)
	if err != nil {
		return "", err
	}

	if err := dropClasses(parts, need); err != nil {
		return "", err
	}

	return joinParts(head, parts), nil
}

// checkSections は、表の見出しがどれも読める形かを確かめます。読めない見出しは、前の表の中身に紛れます。
func checkSections(src string) error {
	for line := range strings.SplitSeq(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "[") && !section.MatchString(line) {
			return xerrors.Wrapf(errShape, "表の見出しを読めません: %s", line)
		}
	}

	return nil
}

// narrowRoots は、残る root の表から消した job を外し、管理アカウントの root の job ごとに、root の使う型が要る宛先を返します。
func narrowRoots(parts []part, gone func(string) bool, used map[string][]string) (map[string][]string, error) {
	need := map[string][]string{}

	for i := range parts {
		p := &parts[i]
		if p.kind != "root" {
			continue
		}

		jobs := slices.DeleteFunc(p.list("jobs"), gone)
		if len(jobs) == 0 || used[p.name] == nil {
			return nil, xerrors.Wrapf(errShape, "root %s の job か型がありません", p.name)
		}

		if err := p.setList("jobs", jobs); err != nil {
			return nil, err
		}

		// 置き終えた env の root は変えていないので、job のクラスも減らさない。型だけでは要ると分からないクラスが在る。
		if !slices.Contains(rootDirs(keptEnv), p.name) {
			continue
		}

		hosts := typeHosts(parts, used[p.name])
		for _, j := range jobs {
			need[j] = append(need[j], hosts...)
		}
	}

	return need, nil
}

// typeHosts は、types の型の表の宛先を集めます。
func typeHosts(parts []part, types []string) []string {
	var hosts []string

	for _, p := range parts {
		if p.kind == "type" && slices.Contains(types, p.name) {
			hosts = append(hosts, p.list("hosts")...)
		}
	}

	return hosts
}

// dropClasses は、root の job から、usecase ごとのクラス（aws を含むクラス）のうち、宛先をどの型も使わなくなったものを外します。
// 宛先は宣言の字面で比べます。`{used-regions}` のような置き字を含む宛先も、同じ字面で書かれている。クラスの表は残します。
// どの job も使わない表は何も許さず、env を足すときに要ります。
func dropClasses(parts []part, need map[string][]string) error {
	perUsecase := map[string][]string{}

	for _, p := range parts {
		if p.kind == "class" && slices.Contains(p.list("includes"), "aws") {
			perUsecase[p.name] = p.list("hosts")
		}
	}

	for i := range parts {
		p := &parts[i]

		hosts, ok := need[p.name]
		if p.kind != "job" || !ok {
			continue
		}

		classes := p.list("classes")

		kept := slices.DeleteFunc(slices.Clone(classes), func(c string) bool {
			own, ok := perUsecase[c]

			return ok && !slices.ContainsFunc(own, func(h string) bool { return slices.Contains(hosts, h) })
		})

		if len(kept) == len(classes) {
			continue
		}

		if err := p.setList("classes", kept); err != nil {
			return err
		}
	}

	return nil
}
