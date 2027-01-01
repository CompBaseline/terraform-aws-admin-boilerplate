package main

import (
	"fmt"
	"slices"
	"strings"
)

// moveFindings は、前の木 before から後の木 after への監査の配線の移りのうち、通せないものを返します。進めるのは1段ずつで、昇格を挟む2つの段を
// 1つの Pull Request に入れると、前の木の条件で落ちます。env の段の中の戻りは見ません。
func moveFindings(before, after auditState, starting bool) []string {
	if before.step == auditComplete {
		// 開始の木へ移る変更は、残るべきものの検査が見る。
		if after.step == auditComplete || starting {
			return nil
		}

		return []string{moveError(before.step.String(), after.step.String(), "完成の木から、立ち上げの途中の木へは戻せません")}
	}

	if after.step == auditComplete {
		return recordFindings(before, after)
	}

	var out []string

	if reason := stepReason(before, after); reason != "" {
		out = append(out, moveError(before.step.String(), after.step.String(), reason))
	}

	for _, env := range after.begun {
		if before.step < auditBefore[env] && !slices.Contains(before.begun, env) {
			out = append(out, moveError(before.step.String(), after.step.String(), env+" の立ち上げを、「"+auditBefore[env].String()+"」と同じ変更で始めています"))
		}
	}

	if reason := ledgerReason(before, after); reason != "" {
		out = append(out, moveError("台帳: "+before.ledger, "台帳: "+after.ledger, reason))
	}

	return out
}

// recordMoves は、完成の木の記録 before から after への書き換えを返します。道具は、記録の名指す木から戻す元を読みます。開始の木は、別の完成の木から
// 作り直せるので見ません。
func recordMoves(before, after string, starting bool) []string {
	if starting || before == "" || after == "" || before == after {
		return nil
	}

	return []string{recordFile + ": 立ち上げの途中で、完成の木の記録を書き換えています。段の変更を作る入口が、戻す元の木を読めなくなります"}
}

// recordFindings は、完成の木の記録を消す移りを見ます。
func recordFindings(before, after auditState) []string {
	switch {
	case before.step != auditClosed:
		return []string{moveError(before.step.String(), after.step.String(), "記録は、全部の env を閉じた後に消してください")}
	case before.ledger != ledgerPlaced && before.ledger != ledgerKeyed || after.ledger != ledgerKeyed:
		return []string{moveError("台帳: "+before.ledger, "記録を消した後の台帳: "+after.ledger, "記録は、運用の台帳の鍵を確かめ終えた形で消してください")}
	default:
		return nil
	}
}

// stepReason は、段の移りを通せない理由です。通せれば空。
func stepReason(before, after auditState) string {
	switch {
	case after.step == before.step:
		return ""
	case after.step < before.step:
		return "段を戻しています"
	case after.step > before.step+1:
		return "段を飛ばしています"
	}

	need := map[auditStep]string{auditConfig: logArchive, auditReader: "security"}[after.step]
	if need != "" && !slices.Contains(before.done, need) {
		return "前の木で、" + need + " の立ち上げの片付けが終わっていません。片付けの変更を先に merge し、昇格してください"
	}

	return ""
}

// ledgerReason は、運用の台帳の移りを通せない理由です。通せれば空。形を読めない木は、auditFindings が名指す。
func ledgerReason(before, after auditState) string {
	from, to := before.ledger, after.ledger

	switch {
	case from == to, from == "", to == "", from == ledgerKeyed && to == ledgerPlaced:
		return ""
	case from == ledgerUnplaced && to == ledgerPlaced, from == ledgerPlaced && to == ledgerKeyed:
		if before.step == auditClosed && len(before.done) == len(members) {
			return ""
		}

		return "前の木で、全部の env の立ち上げの片付けが終わっていません"
	default:
		return "台帳の段を飛ばしているか、戻しています"
	}
}

// moveError は、通せない移りと、段の順と、直し方を1つの文にします。
func moveError(from, to, reason string) string {
	names := make([]string, 0, len(auditNames))
	for s := auditNone; s <= auditComplete; s++ {
		names = append(names, s.String())
	}

	return fmt.Sprintf("監査の配線を「%s」から「%s」へ移せません: %s\n    段の順: %s（台帳は「全部の env を閉じた後」に %s → %s → %s）\n    直し方: 1つ前の段の変更を先に merge して昇格し、この変更は次の1段だけにしてください。merge した段の誤りは、revert でなく、前へ進める Pull Request で直してください",
		from, to, reason, strings.Join(names, " → "), ledgerUnplaced, ledgerPlaced, ledgerKeyed)
}
