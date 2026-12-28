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

// quietRun は、[QuietAction] の本文を走らせる環境。gh は、置き換えたコマンドの本体。
type quietRun struct {
	pr, markers, statuses, files string
	gh                           string
}

// runQuiet は、[QuietAction] の action.yaml の本文を、gh と timeout を置き換えて走らせ、GITHUB_OUTPUT の中身・標準出力・置き換えた
// コマンドの記録を返す。本文が 0 以外で終われば、テストを落とす。
func runQuiet(t *testing.T, r quietRun) (output, stdout, calls string) {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "..", filepath.FromSlash(QuietAction), "action.yaml"))
	require.NoError(t, err)
	var action struct {
		Runs struct {
			Steps []struct {
				Run string            `yaml:"run"`
				Env map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"runs"`
	}
	require.NoError(t, yaml.Unmarshal(src, &action))
	require.Len(t, action.Runs.Steps, 1)
	step := action.Runs.Steps[0]

	dir := t.TempDir()
	bin, outf, logf := filepath.Join(dir, "bin"), filepath.Join(dir, "output"), filepath.Join(dir, "log")
	require.NoError(t, os.Mkdir(bin, 0o755))
	for _, f := range []string{"a.md", "b.md"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o600))
	}
	require.NoError(t, os.WriteFile(outf, nil, 0o600))
	fakeexec.Write(t, filepath.Join(bin, "timeout"), "#!/bin/bash\necho \"timeout $*\" >> \"$LOG\"; shift 2; exec \"$@\"\n", 0o755)
	fakeexec.Write(t, filepath.Join(bin, "gh"), "#!/bin/bash\n"+r.gh+"\n", 0o755)

	env := map[string]string{"GH_TOKEN": "x", "REPOSITORY": "o/r", "PR_NUMBER": r.pr, "MARKERS": r.markers, "STATUSES": r.statuses, "BODY_FILES": r.files}
	cmd := exec.CommandContext(t.Context(), "bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", step.Run)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "LOG="+logf, "GITHUB_OUTPUT="+outf)
	for k := range step.Env {
		require.Contains(t, env, k, "action.yaml の env: を、このテストが渡していない")
		cmd.Env = append(cmd.Env, k+"="+env[k])
	}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	got, err := os.ReadFile(outf)
	require.NoError(t, err)
	log, _ := os.ReadFile(logf)
	return string(got), string(out), string(log)
}

func quietRunOf(comments string) quietRun {
	return quietRun{
		pr: "7", markers: "  <!-- a -->\n  <!-- b -->\n", statuses: "success\nsuccess\n", files: "a.md\nb.md\n",
		gh: "cat <<'JSON'\n" + comments + "\nJSON",
	}
}

func TestQuietAction(t *testing.T) {
	t.Parallel()

	t.Run("判定がすべて success で、本文が在り、前のコメントが無ければ true を出し、一覧を期限を付けて最後の頁まで読む", func(t *testing.T) {
		t.Parallel()
		out, _, calls := runQuiet(t, quietRunOf(`[{"body":"LGTM"},{"body":null}]`))
		assert.Equal(t, "quiet=true\n", out)
		assert.Equal(t, "timeout --kill-after=5 20 gh api --paginate repos/o/r/issues/7/comments?per_page=100\n", calls)
	})

	t.Run("コメントが1つも無ければ true を出す", func(t *testing.T) {
		t.Parallel()
		out, _, _ := runQuiet(t, quietRunOf(`[]`))
		assert.Equal(t, "quiet=true\n", out)
	})

	for name, c := range map[string]struct {
		change func(*quietRun)
		want   string
	}{
		"1つ目の印のコメントが在る":       {func(r *quietRun) { r.gh = quietRunOf(`[{"body":"<!-- a -->\nred"}]`).gh }, "an earlier comment exists"},
		"2つ目の印のコメントが在る":       {func(r *quietRun) { r.gh = quietRunOf(`[{"body":"<!-- b -->\nred"}]`).gh }, "an earlier comment exists"},
		"印のコメントが2頁目に在る":       {func(r *quietRun) { r.gh = quietRunOf("[{\"body\":\"x\"}]\n[{\"body\":\"<!-- a -->\"}]").gh }, "an earlier comment exists"},
		"人が書いたコメントの途中に印が在る":   {func(r *quietRun) { r.gh = quietRunOf(`[{"body":"see <!-- a -->","user":{"type":"User"}}]`).gh }, "an earlier comment exists"},
		"2つ目の判定が success でない": {func(r *quietRun) { r.statuses = "success\nfindings\n" }, "a status is findings"},
		"判定が大文字の SUCCESS":     {func(r *quietRun) { r.statuses = "success\nSUCCESS\n" }, "a status is SUCCESS"},
		"判定が先頭だけ大文字の Success": {func(r *quietRun) { r.statuses = "Success\nsuccess\n" }, "a status is Success"},
		"判定の1つが空":             {func(r *quietRun) { r.statuses = "success\n\n" }, "a status is empty"},
		"判定がすべて空":             {func(r *quietRun) { r.statuses = "\n\n" }, "a status is empty"},
		"本文の file が1つ無い":      {func(r *quietRun) { r.files = "a.md\nc.md\n" }, "c.md does not exist"},
		"本文の file を1つしか名指さない": {func(r *quietRun) { r.files = "a.md\n" }, "a body file is not named"},
		"印を渡さない":              {func(r *quietRun) { r.markers, r.statuses, r.files = "", "", "" }, "no marker was given"},
		"Pull Request でない":    {func(r *quietRun) { r.pr = "" }, "not a pull request"},
		"API が失敗する":           {func(r *quietRun) { r.gh = "echo '[]'; exit 1" }, "the comments could not be read"},
		"期限で打ち切られる":           {func(r *quietRun) { r.gh = "exit 124" }, "the comments could not be read"},
		"応答が空":                {func(r *quietRun) { r.gh = "true" }, "the comments could not be parsed"},
		"応答が一覧でない":            {func(r *quietRun) { r.gh = `echo '{"message":"x"}'` }, "the comments could not be parsed"},
		"応答が JSON でない":        {func(r *quietRun) { r.gh = "echo '<html>'" }, "the comments could not be parsed"},
	} {
		t.Run(name+"なら、成功で終わり、何も出さない", func(t *testing.T) {
			t.Parallel()
			r := quietRunOf(`[]`)
			c.change(&r)
			out, stdout, _ := runQuiet(t, r)
			assert.Empty(t, out)
			assert.True(t, strings.Contains(stdout, c.want), stdout)
		})
	}
}
