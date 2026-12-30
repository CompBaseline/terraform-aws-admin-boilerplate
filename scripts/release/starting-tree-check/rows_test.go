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
		assert.Equal(t, "段2 の dev", row{2, "dev", "log-archive"}.String())
	})
}

func Test_allRows(t *testing.T) {
	t.Parallel()

	t.Run("段1 は最初と最後の env、段2 と段3 はメンバーの env の全部", func(t *testing.T) {
		t.Parallel()

		envs := map[int][]string{}
		for _, r := range allRows() {
			envs[r.Stage] = append(envs[r.Stage], r.Env)
		}

		require.Len(t, envs, 3)
		assert.ElementsMatch(t, pushEnvs, envs[1])
		assert.ElementsMatch(t, pendingenvs.Members(), envs[2])
		assert.ElementsMatch(t, pendingenvs.Members(), envs[3])
	})
}

func Test_selectRows(t *testing.T) {
	t.Parallel()

	t.Run("pull_request は、一番後の段の最初と最後の env の2行だけ", func(t *testing.T) {
		t.Parallel()

		run, skipped, err := selectRows(allRows(), "pull_request")
		require.NoError(t, err)
		assert.Equal(t, []row{{3, "log-archive", ""}, {3, "prd", "log-archive,security,dev,stg"}}, run)
		assert.Len(t, skipped, 10)
		assert.ElementsMatch(t, allRows(), slices.Concat(run, skipped))
	})

	t.Run("workflow_dispatch は、12行の全部", func(t *testing.T) {
		t.Parallel()

		run, skipped, err := selectRows(allRows(), "workflow_dispatch")
		require.NoError(t, err)
		assert.Equal(t, []row{
			{1, "log-archive", ""}, {1, "prd", "log-archive,dev,stg"},
			{2, "log-archive", ""}, {2, "security", "log-archive"}, {2, "dev", "log-archive"}, {2, "stg", "log-archive,dev"}, {2, "prd", "log-archive,dev,stg"},
			{3, "log-archive", ""}, {3, "security", "log-archive"}, {3, "dev", "log-archive"}, {3, "stg", "log-archive,dev"}, {3, "prd", "log-archive,security,dev,stg"},
		}, run)
		assert.Empty(t, skipped)
	})

	t.Run("後の段を足すと、pull_request の行はその段へ移る", func(t *testing.T) {
		t.Parallel()

		later := []row{{4, "log-archive", ""}, {4, "dev", "log-archive"}, {4, "prd", "x"}}
		run, _, err := selectRows(slices.Concat(allRows(), later), "pull_request")
		require.NoError(t, err)
		assert.Equal(t, []row{later[0], later[2]}, run)
	})

	for name, c := range map[string]struct {
		all   []row
		event string
	}{
		"知らない起動": {allRows(), "push"},
		"空の起動":   {allRows(), ""},
		"行が無い":   {nil, "workflow_dispatch"},
		"一番後の段に最後の env が無い":  {append(allRows(), row{4, "log-archive", ""}), "pull_request"},
		"一番後の段に同じ env が2つ在る": {append(allRows(), row{3, "prd", ""}), "pull_request"},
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
		assert.Equal(t, []map[string]any{{"stage": 3.0, "env": "log-archive", "keep": ""}, {"stage": 3.0, "env": "prd", "keep": "log-archive,security,dev,stg"}}, rows)
		assert.Equal(t, "段1 の log-archive、段1 の prd、段2 の log-archive、段2 の security、段2 の dev、段2 の stg、段2 の prd、段3 の security、段3 の dev、段3 の stg", skipped)
	})

	t.Run("全部を走らせるなら、走らない行は空", func(t *testing.T) {
		t.Parallel()

		rows, skipped := output(t, "workflow_dispatch")
		assert.Len(t, rows, 12)
		assert.Empty(t, skipped)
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
			_, text, ok := strings.Cut(string(body), "\n  "+job+":\n")
			require.True(t, ok, job)

			if end := regexp.MustCompile(`(?m)^  [a-z][a-z-]*:$`).FindStringIndex(text); end != nil {
				text = text[:end[0]]
			}

			assert.True(t, strings.HasPrefix(text, "    needs: member-rows\n    strategy:\n      fail-fast: false\n      matrix:\n        include: ${{ fromJSON(needs.member-rows.outputs.rows) }}\n    runs-on:"), job)

			// 段の行だけを足すと、この job は前の段までの木を見て成功する。
			for _, r := range allRows() {
				assert.Equal(t, 1, strings.Count(text, fmt.Sprintf("make setup-member-tree ENV=\"$TARGET\" STAGE=%d ", r.Stage)), "%s: %s", job, r)
			}

			assert.Equal(t, 1, strings.Count(text, `if [ "$STAGE-$TARGET" = 3-log-archive ]; then`), "%s: 信頼先を替える行が、Pull Request で走る行でない", job)

			// 段を作る step の条件が誤っていても、行は在り、job は成功する。
			for stage, cond := range map[int]string{
				1: "steps.tree.outputs.stage == 'complete'",
				2: "steps.tree.outputs.stage == 'complete' && matrix.stage >= 2",
				3: "steps.tree.outputs.stage == 'complete' && matrix.stage >= 3",
			} {
				before, _, _ := strings.Cut(text, fmt.Sprintf("STAGE=%d ", stage))
				ifs := regexp.MustCompile(`(?m)^        if: (.*)$`).FindAllStringSubmatch(before, -1)
				require.NotEmpty(t, ifs, job)
				assert.Equal(t, cond, ifs[len(ifs)-1][1], "%s: 段%d", job, stage)
			}
		}

		assert.Equal(t, 2, strings.Count(string(body), "\n      matrix:\n"))
	})
}
