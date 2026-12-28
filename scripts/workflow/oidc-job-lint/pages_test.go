package main

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/harden"
	"scripts/lib/yamlnode"
)

const (
	pagesPath = "wf/" + pagesFile
	pagesDecl = `[{"name": "dev-plan"}, {"name": "dev-apply"}, {"name": "github-pages"}]`
)

var pagesNames = []string{pagesEnvironment}

func pagesSource() string {
	sha := "@" + strings.Repeat("ab", 20)
	triple := strings.Join(harden.Render("        uses: bullfrogsec/bullfrog"+sha+" # v1", []string{"        with:", "          egress-policy: block"}), "\n")
	src := strings.ReplaceAll(strings.ReplaceAll(pagesShape, pinnedSHA, sha), pinnedRunner, "ubuntu-26.04")
	return strings.ReplaceAll(src, "    steps:\n", "    steps:\n"+triple+"\n")
}

func pagesMessages(source string) string {
	var b strings.Builder
	for _, f := range checkPages([]string{pagesPath}, map[string]string{pagesPath: source}, pagesNames) {
		b.WriteString(f.Message + "\n")
	}
	return b.String()
}

func Test_checkPages(t *testing.T) {
	t.Parallel()

	t.Run("決めた形なら違反0件", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, pagesMessages(pagesSource()))
	})

	t.Run("コメントは形に数えない", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, pagesMessages("# 説明\n"+pagesSource()))
	})

	const (
		build    = "      - name: Build and check the page\n"
		released = "        run: make portal-released RUNNER_MODE=host\n"
		site     = "        run: make portal-site RUNNER_MODE=host\n"
		checkout = "          persist-credentials: false\n"
		extra    = "      - name: Extra\n        run: echo x\n"
		artifact = "          path: tmp/arch-portal/artifact/artifact.tar\n"
	)
	for name, c := range map[string]struct{ old, new, want string }{
		"起動の追加":                      {"  workflow_dispatch:\n", "  push:\n  workflow_dispatch:\n", ".on.push は置けません"},
		"入力の追加":                      {"    inputs:\n", "    inputs:\n      ref:\n        type: string\n", ".on.workflow_dispatch.inputs.ref は置けません"},
		"入力の既定の変更":                   {"        default: false\n", "        default: true\n", ".publish.default は"},
		"入力の既定を文字列にする":               {"        default: false\n", "        default: 'false'\n", ".publish.default は"},
		"workflow 全体の permissions":   {"permissions: {}\n", "permissions:\n  pages: write\n", ".permissions.pages は置けません"},
		"走っている公開の取り消し":               {"  cancel-in-progress: false\n", "  cancel-in-progress: true\n", ".concurrency.cancel-in-progress は"},
		"workflow の env での上書き":       {"permissions: {}\n", "permissions: {}\nenv:\n  GITHUB_SHA: x\n", ".env は置けません"},
		"job の追加":                    {"jobs:\n", "jobs:\n  other:\n    runs-on: ubuntu-24.04\n    steps:\n" + "      - run: x\n", ".jobs.other は置けません"},
		"job の削除":                    {"  deploy:\n", "  publish:\n", ".jobs.deploy がありません"},
		"build の permissions の追加":    {"      contents: read\n", "      contents: read\n      pages: write\n", ".jobs.build.permissions.pages は置けません"},
		"build の permissions の変更":    {"      contents: read\n", "      contents: write\n", ".jobs.build.permissions.contents は"},
		"build の env での上書き":          {"    timeout-minutes: 45\n", "    timeout-minutes: 45\n    env:\n      GITHUB_SHA: x\n", ".jobs.build.env は置けません"},
		"step の追加":                   {build, extra + build, ".jobs.build.steps の要素は 6 個にしてください（実際: 7）"},
		"検査と upload の間の step":        {"      - name: Upload the preview\n", extra + "      - name: Upload the preview\n", ".jobs.build.steps の要素は"},
		"checkout の ref":             {checkout, checkout + "          ref: other\n", ".with.ref は置けません"},
		"checkout の資格情報":             {checkout, "          persist-credentials: true\n", ".with.persist-credentials は"},
		"2回目の checkout":              {build, "      - uses: actions/checkout@" + strings.Repeat("ab", 20) + "\n" + build, ".jobs.build.steps の要素は"},
		"released の if: の削除":         {"        if: inputs.publish\n" + released, released, ".steps[2].if がありません"},
		"released の if: の変更":         {"        if: inputs.publish\n" + released, "        if: always()\n" + released, ".steps[2].if は"},
		"released の失敗の無視":            {released, released + "        continue-on-error: true\n", ".steps[2].continue-on-error は置けません"},
		"released の失敗を run で無視":      {released, "        run: make portal-released RUNNER_MODE=host || true\n", ".steps[2].run は"},
		"released の GITHUB_SHA の上書き": {"          GH_TOKEN: ${{ github.token }}\n", "          GH_TOKEN: ${{ github.token }}\n          GITHUB_SHA: x\n", ".steps[2].env.GITHUB_SHA は置けません"},
		"site の失敗の無視":                {site, site + "        continue-on-error: true\n", ".steps[3].continue-on-error は置けません"},
		"site の PORTAL_PUBLISH の値":   {"          PORTAL_PUBLISH: ${{ inputs.publish }}\n", "          PORTAL_PUBLISH: true\n", ".steps[3].env.PORTAL_PUBLISH は"},
		"site へ GH_TOKEN を渡す":        {"          PORTAL_PUBLISH: ${{ inputs.publish }}\n", "          PORTAL_PUBLISH: ${{ inputs.publish }}\n          GH_TOKEN: x\n", ".steps[3].env.GH_TOKEN は置けません"},
		"確認用の upload の if: の変更":      {"        if: ${{ !inputs.publish }}\n", "        if: always()\n", ".steps[4].if は"},
		"確認用の artifact を公開の名前にする":    {"          name: portal-preview\n", "          name: github-pages\n", ".steps[4].with.name は"},
		"upload の上書き":                {"          retention-days: 1\n  deploy:", "          retention-days: 1\n          overwrite: true\n  deploy:", ".steps[5].with.overwrite は置けません"},
		"upload のパス":                 {artifact + "          if-no-files-found: error\n          retention-days: 1\n", "          path: tmp\n          if-no-files-found: error\n          retention-days: 1\n", ".steps[5].with.path は"},
		"self-hosted の runner":       {"    runs-on: ubuntu-26.04\n    timeout-minutes: 15\n", "    runs-on: self-hosted\n    timeout-minutes: 15\n", ".jobs.deploy.runs-on は"},
		"deploy の needs の削除":         {"    needs: build\n", "", ".jobs.deploy.needs がありません"},
		"attempt の条件を外す":             {"    if: inputs.publish && github.run_attempt == 1\n", "    if: inputs.publish\n", ".jobs.deploy.if は"},
		"publish の条件を外す":             {"    if: inputs.publish && github.run_attempt == 1\n", "    if: github.run_attempt == 1\n", ".jobs.deploy.if は"},
		"deploy の permissions の追加":   {"      pages: write\n", "      pages: write\n      contents: write\n", ".jobs.deploy.permissions.contents は置けません"},
		"environment の変更":            {"    environment: github-pages\n", "    environment: dev-apply\n", ".jobs.deploy.environment は"},
		"environment の種類の変更":         {"    environment: github-pages\n", "    environment:\n      name: github-pages\n", ".jobs.deploy.environment の値の種類が"},
		"deploy の step の追加":          {"      - name: Deploy to GitHub Pages\n", extra + "      - name: Deploy to GitHub Pages\n", ".jobs.deploy.steps の要素は 1 個にしてください（実際: 2）"},
		"公開の action の差し替え":           {"actions/deploy-pages@", "someone/deploy-pages@", ".jobs.deploy.steps[0].uses は"},
		"公開の action を SHA で指さない":     {"actions/deploy-pages@" + strings.Repeat("ab", 20), "actions/deploy-pages@v5", ".jobs.deploy.steps[0].uses は"},
		"キーの重複":                      {"  group: portal\n", "  group: portal\n  group: portal\n", "使えません"},
	} {
		t.Run(name+"なら違反", func(t *testing.T) {
			t.Parallel()
			src := pagesSource()
			require.Equal(t, 1, strings.Count(src, c.old), "崩す所がちょうど1つ在る")
			assert.Contains(t, pagesMessages(strings.Replace(src, c.old, c.new, 1)), c.want)
		})
	}

	t.Run("step の入れ替えなら違反", func(t *testing.T) {
		t.Parallel()
		src := pagesSource()
		i, j, k := strings.Index(src, "      - name: Match"), strings.Index(src, build), strings.Index(src, "      - name: Upload the preview")
		assert.Contains(t, pagesMessages(src[:i]+src[j:k]+src[i:j]+src[k:]), ".jobs.build.steps[2]")
	})

	t.Run("step の削除なら違反", func(t *testing.T) {
		t.Parallel()
		src := pagesSource()
		i, j := strings.Index(src, "      - name: Match"), strings.Index(src, build)
		assert.Contains(t, pagesMessages(src[:i]+src[j:]), ".jobs.build.steps の要素は 6 個にしてください（実際: 5）")
	})

	t.Run("どちらの job でも、復旧の run: を1行変えるか三つ組を外せば違反", func(t *testing.T) {
		t.Parallel()
		line := harden.RecoveryScript()[0]
		for i, id := range []string{"build", pagesJob} {
			parts := strings.SplitAfter(pagesSource(), line)
			require.Len(t, parts, 3)
			parts[i] = strings.TrimSuffix(parts[i], line) + "echo x"
			assert.Contains(t, pagesMessages(strings.Join(parts, "")), "job "+id+" の先頭の3つの step が")
		}
		assert.Contains(t, pagesMessages(strings.ReplaceAll(pagesShape, pinnedSHA, "@"+strings.Repeat("ab", 20))), "job deploy の先頭の3つの step が")
	})

	t.Run("environment の宣言と workflow の片方だけなら違反", func(t *testing.T) {
		t.Parallel()
		got := checkPages([]string{pagesPath}, map[string]string{pagesPath: pagesSource()}, []string{"dev-apply"})
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Message, "environment github-pages が environments.json にありません")
		got = checkPages(nil, nil, pagesNames)
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Message, "それを使う portal.yaml がありません")
	})

	t.Run("両方無ければ違反0件", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, checkPages([]string{"wf/a.yaml"}, map[string]string{"wf/a.yaml": "jobs:\n"}, []string{"dev-apply"}))
	})

	t.Run("YAML として読めなければ違反", func(t *testing.T) {
		t.Parallel()
		assert.NotEmpty(t, pagesMessages("jobs: [\n"))
	})
}

func Test_run_pages(t *testing.T) {
	t.Parallel()

	lint := func(t *testing.T, workflows map[string]string) (string, error) {
		t.Helper()
		wf, envFile := repoWith(t, workflows, pagesDecl)
		var out strings.Builder
		err := run(wf, envFile, checksOf(envFile), "", noTargets, &out)
		return out.String(), err
	}

	t.Run("OIDC の job が公開の job だけなら、AWS の対象が0件として errNoTarget", func(t *testing.T) {
		t.Parallel()
		out, err := lint(t, map[string]string{pagesFile: pagesSource()})
		require.ErrorIs(t, err, errNoTarget, out)
	})

	t.Run("公開の job の起動の条件だけが違っても落ちる", func(t *testing.T) {
		t.Parallel()
		out, err := lint(t, map[string]string{pagesFile: strings.Replace(pagesSource(), " && github.run_attempt == 1", "", 1)})
		require.ErrorIs(t, err, errViolations)
		assert.Contains(t, out, ".jobs.deploy.if は")
	})

	t.Run("別のファイルの job に deploy と付けても、AWS の job の規則で落ちる", func(t *testing.T) {
		t.Parallel()
		out, err := lint(t, map[string]string{pagesFile: pagesSource(), "other.yaml": pagesSource()})
		require.ErrorIs(t, err, errViolations)
		assert.Contains(t, out, "job deploy: make ci-aws-credentials を1回だけ呼んでください")
		assert.Contains(t, out, "pages: write を置けるのは portal.yaml の job deploy だけです")
	})

	t.Run("portal.yaml の build に id-token を足しても、AWS の job の規則で落ちる", func(t *testing.T) {
		t.Parallel()
		out, err := lint(t, map[string]string{pagesFile: strings.Replace(pagesSource(), "      contents: read\n", "      contents: read\n      id-token: write\n", 1)})
		require.ErrorIs(t, err, errViolations)
		assert.Contains(t, out, "job build: make ci-aws-credentials を1回だけ呼んでください")
	})
}

func noTargets(string) ([]string, error) { return nil, nil }

func Test_isPagesDeploy(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		file, id string
		want     bool
	}{
		"公開の job":       {pagesPath, "deploy", true},
		"同じファイルの別の job": {pagesPath, "build", false},
		"別のファイルの同じ名前":   {"wf/other.yaml", "deploy", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.want, isPagesDeploy(c.file, c.id))
		})
	}
}

func Test_pagesWriteFindings(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want []int
	}{
		"job の permissions":        {"jobs:\n  a:\n    permissions:\n      pages: write\n", []int{4}},
		"workflow 全体の permissions": {"permissions:\n  pages: write\n", []int{2}},
		"引用符":                      {"permissions:\n  \"pages\": 'write'\n", []int{2}},
		"1行の mapping":              {"permissions: {pages: write}\n", []int{1}},
		"逃がした字面":                   {"permissions:\n  pages: \"w\\u0072ite\"\n", []int{2}},
		"キーの逃がした字面":                {"permissions:\n  \"p\\u0061ges\": write\n", []int{2}},
		"permissions の外":           {"env: {pages: write}\n", nil},
		"文字列の中":                    {"run: 'permissions: {pages: write}'\n", nil},
		"read":                     {"permissions:\n  pages: read\n", nil},
		"コメント":                     {"permissions:\n  # pages: write\n  contents: read\n", nil},
		"ほかの権限":                    {"permissions:\n  packages: write\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var lines []int
			for _, f := range pagesWriteFindings("wf/a.yaml", c.src) {
				assert.Contains(t, f.Message, "pages: write を置けるのは")
				lines = append(lines, f.Line)
			}
			assert.Equal(t, c.want, lines)
		})
	}

	for name, src := range map[string]string{
		"壊れた YAML": "jobs: [\n",
		"alias":    "x: &w write\npermissions:\n  pages: *w\n",
	} {
		t.Run(name+" なら、無いと読まずに違反", func(t *testing.T) {
			t.Parallel()
			got := pagesWriteFindings("wf/a.yaml", src)
			require.Len(t, got, 1)
			assert.Contains(t, got[0].Message, "読めません")
		})
	}
}

func Test_pagesWrites(t *testing.T) {
	t.Parallel()

	t.Run("深さによらず、全部の行を返す", func(t *testing.T) {
		t.Parallel()
		doc, _, err := yamlnode.Document("permissions: {pages: write}\njobs:\n  - permissions: {pages: write}\npages: write\n")
		require.NoError(t, err)
		assert.Equal(t, []int{1, 3}, pagesWrites(doc))
	})
}

func Test_pagesWritePairs(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		src  string
		want []int
	}{
		"組の行を返す":         {"contents: read\npages: write\n", []int{2}},
		"mapping でなければ空": {"[pages, write]\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			doc, _, err := yamlnode.Document("permissions:\n  " + strings.ReplaceAll(strings.TrimSpace(c.src), "\n", "\n  ") + "\n")
			require.NoError(t, err)
			_, permissions := yamlnode.Lookup(doc, "permissions")
			var want []int
			for _, l := range c.want {
				want = append(want, l+1)
			}
			assert.Equal(t, want, pagesWritePairs(permissions))
		})
	}
}

func Test_pagesShapeFindings(t *testing.T) {
	t.Parallel()

	t.Run("違いの行を名指す", func(t *testing.T) {
		t.Parallel()
		got := pagesShapeFindings(pagesPath, strings.Replace(pagesSource(), "name: Architecture Portal", "name: X", 1))
		require.Len(t, got, 1)
		assert.Equal(t, 2, got[0].Line)
		assert.Equal(t, pagesPath, got[0].File)
	})

	t.Run("jobs と steps の種類が違っても、読み飛ばさずに違反にする", func(t *testing.T) {
		t.Parallel()
		src := pagesSource()
		head, _, ok := strings.Cut(src, "jobs:\n")
		require.True(t, ok)
		got := pagesShapeFindings(pagesPath, head+"jobs: x\n")
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Message, ".jobs の値の種類が")
		i, j := strings.LastIndex(src, "    steps:\n"), len(src)
		got = pagesShapeFindings(pagesPath, src[:i]+"    steps: x\n"+src[j:])
		require.Len(t, got, 1)
		assert.Contains(t, got[0].Message, ".jobs.deploy.steps の値の種類が")
	})
}

func Test_pagesJobs(t *testing.T) {
	t.Parallel()

	t.Run("書かれた順で返す", func(t *testing.T) {
		t.Parallel()
		doc, _, err := yamlnode.Document("b: 1\na: 2\n")
		require.NoError(t, err)
		assert.Equal(t, []string{"b", "a"}, pagesJobs(doc))
	})

	t.Run("jobs が無ければ空", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, pagesJobs(nil))
	})
}

// nodeDiffs は、YAML を読み、diffNodes が報告した文を集めます。
func nodeDiffs(t *testing.T, want, got string) []string {
	t.Helper()
	w, _, err := yamlnode.Document(want)
	require.NoError(t, err)
	g, _, err := yamlnode.Document(got)
	require.NoError(t, err)
	var out []string
	diffNodes("", w, g, func(_ int, m string) { out = append(out, m) })
	return out
}

func Test_diffNodes(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		want, got string
		diffs     []string
	}{
		"キーの順は問わない":   {"a: 1\nb: [x, y]\n", "b: [x, y]\na: 1\n", nil},
		"並びの順は問う":     {"b: [x, y]\n", "b: [y, x]\n", []string{`.b[0] は "x" にしてください（実際: "y"）`, `.b[1] は "y" にしてください（実際: "x"）`}},
		"種類の違い":       {"a: 1\n", "a: [1]\n", []string{`.a の値の種類が、決めた形と違います`}},
		"型の違いも違いに数える": {"a: true\n", "a: 'true'\n", []string{`.a は "true" にしてください（実際: "true"）`}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.diffs, nodeDiffs(t, c.want, c.got))
		})
	}
}

func Test_diffMappings(t *testing.T) {
	t.Parallel()

	t.Run("欠けたキーと余りのキーを分けて並べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{".a がありません", ".b は置けません"}, nodeDiffs(t, "a: 1\n", "b: 1\n"))
	})
}

func Test_sameScalar(t *testing.T) {
	t.Parallel()

	sha := strings.Repeat("0a", 20)
	uses := "o/a" + pinnedSHA
	for name, c := range map[string]struct {
		want, got string
		same      bool
	}{
		"同じ値":             {"x", "x", true},
		"違う値":             {"x", "y", false},
		"SHA が40桁":        {uses, "o/a@" + sha, true},
		"SHA が39桁":        {uses, "o/a@" + sha[1:], false},
		"SHA が41桁":        {uses, "o/a@" + sha + "0", false},
		"SHA が大文字":        {uses, "o/a@" + strings.ToUpper(sha), false},
		"版のタグ":            {uses, "o/a@v1", false},
		"SHA の後に余り":       {uses, "o/a@" + sha + " x", false},
		"別の action":       {uses, "o/b@" + sha, false},
		"runner の版":       {pinnedRunner, "ubuntu-26.04", true},
		"runner の latest": {pinnedRunner, "ubuntu-latest", false},
		"別の runner":       {pinnedRunner, "ubuntu-26.04-arm", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, c.same, sameScalar(c.want, c.got))
		})
	}
}
