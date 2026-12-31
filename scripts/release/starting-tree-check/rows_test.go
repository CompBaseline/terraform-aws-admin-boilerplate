package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

func Test_row_String(t *testing.T) {
	t.Parallel()

	t.Run("段と env を名指す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "段2 の dev", row{Stage: 2, Env: "dev", Keep: "log-archive"}.String())
	})
}

func Test_allRows(t *testing.T) {
	t.Parallel()

	t.Run("どの env も段5 まで作り、Policy は、どの段と、監査の段の後の木にも掛ける", func(t *testing.T) {
		t.Parallel()

		envs, heavy, wired := map[int][]string{}, map[int]bool{}, map[string]bool{}

		ledgers := 0

		for _, r := range allRows() {
			if r.Ledger {
				ledgers++

				assert.Equal(t, row{Stage: 5, Env: "prd", Keep: r.Keep, Ledger: true}, r, "台帳は、最後の env を閉じた後に置く")

				continue
			}

			envs[r.Stage] = append(envs[r.Stage], r.Env)
			if !r.Light {
				heavy[r.Stage], wired[r.Wire] = true, true
			}
		}

		assert.Equal(t, 1, ledgers)
		require.Len(t, envs, 5)
		assert.ElementsMatch(t, pendingenvs.Members(), envs[5])
		assert.Len(t, heavy, 5)
		assert.Equal(t, map[string]bool{"": true, "config": true, "reader": true}, wired)

		for stage := range envs {
			assert.Subset(t, envs[stage], pushEnvs, stage)
		}
	})

	t.Run("段と env の同じ行は無く、Security の道具を掛ける行が在る", func(t *testing.T) {
		t.Parallel()

		seen := map[string]bool{}
		for _, r := range allRows() {
			assert.False(t, seen[r.String()], r)
			seen[r.String()] = true
		}

		// starting-tree.yaml の step の if が名指す行。
		assert.True(t, seen[row{Stage: 3, Env: "dev"}.String()])
	})

	t.Run("始まりの木は、置く順の前の env をすべて持ち、要る監査の段を持つ", func(t *testing.T) {
		t.Parallel()

		want := map[string][2]string{
			"log-archive": {"", ""}, "security": {"log-archive", "config"}, "dev": {"log-archive,security", "reader"},
			"stg": {"log-archive,security,dev", ""}, "prd": {"log-archive,security,dev,stg", ""},
		}
		for _, r := range allRows() {
			assert.Equal(t, want[r.Env], [2]string{r.Keep, r.Wire}, r)
		}
	})
}

func Test_selectRows(t *testing.T) {
	t.Parallel()

	pushed := []string{"段4 の log-archive", "段5 の log-archive", "段4 の prd", "段5 の prd"}
	names := func(rows []row) []string {
		out := make([]string, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.String())
		}

		return out
	}

	t.Run("pull_request は、後ろの2つの段の、最初と最後の env の4行だけ", func(t *testing.T) {
		t.Parallel()

		run, skipped, err := selectRows(allRows(), "pull_request")
		require.NoError(t, err)
		assert.Equal(t, pushed, names(run))
		assert.ElementsMatch(t, allRows(), slices.Concat(run, skipped))
	})

	t.Run("workflow_dispatch は、18行の全部", func(t *testing.T) {
		t.Parallel()

		run, skipped, err := selectRows(allRows(), "workflow_dispatch")
		require.NoError(t, err)
		assert.Equal(t, allRows(), run)
		assert.Len(t, run, 18)
		assert.Empty(t, skipped)
	})

	t.Run("後の段を足すと、pull_request の行はその段へ移る", func(t *testing.T) {
		t.Parallel()

		later := []row{{Stage: 6, Env: "log-archive"}, {Stage: 6, Env: "dev"}, {Stage: 6, Env: "prd"}}
		run, _, err := selectRows(slices.Concat(allRows(), later), "pull_request")
		require.NoError(t, err)
		assert.Equal(t, []string{"段5 の log-archive", "段5 の prd", "段6 の log-archive", "段6 の prd"}, names(run))
	})

	for name, c := range map[string]struct {
		all   []row
		event string
	}{
		"知らない起動": {allRows(), "push"},
		"空の起動":   {allRows(), ""},
		"行が無い":   {nil, "workflow_dispatch"},
		"一番後の段に最後の env が無い":  {append(allRows(), row{Stage: 6, Env: "log-archive"}), "pull_request"},
		"一番後の段に同じ env が2つ在る": {append(allRows(), row{Stage: 5, Env: "prd"}), "pull_request"},
	} {
		t.Run(name+"なら、行を返さずに errRows", func(t *testing.T) {
			t.Parallel()

			run, skipped, err := selectRows(c.all, c.event)
			require.ErrorIs(t, err, errRows)
			assert.Empty(t, run)
			assert.Empty(t, skipped)
		})
	}
}

// checkRowJob は、workflow の本文 body の job が、行を member-rows の出力だけから取り、どの段も行の条件どおりに作ることを見ます。
func checkRowJob(t *testing.T, body, job string) {
	t.Helper()

	_, text, ok := strings.Cut(body, "\n  "+job+":\n")
	require.True(t, ok, job)

	if end := regexp.MustCompile(`(?m)^  [a-z][a-z-]*:$`).FindStringIndex(text); end != nil {
		text = text[:end[0]]
	}

	assert.True(t, strings.HasPrefix(text, "    needs: member-rows\n    strategy:\n      fail-fast: false\n      matrix:\n        include: ${{ fromJSON(needs.member-rows.outputs.rows) }}\n    runs-on:"), job)

	// 段の行だけを足すと、この job は前の段までの木を見て成功する。
	for _, r := range allRows() {
		assert.Equal(t, 1, strings.Count(text, fmt.Sprintf("make setup-member-tree ENV=\"$TARGET\" STAGE=%d ", r.Stage)), "%s: %s", job, r)
	}

	assert.Equal(t, 1, strings.Count(text, `if [ "$TARGET" = log-archive ] && [ "$STAGE" -ge 3 ]; then`), "%s: 信頼先を替える行が、Pull Request で走る行でない", job)
	assert.Equal(t, 1, strings.Count(text, `make setup-audit-tree STEP="$WIRE" `), "%s: 監査の段", job)

	// 段を作る step の条件が誤っていても、行は在り、job は成功する。
	for stage, cond := range map[int]string{
		1: "steps.tree.outputs.stage == 'complete'",
		2: "steps.tree.outputs.stage == 'complete' && matrix.stage >= 2",
		3: "steps.tree.outputs.stage == 'complete' && matrix.stage >= 3",
		4: "steps.tree.outputs.stage == 'complete' && matrix.stage >= 4",
		5: "steps.tree.outputs.stage == 'complete' && matrix.stage >= 5",
	} {
		before, _, _ := strings.Cut(text, fmt.Sprintf("STAGE=%d ", stage))
		ifs := regexp.MustCompile(`(?m)^        if: (.*)$`).FindAllStringSubmatch(before, -1)
		require.NotEmpty(t, ifs, job)
		assert.Equal(t, cond, ifs[len(ifs)-1][1], "%s: 段%d", job, stage)
	}
}

func Test_runRows(t *testing.T) {
	t.Parallel()

	output := func(t *testing.T, event string) (rows []map[string]any, skipped string) {
		t.Helper()

		var out bytes.Buffer
		require.NoError(t, run([]string{"rows", "-event", event}, ".", nil, &out))

		lines := strings.Split(out.String(), "\n")
		require.Len(t, lines, 3)

		body, ok := strings.CutPrefix(lines[0], "rows=")
		require.True(t, ok)
		require.NoError(t, json.Unmarshal([]byte(body), &rows))

		skipped, ok = strings.CutPrefix(lines[1], "skipped=")
		require.True(t, ok)

		return rows, skipped
	}

	t.Run("workflow が読む名前の JSON と、走らない行の名前を出す", func(t *testing.T) {
		t.Parallel()

		rows, skipped := output(t, "pull_request")
		require.Len(t, rows, 4)
		assert.Equal(t, map[string]any{"stage": 4.0, "env": "log-archive", "keep": "", "wire": "", "light": false, "ledger": false}, rows[0])
		assert.Contains(t, skipped, "段3 の prd")
		assert.Contains(t, skipped, "段5 の prd（台帳）")
		assert.NotContains(t, strings.Split(skipped, "、"), "段5 の prd")
	})

	t.Run("全部を走らせるなら、走らない行は空", func(t *testing.T) {
		t.Parallel()

		rows, skipped := output(t, "workflow_dispatch")
		assert.Len(t, rows, 18)
		assert.Empty(t, skipped)

		var ledger, last []any

		for _, r := range rows {
			if r["ledger"] == true {
				ledger = append(ledger, r["env"], r["stage"], r["light"])
			} else if r["env"] == "prd" && r["stage"] == 5.0 {
				last = append(last, r["light"])
			}
		}

		assert.Equal(t, []any{"prd", 5.0, false}, ledger, "台帳の行は、軽くない prd の段5 に1つだけ")
		assert.Equal(t, []any{false}, last, "台帳でない prd の段5 も1つ在る")
	})

	t.Run("知らない起動なら、何も出さずに errRows", func(t *testing.T) {
		t.Parallel()

		var out bytes.Buffer
		require.ErrorIs(t, runRows("schedule", &out), errRows)
		assert.Empty(t, out.String())
	})

	t.Run("書けなければ errRows", func(t *testing.T) {
		t.Parallel()

		r, w := io.Pipe()
		require.NoError(t, r.Close())
		require.ErrorIs(t, runRows("pull_request", w), errRows)
	})

	// 行を workflow にも書くと、数を固定した一覧と実際に走る行が離れる。
	t.Run("workflow の2つの job は、行をこの出力だけから取る", func(t *testing.T) {
		t.Parallel()

		body, err := os.ReadFile("../../../.github/workflows/starting-tree.yaml")
		require.NoError(t, err)

		for _, job := range []string{"member-declarations", "member-policy"} {
			checkRowJob(t, string(body), job)
		}

		assert.Equal(t, 2, strings.Count(string(body), "\n      matrix:\n"))
		// 軽い行で外すのは、この2つだけ。
		assert.Equal(t, 2, strings.Count(string(body), "!matrix.light"))
	})

	// 条件か中身が違うと、台帳の行は段5 の木を見て成功し、完成の木との照らしは走らないまま成功する。
	t.Run("workflow の台帳の step は、条件と中身がそろい、木を見る検査より前に台帳を足す", func(t *testing.T) {
		t.Parallel()

		body, err := os.ReadFile("../../../.github/workflows/starting-tree.yaml")
		require.NoError(t, err)

		const (
			ledger = "steps.tree.outputs.stage == 'complete' && matrix.ledger"
			finish = "steps.tree.outputs.stage == 'complete' && matrix.stage >= 5 && matrix.env == 'prd'"
			add    = "make setup-audit-tree STEP=ledger CONFIRMED=1 "
		)

		_, declarations, ok := strings.Cut(string(body), "\n  member-declarations:\n")
		require.True(t, ok)
		declarations, policy, ok := strings.Cut(declarations, "\n  member-policy:\n")
		require.True(t, ok)

		// step は、job の中の name の step の、条件、本文、始まりの位置を返す。
		step := func(t *testing.T, job, name string) (cond, text string, at int) {
			t.Helper()

			at = strings.Index(job, "\n      - name: "+name+"\n")
			require.NotEqual(t, -1, at, name)

			text = job[at+1:]
			if end := strings.Index(text, "\n      - name: "); end != -1 {
				text = text[:end]
			}

			m := regexp.MustCompile(`(?m)^        if: (.*)$`).FindStringSubmatch(text)
			require.Len(t, m, 2, name)

			return m[1], text, at
		}

		cond, text, added := step(t, declarations, "Add the operations ledger and compare it with the list")
		assert.Equal(t, ledger, cond)
		assert.Contains(t, text, add)
		assert.Contains(t, text, `if [ "$got" != "$want" ]; then`)

		_, _, tests := step(t, declarations, "Run the Go tests")

		for _, name := range []string{"Regenerating changes nothing", "Run the checks that read the declarations and the documents", "Run the Go tests"} {
			_, _, at := step(t, declarations, name)
			assert.Less(t, added, at, name)
		}

		cond, text, finished := step(t, declarations, "Finish the bring-up and compare the tree with the complete tree")
		assert.Equal(t, finish, cond)
		assert.Contains(t, text, `if [ "$LEDGER" != true ]; then`+"\n            "+add)
		assert.Contains(t, text, "\n          make setup-audit-tree STEP=ledger-key CONFIRMED=1 ")
		assert.Contains(t, text, `if ! git diff --cached --quiet "$BASE"; then`)
		assert.Less(t, tests, finished)

		cond, text, added = step(t, policy, "Add the operations ledger")
		assert.Equal(t, ledger, cond)
		assert.Contains(t, text, add)

		cond, text, checked := step(t, policy, "Run terraform validate, terraform test and TFLint on the root that holds the operations ledger")
		assert.Equal(t, ledger, cond)
		assert.Contains(t, text, "make -k tf-validate tf-test tf-lint TF_ROOTS=env/log-archive ")

		_, _, policies := step(t, policy, "Run the Rego tests and apply the Policy to the plans")
		assert.Less(t, added, policies)
		assert.Less(t, added, checked)
	})
}
