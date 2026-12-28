package pendingenvs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

		in := []string{"prd", "dev", "admin"}
		assert.Equal(t, []string{"dev", "admin"}, Envs{Pending: []string{"dev", "prd"}, Unplaced: []string{"prd"}}.Placed(in))
		assert.Equal(t, []string{"prd", "dev", "admin"}, in, "渡した一覧を書き換えない")
	})

	t.Run("何も名指さなければ、渡した一覧のまま返す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"prd", "admin"}, Envs{}.Placed([]string{"prd", "admin"}))
	})
}

// tree は、宣言 value と、空のファイル paths を持つ木を作り、その root を返す。
func tree(t *testing.T, value string, paths ...string) string {
	t.Helper()

	root := t.TempDir()
	write := func(name, src string) {
		require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.Dir(name)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(src), 0o600))
	}
	write(DeclFile, `{"root_decl": {"management_env": "admin"`+value+`}}`)

	for _, name := range paths {
		write(name, "")
	}

	return root
}

func TestRead(t *testing.T) {
	t.Parallel()

	const dev = `, "pending_envs": ["dev"]`

	t.Run("名指した env を、root の無いものと、両方在るものに分ける", func(t *testing.T) {
		t.Parallel()

		root := tree(t, `, "pending_envs": ["dev", "log-archive", "prd"]`, "env/log-archive/main.tf", "env/log-archive/identity/providers.tf")
		got, err := Read(os.ReadFile, os.ReadDir, root)
		require.NoError(t, err)
		assert.Equal(t, Envs{Pending: []string{"dev", "log-archive", "prd"}, Unplaced: []string{"dev", "prd"}}, got)
	})

	t.Run("鍵が無ければ、root の無い env が在っても空", func(t *testing.T) {
		t.Parallel()

		got, err := Read(os.ReadFile, os.ReadDir, tree(t, ""))
		require.NoError(t, err)
		assert.Equal(t, Envs{}, got)
	})

	t.Run("名指していない env は、root が無くても返さない", func(t *testing.T) {
		t.Parallel()

		got, err := Read(os.ReadFile, os.ReadDir, tree(t, dev))
		require.NoError(t, err)
		assert.Equal(t, []string{"dev"}, got.Unplaced)
	})

	t.Run("直下に .tf の無いディレクトリは、root と数えない", func(t *testing.T) {
		t.Parallel()

		got, err := Read(os.ReadFile, os.ReadDir, tree(t, dev, "env/dev/README.md", "env/dev/tests/a.tf", "env/dev/x.tf/keep"))
		require.NoError(t, err)
		assert.Equal(t, []string{"dev"}, got.Unplaced)
	})

	for _, dir := range []string{"env/dev", "env/dev/identity"} {
		t.Run("名指した env の root が "+dir+" だけなら ErrDecl", func(t *testing.T) {
			t.Parallel()

			_, err := Read(os.ReadFile, os.ReadDir, tree(t, dev, dir+"/main.tf"))
			require.ErrorIs(t, err, ErrDecl)
		})
	}

	t.Run("リンクの .tf だけのディレクトリは、root と数えない", func(t *testing.T) {
		t.Parallel()

		root := tree(t, dev, "env/dev/main.tf", "env/dev/identity/README.md")
		require.NoError(t, os.Symlink("../main.tf", filepath.Join(root, "env/dev/identity/main.tf")))

		_, err := Read(os.ReadFile, os.ReadDir, root)
		require.ErrorIs(t, err, ErrDecl)
	})

	t.Run("root の有無を確かめられなければ ErrDecl で、無いとは読まない", func(t *testing.T) {
		t.Parallel()

		denied := errors.New("permission denied")
		_, err := Read(os.ReadFile, func(string) ([]fs.DirEntry, error) { return nil, denied }, tree(t, dev))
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

	t.Run("root_decl の外の鍵は、形を問わず読まない", func(t *testing.T) {
		t.Parallel()

		got, err := declared(files(map[string]string{"r/" + DeclFile: `{"description": "x", "root_decl": {"pending_envs": ["dev"]}}`}), "r")
		require.NoError(t, err)
		assert.Equal(t, []string{"dev"}, got)
	})

	for name, m := range map[string]map[string]string{
		"宣言のファイルが無い":             {},
		"JSON として読めない":           {"r/" + DeclFile: `{`},
		"root_decl が無い":          {"r/" + DeclFile: `{}`},
		"root_decl が object でない": {"r/" + DeclFile: `{"root_decl": "x"}`},
		"null":                   decl(`null`),
		"配列でない":                  decl(`"dev"`),
		"空の配列":                   decl(`[]`),
		"重複":                     decl(`["dev", "dev"]`),
		"離れた重複":                  decl(`["dev", "stg", "dev"]`),
		"鍵の大文字が違う宣言":             {"r/" + DeclFile: `{"ROOT_DECL": {"pending_envs": ["dev"]}}`},
		"管理アカウントの env":           decl(`["admin"]`),
		"メンバーに無い env":            decl(`["dev", "ghost"]`),
		"文字列でない要素":               decl(`["dev", 1]`),
	} {
		t.Run(name+"なら ErrDecl", func(t *testing.T) {
			t.Parallel()

			_, err := declared(files(m), "r")
			require.ErrorIs(t, err, ErrDecl)
		})
	}
}

func TestPlacedRoots(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		files []string
		want  int
	}{
		"無い":              {nil, 0},
		".tf の無いディレクトリ":   {[]string{"env/dev/README.md"}, 0},
		"workload だけ":     {[]string{"env/dev/main.tf"}, 1},
		"identity だけ":     {[]string{"env/dev/identity/main.tf"}, 1},
		"両方":              {[]string{"env/dev/main.tf", "env/dev/identity/main.tf"}, 2},
		"ほかの env は数えない":   {[]string{"env/stg/main.tf"}, 0},
		"名前が .tf のディレクトリ": {[]string{"env/dev/x.tf/a"}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for _, f := range c.files {
				p := filepath.Join(root, f)
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
				require.NoError(t, os.WriteFile(p, []byte("x"), 0o600))
			}
			got, err := PlacedRoots(os.ReadDir, root, "dev")
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("在るかを確かめられなければ失敗する", func(t *testing.T) {
		t.Parallel()
		_, err := PlacedRoots(func(string) ([]fs.DirEntry, error) { return nil, fs.ErrPermission }, "r", "dev")
		require.ErrorIs(t, err, fs.ErrPermission)
	})
}
