package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	peerGate = `on: {}
jobs:
  a:
    runs-on: old
    steps:
      - name: Harden the runner
        uses: h@1
        with:
          allowed-domains: |
            a.test

      # 直前の step の説明。
      - name: Judge
        run: make judge
`
	peerRuleset = `{"name": "admin", "conditions": {"ref_name": {"exclude": [], "include": ["refs/heads/admin"]}}, "rules": [{"type": "deletion"}, {"type": "required_status_checks", "parameters": {"strict": false, "required_status_checks": [{"context": "a"}]}}]}`

	adminGate    = workflowDir + "deploy-gate-admin.yaml"
	adminRuleset = rulesetDir + "admin.json"
)

// peerTree は、完成の木の commit の後に、開始の木の記録を足し、edits の書き換えを1つの commit にした木と、完成の木の commit です。
func peerTree(t *testing.T, edits map[string]string) (*tree, string) {
	t.Helper()

	tr := opened(t, map[string]string{
		branchesFile: `{"deploy": [{"branch": "admin", "env": "admin"}]}`,
		adminGate:    peerGate,
		adminRuleset: peerRuleset,
	})
	complete := head(t, tr.root)

	writeAll(t, tr.root, map[string]string{recordFile: "{}\n"})
	commitAll(t, tr.root)

	if len(edits) != 0 {
		writeAll(t, tr.root, edits)
		commitAll(t, tr.root)
	}

	next, err := openTree(tr.root, tr.git)
	require.NoError(t, err)

	return next, complete
}

func writeAll(t *testing.T, root string, files map[string]string) {
	t.Helper()

	for f, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(root, f), []byte(body), 0o600))
	}
}

func Test_checkPeers(t *testing.T) {
	t.Parallel()

	envs := []string{managementEnv}
	judged := strings.Replace(peerGate, "make judge", "make judge-all", 1)

	t.Run("変わっていなければ通る", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, nil)
		require.NoError(t, checkPeers(tr, complete, "", envs))
	})

	t.Run("作り直しで変わる部分だけの違いでは落ちない", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, map[string]string{
			adminGate:    strings.NewReplacer("runs-on: old", "runs-on: new", "a.test", "b.test").Replace(peerGate),
			adminRuleset: strings.Replace(peerRuleset, `{"context": "a"}`, `{"context": "b"}`, 1),
		})
		require.NoError(t, checkPeers(tr, complete, "", envs))
	})

	for name, edits := range map[string]map[string]string{
		adminGate:    {adminGate: judged},
		adminRuleset: {adminRuleset: strings.Replace(peerRuleset, `"strict": false`, `"strict": true`, 1)},
	} {
		t.Run(name+" が変わっていれば、名指して落ち、見た commit を渡せば通る", func(t *testing.T) {
			t.Parallel()

			tr, complete := peerTree(t, edits)
			seen := head(t, tr.root)

			err := checkPeers(tr, complete, "", envs)
			require.ErrorIs(t, err, errPeers)
			require.ErrorContains(t, err, name)
			require.ErrorContains(t, err, seen)

			require.NoError(t, checkPeers(tr, complete, seen, envs))
		})
	}

	t.Run("見た commit の後にまた変われば、もう一度落ちる", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, map[string]string{adminGate: judged})
		seen := head(t, tr.root)

		writeAll(t, tr.root, map[string]string{adminGate: peerGate})
		commitAll(t, tr.root)

		next, err := openTree(tr.root, tr.git)
		require.NoError(t, err)
		require.ErrorIs(t, checkPeers(next, complete, seen, envs), errPeers)
	})

	t.Run("読めない見た commit は、比べる前に errUsage", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, nil)
		require.ErrorIs(t, checkPeers(tr, complete, "HEAD", envs), errUsage)
	})
}

func Test_peerFiles(t *testing.T) {
	t.Parallel()

	t.Run("env ごとに、workflow と、ブランチの名前の ruleset を並べる", func(t *testing.T) {
		t.Parallel()

		got, err := peerFiles(opened(t, map[string]string{branchesFile: placeComplete}), []string{"admin", "dev"})
		require.NoError(t, err)

		paths := make([]string, 0, len(got))
		for _, f := range got {
			paths = append(paths, f.path)
		}

		assert.Equal(t, []string{adminGate, adminRuleset, workflowDir + "deploy-gate-dev.yaml", rulesetDir + "develop.json"}, paths)
	})

	t.Run("行の無い env は errShape", func(t *testing.T) {
		t.Parallel()

		_, err := peerFiles(opened(t, map[string]string{branchesFile: placeComplete}), []string{"qa"})
		require.ErrorIs(t, err, errShape)
	})
}

func Test_checkSeen(t *testing.T) {
	t.Parallel()

	tr, complete := peerTree(t, nil)

	for name, c := range map[string]struct {
		seen string
		want error
	}{
		"渡さない":     {"", nil},
		"開始の木の後":   {head(t, tr.root), nil},
		"名前で渡す":    {"HEAD", errUsage},
		"祖先でない":    {someID, errUsage},
		"開始の木を作る前": {complete, errUsage},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, checkSeen(tr, c.seen), c.want)
		})
	}
}

func Test_peerChange(t *testing.T) {
	t.Parallel()

	t.Run("見た commit に無いファイルは、完成の木と比べる", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, nil)
		require.NoError(t, os.Remove(filepath.Join(tr.root, adminGate)))
		commitAll(t, tr.root)

		seen := head(t, tr.root)

		writeAll(t, tr.root, map[string]string{adminGate: strings.Replace(peerGate, "make judge", "make x", 1)})
		commitAll(t, tr.root)

		next, err := openTree(tr.root, tr.git)
		require.NoError(t, err)

		got, err := peerChange(next, peerFile{adminGate, plainGate}, complete, seen)
		require.NoError(t, err)
		require.NotEmpty(t, got)
		assert.Contains(t, got[0], complete)
	})

	t.Run("完成の木に無いファイルは誤りを返す", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, nil)
		_, err := peerChange(tr, peerFile{recordFile, plainRuleset}, complete, "")
		require.Error(t, err)
	})
}

func Test_plainGate(t *testing.T) {
	t.Parallel()

	t.Run("runs-on と、作り直す step だけを除く", func(t *testing.T) {
		t.Parallel()

		got, err := plainGate(peerGate)
		require.NoError(t, err)
		assert.Equal(t, "on: {}\njobs:\n  a:\n    steps:\n      # 直前の step の説明。\n      - name: Judge\n        run: make judge\n", got)
	})

	t.Run("次の job の頭は除かない", func(t *testing.T) {
		t.Parallel()

		got, err := plainGate("jobs:\n  a:\n    steps:\n      - name: Harden the runner\n        uses: h\n  b:\n    x: 1\n")
		require.NoError(t, err)
		assert.Equal(t, "jobs:\n  a:\n    steps:\n  b:\n    x: 1\n", got)
	})

	t.Run("job を読めなければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := plainGate("on: {}\n")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_plainRuleset(t *testing.T) {
	t.Parallel()

	t.Run("対象のブランチと context の一覧だけを除く", func(t *testing.T) {
		t.Parallel()

		got, err := plainRuleset(peerRuleset)
		require.NoError(t, err)
		assert.JSONEq(t, `{"name": "admin", "conditions": {"ref_name": {"exclude": []}}, "rules": [{"type": "deletion"}, {"type": "required_status_checks", "parameters": {"strict": false}}]}`, got)
	})

	for name, src := range map[string]string{
		"読めない":             `{`,
		"対象が無い":            `{"rules": []}`,
		"context の規則が無い":   `{"conditions": {"ref_name": {}}, "rules": [{"type": "deletion"}]}`,
		"context の規則が2つ在る": `{"conditions": {"ref_name": {}}, "rules": [{"type": "required_status_checks"}, {"type": "required_status_checks"}]}`,
	} {
		t.Run(name+"なら errShape", func(t *testing.T) {
			t.Parallel()

			_, err := plainRuleset(src)
			require.ErrorIs(t, err, errShape)
		})
	}
}
