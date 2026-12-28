package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_draw(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("図は、部品・外の部品・線・載せない種類を返す", func(t *testing.T) {
			t.Parallel()
			d, used := rawDecl(t, "", ""), map[string]bool{}
			var p problems
			g := draw(&p, d.Usecases[0], resources(t, goodNet), d.Omit, used)
			require.Empty(t, p)
			ids := make([]string, 0, len(g.nodes))
			for _, n := range g.nodes {
				ids = append(ids, n.id)
			}
			assert.Equal(t, []string{
				"aws_vpc.main", "aws_subnet.isolated_az1", "aws_subnet.private_az1", "aws_iam_role.writer",
				"aws_cloudwatch_metric_alarm.all", "aws_cloudwatch_log_group.logs", "aws_sns_topic.ops",
			}, ids)
			assert.Equal(t, []edge{
				{"aws_iam_role.writer", "aws_cloudwatch_log_group.logs", "Writes"},
				{"aws_cloudwatch_metric_alarm.all", "aws_sns_topic.ops", ""},
				{"aws_sns_topic.ops", "aws_iam_role.writer", "Assumes"},
			}, g.edges)
			assert.Equal(t, map[string]string{"cidr_block": "10.0.0.0/16"}, g.nodes[0].attrs)
			assert.Equal(t, map[string]string{"cidr_block": "10.0.2.0/24"}, g.nodes[1].attrs)
			assert.Empty(t, g.rows)
			assert.Equal(t, []string{"aws_kms_alias", "aws_kms_key"}, g.omitted)
			assert.Equal(t, map[string]bool{"aws_kms_alias": true}, used)
		})
		t.Run("読まない呼び出しにだけ当たる omit も、使ったものに数える", func(t *testing.T) {
			t.Parallel()
			d := rawDecl(t, `"omit": [{"type": "aws_kms_key"`, `"omit": [{"type": "aws_eip", "reason": "x"}, {"type": "aws_kms_key"`)
			used := map[string]bool{}
			var p problems
			got := draw(&p, d.Usecases[0], append(resources(t, goodNet), unreadEIP, unreadLB), append(d.Omit, omission{Type: "aws_lb"}), used)
			assert.Empty(t, p)
			assert.Equal(t, []string{"aws_eip", "aws_kms_alias", "aws_kms_key", "aws_lb"}, got.omitted)
			assert.True(t, used["aws_lb"])
		})
		t.Run("描く部品を、線の根拠にもしてよい", func(t *testing.T) {
			t.Parallel()
			d := rawDecl(t, `"proof": [{"in": "from", "path": "alarm_actions"`, `"proof": [{"match": {"type": "aws_cloudwatch_metric_alarm"}, "path": "alarm_actions"`)
			var p problems
			draw(&p, d.Usecases[0], resources(t, goodNet), d.Omit, map[string]bool{})
			assert.Empty(t, p)
		})
		t.Run("表は、部品ごとの数を返す", func(t *testing.T) {
			t.Parallel()
			d := rawDecl(t, "", "")
			var p problems
			g := draw(&p, d.Usecases[1], resources(t, goodTab), d.Omit, map[string]bool{})
			require.Empty(t, p)
			assert.Equal(t, []row{{Label: "予算", Count: 2}}, g.rows)
			assert.Empty(t, g.nodes)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("読まない呼び出しにだけ在る部品は、線の根拠にならない", func(t *testing.T) {
			t.Parallel()
			d := rawDecl(t, "tab", "tab")
			policy := resource{Address: "module.net_other.aws_iam_role_policy.x", Type: "aws_iam_role_policy", After: map[string]any{"role": "writer", "policy": "/net/other"}}
			var p problems
			draw(&p, d.Usecases[0], append(resources(t, goodNet), policy), d.Omit, map[string]bool{})
			assert.Equal(t, problems{"net: module.net_other.aws_iam_role_policy.x を、描くとも描かないとも宣言していません"}, p)
		})
		t.Run("every の線は、通知先が1つでも違えば足す", func(t *testing.T) {
			t.Parallel()
			d := rawDecl(t, `"text": "ops-topic"`, `"text": "ops-topic", "every": true`)
			var p problems
			draw(&p, d.Usecases[0], resources(t, swap(t, goodNet, `["arn:aws:sns:r:a:ops-topic"]`, `["arn:aws:sns:r:a:ops-topic", "x"]`)), d.Omit, map[string]bool{})
			require.Len(t, p, 1)
			assert.Contains(t, p[0], "を plan で確かめられません")
		})
		t.Run("読まない呼び出しにだけ在る部品を、どこにも宣言していなければ足す", func(t *testing.T) {
			t.Parallel()
			d := rawDecl(t, "tab", "tab")
			var p problems
			draw(&p, d.Usecases[0], append(resources(t, goodNet), unreadEIP), d.Omit, map[string]bool{})
			assert.Equal(t, problems{"net: module.net_other.aws_eip.x を、描くとも描かないとも宣言していません"}, p)
		})
		t.Run("読まない呼び出しにだけ在る部品が、2つの omit に当たれば足す", func(t *testing.T) {
			t.Parallel()
			d := rawDecl(t, `"omit": [{"type": "aws_kms_key"`, `"omit": [{"type": "aws_eip", "reason": "x"}, {"type": "aws_kms_key"`)
			var p problems
			draw(&p, d.Usecases[0], append(resources(t, goodNet), unreadEIP), append(d.Omit, omission{Type: "aws_eip"}), map[string]bool{})
			require.Len(t, p, 1)
			assert.Contains(t, p[0], "module.net_other.aws_eip.x が、2つ以上の宣言に当たります")
		})
		runDeclCases(t, []declCase{
			{"omit に当たる resource が無い", `"reason": "線を描けない"}`, `"reason": "線を描けない"}, {"type": "aws_foo", "reason": "x"}`, "omit の aws_foo に当たる"},
			{"部品と omit の両方に当たる", `{"type": "aws_kms_key", "address"`, `{"type": "aws_vpc", "reason": "x"}, {"type": "aws_kms_key", "address"`, "2つ以上の宣言に当たります"},
			{"共通の omit と usecase の omit の両方に当たる", `{"type": "aws_kms_key", "address"`, `{"type": "aws_kms_alias", "reason": "x"}, {"type": "aws_kms_key", "address"`, "2つ以上の宣言に当たります"},
			{"線の根拠を omit にも書く", `{"type": "aws_kms_key", "address"`, `{"type": "aws_iam_role_policy", "reason": "x"}, {"type": "aws_kms_key", "address"`, "線の根拠として描き"},
			{"どちらとも宣言していない resource が在る", `{"type": "aws_kms_alias", "reason": "別名"}`, ``, "描くとも描かないとも宣言していません"},
			{"部品に当たる resource が無い", `{"id": "aws_vpc.main"`, `{"id": "aws_foo.a", "label": "A", "match": {"type": "aws_foo"}}, {"id": "aws_vpc.main"`, "部品 aws_foo に当たる resource が plan にありません"},
			{"線が plan で成り立たない", `"text": "ops-topic"`, `"text": "other-topic"`, "を plan で確かめられません"},
			{"each が同じ id を2つ作る", `"aws_subnet.${tier}_${az}"`, `"aws_subnet.${az}"`, "部品 aws_subnet.az1 が2つできました"},
		}, func(p *problems, d decl) { draw(p, d.Usecases[0], resources(t, goodNet), d.Omit, map[string]bool{}) })
	})
}

// unreadEIP と unreadLB は、goodDecl が読まない呼び出しにだけ在る部品です。
var (
	unreadEIP = resource{Address: "module.net_other.aws_eip.x", Type: "aws_eip"}
	unreadLB  = resource{Address: "module.net_other.aws_lb.x", Type: "aws_lb"}
)

func Test_scope(t *testing.T) {
	t.Parallel()
	in, other := resource{Address: "module.a.x.x", Type: "x"}, resource{Address: `module.b["k"].x.x`, Type: "x"}
	extra := resource{Address: "module.b.y.y[0]", Type: "y"}
	root := resource{Address: "x.x", Type: "x"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name   string
			u      usecase
			all    []resource
			unread []resource
		}{
			{"呼び出しの中だけの plan は、そのまま返す", usecase{Calls: []string{"a"}}, []resource{in}, nil},
			{"ほかの呼び出しの同じ部品は、理由が在れば除く", usecase{Calls: []string{"a"}, OtherCalls: "x"}, []resource{in, other}, nil},
			{"ほかの呼び出しにだけ在る部品は、分けて返す", usecase{Calls: []string{"a"}, OtherCalls: "x"}, []resource{in, other, extra}, []resource{extra}},
			{"同じ種類でもキーが違えば、分けて返す", usecase{Calls: []string{"a"}, OtherCalls: "x"}, []resource{in, {Address: `module.b.x.x["new"]`, Type: "x"}}, []resource{{Address: `module.b.x.x["new"]`, Type: "x"}}},
			{"module の外の部品は、中の同じ名前の部品と別に扱う", usecase{Calls: []string{"a"}, OtherCalls: "x"}, []resource{in, root}, []resource{root}},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				var p problems
				got, unread := scope(&p, c.u, c.all)
				assert.Equal(t, []resource{in}, got)
				assert.Equal(t, c.unread, unread)
				assert.Empty(t, p)
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name string
			u    usecase
			all  []resource
			msg  string
		}{
			{"呼び出しが plan に無い", usecase{Calls: []string{"a", "c"}}, []resource{in}, "module.c が plan にありません"},
			{"ほかの呼び出しを読まない理由が無い", usecase{Calls: []string{"a"}}, []resource{in, other}, "calls の外の resource は 1 件"},
			{"ほかの呼び出しが無いのに理由が在る", usecase{Calls: []string{"a"}, OtherCalls: "x"}, []resource{in}, "calls の外の resource は 0 件"},
		} {
			t.Run(c.name+"なら、誤りを1つ足す", func(t *testing.T) {
				t.Parallel()
				var p problems
				scope(&p, c.u, c.all)
				require.Len(t, p, 1)
				assert.Contains(t, p[0], c.msg)
			})
		}
	})
}

func Test_partNodes(t *testing.T) {
	t.Parallel()
	a, b := resource{Address: `x.x["p-1.a"]`, Type: "x"}, resource{Address: `x.x["q-2"]`, Type: "x"}
	perKey := part{ID: "x.${n}", Label: "L ${n}", In: []string{"f.${z}"}, Each: &each{Value: "key", Pattern: `^(?P<z>[a-z])-(?P<n>.+)$`}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name string
			t    part
			hit  []resource
			want []node
		}{
			{"1つなら、名前のまま", part{ID: "x.a", Label: "A", In: []string{"f.f"}}, []resource{a}, []node{{id: "x.a", label: "A", in: []string{"f.f"}, from: []resource{a}}}},
			{"複数なら、数を添えて1つにする", part{ID: "x.a", Label: "A"}, []resource{a, b}, []node{{id: "x.a", label: "A x2", from: []resource{a, b}}}},
			{"each なら、resource ごとに作り、id に使えない字を替える", perKey, []resource{a, b}, []node{
				{id: "x.1_a", label: "L 1.a", in: []string{"f.p"}, from: []resource{a}},
				{id: "x.2", label: "L 2", in: []string{"f.q"}, from: []resource{b}},
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				var p problems
				assert.Equal(t, c.want, partNodes(&p, "u", c.t, c.hit))
				assert.Empty(t, p)
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("each の形に当たらない resource は、名指して足し、残りだけを返す", func(t *testing.T) {
			t.Parallel()
			var p problems
			ns := partNodes(&p, "u", perKey, []resource{{Address: `x.x["none"]`}, b})
			require.Len(t, p, 1)
			assert.Contains(t, p[0], `x.x["none"]`)
			assert.Len(t, ns, 1)
		})
		t.Run("each の属性が読めなければ、空に当たる形でも足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			byAttr := perKey
			byAttr.Each = &each{Value: "none", Pattern: `^(?P<z>[a-z]?)(?P<n>.*)$`}
			assert.Empty(t, partNodes(&p, "u", byAttr, []resource{b}))
			assert.Len(t, p, 1)
		})
	})
}

func Test_partAttrs(t *testing.T) {
	t.Parallel()
	r := resource{After: map[string]any{"cidr": "10.0.0.0/16", "num": 1.0}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("名指した属性だけを返す", func(t *testing.T) {
			t.Parallel()
			var p problems
			assert.Equal(t, map[string]string{"cidr": "10.0.0.0/16"}, partAttrs(&p, "u", part{Attrs: []string{"cidr"}}, []resource{r}))
			assert.Empty(t, p)
		})
		t.Run("属性を名指さなければ nil", func(t *testing.T) {
			t.Parallel()
			var p problems
			assert.Nil(t, partAttrs(&p, "u", part{}, []resource{r, r}))
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name, attr string
			hit        []resource
		}{
			{"属性が無い", "none", []resource{r}},
			{"属性が文字列でない", "num", []resource{r}},
			{"resource が複数在る", "cidr", []resource{r, r}},
		} {
			t.Run(c.name+"なら、誤りを足し、値を出さない", func(t *testing.T) {
				t.Parallel()
				var p problems
				assert.Empty(t, partAttrs(&p, "u", part{ID: "x.a", Attrs: []string{c.attr}}, c.hit))
				require.Len(t, p, 1)
				assert.Contains(t, p[0], "属性 "+c.attr)
			})
		}
	})
}

func Test_checkNodeIDs(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("重ならなければ、何も足さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkNodeIDs(&p, "u", []node{{id: "x.a"}, {id: "x.b"}})
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("重なれば、名指して足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkNodeIDs(&p, "u", []node{{id: "x.a"}, {id: "x.b"}, {id: "x.a"}})
			assert.Equal(t, problems{"u: 部品 x.a が2つできました"}, p)
		})
	})
}

func Test_lineEdges(t *testing.T) {
	t.Parallel()
	one := resource{Address: "r.one", Type: "r", After: map[string]any{"name": "one"}}
	two := resource{Address: "r.two", Type: "r", After: map[string]any{"name": "two"}}
	link := resource{Address: "l.l", Type: "l", After: map[string]any{"to": []any{"one", "two"}}}
	groups := map[string][]node{
		"r.each": {{id: "r.one", from: []resource{one}}, {id: "r.two", from: []resource{two}}},
		"o.out":  {{id: "o.out"}},
	}
	proof := func(c clause) line { return line{From: "o.out", To: "r.each", Label: "L", Proof: []clause{c}} }

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("部品の組ごとに線を作り、根拠の resource に印を付ける", func(t *testing.T) {
			t.Parallel()
			var p problems
			evidence := map[string]bool{}
			got := lineEdges(&p, "u", proof(clause{Match: &selector{Type: "l"}, Path: "to", Names: endTo, Attr: "name"}), groups, []resource{one, two, link}, evidence)
			assert.Empty(t, p)
			assert.Equal(t, []edge{{"o.out", "r.one", "L"}, {"o.out", "r.two", "L"}}, got)
			assert.Equal(t, map[string]bool{"l.l": true}, evidence)
		})
		t.Run("確かめない線は、根拠を見ずに作る", func(t *testing.T) {
			t.Parallel()
			var p problems
			got := lineEdges(&p, "u", line{From: "o.out", To: "o.out", Unverified: "x"}, groups, nil, map[string]bool{})
			assert.Empty(t, p)
			assert.Equal(t, []edge{{"o.out", "o.out", ""}}, got)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("根拠の resource が plan に無ければ、足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			lineEdges(&p, "u", proof(clause{Match: &selector{Type: "none"}, Path: "to", Text: "x"}), groups, []resource{one, two}, map[string]bool{})
			require.NotEmpty(t, p)
			assert.Contains(t, p[0], "の根拠 none が plan にありません")
		})
		t.Run("組の1つだけが成り立たなければ、その組を名指して足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			lineEdges(&p, "u", proof(clause{In: endTo, Path: "name", Text: "one"}), groups, []resource{one, two}, map[string]bool{})
			require.Len(t, p, 1)
			assert.Contains(t, p[0], "線 o.out → r.two を plan で確かめられません")
		})
		t.Run("根拠の2つ目だけが成り立たなくても、足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			l := proof(clause{Match: &selector{Type: "l"}, Path: "to", Names: endTo, Attr: "name"})
			l.Proof = append(l.Proof, clause{Match: &selector{Type: "l"}, Path: "status", Text: "Enabled"})
			lineEdges(&p, "u", l, map[string][]node{"r.each": groups["r.each"][:1], "o.out": groups["o.out"]}, []resource{one, link}, map[string]bool{})
			require.Len(t, p, 1)
			assert.Contains(t, p[0], `"Enabled" を名指していません`)
		})
	})
}

func Test_prove(t *testing.T) {
	t.Parallel()
	role := resource{Address: "role.a", Type: "role", After: map[string]any{"name": "writer"}}
	policy := func(name, target string) resource {
		return resource{Address: "policy." + name, Type: "policy", After: map[string]any{"role": target}}
	}
	alarm := func(name string, actions ...any) resource {
		return resource{Address: "alarm." + name, Type: "alarm", After: map[string]any{"actions": actions}}
	}
	byPolicy := clause{Match: &selector{Type: "policy"}, Path: "role", Names: endFrom, Attr: "name"}
	byText := clause{In: endFrom, Path: "actions", Text: "ops"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name string
			c    clause
			from []resource
			rs   []resource
		}{
			{"根拠が端を名指す", byPolicy, []resource{role}, []resource{role, policy("a", "writer")}},
			{"端の全部が字面を名指す", byText, []resource{alarm("a", "arn:ops"), alarm("b", "arn:ops")}, nil},
		} {
			t.Run(c.name+"なら、理由を返さない", func(t *testing.T) {
				t.Parallel()
				assert.Empty(t, prove(c.c, map[string][]resource{endFrom: c.from}, c.rs))
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("every なら、値の1つだけが違っても返す", func(t *testing.T) {
			t.Parallel()
			all := byText
			all.Every = true
			assert.Empty(t, prove(all, map[string][]resource{endFrom: {alarm("a", "ops", "ops")}}, nil))
			assert.Contains(t, prove(all, map[string][]resource{endFrom: {alarm("a", "ops", "off")}}, nil), "を名指していません")
			assert.Contains(t, prove(all, map[string][]resource{endFrom: {alarm("a")}}, nil), "を名指していません")
			assert.Contains(t, prove(all, map[string][]resource{endFrom: {alarm("a", "ops", nil)}}, nil), "を名指していません")
			all.In, all.Match = "", &selector{Type: "alarm"}
			assert.Contains(t, prove(all, nil, []resource{alarm("a", "ops", "off")}), "を名指していません")
		})
		reader := resource{Address: "role.b", Type: "role", After: map[string]any{"name": "reader"}}
		for _, c := range []struct {
			name string
			c    clause
			from []resource
			rs   []resource
			want string
		}{
			{"根拠が別の名前を名指す", byPolicy, []resource{role}, []resource{policy("a", "writer2")}, "policy.a の role が、端の name を名指していません"},
			{"根拠の1つだけが端を名指さない", byPolicy, []resource{role}, []resource{policy("a", "writer"), policy("b", "x")}, "policy.b の role が"},
			{"端の1つがどこからも名指されない", byPolicy, []resource{role, reader}, []resource{policy("a", "writer")}, "role.b を名指す role がありません"},
			{"根拠が1つも無い", byPolicy, []resource{role}, nil, "role.a を名指す role がありません"},
			{"端の1つだけが字面を名指さない", byText, []resource{alarm("a", "arn:ops"), alarm("b")}, nil, "alarm.b の actions"},
		} {
			t.Run(c.name+"なら、理由を返す", func(t *testing.T) {
				t.Parallel()
				assert.Contains(t, prove(c.c, map[string][]resource{endFrom: c.from}, c.rs), c.want)
			})
		}
	})
}

func Test_checkOwners(t *testing.T) {
	t.Parallel()
	rs := []resource{{Address: "r.a"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for name, c := range map[string]struct {
			owners   map[string][]string
			evidence map[string]bool
		}{
			"宣言1つに当たる":     {map[string][]string{"r.a": {"部品 x"}}, nil},
			"線の根拠にだけ当たる":   {nil, map[string]bool{"r.a": true}},
			"部品と線の根拠に当たる":  {map[string][]string{"r.a": {"部品 x"}}, map[string]bool{"r.a": true}},
			"描かない宣言1つに当たる": {map[string][]string{"r.a": {"omit x"}}, nil},
		} {
			t.Run(name+"なら、何も足さない", func(t *testing.T) {
				t.Parallel()
				var p problems
				checkOwners(&p, "u", rs, c.owners, c.evidence)
				assert.Empty(t, p)
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, c := range map[string]struct {
			owners   map[string][]string
			evidence map[string]bool
			msg      string
		}{
			"どの宣言にも当たらない":         {nil, map[string]bool{"r.b": true}, "r.a を、描くとも描かないとも"},
			"2つの宣言に当たる":           {map[string][]string{"r.a": {"部品 x", "omit y"}}, nil, "2つ以上の宣言に当たります（部品 x、omit y）"},
			"線の根拠でも在る物が2つの宣言に当たる": {map[string][]string{"r.a": {"部品 x", "omit y"}}, map[string]bool{"r.a": true}, "2つ以上の宣言に当たります"},
			"描かない宣言と線の根拠に当たる":     {map[string][]string{"r.a": {"omit x"}}, map[string]bool{"r.a": true}, "omit x でも描かない"},
		} {
			t.Run(name+"なら、誤りを1つ足す", func(t *testing.T) {
				t.Parallel()
				var p problems
				checkOwners(&p, "u", rs, c.owners, c.evidence)
				require.Len(t, p, 1)
				assert.Contains(t, p[0], c.msg)
			})
		}
	})
}

func Test_markEvidence(t *testing.T) {
	t.Parallel()
	rs := []resource{{Address: "l.a", Type: "l"}, {Address: "l.b", Type: "l"}, {Address: "r.a", Type: "r"}}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("種類で選ぶ根拠に当たる resource をすべて足し、端で選ぶ根拠は飛ばす", func(t *testing.T) {
			t.Parallel()
			var p problems
			evidence := map[string]bool{}
			markEvidence(&p, "u", line{Proof: []clause{{In: endFrom}, {Match: &selector{Type: "l"}}}}, rs, evidence)
			assert.Empty(t, p)
			assert.Equal(t, map[string]bool{"l.a": true, "l.b": true}, evidence)
		})
		t.Run("address も持つ根拠は、その resource だけを足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			evidence := map[string]bool{}
			markEvidence(&p, "u", line{Proof: []clause{{Match: &selector{Type: "l", Address: "l.a"}}}}, rs, evidence)
			assert.Empty(t, p)
			assert.Equal(t, map[string]bool{"l.a": true}, evidence)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("1つも当たらない根拠を足し、残りの根拠も見る", func(t *testing.T) {
			t.Parallel()
			var p problems
			evidence := map[string]bool{}
			markEvidence(&p, "u", line{Proof: []clause{{Match: &selector{Type: "none"}}, {Match: &selector{Type: "r"}}}}, rs, evidence)
			require.Len(t, p, 1)
			assert.Contains(t, p[0], "の根拠 none が plan にありません")
			assert.Equal(t, map[string]bool{"r.a": true}, evidence)
		})
	})
}

func Test_anyNames(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("2つ目の値だけが名指していても true", func(t *testing.T) {
			t.Parallel()
			assert.True(t, anyNames([]string{"off", "arn:ops"}, "ops"))
		})
		t.Run("どれも名指さないか、値が無ければ false", func(t *testing.T) {
			t.Parallel()
			assert.False(t, anyNames([]string{"off", "ops2"}, "ops"))
			assert.False(t, anyNames(nil, "ops"))
		})
	})
}

func Test_markNamed(t *testing.T) {
	t.Parallel()
	role := func(name string) resource {
		return resource{Address: "role." + name, After: map[string]any{"name": name}}
	}
	targets := []resource{role("a"), role("b"), role("c")}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("名指されたものをすべて足し、前の印を残す", func(t *testing.T) {
			t.Parallel()
			named := map[string]bool{"role.z": true}
			assert.True(t, markNamed(named, targets, "name", []string{"a", "c"}))
			assert.Equal(t, map[string]bool{"role.z": true, "role.a": true, "role.c": true}, named)
		})
		t.Run("属性が並びなら、2つ目の値でも名指しとみなす", func(t *testing.T) {
			t.Parallel()
			named := map[string]bool{}
			many := resource{Address: "role.many", After: map[string]any{"name": []any{"off", "ops"}}}
			assert.True(t, markNamed(named, []resource{many}, "name", []string{"ops"}))
			assert.Equal(t, map[string]bool{"role.many": true}, named)
		})
		t.Run("1つも名指されなければ、足さずに false", func(t *testing.T) {
			t.Parallel()
			named := map[string]bool{}
			assert.False(t, markNamed(named, targets, "name", []string{"x"}))
			assert.False(t, markNamed(named, targets, "arn", []string{"a"}))
			assert.Empty(t, named)
		})
	})
}
