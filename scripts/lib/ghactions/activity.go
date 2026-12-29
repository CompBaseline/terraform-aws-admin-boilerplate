package ghactions

import (
	"net/url"
	"time"

	"scripts/lib/xerrors"
)

// ブランチの記録（[Activity]）の種類のうち、読み手が名指すもの。
const (
	ActivityCreation = "branch_creation"
	ActivityDeletion = "branch_deletion"
	ActivityMerge    = "pr_merge"
)

// zeroSHA は、作成の前と削除の後の sha。
const zeroSHA = "0000000000000000000000000000000000000000"

// Activity は、ブランチの更新の記録の1行。Before と After は、更新の前と後の先頭の commit。
type Activity struct {
	ID     int64     `json:"id"`
	Before string    `json:"before"`
	After  string    `json:"after"`
	Ref    string    `json:"ref"`
	At     time.Time `json:"timestamp"`
	Type   string    `json:"activity_type"`
}

// Activities は、名前が branch のブランチの更新の記録を、古い順に、最初の作成からすべて返します。消えたブランチの記録も返す。
// その名前のブランチが一度も無ければ0件で、在るはずのブランチの0件を読めたと扱うかは呼び手が決める。
//
// この一覧の応答は件数を持たない。読み切れたことは、記録がつながっていることで確かめる: 最初の行が作成で、どの行の Before も前の行の
// After と同じ。古い記録が消えているか、途中の行が欠けていれば [ErrAPI]。最後の行が今の先頭かは見ない。
func Activities(a API, branch string) ([]Activity, error) {
	ref := "refs/heads/" + branch
	c := newPageCursor(a, "/activity?", url.Values{"ref": {ref}, "direction": {"asc"}, "per_page": {"100"}})
	c.key = "after"
	all := []Activity{}
	for u := a.Base + c.path; u != ""; {
		if err := c.admit(u); err != nil {
			return nil, err
		}
		var rows *[]Activity
		next, err := a.Page(u, &rows)
		if err != nil {
			return nil, err
		}
		if len(*rows) == 0 && next != "" {
			return nil, xerrors.Wrapf(ErrAPI, "%s が、行の無い頁で次の頁を示します", c.path)
		}
		for _, r := range *rows {
			if err := linked(all, r, ref); err != nil {
				return nil, err
			}
			all = append(all, r)
		}
		u = next
	}
	return all, nil
}

// linked は、記録 r が ref のもので、read の続き（read が空なら最初の作成）であることを確かめます。
func linked(read []Activity, r Activity, ref string) error {
	if r.ID < 1 || r.Ref != ref || r.Type == "" || r.At.IsZero() || !FullSHA.MatchString(r.Before) || !FullSHA.MatchString(r.After) {
		return xerrors.Wrapf(ErrAPI, "%s の更新の記録 %d が欠けています", ref, r.ID)
	}
	if (r.Type == ActivityCreation) != (r.Before == zeroSHA) || (r.Type == ActivityDeletion) != (r.After == zeroSHA) {
		return xerrors.Wrapf(ErrAPI, "%s の更新の記録 %d の種類 %s と前後の sha が合いません", ref, r.ID, r.Type)
	}
	before, at := zeroSHA, time.Time{}
	if n := len(read); n > 0 {
		before, at = read[n-1].After, read[n-1].At
	}
	if r.Before != before || r.At.Before(at) {
		return xerrors.Wrapf(ErrAPI, "%s の更新の記録 %d が前の記録につながりません。記録の一部を読めていません", ref, r.ID)
	}
	return nil
}
