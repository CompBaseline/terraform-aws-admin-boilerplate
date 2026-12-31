package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_stageOp(t *testing.T) {
	t.Parallel()

	t.Run("段の番号を持つ", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "段4", stageOp(4))
	})
}

func Test_chainStep_String(t *testing.T) {
	t.Parallel()

	t.Run("env と操作を名指す", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "dev: 段2", chainStep{env: "dev", op: stageOp(2)}.String())
	})
}

func Test_chainSteps(t *testing.T) {
	t.Parallel()

	t.Run("手順書の順の、全部の変更である", func(t *testing.T) {
		t.Parallel()

		member := func(env string) []string {
			out := []string{"段1", "段2", "creating を外す", "段3", "立ち上げの印を外す", "立ち上げの承認者を外す", "段4", "段5"}
			for i, op := range out {
				out[i] = env + ": " + op
			}

			return out
		}

		steps := chainSteps()
		got := make([]string, 0, len(steps))

		for _, s := range steps {
			got = append(got, s.String())
		}

		assert.Equal(t, slices.Concat(
			[]string{
				"admin: CODEOWNERS の所有者を替える", "admin: 開始の木を作る", "admin: 複製元のリリースノートを消す", "admin: bootstrap の間の値と管理のリポジトリの値を入れる",
				"admin: Slack の宛先を替える", "admin: 立ち上げの承認者を外す", "admin: 一時の実行者を外す", "admin: Identity Center を有効に戻す",
			},
			member("log-archive"), []string{"log-archive: 監査の段 config"},
			member("security"), []string{"log-archive: 監査の段 reader"},
			member("dev"), member("stg"), member("prd"),
			[]string{"log-archive: 監査の段 ledger", "admin: 監査の段 ledger-key"},
		), got)
	})
}

func Test_wantState(t *testing.T) {
	t.Parallel()

	after := func(t *testing.T, steps []chainStep, name string) string {
		t.Helper()

		i := slices.IndexFunc(steps, func(s chainStep) bool { return s.String() == name })
		require.NotEqual(t, -1, i, name)

		return wantState(steps, i)
	}

	t.Run("前の env の段と、始めた env と、監査の段と、台帳を述べる", func(t *testing.T) {
		t.Parallel()

		got := after(t, chainSteps(), "security: 段3")
		assert.Contains(t, got, "log-archive: 立ち上げを終えた")
		assert.Contains(t, got, "security: 段3 まで")
		assert.Contains(t, got, "dev: まだ置いていない")
		assert.Contains(t, got, "監査の配線: security の root / 台帳: 未配置")
	})

	t.Run("段1 は、段の名前ではなく、始めた env に現れる", func(t *testing.T) {
		t.Parallel()

		before, got := after(t, chainSteps(), "log-archive: 監査の段 reader"), after(t, chainSteps(), "dev: 段1")
		assert.Contains(t, before, "dev: まだ置いていない")
		assert.Contains(t, before, "始めた env: security, log-archive /")
		assert.Contains(t, got, "dev: まだ置いていない")
		assert.Contains(t, got, "始めた env: security, log-archive, dev /")
	})

	t.Run("dev と stg を入れ替えた列は、同じ番目で違う状態になる", func(t *testing.T) {
		t.Parallel()

		swapped := chainSteps()
		for i, s := range swapped {
			swapped[i].env = map[string]string{"dev": "stg", "stg": "dev"}[s.env]
			if swapped[i].env == "" {
				swapped[i].env = s.env
			}
		}

		assert.Contains(t, after(t, chainSteps(), "dev: 段5"), "dev: 立ち上げを終えた, stg: まだ置いていない")
		assert.Contains(t, after(t, swapped, "stg: 段5"), "dev: まだ置いていない, stg: 立ち上げを終えた")
	})
}

func Test_stateOf(t *testing.T) {
	t.Parallel()

	t.Run("完成の木と開始の木は、列の始まりの在るべき状態と同じ", func(t *testing.T) {
		t.Parallel()

		for i, tc := range []struct {
			files tree
			kind  stageKind
		}{{sample(t, false), stageComplete}, {sample(t, true), stageStarting}} {
			got, bad := stateOf(tc.files, tc.kind)
			require.Empty(t, bad)
			assert.Equal(t, wantState(chainSteps(), i), got)
		}
	})

	t.Run("読めない木は、状態ではなく所見を返す", func(t *testing.T) {
		t.Parallel()

		got, bad := stateOf(without(sample(t, true), policyDeclFile), stageStarting)
		assert.Empty(t, got)
		assert.NotEmpty(t, bad)
	})
}

func Test_stateLine(t *testing.T) {
	t.Parallel()

	t.Run("空の一覧は無しと述べる", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "無し / 始めた env: 無し / 監査の配線: 完成の木 / 台帳: 鍵の確認後", stateLine(nil, nil, auditComplete, ledgerKeyed))
	})
}

const (
	oldHash = "1111111111111111111111111111111111111111"
	newHash = "2222222222222222222222222222222222222222"
)

func raw(before, after, status, path string) string {
	return ":" + before + " " + after + " " + oldHash + " " + newHash + " " + status + "\t" + path + "\n"
}

func Test_parseRaw(t *testing.T) {
	t.Parallel()

	t.Run("mode と種類とパスを読む", func(t *testing.T) {
		t.Parallel()

		got, bad := parseRaw(raw("100644", "100755", "M", "a/日本語.md") + raw("000000", "100644", "A", "b"))
		assert.Empty(t, bad)
		assert.Equal(t, []change{{"100644", "100755", "M", "a/日本語.md"}, {"000000", "100644", "A", "b"}}, got)
	})

	t.Run("読めない行は、飛ばさずに所見にする", func(t *testing.T) {
		t.Parallel()

		got, bad := parseRaw(raw("100644", "100644", "U", "a"))
		assert.Empty(t, got)
		assert.Len(t, bad, 1)

		got, bad = parseRaw(raw("100644", "100644", "M", "a") + "x\n" + raw("100644", "100644", "M", "b"))
		assert.Equal(t, []change{{"100644", "100644", "M", "a"}, {"100644", "100644", "M", "b"}}, got)
		assert.Len(t, bad, 1)
	})
}

func Test_changeFindings(t *testing.T) {
	t.Parallel()

	step := chainStep{env: "admin", op: opCenter}
	edit := change{"100644", "100644", "M", identityFile}

	t.Run("許したファイルだけの変更を通す", func(t *testing.T) {
		t.Parallel()
		assert.Empty(t, changeFindings(step, []change{edit}))
	})

	for name, tc := range map[string]struct {
		changes []change
		want    string
	}{
		"一覧の外の変更":    {[]change{edit, {"100644", "100644", "M", "README.md"}}, "変えてよいものの外です: M README.md"},
		"一覧の外の削除":    {[]change{edit, {"100644", "000000", "D", identityFile + "x"}}, "変えてよいものの外です: D"},
		"mode だけの変更": {[]change{{"100644", "100755", "M", identityFile}}, "mode が 100644 から 100755"},
		"要る変更が無い":    {nil, "変わっていません: M " + identityFile},
	} {
		t.Run(name+"を名指す", func(t *testing.T) {
			t.Parallel()
			assert.Contains(t, strings.Join(changeFindings(step, tc.changes), "\n"), tc.want)
		})
	}

	t.Run("足したファイルの mode が普通でなければ名指す", func(t *testing.T) {
		t.Parallel()

		got := changeFindings(chainStep{env: "dev", op: stageOp(3)}, []change{{"000000", "100755", "A", "env/dev/main.tf"}})
		assert.Contains(t, strings.Join(got, "\n"), "mode が 000000 から 100755")
	})
}
