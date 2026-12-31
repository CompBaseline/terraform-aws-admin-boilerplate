package main

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

// auditDecl は、完成の木の Policy の宣言の、log-archive の監査の配線の行。
const auditDecl = `    "ops_ledger": {
      "root": "env-log-archive"
    },
    "workload_roots": {
      "log-archive-workload": {
        "resource_policies": [
          {"target": "module.ops_notification.module.kms.aws_kms_key.this", "policy": "p1"},
          {"target": "module.audit_evidence.module.archive.aws_s3_bucket.this", "policy": "p2"},
          {"target": "module.audit_evidence.module.config_landing[0].aws_s3_bucket.this", "policy": "p3"},
          {"target": "module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket.this", "policy": "p4"},
          {"target": "module.audit_evidence.module.archive_key.aws_kms_key.this", "policy": "p5"},
          {"target": "module.audit_evidence.module.access_log_key.aws_kms_key.this", "policy": "p6"},
          {"target": "module.ops_ledger.module.ledger.aws_s3_bucket.this", "policy": "p7"},
          {"target": "module.ops_ledger.module.ledger_key.aws_kms_key.this", "policy": "p8"},
          {"target": "module.ops_ledger.module.access_log_key.aws_kms_key.this", "policy": "p9"},
          {"target": "module.ops_ledger.module.local_ledger[0].aws_s3_bucket.this", "policy": "p10"},
          {"target": "module.ops_ledger.module.local_ledger_key[0].aws_kms_key.this", "policy": "p11"}
        ]
      }
    },
    "audit_evidence_reader": {
      "optional_roots": []
    },
    "guardduty_wiring": {
      "source_arns": [
        "arn:aws:guardduty:ap-northeast-1:security:detector/0123456789abcdef0123456789abcdef"
      ]
    },
`

const auditMain = `locals {
  account_ids = {}
}

locals {
  retired = []
  # finding のアカウント。
  guardduty_finding_account_ids = []

  audit_evidence_writers = {
    config_source_accounts = []
    # detector の ID。
    guardduty = {
      account_id = "a"
      detectors = {
        "ap-northeast-1" = "0123456789abcdef0123456789abcdef"
      }
    }
  }
}

module "audit_evidence" {
  source  = "../../usecases/audit-evidence"
  writers = local.audit_evidence_writers
  # 読む role は security が作る。
  audit_reader_account_id = "s"
}

resource "aws_sns_topic" "t" {}

module "account_baseline" {
  source = "../../usecases/account-baseline"
}

locals {
  ops_envs      = []
  ops_role_arns = {}
}

module "ops_ledger" {
  source = "../../usecases/ops-ledger"
}
`

const ledgerOverrideText = `# 台帳は別のテストが見る。
override_module {
  target = module.ops_ledger
}

`

// auditFixture は、完成の木の log-archive の workload root のうち、監査の配線を持つファイル。
func auditFixture() map[string]string {
	override := func(target string) string {
		return "override_resource {\n  target = " + target + "\n}\n\n"
	}

	f := map[string]string{
		ledgerMain:                     auditMain,
		ledgerWorkload + "outputs.tf":  "output \"config_delivery\" {\n  value = 1\n}\n\noutput \"ops_ledger\" {\n  value = 2\n}\n",
		"usecases/audit-evidence/a.tf": "resource \"aws_sns_topic\" \"a\" {}\ndata \"aws_region\" \"r\" {}\ndata \"aws_ssm_parameter\" \"p\" {}\ndata \"aws_kms_key\" \"k\" {}\n",
		"usecases/ops-ledger/a.tf":     "resource \"aws_sns_topic\" \"b\" {}\n",
		ledgerGroup.files[0]:           "run \"ledger\" {}\n",
		ledgerPolicyInput: "mock_provider \"aws\" {}\n\n" +
			override("module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket.this") +
			override("module.ops_ledger.module.ledger_key.aws_kms_key.this") +
			override("module.ops_ledger.module.ledger.aws_s3_bucket.this") +
			override("module.ops_ledger.module.local_ledger[0].aws_s3_bucket.this") +
			override("module.ops_ledger.module.local_ledger_key[0].aws_kms_key.this") +
			"run \"policy_input\" {\n  command = plan\n}\n",
		ledgerWiring: "mock_provider \"aws\" {}\n\n" + ledgerOverrideText + `run "audit_evidence_writers" {
  assert {
    condition = local.audit_evidence_writers.config_source_accounts == []
  }

  # detector の組。
  assert {
    condition = local.audit_evidence_writers.guardduty.account_id == "a"
  }
}

run "guardduty_finding_accounts_are_shared_accounts_without_retired" {}

run "guardduty_writer_reaches_audit_evidence" {}

run "last" {}
`,
	}

	for _, name := range []string{"wiring_account", "finops_wiring", "boundary_match", "account_baseline_wiring"} {
		f[ledgerTests+name+".tftest.hcl"] = "mock_provider \"aws\" {}\n\n" + ledgerOverrideText + "run \"" + name + "\" {}\n"
	}

	return f
}

// withheldIn は、root の木の log-archive の workload root が外しているもの。
func withheldIn(t *testing.T, root string) []auditGroup {
	t.Helper()

	got, err := withheldGroups(func(file string) (string, error) { return readFile(t, root, file), nil })
	require.NoError(t, err)

	return got
}

func groupNames(groups []auditGroup) []string {
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		out = append(out, g.name)
	}

	return out
}

func Test_swapValue(t *testing.T) {
	t.Parallel()

	const off, on = `{"a": {"b": []}}`, `{"a": {"b": ["x"]}}`

	got, err := swapValue(off, "[]", `["x"]`, true, "a", "b")
	require.NoError(t, err)
	assert.JSONEq(t, on, got)

	got, err = swapValue(on, "[]", `["x"]`, false, "a", "b")
	require.NoError(t, err)
	assert.JSONEq(t, off, got)

	for name, src := range map[string]string{"既に替えた値": on, "別の値": `{"a": {"b": ["y"]}}`, "値が無い": `{"a": {"c": 1}}`} {
		_, err := swapValue(src, "[]", `["x"]`, true, "a", "b")
		require.ErrorIs(t, err, errShape, name)
	}
}

func Test_markUnplaced(t *testing.T) {
	t.Parallel()

	const placed, unplaced = `{"policy_plan": {"ops_ledger": {"root": "r"}}}`, `{"policy_plan": {"ops_ledger": {"root": "r", "unplaced": true}}}`

	got, err := markUnplaced(placed, true)
	require.NoError(t, err)
	assert.JSONEq(t, unplaced, got)

	got, err = markUnplaced(unplaced, false)
	require.NoError(t, err)
	assert.JSONEq(t, placed, got)

	_, err = markUnplaced(unplaced, true)
	require.ErrorIs(t, err, errShape)
	_, err = markUnplaced(placed, false)
	require.ErrorIs(t, err, errShape)
	_, err = markUnplaced(strings.Replace(unplaced, "true", "false", 1), false)
	require.ErrorIs(t, err, errShape)
}

func Test_auditGroup_policyTargets(t *testing.T) {
	t.Parallel()

	got, err := ledgerGroup.policyTargets(completeFiles()[policyDeclFile])
	require.NoError(t, err)
	assert.Equal(t, []string{
		"module.ops_ledger.module.ledger.aws_s3_bucket.this",
		"module.ops_ledger.module.ledger_key.aws_kms_key.this",
		"module.ops_ledger.module.access_log_key.aws_kms_key.this",
		"module.ops_ledger.module.local_ledger[0].aws_s3_bucket.this",
		"module.ops_ledger.module.local_ledger_key[0].aws_kms_key.this",
	}, got)

	_, err = ledgerGroup.policyTargets(`{"policy_plan": {}}`)
	require.ErrorIs(t, err, errShape)
}

func Test_auditGroup_withholdFile(t *testing.T) {
	t.Parallel()

	files := completeFiles()

	t.Run("受けは、書き手と finding の一覧だけを main.tf から外す", func(t *testing.T) {
		t.Parallel()

		got, err := findingGroup.withholdFile(ledgerMain, files[ledgerMain])
		require.NoError(t, err)
		assert.NotContains(t, got, "guardduty")
		assert.NotContains(t, got, "detector")
		assert.Contains(t, got, "config_source_accounts")
		assert.Contains(t, got, "audit_reader_account_id")
		assert.Contains(t, got, `module "ops_ledger"`)
	})

	t.Run("宣言の行と印は、自分の組のものだけを変える", func(t *testing.T) {
		t.Parallel()

		got, err := readerGroup.withholdFile(policyDeclFile, files[policyDeclFile])
		require.NoError(t, err)
		assert.Contains(t, got, `"optional_roots": ["log-archive-workload"]`)
		assert.Contains(t, got, `"policy": "p11"`)

		got, err = ledgerGroup.withholdFile(policyDeclFile, files[policyDeclFile])
		require.NoError(t, err)
		assert.Contains(t, got, `"unplaced": true`)
		assert.Equal(t, 6, strings.Count(got, `"policy": "p`), "常設の5組と受けの1組だけが残る")
		assert.Contains(t, got, `"policy": "p6"`)
	})

	t.Run("外すものか、宣言の行が無ければ errShape", func(t *testing.T) {
		t.Parallel()

		_, err := findingGroup.withholdFile(ledgerMain, "locals {\n  a = 1\n}\n")
		require.ErrorIs(t, err, errShape)

		without, err := findingGroup.withholdFile(policyDeclFile, files[policyDeclFile])
		require.NoError(t, err)
		_, err = findingGroup.withholdFile(policyDeclFile, without)
		require.ErrorIs(t, err, errShape)
	})
}

func Test_auditGroup_restoreFile(t *testing.T) {
	t.Parallel()

	files := completeFiles()

	for _, g := range auditGroups {
		for _, file := range g.changed() {
			t.Run(g.name+"を "+file+" へ戻すと、元の字面になる", func(t *testing.T) {
				t.Parallel()

				off, err := g.withholdFile(file, files[file])
				require.NoError(t, err)
				require.NotEqual(t, files[file], off)

				got, err := g.restoreFile(file, off, files[file])
				require.NoError(t, err)
				assert.Equal(t, files[file], got)

				_, err = g.restoreFile(file, files[file], files[file])
				require.ErrorIs(t, err, errShape)
			})
		}
	}
}

func Test_auditGroup_torn(t *testing.T) {
	t.Parallel()

	files := completeFiles()

	for _, g := range auditGroups {
		got, err := g.torn(opened(t, files), true)
		require.NoError(t, err)
		assert.Empty(t, got, g.name)

		for _, file := range g.changed() {
			half := maps.Clone(files)
			half[file], err = g.withholdFile(file, files[file])
			require.NoError(t, err)

			got, err := g.torn(opened(t, half), true)
			require.NoError(t, err)
			require.NotEmpty(t, got, file)
			assert.Contains(t, got[0], file)
		}
	}

	off := maps.Clone(files)
	off[ledgerMain] = strings.Replace(files[ledgerMain], `audit_reader_account_id = "s"`, "audit_reader_account_id = null", 1)
	bad, err := readerGroup.torn(opened(t, off), true)
	require.NoError(t, err)
	require.Len(t, bad, 1)
	assert.Contains(t, bad[0], "null")

	off[ledgerMain], err = readerGroup.withholdFile(ledgerMain, files[ledgerMain])
	require.NoError(t, err)

	off[policyDeclFile] = strings.Replace(files[policyDeclFile], `"optional_roots": []`, `"optional_roots": ["dev"]`, 1)
	bad, err = readerGroup.torn(opened(t, off), false)
	require.NoError(t, err)
	require.Len(t, bad, 1, "外した形でも完成の形でもない例外")
	assert.Contains(t, bad[0], policyDeclFile)

	gone := maps.Clone(files)
	delete(gone, ledgerGroup.files[0])
	got, err := ledgerGroup.torn(opened(t, gone), true)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], ledgerGroup.files[0])

	bare := opened(t, files)
	require.NoError(t, withholdAudit(bare, bare.read, auditGroups))

	for _, g := range auditGroups {
		got, err := g.torn(bare, false)
		require.NoError(t, err)
		assert.Empty(t, got, g.name)
	}
}

func Test_auditGroup_changed(t *testing.T) {
	t.Parallel()

	assert.Equal(t, []string{policyDeclFile, ledgerMain}, readerGroup.changed())
	assert.Equal(t, []string{"a"}, auditGroup{cuts: []auditCut{{"a", nil}, {"a", nil}}}.changed())
}

func Test_withholdAudit(t *testing.T) {
	t.Parallel()

	t.Run("すべての組を外し、台帳だけのテストを消す", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, completeFiles())
		require.NoError(t, withholdAudit(tr, tr.read, auditGroups))
		assert.True(t, tr.removed[ledgerGroup.files[0]])

		for file := range tr.edits {
			if file != policyDeclFile {
				assert.NotContains(t, tr.edits[file], "ops_ledger", file)
			}
		}

		got, err := withheldGroups(tr.read)
		require.NoError(t, err)
		assert.Equal(t, groupNames(auditGroups), groupNames(got))
	})

	t.Run("外したものを戻しても元の字面にならなければ errShape", func(t *testing.T) {
		t.Parallel()

		// 項目が入れ物の始まりの行に在ると、行の単位で外せず、戻せない。
		files := completeFiles()
		files[ledgerMain] = "locals {\n  audit_evidence_writers = { guardduty = {} }\n  guardduty_finding_account_ids = []\n}\n"
		tr := opened(t, files)
		require.ErrorIs(t, withholdAudit(tr, tr.read, []auditGroup{findingGroup}), errShape)
	})

	for name, change := range map[string][2]string{
		"外す行を人が変えていた":          {`"policy": "p4"`, `"policy": "mine"`},
		"外す module に人が行を足していた": {`          {"target": "module.ops_ledger.module.ledger.`, `          {"target": "module.audit_evidence.module.guardduty_landing[0].aws_s3_bucket.mine", "policy": "mine"},` + "\n" + `          {"target": "module.ops_ledger.module.ledger.`},
	} {
		t.Run(name+"なら、完成の木から戻せないので errShape", func(t *testing.T) {
			t.Parallel()

			files, complete := completeFiles(), completeFiles()
			files[policyDeclFile] = strings.Replace(files[policyDeclFile], change[0], change[1], 1)
			require.NotEqual(t, complete[policyDeclFile], files[policyDeclFile])

			from := func(file string) (string, error) { return complete[file], nil }
			require.ErrorIs(t, withholdAudit(opened(t, files), from, []auditGroup{findingGroup}), errShape)
		})
	}

	t.Run("消すテストが無ければ errShape", func(t *testing.T) {
		t.Parallel()

		files := completeFiles()
		delete(files, ledgerGroup.files[0])
		tr := opened(t, files)
		require.ErrorIs(t, withholdAudit(tr, tr.read, []auditGroup{ledgerGroup}), errShape)
	})
}

func Test_restoreAudit(t *testing.T) {
	t.Parallel()

	root := repo(t, completeFiles())
	complete := head(t, root)

	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)
	require.NoError(t, withholdAudit(tr, tr.read, auditGroups))
	require.NoError(t, tr.write())
	commitAll(t, root)

	tr, err = openTree(root, runGit(root))
	require.NoError(t, err)

	// 1つずつ戻しても、残りは外れたまま。
	require.NoError(t, restoreAudit(tr, complete, []auditGroup{findingGroup}))
	got, err := withheldGroups(tr.read)
	require.NoError(t, err)
	assert.Equal(t, groupNames([]auditGroup{readerGroup, ledgerGroup}), groupNames(got))

	require.NoError(t, restoreAudit(tr, complete, []auditGroup{readerGroup, ledgerGroup}))
	require.NoError(t, tr.write())

	want := completeFiles()
	for file := range auditFixture() {
		assert.Equal(t, want[file], readFile(t, root, file), file)
	}

	assert.JSONEq(t, want[policyDeclFile], readFile(t, root, policyDeclFile))
	require.ErrorIs(t, restoreAudit(tr, complete, []auditGroup{readerGroup}), errShape)
}

func Test_withheldGroups(t *testing.T) {
	t.Parallel()

	files := completeFiles()
	read := func(src string) func(string) (string, error) { return func(string) (string, error) { return src, nil } }

	got, err := withheldGroups(read(files[ledgerMain]))
	require.NoError(t, err)
	assert.Empty(t, got)

	off, err := readerGroup.withholdFile(ledgerMain, files[ledgerMain])
	require.NoError(t, err)
	got, err = withheldGroups(read(off))
	require.NoError(t, err)
	assert.Equal(t, []string{readerGroup.name}, groupNames(got))

	_, err = withheldGroups(read("a {"))
	require.ErrorIs(t, err, errShape)
}

func Test_heldGroups(t *testing.T) {
	t.Parallel()

	root := repo(t, completeFiles())
	complete := head(t, root)
	require.NoError(t, run([]string{"apply", "-keep", "log-archive"}, root, runGit(root), &strings.Builder{}))
	commitAll(t, root)
	closed := head(t, root)

	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)

	got, added, err := heldGroups(tr, "", []string{"security"})
	require.NoError(t, err)
	assert.Empty(t, got, "log-archive が無い")
	assert.Empty(t, added)

	got, added, err = heldGroups(tr, "", []string{"log-archive"})
	require.NoError(t, err)
	assert.Equal(t, groupNames(auditGroups), groupNames(got))

	require.NoError(t, restoreAudit(tr, complete, []auditGroup{findingGroup, readerGroup}))
	require.NoError(t, tr.write())
	commitAll(t, root)

	tr, err = openTree(root, runGit(root))
	require.NoError(t, err)

	got, added, err = heldGroups(tr, "", []string{"log-archive"})
	require.NoError(t, err)
	assert.Equal(t, []string{ledgerGroup.name}, groupNames(got))
	assert.Empty(t, added)

	got, added, err = heldGroups(tr, closed, []string{"log-archive"})
	require.NoError(t, err)
	assert.Equal(t, []string{ledgerGroup.name}, groupNames(got))
	assert.Equal(t, []string{findingGroup.name, readerGroup.name}, groupNames(added), "見終えた commit の後に戻したもの")
}

func Test_auditFiles(t *testing.T) {
	t.Parallel()

	got := auditFiles()
	assert.True(t, slices.IsSorted(got))

	want := auditFixture()
	maps.DeleteFunc(want, func(file, _ string) bool {
		return !strings.HasPrefix(file, ledgerWorkload) || file == ledgerGroup.files[0]
	})
	assert.ElementsMatch(t, slices.Collect(maps.Keys(want)), got)
}

func Test_keptGroups(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		kept, want []string
	}{
		{nil, nil},
		{[]string{"log-archive"}, []string{findingGroup.name, readerGroup.name, ledgerGroup.name}},
		{[]string{"log-archive", "security"}, []string{readerGroup.name, ledgerGroup.name}},
		{[]string{"log-archive", "security", "dev"}, []string{ledgerGroup.name}},
		{[]string{"log-archive", "security", "dev", "stg"}, []string{ledgerGroup.name}},
	} {
		assert.ElementsMatch(t, c.want, groupNames(keptGroups(c.kept)), c.kept)
	}
}

func Test_configKept(t *testing.T) {
	t.Parallel()

	assert.False(t, configKept(nil))
	assert.False(t, configKept([]string{"log-archive"}))
	assert.True(t, configKept([]string{"log-archive", "security"}))
}

func Test_withholdKept(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name  string
		kept  []string
		admin bool
	}{
		{"開始の木は、管理アカウントの account-baseline だけを外す", nil, false},
		{"log-archive だけの木は、監査の配線も外す", []string{"log-archive"}, false},
		{"security まで在る木は、管理アカウントの account-baseline を残す", []string{"log-archive", "security"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			gone := slices.DeleteFunc(pendingenvs.Members(), func(env string) bool { return slices.Contains(c.kept, env) })
			tr := opened(t, completeFiles())
			require.NoError(t, withholdKept(tr, scope{gone: gone, kept: c.kept}))

			main, err := tr.read(adminMain)
			require.NoError(t, err)
			assert.Equal(t, c.admin, strings.Contains(main, `module "account_baseline"`))

			got, err := withheldGroups(tr.read)
			require.NoError(t, err)
			assert.ElementsMatch(t, groupNames(keptGroups(c.kept)), groupNames(got))
		})
	}
}

func Test_plainAudit(t *testing.T) {
	t.Parallel()

	main := auditMain
	plain := func(src string, groups []auditGroup) string {
		got, err := plainAudit(ledgerMain, src, main, groups, nil)
		require.NoError(t, err)

		return got
	}

	t.Run("外している組と detector の値の違いは出ない", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, plain(main, nil), plain(strings.Replace(main, "0123456789abcdef0123456789abcdef", "ffffffffffffffffffffffffffffffff", 1), nil))

		for _, g := range auditGroups {
			off, err := g.withholdFile(ledgerMain, main)
			require.NoError(t, err)
			assert.Equal(t, plain(main, []auditGroup{g}), plain(off, []auditGroup{g}), g.name)
			assert.NotEqual(t, plain(main, nil), plain(off, nil), g.name)
		}
	})

	t.Run("見終えた後に戻したものは、完成の木と同じなら違いに出ず、変えた所は出る", func(t *testing.T) {
		t.Parallel()

		off, err := readerGroup.withholdFile(ledgerMain, main)
		require.NoError(t, err)

		then, err := plainAudit(ledgerMain, off, main, nil, []auditGroup{readerGroup})
		require.NoError(t, err)
		now, err := plainAudit(ledgerMain, main, main, nil, []auditGroup{readerGroup})
		require.NoError(t, err)
		assert.Equal(t, now, then)

		changed, err := plainAudit(ledgerMain, strings.Replace(main, `audit_reader_account_id = "s"`, `audit_reader_account_id = "x"`, 1), main, nil, []auditGroup{readerGroup})
		require.NoError(t, err)
		assert.NotEqual(t, then, changed)
	})

	t.Run("ほかの違いは残る", func(t *testing.T) {
		t.Parallel()
		assert.NotEqual(t, plain(main, nil), plain(strings.Replace(main, "ap-northeast-1", "us-east-1", 1), nil), "detector のリージョン")
		assert.NotEqual(t, plain(main, auditGroups), plain(strings.Replace(main, "account_ids = {}", "account_ids = null", 1), auditGroups))
	})

	t.Run("読めなければ誤りを返す", func(t *testing.T) {
		t.Parallel()

		_, err := plainAudit(ledgerMain, "a {", main, auditGroups, nil)
		require.ErrorIs(t, err, errShape)
	})
}

func Test_maskDetectors(t *testing.T) {
	t.Parallel()

	got, err := maskDetectors(auditMain)
	require.NoError(t, err)
	assert.Equal(t, strings.Replace(auditMain, fixtureDetector, "ID", 1), got)

	const without = "locals {\n  a = 1\n}\n"

	got, err = maskDetectors(without)
	require.NoError(t, err)
	assert.Equal(t, without, got)

	_, err = maskDetectors("a {")
	require.ErrorIs(t, err, errShape)
}
