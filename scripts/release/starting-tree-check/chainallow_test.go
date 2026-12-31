package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_allowedChanges(t *testing.T) {
	t.Parallel()

	t.Run("列のどの変更にも、変わるはずのものか、変わってよい形が在る", func(t *testing.T) {
		t.Parallel()

		for _, s := range chainSteps() {
			exact, loose := allowedChanges(s)
			assert.NotEmpty(t, len(exact)+len(loose), s)
			// 中身まで照らす検査の在る操作と、版の数の決まらないリリースノートだけが、形で許す。
			assert.Equal(t, s.op == opStart || s.op == opNotes || s.op == stageOp(3), len(loose) != 0, s)
		}
	})

	t.Run("知らない操作では、何も許さない", func(t *testing.T) {
		t.Parallel()

		exact, loose := allowedChanges(chainStep{env: "dev", op: "x"})
		assert.Empty(t, exact)
		assert.Empty(t, loose)
	})

	t.Run("手放す許可は、対象の env の段4 だけが書く", func(t *testing.T) {
		t.Parallel()

		exact, _ := allowedChanges(chainStep{env: "stg", op: stageOp(4)})
		assert.Contains(t, exact, "M env/stg/identity/imports.tf")
		assert.NotContains(t, exact, "M env/dev/identity/imports.tf")
	})
}

func Test_foundationChanges(t *testing.T) {
	t.Parallel()

	t.Run("ruleset はブランチの名前で足し、昇格の起点は prd だけが移す", func(t *testing.T) {
		t.Parallel()

		assert.Contains(t, foundationChanges("dev"), "A .github/settings/rulesets/develop.json")
		assert.NotContains(t, foundationChanges("dev"), "M .github/workflows/graphify.yaml")
		assert.Contains(t, foundationChanges("prd"), "M .github/workflows/graphify.yaml")
	})
}

func Test_closingChanges(t *testing.T) {
	t.Parallel()

	t.Run("env の root を変えるのは、サービスの env だけ", func(t *testing.T) {
		t.Parallel()

		for env, want := range map[string]bool{logArchive: false, "security": false, "dev": true, "stg": true, "prd": true} {
			assert.Equal(t, want, len(closingChanges(env)) > 5, env)
		}
	})
}

func Test_auditChanges(t *testing.T) {
	t.Parallel()

	t.Run("記録を消すのは、最後の段だけ", func(t *testing.T) {
		t.Parallel()

		for _, op := range []string{opConfig, opReader, opLedger} {
			assert.NotContains(t, auditChanges(op), "D "+recordFile, op)
		}

		assert.Contains(t, auditChanges(opLedgerKey), "D "+recordFile)
		assert.Empty(t, auditChanges("x"))
	})
}

func Test_prefixed(t *testing.T) {
	t.Parallel()

	t.Run("どのパスにも種類を付ける", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, []string{"M a", "M b"}, prefixed("M ", "a", "b"))
	})
}
