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

	t.Run("env を置く順に段1 から段5 を通り、監査の段を間と最後に挟む", func(t *testing.T) {
		t.Parallel()

		var got []string
		for _, s := range chainSteps() {
			if strings.HasPrefix(s.op, "段") || strings.HasPrefix(s.op, "監査") {
				got = append(got, s.String())
			}
		}

		stages := func(env string) []string {
			return []string{env + ": 段1", env + ": 段2", env + ": 段3", env + ": 段4", env + ": 段5"}
		}

		assert.Equal(t, slices.Concat(
			stages("log-archive"), []string{"log-archive: 監査の段 config"},
			stages("security"), []string{"log-archive: 監査の段 reader"},
			stages("dev"), stages("stg"), stages("prd"),
			[]string{"log-archive: 監査の段 ledger", "admin: 監査の段 ledger-key"},
		), got)
	})

	t.Run("どの env でも、手の変更は段2 と段3 の後の決まった位置に在る", func(t *testing.T) {
		t.Parallel()

		for _, env := range members {
			var got []string
			for _, s := range chainSteps() {
				if s.env == env && s.stage != "" {
					got = append(got, s.op)
				}
			}

			assert.Equal(t, []string{"段1", "段2", opCreating, "段3", opMark, opApprovers, "段4", "段5"}, got, env)
		}
	})

	t.Run("名前の同じ変更は無い", func(t *testing.T) {
		t.Parallel()

		seen := map[string]bool{}
		for _, s := range chainSteps() {
			assert.False(t, seen[s.String()], s)
			seen[s.String()] = true
		}
	})
}

func Test_wantState(t *testing.T) {
	t.Parallel()

	steps := chainSteps()
	after := func(name string) string {
		i := slices.IndexFunc(steps, func(s chainStep) bool { return s.String() == name })
		require.NotEqual(t, -1, i, name)

		return wantState(steps, i)
	}

	t.Run("前の env の段と、始めた env と、監査の段と、台帳を述べる", func(t *testing.T) {
		t.Parallel()

		got := after("security: 段3")
		assert.Contains(t, got, "log-archive: 立ち上げを終えた")
		assert.Contains(t, got, "security: 段3 まで")
		assert.Contains(t, got, "dev: まだ置いていない")
		assert.Contains(t, got, "監査の配線: security の root / 台帳: 未配置")
	})

	t.Run("段1 は、段の名前ではなく、始めた env に現れる", func(t *testing.T) {
		t.Parallel()
		assert.NotEqual(t, after("log-archive: 監査の段 reader"), after("dev: 段1"))
	})

	t.Run("dev と stg を入れ替えた列は、同じ状態を通らない", func(t *testing.T) {
		t.Parallel()
		assert.NotEqual(t, after("dev: 段5"), strings.ReplaceAll(after("dev: 段5"), "dev: 立ち上げを終えた", "dev: まだ置いていない"))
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
	})
}

func Test_changeFindings(t *testing.T) {
	t.Parallel()

	step := chainStep{env: "admin", op: opValues}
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
