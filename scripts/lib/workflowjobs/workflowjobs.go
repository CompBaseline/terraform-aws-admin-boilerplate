// Package workflowjobs は、workflow のファイルから、GitHub の job の一覧に載る名前を決めます。
package workflowjobs

import (
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"scripts/lib/commentjob"
	"scripts/lib/xerrors"
)

// ErrJobs は、workflow から job の名前を決められないこと。
var ErrJobs = xerrors.New("workflow の job の名前を決められません")

// Read は、リポジトリ直下からの位置 p のファイルを読む。
type Read func(p string) ([]byte, error)

const (
	workflowsDir  = ".github/workflows"
	pathErrFormat = "%s: %v"
)

type workflowJobs struct {
	// commentOnly は、結果を Pull Request へ書くだけの job（[commentjob.Is]）の id の集合。
	commentOnly map[string]bool

	Jobs map[string]workflowJob `yaml:"jobs"`
}

type workflowJob struct {
	Uses     string `yaml:"uses"`
	Name     string `yaml:"name"`
	Strategy *struct {
		Matrix yaml.Node `yaml:"matrix"`
	} `yaml:"strategy"`
}

func (j workflowJob) names(p, id string) ([]string, error) {
	if j.Strategy == nil {
		return jobNames(p, id, j.Name, nil)
	}
	return jobNames(p, id, j.Name, &j.Strategy.Matrix)
}

var matrixExpr = regexp.MustCompile(`\$\{\{\s*(?:matrix\.([A-Za-z0-9_-]+)|(strategy\.job-total))\s*\}\}`)

// jobNames は、job id の、GitHub が付ける名前を返す。matrix を持たなければ1つで、名前（無ければ id）。matrix を
// 持てば、展開ごとに1つで、名前の中の `${{ matrix.<キー> }}` と `${{ strategy.job-total }}` を値で置き換えたもの
// （名前が無ければ `<id> (<値>, ...)`）。matrix は、キーごとに字面の列を持つ map に限る。include・exclude・式の
// matrix、置き換えられない式を持つ名前、展開して重なる名前は ErrJobs（決めずに通すと、展開の欠けを見落とす）。
func jobNames(p, id, name string, m *yaml.Node) ([]string, error) {
	if m == nil || m.IsZero() {
		return plainJobName(p, id, name)
	}
	if m.Kind != yaml.MappingNode || len(m.Content) == 0 {
		return nil, xerrors.Wrapf(ErrJobs, "%s の %s の matrix は、キーごとの列を持つ map ではありません", p, id)
	}
	keys, values, err := matrixValues(p, id, m)
	if err != nil {
		return nil, err
	}

	combos := matrixCombos(keys, values)
	total := strconv.Itoa(len(combos))
	out := make([]string, 0, len(combos))
	seen := map[string]bool{}
	for _, c := range combos {
		got, err := expandJobName(p, id, name, keys, c, total)
		if err != nil {
			return nil, err
		}
		if seen[got] {
			return nil, xerrors.Wrapf(ErrJobs, "%s の %s の展開した名前 %q が重なります", p, id, got)
		}
		seen[got] = true
		out = append(out, got)
	}

	return out, nil
}

func plainJobName(p, id, name string) ([]string, error) {
	if strings.Contains(name, "${{") {
		return nil, xerrors.Wrapf(ErrJobs, "%s の %s の名前 %q の式を決められません（matrix を持たない job の名前に式は使えません）", p, id, name)
	}
	if name == "" {
		name = id
	}

	return []string{name}, nil
}

// matrixValues は、matrix の map の node（m）のキーを書かれた順に、キーごとの値の字面の列とともに返す。include・exclude、
// 空か列でない値、整数か文字列の字面でない値は ErrJobs。
func matrixValues(p, id string, m *yaml.Node) ([]string, map[string][]string, error) {
	var keys []string
	values := map[string][]string{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, val := m.Content[i].Value, m.Content[i+1]
		if key == "include" || key == "exclude" || val.Kind != yaml.SequenceNode || len(val.Content) == 0 {
			return nil, nil, xerrors.Wrapf(ErrJobs, "%s の %s の matrix の %s から展開を決められません", p, id, key)
		}
		for _, v := range val.Content {
			// 小数や真偽値は、名前での表し方が YAML の字面と変わりうる。
			if v.Kind != yaml.ScalarNode || (v.Tag != "!!int" && v.Tag != "!!str") || strings.Contains(v.Value, "${{") {
				return nil, nil, xerrors.Wrapf(ErrJobs, "%s の %s の matrix の %s に、整数か文字列の字面でない値 %q があります", p, id, key, v.Value)
			}
			values[key] = append(values[key], v.Value)
		}
		keys = append(keys, key)
	}

	return keys, values, nil
}

// matrixCombos は、keys の順に values の値を組み合わせた展開を、前のキーほど外側に回して返す。
func matrixCombos(keys []string, values map[string][]string) [][]string {
	combos := [][]string{{}}
	for _, k := range keys {
		var next [][]string
		for _, c := range combos {
			for _, v := range values[k] {
				next = append(next, append(slices.Clone(c), v))
			}
		}
		combos = next
	}

	return combos
}

// expandJobName は、展開 c（keys の順の値）の job の名前を返す。名前が無ければ `<id> (<値>, ...)`、在れば
// `${{ matrix.<キー> }}` を値に、`${{ strategy.job-total }}` を展開の数 total に置き換えたもの。matrix に無いキーを
// 指す式と、置き換えられない式は ErrJobs。
func expandJobName(p, id, name string, keys, c []string, total string) (string, error) {
	if name == "" {
		return id + " (" + strings.Join(c, ", ") + ")", nil
	}
	var bad error
	got := matrixExpr.ReplaceAllStringFunc(name, func(e string) string {
		sub := matrixExpr.FindStringSubmatch(e)
		if sub[2] != "" {
			return total
		}
		i := slices.Index(keys, sub[1])
		if i < 0 {
			bad = xerrors.Wrapf(ErrJobs, "%s の %s の名前が matrix に無いキー %s を指します", p, id, sub[1])

			return e
		}

		return c[i]
	})
	if bad != nil {
		return "", bad
	}
	if strings.Contains(got, "${{") {
		return "", xerrors.Wrapf(ErrJobs, "%s の %s の名前 %q の式を決められません（使えるのは ${{ matrix.<キー> }} と ${{ strategy.job-total }} だけです）", p, id, name)
	}

	return got, nil
}

func readJobs(read Read, p string) (workflowJobs, error) {
	raw, err := read(p)
	if err != nil {
		return workflowJobs{}, xerrors.Wrapf(ErrJobs, pathErrFormat, p, err)
	}
	src, err := commentjob.Read(p, string(raw))
	if err != nil {
		return workflowJobs{}, xerrors.Wrapf(ErrJobs, pathErrFormat, p, err)
	}
	w := workflowJobs{commentOnly: map[string]bool{}}
	if err := src.Root.Decode(&w); err != nil {
		return workflowJobs{}, xerrors.Wrapf(ErrJobs, pathErrFormat, p, err)
	}
	for _, j := range src.Jobs {
		w.commentOnly[j.ID] = commentjob.Is(src, j)
	}
	if len(w.Jobs) == 0 {
		return workflowJobs{}, xerrors.Wrapf(ErrJobs, "%s に job がありません", p)
	}

	return w, nil
}

// Called は、workflow p の job id が呼ぶ、リポジトリの中の workflow の位置を返す。job が無いか、リポジトリの中の
// workflow を呼ばなければ ErrJobs。
func Called(read Read, p, id string) (string, error) {
	w, err := readJobs(read, p)
	if err != nil {
		return "", err
	}
	j, ok := w.Jobs[id]
	if !ok {
		return "", xerrors.Wrapf(ErrJobs, "%s に job %s がありません", p, id)
	}
	return calledPath(p, id, j.Uses)
}

func calledPath(p, id, uses string) (string, error) {
	called, ok := strings.CutPrefix(uses, "./")
	if !ok || path.Dir(called) != workflowsDir {
		return "", xerrors.Wrapf(ErrJobs, "%s の %s がリポジトリの中の workflow を呼びません（%q）", p, id, uses)
	}
	return called, nil
}

// Renamed は、workflow p の job のうち、name か strategy を持つものの id を辞書順で返す。どちらも持たない job だけが、
// GitHub の一覧に id のまま載る。
func Renamed(read Read, p string) ([]string, error) {
	w, err := readJobs(read, p)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range slices.Sorted(maps.Keys(w.Jobs)) {
		if j := w.Jobs[id]; j.Name != "" || j.Strategy != nil {
			out = append(out, id)
		}
	}
	return out, nil
}

// Job は、run の job の一覧に載る job。
type Job struct {
	Name string
	// CommentOnly は、結果を Pull Request へ書くだけの job（[commentjob.Is]）かどうか。Pull Request の外の run では必ず
	// 飛ぶので、飛んでも検査は欠けない。
	CommentOnly bool
}

// Jobs は、workflow p の job を名前の辞書順で返す。別の workflow を呼ぶ job は、呼ばれる job まで `<呼び出し> / <job>` に
// 展開する。job が無い、呼び出しが strategy を持つ、名前を決められない、2つの job が同じ名前になる、呼び出しが
// 輪になる、は ErrJobs。
func Jobs(read Read, p string) ([]Job, error) {
	var r Rows
	if err := r.add(read, p, ""); err != nil {
		return nil, err
	}
	names, err := sortedUnique(p, slices.Concat(r.Checks, r.Comments))
	if err != nil {
		return nil, err
	}
	out := make([]Job, 0, len(names))
	for _, n := range names {
		out = append(out, Job{Name: n, CommentOnly: slices.Contains(r.Comments, n)})
	}
	return out, nil
}

// sortedUnique が同じ名前を ErrJobs にするのは、1つの job の結果を2つに数えないため。
func sortedUnique(p string, names []string) ([]string, error) {
	slices.Sort(names)
	for i := 1; i < len(names); i++ {
		if names[i] == names[i-1] {
			return nil, xerrors.Wrapf(ErrJobs, "%s の2つの job が同じ名前 %q になります", p, names[i])
		}
	}
	return names, nil
}

// Rows は、呼び出しの job 1つが、run の job の一覧に持つ行の名前。
type Rows struct {
	// Call は、呼び出しの job の名前。呼び出しが skip すると、この名前の行だけが載る。
	Call string
	// Checks は、呼び出しの下で走る job の名前（`<呼び出し> / <job>`。入れ子なら続ける）を辞書順に並べたもの。
	Checks []string
	// Comments は、Checks に入れない、結果を Pull Request へ書くだけの job の名前。
	Comments []string
}

// Owns は、一覧の行の名前 name が、この呼び出しのものかを返す。
func (r Rows) Owns(name string) bool {
	return name == r.Call || strings.HasPrefix(name, r.Call+separator)
}

// separator は、GitHub が呼び出しの job の名前と呼ばれた job の名前の間に置く字面。
const separator = " / "

// CallRows は、workflow p の呼び出しの job id が持つ行を、呼ばれる workflow を入れ子までたどって返す。呼び出しが
// strategy を持つ、Checks が0件になる、名前を決められない、呼び出しが輪になる、は ErrJobs。
func CallRows(read Read, p, id string) (Rows, error) {
	w, err := readJobs(read, p)
	if err != nil {
		return Rows{}, err
	}
	j, ok := w.Jobs[id]
	if !ok {
		return Rows{}, xerrors.Wrapf(ErrJobs, "%s に job %s がありません", p, id)
	}
	call, err := callName(p, id, j)
	if err != nil {
		return Rows{}, err
	}
	rows := Rows{Call: call}
	called, err := calledPath(p, id, j.Uses)
	if err != nil {
		return Rows{}, err
	}
	if err := rows.add(read, called, call+separator); err != nil {
		return Rows{}, err
	}
	if len(rows.Checks) == 0 {
		return Rows{}, xerrors.Wrapf(ErrJobs, "%s の %s の呼び出しの下に、検査の job がありません", p, id)
	}
	if _, err := sortedUnique(p, slices.Concat(rows.Checks, rows.Comments)); err != nil {
		return Rows{}, err
	}
	slices.Sort(rows.Checks)
	slices.Sort(rows.Comments)
	return rows, nil
}

func callName(p, id string, j workflowJob) (string, error) {
	if j.Strategy != nil {
		return "", xerrors.Wrapf(ErrJobs, "%s の呼び出しの job %s が strategy を持ちます", p, id)
	}
	names, err := j.names(p, id)
	if err != nil {
		return "", err
	}
	return names[0], nil
}

// add は、workflow p の job を、呼び出しを入れ子までたどって、接頭辞 prefix で r に足す。callers は、p に至る呼び出し元の
// workflow。
func (r *Rows) add(read Read, p, prefix string, callers ...string) error {
	if slices.Contains(callers, p) {
		return xerrors.Wrapf(ErrJobs, "%s の呼び出しが輪になっています", p)
	}
	w, err := readJobs(read, p)
	if err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(w.Jobs)) {
		j := w.Jobs[id]
		if j.Uses != "" {
			if err := r.addCall(read, p, id, j, prefix, callers...); err != nil {
				return err
			}
			continue
		}
		names, err := j.names(p, id)
		if err != nil {
			return err
		}
		to := &r.Checks
		if w.commentOnly[id] {
			to = &r.Comments
		}
		for _, n := range names {
			*to = append(*to, prefix+n)
		}
	}
	return nil
}

func (r *Rows) addCall(read Read, p, id string, j workflowJob, prefix string, callers ...string) error {
	name, err := callName(p, id, j)
	if err != nil {
		return err
	}
	called, err := calledPath(p, id, j.Uses)
	if err != nil {
		return err
	}
	return r.add(read, called, prefix+name+separator, append(slices.Clone(callers), p)...)
}
