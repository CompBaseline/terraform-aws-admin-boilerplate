package ghactions

import (
	"encoding/json"
	"net/url"
	"time"

	"scripts/lib/xerrors"
)

// MergedPulls は、base が branch の、merge 済みの Pull Request の番号を、新しい順にすべて返します。消えたブランチを base とする
// ものも返す。この一覧の応答は件数を持たないので、読み切れたことは、次の頁が無くなるまで読んだことだけで言う。番号か merged_at の欠けた行、merged_at を日時と読めない行、
// base の違う行、同じ番号の2回目、行の無い頁が次の頁を示す応答は [ErrAPI]。
func MergedPulls(a API, branch string) ([]int, error) {
	c := newPageCursor(a, "/pulls?", url.Values{"base": {branch}, "state": {"closed"}, "per_page": {"100"}})
	merged := []int{}
	seen := map[int]bool{}
	for u := a.Base + c.path; u != ""; {
		if err := c.admit(u); err != nil {
			return nil, err
		}
		var rows []struct {
			Number   int             `json:"number"`
			MergedAt json.RawMessage `json:"merged_at"` // 欠けた鍵と null を分ける
			Base     struct {
				Ref string `json:"ref"`
			} `json:"base"`
		}
		next, err := a.Page(u, &rows)
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 && next != "" {
			return nil, xerrors.Wrapf(ErrAPI, "%s が、行の無い頁で次の頁を示します", c.path)
		}
		for _, r := range rows {
			if r.Number < 1 || r.Base.Ref != branch || seen[r.Number] || len(r.MergedAt) == 0 {
				return nil, xerrors.Wrapf(ErrAPI, "%s の Pull Request %d の記録が欠けているか重なっています", c.path, r.Number)
			}
			seen[r.Number] = true
			var at *time.Time
			if err := json.Unmarshal(r.MergedAt, &at); err != nil {
				return nil, xerrors.Wrapf(ErrAPI, "%s の Pull Request %d の merged_at を読めません: %v", c.path, r.Number, err)
			}
			if at != nil {
				merged = append(merged, r.Number)
			}
		}
		u = next
	}
	return merged, nil
}
