package bringup

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNamedEnv(t *testing.T) {
	t.Parallel()
	const ok = `"bringing_up_reviewers": ["repository-owner"]`
	for name, c := range map[string]struct {
		src, want string
		err       bool
	}{
		"鍵が無ければ空":          {`[{"name": "dev-apply", "reviewers": ["repository-owner"]}]`, "", false},
		"鍵を持つ行の env を返す":   {`[{"name": "admin-apply"}, {"name": "log-archive-ops-apply", ` + ok + `}]`, "log-archive", false},
		"同じ env の複数の行は通す":  {`[{"name": "dev-apply", ` + ok + `}, {"name": "dev-unlock", ` + ok + `}]`, "dev", false},
		"2つの env に在れば拒む":   {`[{"name": "dev-apply", ` + ok + `}, {"name": "stg-apply", ` + ok + `}]`, "", true},
		"空の一覧は拒む":          {`[{"name": "dev-apply", "bringing_up_reviewers": []}]`, "", true},
		"null は拒む":         {`[{"name": "dev-apply", "bringing_up_reviewers": null}]`, "", true},
		"ほかの承認者は拒む":        {`[{"name": "dev-apply", "bringing_up_reviewers": ["someone"]}]`, "", true},
		"承認者が2つなら拒む":       {`[{"name": "dev-apply", "bringing_up_reviewers": ["repository-owner", "repository-owner"]}]`, "", true},
		"env を決められない名前は拒む": {`[{"name": "shared-tools", ` + ok + `}]`, "", true},
		"role の無い承認の環境は拒む": {`[{"name": "dev-ops-approve", ` + ok + `}]`, "", true},
		"name が無ければ拒む":     {`[{` + ok + `}]`, "", true},
		"承認者の鍵が重複すれば拒む":    {`[{"name": "dev-apply", "bringing_up_reviewers": [], ` + ok + `}]`, "", true},
		"name が重複すれば拒む":    {`[{"name": "stg-apply", "name": "dev-apply", ` + ok + `}]`, "", true},
		"鍵を持たない行の重複も拒む":    {`[{"name": "a", "name": "b"}, {"name": "dev-apply", ` + ok + `}]`, "", true},
		"null の行は拒む":       {`[null]`, "", true},
		"配列でなければ拒む":        {`{"name": "dev-apply"}`, "", true},
		"JSON でなければ拒む":     {`[`, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := NamedEnv([]byte(c.src))
			if c.err {
				require.ErrorIs(t, err, ErrDecl)
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

func Test_rowOf(t *testing.T) {
	t.Parallel()

	t.Run("鍵ごとの値を、字面のまま返す", func(t *testing.T) {
		t.Parallel()
		got, err := rowOf(json.RawMessage(`{"a": {"a": 1}, "b": [2]}`))
		require.NoError(t, err)
		assert.Equal(t, map[string]json.RawMessage{"a": json.RawMessage(`{"a": 1}`), "b": json.RawMessage(`[2]`)}, got)
	})

	for name, src := range map[string]string{"鍵の重複": `{"a": 1, "a": 1}`, "配列": `[]`, "空": ``, "途中で切れた行": `{"a": 1, "b"`} {
		t.Run(name+"は ErrDecl", func(t *testing.T) {
			t.Parallel()
			_, err := rowOf(json.RawMessage(src))
			require.ErrorIs(t, err, ErrDecl)
		})
	}
}

func Test_rowEnv(t *testing.T) {
	t.Parallel()
	owner := json.RawMessage(`["repository-owner"]`)

	t.Run("名前の env を返す", func(t *testing.T) {
		t.Parallel()
		got, err := rowEnv(json.RawMessage(`"log-archive-ops-apply"`), owner)
		require.NoError(t, err)
		assert.Equal(t, "log-archive", got)
	})

	for name, c := range map[string]struct{ name, raw json.RawMessage }{
		"値が違う":         {json.RawMessage(`"dev-apply"`), json.RawMessage(`["x"]`)},
		"name が文字列でない": {json.RawMessage(`1`), owner},
		"env が決まらない":   {json.RawMessage(`"copilot"`), owner},
	} {
		t.Run(name+"なら ErrDecl", func(t *testing.T) {
			t.Parallel()
			_, err := rowEnv(c.name, c.raw)
			require.ErrorIs(t, err, ErrDecl)
		})
	}
}

func Test_approverRoles(t *testing.T) {
	t.Parallel()

	t.Run("Pull Request から引き受けられる plan を含まない", func(t *testing.T) {
		t.Parallel()
		got := approverRoles("x")
		assert.NotContains(t, got, "plan")
		assert.Subset(t, got, []string{"apply", "apply-identity"})
	})
}

func TestApproverEnvironments(t *testing.T) {
	t.Parallel()

	t.Run("env の role ごとの environment の名前を返す", func(t *testing.T) {
		t.Parallel()
		assert.ElementsMatch(t,
			[]string{"x-apply", "x-apply-identity", "x-unlock-identity", "x-unlock", "x-ops-plan", "x-ops-apply", "x-ops-verify"},
			ApproverEnvironments("x"))
	})
}
