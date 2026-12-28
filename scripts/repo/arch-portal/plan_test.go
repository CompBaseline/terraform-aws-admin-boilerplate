package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_readPlan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("plan の resource を返す", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, "p.json", goodTab)
			rs, err := readPlan(filepath.Join(root, "p.json"))
			require.NoError(t, err)
			assert.Len(t, rs, 2)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		t.Run("ファイルが無ければ落ちる", func(t *testing.T) {
			t.Parallel()
			_, err := readPlan(filepath.Join(t.TempDir(), "none.json"))
			require.ErrorIs(t, err, errInput)
		})
		t.Run("中身を解釈できなければ、ファイルを名指して落ちる", func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			put(t, root, "p.json", "x")
			_, err := readPlan(filepath.Join(root, "p.json"))
			require.ErrorIs(t, err, errInput)
			assert.ErrorContains(t, err, "p.json")
		})
	})
}

func Test_parsePlan(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("data を除き、address の順に返す", func(t *testing.T) {
			t.Parallel()
			rs, err := parsePlan([]byte(`{"resource_changes": [
				{"address": "b.b", "mode": "managed", "type": "b", "change": {"after": {"n": "1"}}},
				{"address": "data.c.c", "mode": "data", "type": "c", "change": {"after": null}},
				{"address": "a.a", "mode": "managed", "type": "a", "change": {"after": {}}}]}`))
			require.NoError(t, err)
			assert.Equal(t, []resource{
				{Address: "a.a", Type: "a", After: map[string]any{}}, {Address: "b.b", Type: "b", After: map[string]any{"n": "1"}},
			}, rs)
		})
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name, raw string
			want      error
		}{
			{"JSON でない", "x", errInput},
			{"知らない mode", `{"resource_changes": [{"address": "a.a", "mode": "other", "type": "a", "change": {"after": {}}}]}`, errInput},
			{"address が無い", `{"resource_changes": [{"mode": "managed", "type": "a", "change": {"after": {}}}]}`, errInput},
			{"種類が無い", `{"resource_changes": [{"address": "a.a", "mode": "managed", "change": {"after": {}}}]}`, errInput},
			{"消える resource が在る", `{"resource_changes": [{"address": "a.a", "mode": "managed", "type": "a", "change": {"after": null}}]}`, errInput},
			{"resource の一覧が無い", `{}`, errPlan},
			{"data だけしか無い", `{"resource_changes": [{"address": "data.a.a", "mode": "data", "type": "a"}]}`, errPlan},
		} {
			t.Run(c.name+"なら落ちる", func(t *testing.T) {
				t.Parallel()
				_, err := parsePlan([]byte(c.raw))
				require.ErrorIs(t, err, c.want)
			})
		}
	})
}

func Test_resource_inCall(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name, address string
			want          bool
		}{
			{"呼び出しの中", "module.net.aws_vpc.a", true},
			{"数や鍵の付いた呼び出しの中", "module.net[0].aws_vpc.a", true},
			{"名前が前方一致するだけの別の呼び出し", "module.net_other.aws_vpc.a", false},
			{"呼び出しの外", "aws_vpc.net", false},
			{"別の呼び出しの内側", "module.a.module.net.aws_vpc.a", false},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, c.want, resource{Address: c.address}.inCall("net"))
			})
		}
	})
}

func Test_selector_matches(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		r := resource{Address: "module.a.aws_vpc.main", Type: "aws_vpc"}
		for _, c := range []struct {
			name string
			s    selector
			want bool
		}{
			{"種類だけが合う", selector{Type: "aws_vpc"}, true},
			{"種類と address が合う", selector{Type: "aws_vpc", Address: ".main"}, true},
			{"address が違う", selector{Type: "aws_vpc", Address: ".other"}, false},
			{"種類が違う", selector{Type: "aws_vp", Address: ".main"}, false},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, c.want, c.s.matches(r))
			})
		}
	})
}

func Test_selector_String(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("種類だけ", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "aws_vpc", selector{Type: "aws_vpc"}.String())
		})
		t.Run("address が在れば添える", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, "aws_vpc（address に .a）", selector{Type: "aws_vpc", Address: ".a"}.String())
		})
	})
}

func Test_selectAll(t *testing.T) {
	t.Parallel()
	a, b := resource{Address: "x.a", Type: "x"}, resource{Address: "y.b", Type: "y"}

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		t.Run("当たるものだけを返す", func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, []resource{a}, selectAll([]resource{a, b}, selector{Type: "x"}))
		})
		t.Run("当たらなければ空", func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, selectAll([]resource{a, b}, selector{Type: "z"}))
		})
	})
}

func Test_resource_eachValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name, address, value, want string
		}{
			{"key は address の最後の鍵", `module.a["x"].aws_subnet.this["p-1"]`, "key", "p-1"},
			{"key のほかは属性の値", "a.a", "name", "n"},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				got, ok := resource{Address: c.address, After: map[string]any{"name": "n"}}.eachValue(c.value)
				assert.True(t, ok)
				assert.Equal(t, c.want, got)
			})
		}
	})

	t.Run("異常系", func(t *testing.T) {
		t.Parallel()
		for name, value := range map[string]string{"鍵の無い address の key": "key", "無い属性": "none", "空の属性": "empty", "文字列でない属性": "num"} {
			t.Run(name+"は、無いと返す", func(t *testing.T) {
				t.Parallel()
				_, ok := resource{Address: "a.a[0]", After: map[string]any{"empty": "", "num": 1.0}}.eachValue(value)
				assert.False(t, ok)
			})
		}
	})
}

func Test_resource_leaves(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		r := resource{After: map[string]any{
			"name": "n", "empty": "", "num": 1.0,
			"list":  []any{"a", "b"},
			"no":    []any{},
			"block": []any{map[string]any{"id": "x"}, map[string]any{"id": "y", "ids": []any{"z"}}},
		}}
		for path, want := range map[string][]string{
			"name": {"n"}, "list": {"a", "b"}, "block.id": {"x", "y"},
			"empty": {""}, "num": {""}, "none": {""}, "block": {"", ""}, "name.more": {""}, "block.ids": {"", "z"}, "no": nil,
		} {
			t.Run(path, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, want, r.leaves(path))
			})
		}
	})
}

func Test_namesValue(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name, text, value string
			want              bool
		}{
			{"値そのもの", "logs", "logs", true},
			{"ARN の末尾", "arn:aws:sqs:r:a:queue", "queue", true},
			{"policy の JSON の中", `{"Resource":"arn:x:log-group:/a/b:*"}`, "/a/b", true},
			{"引用符に挟まれた値", `{"Action":"sts:Assume"}`, "sts:Assume", true},
			{"後ろに続く別の名前", "arn:aws:s3:::audit-cfg", "audit", false},
			{"前に付く別の名前", "arn:aws:s3:::my-audit", "audit", false},
			{"1つ目が別の名前で2つ目が当たる", "audit-cfg:audit", "audit", true},
			{"親の domain", "dev.example.com", "example.com", false},
			{"空の値は名指さない", "logs", "", false},
			{"空の字面", "", "logs", false},
		} {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, c.want, namesValue(c.text, c.value))
			})
		}
	})
}

func Test_resource_pathInCall(t *testing.T) {
	t.Parallel()

	t.Run("正常系", func(t *testing.T) {
		t.Parallel()
		for address, want := range map[string]string{
			"module.a.module.b.x.x[0]":      "module.*.module.b.x.x[0]",
			`module.a["k.1"].x.x["p"]`:      `module.*.x.x["p"]`,
			"module.a[0].x.x":               "module.*.x.x",
			"x.x":                           "x.x",
			`module.a.module.b["m"].x.this`: `module.*.module.b["m"].x.this`,
			`module.a["q\"].b"].x.x`:        "module.*.x.x",
		} {
			t.Run(address, func(t *testing.T) {
				t.Parallel()
				assert.Equal(t, want, resource{Address: address}.pathInCall())
			})
		}
	})
}
