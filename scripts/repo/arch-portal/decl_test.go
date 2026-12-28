package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/yamlnode"
)

// declCase は、goodDecl の1か所の置き換えと、そのとき出るはずの誤りです。
type declCase struct{ name, old, repl, msg string }

// runDeclCases は、各ケースの壊した宣言を check に渡し、誤りがちょうど1つ出て msg を含むことを確かめます。
func runDeclCases(t *testing.T, cases []declCase, check func(p *problems, d decl)) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name+"なら、誤りを1つ足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			check(&p, rawDecl(t, c.old, c.repl))
			require.Len(t, p, 1)
			assert.Contains(t, p[0], c.msg)
		})
	}
}

func Test_readDecl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("宣言を読む", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, "d.json", goodDecl)
			d, err := readDecl(filepath.Join(root, "d.json"))
			require.NoError(t, err)
			assert.Len(t, d.Usecases, 2)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ファイルが無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := readDecl(filepath.Join(t.TempDir(), "none.json"))
			require.ErrorIs(t, err, errInput)
		})
		t.Run("宣言が誤っていれば、ファイルを名指して落ちる", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, "d.json", "{}")
			_, err := readDecl(filepath.Join(root, "d.json"))
			require.ErrorIs(t, err, errDecl)
			assert.ErrorContains(t, err, "d.json")
		})
	})
}

func Test_parseDecl(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("誤りの無い宣言を返す", func(t *testing.T) {
			t.Parallel()
			d, err := parseDecl([]byte(goodDecl))
			require.NoError(t, err)
			assert.Equal(t, "net", d.Usecases[0].Name)
			assert.Len(t, d.Usecases[0].Parts, 5)
			assert.Equal(t, []omission{{Type: "aws_kms_alias", Reason: "別名"}}, d.Omit)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []declCase{
			{"JSON でない", goodDecl, "x", "解釈できません"},
			{"知らないキーが在る", `"omit": [{"type": "aws_kms_alias"`, `"extra": 1, "omit": [{"type": "aws_kms_alias"`, "extra"},
			{"後ろに字面が残る", "\n}", "\n} x", "余分な字面"},
			{"同じキーが2つ在る", `"other_calls": "同じ構成"`, `"other_calls": "同じ構成", "lines": []`, "同じキー（lines）"},
			{"大文字だけが違うキーが在る", `"other_calls": "同じ構成"`, `"other_calls": "同じ構成", "CALLS": ["net"]`, `キー "CALLS"`},
			{"usecase が1つも無い", goodDecl, `{"omit": [], "usecases": []}`, "usecase が1つもありません"},
			{"名前の無い usecase が在る", `"name": "tab"`, `"name": ""`, "名前の無い usecase"},
			{"同じ usecase が2つ在る", `"name": "tab"`, `"name": "net"`, "usecase が2つあります"},
			{"共通の omit に理由が無い", `"reason": "別名"`, `"reason": " "`, "種類か理由がありません"},
			{"共通の omit を address で絞る", `"reason": "別名"`, `"address": "x", "reason": "別名"`, "address で絞れません"},
			{"共通の omit が2つ在る", `"reason": "別名"}`, `"reason": "別名"}, {"type": "aws_kms_alias", "reason": "x"}`, "aws_kms_alias が2つあります"},
			{"usecase の宣言が誤っている", `"form": "table"`, `"form": "list"`, "form は"},
		} {
			t.Run(c.name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				_, err := parseDecl([]byte(swap(t, goodDecl, c.old, c.repl)))
				require.ErrorIs(t, err, errDecl)
				assert.ErrorContains(t, err, c.msg)
			})
		}
	})
}

func Test_problems_add(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("組み立てた文を後ろに足す", func(t *testing.T) {
			t.Parallel()
			p := problems{"a"}
			p.add("%s は %d 件", "b", 2)
			assert.Equal(t, problems{"a", "b は 2 件"}, p)
		})
	})
}

func Test_problems_err(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("誤りが無ければ nil", func(t *testing.T) {
			t.Parallel()
			require.NoError(t, problems{}.err(errPlan))
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("誤りが在れば、全部を載せて渡した種類で返す", func(t *testing.T) {
			t.Parallel()
			err := problems{"a", "b"}.err(errPlan)
			require.ErrorIs(t, err, errPlan)
			assert.ErrorContains(t, err, "\n  - a\n  - b")
		})
	})
}

func Test_checkOmission(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("種類と理由が在れば、何も足さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkOmission(&p, "net", omission{Type: "aws_foo", Reason: "x"})
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, o := range map[string]omission{"種類が無い": {Reason: "x"}, "理由が無い": {Type: "aws_foo"}, "理由が空白だけ": {Type: "aws_foo", Reason: " "}} {
			t.Run(name+"なら、場所を名指して足す", func(t *testing.T) {
				t.Parallel()
				var p problems
				checkOmission(&p, "net", o)
				require.Len(t, p, 1)
				assert.True(t, strings.HasPrefix(p[0], "net: "))
			})
		}
	})
}

func Test_checkUsecase(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("図も表も、誤りが無ければ何も足さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			for _, u := range rawDecl(t, "", "").Usecases {
				checkUsecase(&p, u)
			}
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		runDeclCases(t, []declCase{
			{"calls が空", `"calls": ["tab"]`, `"calls": []`, "calls が空"},
			{"部品が1つも無い", `"parts": [{"label": "予算", "match": {"type": "aws_budgets_budget"}}]`, `"parts": []`, "部品が1つもありません"},
			{"form が知らない値", `"form": "table"`, `"form": "list"`, "form は"},
			{"omit に理由が無い", `"reason": "線を描けない"`, `"reason": ""`, "種類か理由がありません"},
			{"表の中が誤っている", `"label": "予算"`, `"label": ""`, "名前か種類"},
			{"図の中が誤っている", `"label": "Role"`, `"label": "役"`, "ASCII"},
		}, func(p *problems, d decl) {
			for _, u := range d.Usecases {
				checkUsecase(p, u)
			}
		})
	})
}

func Test_checkTable(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("名前と選び方だけなら、何も足さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkTable(&p, rawDecl(t, "", "").Usecases[1])
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		runDeclCases(t, []declCase{
			{"名前が無い", `"label": "予算"`, `"label": ""`, "名前か種類"},
			{"種類が無い", `"type": "aws_budgets_budget"`, `"type": ""`, "名前か種類"},
			{"id が在る", `"label": "予算"`, `"label": "予算", "id": "aws_budgets_budget.a"`, "図だけの項"},
			{"each が在る", `"label": "予算"`, `"label": "予算", "each": {"value": "key", "pattern": "x"}`, "図だけの項"},
			{"枠が在る", `"label": "予算"`, `"label": "予算", "in": ["aws_vpc.main"]`, "図だけの項"},
			{"属性が在る", `"label": "予算"`, `"label": "予算", "attrs": ["name"]`, "図だけの項"},
			{"同じ名前が2つ在る", `{"label": "予算"`, `{"label": "予算", "match": {"type": "aws_foo"}}, {"label": "予算"`, "2つあります"},
			{"外の部品が在る", `"calls": ["tab"]`, `"calls": ["tab"], "outside": [{"id": "aws_foo.a", "label": "A", "reason": "x"}]`, "外の部品と線は書けません"},
			{"線が在る", `"calls": ["tab"]`, `"calls": ["tab"], "lines": [{"from": "a", "to": "b"}]`, "外の部品と線は書けません"},
		}, func(p *problems, d decl) { checkTable(p, d.Usecases[1]) })
	})
}

func Test_checkDiagram(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("名指しが宣言の中で閉じていれば、何も足さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkDiagram(&p, rawDecl(t, "", "").Usecases[0])
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		runDeclCases(t, []declCase{
			{"id の形が違う", `"id": "aws_vpc.main", "match": {"type": "aws_vpc"}, "attrs": ["cidr_block"]}`,
				`"id": "aws_vpc.main", "match": {"type": "aws_vpc"}, "attrs": ["cidr_block"]}, {"id": "aws_eip.a-b", "label": "A", "match": {"type": "aws_eip"}}`, "の形ではありません"},
			{"id の種類が選ぶ種類と違う", `"label": "Alarms", "match": {"type": "aws_cloudwatch_metric_alarm"}`, `"label": "Alarms", "match": {"type": "aws_foo"}`, "種類が、選ぶ resource の種類"},
			{"id が2つ在る", `"outside": [`, `"outside": [{"id": "aws_vpc.main", "label": "V", "reason": "x"}, `, "id aws_vpc.main が2つ"},
			{"名前が日本語", `"label": "Role"`, `"label": "役"`, "ASCII"},
			{"名前も属性も無い", `"label": "Role", `, ``, "ASCII"},
			{"枠が宣言に無い", `"in": ["aws_vpc.main"`, `"in": ["aws_vpc.other"`, "枠 aws_vpc.other"},
			{"each の正規表現が壊れている", `[a-z]+)-`, `[a-z+)-`, "each は"},
			{"each の読む属性が無い", `"value": "key"`, `"value": ""`, "each は"},
			{"each の id に置き換えが無い", `"aws_subnet.${tier}_${az}"`, `"aws_subnet.all"`, "each は"},
			{"each が無いのに名前で置き換えを使う", `"label": "Role"`, `"label": "Role ${x}"`, "each を持たない"},
			{"each が無いのに id で置き換えを使う", `"attrs": ["cidr_block"]},`, `"attrs": ["cidr_block"]}, {"id": "aws_eip.${x}", "label": "A", "match": {"type": "aws_eip"}},`, "each を持たない"},
			{"each が無いのに枠で置き換えを使う", `"label": "Role"`, `"label": "Role", "in": ["tv_aws_az.${x}"]`, "each を持たない"},
			{"each の置き換えが pattern の組に無い", `"tv_aws_az.${az}"`, `"tv_aws_az.${azz}"`, "${azz} が、each の pattern の組にありません"},
			{"外の部品に名前が無い", `"label": "Topic"`, `"label": ""`, "ASCII"},
			{"外の部品に理由が無い", `"reason": "外に在る"`, `"reason": " "`, "理由がありません"},
			{"同じ線が2つ在る", `"unverified": "値が無い"}`, `"unverified": "値が無い"}, {"from": "aws_sns_topic.ops", "to": "aws_iam_role.writer", "unverified": "x"}`, "2つあります"},
			{"線が誤っている", `, "unverified": "値が無い"`, ``, "ちょうど一方を持ちます"},
		}, func(p *problems, d decl) { checkDiagram(p, d.Usecases[0]) })
	})
}

func Test_checkEach(t *testing.T) {
	t.Parallel()
	const pattern = "^(?P<z>[a-z])-(.+)$"

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("置き換えがどれも pattern の組に在れば、何も足さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkEach(&p, "u", part{ID: "x.${z}", Label: "L ${z}", In: []string{"f.${z}"}, Each: &each{Value: "key", Pattern: pattern}})
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name string
			t    part
			msg  string
		}{
			{"読む属性が無い", part{ID: "x.${z}", Each: &each{Pattern: pattern}}, "読む属性"},
			{"正規表現が壊れている", part{ID: "x.${z}", Each: &each{Value: "key", Pattern: "("}}, "解釈できる正規表現"},
			{"id に置き換えが無い", part{ID: "x.a", Each: &each{Value: "key", Pattern: pattern}}, "id の中の"},
			{"id の名前が組に無い", part{ID: "x.${y}", Each: &each{Value: "key", Pattern: pattern}}, "${y} が"},
			{"label の名前が組に無い", part{ID: "x.${z}", Label: "${y}", Each: &each{Value: "key", Pattern: pattern}}, "${y} が"},
			{"枠の名前が組に無い", part{ID: "x.${z}", In: []string{"f.${y}"}, Each: &each{Value: "key", Pattern: pattern}}, "${y} が"},
			{"名前が空", part{ID: "x.${z}${}", Each: &each{Value: "key", Pattern: pattern}}, "${} が"},
			{"波括弧の無い置き換えが在る", part{ID: "x.${z}", Label: "$z", Each: &each{Value: "key", Pattern: pattern}}, "の形だけにします"},
		} {
			t.Run(c.name+"なら、誤りを1つ足す", func(t *testing.T) {
				t.Parallel()
				var p problems
				checkEach(&p, "u", c.t)
				require.Len(t, p, 1)
				assert.Contains(t, p[0], c.msg)
			})
		}
	})
}

func Test_line_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("両端を矢印でつなぐ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "a → b", line{From: "a", To: "b", Label: "x"}.String())
		})
	})
}

func Test_checkLine(t *testing.T) {
	t.Parallel()
	ids := map[string]bool{"a": true, "b": true, "out": true}
	inPlan := map[string]bool{"a": true, "b": true}
	match := &selector{Type: "aws_foo"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for name, l := range map[string]line{
			"端を名指す根拠":         {From: "a", To: "b", Label: "L", Proof: []clause{{In: "from", Path: "p", Names: "to", Attr: "arn"}}},
			"別の resource の根拠": {From: "a", To: "b", Proof: []clause{{Match: match, Path: "p", Names: "from", Attr: "arn"}}},
			"外の端への字面の根拠":      {From: "a", To: "out", Proof: []clause{{In: "from", Path: "p", Text: "x"}}},
			"確かめられない理由":       {From: "a", To: "out", Unverified: "x"},
		} {
			t.Run(name+"が在れば、何も足さない", func(t *testing.T) {
				t.Parallel()
				var p problems
				checkLine(&p, "u", l, ids, inPlan)
				assert.Empty(t, p)
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		const (
			onePart  = "in か match のちょうど一方"
			oneNamed = "names と attr の組か、text"
			inside   = "usecase の中の部品にします"
			oneBasis = "ちょうど一方を持ちます"
		)
		proof := func(c clause) line { return line{From: "a", To: "out", Proof: []clause{c}} }
		for _, c := range []struct {
			name string
			l    line
			msg  string
		}{
			{"終点が宣言に無い", line{From: "a", To: "none", Unverified: "x"}, "宣言にありません"},
			{"両端が usecase の中なのに確かめない", line{From: "a", To: "b", Unverified: "x"}, "unverified でなく proof"},
			{"始点が宣言に無い", line{From: "none", To: "a", Unverified: "x"}, "宣言にありません"},
			{"名前が日本語", line{From: "a", To: "out", Label: "書く", Unverified: "x"}, "ASCII"},
			{"根拠も理由も無い", line{From: "a", To: "b"}, oneBasis},
			{"理由が空白だけ", line{From: "a", To: "out", Unverified: " "}, oneBasis},
			{"根拠と理由の両方が在る", line{From: "a", To: "out", Unverified: "x", Proof: []clause{{In: "from", Path: "p", Text: "x"}}}, oneBasis},
			{"根拠に in も match も無い", proof(clause{Path: "p", Text: "x"}), onePart},
			{"根拠に in と match の両方が在る", proof(clause{In: "from", Match: match, Path: "p", Text: "x"}), onePart},
			{"根拠の match に種類が無い", proof(clause{Match: &selector{}, Path: "p", Text: "x"}), onePart},
			{"every に text が無い", line{From: "a", To: "b", Proof: []clause{{In: "from", Path: "p", Names: "to", Attr: "arn", Every: true}}}, "text と一緒に"},
			{"根拠に path が無い", proof(clause{In: "from", Text: "x"}), onePart},
			{"根拠に names も text も無い", proof(clause{In: "from", Path: "p"}), oneNamed},
			{"根拠に names と text の両方が在る", proof(clause{In: "from", Path: "p", Text: "x", Names: "from", Attr: "arn"}), oneNamed},
			{"根拠の names に attr が無い", proof(clause{In: "from", Path: "p", Names: "from"}), oneNamed},
			{"根拠の in が usecase の外", proof(clause{In: "to", Path: "p", Text: "x"}), inside},
			{"根拠の names が usecase の外", proof(clause{In: "from", Path: "p", Names: "to", Attr: "arn"}), inside},
			{"根拠の in が端の名前でない", proof(clause{In: "side", Path: "p", Text: "x"}), inside},
		} {
			t.Run(c.name+"なら、誤りを1つ足す", func(t *testing.T) {
				t.Parallel()
				var p problems
				checkLine(&p, "u", c.l, ids, inPlan)
				require.Len(t, p, 1)
				assert.Contains(t, p[0], c.msg)
			})
		}
	})
}

func Test_oddKey(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ src, want string }{
		"小文字だけなら無い":   {`{"a_b": [{"c": "D"}]}`, ""},
		"深い所のキーを返す":   {`{"a": [{"b": {"cD": 1}}]}`, "cD"},
		"値の大文字は見ない":   {`{"a": "B"}`, ""},
		"字形の似た字も認めない": {`{"callſ": 1}`, "callſ"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, _, err := yamlnode.Document(c.src)
			require.NoError(t, err)
			k := oddKey(root)
			if c.want == "" {
				assert.Nil(t, k)

				return
			}
			require.NotNil(t, k)
			assert.Equal(t, c.want, k.Value)
		})
	}
}

func Test_checkID(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("形の合う id を ids に足し、要らない名前は空でも通す", func(t *testing.T) {
			t.Parallel()
			var p problems
			ids := map[string]bool{"aws_vpc.main": true}
			checkID(&p, "u", "aws_eip.a", "", false, ids)
			assert.Empty(t, p)
			assert.Equal(t, map[string]bool{"aws_vpc.main": true, "aws_eip.a": true}, ids)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name, id, label string
			needLabel       bool
			msg             string
		}{
			{"id の形が違う", "aws_eip", "A", true, "の形ではありません"},
			{"id が既に在る", "aws_vpc.main", "A", true, "2つあります"},
			{"要る名前が無い", "aws_eip.a", "", true, "ASCII の1字以上"},
			{"要らない名前が日本語", "aws_eip.a", "役", false, "ASCII の1字以上"},
		} {
			t.Run(c.name+"なら、誤りを1つ足す", func(t *testing.T) {
				t.Parallel()
				var p problems
				checkID(&p, "u", c.id, c.label, c.needLabel, map[string]bool{"aws_vpc.main": true})
				require.Len(t, p, 1)
				assert.Contains(t, p[0], c.msg)
			})
		}
		t.Run("id と名前の両方が違えば、その順にどちらも足し、id は ids に残す", func(t *testing.T) {
			t.Parallel()
			var p problems
			ids := map[string]bool{}
			checkID(&p, "u", "aws_eip", "", true, ids)
			require.Len(t, p, 2)
			assert.Contains(t, p[0], "の形ではありません")
			assert.Contains(t, p[1], "ASCII の1字以上")
			assert.Equal(t, map[string]bool{"aws_eip": true}, ids)
		})
	})
}

func Test_checkFrames(t *testing.T) {
	t.Parallel()
	inFrames := func(frames ...string) usecase {
		return usecase{Name: "u", Parts: []part{{ID: "aws_eip.a"}, {ID: "aws_eip.b", In: frames}}}
	}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("宣言した部品と、枠の種類の枠を通す", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkFrames(&p, inFrames("aws_vpc.main", frameType+".az1"), map[string]bool{"aws_vpc.main": true})
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("宣言に無い枠を、入れ子の内側でも名指して足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkFrames(&p, inFrames("aws_vpc.main", "aws_vpc.other", frameType+"s.az1", "other."+frameType+".az1"), map[string]bool{"aws_vpc.main": true})
			require.Len(t, p, 3)
			assert.Contains(t, p[0], "aws_eip.b を入れる枠 aws_vpc.other が")
			assert.Contains(t, p[1], "枠 "+frameType+"s.az1 が")
			assert.Contains(t, p[2], "枠 other."+frameType+".az1 が")
		})
	})
}

func Test_checkClause(t *testing.T) {
	t.Parallel()
	l := line{From: "a", To: "out"}
	inPlan := map[string]bool{"a": true}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("根拠と名指しを一通りだけ持てば、何も足さない", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkClause(&p, "u", l, clause{In: endFrom, Path: "p", Text: "x", Every: true}, inPlan)
			checkClause(&p, "u", l, clause{Match: &selector{Type: "t"}, Path: "p", Names: endFrom, Attr: "arn"}, inPlan)
			assert.Empty(t, p)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("誤りが複数在れば、どれも足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkClause(&p, "u", l, clause{In: "left", Names: "right", Every: true}, inPlan)
			require.Len(t, p, 5)
			assert.Contains(t, p[0], "in か match")
			assert.Contains(t, p[1], "names と attr の組か、text")
			assert.Contains(t, p[2], "text と一緒に")
			assert.Contains(t, p[3], `端 "left" は`)
			assert.Contains(t, p[4], `端 "right" は`)
		})
		t.Run("text と attr だけを持てば、足す", func(t *testing.T) {
			t.Parallel()
			var p problems
			checkClause(&p, "u", l, clause{In: endFrom, Path: "p", Text: "x", Attr: "arn"}, inPlan)
			require.Len(t, p, 1)
			assert.Contains(t, p[0], "names と attr の組か、text")
		})
	})
}
