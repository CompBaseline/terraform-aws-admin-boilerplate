package pendingenvs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const repo = "../../.."

func files(m map[string]string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		s, ok := m[name]
		if !ok {
			return nil, fs.ErrNotExist
		}

		return []byte(s), nil
	}
}

func decl(value string) map[string]string {
	return map[string]string{"r/" + DeclFile: `{"root_decl": {"management_env": "admin", "pending_envs": ` + value + `}}`}
}

func TestMembers(t *testing.T) {
	t.Parallel()

	quoted := func(t *testing.T, file, pattern string) []string {
		t.Helper()

		src, err := os.ReadFile(filepath.Join(repo, file))
		require.NoError(t, err)

		m := regexp.MustCompile(pattern).FindAllStringSubmatch(string(src), -1)
		require.Len(t, m, 1, file)

		var envs []string
		for _, q := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(m[0][1], -1) {
			envs = append(envs, q[1])
		}

		return envs
	}

	t.Run("写しと正本のずれ: organization-baseline の bootstrapping が受ける env と一致する", func(t *testing.T) {
		t.Parallel()
		assert.ElementsMatch(t, Members(), quoted(t, "usecases/organization-baseline/variables.tf", `for e in var\.bootstrapping : contains\(\[([^\]]*)\], e\)`))
	})

	t.Run("写しと正本のずれ: root.rego の member_envs と一致する", func(t *testing.T) {
		t.Parallel()
		assert.ElementsMatch(t, Members(), quoted(t, "conftest/hcl/root/root.rego", `(?m)^member_envs := \{([^}]*)\}$`))
	})
}

func TestEnvs_Placed(t *testing.T) {
	t.Parallel()

	t.Run("root の無い env だけを、順を変えずに除く", func(t *testing.T) {
		t.Parallel()

		in := []string{"prd", "admin", "dev"}
		assert.Equal(t, []string{"admin", "dev"}, Envs{Pending: []string{"dev", "prd"}, Unplaced: []string{"prd"}}.Placed(in))
		assert.Equal(t, []string{"prd", "admin", "dev"}, in, "渡した一覧を書き換えない")
	})

	t.Run("何も名指さなければ、渡した一覧のまま返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"prd", "admin"}, Envs{}.Placed([]string{"prd", "admin"}))
	})
}

func TestRead(t *testing.T) {
	t.Parallel()

	t.Run("名指した env を、root の無いものと、両方在るものに分ける", func(t *testing.T) {
		t.Parallel()

		m := decl(`["dev", "log-archive", "prd"]`)
		m["r/env/log-archive/backend.tf"], m["r/env/log-archive/identity/backend.tf"] = "", ""

		got, err := Read(files(m), "r")
		require.NoError(t, err)
		assert.Equal(t, Envs{Pending: []string{"dev", "log-archive", "prd"}, Unplaced: []string{"dev", "prd"}}, got)
	})

	t.Run("名指していない env は、root が無くても返さない", func(t *testing.T) {
		t.Parallel()

		got, err := Read(files(decl(`["dev"]`)), "r")
		require.NoError(t, err)
		assert.Equal(t, []string{"dev"}, got.Unplaced)
	})

	t.Run("リポジトリの宣言を読める", func(t *testing.T) {
		t.Parallel()

		_, err := Read(os.ReadFile, repo)
		require.NoError(t, err)
	})

	t.Run("名指した env の root が片方だけなら ErrDecl", func(t *testing.T) {
		t.Parallel()

		for _, dir := range []string{"env/dev", "env/dev/identity"} {
			m := decl(`["dev"]`)
			m["r/"+dir+"/backend.tf"] = ""

			_, err := Read(files(m), "r")
			require.ErrorIs(t, err, ErrDecl, dir)
		}
	})

	t.Run("root の有無を確かめられなければ ErrDecl で、無いとは読まない", func(t *testing.T) {
		t.Parallel()

		denied := errors.New("permission denied")
		base := files(decl(`["dev"]`))

		_, err := Read(func(name string) ([]byte, error) {
			if strings.HasSuffix(name, "backend.tf") {
				return nil, denied
			}

			return base(name)
		}, "r")
		require.ErrorIs(t, err, ErrDecl)
		require.ErrorIs(t, err, denied)
	})
}

func Test_declared(t *testing.T) {
	t.Parallel()

	t.Run("鍵が無ければ空", func(t *testing.T) {
		t.Parallel()

		got, err := declared(files(map[string]string{"r/" + DeclFile: `{"root_decl": {"management_env": "admin"}}`}), "r")
		require.NoError(t, err)
		assert.Empty(t, got)
	})

	for name, m := range map[string]map[string]string{
		"宣言のファイルが無い":    {},
		"JSON として読めない":  {"r/" + DeclFile: `{`},
		"root_decl が無い": {"r/" + DeclFile: `{}`},
		"null":          decl(`null`),
		"配列でない":         decl(`"dev"`),
		"空の配列":          decl(`[]`),
		"重複":            decl(`["dev", "dev"]`),
		"管理アカウントの env":  decl(`["admin"]`),
		"メンバーに無い env":   decl(`["dev", "ghost"]`),
		"文字列でない要素":      decl(`["dev", 1]`),
	} {
		t.Run(name+"なら ErrDecl", func(t *testing.T) {
			t.Parallel()

			_, err := declared(files(m), "r")
			require.ErrorIs(t, err, ErrDecl)
		})
	}
}
