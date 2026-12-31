package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/egressdecl"
	"scripts/lib/pendingenvs"
	"scripts/lib/xerrors"
)

// fixtureDetector は、見本の完成の木に在る detector の ID。同じ値を渡すと、完成の木との差が出ない。
const fixtureDetector = "0123456789abcdef0123456789abcdef"

func detectorsFile(t *testing.T, body string) string {
	t.Helper()

	file := filepath.Join(t.TempDir(), "detectors")
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))

	return file
}

func configArgs(t *testing.T, id string, more ...string) []string {
	t.Helper()

	return append([]string{"audit", "-step", auditConfig, "-detectors", detectorsFile(t, "  \"ap-northeast-1\" = \""+id+"\"\n")}, more...)
}

func startArgs(env string) []string {
	args := []string{"stage", "-env", env, "-stage", "1"}
	if env != "log-archive" {
		args = append(args, "-confirmed")
	}

	return args
}

// wireNext は、keep の env だけを置き終えた木に、次の env の前に要る監査の段を当てて commit します。
func wireNext(t *testing.T, root, keep string) {
	t.Helper()

	var args []string

	switch keep {
	case "log-archive":
		args = configArgs(t, fixtureDetector, "-confirmed")
	case "log-archive,security":
		args = []string{"audit", "-step", auditReader, "-confirmed"}
	default:
		return
	}

	require.NoError(t, run(args, root, runGit(root), &bytes.Buffer{}))
	commitAll(t, root)
}

// auditRepo は、keep の env だけを置き終え、監査の段はまだ当てていない木と、完成の木の commit です。
func auditRepo(t *testing.T, keep string) (root, complete string) {
	t.Helper()

	root = repo(t, closedFiles())
	complete = head(t, root)
	require.NoError(t, run([]string{"apply", "-keep", keep}, root, runGit(root), &bytes.Buffer{}))
	unnameAdmin(t, root)
	commitAll(t, root)

	return root, complete
}

func auditTree(t *testing.T, keep string) (*tree, string) {
	t.Helper()

	root, complete := auditRepo(t, keep)
	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)

	return tr, complete
}

func Test_auditArgs(t *testing.T) {
	t.Parallel()

	got, err := auditArgs([]string{"-step", "config", "-detectors", "d", "-complete", "c", "-dry-run", "-confirmed"})
	require.NoError(t, err)
	assert.Equal(t, auditOptions{step: auditConfig, detectors: "d", complete: "c", dry: true, confirmed: true}, got)

	got, err = auditArgs([]string{"-step", "reader", "-detectors", ""})
	require.NoError(t, err)
	assert.Equal(t, auditOptions{step: auditReader}, got)

	for name, args := range map[string][]string{
		"段が無い": nil, "知らない段": {"-step", "x"}, "知らない引数": {"-step", "reader", "x"}, "知らないフラグ": {"-step", "reader", "-x"},
		"config に -detectors が無い": {"-step", "config"}, "reader に -detectors": {"-step", "reader", "-detectors", "d"},
	} {
		_, err := auditArgs(args)
		require.ErrorIs(t, err, errUsage, name)
	}
}

func Test_runAudit(t *testing.T) {
	t.Parallel()

	const other = "abababababababababababababababab"

	t.Run("config は、受けと管理アカウントの Config だけを、渡した ID で足す", func(t *testing.T) {
		t.Parallel()

		root, _ := auditRepo(t, "log-archive")

		var out bytes.Buffer
		require.NoError(t, run(configArgs(t, other, "-confirmed"), root, runGit(root), &out))

		assert.ElementsMatch(t, []string{
			" M " + egressdecl.File, " M " + pendingenvs.DeclFile, " M " + policyDeclFile, " M " + adminMain, " M " + adminOutputs, " M " + adminTestFile,
			" M " + ledgerMain, " M " + ledgerPolicyInput, " M " + ledgerWiring, " M " + ledgerIdentityTest, "?? " + baselineTest,
		}, strings.Split(strings.TrimRight(changedFiles(t, root), "\n"), "\n"))
		assert.Equal(t, groupNames([]auditGroup{readerGroup, ledgerGroup}), groupNames(withheldIn(t, root)))

		for _, f := range []string{ledgerMain, policyDeclFile} {
			assert.Contains(t, readFile(t, root, f), other, f)
			assert.NotContains(t, readFile(t, root, f), fixtureDetector, f)
		}

		assert.NotContains(t, out.String(), other)
		assert.Contains(t, out.String(), "監査の段 config の変更を作りました")
	})

	for keep, next := range map[string]string{"log-archive": "log-archive,security", "log-archive,security": "log-archive,security,dev"} {
		t.Run(keep+" の後の段が足す管理アカウントと監査の配線は、"+next+" の木と同じになる", func(t *testing.T) {
			t.Parallel()

			root, _ := auditRepo(t, keep)
			wireNext(t, root, keep)
			want, _ := auditRepo(t, next)

			files := []string{adminMain, adminOutputs, adminTestFile, baselineTest}
			for _, f := range trackedFiles(t, want) {
				if strings.HasPrefix(f, ledgerWorkload) {
					files = append(files, f)
				}
			}

			for _, f := range files {
				assert.Equal(t, readFile(t, want, f), readFile(t, root, f), f)
			}
		})
	}

	for name, args := range map[string][]string{"config": configArgs(t, other), "reader": {"audit", "-step", auditReader}} {
		keep := map[string]string{"config": "log-archive", "reader": "log-archive,security"}[name]

		t.Run(name+" は、確かめた印が無ければ、確かめることを並べて errUnconfirmed", func(t *testing.T) {
			t.Parallel()

			root, _ := auditRepo(t, keep)

			var out bytes.Buffer
			require.ErrorIs(t, run(args, root, runGit(root), &out), errUnconfirmed)
			assert.Contains(t, out.String(), "監査の段 "+name)
			assert.Empty(t, changedFiles(t, root))
		})

		t.Run(name+" の dry-run は計画を出し、何も書かない", func(t *testing.T) {
			t.Parallel()

			root, _ := auditRepo(t, keep)

			var out bytes.Buffer
			require.NoError(t, run(append(slices.Clone(args), "-dry-run"), root, runGit(root), &out))
			assert.Contains(t, out.String(), "変える: "+ledgerMain)
			assert.Empty(t, changedFiles(t, root))
		})
	}

	t.Run("使うリージョンと違う ID なら、何も書かずに errUsage", func(t *testing.T) {
		t.Parallel()

		root, _ := auditRepo(t, "log-archive")
		args := []string{"audit", "-step", auditConfig, "-confirmed", "-detectors", detectorsFile(t, `"us-east-1" = "`+other+`"`)}
		require.ErrorIs(t, run(args, root, runGit(root), &bytes.Buffer{}), errUsage)
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("完成の木では、記録が無いので errRecord", func(t *testing.T) {
		t.Parallel()

		root := repo(t, completeFiles())
		require.ErrorIs(t, run([]string{"audit", "-step", auditReader, "-confirmed"}, root, runGit(root), &bytes.Buffer{}), errRecord)
	})
}

func Test_printAuditConfirmations(t *testing.T) {
	t.Parallel()

	tr, _ := auditTree(t, "log-archive")

	for step, wants := range map[string][]string{
		auditConfig: {"setup-audit-evidence-vault-check", "setup-audit-evidence-describe-key-check", "先に log-archive へ昇格", "admin へ昇格", "account.md"},
		auditReader: {"setup-audit-evidence-writer-check", "setup-security-tooling-export-check", "setup-security-tooling-macie-check", "log-archive へ昇格", "account.md"},
	} {
		var out bytes.Buffer
		require.NoError(t, printAuditConfirmations(tr, step, &out))
		assert.NotContains(t, out.String(), "{")

		for _, want := range wants {
			assert.Contains(t, out.String(), want, step)
		}
	}
}

func Test_readyToWire(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		keep, step string
		change     changeTree
		want       string
	}{
		"log-archive の無い木の config":    {"", auditConfig, nil, "log-archive の root がそろっていません"},
		"security の無い木の reader":       {"log-archive", auditReader, nil, "security の root がそろっていません"},
		"security まで在る木の config":      {"log-archive,security", auditConfig, nil, "log-archive より後の env"},
		"dev まで在る木の reader":           {"log-archive,security,dev", auditReader, nil, "security より後の env"},
		"残りの在る木":                      {"log-archive", auditConfig, appended(adminIdentity, "removed {\n  from = module.x\n}\n"), "removed"},
		"読み手が既に在る木の reader":           {"log-archive,security", auditReader, func(t *testing.T, root string) { t.Helper(); wireNext(t, root, "log-archive,security") }, readerGroup.name + "が既に在ります"},
		"pending_envs の行が残る木の config": {"log-archive", auditConfig, replaced(pendingenvs.DeclFile, `"pending_envs": [`, `"pending_envs": ["log-archive", `), "pending_envs に残っています"},
	} {
		t.Run(name+"は、名指して errNotReady", func(t *testing.T) {
			t.Parallel()

			root, _ := auditRepo(t, c.keep)
			if c.change != nil {
				c.change(t, root)

				if changedFiles(t, root) != "" {
					commitAll(t, root)
				}
			}

			tr, err := openTree(root, runGit(root))
			require.NoError(t, err)

			err = readyToWire(tr, c.step)
			require.ErrorIs(t, err, errNotReady)
			require.ErrorContains(t, err, c.want)
		})
	}

	t.Run("立ち上げの中のアカウントが在れば errNotReady", func(t *testing.T) {
		t.Parallel()

		tr, _ := auditTree(t, "log-archive")
		changed(t, tr, adminIdentity, "bootstrapping = []", `bootstrapping = ["security"]`)
		require.ErrorIs(t, readyToWire(tr, auditConfig), errNotReady)
	})

	t.Run("始められる木では通る", func(t *testing.T) {
		t.Parallel()

		for keep, step := range map[string]string{"log-archive": auditConfig, "log-archive,security": auditReader} {
			tr, _ := auditTree(t, keep)
			require.NoError(t, readyToWire(tr, step), step)
		}
	})
}

func Test_heldProblems(t *testing.T) {
	t.Parallel()

	tr, _ := auditTree(t, "log-archive")

	got, err := heldProblems(tr, auditGroups, false)
	require.NoError(t, err)
	assert.Empty(t, got)

	got, err = heldProblems(tr, []auditGroup{readerGroup, ledgerGroup}, true)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Contains(t, got[0], findingGroup.name+"がまだありません。make setup-audit-tree STEP=config")
	assert.Contains(t, got[1], adminMain)

	require.NoError(t, tr.edit(policyDeclFile, func(s string) (string, error) { return readerGroup.mark(s, false) }))
	got, err = heldProblems(tr, auditGroups, false)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], policyDeclFile+" の、"+readerGroup.name)

	got, err = heldProblems(opened(t, completeFiles()), []auditGroup{ledgerGroup}, true)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], ledgerGroup.name+"が既に在ります")

	files := completeFiles()
	delete(files, adminMain)

	_, err = heldProblems(opened(t, files), nil, true)
	require.ErrorIs(t, err, errShape)
	require.ErrorContains(t, err, adminMain, "管理アカウントの root が無い")
}

func Test_auditGroup_hint(t *testing.T) {
	t.Parallel()

	assert.Contains(t, findingGroup.hint(), "STEP="+auditConfig)
	assert.Contains(t, readerGroup.hint(), "STEP="+auditReader)
	assert.Empty(t, ledgerGroup.hint())
}

func Test_auditProblems(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		env, keep string
		wired     bool
		want      int
	}{
		{"log-archive", "", false, 0},
		{"security", "log-archive", false, 2},
		{"security", "log-archive", true, 0},
		{"dev", "log-archive,security", false, 1},
		{"dev", "log-archive,security", true, 0},
		{"prd", "log-archive,security,dev,stg", false, 0},
	} {
		root, _ := auditRepo(t, c.keep)
		if c.wired {
			wireNext(t, root, c.keep)
		}

		tr, err := openTree(root, runGit(root))
		require.NoError(t, err)

		got, err := auditProblems(tr, c.env)
		require.NoError(t, err)
		assert.Len(t, got, c.want, c)
	}

	files := completeFiles()
	delete(files, ledgerMain)

	for env, want := range map[string]int{"log-archive": 0, "security": 1, "prd": 1} {
		got, err := auditProblems(opened(t, files), env)
		require.NoError(t, err)
		require.Len(t, got, want, env)

		if want != 0 {
			assert.Contains(t, got[0], ledgerMain+" がありません")
		}
	}
}

func Test_wireAudit(t *testing.T) {
	t.Parallel()

	t.Run("reader は、読み手だけを戻し、管理アカウントに触らない", func(t *testing.T) {
		t.Parallel()

		tr, complete := auditTree(t, "log-archive,security")
		require.NoError(t, wireAudit(tr, auditOptions{step: auditReader}, complete))
		assert.ElementsMatch(t, []string{ledgerMain, policyDeclFile}, slices.Collect(maps.Keys(tr.edits)))
		assert.Empty(t, tr.created)
	})

	t.Run("読めない -detectors は errUsage", func(t *testing.T) {
		t.Parallel()

		tr, complete := auditTree(t, "log-archive")
		require.ErrorIs(t, wireAudit(tr, auditOptions{step: auditConfig, detectors: filepath.Join(t.TempDir(), "none")}, complete), errUsage)
		assert.Empty(t, tr.edits)
	})
}

func Test_editIfChanged(t *testing.T) {
	t.Parallel()

	tr := opened(t, map[string]string{"a": "1"})
	require.NoError(t, editIfChanged(tr, "a", func(s string) (string, error) { return s, nil }))
	assert.Empty(t, tr.edits)

	require.NoError(t, editIfChanged(tr, "a", func(s string) (string, error) { return s + "2", nil }))
	assert.Equal(t, "12", tr.edits["a"])

	broken := xerrors.New("x")
	require.ErrorIs(t, editIfChanged(tr, "a", func(string) (string, error) { return "", broken }), broken)
	require.ErrorIs(t, editIfChanged(tr, "none", func(s string) (string, error) { return s, nil }), errShape)
}

func Test_readDetectors(t *testing.T) {
	t.Parallel()

	const a, b = "abababababababababababababababab", "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"

	got, err := readDetectors(detectorsFile(t, "\n  \"ap-northeast-1\" = \""+a+"\"\r\n\"us-east-1\"=\""+b+"\""))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"ap-northeast-1": a, "us-east-1": b}, got)

	for name, body := range map[string]string{
		"リージョンでない鍵": `"000000000000" = "` + a + `"`, "同じ ID が2回": "\"us-east-1\" = \"" + a + "\"\n\"us-west-2\" = \"" + a + "\"",
		"空": "", "空行だけ": "\n \n", "大文字の ID": `"us-east-1" = "` + strings.ToUpper(a) + `"`, "短い ID": `"us-east-1" = "ab"`, "引用符が無い": "us-east-1 = " + a,
		"後ろに余計な文字": `"us-east-1" = "` + a + `" # x`, "見出しの行": "# 見出し\n\"us-east-1\" = \"" + a + "\"", "同じリージョンが2回": "\"us-east-1\" = \"" + a + "\"\n\"us-east-1\" = \"" + a + "\"",
	} {
		_, err := readDetectors(detectorsFile(t, body))
		require.ErrorIs(t, err, errUsage, name)

		for _, secret := range []string{a, strings.ToUpper(a), `"ab"`, "000000000000", "見出し"} {
			assert.NotContains(t, err.Error(), secret, name)
		}
	}
}

func Test_sameRegions(t *testing.T) {
	t.Parallel()

	const a, b = "us-east-1", "us-west-2"

	ids := map[string]string{a: "1", b: "2"}
	require.NoError(t, sameRegions([]string{b, a}, ids))

	for name, got := range map[string][]string{"足りない": {a}, "多い": {a, b, "eu-west-1"}, "重なる": {a, a}, "空": nil} {
		require.ErrorIs(t, sameRegions(got, ids), errUsage, name)
	}

	err := sameRegions([]string{a, fixtureDetector}, ids)
	require.ErrorIs(t, err, errShape)
	assert.NotContains(t, err.Error(), fixtureDetector, "ID を出さない")
}

func Test_setDetectors(t *testing.T) {
	t.Parallel()

	const row = `        "ap-northeast-1" = "` + fixtureDetector + `"` + "\n"

	two := strings.Replace(auditMain, row, row+`        "us-east-1"      = "x"`+"\n", 1)

	got, err := setDetectors(two, map[string]string{"ap-northeast-1": "p", "us-east-1": "q"})
	require.NoError(t, err)
	assert.Equal(t, strings.NewReplacer(fixtureDetector, "p", `= "x"`, `= "q"`).Replace(two), got)

	_, err = setDetectors(auditMain, map[string]string{"us-east-1": "q"})
	require.ErrorIs(t, err, errUsage)
	_, err = setDetectors("locals {}\n", map[string]string{"us-east-1": "q"})
	require.ErrorIs(t, err, errShape)
	_, err = setDetectors(strings.Replace(auditMain, `"`+fixtureDetector+`"`, "local.id", 1), map[string]string{"ap-northeast-1": "p"})
	require.ErrorIs(t, err, errShape)
}

func Test_setFindingARNs(t *testing.T) {
	t.Parallel()

	src := func(arns string) string {
		return `{"policy_plan": {"guardduty_wiring": {"source_arns": [` + arns + `], "x": 1}}}`
	}

	got, err := setFindingARNs(src(`"arn:aws:guardduty:us-east-1:t:detector/1", "arn:aws:guardduty:us-west-2:t:detector/2"`), map[string]string{"us-east-1": "p", "us-west-2": "q"})
	require.NoError(t, err)
	assert.JSONEq(t, src(`"arn:aws:guardduty:us-east-1:t:detector/p", "arn:aws:guardduty:us-west-2:t:detector/q"`), got)

	_, err = setFindingARNs(src(`"arn:aws:guardduty:us-east-1:t:detector/1"`), map[string]string{"us-east-1": "p", "us-west-2": "q"})
	require.ErrorIs(t, err, errUsage)
	_, err = setFindingARNs(src(`"arn:aws:s3:::x"`), map[string]string{"us-east-1": "p"})
	require.ErrorIs(t, err, errShape)
	_, err = setFindingARNs(`{"policy_plan": {}}`, map[string]string{"us-east-1": "p"})
	require.ErrorIs(t, err, errShape)
}

func Test_restoreConfig(t *testing.T) {
	t.Parallel()

	t.Run("管理アカウントの root を完成の木のとおりに戻し、人が足したテストには触らない", func(t *testing.T) {
		t.Parallel()

		root, complete := auditRepo(t, "log-archive")
		writeAll(t, root, map[string]string{adminTests + "mine.tftest.hcl": "run \"mine\" {}\n"})
		commitAll(t, root)

		tr, err := openTree(root, runGit(root))
		require.NoError(t, err)
		require.NoError(t, restoreConfig(tr, complete))

		want := completeFiles()
		for _, f := range []string{adminMain, adminOutputs, adminTestFile, baselineTest} {
			assert.Equal(t, want[f], placedFile(t, tr, f), f)
		}

		assert.NotContains(t, tr.edits, adminTests+"mine.tftest.hcl")
		assert.Contains(t, tr.edits[pendingenvs.DeclFile], `"account-baseline": {"except": []}`)
	})

	t.Run("使う型の宛先が宣言に無ければ誤りを返す", func(t *testing.T) {
		t.Parallel()

		tr, complete := auditTree(t, "log-archive")
		require.NoError(t, tr.edit(egressdecl.File, func(s string) (string, error) { return dropTypes(s, []string{"aws_config_"}), nil }))
		require.Error(t, restoreConfig(tr, complete))
	})
}

func Test_block_segment(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "locals.a", block{kind: "locals", attrs: []string{"a", "b"}}.segment())
	assert.Equal(t, "data t n", block{kind: "data", labels: []string{"t", "n"}}.segment())
	assert.Equal(t, "override_module module.x", block{kind: "override_module", target: "module.x"}.segment())

	// 外す道具と戻す道具は、同じブロックを指す。
	files := completeFiles()
	for file, blocks := range map[string][]block{adminMain: baselineBlocks, adminTestFile: baselineOverrides} {
		for _, b := range blocks {
			ok, err := hasSegment(files[file], b.segment())
			require.NoError(t, err)
			assert.True(t, ok, b)
		}
	}
}

func Test_restoreBaselineClass(t *testing.T) {
	t.Parallel()

	const complete = `[root."env/admin"]
jobs = ["x.yaml:a", "x.yaml:b"]

[job."x.yaml:a"]
classes = ["aws-notify", "aws-baseline", "tools"]

[job."x.yaml:b"]
classes = ["aws"]
`

	off := strings.Replace(complete, `, "aws-baseline"`, "", 1)

	got, err := restoreBaselineClass(off, complete)
	require.NoError(t, err)
	assert.Equal(t, complete, got)

	// 人が足したクラスと、外したクラスは、そのまま。
	got, err = restoreBaselineClass(strings.Replace(off, `"aws-notify", "tools"`, `"aws-notify", "mine"`, 1), complete)
	require.NoError(t, err)
	assert.Contains(t, got, `classes = ["aws-notify", "aws-baseline", "mine"]`)

	for name, src := range map[string]string{"既に在る": complete, "root の表が無い": strings.Replace(off, "env/admin", "env/dev", 1), "見出しを読めない": "[x\n" + off} {
		_, err := restoreBaselineClass(src, complete)
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_withBaseline(t *testing.T) {
	t.Parallel()

	all := []string{"a", baselineClass, "b"}
	assert.Equal(t, []string{"a", baselineClass, "b"}, withBaseline([]string{"b", "a"}, all), "完成の木の並び")
	assert.Equal(t, []string{baselineClass, "b", "mine"}, withBaseline([]string{"mine", "b"}, all), "人が外したものは戻さず、足したものは残す")
	assert.Equal(t, []string{"a", baselineClass, "b"}, all, "渡した一覧は変えない")
}
