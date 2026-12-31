package main

import (
	_ "embed"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//go:embed testdata/peer-gate.txt
var peerGate string

const (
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

		got, err := peerChange(next, peerFile{adminGate, "dev", plainGate}, complete, seen)
		require.NoError(t, err)
		require.NotEmpty(t, got)
		assert.Contains(t, got[0], complete)
	})

	t.Run("見た時に root の無かった env のファイルは、その時の仮の形でなく、完成の木と比べる", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, nil)
		require.NoError(t, os.MkdirAll(filepath.Join(tr.root, "env/dev/identity"), dirPerm))
		writeAll(t, tr.root, map[string]string{adminGate: strings.Replace(peerGate, "make judge", "exit 1", 1), "env/dev/identity/main.tf": ""})
		commitAll(t, tr.root)

		seen := head(t, tr.root)

		writeAll(t, tr.root, map[string]string{adminGate: peerGate})
		commitAll(t, tr.root)

		next, err := openTree(tr.root, tr.git)
		require.NoError(t, err)

		got, err := peerChange(next, peerFile{adminGate, "dev", plainGate}, complete, seen)
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	same := func(s string) (string, error) { return s, nil }

	t.Run("完成の木にだけ在るか、いまの木にだけ在るファイルは、変わったものに数える", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, nil)
		got, err := peerChange(tr, peerFile{recordFile, managementEnv, same}, complete, "")
		require.NoError(t, err)
		assert.NotEmpty(t, got)

		require.NoError(t, tr.remove(adminGate))
		got, err = peerChange(tr, peerFile{adminGate, managementEnv, same}, complete, "")
		require.NoError(t, err)
		assert.NotEmpty(t, got)
	})

	t.Run("どちらにも無いファイルは、変わっていない", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, nil)
		got, err := peerChange(tr, peerFile{"none", managementEnv, same}, complete, "")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	t.Run("比べる形にできないファイルは、名指して誤りを返す", func(t *testing.T) {
		t.Parallel()

		tr, complete := peerTree(t, nil)
		_, err := peerChange(tr, peerFile{adminGate, managementEnv, plainRuleset}, complete, "")
		require.ErrorIs(t, err, errShape)
		require.ErrorContains(t, err, adminGate)
	})
}

func Test_placedAt(t *testing.T) {
	t.Parallel()

	tr := opened(t, map[string]string{"env/dev/identity/renamed.tf": "", "env/dev/main.tf": "", "env/stg/identity/main.tf": ""})
	for env, want := range map[string]bool{managementEnv: true, "dev": true, "stg": false, "prd": false} {
		got, err := placedAt(tr, head(t, tr.root), env)
		require.NoError(t, err)
		assert.Equal(t, want, got, env)
	}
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

func Test_comparePeers(t *testing.T) {
	t.Parallel()

	tr, complete := peerTree(t, map[string]string{adminGate: strings.Replace(peerGate, "make judge", "make x", 1)})
	require.NoError(t, comparePeers(tr, []peerFile{{adminRuleset, managementEnv, plainRuleset}}, complete, ""))
	require.ErrorIs(t, comparePeers(tr, []peerFile{{adminRuleset, managementEnv, plainRuleset}, {adminGate, managementEnv, plainGate}}, complete, ""), errPeers)
}

func Test_peerFile_in(t *testing.T) {
	t.Parallel()

	tr, complete := peerTree(t, nil)

	for file, want := range map[string]bool{adminGate: true, recordFile: false} {
		got, err := peerFile{path: file}.in(tr, complete)
		require.NoError(t, err)
		assert.Equal(t, want, got, file)
	}

	_, err := peerFile{path: adminGate}.in(tr, someID)
	require.Error(t, err)
}

func Test_rootPeers(t *testing.T) {
	t.Parallel()

	const lock = "env/dev/.terraform.lock.hcl"

	tr := opened(t, map[string]string{"env/dev/main.tf": "", "env/dev/identity/main.tf": "", lock: ""})
	complete := head(t, tr.root)

	writeAll(t, tr.root, map[string]string{"env/dev/new.tf": ""})
	commitAll(t, tr.root)

	next, err := openTree(tr.root, tr.git)
	require.NoError(t, err)

	paths := func(seen string, placed ...string) []string {
		got, err := rootPeers(next, complete, seen, placed)
		require.NoError(t, err)

		out := make([]string, 0, len(got))
		for _, f := range got {
			out = append(out, f.path)
		}

		return out
	}

	admin := paths("")
	assert.Len(t, admin, len(workflowKinds))
	assert.Contains(t, admin, adminGate)

	got := paths("", "dev")
	assert.Subset(t, got, append([]string{"env/dev/main.tf", "env/dev/identity/main.tf", "env/dev/new.tf"}, workflowFiles("dev")...))
	assert.NotContains(t, got, lock)

	// 見た commit にだけ在るファイルも並べる。並べなければ、見た後に消したことが出ない。
	seen := head(t, tr.root)

	require.NoError(t, os.Remove(filepath.Join(tr.root, "env/dev/new.tf")))
	commitAll(t, tr.root)

	next, err = openTree(tr.root, tr.git)
	require.NoError(t, err)
	assert.NotContains(t, paths("", "dev"), "env/dev/new.tf")
	assert.Contains(t, paths(seen, "dev"), "env/dev/new.tf")

	_, err = rootPeers(next, complete, "", []string{"stg"})
	require.ErrorIs(t, err, errShape)
}

func Test_plainWorkflow(t *testing.T) {
	t.Parallel()

	const src = "jobs:\n  a:\n    runs-on: x\n    steps:\n      - uses: a/b@OLD # v1\n      - run: keep@this\n"

	got, err := plainWorkflow(src)
	require.NoError(t, err)

	next, err := plainWorkflow(strings.NewReplacer("OLD # v1", "NEW # v2", "runs-on: x", "runs-on: y").Replace(src))
	require.NoError(t, err)
	assert.Equal(t, got, next)
	assert.Contains(t, got, "keep@this")

	other, err := plainWorkflow(strings.Replace(src, "a/b@", "a/c@", 1))
	require.NoError(t, err)
	assert.NotEqual(t, got, other)

	_, err = plainWorkflow("on: {}\n")
	require.ErrorIs(t, err, errShape)
}

func Test_plainIdentity(t *testing.T) {
	t.Parallel()

	plain := func(t *testing.T, src string) string {
		t.Helper()

		got, err := plainIdentity(src)
		require.NoError(t, err)

		return got
	}

	t.Run("払い出しの前と後の root は同じになる", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, plain(t, provisionedMain), plain(t, strings.Replace(withheldMain, `owner = "old"`, `owner = "new"`, 1)))

		_, absent, _ := strings.Cut(notProvisionedTest, "\n\n")
		off, err := withholdRuns(provisionedTest, absent)
		require.NoError(t, err)
		assert.Equal(t, plain(t, provisionedTest), plain(t, off))

		input, err := dropBlocks(provisionedInput, []block{provisionedOverride})
		require.NoError(t, err)
		assert.Equal(t, plain(t, provisionedInput), plain(t, input))
	})

	t.Run("ほかの違いは残る", func(t *testing.T) {
		t.Parallel()

		for _, from := range []string{`project = "tabp"`, `break_glass_arn    = "arn"`} {
			assert.NotEqual(t, plain(t, provisionedMain), plain(t, strings.Replace(provisionedMain, from, "x = 1", 1)), from)
		}
	})

	t.Run("読めなければ誤りを返す", func(t *testing.T) {
		t.Parallel()

		_, err := plainIdentity("a {")
		require.Error(t, err)
	})
}

func Test_stagedAttr(t *testing.T) {
	t.Parallel()

	r, err := readSource("variable \"import_bootstrap\" {}\nvariable \"x\" {}\nlocals {}\nmodule \"deployment_identity\" {}\nmodule \"state_backend\" {}\noutput \"x\" {}\n")
	require.NoError(t, err)

	for i, want := range [][]string{{"default"}, nil, {ledgerLookupName, "service_state_keys"}, {"github", "service", "provision_service", "service_state_key_arn"}, {"service", "provision_service"}, nil} {
		var got []string

		for _, name := range []string{"default", ledgerLookupName, "service_state_keys", "github", "service", "provision_service", "service_state_key_arn", "project"} {
			if stagedAttr(r.body.Blocks[i], name) {
				got = append(got, name)
			}
		}

		assert.Equal(t, want, got, i)
	}
}

func Test_squeezedLines(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "a = 1\nb = 2", squeezedLines("\n  a   = 1\n\n\tb = 2\n"))
	assert.Empty(t, squeezedLines("\n \n"))
}
