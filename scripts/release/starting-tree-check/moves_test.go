package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_moveFindings(t *testing.T) {
	t.Parallel()

	at := func(step auditStep, done ...string) auditState {
		return auditState{step: step, ledger: ledgerUnplaced, done: done}
	}
	closed := func(ledger string) auditState { return auditState{step: auditClosed, ledger: ledger, done: members} }
	complete := auditState{step: auditComplete, ledger: ledgerKeyed}

	for name, c := range map[string]struct {
		before, after auditState
		starting      bool
		want          string
	}{
		"完成から完成":            {complete, complete, false, ""},
		"完成から鍵の確認前の完成":      {complete, auditState{step: auditComplete, ledger: ledgerPlaced}, false, ""},
		"完成から開始":            {complete, at(auditNone), true, ""},
		"完成から途中":            {complete, at(auditVault), false, "戻せません"},
		"同じ段":               {at(auditConfig, logArchive), at(auditConfig, logArchive), false, ""},
		"次の段":               {at(auditConfig, logArchive), at(auditTrail, logArchive), false, ""},
		"片付けの後の受け":          {at(auditVault, logArchive), at(auditConfig, logArchive), false, ""},
		"片付けと同じ変更の受け":       {at(auditVault), at(auditConfig, logArchive), false, logArchive + " の立ち上げの片付け"},
		"片付けと同じ変更の読み手":      {at(auditTrail, logArchive), at(auditReader, logArchive, "security"), false, "security の立ち上げの片付け"},
		"受けと同じ変更の security": {at(auditVault, logArchive), auditState{step: auditConfig, ledger: ledgerUnplaced, done: []string{logArchive}, begun: []string{"security"}}, false, "同じ変更で始めています"},
		"prd の段4 を戻す":       {auditState{step: auditReader, ledger: ledgerUnplaced, done: members[:4], begun: members}, auditState{step: auditReader, ledger: ledgerUnplaced, done: members[:4], begun: members}, false, ""},
		"飛び越し":              {at(auditVault, logArchive), at(auditTrail, logArchive), false, "飛ばしています"},
		"逆戻り":               {at(auditReader, logArchive, "security"), at(auditTrail, logArchive, "security"), false, "戻しています"},
		"閉じた後の台帳":           {closed(ledgerUnplaced), closed(ledgerPlaced), false, ""},
		"台帳の鍵":              {closed(ledgerPlaced), closed(ledgerKeyed), false, ""},
		"台帳の鍵の復旧":           {closed(ledgerKeyed), closed(ledgerPlaced), false, ""},
		"台帳の飛び越し":           {closed(ledgerUnplaced), closed(ledgerKeyed), false, "台帳の段"},
		"閉じる変更と同じ台帳":        {at(auditReader, logArchive, "security"), closed(ledgerPlaced), false, "全部の env"},
		"記録を消す":             {closed(ledgerKeyed), complete, false, ""},
		"鍵の確認と同じ変更で記録を消す":   {closed(ledgerPlaced), complete, false, ""},
		"台帳の前に記録を消す":        {closed(ledgerUnplaced), complete, false, "鍵を確かめ終えた形"},
		"鍵の確認前に記録を消す":       {closed(ledgerPlaced), auditState{step: auditComplete, ledger: ledgerPlaced}, false, "鍵を確かめ終えた形"},
		"閉じる前に記録を消す":        {at(auditReader), complete, false, "閉じた後に消して"},
	} {
		got := moveFindings(c.before, c.after, c.starting)
		if c.want == "" {
			assert.Empty(t, got, name)

			continue
		}

		require.Len(t, got, 1, name)
		assert.Contains(t, got[0], c.want, name)
		assert.Contains(t, got[0], "直し方", name)
	}
}

func Test_recordFindings(t *testing.T) {
	t.Parallel()

	assert.Empty(t, recordFindings(auditState{step: auditClosed, ledger: ledgerKeyed}, auditState{ledger: ledgerKeyed}))
	assert.Len(t, recordFindings(auditState{step: auditVault, ledger: ledgerKeyed}, auditState{ledger: ledgerKeyed}), 1)
}

func Test_stepReason(t *testing.T) {
	t.Parallel()

	assert.Empty(t, stepReason(auditState{step: auditReader}, auditState{step: auditClosed}))
	assert.NotEmpty(t, stepReason(auditState{step: auditReader}, auditState{step: auditConfig}))
}

func Test_ledgerReason(t *testing.T) {
	t.Parallel()

	assert.Empty(t, ledgerReason(auditState{}, auditState{ledger: ledgerKeyed}), "読めない形は、ほかの検査が名指す")
	assert.NotEmpty(t, ledgerReason(auditState{step: auditClosed, ledger: ledgerPlaced, done: members[1:]}, auditState{ledger: ledgerKeyed}))
}

func Test_moveError(t *testing.T) {
	t.Parallel()

	got := moveError("a", "b", "c")
	assert.Contains(t, got, "「a」から「b」へ移せません: c")
	assert.Contains(t, got, auditVault.String()+" → "+auditConfig.String())
}

func Test_recordMoves(t *testing.T) {
	t.Parallel()

	assert.Empty(t, recordMoves("a", "a", false))
	assert.Empty(t, recordMoves("", "a", false), "完成の木から")
	assert.Empty(t, recordMoves("a", "", false), "記録を消す移りは recordFindings が見る")
	assert.Empty(t, recordMoves("a", "b", true), "開始の木の作り直し")
	assert.Len(t, recordMoves("a", "b", false), 1)
}
