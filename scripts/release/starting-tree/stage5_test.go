package main

import (
	"bytes"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

// tidyFiles は、段1 から段5 までが読むものをそろえた完成の木です。段3 が信頼するリポジトリを替えないよう、管理アカウントとメンバーで同じにします。
func tidyFiles() map[string]string {
	f := rootsFiles()
	f[adminIdentity] = strings.Replace(f[adminIdentity], `{ owner = "now" }`, `{ owner = "old" }`, 1)
	f[policyDeclFile] = strings.Replace(f[policyDeclFile], `"policy_plan": {`, `"policy_plan": { `+protectedDecl, 1)

	return f
}

// tidiableRepo は、keep の env を置き終え、env の段4 までを道具で作って commit した木です。change は、段4 の後に当てます。
func tidiableRepo(t *testing.T, env, keep string, change changeTree) (root, complete string) {
	t.Helper()

	root, complete = foundedRepoOf(t, tidyFiles(), env, keep)
	require.NoError(t, run([]string{"stage", "-env", env, "-stage", "3", "-confirmed"}, root, runGit(root), &bytes.Buffer{}))

	for file, mark := range map[string]string{environmentsFile: `,\s*"bringing_up_reviewers": \[[^\]]*\]`, branchesFile: `,\s*"bringing_up": true`} {
		src := readFile(t, root, file)
		after := regexp.MustCompile(mark).ReplaceAllString(src, "")
		require.NotEqual(t, src, after)
		writeAll(t, root, map[string]string{file: after})
	}

	commitAll(t, root)
	require.NoError(t, run(closeArgs(env, complete, "-confirmed"), root, runGit(root), &bytes.Buffer{}))

	if change != nil {
		change(t, root)
	}

	commitAll(t, root)

	return root, complete
}

func tidiableTree(t *testing.T, env, keep string, change changeTree) (*tree, string) {
	t.Helper()

	root, complete := tidiableRepo(t, env, keep, change)
	tr, err := openTree(root, runGit(root))
	require.NoError(t, err)

	return tr, complete
}

func tidyArgs(env string, more ...string) []string {
	return append([]string{"stage", "-env", env, "-stage", "5"}, more...)
}

func Test_tidyAccount(t *testing.T) {
	t.Parallel()

	for env, keep := range map[string]string{
		"log-archive": "", "security": "log-archive", "dev": "log-archive,security", "stg": "log-archive,security,dev",
	} {
		t.Run(env+" の段5 の後は、env を置き終えた木と同じになる", func(t *testing.T) {
			t.Parallel()

			root, _ := tidiableRepo(t, env, keep, nil)

			var out bytes.Buffer
			require.NoError(t, run(tidyArgs(env, "-confirmed"), root, runGit(root), &out))
			assert.Contains(t, out.String(), "段5 の変更を作りました")
			assert.True(t, strings.HasPrefix(lastLine(out.String()), "残りの段: "))
			commitAll(t, root)

			want := repo(t, tidyFiles())
			require.NoError(t, run([]string{"apply", "-keep", strings.TrimPrefix(keep+","+env, ",")}, want, runGit(want), &bytes.Buffer{}))
			unnameAdmin(t, want)
			commitAll(t, want)

			files := trackedFiles(t, want)
			require.Equal(t, files, trackedFiles(t, root))

			for _, f := range files {
				if path.Ext(f) == ".json" {
					assert.JSONEq(t, readFile(t, want, f), readFile(t, root, f), f)
				} else {
					// ブロックを外す道具は、ファイルの終わりの改行を1つにそろえる。
					assert.Equal(t, strings.TrimRight(readFile(t, want, f), "\n"), strings.TrimRight(readFile(t, root, f), "\n"), f)
				}
			}
		})
	}

	t.Run("prd は、予告を通らない文の宣言も消す", func(t *testing.T) {
		t.Parallel()

		root, _ := tidiableRepo(t, "prd", "log-archive,security,dev,stg", nil)
		require.Contains(t, readFile(t, root, policyDeclFile), "DenyUnusedRegions")

		var out bytes.Buffer
		require.NoError(t, run(tidyArgs("prd", "-confirmed"), root, runGit(root), &out))
		assert.NotContains(t, readFile(t, root, policyDeclFile), "DenyUnusedRegions")
		assert.Contains(t, lastLine(out.String()), "残りの段: 運用の台帳")

		main := "env/prd/identity/" + rootMain
		assert.Equal(t, strings.Count(tidyFiles()[main], "provision_service = true"), strings.Count(readFile(t, root, main), "provision_service = true"))
	})

	t.Run("確かめた印が無ければ、確かめることを並べて errUnconfirmed", func(t *testing.T) {
		t.Parallel()

		root, _ := tidiableRepo(t, "dev", "log-archive,security", nil)

		var out bytes.Buffer
		require.ErrorIs(t, run(tidyArgs("dev"), root, runGit(root), &out), errUnconfirmed)
		saysUntried(t, out.String())
		assert.Contains(t, out.String(), "段4 の変更を admin へ昇格")
		assert.Contains(t, out.String(), "その後に develop へ昇格")
		assert.Contains(t, out.String(), "service = { state_keys = local.service_state_keys }")
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("dry-run は、確かめた印が無くても計画と残りの段を出し、何も書かない", func(t *testing.T) {
		t.Parallel()

		root, _ := tidiableRepo(t, "dev", "log-archive,security", nil)

		var out bytes.Buffer
		require.NoError(t, run(tidyArgs("dev", "-dry-run"), root, runGit(root), &out))
		assert.Contains(t, out.String(), "変える: "+adminProvidersFile)
		assert.True(t, strings.HasPrefix(lastLine(out.String()), "残りの段: "))
		assert.Empty(t, changedFiles(t, root))
	})

	t.Run("ほかの env を手放す許可が残るなら、名指して errNotReady で、何も書かない", func(t *testing.T) {
		t.Parallel()

		const other = "module.state_backend_stg.aws_s3_bucket.x"

		root, _ := tidiableRepo(t, "dev", "log-archive,security", replaced(policyDeclFile, `"admin-identity": [`, `"admin-identity": [{"address": "`+other+`"}, `))
		err := run(tidyArgs("dev", "-confirmed"), root, runGit(root), &bytes.Buffer{})
		require.ErrorIs(t, err, errNotReady)
		require.ErrorContains(t, err, other)
		assert.Empty(t, changedFiles(t, root))
	})

	for name, more := range map[string][]string{"-issue": {"-issue", "12"}, "-seen": {"-seen", "x"}} {
		t.Run(name+" が在れば errUsage", func(t *testing.T) {
			t.Parallel()
			require.ErrorIs(t, run(tidyArgs("prd", more...), t.TempDir(), nil, &bytes.Buffer{}), errUsage)
		})
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")

	return lines[len(lines)-1]
}

func trackedFiles(t *testing.T, root string) []string {
	t.Helper()

	out, err := runGit(root)("ls-files", "-z")
	require.NoError(t, err)

	files := split0(out)
	slices.Sort(files)

	return files
}

func Test_readyToTidy(t *testing.T) {
	t.Parallel()

	t.Run("段4 を終えた木では始められる", func(t *testing.T) {
		t.Parallel()

		tr, _ := tidiableTree(t, "dev", "log-archive,security", nil)
		require.NoError(t, readyToTidy(tr, "dev"))
	})

	t.Run("段4 を飛ばした木は errNotReady", func(t *testing.T) {
		t.Parallel()

		err := readyToTidy(closableTree(t, "dev", nil), "dev")
		require.ErrorIs(t, err, errNotReady)
		require.ErrorContains(t, err, bootstrappingName)
	})

	t.Run("段5 を2回は始められない", func(t *testing.T) {
		t.Parallel()

		root, _ := tidiableRepo(t, "dev", "log-archive,security", nil)
		require.NoError(t, run(tidyArgs("dev", "-confirmed"), root, runGit(root), &bytes.Buffer{}))
		commitAll(t, root)
		require.ErrorIs(t, run(tidyArgs("dev", "-confirmed"), root, runGit(root), &bytes.Buffer{}), errNotReady)
	})

	for name, c := range map[string]struct {
		change changeTree
		want   string
	}{
		"宣言に残っている":            {replaced(pendingenvs.DeclFile, `"stg"`, `"dev", "stg"`), pendingKey},
		"ほかの env の手放しが在る":     {appended(adminIdentity, "\nremoved {\n  from = module.state_backend_stg\n}\n"), "removed module.state_backend_stg"},
		"取り込みの切り替えが有効":        {replaced("env/dev/identity/imports.tf", "default = false", "default = true"), "env/dev/identity/imports.tf"},
		"立ち上げの間だけのファイルが残る":    {written(bootstrapProvidersTest, "run \"x\" {}\n"), bootstrapProvidersTest},
		"env の plan の検査の行が無い": {replaced(checksFile, `"plan_env": "dev"`, `"plan_env": "x"`), checksFile},
	} {
		t.Run(name+"なら、名指して errNotReady", func(t *testing.T) {
			t.Parallel()

			tr, _ := tidiableTree(t, "dev", "log-archive,security", c.change)
			err := readyToTidy(tr, "dev")
			require.ErrorIs(t, err, errNotReady)
			require.ErrorContains(t, err, c.want)
		})
	}
}

func Test_releasedProblems(t *testing.T) {
	t.Parallel()

	const (
		keep     = "  lifecycle {\n    destroy = false\n  }\n"
		pair     = "removed {\n  from = module.state_backend_dev\n" + keep + "}\nremoved {\n  from = module.deployment_identity_dev\n" + keep + "}\n"
		provider = "provider \"aws\" {\n  alias  = \"dev\"\n  region = \"r\"\n}\n"
	)

	for name, c := range map[string]struct {
		src  string
		want []string
	}{
		"組と provider だけ":        {pair + provider, nil},
		"1つも無い":                 {"", []string{"provider の alias dev", "removed module.state_backend_dev", "removed module.deployment_identity_dev"}},
		"片方が2つ":                 {pair + "removed {\n  from = module.state_backend_dev\n" + keep + "}\n" + provider, []string{"module.state_backend_dev が 2 個"}},
		"ほかの env の module":      {pair + provider + "removed {\n  from = module.state_backend_stg\n" + keep + "}\n", []string{"手放すものでない removed module.state_backend_stg"}},
		"読めない from":             {pair + provider + "removed {\n  from = aws_s3_bucket.x\n" + keep + "}\n", []string{"手放すものでない removed "}},
		"実体を消す removed":         {strings.Replace(pair, "= false", "= true", 1) + provider, []string{"removed module.state_backend_dev が 0 個", "destroy が false でない"}},
		"role を引き受ける provider":  {pair + "provider \"aws\" {\n  alias = \"dev\"\n  assume_role {}\n}\n", []string{"provider の alias dev が 0 個", "role を引き受けたまま"}},
		"profile を足した provider": {pair + strings.Replace(provider, "}", "  profile = \"p\"\n}", 1), []string{"provider の alias dev が 0 個", "ほかの設定が在る"}},
		"一時の module が残る":        {pair + provider + "module \"state_backend_dev\" {}\n", []string{"手放すものでない module.state_backend_dev"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := releasedProblems(opened(t, map[string]string{adminIdentity: "locals {}\n" + c.src}), "dev")
			require.NoError(t, err)
			require.Len(t, got, len(c.want))

			for i, want := range c.want {
				assert.Contains(t, got[i], want)
			}
		})
	}
}

func Test_releasedName(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]string{
		"removed {\n  from = module.state_backend_dev\n  lifecycle {\n    destroy = false\n  }\n}": "removed module.state_backend_dev",
		"removed {\n  from = module.state_backend_dev\n}":                                          "removed module.state_backend_dev（destroy が false でない）",
		"provider \"aws\" {\n  alias  = \"dev\"\n  region = \"r\"\n}":                              "provider の alias dev",
		"provider \"aws\" {\n  alias = \"dev\"\n  assume_role {}\n}":                               "provider の alias dev（role を引き受けたまま）",
		"provider \"aws\" {\n  alias = \"dev\"\n}":                                                 "provider の alias dev（alias と region のほかの設定が在る）",
		"module \"state_backend_dev\" {}":                                                          "module.state_backend_dev",
		"provider \"aws\" {\n  region = \"r\"\n}":                                                  "",
		"locals {}": "",
	} {
		parsed, err := parseHCL(src + "\n")
		require.NoError(t, err)
		assert.Equal(t, want, releasedName(parsed.Blocks[0]), src)
	}
}

func Test_plainProvider(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]bool{
		"alias = \"a\"\nregion = \"r\"": true, "alias = \"a\"": false, "alias = \"a\"\nregion = \"r\"\nprofile = \"p\"": false,
		"alias = \"a\"\nregion = \"r\"\ndefault_tags {}": false,
	} {
		parsed, err := parseHCL("provider \"aws\" {\n" + body + "\n}\n")
		require.NoError(t, err)
		assert.Equal(t, want, plainProvider(parsed.Blocks[0]), body)
	}
}

func Test_releasedModule(t *testing.T) {
	t.Parallel()

	for src, want := range map[string]string{
		"from = module.a":               "module.a",
		"from = module.a.aws_kms_key.b": "",
		"from = module.a[\"b\"]":        "",
		"from = aws_kms_key.b":          "",
		"from = \"module.a\"":           "",
		"to = module.a":                 "",
	} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()

			body, err := parseHCL("removed {\n  " + src + "\n}\n")
			require.NoError(t, err)
			require.IsType(t, &hclsyntax.Block{}, body.Blocks[0])
			assert.Equal(t, want, releasedModule(body.Blocks[0]))
		})
	}
}

func Test_removedBlocks(t *testing.T) {
	t.Parallel()

	for _, env := range pendingenvs.Members() {
		t.Run(env+" の段4 が置いた block を、過不足なく指す", func(t *testing.T) {
			t.Parallel()

			before := foundationFiles()[adminIdentity]
			got, err := dropBlocks(before+fill(removedText, map[string]string{"env": env, "n": identifier(env)}), removedBlocks(env))
			require.NoError(t, err)
			assert.Equal(t, before, got)
		})
	}
}

func Test_memberProvider(t *testing.T) {
	t.Parallel()

	got, err := dropBlocks(adminProviders+"\n"+fill(releasedProviderText, map[string]string{"e": "dev", "r": `"x"`}), []block{memberProvider("dev")})
	require.NoError(t, err)
	assert.Equal(t, adminProviders, got)
}

func Test_mockBlocks(t *testing.T) {
	t.Parallel()

	src := foundationFiles()[adminImportsTest]
	ids, err := mockIDs(src, "log-archive")
	require.NoError(t, err)
	mocked, err := addMemberMock(src, `"x"`, "log-archive", ids)
	require.NoError(t, err)

	got, err := dropBlocks(mocked, mockBlocks("log-archive"))
	require.NoError(t, err)
	assert.Equal(t, src, got)
}

func Test_tidyDeclaration(t *testing.T) {
	t.Parallel()

	decl := func(rows string) string {
		return `{"policy_plan": {"stateful_protection": {"allow": {` + rows + `}}}}`
	}

	t.Run("許可が在れば、消した宣言に替える", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{policyDeclFile: decl(`"admin-identity": [{"address": "module.state_backend_dev.a.b"}]`)})
		require.NoError(t, tidyDeclaration(tr, "dev"))
		assert.JSONEq(t, decl(""), tr.edits[policyDeclFile])
	})

	t.Run("当て終えた許可が先に消えていれば、何も変えない", func(t *testing.T) {
		t.Parallel()

		tr := opened(t, map[string]string{policyDeclFile: decl("")})
		require.NoError(t, tidyDeclaration(tr, "dev"))
		assert.Empty(t, tr.edits)
	})
}

func Test_keepsResources(t *testing.T) {
	t.Parallel()

	for inner, want := range map[string]bool{
		"lifecycle {\n    destroy = false\n  }\n": true,
		"lifecycle {\n    destroy = true\n  }\n":  false,
		"lifecycle {\n    destroy = var.x\n  }\n": false,
		"lifecycle {}\n":                         false,
		"":                                       false,
		"provisioner \"x\" {}\n  lifecycle {}\n": false,
	} {
		body, err := parseHCL("removed {\n  from = module.a\n  " + inner + "}\n")
		require.NoError(t, err)
		assert.Equal(t, want, keepsResources(body.Blocks[0]), inner)
	}
}

func Test_closedImportProblems(t *testing.T) {
	t.Parallel()

	const file = "env/dev/identity/imports.tf"

	for name, c := range map[string]struct {
		files map[string]string
		want  string
	}{
		"戻してある":          {map[string]string{file: "variable \"import_bootstrap\" {\n  default = false\n}\n"}, ""},
		"戻していない":         {map[string]string{file: "variable \"import_bootstrap\" {\n  default = true\n}\n"}, "false ではありません"},
		"切り替えが無い":        {map[string]string{file: "locals {}\n"}, "false ではありません"},
		"別のファイルにも在る":     {map[string]string{file: "variable \"import_bootstrap\" {\n  default = false\n}\n", "env/dev/identity/more.tf": "variable \"import_bootstrap\" {\n  default = false\n}\n"}, "2 個在ります"},
		"imports.tf が無い": {map[string]string{"a": ""}, "がありません"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := closedImportProblems(opened(t, c.files), "dev")
			require.NoError(t, err)

			if c.want == "" {
				assert.Empty(t, got)

				return
			}

			require.Len(t, got, 1)
			assert.Contains(t, got[0], c.want)
		})
	}
}

func Test_dropAllowances(t *testing.T) {
	t.Parallel()

	const (
		closing = `{"policy": "deny-enable-region", "statement": "DenyUnusedRegions"}, {"policy": "deny-bootstrap-role", "statement": "DenyOrganizationAccountAccessRole"}`
		other   = `{"policy": "deny-enable-region", "statement": "Other"}`
	)

	decl := func(allow, exceptions string) string {
		return `{"policy_plan": {"stateful_protection": {"allow": {` + allow + `}}, "organization_baseline": {"prod_without_preview": [` + exceptions + `]}}}`
	}
	row := func(module string) string { return `{"address": "module.` + module + `.aws_s3_bucket.b"}` }

	for name, c := range map[string]struct{ env, src, want string }{
		"env の行だけなら、鍵ごと消す":     {"dev", decl(`"admin-identity": [`+row("state_backend_dev")+`, `+row("deployment_identity_dev")+`]`, ""), decl("", "")},
		"ほかの行は残す":              {"dev", decl(`"x": [], "admin-identity": [`+row("state_backend")+`, `+row("state_backend_dev")+`]`, ""), decl(`"x": [], "admin-identity": [`+row("state_backend")+`]`, "")},
		"許可が先に消えて空の鍵だけなら、鍵も消す": {"dev", decl(`"admin-identity": []`, ""), decl("", "")},
		"prd は、閉じる文だけを消す":      {"prd", decl("", closing+", "+other), decl("", other)},
		"prd でなければ、文の宣言を変えない":  {"dev", decl("", closing), decl("", closing)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := dropAllowances(c.src, c.env)
			require.NoError(t, err)
			assert.JSONEq(t, c.want, got)
		})
	}

	t.Run("許可の一覧が無ければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := dropAllowances(`{"policy_plan": {}}`, "dev")
		require.ErrorIs(t, err, errShape)
	})
}

func Test_releases(t *testing.T) {
	t.Parallel()

	for address, want := range map[string]bool{
		"module.state_backend_dev.module.s3.aws_s3_bucket.this": true,
		"module.deployment_identity_dev.aws_iam_role.a":         true,
		"module.state_backend_dev2.aws_s3_bucket.this":          false,
		"module.state_backend.aws_s3_bucket.this":               false,
	} {
		t.Run(address, func(t *testing.T) {
			t.Parallel()

			got, err := releases(`{"address": "`+address+`"}`, "dev")
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

func Test_closes(t *testing.T) {
	t.Parallel()

	for row, want := range map[string]bool{
		`{"policy": "deny-enable-region", "statement": "DenyUnusedRegions"}`:                  true,
		`{"policy": "deny-bootstrap-role", "statement": "DenyOrganizationAccountAccessRole"}`: true,
		`{"policy": "deny-bootstrap-role", "statement": "DenyUnusedRegions"}`:                 false,
		`{"policy": "x"}`: false,
	} {
		t.Run(row, func(t *testing.T) {
			t.Parallel()

			got, err := closes("", row)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	t.Run("object でなければ errShape", func(t *testing.T) {
		t.Parallel()
		_, err := closes("", `"x"`)
		require.ErrorIs(t, err, errShape)
	})
}

func Test_provisionRoot(t *testing.T) {
	t.Parallel()

	t.Run("払い出しの項目とテストを、完成の木の形へ戻す", func(t *testing.T) {
		t.Parallel()

		tr, complete := tidiableTree(t, "dev", "log-archive,security", nil)
		require.NoError(t, provisionRoot(tr, complete, "dev"))

		files := tidyFiles()
		for _, f := range []string{rootImportsTest, rootPolicyInput} {
			assert.Equal(t, files["env/dev/identity/"+f], tr.edits["env/dev/identity/"+f], f)
		}

		// 台帳の鍵の引き当ては、台帳の段まで止めたままにする。
		assert.Equal(t, strings.Replace(files["env/dev/identity/"+rootMain], "ops_ledger_key_lookup = true", "ops_ledger_key_lookup = false", 1), tr.edits["env/dev/identity/"+rootMain])
	})

	t.Run("払い出しを既に始めた root は errShape", func(t *testing.T) {
		t.Parallel()

		tr, complete := tidiableTree(t, "dev", "log-archive,security", replacedAll("env/dev/identity/"+rootMain, "provision_service = false", "provision_service = true"))
		require.ErrorIs(t, provisionRoot(tr, complete, "dev"), errShape)
	})
}

func Test_remainingStages(t *testing.T) {
	t.Parallel()

	t.Run("まだ足していない env が在れば、名指す", func(t *testing.T) {
		t.Parallel()

		tr, _ := tidiableTree(t, "dev", "log-archive,security", nil)
		got, err := remainingStages(tr)
		require.NoError(t, err)

		for _, env := range []string{"stg", "prd"} {
			assert.Contains(t, got, env)
		}

		assert.NotContains(t, got, "dev")
		assert.True(t, strings.HasSuffix(got, "その後に運用の台帳を置く監査の段 ledger、台帳の鍵の引き当てへ替えて立ち上げを終える監査の段 ledger-key"), got)
	})

	t.Run("監査の段は、それを要る env の直前に述べる", func(t *testing.T) {
		t.Parallel()

		for keep, want := range map[string]string{
			"log-archive":          "残りの段: 監査の段 config、security の段1 から段5、監査の段 reader、dev の段1 から段5、stg の段1 から段5、prd の段1 から段5、その後に運用の台帳",
			"log-archive,security": "残りの段: 監査の段 reader、dev の段1 から段5、stg の段1",
		} {
			tr, _ := auditTree(t, keep)
			got, err := remainingStages(tr)
			require.NoError(t, err)
			assert.True(t, strings.HasPrefix(got, want), got)
		}
	})

	t.Run("すべての env を足し終えていれば、台帳の段だけを述べる", func(t *testing.T) {
		t.Parallel()

		got, err := remainingStages(opened(t, completeFiles()))
		require.NoError(t, err)
		assert.Equal(t, "残りの段: 運用の台帳を置く監査の段 ledger、台帳の鍵の引き当てへ替えて立ち上げを終える監査の段 ledger-key", got)
	})
}

func Test_trustedService(t *testing.T) {
	t.Parallel()

	const file = "env/dev/identity/main.tf"

	of := func(t *testing.T, body string) (string, error) {
		t.Helper()

		tr := opened(t, map[string]string{file: "module \"deployment_identity\" {\n  source = \"" + usecaseSource("deployment_identity") + "\"\n" + body + "}\n"})

		return trustedService(tr, head(t, tr.root), "dev")
	}

	got, err := of(t, "  service = { github = { owner = \"o\" } }\n")
	require.NoError(t, err)
	assert.Equal(t, `{ github = { owner = "o" } }`, got)

	_, err = of(t, "")
	require.ErrorIs(t, err, errShape)
}
