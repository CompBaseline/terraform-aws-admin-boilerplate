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
		"env を決められない名前は拒む": {`[{"name": "github-pages", ` + ok + `}]`, "", true},
		"role の無い承認の環境は拒む": {`[{"name": "dev-ops-approve", ` + ok + `}]`, "", true},
		"name が無ければ拒む":     {`[{` + ok + `}]`, "", true},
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
