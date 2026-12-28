package main

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goodDecl は、goodNet・goodTab と食い違わない宣言です。各ケースは、この字面の1か所を置き換えて壊す。
const goodDecl = `{
	"omit": [{"type": "aws_kms_alias", "reason": "別名"}],
	"usecases": [
		{
			"name": "net", "form": "diagram", "calls": ["net"], "other_calls": "同じ構成",
			"parts": [
				{"id": "aws_vpc.main", "match": {"type": "aws_vpc"}, "attrs": ["cidr_block"]},
				{"id": "aws_subnet.${tier}_${az}", "match": {"type": "aws_subnet"}, "each": {"value": "key", "pattern": "^(?P<tier>[a-z]+)-(?P<az>.+)$"}, "in": ["aws_vpc.main", "tv_aws_az.${az}"], "attrs": ["cidr_block"]},
				{"id": "aws_iam_role.writer", "label": "Role", "match": {"type": "aws_iam_role"}},
				{"id": "aws_cloudwatch_metric_alarm.all", "label": "Alarms", "match": {"type": "aws_cloudwatch_metric_alarm"}},
				{"id": "aws_cloudwatch_log_group.logs", "label": "Logs", "match": {"type": "aws_cloudwatch_log_group"}}
			],
			"outside": [{"id": "aws_sns_topic.ops", "label": "Topic", "reason": "外に在る"}],
			"lines": [
				{"from": "aws_iam_role.writer", "to": "aws_cloudwatch_log_group.logs", "label": "Writes", "proof": [
					{"match": {"type": "aws_iam_role_policy"}, "path": "role", "names": "from", "attr": "name"},
					{"match": {"type": "aws_iam_role_policy"}, "path": "policy", "names": "to", "attr": "name"}]},
				{"from": "aws_cloudwatch_metric_alarm.all", "to": "aws_sns_topic.ops", "proof": [{"in": "from", "path": "alarm_actions", "text": "ops-topic"}]},
				{"from": "aws_sns_topic.ops", "to": "aws_iam_role.writer", "label": "Assumes", "unverified": "値が無い"}
			],
			"omit": [{"type": "aws_kms_key", "address": ".key.", "reason": "線を描けない"}]
		},
		{"name": "tab", "form": "table", "calls": ["tab"], "parts": [{"label": "予算", "match": {"type": "aws_budgets_budget"}}]}
	]
}`

const goodNet = `{"resource_changes": [
	{"address": "data.aws_region.now", "mode": "data", "type": "aws_region", "change": {"after": null}},
	{"address": "module.net.aws_vpc.this", "mode": "managed", "type": "aws_vpc", "change": {"after": {"cidr_block": "10.0.0.0/16"}}},
	{"address": "module.net.aws_subnet.this[\"private-az1\"]", "mode": "managed", "type": "aws_subnet", "change": {"after": {"cidr_block": "10.0.1.0/24"}}},
	{"address": "module.net.aws_subnet.this[\"isolated-az1\"]", "mode": "managed", "type": "aws_subnet", "change": {"after": {"cidr_block": "10.0.2.0/24"}}},
	{"address": "module.net.aws_iam_role.this", "mode": "managed", "type": "aws_iam_role", "change": {"after": {"name": "writer"}}},
	{"address": "module.net.aws_iam_role_policy.this", "mode": "managed", "type": "aws_iam_role_policy", "change": {"after": {"role": "writer", "policy": "{\"Resource\":\"arn:aws:logs:r:a:log-group:/net/logs:*\"}"}}},
	{"address": "module.net.aws_cloudwatch_log_group.this", "mode": "managed", "type": "aws_cloudwatch_log_group", "change": {"after": {"name": "/net/logs"}}},
	{"address": "module.net.aws_cloudwatch_metric_alarm.a", "mode": "managed", "type": "aws_cloudwatch_metric_alarm", "change": {"after": {"alarm_actions": ["arn:aws:sns:r:a:ops-topic"]}}},
	{"address": "module.net.aws_cloudwatch_metric_alarm.b", "mode": "managed", "type": "aws_cloudwatch_metric_alarm", "change": {"after": {"alarm_actions": ["arn:aws:sns:r:a:ops-topic"]}}},
	{"address": "module.net.module.key.aws_kms_key.this", "mode": "managed", "type": "aws_kms_key", "change": {"after": {}}},
	{"address": "module.net.module.key.aws_kms_alias.this", "mode": "managed", "type": "aws_kms_alias", "change": {"after": {}}},
	{"address": "module.net_other.aws_vpc.this", "mode": "managed", "type": "aws_vpc", "change": {"after": {"cidr_block": "10.1.0.0/16"}}}
]}`

const goodTab = `{"resource_changes": [
	{"address": "module.tab[0].aws_budgets_budget.a", "mode": "managed", "type": "aws_budgets_budget", "change": {"after": {}}},
	{"address": "module.tab[0].aws_budgets_budget.b", "mode": "managed", "type": "aws_budgets_budget", "change": {"after": {}}}
]}`

// swap は、src の最後の old だけを repl に替える。old が無ければ、入力を壊せていないのでテストを落とす。
func swap(t *testing.T, src, old, repl string) string {
	t.Helper()
	i := strings.LastIndex(src, old)
	require.GreaterOrEqual(t, i, 0, "置き換える字面が無い")

	return src[:i] + repl + src[i+len(old):]
}

// rawDecl は、goodDecl の old を repl に置き換えた宣言を、確かめずに返します。
func rawDecl(t *testing.T, old, repl string) decl {
	t.Helper()
	var d decl
	require.NoError(t, json.Unmarshal([]byte(swap(t, goodDecl, old, repl)), &d))

	return d
}

func resources(t *testing.T, plan string) []resource {
	t.Helper()
	rs, err := parsePlan([]byte(plan))
	require.NoError(t, err)

	return rs
}

// tree は、dir の下のファイルの相対パスと中身を返します。
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		out[rel] = string(raw)

		return err
	}))

	return out
}

// gitRoot は、出力先を確かめる git のリポジトリの形をした、空の一時ディレクトリです。
func gitRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, exec.CommandContext(t.Context(), "git", "init", "-q", root).Run())

	return root
}

func put(t *testing.T, root, name, body string) {
	t.Helper()
	p := filepath.Join(root, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
}

// graphRoot は、graph の入力一式と、前の回の出力を置いた場所です。
func graphRoot(t *testing.T) string {
	t.Helper()
	root := gitRoot(t)
	put(t, root, "decl.json", goodDecl)
	put(t, root, "usecases/README.md", "")
	put(t, root, "usecases/net/main.tf", "")
	put(t, root, "usecases/tab/main.tf", "")
	put(t, root, "plans/net.json", goodNet)
	put(t, root, "plans/tab.json", goodTab)
	put(t, root, "tmp/graphs/before", "前の回の出力")

	return root
}

func Test_run(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("graph の旗がそろえば、材料を書く", func(t *testing.T) {
			t.Parallel()
			root := graphRoot(t)
			require.NoError(t, run(t.Context(), []string{"graph", "-decl", "decl.json", "-usecases", "usecases", "-inputs", "plans", "-out", "tmp/graphs"},
				deps{root: root, out: io.Discard, log: io.Discard}))
			assert.FileExists(t, filepath.Join(root, "tmp/graphs/pages.json"))
		})
		t.Run("draw の旗がそろえば、画像を書く", func(t *testing.T) {
			t.Parallel()
			root := drawRoot(t)
			require.NoError(t, run(t.Context(), []string{"draw", "-graphs", "tmp/graphs", "-iidfile", "tmp/image.iid", "-out", "tmp/images"},
				deps{root: root, out: io.Discard, log: io.Discard, tool: goodTool().command, samples: samples()}))
			assert.FileExists(t, filepath.Join(root, "tmp/images/a.svg"))
		})
		t.Run("page と check の旗がそろえば、公開の tar を書く", func(t *testing.T) {
			t.Parallel()
			root, d := siteRoot(t)
			require.NoError(t, run(t.Context(), []string{"page", "-graphs", "tmp/graphs", "-images", "tmp/images", "-usecases", "usecases",
				"-publish", "false", "-release", siteReleaseFile, "-out", "tmp/site"}, d))
			require.NoError(t, run(t.Context(), []string{"check", "-decl", "decl.json", "-site", "tmp/site",
				"-publish", "false", "-release", siteReleaseFile, "-out", siteTar}, d))
			assert.FileExists(t, filepath.Join(root, siteTar))
		})
		t.Run("page と check に公開の指定を渡せば、照合した版と commit のページを tar に入れる", func(t *testing.T) {
			t.Parallel()
			root, d := siteRoot(t)
			require.NoError(t, run(t.Context(), []string{"page", "-graphs", "tmp/graphs", "-images", "tmp/images", "-usecases", "usecases",
				"-publish", "true", "-release", siteReleaseFile, "-out", "tmp/site"}, d))
			check := []string{"check", "-decl", "decl.json", "-site", "tmp/site", "-publish", "true", "-release", siteReleaseFile, "-out", siteTar}
			require.NoError(t, run(t.Context(), check, d))
			raw, err := os.ReadFile(filepath.Join(root, siteTar))
			require.NoError(t, err)
			page := string(untarPage(t, raw))
			assert.Contains(t, page, "v1.2.4")
			assert.Contains(t, page, relSHA)
			assert.NotContains(t, page, previewWord)
			require.NoError(t, os.Remove(filepath.Join(root, siteReleaseFile)))
			require.ErrorIs(t, run(t.Context(), check, d), errRelease)
		})
		t.Run("released の旗がそろえば、版と commit を書く", func(t *testing.T) {
			t.Parallel()
			root, _, d := releasedDeps(t, goodRelease(t))
			require.NoError(t, run(t.Context(), []string{"released", "-out", relOut}, d))
			raw, err := os.ReadFile(filepath.Join(root, relOut))
			require.NoError(t, err)
			assert.Contains(t, string(raw), "v1.2.4")
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, args := range map[string][]string{
			"引数が無い":          nil,
			"知らない操作":         {"publish"},
			"知らない旗":          {"draw", "-x", "1"},
			"旗が足りない":         {"draw", "-graphs", "a", "-out", "b"},
			"commit を引数で渡した": {"released", "-out", "tmp/a.json", "-commit", relSHA},
			"公開の指定が無い":       {"check", "-decl", "a", "-site", "b", "-release", "c", "-out", "tmp/d"},
			"余分な引数がある":       {"draw", "-graphs", "a", "-iidfile", "b", "-out", "c", "d"},
		} {
			t.Run(name+"なら、使い方を返す", func(t *testing.T) {
				t.Parallel()
				require.ErrorIs(t, run(t.Context(), args, deps{root: t.TempDir(), out: io.Discard, log: io.Discard}), errUsage)
			})
		}
	})
}

func Test_runGraph(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("宣言と plan が合えば、前の出力を消して材料を書く", func(t *testing.T) {
			t.Parallel()
			root := graphRoot(t)
			var out bytes.Buffer
			require.NoError(t, runGraph(deps{root: root, out: &out}, "decl.json", "usecases", "plans", "tmp/graphs"))
			assert.Contains(t, out.String(), "usecase 2 件を見本の plan と照らし、図 1 件と表 1 件")
			entries, err := os.ReadDir(filepath.Join(root, "tmp/graphs"))
			require.NoError(t, err)
			names := make([]string, 0, len(entries))
			for _, e := range entries {
				names = append(names, e.Name())
			}
			assert.Equal(t, []string{"net.annotation.json", "net.tvg.json", "pages.json"}, names)
			d, err := parseDecl([]byte(goodDecl))
			require.NoError(t, err)
			want, err := buildAll(d, filepath.Join(root, "plans"))
			require.NoError(t, err)
			assert.Equal(t, want, tree(t, filepath.Join(root, "tmp/graphs")))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name                      string
			decl, usecases, plans, to string
			want                      error
		}{
			{"宣言が無い", "none.json", "usecases", "plans", "tmp/graphs", errInput},
			{"usecase の一覧が無い", "decl.json", "none", "plans", "tmp/graphs", errInput},
			{"plan のディレクトリが無い", "decl.json", "usecases", "none", "tmp/graphs", errInput},
			{"usecase の集合が違う", "decl.json", "more", "plans", "tmp/graphs", errPlan},
			{"plan が宣言と食い違う", "decl.json", "usecases", "swapped", "tmp/graphs", errPlan},
			{"出力先が tmp の外", "decl.json", "usecases", "plans", "docs", errUsage},
		} {
			t.Run(c.name+"なら落ち、前の出力に触らない", func(t *testing.T) {
				t.Parallel()
				root := graphRoot(t)
				for _, u := range []string{"net", "tab", "new"} {
					put(t, root, "more/"+u+"/main.tf", "")
				}
				put(t, root, "swapped/net.json", goodTab)
				put(t, root, "swapped/tab.json", goodNet)
				before := tree(t, root)
				require.ErrorIs(t, runGraph(deps{root: root, out: io.Discard}, c.decl, c.usecases, c.plans, c.to), c.want)
				assert.Equal(t, before, tree(t, root))
			})
		}
	})
}

func Test_buildAll(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("図の材料と、全部の usecase のページの材料を返す", func(t *testing.T) {
			t.Parallel()
			d, err := parseDecl([]byte(goodDecl))
			require.NoError(t, err)
			files, err := buildAll(d, filepath.Join(graphRoot(t), "plans"))
			require.NoError(t, err)
			assert.Len(t, files, 3)
			var g map[string][]string
			require.NoError(t, json.Unmarshal([]byte(files["net"+graphSuffix]), &g))
			assert.Equal(t, []string{"aws_cloudwatch_log_group.logs"}, g["aws_iam_role.writer"])
			var a annotation
			require.NoError(t, json.Unmarshal([]byte(files["net"+annotationSuffix]), &a))
			assert.Equal(t, map[string]string{"cidr_block": "10.0.0.0/16"}, a.Update["aws_vpc.main"])
			var ps []page
			require.NoError(t, json.Unmarshal([]byte(files[pagesFile]), &ps))
			assert.Equal(t, []page{
				{Name: "net", Form: formDiagram, Lines: 3,
					Parts:   []string{"main", "isolated_az1", "private_az1", "Role", "Alarms x2", "Logs", "Topic"},
					Links:   []string{"Role → Logs（Writes）", "Alarms x2 → Topic", "Topic → Role（Assumes）"},
					Omitted: []string{"aws_kms_alias", "aws_kms_key"}},
				{Name: "tab", Form: formTable, Rows: []row{{Label: "予算", Count: 2}}},
			}, ps)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("表だけで図が1つも無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			d := rawDecl(t, `"reason": "別名"`, `"reason": "別名"`)
			d.Omit, d.Usecases = nil, d.Usecases[1:]
			_, err := buildAll(d, filepath.Join(graphRoot(t), "plans"))
			require.ErrorIs(t, err, errPlan)
			require.ErrorContains(t, err, "図にする usecase が1つもありません")
		})
		for _, c := range []struct {
			name, old, repl string
			want            error
			msg             string
		}{
			{"plan が読めない", `"name": "tab"`, `"name": "none"`, errInput, "none.json"},
			{"どの usecase でも使わない共通の omit がある", `"reason": "別名"}`, `"reason": "別名"}, {"type": "aws_foo", "reason": "x"}`, errPlan, "aws_foo は、どの usecase"},
			{"食い違いがある", `"address": ".key."`, `"address": ".none."`, errPlan, "omit の aws_kms_key"},
		} {
			t.Run(c.name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				files, err := buildAll(rawDecl(t, c.old, c.repl), filepath.Join(graphRoot(t), "plans"))
				require.ErrorIs(t, err, c.want)
				require.ErrorContains(t, err, c.msg)
				assert.Nil(t, files)
			})
		}
	})
}

func Test_usecaseNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ディレクトリだけを返す", func(t *testing.T) {
			t.Parallel()
			got, err := usecaseNames(filepath.Join(graphRoot(t), "usecases"))
			require.NoError(t, err)
			assert.Equal(t, []string{"net", "tab"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ディレクトリが無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := usecaseNames(filepath.Join(t.TempDir(), "none"))
			require.ErrorIs(t, err, errInput)
		})
	})
}

func Test_planNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("plan のファイルの名前を返す", func(t *testing.T) {
			t.Parallel()
			got, err := planNames(filepath.Join(graphRoot(t), "plans"))
			require.NoError(t, err)
			assert.Equal(t, []string{"net", "tab"}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, extra := range map[string]string{"plan でないファイル": "plans/note.txt", "plan の名前のディレクトリ": "plans/dir.json/x"} {
			t.Run(name+"が在れば落ちる", func(t *testing.T) {
				t.Parallel()
				root := graphRoot(t)
				put(t, root, extra, "")
				_, err := planNames(filepath.Join(root, "plans"))
				require.ErrorIs(t, err, errInput)
			})
		}
		t.Run("ディレクトリが無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := planNames(filepath.Join(t.TempDir(), "none"))
			require.ErrorIs(t, err, errInput)
		})
	})
}

func Test_matchNames(t *testing.T) {
	t.Parallel()
	d := decl{Usecases: []usecase{{Name: "a"}, {Name: "b"}}}
	both := []string{"a", "b"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("3つの集合が一致すれば、何も足さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			matchNames(&p, d, both, both)
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name        string
			dirs, plans []string
			want        problems
		}{
			{"宣言に無い usecase が在る", []string{"a", "b", "c"}, both, problems{"usecase c が、図の宣言にありません"}},
			{"宣言の usecase が一覧に無い", []string{"a"}, both, problems{"図の宣言の b が、usecase の一覧にありません"}},
			{"見本の plan が足りない", both, []string{"a"}, problems{"usecase b の見本（reference）の plan がありません"}},
			{"宣言に無い plan が在る", both, []string{"a", "b", "c"}, problems{"plan の c が、図の宣言にありません"}},
			{"plan が1件も無い", both, nil, problems{
				"見本の plan が1件もありません", "usecase a の見本（reference）の plan がありません", "usecase b の見本（reference）の plan がありません",
			}},
		} {
			t.Run(c.name+"なら、名指して足す", func(t *testing.T) {
				t.Parallel()
				var p problems
				matchNames(&p, d, c.dirs, c.plans)
				assert.Equal(t, c.want, p)
			})
		}
	})
}
