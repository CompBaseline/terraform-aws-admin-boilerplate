package checksdecl

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/goimports"
	"scripts/lib/xerrors"
)

// ErrCoverage は、検査の paths が、その検査が読む入力を覆うかを確かめられないことを表す。
var ErrCoverage = xerrors.New("検査の paths の覆いを確かめられません")

// InputKind は、検査が読む入力の形です。
type InputKind int

// 入力の形の値です。どれが覆うかは [Covered] が決める。
const (
	InputFile         InputKind = iota // Target のファイル
	InputTree                          // Target のディレクトリの下のどの深さのファイルも
	InputAnywhere                      // どこに置いた、名前が Target で終わるどのファイルも
	InputAnywhereTree                  // どこに置いたディレクトリ Target の下のどの深さのファイルも
	InputGlob                          // リポジトリの直下の、glob Target に当たるどのファイルも
)

// Input は、検査が読む入力1つです。Name は違反の文に出す名前です。
type Input struct {
	Name   string
	Kind   InputKind
	Target string
	// Glob は、入力が glob で決まるとき、その glob。paths に同じ glob が在れば覆う。
	Glob string
}

// PathInput は、path p の入力を返します。末尾が `/` ならディレクトリで、その下のどの深さのファイルの変化も入力とする。
func PathInput(p string) Input {
	if dir, ok := strings.CutSuffix(p, "/"); ok {
		return Input{Name: p, Kind: InputTree, Target: dir}
	}
	return Input{Name: p, Kind: InputFile, Target: p}
}

// PathInputs は、ps のそれぞれの [PathInput] を返します。
func PathInputs(ps ...string) []Input {
	out := make([]Input, 0, len(ps))
	for _, p := range ps {
		out = append(out, PathInput(p))
	}
	return out
}

// Covered は、paths のどれかが入力 in を覆うかを返します。ディレクトリとどこにでも置けるものは、どの深さの、どの名前にも
// 当たると形で決まる glob（[CoversTree]・[CoversSuffix]・[CoversAnywhereTree]）だけを覆いとする —— 見本の深さや名前に
// だけ当たる glob を通さない。[InputTrees] のディレクトリは、検査が読む拡張子の glob の組でも覆う。
func Covered(paths []string, in Input) bool {
	if in.Glob != "" && slices.Contains(paths, in.Glob) {
		return true
	}
	switch in.Kind {
	case InputFile:
		return slices.ContainsFunc(paths, func(g string) bool { return MatchGlob(g, in.Target) })
	case InputTree:
		return slices.ContainsFunc(paths, func(g string) bool { return CoversTree(g, in.Target) }) || coversExts(paths, in.Target)
	case InputAnywhere:
		return in.Target != "" && slices.ContainsFunc(paths, func(g string) bool { return CoversSuffix(g, in.Target) })
	case InputAnywhereTree:
		return slices.ContainsFunc(paths, func(g string) bool { return CoversAnywhereTree(g, in.Target) })
	case InputGlob:
		// glob 同士の包含は判定しない。同じ glob か `**` だけを覆いとし、いま当たるファイルに狭めた paths を通さない。
		return in.Target != "" && (slices.Contains(paths, in.Target) || slices.Contains(paths, "**"))
	}
	return false
}

// Uncovered は、検査か部分 name の paths が覆わない入力を、inputs の順で返します（Name の重複は1つにする）。paths が空の
// 検査は常に走るので、どの入力も覆う。検査が宣言に無いか、inputs が0件なら ErrCoverage —— 確かめる相手が無い。
func Uncovered(decl Decl, name string, inputs []Input) ([]Input, error) {
	if len(inputs) == 0 {
		return nil, xerrors.Wrapf(ErrCoverage, "検査 %s が読む入力が0件です", name)
	}
	paths, _, ok := decl.Unit(name)
	if !ok {
		return nil, xerrors.Wrapf(ErrCoverage, "%s に検査 %s がありません", File, name)
	}
	if len(paths) == 0 {
		return nil, nil
	}
	var out []Input
	seen := map[string]bool{}
	for _, in := range inputs {
		if seen[in.Name] {
			continue
		}
		seen[in.Name] = true
		if !Covered(paths, in) {
			out = append(out, in)
		}
	}
	return out, nil
}

// CoverageError は、検査 name の paths が inputs を覆わなければ、覆わない入力を名指す ErrCoverage を返します。
func CoverageError(decl Decl, name string, inputs []Input) error {
	missing, err := Uncovered(decl, name, inputs)
	if err != nil {
		return err
	}
	if len(missing) == 0 {
		return nil
	}
	names := make([]string, 0, len(missing))
	for _, in := range missing {
		names = append(names, in.Name)
	}
	return xerrors.Wrapf(ErrCoverage, "検査 %s が読む %s の変化が、%s の paths のどれにも、どの深さでも当たりません。その変更で検査が起動しません（ADR-0603 決定17）",
		name, strings.Join(names, "・"), File)
}

// gatePaths は、どの検査の起動も左右する宣言です。各検査の workflow の起動条件はこの宣言から生成し、gate はこれで走るべき検査を選ぶ。
var gatePaths = []string{File}

// makePaths は、step が make を起動する検査の入力です。Makefile はすべての .mk を読み込むので、どれか1つの変化で
// どの target も変わりうる。
var makePaths = []string{"Makefile", mkTree}

// mkTree は、make の定義の置き場です。
const mkTree = ".makefiles/"

// makeRun は、step の run の1行が make を起動する形です。`/usr/bin/make` のような path の付いた起動も拾う。
var makeRun = regexp.MustCompile(`(?:^|[\s;|&(])(?:\S*/)?make(?:\s|$)`)

// step は、workflow の job と composite action の step の、入力を決める欄です。
type step struct {
	Uses yaml.Node `yaml:"uses"`
	Run  yaml.Node `yaml:"run"`
}

// workflowDoc と actionDoc は、workflow と action の定義の、入力を決める欄です。
type (
	workflowDoc struct {
		Jobs map[string]struct {
			Uses  yaml.Node `yaml:"uses"`
			Steps []step    `yaml:"steps"`
		} `yaml:"jobs"`
	}
	actionDoc struct {
		Runs struct {
			Steps []step `yaml:"steps"`
		} `yaml:"runs"`
	}
)

// runFacts は、workflow と action の step から読んだ、入力を決める事実です。
type runFacts struct {
	uses   []string
	usesGo bool
	usesMk bool
	runs   []string
}

// scalar は、node が文字列のスカラーならその値を返します。欄が無ければ空、文字列でなければ ErrCoverage。
func scalar(f string, n *yaml.Node, key string) (string, error) {
	if n.Kind == 0 {
		return "", nil
	}
	if n.Kind != yaml.ScalarNode || n.Tag != "!!str" {
		return "", xerrors.Wrapf(ErrCoverage, "%s: %s が文字列ではありません（%d 行）", f, key, n.Line)
	}
	return n.Value, nil
}

// readSteps は、ファイル f の steps と、job が呼ぶ再利用の workflow（jobUses）から、呼ぶ action と workflow、setup-go の
// 呼び出し、make の起動を読みます。
func readSteps(f string, steps []step, jobUses []*yaml.Node) (runFacts, error) {
	var facts runFacts
	add := func(u string) {
		switch {
		case strings.HasPrefix(u, "./"):
			facts.uses = append(facts.uses, path.Clean(strings.TrimPrefix(u, "./")))
		case strings.HasPrefix(u, "actions/setup-go@"):
			facts.usesGo = true
		}
	}
	for _, n := range jobUses {
		u, err := scalar(f, n, "uses")
		if err != nil {
			return facts, err
		}
		add(u)
	}
	for _, st := range steps {
		u, err := scalar(f, &st.Uses, "uses")
		if err != nil {
			return facts, err
		}
		add(u)
		run, err := scalar(f, &st.Run, "run")
		if err != nil {
			return facts, err
		}
		if run != "" {
			facts.runs = append(facts.runs, run)
		}
		for _, line := range strings.Split(run, "\n") {
			if l := strings.TrimSpace(line); !strings.HasPrefix(l, "#") && makeRun.MatchString(l) {
				facts.usesMk = true
			}
		}
	}
	return facts, nil
}

// readRunFile は、リポジトリ repo の workflow（isWorkflow）か composite action の定義 f を読みます。workflow が job を
// 1つも持たなければ ErrCoverage —— 読む入力を決められない。
func readRunFile(repo, f string, isWorkflow bool) (runFacts, error) {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(repo, filepath.FromSlash(f))))
	if err != nil {
		return runFacts{}, xerrors.Wrapf(ErrCoverage, fileErrFormat, f, err)
	}
	if !isWorkflow {
		var doc actionDoc
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return runFacts{}, xerrors.Wrapf(ErrCoverage, fileErrFormat, f, err)
		}
		return readSteps(f, doc.Runs.Steps, nil)
	}
	var doc workflowDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return runFacts{}, xerrors.Wrapf(ErrCoverage, fileErrFormat, f, err)
	}
	if len(doc.Jobs) == 0 {
		return runFacts{}, xerrors.Wrapf(ErrCoverage, "%s に job がありません", f)
	}
	var steps []step
	var jobUses []*yaml.Node
	for _, name := range slices.Sorted(maps.Keys(doc.Jobs)) {
		j := doc.Jobs[name]
		steps = append(steps, j.Steps...)
		if j.Uses.Kind != 0 {
			jobUses = append(jobUses, &j.Uses)
		}
	}
	return readSteps(f, steps, jobUses)
}

// fileErrFormat は、読めない定義のファイルの名前と原因を並べる形です。
const fileErrFormat = "%s: %v"

type runFile struct {
	file       string
	isWorkflow bool
}

// runWalk の ps は、検査の入力として集めた path です。
type runWalk struct {
	repo  string
	ps    []string
	seen  map[string]bool
	queue []runFile
	// skip は、呼ぶ側の workflow ごとの、辿らない workflow の名前。
	skip             map[string][]string
	usesMise, usesGo bool
}

// visit は、定義が呼ぶリポジトリの中の呼び先 u を入力に加え、まだ辿っていなければ読む定義に積みます。action の定義
// ファイルが無ければ ErrCoverage。
func (w *runWalk) visit(u string) error {
	if w.seen[u] {
		return nil
	}
	w.seen[u] = true
	if strings.HasPrefix(u, ".github/workflows/") {
		w.ps = append(w.ps, u)
		w.queue = append(w.queue, runFile{u, true})
		return nil
	}
	w.ps = append(w.ps, u+"/")
	switch path.Base(u) {
	case "setup-mise":
		w.usesMise = true
	case "go-modules":
		w.usesGo = true
	}
	action, err := actionFile(w.repo, u)
	if err != nil {
		return err
	}
	w.queue = append(w.queue, runFile{action, false})
	return nil
}

// visitAll は、定義 file の呼び先 uses を、skip のものを除いて順に [runWalk.visit] します。
func (w *runWalk) visitAll(file string, uses []string) error {
	for _, u := range uses {
		if strings.HasPrefix(u, ".github/workflows/") && slices.Contains(w.skip[file], path.Base(u)) {
			continue
		}
		if err := w.visit(u); err != nil {
			return err
		}
	}
	return nil
}

// RunFile は、検査の workflow から辿った workflow か composite action の定義1つです。Runs は step の run の本文、UsesMake は
// そのどれかが make を起動するか。
type RunFile struct {
	File     string
	Runs     []string
	UsesMake bool
}

// Run は、workflow から辿った定義と、道具の外側の入力です。Files の先頭は workflow 自身。
type Run struct {
	Files  []RunFile
	inputs []string
}

// Inputs は、make の定義を除いた、道具の外側の入力を返します。
func (r Run) Inputs() []Input { return PathInputs(r.inputs...) }

// UsesMake は、辿った定義のどれかが make を起動するかを返します。
func (r Run) UsesMake() bool {
	return slices.ContainsFunc(r.Files, func(f RunFile) bool { return f.UsesMake })
}

// Caller は、検査の workflow を job として呼ぶ workflow です。Skip は、Workflow が呼んでも辿らない workflow の名前（ほかの検査のもの）。
type Caller struct {
	Workflow string
	Skip     []string
}

// WalkRun は、workflow（.github/workflows の下の名前）と、その step が呼ぶリポジトリの中の action と job が呼ぶ再利用の workflow を、
// 入れ子も辿って読みます。入力は、検査の宣言（gatePaths）、辿った定義、setup-mise を呼ぶなら版の宣言（mise.toml・mise.lock）、
// go-modules か actions/setup-go を呼ぶなら scripts/go.mod・scripts/go.sum。定義を読めないか、YAML として解釈できないか、
// workflow が job を持たないか、uses と run が文字列でなければ ErrCoverage —— 読む入力を決められないまま覆いを確かめない。
// callers は、workflow を job として呼ぶ workflow です。同じように辿る。
func WalkRun(repo, workflow string, callers ...Caller) (Run, error) {
	wf := path.Join(".github/workflows", workflow)
	w := &runWalk{repo: repo, ps: slices.Concat(gatePaths, []string{wf}), seen: map[string]bool{wf: true}, queue: []runFile{{wf, true}}}
	w.skip = map[string][]string{}
	for _, c := range callers {
		f := path.Join(".github/workflows", c.Workflow)
		w.skip[f] = c.Skip
		w.ps = append(w.ps, f)
		w.seen[f] = true
		w.queue = append(w.queue, runFile{f, true})
	}
	var out Run
	for len(w.queue) > 0 {
		it := w.queue[0]
		w.queue = w.queue[1:]
		facts, err := readRunFile(repo, it.file, it.isWorkflow)
		if err != nil {
			return Run{}, err
		}
		w.usesGo = w.usesGo || facts.usesGo
		out.Files = append(out.Files, RunFile{File: it.file, Runs: facts.runs, UsesMake: facts.usesMk})
		if err := w.visitAll(it.file, facts.uses); err != nil {
			return Run{}, err
		}
	}
	if w.usesMise {
		w.ps = append(w.ps, "mise.toml", "mise.lock")
	}
	if w.usesGo {
		w.ps = append(w.ps, "scripts/go.mod", "scripts/go.sum")
	}
	out.inputs = w.ps
	return out, nil
}

// RunInputs は、[WalkRun] の入力に、どれかの定義が make を起動するなら make の定義の全体（makePaths）を足して返します。
func RunInputs(repo, workflow string) ([]Input, error) {
	r, err := WalkRun(repo, workflow)
	if err != nil {
		return nil, err
	}
	if !r.UsesMake() {
		return r.Inputs(), nil
	}
	return append(r.Inputs(), PathInputs(makePaths...)...), nil
}

// actionFile は、action のディレクトリ dir の定義ファイル（action.yaml か action.yml）の path を返します。
func actionFile(repo, dir string) (string, error) {
	for _, name := range []string{"action.yaml", "action.yml"} {
		p := path.Join(dir, name)
		if _, err := fs.Stat(os.DirFS(repo), p); err == nil {
			return p, nil
		}
	}
	return "", xerrors.Wrapf(ErrCoverage, "%s に action.yaml も action.yml もありません", dir)
}

// GlobInput は、glob p が当たりうるファイルを覆う入力を返します。glob の記号を含む最初の segment より前のディレクトリが
// あればその木（同じ glob でも覆える）を、記号を含まなければ p のファイルを返す。直下のファイルに当てる glob は、木を求めるとリポジトリの全体に
// なるので、glob そのものを入力にする（[InputGlob]）。
func GlobInput(p string) Input {
	segs := strings.Split(p, "/")
	i := slices.IndexFunc(segs, func(s string) bool { return strings.ContainsAny(s, "*?[") })
	switch {
	case i < 0:
		return PathInput(p)
	case i > 0:
		in := PathInput(strings.Join(segs[:i], "/") + "/")
		in.Glob = p
		return in
	}
	return Input{Name: p, Kind: InputGlob, Target: p}
}

// GoToolInputs は、RUN_SCRIPT が build する Go の道具の入力を返します。dir は道具の置き場（scripts からの相対の
// <区分>/<道具>。lib/tooldir）。道具の package と、それが import しうる scripts/lib の全体と、module の宣言を返す。lib の全体は、
// [CheckInputs] が、道具が実際に import する package に替えることがある。
func GoToolInputs(dir string) []Input {
	return PathInputs("scripts/"+dir+"/", "scripts/lib/", "scripts/go.mod", "scripts/go.sum")
}

// CheckInputs は、検査か部分 name の workflow が走らせる検査の [RunInputs] と、道具が読む tool を合わせて返します。make の定義を
// 絞る検査（[Decl.MkNarrowed]）では、使う定義が paths に在ることを job-tools-lint が確かめるので、定義の全体を求めない。
func CheckInputs(repo string, decl Decl, name string, tool ...Input) ([]Input, error) {
	paths, workflow, ok := decl.Unit(name)
	if !ok {
		return nil, xerrors.Wrapf(ErrCoverage, "%s に検査 %s がありません", File, name)
	}
	run, err := RunInputs(repo, workflow)
	if err != nil {
		return nil, err
	}
	if slices.Contains(mkNarrowed, name) {
		run = slices.DeleteFunc(run, func(in Input) bool { return in == PathInput(mkTree) })
	}
	tool, err = importedLibs(repo, paths, tool)
	if err != nil {
		return nil, err
	}
	return slices.Concat(run, tool), nil
}

// libTree は、どの道具も import しうる package の置き場です。
const libTree = "scripts/lib"

// importedLibs は、入力 inputs の scripts/lib の全体を、paths がそれを覆わなければ、inputs の道具（scripts/<区分>/<道具>/）が
// 直接・間接に import する scripts の package に替えて返します。
func importedLibs(repo string, paths []string, inputs []Input) ([]Input, error) {
	lib := PathInput(libTree + "/")
	if !slices.Contains(inputs, lib) || Covered(paths, lib) {
		return inputs, nil
	}
	var tools []string
	for _, in := range inputs {
		if in.Kind == InputTree && strings.Count(in.Target, "/") == 2 && strings.HasPrefix(in.Target, "scripts/") && !under(in.Target, libTree) {
			tools = append(tools, in.Target)
		}
	}
	deps, err := goimports.Closure(repo, tools)
	if err != nil {
		return nil, xerrors.Join(ErrCoverage, err)
	}
	out := slices.DeleteFunc(slices.Clone(inputs), func(in Input) bool { return in == lib })
	for _, d := range deps {
		out = append(out, PathInput(d+"/"))
	}
	return out, nil
}

// ReadDecl は、リポジトリ repo の宣言を読みます。
func ReadDecl(repo string) (Decl, error) {
	raw, err := os.ReadFile(filepath.Clean(filepath.Join(repo, filepath.FromSlash(File))))
	if err != nil {
		return Decl{}, xerrors.Wrapf(ErrDecl, fileErrFormat, File, err)
	}
	return Parse(raw)
}

// CheckCoverage は、リポジトリ repo の宣言を読み、検査か部分 name の paths が、workflow の [RunInputs] と tool を覆うことを
// 確かめます。覆わない入力があれば、それを名指す ErrCoverage を返す。各検査の workflow は paths に当たる変更でだけ起動するので、
// 読む入力を覆わない paths では、判定を変える変更で検査が走らない（ADR-0603 決定17）。各道具の check がこれを呼び、
// 読む入力の定義を読む側の隣に置く。
func CheckCoverage(repo, name string, tool ...Input) error {
	decl, err := ReadDecl(repo)
	if err != nil {
		return err
	}
	// paths が空の検査は常に走るので、workflow を読むまでもなく覆う。検査が宣言に無いことは CheckInputs が落とす。
	if paths, _, ok := decl.Unit(name); ok && len(paths) == 0 {
		return nil
	}
	inputs, err := CheckInputs(repo, decl, name, tool...)
	if err != nil {
		return err
	}
	return CoverageError(decl, name, inputs)
}

// AlwaysRunCheck は、paths を空にして常に走らせる検査1つと、その理由です。
type AlwaysRunCheck struct {
	Name   string
	Reason string
}

// AlwaysRun は、paths を空にして常に走らせる検査です。paths の glob では、読む入力を覆えないか、覆っても省ける変更が
// 無い。
var AlwaysRun = []AlwaysRunCheck{
	{Name: "actions-lint", Reason: "required-check-lint が、宣言の glob を追跡しているファイルの全体と照らす。どこの削除と改名でも判定が変わる"},
	// doc-pair:replace-begin
	{Name: "md-lint", Reason: "plan-ref-lint・doc-router-lint・doc-link-lint・doc-pair-lint・skill-lint が、追跡しているファイルの全体の中身と在否を読む"},
	// doc-pair:replace-with
	// = {Name: "md-lint", Reason: "plan-ref-lint・doc-router-lint・doc-link-lint・skill-lint が、追跡しているファイルの全体の中身と在否を読む"},
	// doc-pair:replace-end
	{Name: "hygiene", Reason: "typos と editorconfig-checker が、追跡しているファイルの全体を走査する"},
	{Name: "commitlint", Reason: "入力が木のファイルではなく、範囲の commit message である。線への push でも走らない"},
	{Name: "secret-scan", Reason: "範囲の全 commit の全ファイルを走査する。gate の差分は正味なので、途中の commit で足して消した秘密はどの paths にも現れない"},
	{Name: "trivy-secret", Reason: "秘密の走査が、拡張子を問わず木の全体を読む"},
	{Name: "starting-tree-check", Reason: "完成の木から作った木を、追跡しているファイルの全体で一覧と照らす。どこの追加・削除・変更でも、作れるかと残るべきものが変わる"},
	// remover:begin
	{Name: "sample-remove-check", Reason: "サンプルの印は中身で決まり、どのファイルにも置ける。取り除いた後の git grep も木の全体を読む"},
	// remover:end
	{Name: "promotion-compat", Reason: "読む場所をデプロイブランチの先頭のコードが決め、先頭は Pull Request と無関係に動く"},
	{Name: "trivy-release-gate", Reason: "bases が deploy なので、線宛ての gate では paths より先に外れる。デプロイブランチでは deploy-gate が無条件に呼ぶ"},
	// sonarcloud:begin
	{Name: "sonarcloud", Reason: "走査は docs と Markdown を除く木の全体（テストの *_test.go と *.tftest.hcl も別に取り込む）で、否定の glob が無いので、省けるのは docs と直下の Markdown だけの変更に限られる"},
	// sonarcloud:end
}

// Units は、paths を自分で持つ単位（部分を持たない検査と、部分）を宣言の順に返します。部分を持つ検査の paths は部分から
// 導くので、ここに含めない。
func (d Decl) Units() []Part {
	var out []Part
	for _, c := range d.Checks {
		if len(c.Parts) == 0 {
			out = append(out, Part{Name: c.Name, Paths: c.Paths})
			continue
		}
		out = append(out, c.Parts...)
	}
	return out
}

// AlwaysRunFindings は、paths が空の検査がすべて [AlwaysRun] に理由を持ち、AlwaysRun の検査がすべて宣言に在って paths が
// 空であることを確かめ、外れるものを文で返します。理由の無い空の paths は、関係の無い変更でも検査を呼び続け、AlwaysRun に
// 在るのに paths を持つ検査は、読む入力を覆えないまま絞られている。
func AlwaysRunFindings(decl Decl) []string {
	return alwaysRunFindings(decl, AlwaysRun)
}

// alwaysRunFindings は、[AlwaysRunFindings] を一覧 list に対して行います。理由が空の項目も落とす。
func alwaysRunFindings(decl Decl, list []AlwaysRunCheck) []string {
	reasons := make(map[string]string, len(list))
	for _, a := range list {
		reasons[a.Name] = a.Reason
	}
	var out []string
	declared := map[string]bool{}
	selected := map[string]bool{}
	for _, c := range decl.Checks {
		selected[c.Name] = c.Select != ""
	}
	for _, u := range decl.Units() {
		declared[u.Name] = true
		reason, listed := reasons[u.Name]
		if listed && strings.TrimSpace(reason) == "" {
			out = append(out, fmt.Sprintf("checksdecl.AlwaysRun の検査 %s の理由が空です", u.Name))
		}
		switch {
		case selected[u.Name] && listed:
			out = append(out, fmt.Sprintf("検査 %s は select で選ぶ検査です。checksdecl.AlwaysRun から外してください", u.Name))
		case selected[u.Name]:
		case len(u.Paths) == 0 && !listed:
			out = append(out, fmt.Sprintf("検査 %s の paths が空です。読む入力を paths に書くか、常に走らせる理由を checksdecl.AlwaysRun に書いてください", u.Name))
		case len(u.Paths) > 0 && listed:
			out = append(out, fmt.Sprintf("検査 %s は常に走らせる検査です（%s）。paths を空にしてください", u.Name, reason))
		}
	}
	for _, a := range list {
		if !declared[a.Name] {
			out = append(out, fmt.Sprintf("checksdecl.AlwaysRun の検査 %s が %s にありません", a.Name, File))
		}
	}
	return out
}
