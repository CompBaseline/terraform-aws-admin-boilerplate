package commentjob

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"scripts/lib/fakeexec"
)

type quietRun struct {
	pr, markers, statuses, files string
	bodies                       string // gh が書き出すコメントの本文
	ghExit                       string // gh の終了コード。空なら 0
	outputDir                    bool   // GITHUB_OUTPUT に、書けないディレクトリを渡すか
	unset                        bool   // 入力の環境変数を1つも渡さないか
	grepExit                     string // 空でなければ、印を探す grep が、読まずに返す終了コード
}

type actionStep struct {
	ID    string            `yaml:"id"`
	Shell string            `yaml:"shell"`
	Run   string            `yaml:"run"`
	Env   map[string]string `yaml:"env"`
}

type quietActionFile struct {
	Outputs map[string]struct {
		Value string `yaml:"value"`
	} `yaml:"outputs"`
	Runs struct {
		Steps []actionStep `yaml:"steps"`
	} `yaml:"runs"`
}

func readQuietAction(t *testing.T) (quietActionFile, actionStep) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(QuietAction), "action.yaml"))
	require.NoError(t, err)
	var a quietActionFile
	require.NoError(t, yaml.Unmarshal(src, &a))
	require.Len(t, a.Runs.Steps, 1)
	return a, a.Runs.Steps[0]
}

func runQuiet(t *testing.T, r quietRun) (output, stdout, calls string) {
	t.Helper()
	_, step := readQuietAction(t)
	dir := t.TempDir()
	bin, outf, logf := filepath.Join(dir, "bin"), filepath.Join(dir, "output"), filepath.Join(dir, "log")
	require.NoError(t, os.Mkdir(bin, 0o755))
	for f, body := range map[string]string{"a.md": "x\n", "b.md": "x\n", "c.md": "x\n", "empty.md": "", "bodies": r.bodies} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600))
	}
	if r.outputDir {
		outf = dir
	} else {
		require.NoError(t, os.WriteFile(outf, nil, 0o600))
	}
	record := "#!/bin/bash\n{ printf '%s' \"${0##*/}\"; printf ' [%s]' \"$@\"; echo; } >> \"$LOG\"\n"
	fakeexec.Write(t, filepath.Join(bin, "timeout"), record+"shift 2; exec \"$@\"\n", 0o755)
	fakeexec.Write(t, filepath.Join(bin, "gh"), record+"[ \"$GH_TOKEN\" = token ] || exit 4\ncat \"$BODIES\"\nexit ${GH_EXIT:-0}\n", 0o755)
	if r.grepExit != "" {
		grep, err := exec.LookPath("grep")
		require.NoError(t, err)
		fakeexec.Write(t, filepath.Join(bin, "grep"), "#!/bin/bash\n[ \"$1\" = -F ] && exit "+r.grepExit+"\nexec "+grep+" \"$@\"\n", 0o755)
	}

	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", step.Run)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "LOG=" + logf, "GITHUB_OUTPUT=" + outf, "BODIES=" + filepath.Join(dir, "bodies"), "GH_EXIT=" + r.ghExit}
	if !r.unset {
		cmd.Env = append(cmd.Env, "GH_TOKEN=token", "REPOSITORY=o/r", "PR_NUMBER="+r.pr, "MARKERS="+r.markers, "STATUSES="+r.statuses, "BODY_FILES="+r.files)
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	log, _ := os.ReadFile(logf)
	if r.outputDir {
		return "", string(out), string(log)
	}
	got, err := os.ReadFile(outf)
	require.NoError(t, err)
	return string(got), string(out), string(log)
}

func quietRunOf(change func(*quietRun)) quietRun {
	r := quietRun{pr: "7", markers: "<!-- a -->\n<!-- b -->\n", statuses: "success\nsuccess\n", files: "a.md\nb.md\n", bodies: "LGTM\n\n"}
	if change != nil {
		change(&r)
	}
	return r
}

func TestQuietAction_配線(t *testing.T) {
	t.Parallel()

	t.Run("入力とイベントを、本文が読む環境変数へ渡し、step の出力をそのまま返す", func(t *testing.T) {
		t.Parallel()
		a, step := readQuietAction(t)
		assert.Equal(t, map[string]string{
			"GH_TOKEN":   "${{ inputs.github-token }}",
			"REPOSITORY": "${{ github.repository }}",
			"PR_NUMBER":  "${{ github.event.pull_request.number }}",
			"MARKERS":    "${{ inputs.markers }}",
			"STATUSES":   "${{ inputs.statuses }}",
			"BODY_FILES": "${{ inputs.body-files }}",
		}, step.Env)
		assert.Equal(t, "bash", step.Shell)
		require.Len(t, a.Outputs, 1)
		assert.Equal(t, "${{ steps."+step.ID+".outputs.quiet }}", a.Outputs["quiet"].Value)
	})

	t.Run("gh に --paginate を、timeout に期限を、それぞれ別の引数で渡す", func(t *testing.T) {
		t.Parallel()
		_, _, calls := runQuiet(t, quietRunOf(nil))
		gh := `[api] [--paginate] [--jq] [if type == "array" then .[] | .body // "" else error("not a list") end] [repos/o/r/issues/7/comments?per_page=100]` + "\n"
		assert.Equal(t, "timeout [--kill-after=5] [20] [gh] "+gh+"gh "+gh, calls)
	})
}

func TestQuietAction_書くことが無い(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*quietRun){
		"関係の無いコメントだけが在る": nil,
		"コメントが1つも無い":     func(r *quietRun) { r.bodies = "" },
		"印が1つ":           func(r *quietRun) { r.markers, r.statuses, r.files = "<!-- a -->\n", "success\n", "a.md\n" },
		"本文が0バイト":        func(r *quietRun) { r.files = "a.md\nempty.md\n" },
		"印を正規表現として読めば当たるコメントが在る": func(r *quietRun) { r.markers, r.bodies = "<!-- a. -->\n<!-- b -->\n", "<!-- ab -->\n" },
		"印の間に空白だけの行が在る":          func(r *quietRun) { r.markers = "<!-- a -->\n \t \n<!-- b -->\n" },
	} {
		t.Run(name+"なら、quiet=true を出す", func(t *testing.T) {
			t.Parallel()
			out, stdout, _ := runQuiet(t, quietRunOf(change))
			assert.Equal(t, "quiet=true\n", out, stdout)
		})
	}

	t.Run("GITHUB_OUTPUT へ書けなくても、成功で終わる", func(t *testing.T) {
		t.Parallel()
		_, stdout, _ := runQuiet(t, quietRunOf(func(r *quietRun) { r.outputDir = true }))
		assert.Contains(t, stdout, "nothing to post")
	})
}

func TestQuietAction_書くことが在るか確かめられない(t *testing.T) {
	t.Parallel()
	const earlier, number = "an earlier comment exists", "differ in number"
	for name, c := range map[string]struct {
		change func(*quietRun)
		want   string
	}{
		"1つ目の印のコメントが、ほかのコメントより前に在る": {func(r *quietRun) { r.bodies = "<!-- a -->\nred\nLGTM\n" }, earlier},
		"2つ目の印のコメントが、ほかのコメントより後に在る": {func(r *quietRun) { r.bodies = "LGTM\n<!-- b -->\nred\n" }, earlier},
		"両方の印のコメントが在る":              {func(r *quietRun) { r.bodies = "<!-- a -->\n<!-- b -->\n" }, earlier},
		"印がコメントの途中に在る":              {func(r *quietRun) { r.bodies = "see <!-- a --> here\n" }, earlier},
		"3つ目の印のコメントだけが在る": {func(r *quietRun) {
			r.markers, r.statuses, r.files = r.markers+"<!-- c -->\n", r.statuses+"success\n", r.files+"c.md\n"
			r.bodies = "<!-- c -->\nred\n"
		}, earlier},
		"印の行末が CRLF で、そのコメントが在る": {func(r *quietRun) { r.markers, r.bodies = "<!-- a -->\r\n<!-- b -->\r\n", "<!-- a -->\nred\n" }, earlier},
		"1つ目の判定が success でない":    {func(r *quietRun) { r.statuses = "findings\nsuccess\n" }, "a status is 'findings'"},
		"2つ目の判定が success でない":    {func(r *quietRun) { r.statuses = "success\nfindings\n" }, "a status is 'findings'"},
		"判定が大文字の SUCCESS":        {func(r *quietRun) { r.statuses = "success\nSUCCESS\n" }, "a status is 'SUCCESS'"},
		"判定が先頭だけ大文字の Success":    {func(r *quietRun) { r.statuses = "Success\nsuccess\n" }, "a status is 'Success'"},
		"判定の後ろに空白が在る":            {func(r *quietRun) { r.statuses = "success \nsuccess\n" }, "a status is 'success '"},
		"判定の後ろに CR が在る":          {func(r *quietRun) { r.statuses = "success\nsuccess\r\n" }, "a status is 'success\r'"},
		"判定の1つが空":                {func(r *quietRun) { r.statuses = "\nsuccess\n" }, number},
		"判定がすべて空":                {func(r *quietRun) { r.statuses = "\n\n" }, number},
		"判定が印より多い":               {func(r *quietRun) { r.statuses += "success\n" }, number},
		"本文の file が印より少ない":       {func(r *quietRun) { r.files = "a.md\n" }, number},
		"本文の file が印より多い":        {func(r *quietRun) { r.files += "c.md\n" }, number},
		"1つ目の本文の file が無い":       {func(r *quietRun) { r.files = "none.md\nb.md\n" }, "none.md does not exist"},
		"2つ目の本文の file が無い":       {func(r *quietRun) { r.files = "a.md\nnone.md\n" }, "none.md does not exist"},
		"本文の file がディレクトリ":       {func(r *quietRun) { r.files = "a.md\nbin\n" }, "bin does not exist"},
		"印を渡さない":                 {func(r *quietRun) { r.markers, r.statuses, r.files = "", "", "" }, "no marker was given"},
		"Pull Request でない":       {func(r *quietRun) { r.pr = "" }, "not a pull request"},
		"環境変数が1つも無い":             {func(r *quietRun) { r.unset = true }, "not a pull request"},
		"印を探す grep に本文を渡し切れない":   {func(r *quietRun) { r.bodies, r.grepExit = strings.Repeat("LGTM\n", 200000), "1" }, earlier},
		"印を探せない":                 {func(r *quietRun) { r.grepExit = "2" }, earlier},
		"gh が、途中まで書き出して失敗する":     {func(r *quietRun) { r.ghExit = "1" }, "the comments could not be read"},
		"timeout が期限切れの 124 を返す": {func(r *quietRun) { r.ghExit = "124" }, "the comments could not be read"},
	} {
		t.Run(name+"なら、成功で終わり、GITHUB_OUTPUT に何も書かない", func(t *testing.T) {
			t.Parallel()
			out, stdout, _ := runQuiet(t, quietRunOf(c.change))
			assert.Empty(t, out)
			assert.Contains(t, stdout, c.want)
		})
	}
}
