package auditstage

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"scripts/lib/pendingenvs"
)

// repo は、立ち上げの途中の env が pending で、roots のディレクトリに .tf の在る木を作り、その root を返す。
func repo(t *testing.T, pending []string, roots ...string) string {
	t.Helper()

	dir := t.TempDir()
	decl := map[string]any{"management_env": "admin"}

	if pending != nil {
		decl["pending_envs"] = pending
	}

	raw, err := json.Marshal(map[string]any{"root_decl": decl})
	require.NoError(t, err)
	write(t, dir, pendingenvs.DeclFile, string(raw))

	for _, r := range roots {
		write(t, dir, filepath.Join(r, "main.tf"), "")
	}

	return dir
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()

	file := filepath.Join(dir, name)
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o750))
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
}

// both は、envs の2つの root のディレクトリを返す。
func both(envs ...string) []string {
	var dirs []string
	for _, env := range envs {
		dirs = append(dirs, "env/"+env, "env/"+env+"/identity")
	}

	return dirs
}

func TestRead(t *testing.T) {
	t.Parallel()

	noDir := func(string) ([]fs.DirEntry, error) { panic("完成の木で root を探しました") }

	t.Run("pending_envs が無ければ、root を探さずに完成の木とする", func(t *testing.T) {
		t.Parallel()

		got, err := Read(os.ReadFile, noDir, repo(t, nil))
		require.NoError(t, err)
		assert.Equal(t, Tree{complete: true}, got)
	})

	t.Run("root の在る env と、立ち上げの終わった env を分ける", func(t *testing.T) {
		t.Parallel()

		got, err := Read(os.ReadFile, os.ReadDir, repo(t, []string{"security", "dev", "stg", "prd"}, both("log-archive", "security")...))
		require.NoError(t, err)
		assert.Equal(t, Tree{placed: []string{"security", "log-archive"}, closed: []string{"log-archive"}}, got)
	})

	for name, dir := range map[string]func(t *testing.T) string{
		"宣言のファイルが無い": func(t *testing.T) string { return t.TempDir() },
		"宣言が壊れている": func(t *testing.T) string {
			dir := t.TempDir()
			write(t, dir, pendingenvs.DeclFile, "{")

			return dir
		},
		"途中の env の root が片方だけ": func(t *testing.T) string {
			return repo(t, []string{"security", "dev", "stg", "prd", "log-archive"}, "env/log-archive")
		},
		"pending_envs に無い env の root が無い": func(t *testing.T) string {
			return repo(t, []string{"security", "stg", "prd"}, both("log-archive")...)
		},
		"pending_envs に無い env の root が片方だけ": func(t *testing.T) string {
			return repo(t, []string{"security", "dev", "stg", "prd"}, "env/log-archive")
		},
	} {
		t.Run(name+"なら ErrStage", func(t *testing.T) {
			t.Parallel()

			_, err := Read(os.ReadFile, os.ReadDir, dir(t))
			require.ErrorIs(t, err, ErrStage)
		})
	}

	t.Run("終わった env の root を読めなければ ErrStage", func(t *testing.T) {
		t.Parallel()

		dir := repo(t, []string{"security", "dev", "stg", "prd"}, both("log-archive")...)
		_, err := Read(os.ReadFile, func(name string) ([]fs.DirEntry, error) {
			if name == filepath.Join(dir, "env/log-archive") {
				return nil, fs.ErrPermission
			}

			return os.ReadDir(name)
		}, dir)
		require.ErrorIs(t, err, ErrStage)
		require.ErrorIs(t, err, fs.ErrPermission)
	})
}

func TestTree_Placed(t *testing.T) {
	t.Parallel()

	partial := Tree{placed: []string{"log-archive"}}
	assert.True(t, partial.Placed("log-archive"))
	assert.False(t, partial.Placed("dev"))
	assert.True(t, partial.Placed("admin"), "管理アカウントは立ち上げの対象でない")
	assert.True(t, Tree{complete: true}.Placed("dev"))
}

func TestTree_Stage(t *testing.T) {
	t.Parallel()

	const la, sec = "log-archive", "security"

	tree := func(closed []string, pending ...string) Tree {
		return Tree{placed: append(append([]string{}, closed...), pending...), closed: closed}
	}

	for name, c := range map[string]struct {
		tree  Tree
		facts Facts
		want  Stage
	}{
		"完成の木は、渡す値によらず完成":                          {Tree{complete: true}, Facts{}, Complete},
		"log-archive を引き継いでいる間は保管庫だけ":              {tree(nil, la), Facts{}, Vault},
		"log-archive が終わっても、GuardDuty を渡すまでは保管庫だけ": {tree([]string{la}), Facts{}, Vault},
		"GuardDuty を渡し、security がまだ無い":             {tree([]string{la}), Facts{GuardDuty: true}, Config},
		"security を引き継いでいる":                        {tree([]string{la}, sec), Facts{GuardDuty: true}, Trail},
		"security が終わっても、読み手を渡すまでは同じ段":             {tree([]string{la, sec}), Facts{GuardDuty: true}, Trail},
		"読み手を渡し、サービスの env がまだ無い":                   {tree([]string{la, sec}), Facts{GuardDuty: true, Reader: true}, Reader},
		"読み手を渡し、dev を引き継いでいる":                      {tree([]string{la, sec}, "dev"), Facts{GuardDuty: true, Reader: true}, Reader},
		"最後の prd を引き継いでいる":                         {tree([]string{la, sec, "dev", "stg"}, "prd"), Facts{GuardDuty: true, Reader: true}, Reader},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got, err := c.tree.Stage(c.facts)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	for name, c := range map[string]struct {
		tree  Tree
		facts Facts
		why   string
	}{
		"log-archive の root が無い":        {tree(nil), Facts{}, "log-archive の root がまだありません"},
		"log-archive が終わる前の GuardDuty":  {tree(nil, la), Facts{GuardDuty: true}, "log-archive の立ち上げが終わる前"},
		"GuardDuty を渡さずに security を置いた": {tree([]string{la}, sec), Facts{}, "security の root を置いています"},
		"GuardDuty を渡さずに読み手を渡した":        {tree([]string{la}), Facts{Reader: true}, "保管庫の読み手を渡しています"},
		"security が無いのに読み手を渡した":         {tree([]string{la}), Facts{GuardDuty: true, Reader: true}, "security の立ち上げが終わる前"},
		"security が終わる前に読み手を渡した":        {tree([]string{la}, sec), Facts{GuardDuty: true, Reader: true}, "security の立ち上げが終わる前"},
		"読み手を渡さずに dev を置いた":             {tree([]string{la, sec}, "dev"), Facts{GuardDuty: true}, "dev の root を置いています"},
		"security も読み手も無く dev を置いた":     {tree([]string{la}, "dev"), Facts{GuardDuty: true}, "dev の root を置いています"},
	} {
		t.Run(name+"なら ErrStage", func(t *testing.T) {
			t.Parallel()

			_, err := c.tree.Stage(c.facts)
			require.ErrorIs(t, err, ErrStage)
			assert.ErrorContains(t, err, c.why)
		})
	}
}

func TestTree_vaultStage(t *testing.T) {
	t.Parallel()

	got, err := Tree{placed: []string{"log-archive"}}.vaultStage(Facts{})
	require.NoError(t, err)
	assert.Equal(t, Vault, got)

	_, err = Tree{placed: []string{"log-archive"}}.vaultStage(Facts{Reader: true})
	require.ErrorIs(t, err, ErrStage)
}

func TestTree_placedBeyond(t *testing.T) {
	t.Parallel()

	tree := Tree{placed: []string{"security", "log-archive"}}
	assert.Equal(t, "security", tree.placedBeyond("log-archive"))
	assert.Empty(t, tree.placedBeyond("log-archive", "security"))
}
